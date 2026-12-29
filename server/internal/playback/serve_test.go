//go:build unix

package playback

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func get(t *testing.T, serve func(http.ResponseWriter, *http.Request), header ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/x", nil)
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	serve(w, r)
	return w
}

func startServed(t *testing.T, mode string, tweak func(*Config), env ...string) (testManager, *Session) {
	t.Helper()
	tm := newManager(t, mode, tweak, env...)
	s, err := tm.Start(context.Background(), request(t, "u1", remuxDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	return tm, s
}

func TestServePlaylists(t *testing.T) {
	tm, s := startServed(t, "forever", nil)
	sign := func(name string) string { return "/play/" + s.ID() + "/" + name + "?sig=x" }

	w := get(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), MasterPlaylist, sign) })
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/vnd.apple.mpegurl" ||
		!strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("master: %d %v", w.Code, w.Header())
	}
	body := w.Body.String()
	for _, want := range []string{
		`URI="/play/` + s.ID() + `/sub0.m3u8?sig=x"`,
		`NAME="English",LANGUAGE="eng"`,
		"RESOLUTION=1920x1080", "FRAME-RATE=23.976", `SUBTITLES="subs"`,
		"\n/play/" + s.ID() + "/video.m3u8?sig=x\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("master lacks %q:\n%s", want, body)
		}
	}

	w = get(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), VideoPlaylist, sign) })
	body = w.Body.String()
	if w.Code != 200 || !strings.Contains(body, `#EXT-X-MAP:URI="/play/`+s.ID()+`/r1_init.mp4?sig=x"`) ||
		!strings.Contains(body, "\n/play/"+s.ID()+"/r1_seg000000.m4s?sig=x\n") {
		t.Errorf("video: %d\n%s", w.Code, body)
	}

	w = get(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), "sub0.m3u8", nil) })
	if w.Code != 200 || !strings.Contains(w.Body.String(), "r1_sub0_000000.vtt") {
		t.Errorf("subtitle playlist: %d\n%s", w.Code, w.Body.String())
	}

	for _, name := range []string{"sub1.m3u8", "r1_video.m3u8", "../master.m3u8", "other.m3u8"} {
		w = get(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), name, nil) })
		if w.Code != 404 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	w = get(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, "nope", MasterPlaylist, nil) })
	if w.Code != 404 || !strings.Contains(w.Body.String(), "not_found") {
		t.Errorf("unknown session: %d %s", w.Code, w.Body.String())
	}
}

// A subtitle rendition is the video's playlist with the track's
// segments, each cut from the whole-file WebVTT along its media segment.
func TestServeSubtitleRendition(t *testing.T) {
	// The start waits for two segments, and no more come: the two playlists
	// compared below are of the same video.
	tm, s := startServed(t, "stall", nil, "FAKE_SEGMENTS=2")
	w := get(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), "sub0.m3u8", nil) })
	video := get(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), VideoPlaylist, nil) })
	want := subtitlePlaylist(video.Body.String(), FilesFor(1), 0)
	if w.Code != 200 || w.Body.String() != want || !strings.Contains(want, "#EXTINF:4.000000,\nr1_sub0_000001.vtt\n") {
		t.Errorf("%d %q", w.Code, w.Body.String())
	}
	vtt := "WEBVTT\n\n00:01.000 --> 00:02.000\nfirst\n\n00:05.000 --> 00:06.000\nsecond\n\n"
	os.WriteFile(filepath.Join(s.dir, "r1_sub0.vtt"), []byte(vtt), 0o600)
	for name, cue := range map[string]string{"r1_sub0_000000.vtt": "first", "r1_sub0_000001.vtt": "second"} {
		w := get(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeSegment(w, r, s.ID(), name) })
		if w.Code != 200 || w.Header().Get("Content-Type") != "text/vtt; charset=utf-8" ||
			!strings.HasPrefix(w.Body.String(), "WEBVTT\n"+vttTimestampMap+"\n") || strings.Count(w.Body.String(), "-->") != 1 ||
			!strings.Contains(w.Body.String(), cue) {
			t.Errorf("%s: %d %v %q", name, w.Code, w.Header(), w.Body.String())
		}
	}
	// A segment past the video's end is not cut; another track is not served.
	for _, name := range []string{"r1_sub0_000009.vtt", "r1_sub5_000000.vtt"} {
		if w := get(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeSegment(w, r, s.ID(), name) }); w.Code != 404 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
}

