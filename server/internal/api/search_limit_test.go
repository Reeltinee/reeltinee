package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// A member's searches are rate limited: each asks every searching source
// live, so a script could flood the household's accounts there.
func TestSearchRateLimited(t *testing.T) {
	e := newEnv(t)
	_, tok := e.user("ann", false)
	_, other := e.user("bob", false)
	limited := false
	for i := range searchBurst + 5 {
		w := e.do("GET", "/api/v1/search?q=x"+strconv.Itoa(i), tok, nil)
		if w.Code == http.StatusTooManyRequests {
			if w.Header().Get("Retry-After") == "" {
				t.Error("no Retry-After")
			}
			limited = true
			break
		}
		expect(t, w, http.StatusOK, "")
	}
	if !limited {
		t.Fatalf("%d searches, none limited", searchBurst+5)
	}
	// Another member has their own.
	expect(t, e.do("GET", "/api/v1/search?q=y", other, nil), http.StatusOK, "")
}

// The sources' searches that outlast a request are capped server-wide: past
// lateSearchMax under way, a new one isn't started and answers at once.
func TestLateSearchesCapped(t *testing.T) {
	var l lateSearches
	block := make(chan struct{})
	defer close(block)
	var started atomic.Int32
	run := func(ctx context.Context) ([]source.Item, error) {
		started.Add(1)
		select {
		case <-block:
		case <-ctx.Done():
		}
		return nil, nil
	}
	for i := range lateSearchMax {
		l.get("k"+strconv.Itoa(i), run)
	}
	e := l.get("one too many", run)
	select {
	case <-e.done:
	default:
		t.Fatal("a search past the cap was started")
	}
	if !errors.Is(e.err, errSearchBusy) {
		t.Errorf("err %v", e.err)
	}
	// One already under way is still joined, not started again.
	if l.get("k0", run) == e {
		t.Error("joined the refused search")
	}
	if n := started.Load(); n > int32(lateSearchMax) {
		t.Errorf("%d searches started", n)
	}
}
