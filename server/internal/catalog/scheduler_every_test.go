package catalog

import (
	"testing"
	"time"
)

// An admin's per-source schedule replaces the default interval.
func TestSchedulerTargetEvery(t *testing.T) {
	s := &Scheduler{SharedEvery: 6 * time.Hour, PerUserEvery: time.Hour, Jitter: -1}
	last := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	x := xtream("x")
	if got := s.after(Target{Source: x}, last); !got.Equal(last.Add(6 * time.Hour)) {
		t.Errorf("default: %v", got)
	}
	if got := s.after(Target{Source: x, Every: 30 * time.Minute}, last); !got.Equal(last.Add(30 * time.Minute)) {
		t.Errorf("per source: %v", got)
	}
	if got := s.after(Target{Source: x, Every: time.Hour}, time.Time{}); !got.IsZero() {
		t.Errorf("never indexed: %v", got)
	}
}
