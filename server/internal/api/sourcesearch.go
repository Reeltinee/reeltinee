package api

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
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

// sourceSearchTimeout bounds each source's search.
var sourceSearchTimeout = 2500 * time.Millisecond

// sourceHits are one source's results.
type sourceHits struct {
	order int
	v     visible
	items []source.Item
}

// sourceSearch is the sources' searches for one request, under way.
type sourceSearch struct {
	ctx     context.Context
	cancel  context.CancelFunc
	pending int
	results chan sourceHits
}

// startSourceSearch asks every source of a's that searches, at once.
func (s *Service) startSourceSearch(ctx context.Context, a *access, q string, kinds []source.ItemKind, limit int) *sourceSearch {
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
	ss := &sourceSearch{pending: len(vs), results: make(chan sourceHits, len(vs))}
	ss.ctx, ss.cancel = context.WithTimeout(ctx, sourceSearchTimeout)
	for i, v := range vs {
		go func() {
			items, err := v.src.(source.Searcher).Search(ss.ctx, v.viewer(a.userID), q, limit)
			switch {
			case err == nil:
			case ss.ctx.Err() != nil:
				s.log.Debug("source search cut short", "source", v.id, "err", redactText(err.Error()))
			case errors.Is(err, source.ErrNoAccount):
			default:
				s.log.Warn("source search failed", "source", v.id, "err", redactText(err.Error()))
			}
			items = slices.DeleteFunc(items, func(it source.Item) bool { return it.ID == "" || !slices.Contains(want, it.Kind) })
			ss.results <- sourceHits{order: i, v: v, items: items}
		}()
	}
	return ss
}

// wait collects the results that arrive before the searches' deadline,
// in source order, and ends the searches.
func (ss *sourceSearch) wait() []sourceHits {
	defer ss.cancel()
	var out []sourceHits
	for ; ss.pending > 0; ss.pending-- {
		select {
		case h := <-ss.results:
			out = append(out, h)
		case <-ss.ctx.Done():
			ss.pending = 0
			return sortHits(out)
		}
	}
	return sortHits(out)
}

func sortHits(hs []sourceHits) []sourceHits {
	slices.SortFunc(hs, func(a, b sourceHits) int { return cmp.Compare(a.order, b.order) })
	return hs
}

// mergeSourceSearch appends to the index's results out the sources'
// results the index doesn't hold, up to limit in all.
func (s *Service) mergeSourceSearch(ctx context.Context, a *access, ss *sourceSearch, out []Item, limit int) []Item {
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
		owned := ok && source.IsLibrary(v.src)
		items[i].Owned = &owned
	}
}
