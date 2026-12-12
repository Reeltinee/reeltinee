package api

import (
	"cmp"
	"context"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Recommendations: "Because you watched <title>" rows on Home, and "More
// like this" for a film or series (GET /api/v1/items/{ref}/similar).
//
// Both start from one film or series, the seed, and list others like it:
//
//  1. what a source suggests (source.Recommender: Jellyfin's and Emby's
//     /Items/{id}/Similar, Plex's /library/metadata/{id}/similar), asked
//     of the seed's own source, or else of the first of its other copies
//     whose source suggests. A suggestion the index holds for the caller is
//     shown as the index has it. One it doesn't hold (a Gelato stand-in) is
//     shown only from a per-user source, which answered as the caller's
//     own account; a shared source's suggestion must be in the index.
//  2. then, to fill the list, the index's own: films or series sharing the
//     seed's genres (catalog.Similar), in the caller's scopes only.
//  3. and what the streaming sources offer like it (source.Discoverer:
//     AIOStreams's catalogs; see likeStreamed): whatever room is left, and
//     in a list of likeShareMin or more up to a third of it even when the
//     above would fill it (likeMix), two of the above then one streamed in
//     turn. On Home only a few rows are filled so (likeFills), each at
//     most as much streamed as not.
//
// The seed and its other copies are never listed, nor is anything twice.
// A source's suggestions are kept for similarTTL per account and item
// (similarFailTTL after a failure, so a source that is down isn't asked on
// every Home), and asked for at most similarTimeout.
//
// Home's seeds are the films and series of what the viewer played last,
// finished or partway: Reeltinee's watch state for shared sources, and each
// per-user source's own history (source.History). An episode stands for
// its series. Seeds go newest first; one whose list is too short to be
// worth a row (minBecause) is passed over.

const (
	// similarAsk is how many suggestions a source is asked for.
	similarAsk = 40
	// similarTTL and similarFailTTL are how long a source's suggestions,
	// or its failure to give any, are kept.
	similarTTL     = 6 * time.Hour
	similarFailTTL = 5 * time.Minute
	// similarMax bounds the cache's entries.
	similarMax = 2000
	// similarTimeout bounds each request for suggestions.
	similarTimeout = 4 * time.Second
	// maxSimilar bounds GET /items/{ref}/similar's limit; defaultSimilar
	// is its default.
	maxSimilar     = 50
	defaultSimilar = 20
	// minBecause is the fewest items a "Because you watched" row shows.
	minBecause = 4
	// historyAsk is how many recent plays each place is asked for.
	historyAsk = 30
	// MaxRecommendationRows bounds Options.RecommendationRows.
	MaxRecommendationRows = 5
	// likeFills bounds the "Because you watched" rows filled from the
	// streaming sources on one Home.
	likeFills = 2
	// likeShareMin is the shortest list in which streamed items are kept
	// a share (likeShare) even when the owned would fill it.
	likeShareMin = 8
)

// similarCache keeps sources' suggestions.
type similarCache struct {
	mu sync.Mutex
	m  map[similarKey]similarEntry
}

type similarKey struct {
	source, account, item string
}

type similarEntry struct {
	gen   uint64 // the source build that answered
	items []source.Item
	until time.Time
}

func (c *similarCache) get(k similarKey, gen uint64, now time.Time) ([]source.Item, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[k]
	if !ok || e.gen != gen || now.After(e.until) {
		return nil, false
	}
	return e.items, true
}

func (c *similarCache) put(k similarKey, gen uint64, items []source.Item, until, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[similarKey]similarEntry{}
	}
	if len(c.m) >= similarMax {
		for k, e := range c.m {
			if now.After(e.until) {
				delete(c.m, k)
			}
		}
		if len(c.m) >= similarMax {
			clear(c.m)
		}
	}
	c.m[k] = similarEntry{gen: gen, items: items, until: until}
}

// suggestions is what v suggests like itemID for the caller, from the
// cache when it can be; nil when v suggests nothing or couldn't answer.
func (s *Service) suggestions(ctx context.Context, a *access, v visible, itemID string) []source.Item {
	rec, ok := v.src.(source.Recommender)
	if !ok {
		return nil
	}
	k := similarKey{source: v.id, account: v.account, item: itemID}
	now := time.Now()
	if items, ok := s.similar.get(k, v.gen, now); ok {
		return items
	}
	rctx, cancel := context.WithTimeout(ctx, similarTimeout)
	items, err := rec.Similar(rctx, v.viewer(a.userID), itemID, similarAsk)
	cancel()
	switch {
	case err == nil:
		s.similar.put(k, v.gen, items, now.Add(similarTTL), now)
	case ctx.Err() != nil:
		// The caller went away: nothing is known about the source.
	case errors.Is(err, source.ErrNotFound), errors.Is(err, source.ErrNoAccount):
		s.similar.put(k, v.gen, nil, now.Add(similarTTL), now)
	default:
		s.log.Warn("suggestions unavailable", "source", v.id, "err", redactText(err.Error()))
		s.similar.put(k, v.gen, nil, now.Add(similarFailTTL), now)
	}
	return items
}

