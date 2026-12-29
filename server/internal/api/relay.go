package api

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

// The relay.
//
// FFmpeg and ffprobe never get a source's URL. They would follow its
// redirects anywhere (loopback, the LAN, a cloud metadata address), and
// its credentials (an Xtream password in the path, a Jellyfin key in a
// header) would sit in their argv for any local process to read. Instead
// the server listens on 127.0.0.1, on a port of its own choosing, and the
// playback package is given only relay URLs:
//
//	http://127.0.0.1:PORT/relay/{token}/0/media.mkv
//
// The token is random and unguessable, and maps in memory to the source's
// stream client (sourceNet.streams), the upstream URL and its headers. A
// request is made through that client, so every hop's address is checked
// at connect time and every redirect is checked before it is followed;
// FFmpeg sees no redirect, only the final answer. Range and If-Range are
// forwarded, except to a playlist, and except for a thumbnail's token,
// whose stream is read in bounded pieces (relay_chunks.go). The token lives as long as the playback session it was made
// for and is revoked when it ends.
//
// An HLS upstream is a playlist that names further URLs (variants,
// segments, keys). The relay rewrites every URI in a playlist it passes
// on into a relay URL for the same token, the absolute upstream URL
// carried in the path with an HMAC over (token, URL) from a per-process
// key, so FFmpeg can't be steered to a URL no playlist named, and each of
// those requests goes through the same client. Every 2xx playlist is
// rewritten: a part of one (a 206 to FFmpeg's "Range: bytes=0-") would
// name upstream URLs FFmpeg then read itself, so a playlist is fetched
// without Range, and a part that isn't the whole is a 502. A URI that
// isn't http(s) becomes a relay URL that is always 404. Only a 2xx answer's
// body reaches FFmpeg: of a 4xx or 5xx it gets the status alone, and
// anything else (a redirect that names no target, which the client hands
// back as an answer) is a 502. The source's
// headers are sent only to the stream's own origin, the request's and
// every redirect's (the stream client drops them on a redirect to another
// origin); a segment on another host gets the User-Agent alone.
//
// Behind all that, the relay is also the HTTP proxy of the FFmpeg and
// ffprobe processes it feeds (Env, and the recorder's -http_proxy): a
// request one of them makes for any other address comes here too, where it
// is refused and logged, rather than going out unchecked.

// maxRelayPlaylist bounds a playlist the relay reads to rewrite.
const maxRelayPlaylist = 16 << 20

// relayPrefix is the relay's path.
const relayPrefix = "/relay/"

// Relay serves upstream media to FFmpeg on a loopback port.
type Relay struct {
	ln   net.Listener
	srv  *http.Server
	base string
	mac  []byte
	log  *slog.Logger

	mu      sync.Mutex
	entries map[string]*relayEntry
	// reads is the upstreams conversions are reading now, by URL, which
	// seek-bar thumbnails of the same stream wait behind
	// (relay_yield.go). Under mu.
	reads map[string]*upstreamReads
}

type relayEntry struct {
	client   *http.Client
	upstream *url.URL
	header   http.Header
	// pinned keeps reads on the upstream's origin: a source.Stream.Remote
	// is a stream the source relays from a host this server can't (and
	// mustn't) reach, so a URL its playlist names elsewhere is refused
	// rather than fetched. Its client refuses redirects off the origin
	// too (see pinnedClient).
	pinned bool
	// sourceID is for logs.
	sourceID string
	// live: a channel's stream, handed on from a picture it can be
	// decoded from (liveTap). tap is the latest read of it; share, set by
	// Relay.share for a probe, lets the next read take a second reader
	// after its first. Under Relay.mu.
	live  bool
	tap   *liveTap
	share bool
	// hold: the stream's first whole-body read is held for the next
	// (relay_hold.go); held is that read once it has started. Both are
	// guarded by Relay.mu.
	hold bool
	held *heldRead
	// busy: the upstream refused the stream because every connection
	// it may open for it is in use (upstreamBusy); onBusy, if set, is
	// called once when it does. Both under Relay.mu.
	busy   bool
	onBusy func()
	// chunks, for a token that makes seek-bar thumbnails, reads the
	// stream in bounded, cached pieces (relay_chunks.go); nil for every
	// other token.
	chunks *chunkCache
}

