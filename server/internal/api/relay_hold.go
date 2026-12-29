package api

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Holding the first read for the next one.
//
// A catch-up program is read twice as it starts: ffprobe reads its first
// seconds, then FFmpeg opens it again from the start. A provider's
// archive can be slow to open and comes no faster than it plays, so a
// second open can cost as much as the first, and the two together can
// outlast the ticket's 30 s (a 502). For a token made with hold, the relay reads the
// first whole-body request's upstream into a buffer, keeps reading it
// for holdFor after that reader leaves, and gives the next whole-body
// request the same bytes from the start and then the rest as it comes:
// one open, and FFmpeg starts on what the probe already waited for.

// holdMax bounds what a held read buffers ahead of its reader: about
// 25 s of a 5 Mb/s broadcast. The upstream waits (TCP) while it is full.
var holdMax = 16 << 20

// holdFor is how long a held read waits for its second reader once the
// first has left.
var holdFor = 15 * time.Second

// attachWait is how long a read waits for the held read's first reader
// to be seen leaving.
const attachWait = 2 * time.Second

// holdChunk is one upstream read.
const holdChunk = 64 << 10

// heldRead is one upstream response shared by at most two readers, one
// after the other: the first (the probe) reads from the start without
// consuming, and the second (FFmpeg) reads from the start and consumes.
type heldRead struct {
	status int
	header http.Header
	cancel context.CancelFunc

	mu   sync.Mutex
	cond *sync.Cond
	buf  []byte
	base int64 // the offset of buf[0]: what the second reader consumed
	// eof: the upstream body ended (err nil) or failed.
	eof    bool
	closed bool // canceled: nobody else may read it
	// reading: a reader is attached; taken: the second reader came.
	reading bool
	taken   bool
	timer   *time.Timer
	// join scans the start of the read for a picture with its parameter
	// sets (tsJoin, used only to look: the bytes are handed on as they
	// came); start is its verdict once known, and read the bytes read.
	join  tsJoin
	start int
	read  int64
	// asked is when the upstream was asked, answered when its headers
	// came, firstByte when its body began and decided when start became
	// known: an archive's open, for the logs.
	asked, answered, firstByte, decided time.Time
}

func newHeldRead(resp *http.Response, body io.Reader, cancel context.CancelFunc, asked time.Time) *heldRead {
	h := &heldRead{status: resp.StatusCode, header: resp.Header.Clone(), cancel: cancel, asked: asked, answered: time.Now()}
	h.cond = sync.NewCond(&h.mu)
	go h.fill(body, resp.Body)
	return h
}

// scan feeds the read's next bytes to its start scan; under h.mu.
func (h *heldRead) scan(b []byte) {
	if h.firstByte.IsZero() && len(b) > 0 {
		h.firstByte = time.Now()
	}
	h.read += int64(len(b))
	if h.start != startPending {
		return
	}
	h.join.feed(b)
	if v := h.join.verdict(); v != startPending {
		h.start, h.decided = v, time.Now()
		h.join = tsJoin{} // let go of what it kept
	}
}

