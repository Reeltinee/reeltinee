//go:build unix

package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// relayGet fetches u from the relay with header h.
func relayGet(t *testing.T, u string, h http.Header) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", u, nil)
	for k, v := range h {
		req.Header[k] = v
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// A playlist answered with 206 (FFmpeg sends "Range: bytes=0-") is still
// rewritten; a part of one is refused; Range never reaches a .m3u8; and
// a URI that isn't http(s) is never handed on.
func TestRelayPartialPlaylist(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	src := f.playSource(admin, "fakeplay", "films")
	client := f.svc.reg.get(src).net.streams()
	const pl = "#EXTM3U\n#EXTINF:4,\nhttp://169.254.169.254/latest/meta-data/x.ts\n#EXTINF:4,\nfile:///etc/passwd\n" +
		"#EXTINF:4,\ndata:application/vnd.apple.mpegurl;base64,I0VYVE0zVQ==\n#EXT-X-ENDLIST\n"
	mux := http.NewServeMux()
	serve := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(pl))
	}
	mux.HandleFunc("/live/stream", serve)
	mux.HandleFunc("/hls/index.m3u8", serve)
	f.up.Config.Handler = mux

	s, _, _, err := f.relay.add(src, client, source.Stream{URL: f.up.URL + "/live/stream"})
	if err != nil {
		t.Fatal(err)
	}
	resp, body := relayGet(t, s.URL, http.Header{"Range": {"bytes=0-"}})
	if resp.StatusCode != http.StatusOK || strings.Contains(body, "169.254") || strings.Contains(body, "file:") ||
		strings.Contains(body, "data:") || strings.Count(body, f.relay.base+"/relay/") != 3 {
		t.Fatalf("whole 206 playlist: %d\n%s", resp.StatusCode, body)
	}
	for _, l := range strings.Split(body, "\n") {
		if strings.HasSuffix(l, "/relay/refused") {
			if r, _ := relayGet(t, l, nil); r.StatusCode != http.StatusNotFound {
				t.Errorf("refused URI: %d", r.StatusCode)
			}
		}
	}
	if resp, body := relayGet(t, s.URL, http.Header{"Range": {"bytes=0-9"}}); resp.StatusCode != http.StatusBadGateway ||
		strings.Contains(body, "169.254") {
		t.Errorf("part of a playlist: %d\n%s", resp.StatusCode, body)
	}

	s, _, _, _ = f.relay.add(src, client, source.Stream{URL: f.up.URL + "/hls/index.m3u8"})
	resp, body = relayGet(t, s.URL, http.Header{"Range": {"bytes=0-9"}})
	if resp.StatusCode != http.StatusOK || strings.Contains(body, "169.254") || !strings.HasPrefix(body, "#EXTM3U") {
		t.Errorf(".m3u8 with Range: %d\n%s", resp.StatusCode, body)
	}
}

// A redirect to another origin (here only the port differs) carries none
// of the source's headers but the User-Agent, through the relay and the
// direct proxy's client alike.
func TestStreamRedirectDropsHeaders(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	other := newUpstream(t)
	src := f.playSource(admin, "fakeplay", "films", other.host())
	client := f.svc.reg.get(src).net.streams()
	mux := http.NewServeMux()
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/media/x.mp4", http.StatusFound)
	})
	mux.HandleFunc("/same", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/media/x.mp4", http.StatusFound)
	})
	mux.Handle("/", f.up.Config.Handler)
	f.up.Config.Handler = mux
	hdr := http.Header{"Authorization": {upstreamSecret}, "X-Emby-Token": {"SECRETKEY"}, "User-Agent": {"Reeltinee-test"}}

	s, _, _, _ := f.relay.add(src, client, source.Stream{URL: f.up.URL + "/redirect", Header: hdr})
	if resp, _ := relayGet(t, s.URL, http.Header{"Range": {"bytes=0-9"}}); resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("redirected read: %d", resp.StatusCode)
	}
	r := other.requests()
	if len(r) != 1 || r[0].Header.Get("X-Emby-Token") != "" || r[0].Header.Get("Authorization") != "" ||
		r[0].Header.Get("Referer") != "" || r[0].Header.Get("User-Agent") != "Reeltinee-test" || r[0].Header.Get("Range") != "bytes=0-9" {
		t.Errorf("other origin got %v", r)
	}

	// The same origin keeps them.
	s, _, _, _ = f.relay.add(src, client, source.Stream{URL: f.up.URL + "/same", Header: hdr})
	relayGet(t, s.URL, nil)
	if r := f.up.requests(); r[len(r)-1].Header.Get("X-Emby-Token") != "SECRETKEY" {
		t.Errorf("same origin got %v", r[len(r)-1].Header)
	}
}

