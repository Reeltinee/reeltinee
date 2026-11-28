//go:build unix

package playback

import (
	"bytes"
	"context"
	"encoding/json"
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

// TestRealNewPlayerFile probes an MKV with a SubRip track as the new
// player asks, and reads its subtitle as WebVTT from a position, through
// the real FFmpeg.
func TestRealNewPlayerFile(t *testing.T) {
	ffmpeg, ffprobe := realTools(t)
	dir := t.TempDir()
	srt := filepath.Join(dir, "subs.srt")
	if err := os.WriteFile(srt, []byte("1\n00:00:01,000 --> 00:00:02,000\nfirst\n\n"+
		"2\n00:00:05,000 --> 00:00:06,000\nsecond\n\n3\n00:00:08,000 --> 00:00:09,000\nthird\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=320x240:rate=24:duration=10",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=10", "-i", srt,
		"-map", "0", "-map", "1", "-map", "2", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-c:s", "srt", filepath.Join(dir, "film.mkv")).CombinedOutput(); err != nil {
		t.Fatalf("making the film: %v\n%s", err, b)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	policy := source.URLPolicy{AllowHosts: []string{u.Hostname()}}
	stream := source.Stream{URL: srv.URL + "/film.mkv"}
	ctx := context.Background()

	p := &Prober{FFprobe: ffprobe, Policy: policy}
	m, err := p.Probe(ctx, stream)
	if err != nil {
		t.Fatal(err)
	}
	sub := 2
	if why := NewPlayerUnplayable(m, 1, &sub); why != "" {
		t.Fatalf("unplayable: %s", why)
	}
	out, err := p.ProbeFile(ctx, stream, "streams")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Streams []struct {
			CodecName string `json:"codec_name"`
		} `json:"streams"`
		Format map[string]any `json:"format"`
	}
	if err := json.Unmarshal(out, &doc); err != nil || len(doc.Streams) != 3 || doc.Streams[0].CodecName != "h264" ||
		doc.Format["format_name"] != "matroska,webm" || strings.Contains(string(out), srv.URL) {
		t.Errorf("streams probe %v: %s", err, out)
	}
	out, err = p.ProbeFile(ctx, stream, "frame")
	if err != nil || !bytes.Contains(out, []byte(`"frames"`)) {
		t.Errorf("frame probe %v: %s", err, out)
	}

	mgr, err := NewManager(Config{FFmpeg: ffmpeg, WorkDir: t.TempDir(), Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mgr.Close(ctx) })
	var vtt bytes.Buffer
	flushes := 0
	if err := mgr.StreamSubtitle(ctx, &vtt, func() { flushes++ }, stream, 2, 4500*time.Millisecond, 0); err != nil {
		t.Fatal(err)
	}
	got := vtt.String()
	// The cues keep the item's times. FFmpeg starts at the keyframe
	// before from, so a cue or two before it may come too.
	if !strings.HasPrefix(got, "WEBVTT") || !strings.Contains(got, "00:05.000 --> 00:06.000\nsecond") ||
		!strings.Contains(got, "00:08.000 --> 00:09.000\nthird") || flushes == 0 {
		t.Errorf("WebVTT from 4.5 s (%d flushes):\n%s", flushes, got)
	}
}
