//go:build unix

package playback

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// DetectPlacebo against the fake FFmpeg's Vulkan (FAKE_VULKAN).
func TestDetectPlacebo(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		env      []string
		hostOnly bool
		timeout  time.Duration
		want     Placebo
		reason   string
		probes   int
	}{
		{"interop", nil, false, 0, PlaceboInterop, "shares frames with CUDA", 2},
		{"host only", nil, true, 0, PlaceboHost, "not tried", 1},
		{"no cuda sharing", []string{"FAKE_VULKAN=host"}, false, 0, PlaceboHost,
			"not shared with CUDA, so frames go through system memory: [AVHWDeviceContext @ 0x5f] Device derivation failed: VK_ERROR_EXTENSION_NOT_PRESENT; Failed to set value 'vulkan=vk@cu'", 2},
		// A container whose host has no Vulkan ICD manifest.
		{"no icd", []string{"FAKE_VULKAN=none"}, false, 0, PlaceboOff,
			"no working Vulkan device: [AVHWDeviceContext @ 0x5f] Instance creation failure: VK_ERROR_INCOMPATIBLE_DRIVER; " +
				"Failed to set value 'vulkan=vk' for option 'init_hw_device'", 1},
		{"no filter", []string{"FAKE_NO_LIBPLACEBO=1"}, false, 0, PlaceboOff, "FFmpeg has no libplacebo filter", 0},
		{"hangs", []string{"FAKE_VULKAN=slow"}, false, 2 * time.Second, PlaceboOff, "no answer in 2s", 1},
	} {
		env, dir := fakeEnv(t, "ffmpeg", "ok", c.env...)
		got, reason := DetectPlacebo(context.Background(), PlaceboOptions{FFmpeg: exe, Env: env, HostOnly: c.hostOnly, Timeout: c.timeout})
		if got != c.want || !strings.Contains(reason, c.reason) {
			t.Errorf("%s: %s %q, want %s %q", c.name, got, reason, c.want, c.reason)
		}
		probes := fakeLines(t, dir, "probe_args")
		if len(probes) != c.probes {
			t.Errorf("%s: %d probes", c.name, len(probes))
		}
		// The probes run the filter strings sessions use.
		want := []string{strings.Join(placeboHostProbe(), "\x1f"), strings.Join(placeboInteropProbe(), "\x1f")}
		for i, p := range probes {
			if p != want[i] {
				t.Errorf("%s: probe %d %q", c.name, i, strings.Split(p, "\x1f"))
			}
		}
	}
	host, interop := strings.Join(placeboHostProbe(), " "), strings.Join(placeboInteropProbe(), " ")
	if !strings.Contains(host, "-init_hw_device vulkan=vk -filter_hw_device vk -f lavfi") || !strings.Contains(host, placebo+`:w=-2:h=min(ih\,360),format=nv12 -f null -`) {
		t.Errorf("host probe: %s", host)
	}
	if !strings.Contains(interop, "-init_hw_device cuda=cu -init_hw_device vulkan=vk@cu -filter_hw_device vk -f lavfi") ||
		!strings.Contains(interop, "-vf format=p010le,hwupload=derive_device=cuda,"+placeboInterop("-2", `min(ih\,360)`)+" -c:v h264_nvenc -f null -") {
		t.Errorf("interop probe: %s", interop)
	}
}

func hdrMedia() MediaInfo {
	m := testMedia()
	m.Video.Codec, m.Video.Level, m.Video.BitDepth, m.Video.PixFmt, m.Video.HDR = "hevc", 51, 10, "yuv420p10le", HDR10
	m.Video.Width, m.Video.Height = 3840, 2160
	return m
}

func hdrRequest(t *testing.T, user string) StartRequest {
	t.Helper()
	req := request(t, user, decision(t, hdrMedia(), chrome))
	req.Media = hdrMedia()
	if !req.Decision.Video.Tonemap {
		t.Fatalf("decision %+v", req.Decision.Video)
	}
	return req
}

func usesPlacebo(args []string) bool {
	return strings.Contains(strings.Join(args, " "), "libplacebo=")
}

func nvencPlacebo(c *Config) { c.Encoder = Encoder{Accel: NVENC, Libplacebo: PlaceboInterop} }

// A Vulkan failure at the start of a session starts it again on the CPU,
// and later sessions tone map on the CPU from the start.
func TestPlaceboFallsBackAtStart(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "forever", nvencPlacebo, "FAKE_VULKAN=none")
	s, err := tm.Start(context.Background(), hdrRequest(t, "u1"))
	if err != nil {
		t.Fatalf("%v; logs:\n%s", err, tm.logs.String())
	}
	defer s.Stop()
	runs := fakeRuns(t, tm.fake)
	if len(runs) != 2 || !usesPlacebo(runs[0]) || usesPlacebo(runs[1]) || !strings.Contains(argAfter(runs[1], "-vf"), zscaleChain) {
		t.Fatalf("runs %q", runs)
	}
	if slices.Contains(runs[1], "-init_hw_device") {
		t.Errorf("CPU run makes devices: %q", runs[1])
	}
	if !tm.placeboFailed.Load() || !strings.Contains(tm.logs.String(), "GPU tone mapping (libplacebo, Vulkan) failed") {
		t.Errorf("not demoted; logs:\n%s", tm.logs.String())
	}
	s2, err := tm.Start(context.Background(), hdrRequest(t, "u2"))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Stop()
	if runs := fakeRuns(t, tm.fake); len(runs) != 3 || usesPlacebo(runs[2]) {
		t.Errorf("second session: %d runs, last %q", len(runs), runs[len(runs)-1])
	}
}