// NewRelay listens on an ephemeral loopback port and serves the relay
// there until Close.
func NewRelay(log *slog.Logger) (*Relay, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	rand.Read(key)
	r := &Relay{ln: ln, base: "http://" + ln.Addr().String(), mac: key, log: log, entries: map[string]*relayEntry{},
		reads: map[string]*upstreamReads{}}
	r.srv = &http.Server{
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	go r.srv.Serve(ln)
	return r, nil
}

// Policy is the URL policy for the playback Manager and Prober: the
// relay's own address, and nothing else on loopback, is allowed.
func (r *Relay) Policy() source.URLPolicy {
	return source.URLPolicy{AllowHosts: []string{r.ln.Addr().String()}}
}

// Env is the environment for the FFmpeg and ffprobe processes that read
// from the relay (playback.Config.Env, Prober.Env): the relay as their
// HTTP proxy for every host, so they can fetch nothing past it.
func (r *Relay) Env() []string {
	return []string{"http_proxy=" + r.base, "no_proxy="}
}

// Close stops serving and drops every token.
func (r *Relay) Close() error {
	r.mu.Lock()
	var held []*heldRead
	for _, e := range r.entries {
		if h := takeHeld(e); h != nil {
			held = append(held, h)
		}
	}
	clear(r.entries)
	r.mu.Unlock()
	for _, h := range held {
		h.close()
	}
	return r.srv.Close()
}

// add makes a token for reading s through client. It returns the stream
// as FFmpeg should read it (the relay URL, no headers), the token (a
// secret to redact from logs) and a function that revokes it.
func (r *Relay) add(sourceID string, client *http.Client, s source.Stream) (source.Stream, string, func(), error) {
	return r.addEntry(sourceID, client, s, false)
}

// addChunked is add for a token that only makes seek-bar thumbnails: its
// stream is read from the upstream in bounded pieces, kept for the
// token's other reads (relay_chunks.go), never with an open-ended range.
// A playlist or a live stream is read as add reads it.
func (r *Relay) addChunked(sourceID string, client *http.Client, s source.Stream) (source.Stream, string, func(), error) {
	return r.addEntry(sourceID, client, s, true)
}

func (r *Relay) addEntry(sourceID string, client *http.Client, s source.Stream, chunked bool) (source.Stream, string, func(), error) {
	u, err := url.Parse(s.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return source.Stream{}, "", nil, errors.New("relay: not an http(s) URL")
	}
	token := id.Token(32)
	if s.Remote {
		client = pinnedClient(client)
	}
	r.mu.Lock()
	live := s.Live && s.Container != "hls" && !isPlaylistName(u.Path)
	e := &relayEntry{client: client, upstream: u, header: s.Header.Clone(), pinned: s.Remote, sourceID: sourceID, live: live}
	if chunked && !s.Live && !s.Sequential && s.Container != "hls" && !isPlaylistName(u.Path) {
		e.chunks = newChunkCache()
	}
	r.entries[token] = e
	r.mu.Unlock()
	out := s
	out.URL = r.base + relayPrefix + token + "/0/media" + mediaExt(u.Path)
	out.Header = nil
	revoke := func() {
		r.mu.Lock()
		e := r.entries[token]
		h := takeHeld(e)
		delete(r.entries, token)
		var t *liveTap
		if e != nil {
			t, e.tap = e.tap, nil
		}
		r.mu.Unlock()
		if t != nil {
			t.close()
		}
		if h != nil {
			h.close()
		}
	}
	return out, token, revoke, nil
}

// UpstreamTimes reports when the latest read of a channel's stream, the
// relay URL s, reached each step (playback.Prober.Upstream): ask it
// once the probe has read it.
func (r *Relay) UpstreamTimes(s source.Stream) (playback.UpstreamTimes, bool) {
	e, _, _, ok := r.target(strings.TrimPrefix(s.URL, r.base))
	if !ok || !strings.HasPrefix(s.URL, r.base+relayPrefix) {
		return playback.UpstreamTimes{}, false
	}
	r.mu.Lock()
	t := e.tap
	r.mu.Unlock()
	if t == nil {
		return playback.UpstreamTimes{}, false
	}
	return t.upstreamTimes(), true
}

// share lets token's next read of its channel take a second reader: the
// reader after the probe about to run (the ingest) starts where the probe
// did, with what it read, on the same connection (liveTap).
func (r *Relay) share(token string) {
	r.mu.Lock()
	if e := r.entries[token]; e != nil && e.live {
		e.share = true
	}
	r.mu.Unlock()
}

// retarget points token at s for the reads that follow, keeping the
// client it was made with: a catch-up program opened again at another
// minute (see playCatchup). It fails if s isn't http(s) or the token has
// been revoked.
func (r *Relay) retarget(token string, s source.Stream) error {
	u, err := url.Parse(s.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("relay: not an http(s) URL")
	}
	r.mu.Lock()
	e, ok := r.entries[token]
	if !ok {
		r.mu.Unlock()
		return errors.New("relay: token revoked")
	}
	// The same target again (a catch-up session's first run reopens
	// what was probed) keeps the entry, and the read it holds.
	if u.String() == e.upstream.String() && sameHeader(s.Header, e.header) {
		r.mu.Unlock()
		return nil
	}
	// A read held from the old target is of no use to the new one.
	h := takeHeld(e)
	r.entries[token] = &relayEntry{client: e.client, upstream: u, header: s.Header.Clone(), pinned: e.pinned, sourceID: e.sourceID}
	r.mu.Unlock()
	if h != nil {
		h.close()
	}
	return nil
}

// sameHeader reports whether a and b hold the same fields and values; nil
// and empty are the same.
func sameHeader(a, b http.Header) bool {
	return maps.EqualFunc(a, b, slices.Equal[[]string])
}

var extPattern = regexp.MustCompile(`^\.[a-z0-9]{1,5}$`)

// mediaExt is p's extension if it looks like one (".mkv", ".m3u8"), so
// FFmpeg's format guess and ffprobe's HLS check see it; never anything
// else of the upstream path.
func mediaExt(p string) string {
	if ext := strings.ToLower(path.Ext(p)); extPattern.MatchString(ext) {
		return ext
	}
	return ""
}

func (r *Relay) sign(token, raw string) string {
	m := hmac.New(sha256.New, r.mac)
	m.Write([]byte(token + "\x00" + raw))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:16])
}

