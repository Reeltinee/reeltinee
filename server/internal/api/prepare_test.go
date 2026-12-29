package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

// probeRuns counts the fake ffprobe's runs.
func probeRuns(t *testing.T, f *fixture) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.probeDir, "args"))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return len(strings.Split(strings.TrimSpace(string(b)), "\n"))
}

// A prepare probes the item and starts nothing; the play that follows
// takes its probe instead of running ffprobe again.
func TestPrepareWarmsThePlay(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "films"), Item: "m1"}

	w := f.do("POST", "/api/v1/playback/prepare", ann, map[string]any{"item": ref.String(), "start_ms": 0, "profile": remuxProfile})
	expect(t, w, http.StatusOK, "")
	if a := decode[PrepareAnswer](t, w); !a.Prepared || a.Method != "remux" {
		t.Fatalf("prepare answered %+v", a)
	}
	if n := probeRuns(t, f); n != 1 {
		t.Fatalf("prepare ran ffprobe %d times, want 1", n)
	}
	if _, err := os.Stat(filepath.Join(f.ffmpegDir, "args")); err == nil {
		t.Error("prepare started FFmpeg")
	}
	if n := len(f.svc.plays.all()); n != 0 {
		t.Fatalf("prepare made %d tickets", n)
	}

	tk := f.play(ann, ref, remuxProfile)
	if tk.Method != "remux" {
		t.Fatalf("ticket %+v", tk)
	}
	if n := probeRuns(t, f); n != 1 {
		t.Errorf("the play probed again: %d runs", n)
	}

	// The play used the prepared probe up: the next play probes again,
	// and sees the file as it is now.
	f.play(bob, ref, "chrome")
	if n := probeRuns(t, f); n != 2 {
		t.Errorf("bob's play: %d probe runs, want 2", n)
	}

	// An unknown item answers as a play would, and warms nothing.
	w = f.do("POST", "/api/v1/playback/prepare", ann, map[string]any{"item": "nope", "start_ms": 0})
	if w.Code == http.StatusOK || w.Code == http.StatusCreated {
		t.Errorf("prepare of an unknown item: %d %s", w.Code, w.Body.String())
	}
}

// A cached probe lasts mediaCacheTTL, and the cache keeps at most
// mediaCacheMax.
func TestMediaCacheBounds(t *testing.T) {
	var c mediaCache
	now := time.Now()
	c.mu.Lock()
	c.putLocked("old", mediaInfoForTest(1), now.Add(-mediaCacheTTL-time.Second))
	for i := range mediaCacheMax {
		c.putLocked(string(rune('a'+i%26))+strings.Repeat("x", i), mediaInfoForTest(i), now.Add(time.Duration(i)*time.Millisecond))
	}
	if _, ok := c.entries["old"]; ok {
		t.Error("an expired probe was kept past the bound")
	}
	if len(c.entries) > mediaCacheMax {
		t.Errorf("%d entries, want at most %d", len(c.entries), mediaCacheMax)
	}
	c.mu.Unlock()
}

// A user's new play ends their conversion that nobody has fetched from
// for abandonedConversion (its player gone), and leaves the one that is
// still watched, and other users', alone.
func TestPlayEndsAbandonedConversion(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	src := f.playSource(admin, "fakeplay", "films")
	ref := func(item string) source.Ref { return source.Ref{Source: src, Item: item} }

	gone := f.play(ann, ref("m1"), remuxProfile)
	watched := f.play(ann, ref("m2"), remuxProfile)
	bobs := f.play(bob, ref("m1"), remuxProfile)
	for _, id := range []string{gone.ID, bobs.ID} {
		tk := f.svc.plays.get(id)
		tk.mu.Lock()
		tk.lastActive = time.Now().Add(-abandonedConversion - time.Second)
		tk.mu.Unlock()
	}

	f.play(ann, ref("m3"), "chrome")
	if f.svc.plays.get(gone.ID) != nil {
		t.Error("ann's abandoned conversion still runs")
	}
	if f.svc.plays.get(watched.ID) == nil {
		t.Error("ann's watched conversion was ended")
	}
	if f.svc.plays.get(bobs.ID) == nil {
		t.Error("bob's conversion was ended by ann's play")
	}
}

func mediaInfoForTest(i int) playback.MediaInfo {
	return playback.MediaInfo{Duration: time.Duration(i) * time.Second}
}