// recommendable reports whether it is a seed: a film or series.
func recommendable(it Item) bool {
	return it.Kind == string(source.KindMovie) || it.Kind == string(source.KindSeries)
}

// copiesOf are the refs of it and its other copies.
func copiesOf(it Item) []string {
	out := []string{it.Ref}
	for _, c := range it.AlsoIn {
		out = append(out, c.Ref)
	}
	return out
}

// moreLike lists up to limit films or series like seed, for the caller,
// leaving out every ref in skip (and adding those it lists to it).
func (s *Service) moreLike(ctx context.Context, a *access, seed Item, limit int, skip map[string]bool) ([]Item, error) {
	if !recommendable(seed) || limit <= 0 {
		return []Item{}, nil
	}
	var exclude []catalog.ItemKey
	var asked bool
	out := []Item{}
	add := func(it Item) bool {
		for _, r := range copiesOf(it) {
			if skip[r] {
				return false
			}
		}
		for _, r := range copiesOf(it) {
			skip[r] = true
		}
		out = append(out, it)
		return len(out) >= limit
	}
	for _, raw := range copiesOf(seed) {
		skip[raw] = true
		ref, err := source.ParseRef(raw)
		if err != nil {
			continue
		}
		v, ok := a.sources[ref.Source]
		if !ok {
			continue
		}
		exclude = append(exclude, catalogKey(v, ref))
		if asked {
			continue
		}
		if _, ok := v.src.(source.Recommender); !ok {
			continue
		}
		asked = true
		for _, sug := range s.suggestions(ctx, a, v, ref.Item) {
			if sug.ID == "" || (sug.Kind != source.KindMovie && sug.Kind != source.KindSeries) {
				continue
			}
			sref := source.Ref{Source: v.id, Item: sug.ID}
			e, err := s.cat.Get(ctx, a.catalog, catalogKey(v, sref))
			var it Item
			switch {
			case err == nil:
				if it, ok = s.entryJSON(a, e); !ok {
					continue
				}
			case !errors.Is(err, catalog.ErrNotFound):
				return nil, err
			case v.src.Identity() == source.PerUser:
				// Not in the index (a Gelato stand-in): the source
				// answered as the caller's own account.
				if !s.kidsAllowsSource(ctx, a, v, sug) {
					continue
				}
				it = s.itemJSON(v, sug)
			default:
				continue
			}
			if add(it) {
				return out, nil
			}
		}
	}
	if len(seed.Genres) == 0 {
		return out, nil
	}
	es, err := s.cat.Similar(ctx, a.catalog, source.ItemKind(seed.Kind), seed.Genres, seed.Year, exclude, limit+len(skip))
	if err != nil {
		return nil, err
	}
	for _, it := range s.entriesJSON(a, es) {
		if add(it) {
			break
		}
	}
	return out, nil
}

// similarItems is GET /api/v1/items/{ref}/similar: films or series like a
// film or series, best first. Anything else, or recommendations turned
// off, has an empty list.
func (s *Service) similarItems(w http.ResponseWriter, r *http.Request) {
	limit, ok := limitParam(w, r, maxSimilar)
	if !ok {
		return
	}
	if limit == 0 {
		limit = defaultSimilar
	}
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	ref, v, ok := s.refFor(w, r, a, "ref")
	if !ok {
		return
	}
	var seed Item
	e, err := s.cat.Get(r.Context(), a.catalog, catalogKey(v, ref))
	switch {
	case err == nil:
		seed, _ = s.entryJSON(a, e)
	case !errors.Is(err, catalog.ErrNotFound):
		s.internalError(w, r, err)
		return
	default:
		// Not in the index: a stand-in, an episode or a season.
		det, isDetailer := v.src.(source.Detailer)
		if !isDetailer {
			notFound(w)
			return
		}
		ctx, cancel := sourceCtx(r)
		d, err := det.Detail(ctx, v.viewer(a.userID), ref.Item)
		cancel()
		if err != nil {
			s.sourceError(w, r, v, err)
			return
		}
		d.ID = ref.Item
		seed = s.itemJSON(v, d.Item)
	}
	if !s.recs.on {
		httpapi.JSON(w, http.StatusOK, Items{Items: []Item{}})
		return
	}
	skip := map[string]bool{}
	items, err := s.moreLike(r.Context(), a, seed, limit, skip)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if n := max(likeShare(limit), limit-len(items)); n > 0 {
		dctx, cancel := context.WithTimeout(r.Context(), shelfTimeout)
		more, err := s.likeStreamed(r.Context(), dctx, a, seed, n, skip, items)
		cancel()
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		items = likeMix(items, more, limit, false)
	}
	markOwned(a, items)
	httpapi.JSON(w, http.StatusOK, Items{Items: items})
}

