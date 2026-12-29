package catalog

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Target is a source to keep indexed, with the views to index it for.
type Target struct {
	Source source.Source
	// Views of a per-user source: one per distinct policy among its users
	// (see ViewKey), each with a representative viewer. Ignored for a
	// shared source, which has the single view "".
	Views []View
	// Every, if set, is how often this source is re-indexed, in place of
	// SharedEvery or PerUserEvery (an admin's per-source schedule). After
	// a change, Reschedule recomputes the source's due time from its last
	// run.
	Every time.Duration
}

// Scheduler re-indexes every target on an interval, a few at a time, and
// on demand.
type Scheduler struct {
	Catalog *Catalog
	// Targets returns the enabled sources and their views. It is called
	// on every pass, so new sources and changed policies are picked up.
	Targets func(context.Context) ([]Target, error)
	// SharedEvery and PerUserEvery are how often shared (IPTV) and
	// library (per-user, or source.Library) sources are re-indexed:
	// default 6h and 1h.
	SharedEvery, PerUserEvery time.Duration
	// Jitter spreads runs by up to this fraction of the interval either
	// way, so sources don't all run together: default 0.1; negative for none.
	Jitter float64
	// Concurrency is how many sources index at once: default 2.
	Concurrency int
	// Poll is how often due sources are looked for: default one minute.
	Poll time.Duration
	Log  *slog.Logger

	mu       sync.Mutex
	next     map[string]time.Time // when each source is due
	ran      map[string]time.Time // when each source's last run here ended
	running  map[string]bool
	again    map[string]bool // triggered while running
	replan   map[string]bool // interval changed since the last target read
	wake     chan struct{}
	initOnce sync.Once
}

func (s *Scheduler) init() {
	s.initOnce.Do(func() {
		s.next = map[string]time.Time{}
		s.ran = map[string]time.Time{}
		s.running = map[string]bool{}
		s.again = map[string]bool{}
		s.replan = map[string]bool{}
		s.wake = make(chan struct{}, 1)
		if s.SharedEvery <= 0 {
			s.SharedEvery = 6 * time.Hour
		}
		if s.PerUserEvery <= 0 {
			s.PerUserEvery = time.Hour
		}
		if s.Jitter == 0 {
			s.Jitter = 0.1
		}
		if s.Concurrency <= 0 {
			s.Concurrency = 2
		}
		if s.Poll <= 0 {
			s.Poll = time.Minute
		}
		if s.Log == nil {
			s.Log = slog.New(slog.DiscardHandler)
		}
	})
}

// Trigger asks for sourceID to be re-indexed as soon as a slot is free, as
// when the source reports a change. If it is indexing now, it runs again
// afterwards.
func (s *Scheduler) Trigger(sourceID string) {
	s.init()
	s.mu.Lock()
	if s.running[sourceID] {
		s.again[sourceID] = true
	} else {
		s.next[sourceID] = time.Time{}
	}
	s.mu.Unlock()
	s.poke()
}

// Reschedule recomputes when sourceID is next due, from its last run and
// its target's current interval, as when an admin changes its schedule.
// One asked for now keeps its place; one indexing now is recomputed when
// that run ends.
func (s *Scheduler) Reschedule(sourceID string) {
	s.init()
	s.mu.Lock()
	s.replan[sourceID] = true
	s.mu.Unlock()
	s.poke()
}

func (s *Scheduler) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run schedules until ctx ends, then waits for running indexes to stop.
// A source's first run is due one interval after its last recorded run,
// so a restart doesn't re-index everything.
func (s *Scheduler) Run(ctx context.Context) error {
	s.init()
	// Due times come from the recorded runs at each start: another server
	// sharing the database may have indexed since this one last ran. A
	// source asked for now (Trigger) stays due now.
	s.mu.Lock()
	for id, due := range s.next {
		if !due.IsZero() {
			delete(s.next, id)
		}
	}
	clear(s.ran)
	s.mu.Unlock()
	last, err := s.Catalog.lastRuns(ctx)
	for retry := time.Second; err != nil; retry = min(2*retry, time.Minute) {
		s.Log.Warn("catalog scheduler: reading the last runs; retrying", "error", err, "in", retry)
		t := time.NewTimer(retry)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-t.C:
		}
		last, err = s.Catalog.lastRuns(ctx)
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	tick := time.NewTicker(s.Poll)
	defer tick.Stop()
	sem := make(chan struct{}, s.Concurrency)
	for {
		s.startDue(ctx, last, sem, &wg)
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		case <-s.wake:
		}
	}
}

// startDue starts every due target there is a free slot for.
func (s *Scheduler) startDue(ctx context.Context, last map[string]time.Time, sem chan struct{}, wg *sync.WaitGroup) {
	// Invalidate before reading targets. A change during that read must
	// survive until the next pass, or this pass can cache the old interval
	// again. An active run also writes its old interval when it finishes
	// and wakes us for another pass.
	s.mu.Lock()
	for id := range s.replan {
		if s.running[id] {
			continue
		}
		if !s.next[id].IsZero() { // preserve an explicit Trigger
			delete(s.next, id)
		}
		delete(s.replan, id)
	}
	s.mu.Unlock()
	targets, err := s.Targets(ctx)
	if err != nil {
		s.Log.Warn("catalog scheduler: listing sources", "error", err)
		return
	}
	now := s.Catalog.now()
	for _, t := range targets {
		id := t.Source.ID()
		s.mu.Lock()
		if s.replan[id] { // the interval we just read may already be stale
			s.mu.Unlock()
			continue
		}
		due, known := s.next[id]
		if !known {
			at, ok := s.ran[id]
			if !ok {
				at = last[id]
			}
			due = s.after(t, at)
			s.next[id] = due
		}
		if s.running[id] || now.Before(due) {
			s.mu.Unlock()
			continue
		}
		select {
		case sem <- struct{}{}:
		default:
			s.mu.Unlock()
			return // every slot is busy; a finishing run wakes the loop
		}
		s.running[id] = true
		s.mu.Unlock()
		wg.Add(1)
		go func(t Target) {
			defer wg.Done()
			err := s.Catalog.Index(ctx, t.Source, t.Views)
			if err != nil {
				s.Log.Warn("catalog scheduler: index", "source", id, "error", Redact(err.Error()))
			}
			s.mu.Lock()
			delete(s.running, id)
			s.ran[id] = s.Catalog.now()
			if s.again[id] {
				delete(s.again, id)
				s.next[id] = time.Time{}
			} else {
				s.next[id] = s.after(t, s.ran[id])
			}
			s.mu.Unlock()
			<-sem
			s.poke()
		}(t)
	}
}

// after is when a source last indexed at last is next due. A source never
// indexed is due now.
func (s *Scheduler) after(t Target, last time.Time) time.Time {
	if last.IsZero() {
		return time.Time{}
	}
	every := s.SharedEvery
	if source.IsLibrary(t.Source) {
		every = s.PerUserEvery
	}
	if t.Every > 0 {
		every = t.Every
	}
	if s.Jitter > 0 {
		every += time.Duration((rand.Float64()*2 - 1) * s.Jitter * float64(every))
	}
	return last.Add(every)
}
