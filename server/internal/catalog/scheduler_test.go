package catalog

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// eventually polls cond until it holds or a few seconds pass.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestSchedulerConcurrencyAndTrigger(t *testing.T) {
	var srcs []*fakeSource
	counter := &concurrency{}
	block := make(chan struct{})
	for i := range 5 {
		s := xtream(fmt.Sprintf("s%d", i))
		s.block, s.counter = block, counter
		s.set("", source.Catalog{Items: []source.Item{movie("1", "Film", 2000)}})
		srcs = append(srcs, s)
	}
	c, _ := setup(t, srcs...)
	sch := &Scheduler{
		Catalog: c,
		Targets: func(context.Context) ([]Target, error) {
			var out []Target
			for _, s := range srcs {
				out = append(out, Target{Source: s})
			}
			return out, nil
		},
		Concurrency: 2,
		Poll:        5 * time.Millisecond,
		Jitter:      -1,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- sch.Run(ctx) }()

	// Never indexed: all are due, two at a time.
	eventually(t, "two sources listing", func() bool { counter.mu.Lock(); defer counter.mu.Unlock(); return counter.now == 2 })
	time.Sleep(30 * time.Millisecond)
	for range 5 {
		block <- struct{}{}
	}
	calls := func() (n int) {
		for _, s := range srcs {
			n += s.Calls()
		}
		return n
	}
	eventually(t, "every source indexed", func() bool { return calls() == 5 })
	counter.mu.Lock()
	if counter.max != 2 {
		t.Errorf("%d sources listed at once, want 2", counter.max)
	}
	counter.mu.Unlock()

	// Nothing is due for six hours; a trigger runs one now.
	time.Sleep(30 * time.Millisecond)
	if n := calls(); n != 5 {
		t.Errorf("%d runs before any was due", n)
	}
	sch.Trigger("s3")
	block <- struct{}{}
	eventually(t, "the triggered run", func() bool { return srcs[3].Calls() == 2 })

	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSchedulerIntervals(t *testing.T) {
	j, x := jellyfin("j"), xtream("x")
	c, _ := setup(t, j, x)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// x was indexed just now, before this run of the server.
	mustIndex(t, c, x)
	sch := &Scheduler{
		Catalog: c,
		Targets: func(context.Context) ([]Target, error) {
			return []Target{{Source: j, Views: []View{{Key: "v"}}}, {Source: x}}, nil
		},
		PerUserEvery: 20 * time.Millisecond,
		SharedEvery:  time.Hour,
		Poll:         5 * time.Millisecond,
	}
	done := make(chan error)
	go func() { done <- sch.Run(ctx) }()
	eventually(t, "per-user source re-indexed", func() bool { return j.Calls() >= 3 })
	if n := x.Calls(); n != 1 {
		t.Errorf("shared source listed %d times, want once (before the scheduler started)", n)
	}
	cancel()
	<-done
}