// slowUpstream serves "/media/slow*.mp4" a byte at a time until release
// closes, signalling started on each request, and "/media/html.mp4" as a
// page.
func slowUpstream(f *fixture, started chan<- struct{}, release <-chan struct{}) {
	mux := http.NewServeMux()
	mux.HandleFunc("/media/html.mp4", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<script>fetch('/api/v1/admin/sources')</script>")
	})
	mux.HandleFunc("/media/", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/media/slow") || r.Header.Get("Range") != "" {
			http.ServeContent(w, r, "x.mp4", time.Time{}, strings.NewReader(strings.Repeat("x", 100)))
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Write([]byte("x"))
		w.(http.Flusher).Flush()
		started <- struct{}{}
		select {
		case <-release:
			w.Write([]byte("yz"))
		case <-r.Context().Done():
		}
	})
	f.up.Config.Handler = mux
}

// A direct file is served as media whatever the upstream calls it, and
// never as a page.
func TestDirectContentType(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakeplay", "films")
	slowUpstream(f, make(chan struct{}, 8), nil)
	tk := f.play(ann, source.Ref{Source: src, Item: "html"}, "chrome")
	if tk.Method != "direct" {
		t.Fatalf("ticket %+v", tk)
	}
	w := f.get(tk.URL, "", nil)
	h := w.Header()
	if w.Code != http.StatusOK || h.Get("Content-Type") != "video/mp4" || h.Get("X-Content-Type-Options") != "nosniff" ||
		h.Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
		t.Errorf("direct file: %d %v", w.Code, h)
	}
	for ct, want := range map[string]string{
		"text/html": "video/mp4", "": "video/mp4", "application/octet-stream": "video/mp4", "image/svg+xml": "video/mp4",
		"video/x-matroska": "video/x-matroska", "audio/aac": "audio/aac", "application/vnd.apple.mpegurl": "application/vnd.apple.mpegurl",
	} {
		dst := http.Header{}
		copyMediaHeaders(dst, http.Header{"Content-Type": {ct}}, "video/mp4")
		if got := dst.Get("Content-Type"); got != want {
			t.Errorf("%q: %q, want %q", ct, got, want)
		}
	}
}

// A direct read in flight keeps its ticket, however long it runs, and a
// ticket has at most maxDirectReads of them.
func TestDirectLongRead(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakeplay", "films")
	started, release := make(chan struct{}, maxDirectReads+1), make(chan struct{})
	slowUpstream(f, started, release)
	tk := f.play(ann, source.Ref{Source: src, Item: "slow"}, "chrome")
	srv := httptest.NewServer(f.api)
	defer srv.Close()

	bodies := make(chan string, maxDirectReads)
	for range maxDirectReads {
		go func() {
			resp, err := http.Get(srv.URL + tk.URL)
			if err != nil {
				bodies <- err.Error()
				return
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			bodies <- string(b)
		}()
		<-started
	}
	resp, err := http.Get(srv.URL + tk.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("read past the limit: %d", resp.StatusCode)
	}

	ctx := context.Background()
	f.svc.sweep(ctx, time.Now().Add(directIdle+time.Minute))
	if f.svc.plays.get(tk.ID) == nil {
		t.Fatal("ticket with reads in flight swept as idle")
	}
	close(release)
	for range maxDirectReads {
		if b := <-bodies; b != "xyz" {
			t.Errorf("read cut short: %q", b)
		}
	}
	// Once they end, idleness counts from then.
	f.svc.sweep(ctx, time.Now().Add(directIdle+time.Minute))
	if f.svc.plays.get(tk.ID) != nil {
		t.Error("idle ticket kept")
	}
}

// Direct tickets count toward the session limits, and probes are bounded
// per user.
func TestDirectLimits(t *testing.T) {
	f := newFixture(t, 0)
	f.svc.pb.MaxPerUser, f.svc.pb.MaxSessions = 2, 3
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	_, cat := f.user("cat", false)
	src := f.playSource(admin, "fakeplay", "films")
	ref := func(item string) source.Ref { return source.Ref{Source: src, Item: item} }

	first := f.play(ann, ref("m1"), "chrome")
	f.play(ann, ref("m2"), "chrome")
	third := f.play(ann, ref("m3"), "chrome")
	if f.svc.plays.get(first.ID) != nil || f.svc.plays.get(third.ID) == nil || len(f.svc.plays.all()) != 2 {
		t.Errorf("ann at her limit kept her oldest: %d tickets", len(f.svc.plays.all()))
	}
	f.play(bob, ref("m1"), "chrome")
	w := f.do("POST", "/api/v1/playback", cat, map[string]any{"item": ref("m1").String(), "profile": "chrome"})
	expect(t, w, http.StatusServiceUnavailable, "busy")

	for range maxProbesPerUser {
		f.svc.plays.startProbe(annID)
	}
	w = f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref("m4").String(), "profile": "chrome"})
	expect(t, w, http.StatusTooManyRequests, "busy")
	for range maxProbesPerUser {
		f.svc.plays.endProbe(annID)
	}
	f.play(ann, ref("m4"), "chrome")
}

