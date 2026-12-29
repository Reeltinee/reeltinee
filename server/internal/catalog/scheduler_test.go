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
	var mu sync.Mutex
	now := time.Now().Truncate(time.Second)
	c.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	mustIndex(t, c, x)
	every := time.Duration(0)
	listed := 0
	sch := &Scheduler{
		Catalog: c,
		Targets: func(context.Context) ([]Target, error) {
			mu.Lock()
			defer mu.Unlock()
			listed++
			return []Target{{Source: x, Every: every}}, nil
		},
		SharedEvery: 6 * time.Hour,
		Poll:        5 * time.Millisecond,
		Jitter:      -1,
	}
	done := make(chan error)
	go func() { done <- sch.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	// Advance only between completed runs. Two polls ensure the scheduler
	// finished a pass with the new clock and interval, even if nothing ran.
	check := func(advance, interval time.Duration, reschedule bool, calls int, due time.Time) {
		t.Helper()
		mu.Lock()
		now = now.Add(advance)
		every = interval
		from := listed
		mu.Unlock()
		if reschedule {
			sch.Reschedule("x")
		}
		eventually(t, "two scheduler passes", func() bool { mu.Lock(); defer mu.Unlock(); return listed >= from+2 })
		eventually(t, fmt.Sprintf("%d listings, next due %v", calls, due), func() bool {
			sch.mu.Lock()
			defer sch.mu.Unlock()
			return !sch.running["x"] && sch.next["x"].Equal(due) && x.Calls() == calls
		})
	}
	start := now
	check(0, 0, false, 1, start.Add(6*time.Hour))
	// Changing the target alone leaves the six-hour plan in place.
	check(time.Hour, time.Hour, false, 1, start.Add(6*time.Hour))
	check(0, time.Hour, true, 2, start.Add(2*time.Hour))
	check(time.Hour, time.Hour, false, 3, start.Add(3*time.Hour))
	// Returning to the default cancels the next hourly run.
	check(0, 0, true, 3, start.Add(8*time.Hour))
	check(time.Hour, 0, false, 3, start.Add(8*time.Hour))
}

// A pass can have read the old interval just before the admin's change.
// The wake from Reschedule must still plan from the new one.
func TestRescheduleDuringTargets(t *testing.T) {
	x := xtream("x")
	c, _ := setup(t, x)
	now := time.Now().Truncate(time.Second)
	c.now = func() time.Time { return now }
	every := 6 * time.Hour
	sch := &Scheduler{Catalog: c, Jitter: -1}
	sch.Targets = func(context.Context) ([]Target, error) {
		old := every
		if every == 6*time.Hour {
			every = time.Hour
			sch.Reschedule("x")
		}
		return []Target{{Source: x, Every: old}}, nil
	}
	sch.init()
	last := map[string]time.Time{"x": now}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 1)
	pass := func() { sch.startDue(t.Context(), last, sem, &wg); wg.Wait() }
	pass()
	select {
	case <-sch.wake:
		pass()
	default:
		t.Fatal("Reschedule did not wake the scheduler")
	}
	if due := sch.next["x"]; !due.Equal(now.Add(time.Hour)) {
		t.Fatalf("next due in %v after reschedule, want 1h", due.Sub(now))
	}

	// A change while indexing must also survive the completion of the
	// run, which still knows only the old interval.
	x.block = make(chan struct{})
	sch.Trigger("x")
	sch.Reschedule("x") // must leave the trigger due now
	sch.startDue(t.Context(), last, sem, &wg)
	every = 2 * time.Hour
	sch.Reschedule("x")
	sch.startDue(t.Context(), last, sem, &wg)
	close(x.block)
	wg.Wait()
	pass()
	if due := sch.next["x"]; x.Calls() != 1 || !due.Equal(now.Add(every)) {
		t.Fatalf("%d runs, next due in %v, want one run and 2h", x.Calls(), due.Sub(now))
	}
}
