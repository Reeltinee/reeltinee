//go:build unix

package playback

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// TestFFmpegEndToEnd runs the real FFmpeg and ffprobe, when on PATH, on a
// generated clip served over HTTP: probe, decide, then remux and a
// software transcode, each served through ServePlaylist/ServeSegment.
func TestFFmpegEndToEnd(t *testing.T) {
	ffmpeg, err1 := exec.LookPath("ffmpeg")
	ffprobe, err2 := exec.LookPath("ffprobe")
	if err1 != nil || err2 != nil {
		t.Skip("ffmpeg and ffprobe not on PATH")
	}
	if testing.Short() {
		t.Skip("short")
	}
	dir := t.TempDir()
	clip := filepath.Join(dir, "clip.mkv")
	gen := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=25:duration=20",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=20",
		"-c:v", "libx264", "-preset", "ultrafast", "-g", "25", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", clip)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("making the clip: %v\n%s", err, out)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	policy := source.URLPolicy{AllowHosts: []string{u.Hostname()}}
	stream := source.Stream{URL: srv.URL + "/clip.mkv", Container: "mkv"}

	prober := &Prober{FFprobe: ffprobe, Policy: policy}
	m, err := prober.Probe(context.Background(), stream)
	if err != nil {
		t.Fatal(err)
	}
	if m.Container != "mkv" || m.Video == nil || m.Video.Height != 360 || len(m.Audio) != 1 || m.Duration < 19*time.Second {
		t.Fatalf("probe: %+v", m)
	}

	mgr, err := NewManager(Config{FFmpeg: ffmpeg, WorkDir: t.TempDir(), Policy: policy, Encoder: Encoder{Accel: Software}})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close(context.Background())

	remux, err := Decide(m, false, chrome, DecideOptions{})
	if err != nil || remux.Method != Remux {
		t.Fatalf("remux decision: %+v %v", remux, err)
	}
	transcode, err := Decide(m, false, chrome, DecideOptions{MaxHeight: 240, MaxHeightAll: true})
	if err != nil || transcode.Method != Transcode {
		t.Fatalf("transcode decision: %+v %v", transcode, err)
	}
	for name, d := range map[string]Decision{"remux": remux, "transcode": transcode} {
		t.Run(name, func(t *testing.T) {
			s, err := mgr.Start(context.Background(), StartRequest{UserID: "u", ItemKey: "clip", Stream: stream, Media: m, Decision: d})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Stop()
			rec := httptest.NewRecorder()
			mgr.ServePlaylist(rec, httptest.NewRequest("GET", "/", nil), s.ID(), VideoPlaylist, nil)
			p := parsePlaylist(rec.Body.String())
			if rec.Code != 200 || len(p.Segments) < 2 {
				t.Fatalf("playlist %d:\n%s", rec.Code, rec.Body.String())
			}
			for _, n := range []string{FilesFor(1).Init, p.Segments[0].Name} {
				rec := httptest.NewRecorder()
				mgr.ServeSegment(rec, httptest.NewRequest("GET", "/", nil), s.ID(), n)
				if rec.Code != 200 || rec.Body.Len() < 500 {
					t.Errorf("%s: %d, %d bytes", n, rec.Code, rec.Body.Len())
				}
			}
			res, err := s.Seek(context.Background(), 16*time.Second)
			if err != nil {
				t.Fatalf("seek: %v\n%s", err, s.Diagnostics())
			}
			// 16 s is past what the first run wrote unless it finished.
			if in := s.Info(); res.Restarted != (in.Offset == 16*time.Second) || !in.Running && !in.Complete {
				t.Errorf("seek: %+v, info %+v\n%s", res, in, s.Diagnostics())
			}
		})
	}
}