// childURL is the relay URL for raw, a URI a playlist read for token named.
func (r *Relay) childURL(token string, raw *url.URL) string {
	s := raw.String()
	return r.base + relayPrefix + token + "/" + r.sign(token, s) + "." + base64.RawURLEncoding.EncodeToString([]byte(s)) +
		"/media" + mediaExt(raw.Path)
}

// target finds what a relay path names: the entry and the upstream URL.
func (r *Relay) target(p string) (*relayEntry, string, *url.URL, bool) {
	parts := strings.Split(strings.TrimPrefix(p, relayPrefix), "/")
	if !strings.HasPrefix(p, relayPrefix) || len(parts) != 3 {
		return nil, "", nil, false
	}
	token, ref := parts[0], parts[1]
	r.mu.Lock()
	e := r.entries[token]
	r.mu.Unlock()
	if e == nil {
		return nil, "", nil, false
	}
	if ref == "0" {
		return e, token, e.upstream, true
	}
	mac, enc, ok := strings.Cut(ref, ".")
	if !ok {
		return nil, "", nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil || !hmac.Equal([]byte(mac), []byte(r.sign(token, string(raw)))) {
		return nil, "", nil, false
	}
	u, err := url.Parse(string(raw))
	if err != nil {
		return nil, "", nil, false
	}
	return e, token, u, true
}

func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Hostname(), b.Hostname()) && urlPort(a) == urlPort(b)
}

