//go:build unix

package playback

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// hlsUpstream plays the relay in front of a provider's HLS channel: a
// master with one variant and an audio rendition, media playlists naming
// segments (one relative, one absolute, one on another host), a key and
// an init segment. Each fetch is counted by path.
type hlsUpstream struct {
	srv  *httptest.Server
	mu   sync.Mutex
	hits map[string]int
	down atomic.Bool
}

func newHLSUpstream(t *testing.T) *hlsUpstream {
	u := &hlsUpstream{hits: map[string]int{}}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.hits[r.URL.Path]++
		u.mu.Unlock()
		if u.down.Load() {
			http.Error(w, "gone", http.StatusBadGateway)
			return
		}
		switch r.URL.Path {
		case "/relay/tok/0/media.m3u8":
			w.Write([]byte("#EXTM3U\n#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"a\",NAME=\"English\",URI=\"audio.m3u8\"\n" +
				"#EXT-X-STREAM-INF:BANDWIDTH=4000000,CODECS=\"avc1.640028,mp4a.40.2\",AUDIO=\"a\"\nvideo.m3u8?secret=1\n"))
		case "/relay/tok/0/video.m3u8":
			w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXT-X-MEDIA-SEQUENCE:7\n" +
				"#EXT-X-KEY:METHOD=AES-128,URI=\"key.bin\"\n#EXT-X-MAP:URI=\"init.mp4\"\n" +
				"#EXTINF:6.0,\nseg7.ts\n#EXTINF:6.0,\n" + u.srv.URL + "/relay/tok/0/seg8.ts\n#EXTINF:6.0,\nhttp://elsewhere.example/seg9.ts\n"))
		case "/relay/tok/0/audio.m3u8":
			w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXTINF:6.0,\naudio7.aac\n"))
		case "/relay/tok/0/seg7.ts", "/relay/tok/0/seg8.ts":
			w.Write([]byte("segment " + r.URL.Path))
		case "/relay/tok/0/key.bin":
			w.Write([]byte("0123456789abcdef"))
		case "/relay/tok/0/init.mp4", "/relay/tok/0/audio7.aac":
			w.Write([]byte("media"))
		case "/relay/tok/0/notalist.m3u8":
			w.Write([]byte("<html>no</html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *hlsUpstream) count(path string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.hits["/relay/tok/0/"+path]
}

func passManager(t *testing.T, u *hlsUpstream) testManager {
	host, _ := url.Parse(u.srv.URL)
	return newManager(t, "forever", func(c *Config) {
		c.Policy = source.URLPolicy{AllowHosts: []string{host.Host}}
	})
}

func passRequest(t *testing.T, u *hlsUpstream, path string) StartRequest {
	m := testMedia()
	m.Container, m.Duration = "hls", 0
	d, err := Decide(m, false, chrome, DecideOptions{Live: true})
	if err != nil || d.Method != Remux {
		t.Fatalf("decision %+v %v", d, err)
	}
	return StartRequest{UserID: "ann", ItemKey: "ch", Media: m, Decision: d, Redact: []string{"tok"},
		Stream: source.Stream{URL: u.srv.URL + "/relay/tok/0/" + path, Container: "hls", Live: true}}
}

var passNameLine = regexp.MustCompile(`p[0-9]+\.[a-z0-9]+`)

// A pass session relays the stream's playlists, every URI renamed, and
// fetches each segment once for every viewer; no FFmpeg runs.
func TestPassSession(t *testing.T) {
	checkGoroutines(t)
	u := newHLSUpstream(t)
	tm := passManager(t, u)
	var stopped atomic.Int32
	lo := LiveOptions{Key: "k", Group: "src", MaxInGroup: 1, OnStop: func() { stopped.Add(1) }}
	s, err := tm.StartPass(context.Background(), passRequest(t, u, "media.m3u8"), lo)
	if err != nil {
		t.Fatal(err)
	}
	if d := s.Decision(); !d.Pass || d.Reasons[len(d.Reasons)-1] != PassReason {
		t.Errorf("decision %+v", d)
	}
	if n := len(fakeRuns(t, tm.fake)) + len(ingestRuns(t, tm.fake)); n != 0 {
		t.Errorf("%d FFmpeg runs", n)
	}
	if n := tm.GroupSessions("src"); n != 1 {
		t.Errorf("it holds %d of the source's connections", n)
	}

	sign := func(n string) string { return n + "?sig=x" }
	w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), MasterPlaylist, sign) })
	body := w.Body.String()
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/vnd.apple.mpegurl" {
		t.Fatalf("master: %d %s", w.Code, body)
	}
	if strings.Contains(body, "relay") || strings.Contains(body, "secret") || strings.Contains(body, "127.0.0.1") ||
		!strings.Contains(body, `CODECS="avc1.640028,mp4a.40.2"`) {
		t.Errorf("master:\n%s", body)
	}
	names := passNameLine.FindAllString(body, -1)
	if len(names) != 2 || !strings.HasSuffix(names[0], ".m3u8") || !strings.HasSuffix(names[1], ".m3u8") ||
		!strings.Contains(body, names[1]+"?sig=x") {
		t.Fatalf("master names %q:\n%s", names, body)
	}
	video := names[1]
	w = rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), video, nil) })
	body = w.Body.String()
	segs := passNameLine.FindAllString(body, -1)
	if w.Code != http.StatusOK || len(segs) != 5 || !strings.HasSuffix(segs[0], ".key") || !strings.HasSuffix(segs[1], ".mp4") ||
		!strings.HasSuffix(segs[2], ".ts") || !strings.HasSuffix(segs[3], ".ts") || segs[4] != "p0.ts" ||
		!strings.Contains(body, "#EXT-X-MEDIA-SEQUENCE:7") || strings.Contains(body, "elsewhere") {
		t.Fatalf("media playlist %q:\n%s", segs, body)
	}

	// Two viewers, one fetch; the second from the session's directory.
	for range 2 {
		w = rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeSegment(w, r, s.ID(), segs[2]) })
		if w.Code != http.StatusOK || w.Body.String() != "segment /relay/tok/0/seg7.ts" || w.Header().Get("Content-Type") != "video/mp2t" {
			t.Fatalf("segment: %d %q %v", w.Code, w.Body.String(), w.Header())
		}
	}
	if n := u.count("seg7.ts"); n != 1 {
		t.Errorf("segment fetched %d times", n)
	}
	// A segment over passMaxSegment is refused, and nothing of it kept.
	defer func(n int64) { passMaxSegment = n }(passMaxSegment)
	passMaxSegment = 8
	if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeSegment(w, r, s.ID(), segs[3]) }); w.Code == http.StatusOK {
		t.Errorf("an oversized segment served: %q", w.Body.String())
	}
	if m, _ := filepath.Glob(filepath.Join(s.dir, segs[3]+"*")); len(m) != 0 {
		t.Errorf("an oversized segment kept: %v", m)
	}
	passMaxSegment = 256 << 20
	if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeSegment(w, r, s.ID(), segs[0]) }); w.Code != http.StatusOK ||
		w.Body.String() != "0123456789abcdef" {
		t.Errorf("key: %d", w.Code)
	}
	// Viewers polling together make one upstream request.
	rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), video, nil) })
	if n := u.count("video.m3u8"); n != 1 {
		t.Errorf("playlist fetched %d times within its TTL", n)
	}
	for _, bad := range []string{"p0.ts", "p999.ts", segs[2] + "x", video, "../x.ts", "r1_seg000000.m4s"} {
		if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeSegment(w, r, s.ID(), bad) }); w.Code != http.StatusNotFound {
			t.Errorf("segment %s: %d", bad, w.Code)
		}
	}
	if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), segs[2], nil) }); w.Code != http.StatusNotFound {
		t.Errorf("a segment as a playlist: %d", w.Code)
	}

	// Kept segments go once two live windows old.
	kept := s.dir + "/" + segs[2]
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(kept, old, old); err != nil {
		t.Fatal(err)
	}
	s.pass.pruned = time.Time{}
	rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeSegment(w, r, s.ID(), segs[0]) })
	if _, err := os.Stat(kept); !os.IsNotExist(err) {
		t.Errorf("an old segment kept: %v", err)
	}

	// Viewers share it; it has no raw ingest, and no rung reads it.
	if j, ok := tm.JoinLive("k", func(MediaInfo, Decision) bool { return true }); !ok || j != s {
		t.Fatal("no join")
	}
	if err := s.EnableRaw(); !errors.Is(err, ErrNoRaw) {
		t.Errorf("EnableRaw: %v", err)
	}
	if _, ok, _ := tm.AddRung(context.Background(), "k", "bob", decideFor(lowData()), false); ok {
		t.Error("a rung of a pass session")
	}
	dir := s.dir
	s.Release()
	s.Release()
	if _, ok := tm.Get(s.ID()); ok || stopped.Load() != 1 {
		t.Fatalf("stopped %d", stopped.Load())
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("directory left: %v", err)
	}
	assertNoSecrets(t, "logs", tm.logs.String())
}

