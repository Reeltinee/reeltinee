//go:build unix

package playback

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestRealPlacebo runs DetectPlacebo and the libplacebo filters of the
// NVENC tone-mapping chains through the real FFmpeg on a Vulkan device.
// It needs REELTINEE_TEST_VULKAN=1 besides REELTINEE_TEST_FFMPEG=1: CI runs it in
// RUN_IMAGE with Mesa's lavapipe (a software Vulkan driver) added. There
// is no CUDA there, so the CUDA ends of the chains (hwupload_cuda, the
// interop's hwupload) run only on a real GPU, where DetectPlacebo's
// interop probe tries them at startup.
func TestRealPlacebo(t *testing.T) {
	ffmpeg, ffprobe := realTools(t)
	if os.Getenv("REELTINEE_TEST_VULKAN") != "1" {
		t.Skip("REELTINEE_TEST_VULKAN=1 runs libplacebo on a real Vulkan device")
	}
	ctx := context.Background()
	p, reason := DetectPlacebo(ctx, PlaceboOptions{FFmpeg: ffmpeg, Timeout: time.Minute})
	t.Logf("DetectPlacebo: %s (%s)", p, reason)
	if p != PlaceboHost || !strings.Contains(reason, "not shared with CUDA") {
		t.Fatalf("DetectPlacebo = %s %q, want host without CUDA", p, reason)
	}

	// A 10-bit HEVC HDR10 clip, as a 4K film is but smaller.
	dir := t.TempDir()
	src := filepath.Join(dir, "hdr10.mkv")
	gen := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi",
		"-i", "testsrc2=size=1280x720:rate=24:duration=2,format=yuv420p10le",
		"-c:v", "libx265", "-x265-params", "log-level=error:colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc",
		"-color_primaries", "bt2020", "-color_trc", "smpte2084", "-colorspace", "bt2020nc", "-color_range", "tv", src)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("making the clip: %v\n%s", err, out)
	}
	v := VideoStream{Index: 0, Codec: "hevc", Width: 1280, Height: 720, HDR: HDR10, BitDepth: 10}
	plan := VideoPlan{Action: Encode, Codec: "h264", Tonemap: true, MaxHeight: 480}

	for _, c := range []struct {
		name string
		e    Encoder
		// cut takes the part of the chain between its CUDA ends.
		from, to string
	}{
		// Hardware decode: after hwdownload, before hwupload_cuda.
		{"host", Encoder{Accel: NVENC, Libplacebo: PlaceboHost}, "hwdownload,", ",hwupload_cuda"},
		// Software decode: libplacebo writes the final size.
		{"sw decode", Encoder{Accel: NVENC, Libplacebo: PlaceboHost, HWDecode: []string{}}, "", ",hwupload_cuda"},
	} {
		_, post, err := c.e.videoArgs(v, plan, "4", false)
		if err != nil {
			t.Fatal(err)
		}
		vf := argAfter(post, "-vf")
		i := strings.Index(vf, c.from)
		j := strings.Index(vf, c.to)
		if i < 0 || j < 0 || !strings.Contains(vf[i:j], "libplacebo=") {
			t.Fatalf("%s: chain %q", c.name, vf)
		}
		chain := vf[i+len(c.from) : j]
		out := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "-")+".mp4")
		args := append([]string{"-hide_banner", "-loglevel", "error", "-y"}, vulkanDevice()...)
		args = append(args, "-i", src, "-vf", chain, "-c:v", "libx264", "-preset", "ultrafast", "-t", "1", out)
		if b, err := exec.Command(ffmpeg, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %q: %v\n%s", c.name, chain, err, b)
		}
		var probe struct {
			Streams []struct {
				Width          int    `json:"width"`
				Height         int    `json:"height"`
				PixFmt         string `json:"pix_fmt"`
				ColorRange     string `json:"color_range"`
				ColorSpace     string `json:"color_space"`
				ColorTransfer  string `json:"color_transfer"`
				ColorPrimaries string `json:"color_primaries"`
			} `json:"streams"`
		}
		b, err := exec.Command(ffprobe, "-v", "error", "-select_streams", "v:0", "-show_streams", "-of", "json", out).Output()
		if err != nil || json.Unmarshal(b, &probe) != nil || len(probe.Streams) != 1 {
			t.Fatalf("%s: ffprobe: %v\n%s", c.name, err, b)
		}
		s := probe.Streams[0]
		t.Logf("%s: %q -> %+v", c.name, chain, s)
		// The host chain's scale_cuda (before hwdownload) sizes the
		// picture on a GPU; here it isn't run, so only the software chain
		// is scaled.
		w, h := 1280, 720
		if c.name == "sw decode" {
			w, h = toneSize(v, plan) // 852x478: the 16:9 box 480 high
		}
		if s.Width != w || s.Height != h || s.PixFmt != "yuv420p" || s.ColorRange != "tv" ||
			s.ColorSpace != "bt709" || s.ColorTransfer != "bt709" || s.ColorPrimaries != "bt709" ||
			!slices.Contains([]string{"yuv420p"}, s.PixFmt) {
			t.Errorf("%s: output %+v, want %dx%d BT.709 limited range", c.name, s, w, h)
		}
	}
}