// A session whose libplacebo works keeps it; a failure that isn't
// Vulkan's (the source) neither retries nor turns libplacebo off.
func TestPlaceboKeptOnOtherFailures(t *testing.T) {
	tm := newManager(t, "forever", nvencPlacebo)
	s, err := tm.Start(context.Background(), hdrRequest(t, "u1"))
	if err != nil {
		t.Fatal(err)
	}
	s.Stop()
	if runs := fakeRuns(t, tm.fake); len(runs) != 1 || !usesPlacebo(runs[0]) {
		t.Errorf("runs %q", runs)
	}

	tm = newManager(t, "fail", nvencPlacebo)
	if _, err := tm.Start(context.Background(), hdrRequest(t, "u1")); err == nil {
		t.Fatal("started")
	}
	if runs := fakeRuns(t, tm.fake); len(runs) != 1 || tm.placeboFailed.Load() {
		t.Errorf("%d runs, demoted %v", len(runs), tm.placeboFailed.Load())
	}
}

// A seek's new run falls back too, keeping the session.
func TestPlaceboFallsBackOnSeek(t *testing.T) {
	tm := newManager(t, "forever", nvencPlacebo)
	s, err := tm.Start(context.Background(), hdrRequest(t, "u1"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	// The GPU goes; the fake reads FAKE_VULKAN from the Config's Env.
	tm.c.Env = append(slices.Clone(tm.c.Env), "FAKE_VULKAN=none")
	res, err := s.Seek(context.Background(), 30*time.Minute)
	if err != nil || !res.Restarted {
		t.Fatalf("%+v %v", res, err)
	}
	runs := fakeRuns(t, tm.fake)
	if len(runs) != 3 || !usesPlacebo(runs[1]) || usesPlacebo(runs[2]) || argAfter(runs[2], "-ss") == "" {
		t.Errorf("runs %q", runs)
	}
}

// A live channel whose Vulkan device is lost while it plays goes on,
// restarted with the CPU chain, instead of ending.
func TestPlaceboLiveDeviceLost(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "forever", nvencPlacebo, "FAKE_VULKAN=lost", "FAKE_SEGMENTS=4")
	m := liveMedia()
	m.Video.Codec, m.Video.BitDepth, m.Video.PixFmt, m.Video.HDR, m.Video.Interlaced = "hevc", 10, "yuv420p10le", HDR10, false
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", m, chrome), LiveOptions{Key: "k"})
	if err != nil {
		t.Fatalf("%v; logs:\n%s", err, tm.logs.String())
	}
	defer s.Stop()
	deadline := time.Now().Add(5 * time.Second)
	for len(fakeRuns(t, tm.fake)) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("no restart; logs:\n%s", tm.logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	runs := fakeRuns(t, tm.fake)
	if !usesPlacebo(runs[0]) || usesPlacebo(runs[1]) || argAfter(runs[1], "-start_number") == "" {
		t.Errorf("runs %q", runs)
	}
	if err := s.waitReady(context.Background(), s.current(), 5*time.Second); err != nil || s.current().n != 2 {
		t.Fatalf("restarted run: %v", err)
	}
	if _, ok := tm.Get(s.ID()); !ok {
		t.Fatal("the session ended")
	}
	if !strings.Contains(tm.logs.String(), "reason=\"GPU tone mapping failed\"") {
		t.Errorf("logs:\n%s", tm.logs.String())
	}
}

// A live channel whose Vulkan fails at once starts on the CPU.
func TestPlaceboLiveFallsBackAtStart(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "forever", nvencPlacebo, "FAKE_VULKAN=none")
	m := liveMedia()
	m.Video.Codec, m.Video.BitDepth, m.Video.PixFmt, m.Video.HDR, m.Video.Interlaced = "hevc", 10, "yuv420p10le", HDR10, false
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", m, chrome), LiveOptions{Key: "k"})
	if err != nil {
		t.Fatalf("%v; logs:\n%s", err, tm.logs.String())
	}
	defer s.Stop()
	runs := fakeRuns(t, tm.fake)
	if len(runs) != 2 || !usesPlacebo(runs[0]) || usesPlacebo(runs[1]) {
		t.Errorf("runs %q", runs)
	}
	if _, ok := tm.Get(s.ID()); !ok || s.current() == nil || s.current().exited() {
		t.Fatal("the session isn't running")
	}
}
