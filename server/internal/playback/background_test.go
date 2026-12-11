//go:build unix

package playback

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// heldEncoder stands in for a background job's FFmpeg holding an encoder
// session: once its slot is taken back it takes exit to exit (it would
// SIGTERM, flush and close the GPU session), then releases the slot.
// plays is how many play encoders had been started while it still held
// its session.
func heldEncoder(t *testing.T, tm testManager, exit time.Duration, release bool) (plays *atomic.Int32, gone chan struct{}) {
	t.Helper()
	b, bctx, ok := tm.StartBackground(context.Background())
	if !ok {
		t.Fatal("no background slot")
	}
	plays, gone = &atomic.Int32{}, make(chan struct{})
	go func() {
		defer close(gone)
		<-bctx.Done()
		if context.Cause(bctx) != ErrYielded {
			t.Errorf("background canceled with %v", context.Cause(bctx))
		}
		time.Sleep(exit)
		plays.Store(int32(len(fakeRuns(t, tm.fake))))
		if release {
			b.Release()
		}
	}()
	if !release {
		t.Cleanup(b.Release)
	}
	return plays, gone
}

// A play that takes a background conversion's slot starts its encoder
// only once that conversion's FFmpeg has exited, so the GPU never holds
// both sessions at once.
func TestPlayWaitsForYieldedBackground(t *testing.T) {
	tm := newManager(t, "forever", func(c *Config) { c.MaxTranscodes = 1 })
	plays, gone := heldEncoder(t, tm, 400*time.Millisecond, true)
	started := time.Now()
	if _, err := tm.Start(context.Background(), request(t, "u1", transcodeDecision(t))); err != nil {
		t.Fatal(err)
	}
	<-gone
	if n := plays.Load(); n != 0 {
		t.Errorf("%d play encoders started while the background conversion still held its session", n)
	}
	if took := time.Since(started); took < 400*time.Millisecond {
		t.Errorf("play started after %v, before the background conversion exited", took)
	}
	if n := len(fakeRuns(t, tm.fake)); n != 1 {
		t.Errorf("ffmpeg ran %d times, want 1", n)
	}
}

// The wait is bounded: a background conversion that never gives its slot
// up delays a play by the yield wait, not forever.
func TestPlayWaitForBackgroundIsBounded(t *testing.T) {
	tm := newManager(t, "forever", func(c *Config) { c.MaxTranscodes = 1 })
	tm.yieldWait = 300 * time.Millisecond
	_, _ = heldEncoder(t, tm, time.Hour, false)
	started := time.Now()
	if _, err := tm.Start(context.Background(), request(t, "u1", transcodeDecision(t))); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); took < 300*time.Millisecond || took > 4*time.Second {
		t.Errorf("play started after %v, want about the 300ms yield wait", took)
	}
	if !strings.Contains(tm.logs.String(), "kept running after giving up its slot") {
		t.Errorf("no warning logged:\n%s", tm.logs.String())
	}
}

// A play that needs no slot from a background job doesn't wait.
func TestPlayWithFreeSlotDoesNotWait(t *testing.T) {
	tm := newManager(t, "forever", func(c *Config) { c.MaxTranscodes = 2 })
	tm.yieldWait = time.Hour
	b, _, ok := tm.StartBackground(context.Background())
	if !ok {
		t.Fatal("no background slot")
	}
	defer b.Release()
	if _, err := tm.Start(context.Background(), request(t, "u1", transcodeDecision(t))); err != nil {
		t.Fatal(err)
	}
}
