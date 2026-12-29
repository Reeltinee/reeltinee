package playback

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// Channels that already play, passed through (ROADMAP). A provider's HLS
// stream a device plays as it is needs no FFmpeg: a pass session
// (StartPass) relays it, its playlists rewritten. It is a live session
// like any other (viewers share it with JoinLive, it holds one of the
// source's connections, it is reaped when nobody fetches from it) but it
// has no run: ServePlaylist fetches the stream's playlists through the
// relay URL the session was given (the API's relay, which reaches the
// provider) and names every URI in them anew, an opaque name per upstream
// URL, so no upstream URL (nor its credentials) reaches a device; and
// ServeSegment fetches a segment the first time a viewer asks for it and
// keeps it in the session's directory for the others, so the channel is
// fetched once whoever watches (and deleted once two live windows old).
// A playlist fetched in the last
// passListTTL answers again, so viewers polling together make one
// upstream request. The stream failing for passFailFor ends the session,
// as a live FFmpeg giving up does, and its viewers start again (the API
// then converts it, if passing it through fails at the start).
//
// The whole stream is passed: a master's every variant and rendition, for
// the player to choose among. The API passes a stream through only where
// its decision copies everything (Remux) and nothing limits the viewer's
// height or bitrate.

// passMaxSegment bounds a segment read: a 4K HEVC remux's 6 s segment is
// about 60 MB, so a feed sending more is refused rather than allowed to
// fill the session's disk (a variable for tests).
var passMaxSegment int64 = 256 << 20

// passKeep is how many upstream URLs a session names at most: beyond it
// the least recently used are forgotten, and their segments and playlist
// fetches with them (a variable for tests). A name is used when it is
// served, or named again as a refreshed playlist lists it, so a variant
// playlist a player keeps polling is never forgotten however long the
// stream runs, though the master named it only once.
var passKeep = 2000

// PassReason is a pass session's reason: the decision's last.
const PassReason = "the provider's HLS is passed through as it is"

const (
	// passListTTL is how long a fetched playlist answers again.
	passListTTL = time.Second
	// passMaxPlaylist bounds a playlist read.
	passMaxPlaylist = 16 << 20
	// passFetchTimeout bounds one upstream fetch.
	passFetchTimeout = 30 * time.Second
)

// passFailFor is how long the stream may fail before the session ends (a
// variable for tests).
var passFailFor = 30 * time.Second

// passName is a name a pass session serves: p, the URL's number, and an
// extension (".m3u8" for a playlist).
var passName = regexp.MustCompile(`^p([0-9]{1,9})(\.[a-z0-9]{1,5})$`)

// passTypes are the segment extensions a pass session keeps, with their
// content types; any other segment is served as ".ts".
var passTypes = map[string]string{
	".ts": "video/mp2t", ".aac": "audio/aac", ".ac3": "audio/ac3", ".mp3": "audio/mpeg", ".m4s": "video/mp4",
	".mp4": "video/mp4", ".m4a": "audio/mp4", ".m4v": "video/mp4", ".vtt": "text/vtt", ".webvtt": "text/vtt",
	".key": "application/octet-stream",
}

// passClient fetches through the relay, which follows no redirects for
// its callers and answers on loopback.
var passClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// passState is a pass session's: what it names, and its fetches.
type passState struct {
	root *url.URL // the stream's playlist, as the session was given it

	mu     sync.Mutex
	names  map[string]string    // name → upstream URL
	byURL  map[string]string    // upstream URL (with its range, if any) → name
	ranges map[string]passRange // name → the upstream URL's byte range, if any
	order  []string             // names, oldest first
	next   int
	lists  map[string]*passFetch // upstream URL → its playlist's last fetch
	segs   map[string]*passFetch // name → a segment's fetch in flight
	// failing and segFailing are when the stream's playlist fetches, and
	// its segment fetches, began failing; zero while they succeed. Each
	// is kept apart: a provider can keep answering for its playlists while
	// every segment it lists fails.
	failing, segFailing time.Time
	// pruned is when kept segments were last pruned (prune).
	pruned time.Time
}