// likeStreamed lists up to n films or series like seed from the streaming
// sources (source.Discoverer), asked at once within dctx for the seed's
// kind, its first genre and its year: those sharing a genre with it, the
// most shared first, then the best rated, then the nearest its year. Each
// is swapped for the index's copy of it if the caller can see one (as
// shelfItems does); what is in skip (refs, added to as it lists) or
// listed (by provider ID) is left out, as is what is yet to come out
// (source.Unreleased). A source that fails or is slow is
// left out with a warning; a seed with no genres has nothing like it.
func (s *Service) likeStreamed(ctx, dctx context.Context, a *access, seed Item, n int, skip map[string]bool, listed []Item) ([]Item, error) {
	var ds []visible
	for _, v := range a.sortedSources() {
		if _, ok := v.src.(source.Discoverer); ok {
			ds = append(ds, v)
		}
	}
	if len(ds) == 0 || len(seed.Genres) == 0 || n <= 0 || !recommendable(seed) {
		return nil, nil
	}
	kind := source.ItemKind(seed.Kind)
	q := source.Discovery{Kind: kind, Genre: seed.Genres[0], Year: seed.Year}
	lists := make([][]source.Item, len(ds))
	var wg sync.WaitGroup
	for i, v := range ds {
		wg.Go(func() {
			l, err := v.src.(source.Discoverer).Discover(dctx, v.viewer(a.userID), q, similarAsk)
			if err != nil {
				s.log.Warn("more like this: streams unavailable", "source", v.id, "err", redactText(err.Error()))
				return
			}
			lists[i] = l
		})
	}
	wg.Wait()
	ids := map[string]bool{}
	mark := func(p source.ProviderIDs) {
		for k, id := range p {
			ids[k+":"+id] = true
		}
	}
	known := func(p source.ProviderIDs) bool {
		for k, id := range p {
			if ids[k+":"+id] {
				return true
			}
		}
		return false
	}
	mark(seed.ProviderIDs)
	for _, it := range listed {
		mark(it.ProviderIDs)
	}
	type cand struct {
		v      visible
		it     source.Item
		shared int
	}
	var cands []cand
	now := time.Now()
	for i, l := range lists {
		for _, it := range l {
			if it.ID == "" || it.Kind != kind || source.Unreleased(it, now) || skip[source.Ref{Source: ds[i].id, Item: it.ID}.String()] {
				continue
			}
			shared := 0
			for _, g := range seed.Genres {
				if slices.ContainsFunc(it.Genres, func(x string) bool { return source.SameGenre(x, g) }) {
					shared++
				}
			}
			if shared > 0 {
				cands = append(cands, cand{ds[i], it, shared})
			}
		}
	}
	slices.SortStableFunc(cands, func(x, y cand) int {
		if x.shared != y.shared {
			return y.shared - x.shared
		}
		if x.it.Rating != y.it.Rating {
			return cmp.Compare(y.it.Rating, x.it.Rating)
		}
		return cmp.Compare(yearsOff(x.it.Year, seed.Year), yearsOff(y.it.Year, seed.Year))
	})
	var out []Item
	for _, c := range cands {
		if len(out) == n {
			break
		}
		if known(c.it.ProviderIDs) {
			continue
		}
		var item Item
		e, err := s.cat.Copy(ctx, a.catalog, kind, c.it.ProviderIDs)
		switch {
		case err == nil:
			var ok bool
			if item, ok = s.entryJSON(a, e); !ok {
				continue
			}
		case errors.Is(err, catalog.ErrNotFound):
			if !s.kidsAllowsSource(ctx, a, c.v, c.it) {
				continue
			}
			item = s.itemJSON(c.v, c.it)
		default:
			return nil, err
		}
		if slices.ContainsFunc(copiesOf(item), func(r string) bool { return skip[r] }) || known(item.ProviderIDs) {
			continue
		}
		for _, r := range copiesOf(item) {
			skip[r] = true
		}
		skip[source.Ref{Source: c.v.id, Item: c.it.ID}.String()] = true
		mark(c.it.ProviderIDs)
		mark(item.ProviderIDs)
		out = append(out, item)
	}
	return out, nil
}

