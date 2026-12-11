package api

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Source search.
//
// GET /api/v1/search searches the index, and also asks each source the
// caller may see that searches live (source.Searcher: Jellyfin, Emby and
// AIOStreams) for films and series, as the caller's account there. Plugins that add
// titles to a media server's own search (Gelato's AIOStreams and Stremio
// catalogs) answer there, and those titles are in no library the index
// lists. The index's results keep their order; the sources' results that
// the index doesn't hold are appended, in source order, up to the limit.
// A source's result whose ref is already listed, or is in the index at
// all for the caller (a copy the index hides as a duplicate, say), or
// that has the provider IDs of a film or series the caller can see in the
// index (a plugin's stand-in for a copy the library holds: Gelato puts its
// own in the server's search), is dropped: the index's answer stands for
// it. Provider IDs match as the index's dedup groups do (catalog.HasCopy).
// So does a film or series of the same kind whose title and year match one
// the caller can see in the index, compared as the dedup groups' title
// fallback compares them (catalog.HasTitle): a streaming catalog may know a
// film by another TMDB record than the library's copy (AIOStreams listed The
// Odyssey (2026) under two TMDB IDs, neither the library's). A year is
// required on both sides; a title alone never matches. The sources' results
// are also collapsed among themselves, and against the index's results:
// of those sharing a kind, title and year, or a kind and a provider ID,
// only the first is kept.
//
// Owned is set on every result, as on "More like this": true for one from
// the caller's media libraries (source.IsLibrary), false for one only
// streamed or from IPTV.
//
// Each source gets sourceSearchTimeout, all at once and beside the index's
// search, so a slow or unreachable source delays a search by at most that
// and never fails it. A source the caller may not see is never asked, and
// a per-user source is asked as the caller's own account, whose
// permissions apply. A result plays and opens like any other: its ref
// names the source and the source's own ID, which the source's Detailer
// and Player resolve on demand (see item and play).

// sourceSearchTimeout bounds how long a search waits for each source.
//
// A source that answers later isn't wasted (a cold
// AIOStreams catalog search can take longer, and "Blade Runner" showed "No
// results"). Its search goes on in the background for up to
// lateSearchTimeout, and what it finds is kept for lateSearchKeep. The
// response says it is incomplete, so the app asks again, and the same
// search (same source, account and words) is then answered
// from what was kept, or joins the search still under way.
var sourceSearchTimeout = 2500 * time.Millisecond

const (
	// lateSearchTimeout covers a source's slowest search: AIOStreams reads
	// a cold manifest (up to 6 s) and then searches its catalogs (up to
	// 18 s), one after the other.
	lateSearchTimeout = 30 * time.Second
	lateSearchKeep    = 2 * time.Minute
	// lateSearchMax is how many sources' searches may be under way at
	// once, server-wide, so a flood of searches can't pile up goroutines
	// and upstream requests that outlive their requests.
	lateSearchMax = 64
)

// errSearchBusy is a source's search not started: lateSearchMax are
// under way. The request goes without that source's results.
var errSearchBusy = errors.New("too many source searches under way")

// sourceSearchLimit is how many results each source is asked for, whatever
// the request's limit and kinds (one more than the API's largest limit, for
// "more"): a source's search is then one search, which a kind's Show more
// shares with the first page, rather than one for each limit and kind (a
// large AIOStreams answer isn't cached, aiostreams/client.go). The results
// are cut to the request's kinds and limit after.
const sourceSearchLimit = 101

// lateSearch is one source's search, shared by the requests that ask for
// it while it runs and for lateSearchKeep after it finished.
type lateSearch struct {
	done  chan struct{}
	items []source.Item
	err   error
	until time.Time // set when done: kept until then
}

// lateSearches holds the sources' searches by key.
type lateSearches struct {
	mu sync.Mutex
	m  map[string]*lateSearch
	// running counts the searches under way (at most lateSearchMax).
	running int
}