// A stream that isn't HLS, or can't be read, isn't passed through; one
// failing for passFailFor ends the session.
func TestPassFails(t *testing.T) {
	u := newHLSUpstream(t)
	tm := passManager(t, u)
	var stopped atomic.Int32
	lo := LiveOptions{Key: "k", OnStop: func() { stopped.Add(1) }}
	for _, p := range []string{"notalist.m3u8", "missing.m3u8"} {
		if _, err := tm.StartPass(context.Background(), passRequest(t, u, p), lo); !errors.Is(err, ErrFailed) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if stopped.Load() != 2 {
		t.Errorf("OnStop ran %d times for failed starts", stopped.Load())
	}
	tr := passRequest(t, u, "media.m3u8")
	tr.Decision.Method = Transcode
	if _, err := tm.StartPass(context.Background(), tr, lo); err == nil {
		t.Error("a transcode passed through")
	}

	old := passFailFor
	passFailFor = 100 * time.Millisecond
	t.Cleanup(func() { passFailFor = old })
	s, err := tm.StartPass(context.Background(), passRequest(t, u, "media.m3u8"), lo)
	if err != nil {
		t.Fatal(err)
	}
	u.down.Store(true)
	// A failed read answers for passListTTL too: the second after
	// passFailFor ends it.
	deadline := time.Now().Add(10 * time.Second)
	for {
		time.Sleep(passListTTL + 10*time.Millisecond)
		w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), MasterPlaylist, nil) })
		if _, ok := tm.Get(s.ID()); !ok {
			break
		}
		if w.Code != http.StatusBadGateway && w.Code != http.StatusNotFound {
			t.Fatalf("a failing stream's playlist: %d", w.Code)
		}
		if time.Now().After(deadline) {
			t.Fatal("the session outlived its stream")
		}
	}
}

