//go:build unix

package playback

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// The ingest's conversion of a channel's HE-AAC to AAC-LC, through the real
// FFmpeg, across what a provider's stream does mid-play: an 11 s gap with
// nothing sent (the clock runs on), a frame-rate change (50 to 25 fps), a
// jump forward and a jump back. The source's AAC is signaled Main (no
// FFmpeg here encodes HE-AAC; LiveIngestMedia converts both). The output's
// sound is AAC-LC and starts each stretch with its picture, as a copied
// track does.
func TestRealIngestConvertsAAC(t *testing.T) {
	ffmpeg, ffprobe := realTools(t)
	dir := t.TempDir()
	// Stretches of the source: their start on the source's clock, length and frame rate.
	stretches := []struct {
		at, dur float64
		fps     int
	}{
		{1000, 10, 50},
		{1021, 10, 25}, // 11 s with nothing, then 25 fps
		{1131, 10, 25}, // a jump of 100 s forward
		{1133, 6, 25},  // and 8 s back
	}
	var src bytes.Buffer
	for i, s := range stretches {
		adts := filepath.Join(dir, fmt.Sprintf("a%d.aac", i))
		runFFmpeg(t, ffmpeg, "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", strconv.FormatFloat(s.dur, 'f', -1, 64),
			"-c:a", "aac", "-b:a", "96k", "-f", "adts", adts)
		b, err := os.ReadFile(adts)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(adts, adtsMain(t, b), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := filepath.Join(dir, fmt.Sprintf("s%d.ts", i))
		runFFmpeg(t, ffmpeg, "-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=320x180:rate=%d", s.fps), "-i", adts,
			"-t", strconv.FormatFloat(s.dur, 'f', -1, 64), "-map", "0:v", "-map", "1:a",
			"-c:v", "libx264", "-g", strconv.Itoa(s.fps), "-bf", "0", "-pix_fmt", "yuv420p", "-c:a", "copy",
			"-output_ts_offset", strconv.FormatFloat(s.at, 'f', -1, 64), "-muxdelay", "0", "-muxpreload", "0",
			"-f", "mpegts", ts)
		b, err = os.ReadFile(ts)
		if err != nil {
			t.Fatal(err)
		}
		src.Write(b)
	}
	in := filepath.Join(dir, "channel.ts")
	if err := os.WriteFile(in, src.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if p := streamProfiles(t, ffprobe, in); p["audio"] != "Main" {
		t.Fatalf("source audio profile %q, want Main", p["audio"])
	}

	m := LiveIngestMedia(MediaInfo{Container: "ts", Video: &VideoStream{Index: 0, Codec: "h264"},
		Audio: []AudioTrack{{Index: 1, Codec: "aac", Profile: "Main", Channels: 1, SampleRate: 48000, Default: true}}})
	// Served over HTTP, as the relay serves a channel: the ingest reads no files.
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	args, err := IngestArgs(Job{Live: true, Stream: source.Stream{URL: srv.URL + "/channel.ts"}, Media: m,
		Decision: Decision{Method: Remux, Video: VideoPlan{Action: Copy}, Audio: AudioPlan{Index: 1, Action: Copy, Codec: "aac"}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("ingest: %v\n%s", err, stderr.String())
	}
	got := filepath.Join(dir, "ingest.ts")
	if err := os.WriteFile(got, out, 0o600); err != nil {
		t.Fatal(err)
	}
	if p := streamProfiles(t, ffprobe, got); p["audio"] != "LC" || p["video"] != "High" {
		t.Fatalf("ingest output profiles %v, want High video and LC audio", p)
	}

	// Each stretch of the output's timeline: the picture's and the sound's
	// first timestamps. A stretch is where a stream's timestamps move by
	// more than a second from one packet to the next.
	video, audio := stretchStarts(t, ffprobe, got)
	t.Logf("video stretches %v, audio %v", video, audio)
	// The jump back is clamped by the muxer for both streams alike (as a
	// copy is), so three stretches remain, which the server's own seam
	// gate handles: the restart for a jump.
	if len(video) != 3 || len(audio) != 3 {
		t.Fatalf("stretches: video %v, audio %v; want 3 each", video, audio)
	}
	for i := range video {
		if d := audio[i] - video[i]; d < -0.1 || d > 0.1 {
			t.Errorf("stretch %d: sound starts %.3f s from the picture (%.3f against %.3f)", i, d, audio[i], video[i])
		}
	}
	if gap := video[1] - video[0]; gap < 20 || gap > 22 {
		t.Errorf("the gap's stretch starts %.3f s after the first, want 21 (the source's clock)", gap)
	}
}

// streamProfiles is ffprobe's profile of name's first video and audio stream.
func streamProfiles(t *testing.T, ffprobe, name string) map[string]string {
	t.Helper()
	out, err := exec.Command(ffprobe, "-v", "error", "-show_entries", "stream=codec_type,profile", "-of", "json", name).Output()
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Streams []struct {
			Type    string `json:"codec_type"`
			Profile string `json:"profile"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatal(err)
	}
	p := map[string]string{}
	for _, s := range v.Streams {
		if _, ok := p[s.Type]; !ok {
			p[s.Type] = s.Profile
		}
	}
	return p
}

// stretchStarts is where each stretch of name's video and audio starts, in
// seconds (stream 0 video, stream 1 audio).
func stretchStarts(t *testing.T, ffprobe, name string) (video, audio []float64) {
	t.Helper()
	out, err := exec.Command(ffprobe, "-v", "error", "-show_entries", "packet=stream_index,pts_time", "-of", "json", name).Output()
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Packets []struct {
			Stream int    `json:"stream_index"`
			PTS    string `json:"pts_time"`
		} `json:"packets"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatal(err)
	}
	last := map[int]float64{}
	starts := map[int][]float64{}
	for _, p := range v.Packets {
		pts, err := strconv.ParseFloat(p.PTS, 64)
		if err != nil {
			continue
		}
		if l, ok := last[p.Stream]; !ok || pts-l > 1 || l-pts > 1 {
			starts[p.Stream] = append(starts[p.Stream], pts)
		}
		last[p.Stream] = pts
	}
	return starts[0], starts[1]
}

// runFFmpeg runs ffmpeg with args (quiet, overwriting), failing the test on an error.
func runFFmpeg(t *testing.T, ffmpeg string, args ...string) {
	t.Helper()
	out, err := exec.Command(ffmpeg, append([]string{"-hide_banner", "-loglevel", "error", "-y"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg %q: %v\n%s", args, err, out)
	}
}