// passFetch is one upstream fetch, shared by those who wait on done.
type passFetch struct {
	done chan struct{}
	at   time.Time
	body string
	err  error
}

func newPassState(root string) (*passState, error) {
	u, err := url.Parse(root)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("playback: a pass session needs an http(s) URL")
	}
	return &passState{root: u, names: map[string]string{}, byURL: map[string]string{},
		ranges: map[string]passRange{}, lists: map[string]*passFetch{},
		segs: map[string]*passFetch{}}, nil
}

// StartPass begins a pass session for a live HLS stream (see above), with
// one viewer, the caller, as StartLive does. It returns once the stream's
// playlist has been read; an error then means it can't be passed through
// (convert it instead). req.Decision must copy everything (Remux): the
// session's is marked Pass and given PassReason.
func (m *Manager) StartPass(ctx context.Context, req StartRequest, lo LiveOptions) (*Session, error) {
	if !req.Stream.Live {
		return nil, errors.New("playback: StartPass needs a live stream")
	}
	if req.Decision.Method != Remux {
		return nil, errors.New("playback: only a stream played as it is is passed through")
	}
	req.StartAt = 0
	req.Decision = liveDecision(req.Decision)
	req.Decision.Pass = true
	req.Decision.Reasons = append(slices.Clone(req.Decision.Reasons), PassReason)
	req.Group, req.MaxInGroup, req.Reopen = lo.Group, lo.MaxInGroup, nil
	lo.RawOnly = false
	req.pass = true
	return m.start(ctx, req, &lo, nil)
}

// name is the name s serves upstream URL u under, made if new: kind is
// ".m3u8" for a playlist, else the segment's extension.
func (p *passState) name(u *url.URL, kind string, dir string) string {
	return p.nameOf(u, kind, dir, nil)
}

// nameRange is name for byte range br of u: a different range of the same
// URL is a different object, fetched and kept on its own.
func (p *passState) nameRange(u *url.URL, kind, dir string, br *passRange) string {
	return p.nameOf(u, kind, dir, br)
}

func (p *passState) nameOf(u *url.URL, kind, dir string, br *passRange) string {
	key := passKey(u.String(), br)
	p.mu.Lock()
	defer p.mu.Unlock()
	if n, ok := p.byURL[key]; ok {
		p.touch(n)
		return n
	}
	if kind == "" {
		kind = strings.ToLower(path.Ext(u.Path))
		if _, ok := passTypes[kind]; !ok {
			kind = ".ts"
		}
	}
	p.next++
	n := "p" + strconv.Itoa(p.next) + kind
	p.names[n], p.byURL[key] = u.String(), n
	if br != nil {
		p.ranges[n] = *br
	}
	p.order = append(p.order, n)
	for len(p.order) > passKeep {
		old := p.order[0]
		p.order = p.order[1:]
		var oldRange *passRange
		if r, ok := p.ranges[old]; ok {
			oldRange = &r
		}
		delete(p.byURL, passKey(p.names[old], oldRange))
		delete(p.lists, p.names[old])
		delete(p.ranges, old)
		delete(p.names, old)
		os.Remove(filepath.Join(dir, old))
	}
	return n
}

// passKey is byURL's key for upstream URL u and its byte range, if any.
func passKey(u string, br *passRange) string {
	if br == nil {
		return u
	}
	return u + "\x00" + strconv.FormatInt(br.length, 10) + "@" + strconv.FormatInt(br.offset, 10)
}

// byteRange is name's byte range, if it names one.
func (p *passState) byteRange(name string) (passRange, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	br, ok := p.ranges[name]
	return br, ok
}

// upstream is the URL name stands for, if s named one.
func (p *passState) upstream(name string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	u, ok := p.names[name]
	if ok {
		p.touch(name)
	}
	return u, ok
}