// likeShare is how many of a list of limit are kept for streamed items
// even when the owned would fill it: a third, rounded down, from
// likeShareMin up; none below.
func likeShare(limit int) int {
	if limit < likeShareMin {
		return 0
	}
	return limit / 3
}

// likeMix is up to limit of owned and streamed (each best first): up to
// likeShare(limit) streamed, or more where there are too few owned, and
// owned in the rest, each taking what the other can't fill; with capped,
// no more streamed than owned. Two owned then one streamed, in turn,
// owned first, and the rest of either after.
func likeMix(owned, streamed []Item, limit int, capped bool) []Item {
	ns := min(len(streamed), max(likeShare(limit), limit-len(owned)))
	no := max(0, min(len(owned), limit-ns))
	ns = max(0, min(len(streamed), limit-no))
	if capped {
		ns = min(ns, no)
	}
	out := make([]Item, 0, no+ns)
	for i, j := 0, 0; i < no || j < ns; {
		for k := 0; k < 2 && i < no; k++ {
			out = append(out, owned[i])
			i++
		}
		if j < ns {
			out = append(out, streamed[j])
			j++
		}
	}
	return out
}

// yearsOff is how far year is from want; an unknown year is farthest.
func yearsOff(year, want int) int {
	if year == 0 || want == 0 {
		return math.MaxInt
	}
	return max(year-want, want-year)
}

// recentPlay is one recent play: an item, and its series if the source said.
type recentPlay struct {
	ref    source.Ref
	series string
	at     time.Time
}

// recentPlays is what the viewer played last, finished or partway, newest
// first: Reeltinee's watch state for shared sources, and each per-user
// source's own history, whose failure only leaves that source out.
func (s *Service) recentPlays(ctx context.Context, a *access) ([]recentPlay, error) {
	es, err := s.watch.Recent(ctx, a.profileID, historyAsk)
	if err != nil {
		return nil, err
	}
	var out []recentPlay
	for _, e := range es {
		v, ok := a.sources[e.Ref.Source]
		if !ok {
			continue
		}
		if _, atSource := tracksProgress(v); atSource {
			continue
		}
		out = append(out, recentPlay{ref: e.Ref, at: e.Updated})
	}
	for _, v := range a.sortedSources() {
		if _, ok := tracksProgress(v); !ok {
			continue
		}
		h, ok := v.src.(source.History)
		if !ok {
			continue
		}
		hctx, cancel := context.WithTimeout(ctx, homeSourceTimeout)
		list, err := h.RecentlyPlayed(hctx, v.viewer(a.userID), historyAsk)
		cancel()
		if err != nil {
			if !errors.Is(err, source.ErrNoAccount) {
				s.log.Warn("home: history unavailable", "source", v.id, "err", redactText(err.Error()))
			}
			continue
		}
		for _, p := range list {
			out = append(out, recentPlay{ref: source.Ref{Source: v.id, Item: p.ItemID}, series: p.SeriesID, at: p.LastPlayed})
		}
	}
	// Newest first; a source that gives no date keeps its order, last.
	slices.SortStableFunc(out, func(x, y recentPlay) int { return y.at.Compare(x.at) })
	return out, nil
}

// seedOf is the film or series p is of: the item itself, or an episode's
// series (from the source's history, else through its season). ok is
// false when it is neither, or can't be described.
func (s *Service) seedOf(ctx context.Context, a *access, p recentPlay) (Item, bool, error) {
	v, ok := a.sources[p.ref.Source]
	if !ok {
		return Item{}, false, nil
	}
	if p.series != "" {
		return s.resolveSeed(ctx, a, source.Ref{Source: v.id, Item: p.series})
	}
	it, ok, err := s.resolve(ctx, a, p.ref)
	if err != nil || !ok {
		return Item{}, false, err
	}
	if recommendable(it) {
		return it, true, nil
	}
	det, isDetailer := v.src.(source.Detailer)
	if it.Kind != string(source.KindEpisode) || it.Parent == "" || !isDetailer {
		return Item{}, false, nil
	}
	season, err := source.ParseRef(it.Parent)
	if err != nil || season.Source != v.id {
		return Item{}, false, nil
	}
	dctx, cancel := context.WithTimeout(ctx, homeSourceTimeout)
	d, err := det.Detail(dctx, v.viewer(a.userID), season.Item)
	cancel()
	if err != nil || d.Kind != source.KindSeason || d.ParentID == "" {
		return Item{}, false, nil
	}
	return s.resolveSeed(ctx, a, source.Ref{Source: v.id, Item: d.ParentID})
}