// get returns the search for key, starting it with run when there is
// none (or the kept one expired, or failed).
func (l *lateSearches) get(key string, run func(context.Context) ([]source.Item, error)) *lateSearch {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string]*lateSearch{}
	}
	for k, e := range l.m {
		if !e.until.IsZero() && now.After(e.until) {
			delete(l.m, k)
		}
	}
	if e, ok := l.m[key]; ok {
		return e
	}
	e := &lateSearch{done: make(chan struct{})}
	if l.running >= lateSearchMax {
		// Not kept: the next request asks again.
		e.err = errSearchBusy
		close(e.done)
		return e
	}
	l.running++
	l.m[key] = e
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), lateSearchTimeout)
		items, err := run(ctx)
		cancel()
		l.mu.Lock()
		l.running--
		e.items, e.err = items, err
		if err != nil {
			// Not kept: the next request asks again.
			delete(l.m, key)
		} else {
			e.until = time.Now().Add(lateSearchKeep)
		}
		l.mu.Unlock()
		close(e.done)
	}()
	return e
}

func lateSearchKey(sourceID, account, q string) string {
	return strings.Join([]string{sourceID, account, strings.ToLower(strings.Join(strings.Fields(q), " "))}, "\x00")
}

// sourceHits are one source's results.
type sourceHits struct {
	order int
	v     visible
	items []source.Item
	// partial: the source answered without some of its results.
	partial bool
}

// sourceSearch is the sources' searches for one request, under way.
type sourceSearch struct {
	ctx    context.Context
	cancel context.CancelFunc
	// es are the sources' searches, by order: shared (lateSearches), so
	// one goes on past the deadline for the next request.
	es []*lateSearch
	// late is set once a source missed the deadline: its search goes on,
	// and the response says it is incomplete. So is a source's partial
	// answer.
	late bool
	// lateKinds are the kinds asked for that a late or partial source
	// serves: they may have more than were found (searchMore).
	lateKinds []source.ItemKind
	// vs and want are the sources asked, by order, and the kinds asked of
	// them.
	vs   []visible
	want []source.ItemKind
	// waited and hits keep what wait collected, for a second merge.
	waited bool
	hits   []sourceHits
}

// startSourceSearch asks every source of a's that searches, at once.
func (s *Service) startSourceSearch(ctx context.Context, a *access, q string, kinds []source.ItemKind) *sourceSearch {
	want := []source.ItemKind{source.KindMovie, source.KindSeries}
	if len(kinds) > 0 {
		want = slices.DeleteFunc(want, func(k source.ItemKind) bool { return !slices.Contains(kinds, k) })
	}
	var vs []visible
	if len(want) > 0 {
		for _, v := range a.sources {
			if _, ok := v.src.(source.Searcher); ok && (source.Has(v.src, source.Movies) || source.Has(v.src, source.Series)) {
				vs = append(vs, v)
			}
		}
	}
	slices.SortFunc(vs, func(x, y visible) int { return cmp.Or(cmp.Compare(x.position, y.position), cmp.Compare(x.id, y.id)) })
	ss := &sourceSearch{vs: vs, want: want}
	ss.ctx, ss.cancel = context.WithTimeout(ctx, sourceSearchTimeout)
	for _, v := range vs {
		viewer := v.viewer(a.userID)
		e := s.late.get(lateSearchKey(v.id, viewer.Account, q), func(ctx context.Context) ([]source.Item, error) {
			items, err := v.src.(source.Searcher).Search(ctx, viewer, q, sourceSearchLimit)
			switch {
			case err == nil:
			case errors.Is(err, source.ErrNoAccount):
			case errors.Is(err, source.ErrPartial):
				s.log.Info("source search partial", "source", v.id, "err", redactText(err.Error()))
			default:
				s.log.Warn("source search failed", "source", v.id, "err", redactText(err.Error()))
			}
			return items, err
		})
		ss.es = append(ss.es, e)
	}
	return ss
}

// wait collects the results that arrive before the searches' deadline,
// in source order, and ends the searches. Asked again, it returns the same.
func (ss *sourceSearch) wait() []sourceHits {
	if !ss.waited {
		ss.hits, ss.waited = ss.collect(), true
	}
	return ss.hits
}

// collect waits for each source's search until the deadline, in source
// order (they all run at once, so this waits no longer than the slowest).
// A search that has finished counts, even when the deadline has passed
// too: a slow index search could otherwise leave a source's answer, in
// hand, out of the response.
func (ss *sourceSearch) collect() []sourceHits {
	defer ss.cancel()
	var out []sourceHits
	for i, e := range ss.es {
		select {
		case <-e.done:
		case <-ss.ctx.Done():
		}
		select {
		case <-e.done:
			h := ss.hitOf(i, e)
			if h.partial {
				// A partial answer isn't kept (lateSearches), so asking again asks the source again.
				ss.markLate(h.v)
			}
			out = append(out, h)
		default:
			ss.markLate(ss.vs[i])
		}
	}
	return out
}

