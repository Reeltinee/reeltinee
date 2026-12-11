package playback

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// An H.264 channel with open GOPs, which sends its parameter sets only
// with its IDR pictures and marks other I-pictures as keyframes as well
// (a news channel: an IDR every 2 s, keyframes every half second). The raw segmenter
// cuts at every keyframe; each segment must still carry the parameter
// sets, so that the raw probe of any of them finds the picture's size and
// profile, and the Reeltinee engine's demuxer finds its decoder
// configuration.
func TestRealRawOpenGOPParameterSets(t *testing.T) {
	ffmpeg, ffprobe := realTools(t)
	dir := t.TempDir()
	run := func(dir string, name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %q: %v\n%s", name, args, err, tail(string(out), 10))
		}
	}
	// x264 in MP4 keeps its parameter sets in the header; MPEG-TS gets
	// them ahead of the IDR picture only, as the channel sends them.
	run(dir, ffmpeg, "-hide_banner", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=640x360:r=30", "-t", "10",
		"-c:v", "libx264", "-x264-params", "keyint=60:min-keyint=60:scenecut=0:open-gop=1:aud=1",
		"-force_key_frames", "expr:gte(t,n_forced*0.5)", "-forced-idr", "0", "in.mp4")
	run(dir, ffmpeg, "-hide_banner", "-v", "error", "-i", "in.mp4", "-c", "copy", "-f", "mpegts", "in.ts")

	for _, c := range []struct {
		codec string
		want  bool // every segment probes with its size
	}{{"h264", true}, {"", false}} {
		out := filepath.Join(dir, "raw-"+map[string]string{"h264": "h264", "": "none"}[c.codec])
		if err := os.Mkdir(out, 0o755); err != nil {
			t.Fatal(err)
		}
		in, err := os.Open(filepath.Join(dir, "in.ts"))
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(ffmpeg, RawArgs(1, 1, 0, c.codec, true)...)
		cmd.Dir, cmd.Stdin = out, in
		b, err := cmd.CombinedOutput()
		in.Close()
		if err != nil {
			t.Fatalf("raw segmenter: %v\n%s", err, b)
		}
		p, err := readPlaylist(filepath.Join(out, rawPlaylistFile(1, 1)))
		if err != nil || len(p.Segments) < 4 {
			t.Fatalf("%q: %d segments, %v", c.codec, len(p.Segments), err)
		}
		bad := 0
		for _, seg := range p.Segments {
			// As ServeRawProbe asks.
			cmd := exec.Command(ffprobe, append(append([]string{"-hide_banner", "-v", "error"}, rawProbeKinds["streams"]...),
				"-of", "json", "-protocol_whitelist", "file", "-format_whitelist", "mpegts", "-f", "mpegts", seg.Name)...)
			cmd.Dir = out
			b, err := cmd.Output()
			var doc struct {
				Streams []struct {
					Width   int
					Profile string
				}
			}
			if err != nil || json.Unmarshal(b, &doc) != nil || len(doc.Streams) == 0 {
				t.Fatalf("%q: probe of %s: %v %s", c.codec, seg.Name, err, b)
			}
			if s := doc.Streams[0]; s.Width != 640 || s.Profile != "High" {
				bad++
				if c.want {
					t.Errorf("%s: width %d, profile %q", seg.Name, s.Width, s.Profile)
				}
			}
		}
		if !c.want && bad == 0 {
			t.Errorf("without the parameter sets ahead of each keyframe, every segment probed whole: the clip no longer has the channel's gap")
		}
		t.Logf("%q: %d segments, %d without the picture's size", c.codec, len(p.Segments), bad)
	}
}