// A ticket ends when its user may no longer play it.
func TestTicketsEndOnAccessChange(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	src := f.playSource(admin, "fakeplay", "films")
	ref := source.Ref{Source: src, Item: "m1"}
	ctx := context.Background()
	drain := func() bool {
		select {
		case <-f.svc.plays.recheck:
			return true
		default:
			return false
		}
	}
	drain()

	// Out of the source's policy: an admin change asks for a recheck.
	tk := f.play(ann, ref, "chrome")
	g := f.do("POST", "/api/v1/admin/groups", admin, map[string]any{"name": "nothing", "policy": map[string]any{"sources": []string{}}})
	expect(t, g, http.StatusCreated, "")
	drain()
	expect(t, f.do("PUT", "/api/v1/admin/groups/"+decode[Group](t, g).ID+"/members/"+annID, admin, nil), http.StatusOK, "")
	if !drain() {
		t.Error("membership change asked for no recheck")
	}
	f.svc.recheck(ctx, false)
	if f.svc.plays.get(tk.ID) == nil {
		t.Fatal("a quick recheck ended a signed-in user's ticket")
	}
	f.svc.recheck(ctx, true)
	if f.svc.plays.get(tk.ID) != nil {
		t.Error("ticket kept after its source was taken away")
	}
	f.exec(`DELETE FROM group_members WHERE user_id = ?`, annID)

	// Disabled: the signed URL stops at once, and the ticket ends.
	tk = f.play(ann, ref, "chrome")
	f.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, annID)
	if w := f.get(tk.URL, "", nil); w.Code != http.StatusNotFound {
		t.Errorf("disabled user's URL: %d", w.Code)
	}
	f.svc.recheck(ctx, false)
	if f.svc.plays.get(tk.ID) != nil {
		t.Error("disabled user's ticket kept")
	}
	f.exec(`UPDATE users SET disabled = 0 WHERE id = ?`, annID)

	// Signed out of the sign-in it was made in.
	tk = f.play(ann, ref, "chrome")
	f.exec(`DELETE FROM sessions WHERE user_id = ?`, annID)
	if w := f.get(tk.URL, "", nil); w.Code != http.StatusNotFound {
		t.Errorf("signed-out user's URL: %d", w.Code)
	}
	f.svc.recheck(ctx, false)
	if f.svc.plays.get(tk.ID) != nil {
		t.Error("signed-out user's ticket kept")
	}
}

