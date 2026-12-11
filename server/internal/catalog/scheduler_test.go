package catalog

import (
	"context"
	"fmt"
	"sync"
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

func TestSchedulerReschedule(t *testing.T) {
	x := xtream("x")
	c, _ := setup(t, x)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// x was indexed just now, before this run of the server: with the
	// six-hour default it isn't due again.
	mustIndex(t, c, x)
	var mu sync.Mutex
	every := time.Duration(0)
	sch := &Scheduler{
		Catalog: c,
		Targets: func(context.Context) ([]Target, error) {
			mu.Lock()
			defer mu.Unlock()
			return []Target{{Source: x, Every: every}}, nil
		},
		SharedEvery: 6 * time.Hour,
		Poll:        5 * time.Millisecond,
		Jitter:      -1,
	}
	done := make(chan error)
	go func() { done <- sch.Run(ctx) }()
	time.Sleep(30 * time.Millisecond)
	if n := x.Calls(); n != 1 {
		t.Fatalf("listed %d times before any run was due, want once", n)
	}

	// An admin sets a 20 ms schedule: without Reschedule the source
	// would wait out the six hours already planned.
	mu.Lock()
	every = 20 * time.Millisecond
	mu.Unlock()
	time.Sleep(30 * time.Millisecond)
	if n := x.Calls(); n != 1 {
		t.Fatalf("listed %d times before Reschedule, want once", n)
	}
	sch.Reschedule("x")
	eventually(t, "runs on the new schedule", func() bool { return x.Calls() >= 3 })

	// Back to the default: the next run is six hours after the last.
	mu.Lock()
	every = 0
	mu.Unlock()
	sch.Reschedule("x")
	time.Sleep(30 * time.Millisecond)
	n := x.Calls()
	time.Sleep(60 * time.Millisecond)
	if m := x.Calls(); m > n+1 {
		t.Errorf("listed %d more times after the schedule went back to six hours", m-n)
	}
	cancel()
	<-done
}
