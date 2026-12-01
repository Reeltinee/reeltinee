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
	if why := NewPlayerUnplayable(m, 1, &sub, NewPlayerCaps{}); why != "" {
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

// TestRealNewPlayerHDR10 probes an HDR10 HEVC Main 10 film made by x265
// (BT.2020, PQ, mastering display and content light level) as a play
// and as the new player asks: the server hands it to the Reeltinee
// engine, which tone-maps it in the page, and the player's own probes
// carry the color description and HDR metadata it presents it by.
func TestRealNewPlayerHDR10(t *testing.T) {
	ffmpeg, ffprobe := realTools(t)
	dir := t.TempDir()
	if b, err := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=1920x1080:rate=24:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=2",
		"-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p10le", "-x265-params",
		"log-level=error:colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc:hdr10=1:repeat-headers=1:"+
			"master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,1):max-cll=1000,400",
		"-c:a", "eac3", "-b:a", "384k", filepath.Join(dir, "hdr10.mkv")).CombinedOutput(); err != nil {
		t.Fatalf("making the film: %v\n%s", err, b)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	p := &Prober{FFprobe: ffprobe, Policy: source.URLPolicy{AllowHosts: []string{u.Hostname()}}}
	stream := source.Stream{URL: srv.URL + "/hdr10.mkv"}
	ctx := context.Background()

	m, err := p.Probe(ctx, stream)
	if err != nil {
		t.Fatal(err)
	}
	if v := m.Video; m.Container != "mkv" || v == nil || v.Codec != "hevc" || v.BitDepth != 10 || v.HDR != HDR10 || v.DolbyVision {
		t.Fatalf("probed %s %+v", m.Container, m.Video)
	}
	if why := NewPlayerUnplayable(m, m.DefaultAudio(), nil, NewPlayerCaps{}); why != "" {
		t.Fatalf("unplayable: %s", why)
	}
	out, err := p.ProbeFile(ctx, stream, "streams")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Streams []map[string]any `json:"streams"`
	}
	if err := json.Unmarshal(out, &doc); err != nil || len(doc.Streams) != 2 {
		t.Fatalf("streams probe %v: %s", err, out)
	}
	for k, want := range map[string]string{"codec_name": "hevc", "profile": "Main 10", "pix_fmt": "yuv420p10le",
		"color_transfer": "smpte2084", "color_primaries": "bt2020", "color_space": "bt2020nc", "color_range": "tv"} {
		if got := doc.Streams[0][k]; got != want {
			t.Errorf("streams probe %s = %v, want %s", k, got, want)
		}
	}
	out, err = p.ProbeFile(ctx, stream, "frame")
	if err != nil || !bytes.Contains(out, []byte("Mastering display metadata")) || !bytes.Contains(out, []byte("Content light level metadata")) {
		t.Errorf("frame probe %v: %s", err, out)
	}
}