func TestPassRewrite(t *testing.T) {
	var got []string
	out := passRewrite("#EXTM3U\n#EXT-X-SESSION-KEY:METHOD=AES-128,URI=\"k\"\n#EXT-X-I-FRAME-STREAM-INF:URI=\"i.m3u8\"\n#EXT-X-STREAM-INF:BANDWIDTH=1\nv\n",
		func(uri, kind string) string { got = append(got, uri+kind); return "N" })
	if strings.Join(got, ",") != "k.key,i.m3u8.m3u8,v.m3u8" || strings.Count(out, `URI="N"`) != 2 || !strings.HasSuffix(out, "\nN\n") {
		t.Errorf("master: %q\n%s", got, out)
	}
	// Low-latency HLS comes out as plain HLS: its whole segments, no parts,
	// hints or blocking reloads the session wouldn't honour.
	got = nil
	out = passRewrite("#EXTM3U\n#EXT-X-SERVER-CONTROL:CAN-BLOCK-RELOAD=YES,PART-HOLD-BACK=3\n#EXT-X-PART-INF:PART-TARGET=1\n"+
		"#EXT-X-MAP:URI=\"init.mp4\"\n#EXT-X-PART:DURATION=1,URI=\"p.m4s\"\n#EXTINF:4,\ns.ts\n"+
		"#EXT-X-PRELOAD-HINT:TYPE=PART,URI=\"p2.m4s\"\n#EXT-X-RENDITION-REPORT:URI=\"o.m3u8\",LAST-MSN=1\n",
		func(uri, kind string) string { got = append(got, uri+"|"+kind); return "N" })
	if strings.Join(got, ",") != "init.mp4|,s.ts|" {
		t.Errorf("media: %q", got)
	}
	for _, gone := range []string{"SERVER-CONTROL", "PART", "PRELOAD-HINT", "RENDITION-REPORT"} {
		if strings.Contains(out, gone) {
			t.Errorf("low-latency %s kept:\n%s", gone, out)
		}
	}

	// Read as leniently as any player might: an
	// unquoted URI attribute, lines ending at \r or NUL. Every URI comes
	// out renamed and quoted; nothing upstream is left.
	got = nil
	out = passRewrite("#EXTM3U\r#EXT-X-KEY:METHOD=AES-128,URI=http://up/k?x=1,IV=0x1\r\n"+
		"#EXT-X-MAP:URI=\"init.mp4\",BYTERANGE=\"1@0\"\x00#EXT-X-DEFINE:NAME=\"base\",VALUE=\"http://up/secret\"\n"+
		"#EXTINF:6,a title http://up/x\rhttp://up/s.ts\r",
		func(uri, kind string) string { got = append(got, uri+"|"+kind); return "N" })
	if strings.Join(got, ",") != "http://up/k?x=1|.key,init.mp4|,http://up/s.ts|" {
		t.Errorf("lenient: %q", got)
	}
	if strings.Contains(out, "up/") || strings.Contains(out, "DEFINE") || strings.ContainsAny(out, "\r\x00") ||
		!strings.Contains(out, `#EXT-X-KEY:METHOD=AES-128,URI="N",IV=0x1`) || !strings.Contains(out, `#EXT-X-MAP:URI="N",BYTERANGE="1@0"`) ||
		!strings.Contains(out, "#EXTINF:6,\n") {
		t.Errorf("lenient output:\n%q", out)
	}

	// A security review's finding: what isn't renamed
	// doesn't reach a device. Content steering, interstitials, an escape
	// hls.js reads differently, a key that isn't one, any other URL, an
	// unknown tag, a comment.
	got = nil
	out = passRewrite("#EXTM3U\n"+
		"#EXT-X-CONTENT-STEERING:SERVER-URI=\"http://up/steer\",PATHWAY-ID=\"a\"\n"+
		"#EXT-X-DATERANGE:ID=\"ad\",CLASS=\"com.apple.hls.interstitial\",START-DATE=\"2026-11-24T08:00:00Z\",X-ASSET-URI=\"http://up/ad.m3u8\"\n"+
		"#EXT-X-DATERANGE:ID=\"p\",START-DATE=\"2026-11-24T08:00:00Z\",X-COM-NOTE=\"see http://up/note\",DURATION=30\n"+
		"#EXT-X-KEY:METHOD=AES-128,X=\"a\\\",URI=http://up/k2\",URI=\"k.bin\"\n"+
		"#EXT-X-KEY:method=AES-128,URI=\"k.bin\"\n"+
		"#EXT-X-STREAM-INF:BANDWIDTH=1,RESOLUTION=1280x720,CODECS=\"avc1.64001f,mp4a.40.2\"\n"+
		"#EXT-X-SESSION-DATA:DATA-ID=\"x\",URI=\"http://up/d.json\"\n"+
		"#EXT-PRIVATE:http://up/p\n# a comment http://up/c\n#EXT-X-PROGRAM-DATE-TIME:2026-11-24T08:00:00.000Z\nv.m3u8\n",
		func(uri, kind string) string { got = append(got, uri); return "N" })
	if strings.Join(got, ",") != "v.m3u8" {
		t.Errorf("renamed: %q", got)
	}
	for _, bad := range []string{"up/", "STEERING", "X-ASSET", "PRIVATE", "comment", "SESSION-DATA", "#EXT-X-KEY"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q kept:\n%s", bad, out)
		}
	}
	for _, want := range []string{`#EXT-X-DATERANGE:ID="p",START-DATE="2026-11-24T08:00:00Z",DURATION=30`,
		`#EXT-X-STREAM-INF:BANDWIDTH=1,RESOLUTION=1280x720,CODECS="avc1.64001f,mp4a.40.2"`,
		"#EXT-X-PROGRAM-DATE-TIME:2026-11-24T08:00:00.000Z"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q missing:\n%s", want, out)
		}
	}
}