// At shutdown every ticket ends at once, and slow sources don't hold the
// last writes past the limit.
func TestShutdownFlush(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	shared := f.playSource(admin, "fakeplay", "films")
	perUser := f.playSource(admin, "fakeplayuser", "library")
	expect(t, f.do("PUT", "/api/v1/admin/sources/"+perUser+"/accounts/"+annID, admin, map[string]any{"account_id": "jf-ann"}),
		http.StatusOK, "")
	f.svc.pb.MaxPerUser = 0
	for _, item := range []string{"slow1", "slow2", "slow3"} {
		tk := f.play(ann, source.Ref{Source: perUser, Item: item}, "chrome")
		f.svc.plays.get(tk.ID).dirty = true
	}
	tk := f.play(ann, source.Ref{Source: shared, Item: "m1"}, "chrome")
	expect(t, f.do("POST", "/api/v1/playback/"+tk.ID+"/progress", ann, map[string]any{"position_ms": 1000}), http.StatusNoContent, "")
	expect(t, f.do("POST", "/api/v1/playback/"+tk.ID+"/progress", ann, map[string]any{"position_ms": 7000}), http.StatusNoContent, "")

	defer func(d time.Duration) { shutdownFlush = d }(shutdownFlush)
	shutdownFlush = 500 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		f.svc.RunPlayback(ctx)
		close(done)
	}()
	start := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(shutdownFlush + 5*time.Second):
		t.Fatal("RunPlayback didn't return")
	}
	if d := time.Since(start); d > shutdownFlush+2*time.Second {
		t.Errorf("shutdown took %v", d)
	}
	if len(f.svc.plays.all()) != 0 {
		t.Error("tickets left")
	}
	if p, _ := f.svc.watch.Get(context.Background(), annID, source.Ref{Source: shared, Item: "m1"}); p.At != 7*time.Second {
		t.Errorf("last position %+v", p)
	}
}

// At the server's limit, a user's new play ends their own direct tickets
// that have gone silent (an app killed mid-play), never a busy one or
// another user's.
func TestSilentDirectYields(t *testing.T) {
	f := newFixture(t, 0)
	f.svc.pb.MaxSessions = 2
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	_, cat := f.user("cat", false)
	src := f.playSource(admin, "fakeplay", "films")
	ref := func(item string) source.Ref { return source.Ref{Source: src, Item: item} }
	silence := func(id string) {
		tk := f.svc.plays.get(id)
		tk.mu.Lock()
		tk.lastActive = time.Now().Add(-2 * directYield)
		tk.mu.Unlock()
	}

	old := f.play(ann, ref("m1"), "chrome")
	other := f.play(bob, ref("m2"), "chrome")
	// Both fresh: busy.
	w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref("m3").String(), "profile": "chrome"})
	expect(t, w, http.StatusServiceUnavailable, "busy")

	// Bob's ticket gone silent is not ann's to end, nor cat's.
	silence(other.ID)
	w = f.do("POST", "/api/v1/playback", cat, map[string]any{"item": ref("m3").String(), "profile": "chrome"})
	expect(t, w, http.StatusServiceUnavailable, "busy")
	if f.svc.plays.get(other.ID) == nil {
		t.Fatal("another user's silent ticket ended")
	}

	// Ann's own silent ticket gives way to her new play.
	silence(old.ID)
	tk := f.play(ann, ref("m3"), "chrome")
	if f.svc.plays.get(old.ID) != nil || f.svc.plays.get(tk.ID) == nil || f.svc.plays.get(other.ID) == nil {
		t.Errorf("tickets after the yield: old %v new %v bob %v",
			f.svc.plays.get(old.ID) != nil, f.svc.plays.get(tk.ID) != nil, f.svc.plays.get(other.ID) != nil)
	}
	if !strings.Contains(f.logs.String(), "ending the user's silent direct ticket") {
		t.Error("the yield isn't logged")
	}
}

// A direct ticket nothing ever used ends after directUnused; one a player
// reported on lasts until directIdle.
func TestUnusedDirectEndsSooner(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakeplay", "films")
	ctx := context.Background()

	unused := f.play(ann, source.Ref{Source: src, Item: "m1"}, "chrome")
	used := f.play(ann, source.Ref{Source: src, Item: "m2"}, "chrome")
	expect(t, f.do("POST", "/api/v1/playback/"+used.ID+"/progress", ann, map[string]any{"position_ms": 1000, "paused": true}),
		http.StatusNoContent, "")
	f.svc.sweep(ctx, time.Now().Add(directUnused-10*time.Second))
	if f.svc.plays.get(unused.ID) == nil {
		t.Fatal("unused ticket swept early")
	}
	f.svc.sweep(ctx, time.Now().Add(directUnused+time.Second))
	if f.svc.plays.get(unused.ID) != nil {
		t.Error("unused ticket kept")
	}
	if f.svc.plays.get(used.ID) == nil {
		t.Error("a reported-on ticket swept before directIdle")
	}
}