// resolveSeed describes ref as a seed, if it is a film or series.
func (s *Service) resolveSeed(ctx context.Context, a *access, ref source.Ref) (Item, bool, error) {
	it, ok, err := s.resolve(ctx, a, ref)
	if err != nil || !ok || !recommendable(it) {
		return Item{}, false, err
	}
	return it, true, nil
}

// becauseRows are Home's "Because you watched" rows: up to
// s.recs.rows of them, each the seed's list, none of whose items is in an
// earlier row, was played lately or was finished (watchedRefs). The first likeFills seeds whose own
// list is not empty are filled from the streaming sources (likeStreamed),
// within shelfTimeout of the start, as More like this is (likeMix), and
// each row shows no more streamed items than others.
func (s *Service) becauseRows(ctx context.Context, a *access) ([]HomeRow, error) {
	n := s.recs.rows
	if !s.recs.on || n <= 0 {
		return nil, nil
	}
	dctx, cancel := context.WithTimeout(ctx, shelfTimeout)
	defer cancel()
	plays, err := s.recentPlays(ctx, a)
	if err != nil {
		return nil, err
	}
	// The seeds, newest first and each once: a few spare, for those with
	// too little like them.
	want := 2*n + 1
	type found struct {
		it  Item
		ok  bool
		err error
	}
	var seeds []Item
	seen := map[string]bool{}
	for start := 0; start < len(plays) && len(seeds) < want; start += want {
		batch := plays[start:min(start+want, len(plays))]
		res := make([]found, len(batch))
		var wg sync.WaitGroup
		for i, p := range batch {
			wg.Go(func() { res[i].it, res[i].ok, res[i].err = s.seedOf(ctx, a, p) })
		}
		wg.Wait()
		for _, f := range res {
			if f.err != nil {
				return nil, f.err
			}
			if !f.ok || len(seeds) == want {
				continue
			}
			dup := false
			for _, r := range copiesOf(f.it) {
				dup = dup || seen[r]
			}
			if dup {
				continue
			}
			for _, r := range copiesOf(f.it) {
				seen[r] = true
			}
			seeds = append(seeds, f.it)
		}
	}
	// What was played lately, what the viewer finished, and every seed, is
	// listed in no row.
	played := map[string]bool{}
	for _, p := range plays {
		played[p.ref.String()] = true
		if p.series != "" {
			played[source.Ref{Source: p.ref.Source, Item: p.series}.String()] = true
		}
	}
	finished, err := s.watchedRefs(ctx, a, false)
	if err != nil {
		return nil, err
	}
	for _, r := range finished {
		played[r.String()] = true
	}
	for r := range seen {
		played[r] = true
	}
	// Ask for every seed's list at once (each its own skip set), then
	// keep them in order, dropping what an earlier row has.
	lists := make([][]Item, len(seeds))
	skips := make([]map[string]bool, len(seeds))
	errs := make([]error, len(seeds))
	var wg sync.WaitGroup
	for i, seed := range seeds {
		wg.Go(func() {
			skips[i] = map[string]bool{}
			for r := range played {
				skips[i][r] = true
			}
			lists[i], errs[i] = s.moreLike(ctx, a, seed, 2*homeRow, skips[i])
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	// Then the streamed fill, for the first few with any of their own.
	streamed := make([][]Item, len(seeds))
	fills := 0
	for i, seed := range seeds {
		if fills == likeFills || dctx.Err() != nil {
			break
		}
		if len(lists[i]) == 0 {
			continue
		}
		fills++
		wg.Go(func() { streamed[i], errs[i] = s.likeStreamed(ctx, dctx, a, seed, homeRow, skips[i], lists[i]) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	var rows []HomeRow
	shown := map[string]bool{}
	for i, seed := range seeds {
		fresh := func(l []Item) []Item {
			return slices.DeleteFunc(slices.Clone(l), func(it Item) bool {
				return slices.ContainsFunc(copiesOf(it), func(r string) bool { return shown[r] })
			})
		}
		items := likeMix(fresh(lists[i]), fresh(streamed[i]), homeRow, true)
		if len(items) < minBecause {
			continue
		}
		for _, it := range items {
			for _, r := range copiesOf(it) {
				shown[r] = true
			}
		}
		id := "because_you_watched"
		if len(rows) > 0 {
			id += "_" + strconv.Itoa(len(rows)+1)
		}
		because := seed
		rows = append(rows, HomeRow{ID: id, Title: "Because you watched " + seed.Title, Items: homeItems(items), Because: &because})
		if len(rows) == n {
			break
		}
	}
	return rows, nil
}