// touch moves name to the newest end of order. Under p.mu.
func (p *passState) touch(name string) {
	if len(p.order) > 0 && p.order[len(p.order)-1] == name {
		return
	}
	if i := slices.Index(p.order, name); i >= 0 {
		p.order = append(slices.Delete(p.order, i, i+1), name)
	}
}

// failed notes a fetch's outcome in since (p.failing or p.segFailing) and
// reports whether those fetches have failed for passFailFor.
func (p *passState) failed(since *time.Time, err error) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil {
		*since = time.Time{}
		return false
	}
	if since.IsZero() {
		*since = time.Now()
	}
	return time.Since(*since) >= passFailFor
}

// list is the playlist at upstream URL u as s serves it, its URIs named
// (passRewrite): fetched, or the last fetch if within passListTTL.
func (s *Session) passList(ctx context.Context, u string) (string, error) {
	p := s.pass
	p.mu.Lock()
	f := p.lists[u]
	if f != nil {
		select {
		case <-f.done:
			if time.Since(f.at) >= passListTTL {
				f = nil
			}
		default: // in flight: wait for it
		}
	}
	if f == nil {
		f = &passFetch{done: make(chan struct{})}
		p.lists[u] = f
		p.mu.Unlock()
		f.body, f.err = s.fetchPlaylist(u)
		f.at = time.Now()
		close(f.done)
		if p.failed(&p.failing, f.err) {
			s.m.log.Warn("playback: passed-through stream failing, ending the session", "session", s.id,
				"err", s.redactor.Text(f.err.Error()))
			go s.Stop()
		}
	} else {
		p.mu.Unlock()
	}
	select {
	case <-f.done:
		return f.body, f.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// fetchPlaylist reads the playlist at u and names its URIs.
func (s *Session) fetchPlaylist(u string) (string, error) {
	base, err := url.Parse(u)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), passFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	resp, err := passClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("playlist: HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, passMaxPlaylist+1))
	if err != nil {
		return "", err
	}
	if len(b) > passMaxPlaylist || !strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(string(b), "\ufeff")), "#EXTM3U") {
		return "", errors.New("playlist: not an HLS playlist")
	}
	return passRewriteRanges(string(b), func(uri, kind string, br *passRange) string {
		ref, err := base.Parse(uri)
		if err != nil || !sameServer(ref, s.pass.root) {
			// Only what the relay names (it rewrote every URI to itself).
			return "p0.ts"
		}
		return s.pass.nameRange(ref, kind, s.dir, br)
	}), nil
}

