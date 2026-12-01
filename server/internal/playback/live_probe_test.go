package playback

import (
	"context"
	"os"
	"strings"
	"testing"
)

// h264Live is a 720p60 H.264 channel, as ESPN 2 is.
func h264Live() MediaInfo {
	m := liveMedia()
	m.Video.Codec, m.Video.Profile, m.Video.Interlaced, m.Video.Width, m.Video.Height = "h264", "High", false, 1280, 720
	return m
}

// probeSizes is the -probesize of each encoder run's live pipe input.
func probeSizes(t *testing.T, dir string) []string {
	t.Helper()
	var sizes []string
	for _, a := range fakeRuns(t, dir) {
		if strings.Contains(strings.Join(a, " "), "-i pipe:0") {
			sizes = append(sizes, argAfter(a, "-probesize"))
		}
	}
	return sizes
}

// A channel whose video parameters come after the short probe starts
// again with the long one, and its later sessions start with it.
func TestLiveLongProbeAtStart(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "forever", nil, "FAKE_PARAMS=late")
	req := liveRequest(t, "ann", h264Live(), chrome)
	s, err := tm.StartLive(context.Background(), req, LiveOptions{Key: "k"})
	if err != nil {
		t.Fatalf("%v; logs:\n%s", err, tm.logs.String())
	}
	if got := probeSizes(t, tm.fake); len(got) != 2 || got[0] != "500000" || got[1] != "10000000" {
		t.Fatalf("probe sizes %q; logs:\n%s", got, tm.logs.String())
	}
	if _, ok := tm.Get(s.ID()); !ok || s.current() == nil || s.current().exited() {
		t.Fatal("the session isn't running")
	}
	if !strings.Contains(tm.logs.String(), "starting again with the long probe") {
		t.Errorf("logs:\n%s", tm.logs.String())
	}
	s.Stop()

	again, err := tm.StartLive(context.Background(), req, LiveOptions{Key: "k2"})
	if err != nil {
		t.Fatalf("%v; logs:\n%s", err, tm.logs.String())
	}
	defer again.Stop()
	if got := probeSizes(t, tm.fake); len(got) != 3 || got[2] != "10000000" {
		t.Errorf("probe sizes %q", got)
	}
}

// The same when a session started for the new player alone gets its
// encoder: the usual player's playlist waits for the second run instead
// of failing (the 503 behind the owner's fallback on ESPN 2).
func TestLiveLongProbeEnableHLS(t *testing.T) {
	checkGoroutines(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tm := newManager(t, "forever", func(c *Config) { c.FFprobe = exe }, "FAKE_PARAMS=late")
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", h264Live(), chrome), LiveOptions{Key: "k", RawOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if err := s.EnableHLS(context.Background()); err != nil {
		t.Fatalf("EnableHLS: %v; logs:\n%s", err, tm.logs.String())
	}
	if got := probeSizes(t, tm.fake); len(got) != 2 || got[0] != "500000" || got[1] != "10000000" {
		t.Fatalf("probe sizes %q; logs:\n%s", got, tm.logs.String())
	}
	if _, ok := tm.Get(s.ID()); !ok || s.Info().RawOnly {
		t.Fatal("the session ended or has no encoder")
	}
}

// A channel that fails with the long probe too isn't started a third time.
func TestLiveLongProbeOnce(t *testing.T) {
	r := &run{longProbe: true, rawOnly: false, stderr: newRing(1 << 10)}
	r.stderr.Write([]byte("[mp4 @ 0x2] dimensions not set\n"))
	tm := newManager(t, "forever", nil)
	s := &Session{m: tm.Manager, live: &LiveOptions{}, itemKey: "x"}
	s.probeFailedIn(r)
	if r.probeFailed || tm.needsLongProbe("x") {
		t.Error("a long-probe run's failure asked for another")
	}
}