// A name in use stays: a variant playlist the master named once, which a
// player keeps polling, outlives any number of segments, while a segment
// nobody asks for again is forgotten, its playlist fetch with it.
func TestPassNamesKeepWhatIsUsed(t *testing.T) {
	defer func(n int) { passKeep = n }(passKeep)
	passKeep = 5
	p, err := newPassState("http://up.example/master.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	parse := func(s string) *url.URL { u, _ := url.Parse(s); return u }
	variant := p.name(parse("http://up.example/v.m3u8"), ".m3u8", dir)
	p.lists["http://up.example/v.m3u8"] = &passFetch{done: make(chan struct{})}
	first := p.name(parse("http://up.example/s0.ts"), "", dir)
	p.lists["http://up.example/s0.ts"] = &passFetch{done: make(chan struct{})}
	for i := 1; i <= 20; i++ {
		if _, ok := p.upstream(variant); !ok {
			t.Fatalf("the variant playlist forgotten after %d segments", i)
		}
		p.name(parse(fmt.Sprintf("http://up.example/s%d.ts", i)), "", dir)
	}
	if _, ok := p.upstream(first); ok {
		t.Error("an unused segment kept")
	}
	if _, ok := p.lists["http://up.example/s0.ts"]; ok {
		t.Error("a forgotten name's fetch kept")
	}
	if _, ok := p.lists["http://up.example/v.m3u8"]; !ok {
		t.Error("the variant's fetch dropped")
	}
	if len(p.order) != passKeep || len(p.names) != passKeep || len(p.byURL) != passKeep {
		t.Errorf("%d names, %d, %d; want %d", len(p.order), len(p.names), len(p.byURL), passKeep)
	}
}