// ServeHTTP answers FFmpeg.
func (r *Relay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	// A proxied request (see Env) names its host in the request line.
	if h := req.URL.Host; h != "" && h != r.ln.Addr().String() {
		r.log.Warn("relay: refused a request for another host", "host", h)
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	e, token, target, ok := r.target(req.URL.Path)
	if !ok {
		http.NotFound(w, req)
		return
	}
	if e.pinned && !sameOrigin(target, e.upstream) {
		r.log.Warn("relay: refused a remote stream's URL on another host", "source", e.sourceID)
		http.NotFound(w, req)
		return
	}
	header := http.Header{}
	if sameOrigin(target, e.upstream) {
		header = e.header.Clone()
	} else if ua := e.header.Get("User-Agent"); ua != "" {
		header.Set("User-Agent", ua)
	}
	if target == e.upstream && r.serveHeld(w, req, e, token, header) {
		return
	}
	if target == e.upstream && e.chunks != nil && r.serveChunks(w, req, e, header) {
		return
	}
	in := req.Header
	if isPlaylistName(target.Path) {
		in = nil
	}
	// A channel's own stream is read once for its first two readers
	// (liveTap): the second joins the first's read, if it still may.
	tapping, share := false, false
	if target == e.upstream && e.live && req.Method == http.MethodGet && tapRange(req.Header.Get("Range")) {
		r.mu.Lock()
		t := e.tap
		r.mu.Unlock()
		if t != nil {
			if rd, ok := t.attach(); ok {
				t.serve(req.Context(), w, rd)
				return
			}
		}
		r.mu.Lock()
		tapping, share, e.share = true, e.share, false
		r.mu.Unlock()
	}
	asked := time.Now()
	ctx, cancel := req.Context(), context.CancelFunc(func() {})
	stopEarly := func() bool { return true }
	if tapping {
		// The read outlives this request, for the reader after it; until
		// the provider answers, it ends with the request.
		ctx, cancel = context.WithCancel(context.Background())
		stopEarly = context.AfterFunc(req.Context(), cancel)
		in = nil
	}
	resp, err := fetchUpstream(ctx, e.client, req.Method, target.String(), header, in)
	answered := time.Now()
	if !stopEarly() && err == nil {
		resp.Body.Close()
		err = req.Context().Err()
	}
	if err != nil {
		cancel()
		if req.Context().Err() == nil {
			r.log.Warn("relay: upstream request failed", "source", e.sourceID, "err", redactText(err.Error()))
		}
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	owned := true // resp and ctx end with this request, unless a tap took them
	defer func() {
		if owned {
			resp.Body.Close()
			cancel()
		}
	}()
	body := bufio.NewReader(resp.Body)
	if target == e.upstream && (resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusTooManyRequests) {
		peek, _ := body.Peek(maxBusyAnswer)
		if upstreamBusy(resp.StatusCode, peek) {
			r.markBusy(token, e)
		}
	}
	if resp.StatusCode/100 != 2 {
		r.serveRefusal(w, e, resp)
		return
	}
	if req.Method == http.MethodGet && isPlaylist(resp, body) {
		if resp.StatusCode == http.StatusPartialContent && !wholeBody(resp.Header.Get("Content-Range")) {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		r.servePlaylist(w, token, resp.Request.URL, body)
		return
	}
	if tapping && resp.StatusCode == http.StatusOK && resp.ContentLength < 0 {
		owned = false
		t := newLiveTap(resp, struct {
			io.Reader
			io.Closer
		}{body, resp.Body}, cancel, share, asked, answered)
		r.mu.Lock()
		revoked := r.entries[token] != e
		if !revoked {
			e.tap = t // an earlier one closes as its readers leave
		}
		r.mu.Unlock()
		rd, ok := t.attach()
		if revoked || !ok {
			t.close()
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		t.serve(req.Context(), w, rd)
		return
	}
	if tapping {
		// Not a live stream after all: it ends with this request.
		stop := context.AfterFunc(req.Context(), cancel)
		defer stop()
	}
	copyMediaHeaders(w.Header(), resp.Header, "")
	w.WriteHeader(resp.StatusCode)
	var src io.Reader = body
	if target == e.upstream && e.chunks == nil && !e.live && req.Method == http.MethodGet {
		reading, done := r.reading(target.String(), body)
		defer done()
		src = reading
	}
	io.Copy(w, src)
}

// serveRefusal answers FFmpeg for an upstream answer that isn't a 2xx,
// without its body: FFmpeg reads the body of any status under 400 as the
// stream, and that body would skip what a 2xx one goes through.
func (r *Relay) serveRefusal(w http.ResponseWriter, e *relayEntry, resp *http.Response) {
	status := resp.StatusCode
	if status < 400 || status > 599 {
		r.log.Warn("relay: upstream answered with neither media nor an error", "source", e.sourceID, "status", status)
		status = http.StatusBadGateway
	}
	if v := resp.Header.Get("Content-Range"); v != "" && status == http.StatusRequestedRangeNotSatisfiable {
		w.Header().Set("Content-Range", v)
	}
	w.WriteHeader(status)
}

// A busy channel.
//
// Dispatcharr refuses a channel's stream when every feed of it is at its
// connection limit, after its own retries: 503 with a JSON error that
// says "maximum connection limits reached" (and how long it "waited"). A
// user over their stream limit gets 429, "Stream limit exceeded". The
// relay notes either refusal of a token's stream, so that a play can say
// the channel is busy rather than that it couldn't be read.

// maxBusyAnswer bounds what of a refusal's body is read to recognize it.
const maxBusyAnswer = 4096

// upstreamBusy reports whether an upstream answer with status and the
// start of body says every connection for the stream is in use.
func upstreamBusy(status int, body []byte) bool {
	var v struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &v) != nil {
		return false
	}
	msg := strings.ToLower(v.Error)
	switch status {
	case http.StatusServiceUnavailable:
		return strings.Contains(msg, "connection limit")
	case http.StatusTooManyRequests:
		return strings.Contains(msg, "stream limit")
	}
	return false
}

// markBusy notes that e, token's entry, was refused as busy.
func (r *Relay) markBusy(token string, e *relayEntry) {
	r.mu.Lock()
	var call func()
	if r.entries[token] == e && !e.busy {
		e.busy = true
		call, e.onBusy = e.onBusy, nil
	}
	r.mu.Unlock()
	r.log.Info("relay: upstream says every connection for the stream is in use", "source", e.sourceID)
	if call != nil {
		call()
	}
}

// whenBusy calls f once token's stream is refused as busy (at once if it
// has been), until the returned function is called.
func (r *Relay) whenBusy(token string, f func()) (stop func()) {
	r.mu.Lock()
	e := r.entries[token]
	if e == nil {
		r.mu.Unlock()
		return func() {}
	}
	if e.busy {
		r.mu.Unlock()
		f()
		return func() {}
	}
	e.onBusy = f
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		if r.entries[token] == e {
			e.onBusy = nil
		}
		r.mu.Unlock()
	}
}

// servePlaylist rewrites a playlist's URIs into relay URLs.
func (r *Relay) servePlaylist(w http.ResponseWriter, token string, base *url.URL, body io.Reader) {
	b, err := io.ReadAll(io.LimitReader(body, maxRelayPlaylist+1))
	if err != nil || len(b) > maxRelayPlaylist {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	out := rewriteURIs(string(b), func(uri string) string {
		u, err := base.Parse(uri)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			// file:, data: (which can hold a playlist of its own) and
			// the rest: FFmpeg may open none of them, and gets a 404.
			return r.base + relayPrefix + "refused"
		}
		return r.childURL(token, u)
	})
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Write([]byte(out))
}

// errOffOrigin is a pinned client's refusal of a redirect to another origin.
var errOffOrigin = errors.New("redirected to another host")

// pinnedClient is client, refusing any redirect off the first request's
// origin (scheme, host and port), for a source.Stream.Remote: its source
// relays it, and a redirect elsewhere points at a host this server can't
// reach and must not try. Redirects within the origin are checked by
// client's own rules.
func pinnedClient(client *http.Client) *http.Client {
	c := *client
	next := client.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !sameOrigin(req.URL, via[0].URL) {
			return errOffOrigin
		}
		if next != nil {
			return next(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &c
}

// fetchUpstream requests raw through client with header, forwarding
// Range and If-Range from in and nothing else.
func fetchUpstream(ctx context.Context, client *http.Client, method, raw string, header, in http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, raw, nil)
	if err != nil {
		return nil, err
	}
	for k, vs := range header {
		for _, v := range vs {
			if !strings.ContainsAny(k+v, "\r\n") {
				req.Header.Add(k, v)
			}
		}
	}
	for _, k := range []string{"Range", "If-Range"} {
		if v := in.Get(k); v != "" {
			req.Header.Set(k, v)
		}
	}
	return client.Do(req)
}

// tapRange reports whether a request's Range lets it share a live
// channel's read: none, or the whole stream (FFmpeg asks "bytes=0-").
func tapRange(v string) bool {
	return v == "" || v == "bytes=0-"
}

// mediaHeaders are the response headers passed on from an upstream.
var mediaHeaders = []string{"Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified", "ETag"}

// copyMediaHeaders passes on src's media headers, and its Content-Type
// only if it is a media type (mediaType), else fallback or
// application/octet-stream: an upstream never chooses text/html or
// anything else a browser would run on this server's origin.
func copyMediaHeaders(dst, src http.Header, fallback string) {
	for _, k := range mediaHeaders {
		if v := src.Get(k); v != "" {
			dst.Set(k, v)
		}
	}
	ct := src.Get("Content-Type")
	if mt := mediaType(ct); mt == "" || mt == "application/octet-stream" {
		ct = cmp.Or(fallback, "application/octet-stream")
	}
	dst.Set("Content-Type", ct)
}

// mediaType is ct's media type if media may be served as it, else "".
func mediaType(ct string) string {
	mt, _, err := mime.ParseMediaType(ct)
	switch {
	case err != nil:
		return ""
	case strings.HasPrefix(mt, "video/"), strings.HasPrefix(mt, "audio/"),
		mt == "application/octet-stream", mt == "application/vnd.apple.mpegurl", mt == "application/x-mpegurl":
		return mt
	}
	return ""
}

// wholeBody reports whether a Content-Range is the whole body: bytes 0
// to the last of a known length.
func wholeBody(cr string) bool {
	rest, ok := strings.CutPrefix(cr, "bytes 0-")
	if !ok {
		return false
	}
	last, total, ok := strings.Cut(rest, "/")
	l, err1 := strconv.ParseInt(last, 10, 64)
	t, err2 := strconv.ParseInt(total, 10, 64)
	return ok && err1 == nil && err2 == nil && l == t-1
}

// isPlaylistName reports whether p names a playlist.
func isPlaylistName(p string) bool {
	ext := mediaExt(p)
	return ext == ".m3u8" || ext == ".m3u"
}

// isPlaylist reports whether resp is an HLS playlist: by its type or name,
// or by its first bytes.
func isPlaylist(resp *http.Response, body *bufio.Reader) bool {
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "mpegurl") {
		return true
	}
	if isPlaylistName(resp.Request.URL.Path) {
		return true
	}
	head, _ := body.Peek(512)
	return startsPlaylist(head)
}

// startsPlaylist reports whether a body that starts with head is an HLS
// playlist. A byte-order mark or blank lines may come first.
func startsPlaylist(head []byte) bool {
	head = bytes.TrimLeft(bytes.TrimPrefix(head, []byte("\xef\xbb\xbf")), " \t\r\n")
	return bytes.HasPrefix(head, []byte("#EXTM3U"))
}

// rewriteURIs passes every URI in an HLS playlist (URI lines and URI
// attributes of tags) through rewrite. It reads the playlist as FFmpeg's
// HLS demuxer does, which is who reads the result: a line ends at \n, \r
// or NUL, and a tag's attributes are FFmpeg's key=value list, where a value
// may be quoted (with backslash escapes) or not. Any reading that differed
// would leave a URI FFmpeg opens itself, past the relay and its guard.
func rewriteURIs(s string, rewrite func(string) string) string {
	lines := strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' || r == 0 })
	for i, line := range lines {
		t := strings.TrimSpace(line)
		switch {
		case t == "":
		case strings.HasPrefix(t, "#"):
			lines[i] = rewriteAttrs(line, rewrite)
		default:
			lines[i] = rewrite(t)
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// rewriteAttrs rewrites the URI attributes of a tag line, parsing its
// attribute list (after the first colon) as FFmpeg's ff_parse_key_value
// does, and writes each rewritten value quoted.
func rewriteAttrs(line string, rewrite func(string) string) string {
	colon := strings.IndexByte(line, ':')
	if colon < 0 {
		return line
	}
	var out strings.Builder
	out.WriteString(line[:colon+1])
	s, p, last := line, colon+1, colon+1
	isSpace := func(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r' }
	for {
		for p < len(s) && (isSpace(s[p]) || s[p] == ',') {
			p++
		}
		if p >= len(s) {
			break
		}
		eq := strings.IndexByte(s[p:], '=')
		if eq < 0 {
			break
		}
		key := s[p : p+eq]
		p += eq + 1
		vstart := p
		var val strings.Builder
		if p < len(s) && s[p] == '"' {
			p++
			for p < len(s) && s[p] != '"' {
				if s[p] == '\\' {
					if p+1 >= len(s) {
						break
					}
					val.WriteByte(s[p+1])
					p += 2
					continue
				}
				val.WriteByte(s[p])
				p++
			}
			if p < len(s) && s[p] == '"' {
				p++
			}
		} else {
			for p < len(s) && !isSpace(s[p]) && s[p] != ',' {
				val.WriteByte(s[p])
				p++
			}
		}
		if key == "URI" {
			out.WriteString(s[last:vstart])
			out.WriteString(`"` + rewrite(val.String()) + `"`)
			last = p
		}
	}
	out.WriteString(s[last:])
	return out.String()
}
