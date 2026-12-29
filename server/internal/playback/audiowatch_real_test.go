//go:build unix

package playback

import (
	"bytes"
	"context"
	"errors"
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

// realSwitch writes two provider clips with the same PIDs, the first with
// audio codec first, the second (secs long) with second, concatenated as
// Dispatcharr switches a channel mid-connection, and runs them through the
// live ingest's arguments for media (as production builds them: after
// LiveIngestMedia). It returns what audioWatch saw on the ingest's output:
// the format changes, and whether the audio starved.
func realSwitch(t *testing.T, first, second string, secs int, track AudioTrack) (changes [][2]audioSig, starved bool) {
	t.Helper()
	ffmpeg, _ := realTools(t)
	dir := t.TempDir()
	clip := func(name, acodec string, dur int, offset string) []byte {
		args := []string{"-f", "lavfi", "-i", "testsrc2=size=160x90:rate=25",
			"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000",
			"-t", strconv.Itoa(dur), "-map", "0:v", "-map", "1:a",
			"-c:v", "libx264", "-preset", "ultrafast", "-g", "25", "-pix_fmt", "yuv420p",
			"-c:a", acodec, "-ac", "2", "-b:a", "128k",
			"-streamid", "0:256", "-streamid", "1:257",
			"-muxdelay", "0", "-muxpreload", "0", "-output_ts_offset", offset}
		if acodec == "aac" {
			args = append(args, "-profile:a", "aac_low")
		}
		path := filepath.Join(dir, name)
		runFFmpeg(t, ffmpeg, append(args, "-f", "mpegts", path)...)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	in := append(clip("a.ts", first, 3, "10"), clip("b.ts", second, secs, "13")...)
	if err := os.WriteFile(filepath.Join(dir, "switch.ts"), in, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	track.Index, track.Default = 1, true
	m := LiveIngestMedia(MediaInfo{Container: "ts", Video: &VideoStream{Index: 0, Codec: "h264"}, Audio: []AudioTrack{track}})
	written, _ := m.AudioByIndex(1)
	args, err := IngestArgs(Job{Live: true, Stream: source.Stream{URL: srv.URL + "/switch.ts"}, Media: m,
		Decision: Decision{Method: Remux, Video: VideoPlan{Action: Copy}, Audio: AudioPlan{Index: 1, Action: Copy, Codec: written.Codec}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	// A converting ingest that read undecodable frames ends a finished
	// file with a failing status (FFmpeg's decode error rate); a live run
	// never reaches its end that way, since the watch restarts it first.
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || len(out) == 0) {
		t.Fatalf("ingest: %v\n%s", err, stderr.String())
	}
	w := audioWatch{}
	if sig, ok := expectedAudioSig(written); ok {
		w.want = &sig
	}
	for b := out; len(b) > 0; {
		n := min(4096, len(b))
		w.feed(b[:n], func(_ int, from, to audioSig) bool {
			changes = append(changes, [2]audioSig{from, to})
			return true
		})
		starved = starved || w.starved()
		b = b[n:]
	}
	return changes, starved
}

// A channel whose AAC-LC the ingest copies switches to an AC-3 provider:
// the copy carries AC-3 frames under the AAC stream, and the watch sees
// them.
func TestRealAudioWatchCopiedAACToAC3(t *testing.T) {
	changes, _ := realSwitch(t, "aac", "ac3", 3, AudioTrack{Codec: "aac", Profile: "LC", Channels: 2, SampleRate: 48000})
	if len(changes) != 1 || changes[0][0].Kind != "aac" || changes[0][1].Kind != "ac3" {
		t.Fatalf("changes %v, want one aac -> ac3", changes)
	}
}

// A channel whose AC-3 the ingest converts to AAC-LC switches to an AAC
// provider: FFmpeg's AC-3 decoder can't read the new frames, the sound
// stops while the picture runs on, and the watch calls it starved (its
// output stays AAC-LC, so no change of format shows).
func TestRealAudioWatchConvertedAC3ToAAC(t *testing.T) {
	changes, starved := realSwitch(t, "ac3", "aac", 9, AudioTrack{Codec: "ac3", Channels: 2, SampleRate: 48000})
	if len(changes) != 0 {
		t.Errorf("changes %v, want none: the converted output stays AAC-LC", changes)
	}
	if !starved {
		t.Fatal("audio not seen as starved after the switch")
	}
}