// hitOf is source i's finished search e, as results of the kinds asked.
func (ss *sourceSearch) hitOf(i int, e *lateSearch) sourceHits {
	items := slices.DeleteFunc(slices.Clone(e.items), func(it source.Item) bool { return it.ID == "" || !slices.Contains(ss.want, it.Kind) })
	return sourceHits{order: i, v: ss.vs[i], items: items, partial: errors.Is(e.err, source.ErrPartial)}
}

// markLate marks the search incomplete, for the kinds asked that v serves.
func (ss *sourceSearch) markLate(v visible) {
	ss.late = true
	for _, k := range ss.want {
		if (k == source.KindMovie && source.Has(v.src, source.Movies) || k == source.KindSeries && source.Has(v.src, source.Series)) &&
			!slices.Contains(ss.lateKinds, k) {
			ss.lateKinds = append(ss.lateKinds, k)
		}
	}
}

// mergeSourceSearch appends to the index's results out the sources'
// results of kinds (all the search's if none) the index doesn't hold, up
// to limit in all.
func (s *Service) mergeSourceSearch(ctx context.Context, a *access, ss *sourceSearch, out []Item, kinds []source.ItemKind, limit int) []Item {
	hits := ss.wait()
	if len(out) >= limit {
		return out
	}
	seen := map[string]bool{}
	same := map[string]bool{}
	for _, it := range out {
		seen[it.Ref] = true
		for _, c := range it.AlsoIn {
			seen[c.Ref] = true
		}
		for _, k := range sameKeys(source.ItemKind(it.Kind), it.Title, it.Year, it.ProviderIDs) {
			same[k] = true
		}
	}
	for _, h := range hits {
		for _, it := range h.items {
			if len(kinds) > 0 && !slices.Contains(kinds, it.Kind) {
				continue
			}
			ref := source.Ref{Source: h.v.id, Item: it.ID}.String()
			if seen[ref] {
				continue
			}
			seen[ref] = true
			keys := sameKeys(it.Kind, it.Title, it.Year, it.ProviderIDs)
			dup := slices.ContainsFunc(keys, func(k string) bool { return same[k] })
			for _, k := range keys {
				same[k] = true
			}
			if dup {
				// The same film or series as a result before it.
				continue
			}
			key := catalog.ItemKey{SourceID: h.v.id, ViewKey: h.v.scope.ViewKey, ItemID: it.ID}
			if _, err := s.cat.Get(ctx, a.catalog, key); !errors.Is(err, catalog.ErrNotFound) {
				// Indexed (the index's answer stands), or the index
				// couldn't say: leave it out.
				continue
			}
			if dup, err := s.cat.HasCopy(ctx, a.catalog, it.Kind, it.ProviderIDs); dup || err != nil {
				// A copy of a title the index lists, or the index
				// couldn't say.
				continue
			}
			if dup, err := s.cat.HasTitle(ctx, a.catalog, it.Kind, it.Title, it.Year); dup || err != nil {
				// A title and year the index lists, or the index
				// couldn't say.
				continue
			}
			if !s.kidsAllowsSource(ctx, a, h.v, it) {
				continue
			}
			out = append(out, s.itemJSON(h.v, it))
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}

// sameKeys are the keys by which a search result is the same film or
// series as another: its kind with its title and year (catalog.TitleKey;
// none without a year), and its kind with each of its provider IDs.
func sameKeys(kind source.ItemKind, title string, year int, ids map[string]string) []string {
	if kind != source.KindMovie && kind != source.KindSeries {
		return nil
	}
	var out []string
	if k, ok := catalog.TitleKey(title, year); ok {
		out = append(out, string(kind)+"\x00title\x00"+k)
	}
	for p, v := range ids {
		v = strings.ToLower(strings.TrimSpace(v))
		if p != "imdb" {
			v = strings.TrimLeft(v, "0")
		}
		if v != "" && v != "none" && v != "null" {
			out = append(out, string(kind)+"\x00"+strings.ToLower(p)+"\x00"+v)
		}
	}
	return out
}

// markOwned sets each item's Owned: true for one from the caller's media
// libraries (source.IsLibrary), false for one only streamed or from IPTV.
func markOwned(a *access, items []Item) {
	for i := range items {
		v, ok := a.sources[items[i].Source.ID]
		owned := ok && source.IsLibrary(v.src) && !items[i].Streams
		items[i].Owned = &owned
	}
}