func sameServer(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

// passURITag says what a tag's URI attribute names: a playlist (".m3u8")
// or a key (".key"); "" is a segment (its extension decides).
func passURITag(tag string, master bool) string {
	switch {
	case strings.HasPrefix(tag, "#EXT-X-KEY"), strings.HasPrefix(tag, "#EXT-X-SESSION-KEY"):
		return ".key"
	case strings.HasPrefix(tag, "#EXT-X-MEDIA:"), strings.HasPrefix(tag, "#EXT-X-I-FRAME-STREAM-INF"),
		strings.HasPrefix(tag, "#EXT-X-RENDITION-REPORT"):
		return ".m3u8"
	case master:
		return ".m3u8"
	}
	return ""
}

// passRewrite renames every URI in playlist s with name(uri, kind): kind
// ".m3u8" for a playlist (a master's variants and renditions), ".key" for
// a key, "" for a segment (EXT-X-MAP, parts, media lines). What a device
// gets is rebuilt from an allowlist, so that no player, however it reads
// a playlist, finds a URL the session didn't rename (one would be fetched
// off the relay, the provider's credentials with it):
//
//   - a line ends at \n, \r or NUL;
//   - only the tags in passTags are kept (unknown tags, comments,
//     EXT-X-DEFINE, EXT-X-CONTENT-STEERING and EXT-X-SESSION-DATA go, and
//     so do low-latency HLS's EXT-X-SERVER-CONTROL, -PART-INF, -PART,
//     -PRELOAD-HINT, -RENDITION-REPORT and -SKIP: the session neither
//     forwards blocking reloads nor serves objects still being written, so
//     a player is given the stream's whole segments as plain HLS);
//   - an attribute-list tag is rebuilt as KEY=value pairs: it goes whole if
//     a key isn't [A-Z0-9-]+ or the line has a backslash (players disagree
//     on escapes), and so does an interstitial (X-ASSET-URI, X-ASSET-LIST);
//     URI is renamed and quoted; any other value naming a URL ("://") goes;
//   - a tag with a plain value keeps it only if it names no URL, and
//     EXTINF keeps its duration alone.
func passRewrite(s string, name func(uri, kind string) string) string {
	return passRewriteMode(s, func(uri, kind string, _ *passRange) string { return name(uri, kind) }, false)
}

// passRewriteRanges is passRewrite for a media playlist: a byte-range
// entry is named as its own byte range, and its BYTERANGE tag (and an
// EXT-X-MAP's BYTERANGE attribute) goes, since the named object is that
// whole range.
func passRewriteRanges(s string, name func(uri, kind string, br *passRange) string) string {
	return passRewriteMode(s, name, true)
}

func passRewriteMode(s string, name func(uri, kind string, br *passRange) string, ranged bool) string {
	master := strings.Contains(s, "#EXT-X-STREAM-INF") || strings.Contains(s, "#EXT-X-MEDIA:")
	lines := strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' || r == 0 })
	out := lines[:0]
	var pending *passPendingRange
	var lastURI string
	var lastRange passRange
	var hasLast bool
	for _, line := range lines {
		t := strings.TrimSpace(line)
		switch {
		case t == "":
			continue
		case strings.HasPrefix(t, "#"):
			if ranged && strings.HasPrefix(t, "#EXT-X-BYTERANGE:") {
				l, o, has, ok := parsePassByteRange(strings.TrimPrefix(t, "#EXT-X-BYTERANGE:"))
				if ok {
					pending = &passPendingRange{length: l, offset: o, hasOffset: has}
				} else {
					pending = nil
				}
				continue
			}
			tagLine := t
			var ok bool
			if t, ok = passTagMode(t, func(uri string, br *passRange) string {
				return name(uri, passURITag(tagLine, master), br)
			}, ranged); !ok {
				continue
			}
		default:
			raw := t
			kind := ""
			if master {
				kind = ".m3u8"
			}
			var br *passRange
			if ranged && pending != nil {
				p := pending
				pending = nil
				if kind == "" {
					off := p.offset
					valid := p.hasOffset
					if !valid && hasLast && lastURI == raw && lastRange.offset <= passMaxInt64-lastRange.length {
						off = lastRange.offset + lastRange.length
						valid = true
					}
					if valid && validPassRange(p.length, off) {
						r := passRange{offset: off, length: p.length}
						br = &r
					}
				}
			}
			t = name(raw, kind, br)
			if ranged && kind == "" {
				if br != nil {
					lastURI, lastRange, hasLast = raw, *br, true
				} else {
					lastURI, lastRange, hasLast = "", passRange{}, false
				}
			}
		}
		out = append(out, t)
	}
	return strings.Join(out, "\n") + "\n"
}

const passMaxInt64 = 1<<63 - 1

// passRange is a byte range of an upstream object.
type passRange struct {
	offset int64
	length int64
}

func (r passRange) end() int64 { return r.offset + r.length - 1 }

func validPassRange(length, offset int64) bool {
	return length > 0 && offset >= 0 && length-1 <= passMaxInt64-offset
}

// parsePassByteRange parses "<length>[@<offset>]"; hasOffset is false
// when the offset is left to the previous media segment's range.
func parsePassByteRange(s string) (length, offset int64, hasOffset, ok bool) {
	s = strings.TrimSpace(s)
	lenStr, offStr, has := strings.Cut(s, "@")
	length, ok = parsePassInt(lenStr)
	if !ok || length <= 0 {
		return 0, 0, false, false
	}
	if has {
		offset, ok = parsePassInt(offStr)
		if !ok || !validPassRange(length, offset) {
			return 0, 0, false, false
		}
		return length, offset, true, true
	}
	if !validPassRange(length, 0) {
		return 0, 0, false, false
	}
	return length, 0, false, true
}

func parsePassInt(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

func parsePassMapRange(s string) (passRange, bool) {
	length, offset, has, ok := parsePassByteRange(s)
	if !ok {
		return passRange{}, false
	}
	if !has {
		offset = 0
	}
	return passRange{offset: offset, length: length}, true
}

type passPendingRange struct {
	length, offset int64
	hasOffset      bool
}

// passTags are the tags a passed-through playlist keeps: true for those
// with an attribute list, false for a plain value (or none).
var passTags = map[string]bool{
	"#EXTM3U": false, "#EXT-X-VERSION": false, "#EXTINF": false, "#EXT-X-BYTERANGE": false,
	"#EXT-X-DISCONTINUITY": false, "#EXT-X-PROGRAM-DATE-TIME": false, "#EXT-X-GAP": false,
	"#EXT-X-BITRATE": false, "#EXT-X-TARGETDURATION": false, "#EXT-X-MEDIA-SEQUENCE": false,
	"#EXT-X-DISCONTINUITY-SEQUENCE": false, "#EXT-X-ENDLIST": false, "#EXT-X-PLAYLIST-TYPE": false,
	"#EXT-X-I-FRAMES-ONLY": false, "#EXT-X-INDEPENDENT-SEGMENTS": false,
	"#EXT-X-KEY": true, "#EXT-X-MAP": true, "#EXT-X-DATERANGE": true, "#EXT-X-MEDIA": true,
	"#EXT-X-STREAM-INF": true, "#EXT-X-I-FRAME-STREAM-INF": true, "#EXT-X-SESSION-KEY": true,
	"#EXT-X-START": true,
}

var (
	passAttrKey   = regexp.MustCompile(`^[A-Z0-9-]+$`)
	passPlainSafe = regexp.MustCompile(`^[A-Za-z0-9.,:@+_ -]*$`)
)

// passTag is tag line t as passRewrite keeps it, its URI attributes
// renamed with rename; ok is false if it goes.
func passTag(t string, rename func(string) string) (string, bool) {
	return passTagMode(t, func(uri string, _ *passRange) string { return rename(uri) }, false)
}

func passTagMode(t string, rename func(uri string, br *passRange) string, ranged bool) (string, bool) {
	tag, rest, hasValue := strings.Cut(t, ":")
	attrs, known := passTags[tag]
	switch {
	case !known:
		return "", false
	case !attrs && tag == "#EXTINF":
		// The duration alone: a title is free text.
		dur, _, _ := strings.Cut(rest, ",")
		dur = strings.TrimSpace(dur)
		if !passPlainSafe.MatchString(dur) || strings.Contains(dur, ",") {
			return "", false
		}
		return "#EXTINF:" + dur + ",", true
	case !attrs:
		if !hasValue {
			return tag, true
		}
		if !passPlainSafe.MatchString(rest) {
			return "", false
		}
		return tag + ":" + rest, true
	case strings.ContainsRune(rest, '\\'):
		return "", false
	}
	type rawAttr struct {
		key, val string
		quoted   bool
	}
	var list []rawAttr
	p := 0
	for {
		for p < len(rest) && (rest[p] == ' ' || rest[p] == '\t' || rest[p] == ',') {
			p++
		}
		if p >= len(rest) {
			break
		}
		eq := strings.IndexByte(rest[p:], '=')
		if eq < 0 {
			return "", false
		}
		key := rest[p : p+eq]
		if !passAttrKey.MatchString(key) {
			return "", false
		}
		p += eq + 1
		quoted := p < len(rest) && rest[p] == '"'
		var val string
		if quoted {
			end := strings.IndexByte(rest[p+1:], '"')
			if end < 0 {
				return "", false
			}
			val = rest[p+1 : p+1+end]
			p += end + 2
		} else {
			end := strings.IndexAny(rest[p:], ", \t")
			if end < 0 {
				end = len(rest) - p
			}
			val = rest[p : p+end]
			p += end
		}
		list = append(list, rawAttr{key: key, val: val, quoted: quoted})
	}
	var br *passRange
	if ranged && tag == "#EXT-X-MAP" {
		for _, a := range list {
			if a.key == "BYTERANGE" {
				if r, ok := parsePassMapRange(a.val); ok {
					br = &r
				}
				break
			}
		}
	}
	var kept []string
	for _, a := range list {
		key, val, quoted := a.key, a.val, a.quoted
		switch {
		case key == "X-ASSET-URI", key == "X-ASSET-LIST":
			return "", false // an interstitial: its assets are fetched off the relay
		case key == "URI":
			kept = append(kept, `URI="`+rename(val, br)+`"`)
		case ranged && tag == "#EXT-X-MAP" && key == "BYTERANGE" && br != nil:
			// The renamed URI is this range itself.
		case strings.Contains(val, "://"), !quoted && !passPlainSafe.MatchString(val):
			// Drop it: a URL no one renames, or an unquoted value that
			// isn't a plain number, enum or resolution.
		case quoted:
			kept = append(kept, key+`="`+val+`"`)
		default:
			kept = append(kept, key+"="+val)
		}
	}
	return tag + ":" + strings.Join(kept, ","), true
}

// servePassPlaylist answers ServePlaylist for a pass session:
// MasterPlaylist is the stream's playlist, a "p<n>.m3u8" one it names.
func (m *Manager) servePassPlaylist(w http.ResponseWriter, r *http.Request, s *Session, name string, rewrite func(string) string) {
	u := s.pass.root.String()
	if name != MasterPlaylist {
		sub := passName.FindStringSubmatch(name)
		up, ok := s.pass.upstream(name)
		if sub == nil || sub[2] != ".m3u8" || !ok {
			httpapi.Error(w, http.StatusNotFound, "not_found", "no such playlist")
			return
		}
		u = up
	}
	body, err := s.passList(r.Context(), u)
	if err != nil {
		if r.Context().Err() == nil {
			w.Header().Set("Retry-After", "1")
			httpapi.Error(w, http.StatusBadGateway, "source_unavailable", "the channel's playlist couldn't be read")
		}
		return
	}
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Write([]byte(rewritePlaylist(body, rewrite)))
}

// servePassSegment answers ServeSegment for a pass session: a segment (or
// key) it names, fetched the first time and kept for the others.
func (m *Manager) servePassSegment(w http.ResponseWriter, r *http.Request, s *Session, name string) {
	sub := passName.FindStringSubmatch(name)
	up, ok := s.pass.upstream(name)
	if sub == nil || sub[2] == ".m3u8" || !ok {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	file := filepath.Join(s.dir, name)
	if _, err := os.Stat(file); err != nil {
		if err := s.fetchSegment(r.Context(), name, up, file); err != nil {
			if r.Context().Err() == nil {
				httpapi.Error(w, http.StatusBadGateway, "source_unavailable", "the segment couldn't be read")
			}
			return
		}
	}
	// The provider's playlist decides a passed-through channel's window, so
	// a long REELTINEE_LIVE_WINDOW doesn't keep hours of it here.
	s.prune(2 * min(m.c.LiveWindow, DefaultLiveWindow))
	f, err := os.Open(file)
	if err != nil {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	ct := passTypes[sub[2]]
	if ct == "" {
		ct = "video/mp2t"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// passPruneEvery is how often a pass session looks for kept segments to
// delete.
const passPruneEvery = 10 * time.Second

// prune deletes the segments s keeps that were fetched longer than keep
// ago (a live window's segments are long gone from the playlists by
// then), at most every passPruneEvery.
func (s *Session) prune(keep time.Duration) {
	p := s.pass
	p.mu.Lock()
	if time.Since(p.pruned) < passPruneEvery {
		p.mu.Unlock()
		return
	}
	p.pruned = time.Now()
	p.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !passName.MatchString(e.Name()) {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > keep {
			os.Remove(filepath.Join(s.dir, e.Name()))
		}
	}
}

// fetchSegment fetches upstream URL up into file, once for everyone asking
// for name at the same time.
func (s *Session) fetchSegment(ctx context.Context, name, up, file string) error {
	p := s.pass
	p.mu.Lock()
	f := p.segs[name]
	if f == nil {
		f = &passFetch{done: make(chan struct{})}
		p.segs[name] = f
		p.mu.Unlock()
		var br *passRange
		if r, ok := p.byteRange(name); ok {
			br = &r
		}
		f.err = s.download(up, file, br)
		if p.failed(&p.segFailing, f.err) {
			s.m.log.Warn("playback: passed-through stream's segments failing, ending the session", "session", s.id,
				"err", s.redactor.Text(f.err.Error()))
			go s.Stop()
		}
		p.mu.Lock()
		delete(p.segs, name)
		p.mu.Unlock()
		close(f.done)
	} else {
		p.mu.Unlock()
	}
	select {
	case <-f.done:
		return f.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// download writes what up answers to file, whole or not at all. When br
// is not nil it asks for that byte range, which must answer 206 with the
// range's exact Content-Range and length.
func (s *Session) download(up, file string, br *passRange) error {
	if br != nil && br.length > passMaxSegment {
		return fmt.Errorf("segment: over %d MiB", passMaxSegment>>20)
	}
	ctx, cancel := context.WithTimeout(context.Background(), passFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, up, nil)
	if err != nil {
		return err
	}
	if br != nil {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", br.offset, br.end()))
	}
	resp, err := passClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if br != nil {
		if resp.StatusCode != http.StatusPartialContent {
			return fmt.Errorf("segment: range: HTTP %d", resp.StatusCode)
		}
		if err := checkPassContentRange(resp.Header.Get("Content-Range"), *br); err != nil {
			return err
		}
		if resp.ContentLength >= 0 && resp.ContentLength != br.length {
			return fmt.Errorf("segment: range length %d, want %d", resp.ContentLength, br.length)
		}
	} else if resp.StatusCode/100 != 2 {
		return fmt.Errorf("segment: HTTP %d", resp.StatusCode)
	}
	tmp := file + ".part"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	var n int64
	if br != nil {
		n, err = io.Copy(out, io.LimitReader(resp.Body, br.length+1))
		if err == nil && n != br.length {
			err = fmt.Errorf("segment: range length %d, want %d", n, br.length)
		}
	} else {
		n, err = io.Copy(out, io.LimitReader(resp.Body, passMaxSegment+1))
		if err == nil && n > passMaxSegment {
			err = fmt.Errorf("segment: over %d MiB", passMaxSegment>>20)
		}
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, file)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// checkPassContentRange verifies a 206's Content-Range is exactly br of
// some object not shorter than it.
func checkPassContentRange(h string, br passRange) error {
	h = strings.TrimSpace(h)
	const prefix = "bytes "
	if !strings.HasPrefix(h, prefix) {
		return fmt.Errorf("segment: range: Content-Range %q", h)
	}
	span, total, ok := strings.Cut(strings.TrimPrefix(h, prefix), "/")
	if !ok {
		return fmt.Errorf("segment: range: Content-Range %q", h)
	}
	startS, endS, ok := strings.Cut(span, "-")
	if !ok {
		return fmt.Errorf("segment: range: Content-Range %q", h)
	}
	start, err1 := strconv.ParseInt(startS, 10, 64)
	end, err2 := strconv.ParseInt(endS, 10, 64)
	if err1 != nil || err2 != nil || start != br.offset || end != br.end() {
		return fmt.Errorf("segment: range: Content-Range %q, want bytes %d-%d", h, br.offset, br.end())
	}
	if total != "*" {
		n, err := strconv.ParseInt(total, 10, 64)
		if err != nil || n <= end {
			return fmt.Errorf("segment: range: Content-Range %q", h)
		}
	}
	return nil
}
