package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Bounded reads for thumbnails.
//
// A seek-bar thumbnail's FFmpeg (streamed_trickplay.go) opens its stream
// several times: the header, the index (an MKV's cues and an MP4's moov
// often sit at the end), then the keyframe it decodes. Each open asked
// the upstream for the rest of the file ("Range: bytes=N-"), and stopped
// reading after a few hundred KB. Over a fast link with a long round trip
// (a debrid host), megabytes were already on their way by then, in the
// upstream's and this server's socket buffers and on the wire: about
// 15 MiB pulled a thumbnail, against 1.5 MB read.
//
// A token made with addChunked reads its stream in pieces instead: every
// upstream request is for one relayChunkSize piece on a relayChunkSize
// boundary, read whole (the connection stays open for the next), and
// kept for the token's later reads, up to relayChunkCache bytes, the
// least recently used dropped first. A request for any range is answered
// from the pieces it covers, each fetched when the answer reaches it, so
// what an FFmpeg that stops reading has pulled past where it stopped is
// bounded by its request (it asks for 256 KiB at a time:
// playback.ThumbnailArgs) and a piece, not by the link.
// The pieces at the header and the index, which every thumbnail of a
// sheet reads, are pulled once a sheet rather than once a thumbnail.
// The token lives as long as the sheet's making.

const (
	// relayChunkSize is a piece's size.
	relayChunkSize = 256 << 10
	// relayChunkCache bounds a token's kept pieces: room for a long
	// film's MP4 index and its header besides the pieces being read.
	relayChunkCache = 16 << 20
	// relayChunkWait bounds a piece's fetch.
	relayChunkWait = 20 * time.Second
)

// errNoChunks is an upstream that can't be read in pieces (it ignores the
// range, says no length, or is a playlist): the request is relayed as is.
var errNoChunks = errors.New("relay: the upstream can't be read in pieces")

// chunkCache is a token's pieces, by index.
type chunkCache struct {
	mu     sync.Mutex
	chunks map[int64]*relayChunk
	tick   uint64
	bytes  int
	// none: the upstream can't be read in pieces; every request is
	// relayed as is.
	none bool
}

// relayChunk is one piece: data once done is closed, the upstream's
// total length and media headers, or err. status is 416 for a piece past
// the end.
type relayChunk struct {
	done   chan struct{}
	data   []byte
	total  int64
	header http.Header
	status int
	err    error
	ready  bool // under chunkCache.mu
	used   uint64
}

func newChunkCache() *chunkCache {
	return &chunkCache{chunks: map[int64]*relayChunk{}}
}

// get returns piece k, fetched with fetch by its first asker, until ctx
// ends. A fetch that ended with its asker is made again for the next.
func (c *chunkCache) get(ctx context.Context, k int64, fetch func(context.Context, int64, *relayChunk)) (*relayChunk, error) {
	for {
		c.mu.Lock()
		if c.none {
			c.mu.Unlock()
			return nil, errNoChunks
		}
		c.tick++
		ch := c.chunks[k]
		if ch == nil {
			ch = &relayChunk{done: make(chan struct{}), used: c.tick}
			c.chunks[k] = ch
			c.mu.Unlock()
			fetch(ctx, k, ch)
			c.mu.Lock()
			switch {
			case errors.Is(ch.err, errNoChunks):
				c.none = true
				clear(c.chunks)
				c.bytes = 0
			case ch.err != nil:
				delete(c.chunks, k)
			default:
				ch.ready = true
				c.bytes += len(ch.data)
				c.evict(k)
			}
			c.mu.Unlock()
			close(ch.done)
			return ch, ch.err
		}
		ch.used = c.tick
		c.mu.Unlock()
		select {
		case <-ch.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if ch.err != nil && ctx.Err() == nil && errors.Is(ch.err, context.Canceled) {
			continue
		}
		return ch, ch.err
	}
}

// evict drops the least recently used pieces, other than keep, until the
// kept ones fit relayChunkCache. Under c.mu.
func (c *chunkCache) evict(keep int64) {
	for c.bytes > relayChunkCache {
		victim, oldest := int64(-1), uint64(0)
		for k, ch := range c.chunks {
			if k != keep && ch.ready && (victim < 0 || ch.used < oldest) {
				victim, oldest = k, ch.used
			}
		}
		if victim < 0 {
			return
		}
		c.bytes -= len(c.chunks[victim].data)
		delete(c.chunks, victim)
	}
}

// fetchChunk reads piece k of e's stream into ch: one bounded range
// request, read whole.
func fetchChunk(ctx context.Context, e *relayEntry, header http.Header, k int64, ch *relayChunk) {
	start := k * relayChunkSize
	in := http.Header{"Range": {fmt.Sprintf("bytes=%d-%d", start, start+relayChunkSize-1)}}
	resp, err := fetchUpstream(ctx, e.client, http.MethodGet, e.upstream.String(), header, in)
	if err != nil {
		ch.err = err
		return
	}
	defer resp.Body.Close()
	switch {
	case strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "mpegurl"), isPlaylistName(resp.Request.URL.Path):
		ch.err = errNoChunks
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		ch.status, ch.total = resp.StatusCode, -1
		if t, ok := strings.CutPrefix(resp.Header.Get("Content-Range"), "bytes */"); ok {
			if n, err := strconv.ParseInt(t, 10, 64); err == nil {
				ch.total = n
			}
		}
	case resp.StatusCode != http.StatusPartialContent:
		if resp.StatusCode == http.StatusOK {
			ch.err = errNoChunks
		} else {
			ch.err = fmt.Errorf("upstream answered %d", resp.StatusCode)
		}
	default:
		first, last, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if !ok || total < 0 {
			ch.err = errNoChunks
			return
		}
		if first != start || last < first || last-first >= relayChunkSize || (last != start+relayChunkSize-1 && last != total-1) {
			ch.err = fmt.Errorf("upstream answered bytes %d-%d for piece at %d", first, last, start)
			return
		}
		data := make([]byte, last-first+1)
		if _, err := io.ReadFull(resp.Body, data); err != nil {
			ch.err = err
			return
		}
		if start == 0 && startsPlaylist(data) {
			ch.err = errNoChunks // the plain relay rewrites it
			return
		}
		ch.data, ch.total = data, total
		ch.header = http.Header{}
		for _, h := range []string{"Content-Type", "Last-Modified", "ETag"} {
			if v := resp.Header.Get(h); v != "" {
				ch.header.Set(h, v)
			}
		}
	}
}