func TestServeSegments(t *testing.T) {
	tm, s := startServed(t, "forever", nil)
	serve := func(name string, header ...string) *httptest.ResponseRecorder {
		return get(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeSegment(w, r, s.ID(), name) }, header...)
	}
	for name, ct := range map[string]string{
		"r1_init.mp4":      "video/mp4",
		"r1_seg000000.m4s": "video/mp4",
	} {
		w := serve(name)
		if w.Code != 200 || w.Header().Get("Content-Type") != ct || w.Header().Get("Cache-Control") != "private, max-age=3600" {
			t.Errorf("%s: %d %v", name, w.Code, w.Header())
		}
	}
	w := serve("r1_seg000000.m4s", "Range", "bytes=0-99")
	if w.Code != http.StatusPartialContent || w.Body.Len() != 100 {
		t.Errorf("range: %d, %d bytes", w.Code, w.Body.Len())
	}
	w = serve("sub0.vtt")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "hello") || w.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("side file: %d %q", w.Code, w.Body.String())
	}
	for _, name := range []string{
		"../" + s.ID() + "/r1_init.mp4", "r1_init.mp4/..", "/etc/passwd", "r1_seg0.m4s",
		"r2_init.mp4", "r0_seg000000.m4s", "r1_sub1_000000.vtt", "sub1.vtt", MasterPlaylist,
		"r1_video.m3u8", "R1_init.mp4", "r1_init.mp4\x00", "",
	} {
		if w := serve(name); w.Code != 404 {
			t.Errorf("%q: %d", name, w.Code)
		}
	}
}

// A seek's restart drops the old run: its names are no longer served.
func TestServeAfterRestart(t *testing.T) {
	tm, s := startServed(t, "forever", nil)
	if _, err := s.Seek(context.Background(), 20*time.Minute); err != nil {
		t.Fatal(err)
	}
	serve := func(name string) int {
		return get(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeSegment(w, r, s.ID(), name) }).Code
	}
	if c := serve("r1_seg000000.m4s"); c != 404 {
		t.Errorf("old run's segment: %d", c)
	}
	if c := serve("r2_seg000000.m4s"); c != 200 {
		t.Errorf("new run's segment: %d", c)
	}
	w := get(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), VideoPlaylist, nil) })
	if !strings.Contains(w.Body.String(), "r2_seg000000.m4s") || strings.Contains(w.Body.String(), "r1_") {
		t.Errorf("playlist:\n%s", w.Body.String())
	}
}

// The next segment is waited for; one far ahead is not.
func TestServeWaitsForNextSegment(t *testing.T) {
	tm, s := startServed(t, "forever", nil, "FAKE_DELAY=150ms")
	p, _ := readPlaylist(filepath.Join(s.dir, "r1_video.m3u8"))
	next := len(p.Segments) + 1
	w := get(t, func(w http.ResponseWriter, r *http.Request) {
		tm.ServeSegment(w, r, s.ID(), fmt.Sprintf(FilesFor(1).SegmentPattern, next))
	})
	if w.Code != 200 {
		t.Errorf("next segment: %d", w.Code)
	}
	start := time.Now()
	w = get(t, func(w http.ResponseWriter, r *http.Request) {
		tm.ServeSegment(w, r, s.ID(), fmt.Sprintf(FilesFor(1).SegmentPattern, next+50))
	})
	if w.Code != 404 || time.Since(start) > time.Second {
		t.Errorf("far segment: %d after %v", w.Code, time.Since(start))
	}
}

// A stalled FFmpeg costs a request SegmentWait, not forever; a request
// that ends stops waiting.
func TestServeWaitIsBounded(t *testing.T) {
	tm, s := startServed(t, "stall", func(c *Config) { c.SegmentWait = 300 * time.Millisecond })
	start := time.Now()
	w := get(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeSegment(w, r, s.ID(), "r1_seg000003.m4s") })
	if d := time.Since(start); w.Code != 404 || d < 250*time.Millisecond || d > 2*time.Second {
		t.Errorf("stalled: %d after %v", w.Code, d)
	}

	tm.c.SegmentWait = time.Minute
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	r := httptest.NewRequest(http.MethodGet, "/x", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	start = time.Now()
	tm.ServeSegment(rec, r, s.ID(), "r1_seg000003.m4s")
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("canceled request waited %v", d)
	}
}

// A side file FFmpeg hasn't started is an empty WebVTT file.
func TestServeEmptySideFile(t *testing.T) {
	tm, s := startServed(t, "forever", func(c *Config) { c.SegmentWait = 200 * time.Millisecond })
	os.Remove(filepath.Join(s.dir, "r1_sub0.vtt"))
	w := get(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeSegment(w, r, s.ID(), "sub0.vtt") })
	if w.Code != 200 || w.Body.String() != "WEBVTT\n\n" {
		t.Errorf("%d %q", w.Code, w.Body.String())
	}
}

// Serving keeps a session from being reaped.
func TestServeTouchesSession(t *testing.T) {
	tm, s := startServed(t, "forever", func(c *Config) { c.IdleTimeout = 300 * time.Millisecond })
	for range 8 {
		get(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeSegment(w, r, s.ID(), "r1_init.mp4") })
		time.Sleep(100 * time.Millisecond)
	}
	if _, ok := tm.Get(s.ID()); !ok {
		t.Fatal("served session reaped")
	}
	time.Sleep(time.Second)
	if _, ok := tm.Get(s.ID()); ok {
		t.Error("idle session kept")
	}
}