// fill reads the upstream into buf, waiting while buf holds holdMax
// bytes its reader hasn't consumed.
func (h *heldRead) fill(body io.Reader, closer io.Closer) {
	defer closer.Close()
	chunk := make([]byte, holdChunk)
	for {
		h.mu.Lock()
		for !h.closed && len(h.buf) >= holdMax {
			h.cond.Wait()
		}
		closed := h.closed
		h.mu.Unlock()
		if closed {
			return
		}
		n, err := body.Read(chunk)
		h.mu.Lock()
		h.buf = append(h.buf, chunk[:n]...)
		h.scan(chunk[:n])
		if err != nil {
			h.eof = true
			if h.start == startPending {
				h.start, h.decided = startUnknown, time.Now()
			}
		}
		h.cond.Broadcast()
		h.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// attach makes the caller this read's next reader: the first, or the
// second if the first has left within holdFor. It reports false when the
// read can't be given (in use, already given twice, or canceled).
func (h *heldRead) attach() (second bool, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	// The first reader may have gone (ffprobe exited) before the relay
	// has seen its connection close.
	if h.reading && !h.taken && !h.closed {
		late := time.AfterFunc(attachWait, func() {
			h.mu.Lock()
			h.cond.Broadcast()
			h.mu.Unlock()
		})
		for start := time.Now(); h.reading && !h.closed && time.Since(start) < attachWait; {
			h.cond.Wait()
		}
		late.Stop()
	}
	if h.closed || h.reading || h.taken {
		return false, false
	}
	if h.timer != nil {
		h.timer.Stop()
		h.timer = nil
		h.taken = true
	}
	h.reading = true
	return h.taken, true
}

// serve copies the read to w from its start. The second reader consumes
// what it copies; when it leaves, the read is done. When the first
// leaves, the read waits holdFor for the second, then gives up (drop).
func (h *heldRead) serve(w http.ResponseWriter, ctx context.Context, second bool, drop func()) {
	copyMediaHeaders(w.Header(), h.header, "")
	w.WriteHeader(h.status)
	stop := context.AfterFunc(ctx, func() {
		h.mu.Lock()
		h.cond.Broadcast()
		h.mu.Unlock()
	})
	defer stop()
	var off int64
	consume := second
	for {
		h.mu.Lock()
		for off-h.base >= int64(len(h.buf)) && !h.eof && !h.closed && ctx.Err() == nil {
			if !consume && len(h.buf) >= holdMax {
				// The first reader wants more than a hold keeps: it reads
				// on as the only one, and nothing is held after it.
				consume = true
				h.taken = true
				h.buf, h.base = nil, off
				h.cond.Broadcast()
				continue
			}
			h.cond.Wait()
		}
		if h.closed || ctx.Err() != nil || off-h.base >= int64(len(h.buf)) {
			h.mu.Unlock()
			break
		}
		part := h.buf[off-h.base:]
		h.mu.Unlock()
		n, err := w.Write(part)
		off += int64(n)
		if consume {
			h.mu.Lock()
			if h.closed { // during the write: buf is gone
				h.mu.Unlock()
				break
			}
			h.buf = h.buf[off-h.base:]
			h.base = off
			h.cond.Broadcast()
			h.mu.Unlock()
		}
		if err != nil {
			break
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	h.mu.Lock()
	h.reading = false
	h.cond.Broadcast()
	if consume || h.closed {
		h.mu.Unlock()
		drop()
		return
	}
	h.timer = time.AfterFunc(holdFor, drop)
	h.mu.Unlock()
}

// close cancels the upstream read and wakes everything waiting on it.
func (h *heldRead) close() {
	h.mu.Lock()
	h.closed = true
	if h.timer != nil {
		h.timer.Stop()
		h.timer = nil
	}
	h.buf = nil
	h.cond.Broadcast()
	h.mu.Unlock()
	h.cancel()
}

// wholeRange reports whether a request's Range asks for the whole body
// (none, or "bytes=0-"), the only kind a held read answers.
func wholeRange(in http.Header) bool {
	rg := strings.TrimSpace(in.Get("Range"))
	return (rg == "" || rg == "bytes=0-") && in.Get("If-Range") == ""
}

// hold makes token's first whole-body read of its stream be held for
// the next one (see heldRead). It does nothing for a revoked token.
func (r *Relay) hold(token string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[token]; ok {
		e.hold = true
	}
}

// dropHeld ends token's held read h, if it is still the token's, and
// stops holding the token's later reads: they go upstream as usual.
func (r *Relay) dropHeld(token string, h *heldRead) {
	r.mu.Lock()
	if e := r.entries[token]; e != nil && e.held == h {
		e.held, e.hold = nil, false
	}
	r.mu.Unlock()
	h.close()
}

// takeHeld removes e's held read, if any, for its caller to close.
// r.mu is held.
func takeHeld(e *relayEntry) *heldRead {
	if e == nil {
		return nil
	}
	h := e.held
	e.held = nil
	return h
}

// serveHeld answers req from token's held read, starting one if there is
// none yet. It reports false when req isn't one a held read answers, and
// the caller fetches it as usual.
func (r *Relay) serveHeld(w http.ResponseWriter, req *http.Request, e *relayEntry, token string, header http.Header) bool {
	if req.Method != http.MethodGet || !wholeRange(req.Header) {
		return false
	}
	r.mu.Lock()
	if !e.hold || r.entries[token] != e {
		r.mu.Unlock()
		return false
	}
	h := e.held
	r.mu.Unlock()
	if h == nil {
		// Not begun for a playlist's name. One checkStart began is media,
		// whatever its name: a .m3u8 can redirect to MPEG-TS.
		if isPlaylistName(e.upstream.Path) {
			return false
		}
		if h, _ = r.startHeld(e, token, header, req.Header); h == nil {
			return false
		}
	}
	second, ok := h.attach()
	if !ok {
		return false
	}
	h.serve(w, req.Context(), second, func() { r.dropHeld(token, h) })
	return true
}

// startHeld starts token's held read of e, unless one has: in carries
// the request's Range, if any. It returns the read (nil if none could be
// started: the token was revoked or isn't held, the upstream failed, or
// its answer isn't a whole media body, after which the token's reads go
// upstream as usual) and the upstream's status (0 if it never answered).
func (r *Relay) startHeld(e *relayEntry, token string, header, in http.Header) (*heldRead, int) {
	asked := time.Now()
	ctx, cancel := context.WithCancel(context.Background())
	resp, err := fetchUpstream(ctx, e.client, http.MethodGet, e.upstream.String(), header, in)
	if err != nil {
		cancel()
		return nil, 0
	}
	body := bufio.NewReader(resp.Body)
	whole := resp.StatusCode == http.StatusOK ||
		resp.StatusCode == http.StatusPartialContent && strings.HasPrefix(resp.Header.Get("Content-Range"), "bytes 0-")
	if !whole || isPlaylist(resp, body) {
		// Not a whole media body (a playlist is rewritten, never
		// held): this read goes upstream again as usual, and so do
		// the token's later ones.
		resp.Body.Close()
		cancel()
		r.mu.Lock()
		e.hold = false
		r.mu.Unlock()
		return nil, resp.StatusCode
	}
	h := newHeldRead(resp, body, cancel, asked)
	r.mu.Lock()
	if cur := e.held; r.entries[token] == e && cur != nil {
		// Another read started it first: use that one.
		r.mu.Unlock()
		h.close()
		return cur, cur.status
	}
	if r.entries[token] != e || !e.hold {
		r.mu.Unlock()
		h.close()
		return nil, resp.StatusCode
	}
	e.held = h
	r.mu.Unlock()
	return h, resp.StatusCode
}

// An archive's start.
//
// A provider's archive minute can begin with pictures whose parameter
// sets (an H.264 SPS and PPS) come only much later: neither ffprobe nor
// FFmpeg can decode anything until they arrive, and a catch-up program
// whose position fell in such a minute never started (a 502 after 30 s,
// every time). checkStart opens a held stream's
// read before anything reads it and waits until its start shows whether
// it can be decoded from there, so the caller can ask for the archive
// from the minute before instead. Nothing is read twice for it: the
// probe (or FFmpeg) is the read's first reader, from its start.

// startCheck is what checkStart learned of a held stream's start.
type startCheck struct {
	// status is the upstream's (0 if it never answered).
	status int
	// start is the read's verdict (startDecodable, startNoParams,
	// startUnknown), startPending if the read couldn't be held or ctx
	// ended first.
	start int
	// answered, firstByte and decided are measured from the request.
	answered, firstByte, decided time.Duration
	// read is the bytes read when start became known.
	read int64
}

// checkStart makes token's stream held (hold), starts its read if none
// has started, and waits until the read's start is known, the read
// ends, or ctx does.
func (r *Relay) checkStart(ctx context.Context, token string) startCheck {
	r.mu.Lock()
	e, ok := r.entries[token]
	if ok {
		e.hold = true
	}
	var h *heldRead
	if ok {
		h = e.held
	}
	r.mu.Unlock()
	if !ok {
		return startCheck{}
	}
	if h == nil {
		var status int
		if h, status = r.startHeld(e, token, e.header.Clone(), nil); h == nil {
			return startCheck{status: status}
		}
	}
	stop := context.AfterFunc(ctx, func() {
		h.mu.Lock()
		h.cond.Broadcast()
		h.mu.Unlock()
	})
	defer stop()
	h.mu.Lock()
	defer h.mu.Unlock()
	for h.start == startPending && !h.closed && ctx.Err() == nil {
		h.cond.Wait()
	}
	c := startCheck{status: h.status, start: h.start, answered: h.answered.Sub(h.asked), read: h.read}
	if !h.firstByte.IsZero() {
		c.firstByte = h.firstByte.Sub(h.asked)
	}
	if !h.decided.IsZero() {
		c.decided = h.decided.Sub(h.asked)
	}
	return c
}