// serveChunks answers a GET of e's own stream from its pieces. It reports
// false, having written nothing, for a request it leaves to the plain
// relay: a HEAD, an If-Range, a suffix or multiple range, or an upstream
// that can't be read in pieces.
func (r *Relay) serveChunks(w http.ResponseWriter, req *http.Request, e *relayEntry, header http.Header) bool {
	if req.Method != http.MethodGet || req.Header.Get("If-Range") != "" {
		return false
	}
	first, last, ranged, ok := parseByteRange(req.Header.Get("Range"))
	if !ok {
		return false
	}
	ctx := req.Context()
	// A piece is read whole even if its asker leaves: it is pulled by
	// then anyway, and its connection is kept for the next.
	// It waits first for a conversion of the same stream to pause
	// (relay_yield.go).
	key := e.upstream.String()
	fetch := func(ctx context.Context, k int64, ch *relayChunk) {
		r.yieldTo(ctx, key)
		if err := ctx.Err(); err != nil {
			ch.err = err
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), relayChunkWait)
		defer cancel()
		fetchChunk(ctx, e, header, k, ch)
	}
	ch, err := e.chunks.get(ctx, first/relayChunkSize, fetch)
	switch {
	case errors.Is(err, errNoChunks):
		return false
	case err != nil:
		if ctx.Err() == nil {
			r.log.Warn("relay: upstream request failed", "source", e.sourceID, "err", redactText(err.Error()))
		}
		w.WriteHeader(http.StatusBadGateway)
		return true
	}
	total := ch.total
	if ch.status == http.StatusRequestedRangeNotSatisfiable || first >= total {
		if total >= 0 {
			w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(total, 10))
		}
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return true
	}
	if last < 0 || last >= total {
		last = total - 1
	}
	copyMediaHeaders(w.Header(), ch.header, "")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Length", strconv.FormatInt(last-first+1, 10))
	status := http.StatusOK
	if ranged {
		status = http.StatusPartialContent
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", first, last, total))
	}
	w.WriteHeader(status)
	for off := first; off <= last; {
		k := off / relayChunkSize
		if k != first/relayChunkSize || off != first {
			if ch, err = e.chunks.get(ctx, k, fetch); err != nil {
				return true // a short answer: FFmpeg sees the read fail
			}
		}
		base := k * relayChunkSize
		from, to := off-base, min(int64(len(ch.data)), last-base+1)
		if from >= to {
			return true
		}
		if _, err := w.Write(ch.data[from:to]); err != nil {
			return true
		}
		off = base + to
	}
	return true
}

// parseByteRange reads a request's Range: none (the whole), "bytes=N-"
// (last -1) or "bytes=N-M". ok is false for any other.
func parseByteRange(v string) (first, last int64, ranged, ok bool) {
	if v == "" {
		return 0, -1, false, true
	}
	spec, found := strings.CutPrefix(v, "bytes=")
	a, b, dash := strings.Cut(strings.TrimSpace(spec), "-")
	if !found || !dash || a == "" || strings.Contains(b, ",") {
		return 0, 0, false, false
	}
	first, err := strconv.ParseInt(a, 10, 64)
	if err != nil || first < 0 {
		return 0, 0, false, false
	}
	if b == "" {
		return first, -1, true, true
	}
	last, err = strconv.ParseInt(b, 10, 64)
	if err != nil || last < first {
		return 0, 0, false, false
	}
	return first, last, true, true
}

// parseContentRange reads "bytes A-B/T" (T -1 when "*").
func parseContentRange(v string) (first, last, total int64, ok bool) {
	rest, found := strings.CutPrefix(v, "bytes ")
	span, t, slash := strings.Cut(rest, "/")
	a, b, dash := strings.Cut(span, "-")
	if !found || !slash || !dash {
		return 0, 0, 0, false
	}
	var err1, err2, err3 error
	first, err1 = strconv.ParseInt(a, 10, 64)
	last, err2 = strconv.ParseInt(b, 10, 64)
	total = -1
	if t != "*" {
		total, err3 = strconv.ParseInt(t, 10, 64)
	}
	return first, last, total, err1 == nil && err2 == nil && err3 == nil
}
