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
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// A real FFmpeg HLS stream (H.264 and AAC in MPEG-TS segments, under a
// master) passed through: ffprobe reads the renamed playlists and
// segments as the stream they are, through the session alone.
func TestRealPass(t *testing.T) {
	ffmpeg, ffprobe := realTools(t)
	dir := t.TempDir()
	in := makeChannel(t, ffmpeg, dir, h264Progressive, 12*time.Second, 0)
	hls := filepath.Join(dir, "hls")
	if err := os.Mkdir(hls, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-i", in, "-c", "copy", "-f", "hls",
		"-hls_time", "2", "-hls_list_size", "0", "-master_pl_name", "master.m3u8",
		"-hls_segment_filename", filepath.Join(hls, "seg%03d.ts"), filepath.Join(hls, "media.m3u8"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("making HLS: %v %s", err, out)
	}
	up := httptest.NewServer(http.FileServer(http.Dir(hls)))
	defer up.Close()
	u, _ := url.Parse(up.URL)

	mgr, err := NewManager(Config{FFmpeg: ffmpeg, WorkDir: t.TempDir(), Policy: source.URLPolicy{AllowHosts: []string{u.Host}}})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close(context.Background())
	m := MediaInfo{Container: "hls", Video: &VideoStream{Index: 0, Codec: "h264", Profile: "High", Level: 31, PixFmt: "yuv420p",
		BitDepth: 8, Width: 1280, Height: 720, FrameRate: "30/1"},
		Audio: []AudioTrack{{Index: 1, Codec: "aac", Profile: "LC", Channels: 2, SampleRate: 48000, Default: true}}}
	d, err := Decide(m, false, chrome, DecideOptions{Live: true})
	if err != nil {
		t.Fatal(err)
	}
	s, err := mgr.StartPass(context.Background(), StartRequest{UserID: "u", ItemKey: "ch", Media: m, Decision: d,
		Stream: source.Stream{URL: up.URL + "/master.m3u8", Container: "hls", Live: true}}, LiveOptions{Key: "ch"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if strings.HasSuffix(name, ".m3u8") {
			mgr.ServePlaylist(w, r, s.ID(), name, nil)
			return
		}
		mgr.ServeSegment(w, r, s.ID(), name)
	}))
	defer front.Close()
	out, err := exec.Command(ffprobe, "-v", "error", "-show_entries", "stream=codec_name", "-of", "csv=p=0",
		front.URL+"/"+MasterPlaylist).CombinedOutput()
	got := strings.Fields(string(out))
	if err != nil || len(got) < 2 || got[0] != "h264" || got[1] != "aac" {
		t.Fatalf("ffprobe through the pass session: %v %q", err, out)
	}
	// And reads it through to the end.
	out, err = exec.Command(ffmpeg, "-v", "error", "-i", front.URL+"/"+MasterPlaylist, "-c", "copy", "-f", "null", "-").CombinedOutput()
	if err != nil {
		t.Fatalf("reading it through: %v %s", err, out)
	}
	if _, ok := mgr.Get(s.ID()); !ok {
		t.Fatal("the session ended")
	}
}
