package api

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// A source that answers with some of its results missing (one AIOStreams
// catalog failed while the other answered) isn't kept as the whole answer,
// and the response says it is incomplete, so the app asks again and the
// source is asked again.
func TestPartialSearchIsNotKept(t *testing.T) {
	var l lateSearches
	runs := 0
	run := func(context.Context) ([]source.Item, error) {
		runs++
		return []source.Item{{ID: "s1", Kind: source.KindSeries, Title: "Blade Runner 2099"}},
			fmt.Errorf("%w: films timed out", source.ErrPartial)
	}
	e := l.get("k", run)
	<-e.done
	if len(e.items) != 1 || !errors.Is(e.err, source.ErrPartial) {
		t.Fatalf("partial search: %v, %v", e.items, e.err)
	}
	<-l.get("k", run).done
	if runs != 2 {
		t.Errorf("a partial answer was kept: %d runs", runs)
	}

	ss := &sourceSearch{es: []*lateSearch{e}, vs: []visible{{}}, want: nil}
	ss.ctx, ss.cancel = context.WithCancel(context.Background())
	if hs := ss.wait(); len(hs) != 1 || !ss.late {
		t.Errorf("partial hits %d, incomplete %v", len(hs), ss.late)
	}
}

// A search that finished counts though the deadline has passed too (a
// slow index search under load): its answer isn't dropped as late.
func TestFinishedSearchCountsAfterDeadline(t *testing.T) {
	e := &lateSearch{done: make(chan struct{}), items: []source.Item{{ID: "m1", Kind: source.KindMovie, Title: "Heat"}}}
	close(e.done)
	for range 50 {
		ss := &sourceSearch{es: []*lateSearch{e}, vs: []visible{{}}, want: []source.ItemKind{source.KindMovie}}
		ss.ctx, ss.cancel = context.WithCancel(context.Background())
		ss.cancel() // the deadline has passed
		if hs := ss.wait(); len(hs) != 1 || len(hs[0].items) != 1 || ss.late {
			t.Fatalf("finished search after the deadline: %d hits, late %v", len(hs), ss.late)
		}
	}
}
