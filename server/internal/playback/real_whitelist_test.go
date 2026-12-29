//go:build unix

package playback

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Every container the library and channels come in probes through
// formatWhitelist over HTTP, HLS with MPEG-TS and with fragmented-MP4
// segments included, and a demuxer outside it does not: NUT, which
// FFmpeg reads as readily as any, and an ffconcat script naming a file of
// the server's are refused.
func TestRealFormatWhitelist(t *testing.T) {
	ffmpeg, ffprobe := realTools(t)
	dir := t.TempDir()
	in := makeChannel(t, ffmpeg, dir, h264Progressive, 4*time.Second, 0)
	remux := func(name string, args ...string) {
		t.Helper()
		full := append([]string{"-hide_banner", "-loglevel", "error", "-y", "-i", in}, args...)
		if out, err := exec.Command(ffmpeg, append(full, filepath.Join(dir, name))...).CombinedOutput(); err != nil {
			t.Fatalf("making %s: %v %s", name, err, out)
		}
	}
	remux("m.mkv", "-c", "copy")
	remux("m.mp4", "-c", "copy")
	remux("m.mov", "-c", "copy")
	remux("m.flv", "-c", "copy")
	remux("m.avi", "-c:v", "mpeg4", "-c:a", "mp3")
	remux("m.mpg", "-c:v", "mpeg2video", "-c:a", "mp2")
	remux("m.wmv", "-c:v", "wmv2", "-c:a", "wmav2")
	remux("m.m2ts", "-c", "copy")
	remux("m.nut", "-c", "copy") // FFmpeg's own container: reads anywhere, used nowhere
	for _, kind := range []string{"mpegts", "fmp4"} {
		if err := os.Mkdir(filepath.Join(dir, kind), 0o700); err != nil {
			t.Fatal(err)
		}
		remux(kind+"/master.m3u8", "-c", "copy", "-bsf:a", "aac_adtstoasc", "-map", "0:v", "-map", "0:a", "-f", "hls", "-hls_time", "2",
			"-hls_segment_type", kind, "-var_stream_map", "v:0,agroup:a a:0,agroup:a", "-master_pl_name", "master.m3u8",
			"-hls_segment_filename", filepath.Join(dir, kind, "s%v_%03d.seg"), filepath.Join(dir, kind, "m%v.m3u8"))
	}
	secret := filepath.Join(dir, "secret.ts")
	if err := os.Link(in, secret); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "list.txt"), []byte("ffconcat version 1.0\nfile '"+secret+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	up := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer up.Close()
	u, _ := url.Parse(up.URL)
	p := &Prober{FFprobe: ffprobe, Timeout: 20 * time.Second, Policy: source.URLPolicy{AllowHosts: []string{u.Host}},
		Env: relayEnv(up.URL)}
	for _, c := range []struct{ path, container string }{
		{"m.mkv", "mkv"}, {"m.mp4", "mp4"}, {"m.mov", "mp4"}, {"m.flv", "flv"}, {"m.avi", "avi"},
		{"m.mpg", "mpeg"}, {"m.wmv", "asf"}, {"m.m2ts", "ts"},
		{"mpegts/master.m3u8", "hls"}, {"fmp4/master.m3u8", "hls"},
	} {
		m, err := p.Probe(context.Background(), source.Stream{URL: up.URL + "/" + c.path, Container: c.container})
		if err != nil || m.Video == nil || len(m.Audio) == 0 {
			t.Errorf("%s: %v, video %v, %d audio", c.path, err, m.Video, len(m.Audio))
		}
	}
	for _, path := range []string{"m.nut", "list.txt"} {
		if m, err := p.Probe(context.Background(), source.Stream{URL: up.URL + "/" + path}); err == nil {
			t.Errorf("%s probed outside the whitelist: %+v", path, m)
		}
	}
}

// With the relay as its proxy (api.Relay.Env), a request ffprobe makes for
// any other host, which only a playlist the relay didn't rewrite could name,
// goes to the relay and never to that host.
func TestRealProxyKeepsRequestsOnTheRelay(t *testing.T) {
	_, ffprobe := realTools(t)
	var strayed atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { strayed.Add(1) }))
	defer other.Close()
	var mu sync.Mutex
	proxied := map[string]bool{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := r.URL.Host; h != r.Host || h == other.Listener.Addr().String() {
			mu.Lock()
			proxied[h] = true
			mu.Unlock()
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXTINF:2,\n" + other.URL + "/s.ts\n#EXT-X-ENDLIST\n"))
	}))
	defer up.Close()
	u, _ := url.Parse(up.URL)
	p := &Prober{FFprobe: ffprobe, Timeout: 20 * time.Second, Policy: source.URLPolicy{AllowHosts: []string{u.Host}}, Env: relayEnv(up.URL)}
	if m, err := p.Probe(context.Background(), source.Stream{URL: up.URL + "/x.m3u8", Container: "hls"}); err == nil {
		t.Errorf("probed: %+v", m)
	}
	mu.Lock()
	defer mu.Unlock()
	if n := strayed.Load(); n != 0 || !proxied[other.Listener.Addr().String()] {
		t.Errorf("%d requests reached the other host; the relay was asked for %v", n, proxied)
	}
}
