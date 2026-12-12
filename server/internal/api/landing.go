package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// The Library's landing page (GET /api/v1/library/landing): what the
// caller has, by genre, decade and collection, with nothing recommended.
// It is built from the index (catalog.Overview), kept per user and kind
// for overviewTTL, and from the sources' collections (source.Collectioner),
// kept per account for collectionsTTL.

const (
	// overviewTTL is how long a user's genre and decade counts are kept.
	overviewTTL = time.Minute
	// collectionsTTL and collectionsFailTTL are how long a source's
	// collections, or its failure to list them, are kept;
	// collectionsFetch bounds the listing, and collectionsWait how long a
	// request waits for it (a slow listing is there for the next one).
	collectionsTTL     = 5 * time.Minute
	collectionsFailTTL = time.Minute
	collectionsFetch   = 2 * time.Minute
	collectionsWait    = 3 * time.Second
	// watchedTTL and watchedFailTTL are how long a per-user source's list
	// of what the viewer has watched is kept; watchedFetch bounds asking
	// for it.
	watchedTTL     = 2 * time.Minute
	watchedFailTTL = 30 * time.Second
	watchedFetch   = 10 * time.Second
	// maxWatched bounds the watched items read from Reeltinee's watch state.
	maxWatched = 5000
	// collectionPosters is how many posters a collection shows on the
	// landing page.
	collectionPosters = 3
	// cacheEntries bounds each flightCache.
	cacheEntries = 2000
)

// accountKey names a source build as one account sees it.
type accountKey struct {
	source, account string
	gen             uint64
}

func keyOf(v visible) accountKey { return accountKey{source: v.id, account: v.account, gen: v.gen} }

type overviewKey struct {
	user string
	kind source.ItemKind
	// scope is the sources (and accounts) the user saw, so a change to
	// what they may see isn't answered from the cache.
	scope string
}

// LandingGenre is a genre on the landing page: Image is the artwork of
// its best-rated (else newest) title, preferring an owned copy.
type LandingGenre struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
	Image string `json:"image,omitempty"`
}

// LandingDecade is a decade on the landing page; Decade is its first
// year, 0 for "Older" (every title before 1970), and the value of the
// lists' ?decade=.
type LandingDecade struct {
	Decade int    `json:"decade"`
	Label  string `json:"label"`
	Count  int    `json:"count"`
}

// CollectionJSON is a collection (a franchise, a box set) a source keeps.
// Count is how many of its films and series the caller sees, OwnedCount
// how many of those are files the source holds rather than streams it
// relays; Images are the first posters of its items, Image its own.
type CollectionJSON struct {
	Ref        string      `json:"ref"`
	Name       string      `json:"name"`
	Count      int         `json:"count"`
	OwnedCount int         `json:"owned_count"`
	Image      string      `json:"image,omitempty"`
	Images     []string    `json:"images"`
	Source     SourceBrief `json:"source"`
}

// Landing is GET /api/v1/library/landing. ComingSoon is Home's
// coming_soon row, of the landing's kinds, when it has anything in it:
// titles yet to come out that the streaming sources list, to favorite
// ahead of time.
type Landing struct {
	Genres         []LandingGenre   `json:"genres"`
	Decades        []LandingDecade  `json:"decades"`
	Collections    []CollectionJSON `json:"collections"`
	FavoritesCount int              `json:"favorites_count"`
	ComingSoon     *HomeRow         `json:"coming_soon,omitempty"`
	// StreamNow are shelves of the films and series the caller's media
	// libraries relay from elsewhere rather than hold (Item.Streams: a
	// STRM catalog such as Discover), when there are any: stream_top_rated
	// ("Top rated to stream"), then stream_source_<n>, one for each
	// source of the catalog ("Popular on Netflix", a collection the media
	// server tags as a shelf), then stream_genre_<n> for the genres with
	// the most of them (see streamNow). Absent for a caller who sees
	// none, so only those a library was shared with get it.
	StreamNow []HomeRow `json:"stream_now,omitempty"`
}

// CollectionDetail is GET /api/v1/collections/{ref}: the collection and
// its items, each as the index lists it when it holds the item.
type CollectionDetail struct {
	CollectionJSON
	// Backdrop is wide artwork for the page's hero band (the collection's
	// own, or one of its titles'), and Overview its description; both
	// absent when the source has none.
	Backdrop string `json:"backdrop,omitempty"`
	Overview string `json:"overview,omitempty"`
	Items    []Item `json:"items"`
}

// landingKinds reads ?kind=, movie or series; absent is both.
func landingKinds(w http.ResponseWriter, r *http.Request) ([]source.ItemKind, bool) {
	k := r.URL.Query().Get("kind")
	if k == "" {
		return []source.ItemKind{source.KindMovie, source.KindSeries}, true
	}
	ks, err := parseKinds(k)
	if err != nil || len(ks) != 1 || (ks[0] != source.KindMovie && ks[0] != source.KindSeries) {
		badRequest(w, "kind is movie or series")
		return nil, false
	}
	return ks, true
}

// ownedSources are the IDs of the caller's sources that are media
// libraries (source.IsLibrary): what they own, rather than IPTV.
func (a *access) ownedSources() []string {
	var out []string
	for _, v := range a.sortedSources() {
		if source.IsLibrary(v.src) {
			out = append(out, v.id)
		}
	}
	return out
}

func decadeLabel(d int) string {
	if d == 0 {
		return "Older"
	}
	return strconv.Itoa(d) + "s"
}

func (s *Service) landing(w http.ResponseWriter, r *http.Request) {
	kinds, ok := landingKinds(w, r)
	if !ok {
		return
	}
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	out := Landing{Genres: []LandingGenre{}, Decades: []LandingDecade{}, Collections: []CollectionJSON{}}
	var ovs []catalog.Overview
	var colls []CollectionJSON
	var favs int
	errs := make([]error, len(kinds)+1)
	var wg sync.WaitGroup
	ovs = make([]catalog.Overview, len(kinds))
	for i, k := range kinds {
		wg.Go(func() { ovs[i], errs[i] = s.overview(ctx, a, k) })
	}
	wg.Go(func() { colls = s.collectionsJSON(ctx, a, kinds) })
	wg.Go(func() { favs, errs[len(kinds)] = s.favoritesCount(ctx, a, kinds) })
	var soon HomeRow
	var streams []HomeRow
	wg.Go(func() {
		var err error
		if streams, err = s.streamNow(ctx, a, kinds); err != nil {
			s.log.Warn("library: stream now left out", "err", redactText(err.Error()))
		}
	})
	wg.Go(func() {
		var err error
		if soon, err = s.comingSoonRow(ctx, a, s.sourceShelves(ctx, a, "library"), kinds); err != nil {
			s.log.Warn("library: coming soon left out", "err", redactText(err.Error()))
		}
	})
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		s.internalError(w, r, err)
		return
	}
	// Both kinds: a genre's counts add up, and its artwork is from the
	// kind with more of it.
	genres := map[string]*LandingGenre{}
	best := map[string]int{}
	decades := map[int]int{}
	for _, ov := range ovs {
		for _, g := range ov.Genres {
			lg := genres[g.Name]
			if lg == nil {
				lg = &LandingGenre{Name: g.Name}
				genres[g.Name] = lg
			}
			lg.Count += g.Items
			if g.Image != "" && g.Items > best[g.Name] {
				best[g.Name] = g.Items
				lg.Image = s.img.path(g.Key.SourceID, g.Image)
			}
		}
		for _, d := range ov.Decades {
			decades[d.Decade] += d.Items
		}
	}
	for _, g := range genres {
		out.Genres = append(out.Genres, *g)
	}
	slices.SortFunc(out.Genres, func(x, y LandingGenre) int {
		return cmp.Or(cmp.Compare(y.Count, x.Count), strings.Compare(x.Name, y.Name))
	})
	for d, n := range decades {
		out.Decades = append(out.Decades, LandingDecade{Decade: d, Label: decadeLabel(d), Count: n})
	}
	slices.SortFunc(out.Decades, func(x, y LandingDecade) int {
		if (x.Decade == 0) != (y.Decade == 0) {
			if x.Decade == 0 {
				return 1
			}
			return -1
		}
		return cmp.Compare(y.Decade, x.Decade)
	})
	if colls != nil {
		out.Collections = colls
	}
	out.FavoritesCount = favs
	if len(soon.Items) > 0 {
		s.rate(ctx, false, itemPtrs(soon.Items)...)
		for i := range soon.Items {
			v, ok := a.sources[soon.Items[i].Source.ID]
			soon.Items[i].Owned = ok && source.IsLibrary(v.src)
		}
		out.ComingSoon = &soon
	}
	if len(streams) > 0 {
		var rated []*Item
		for _, row := range streams {
			rated = append(rated, itemPtrs(row.Items)...)
		}
		s.rate(ctx, false, rated...)
		out.StreamNow = streams
	}
	httpapi.JSON(w, http.StatusOK, out)
}

const (
	// streamGenres is how many genre shelves stream_now has at most, and
	// streamGenreMin the fewest titles a genre's shelf has.
	streamGenres   = 6
	streamGenreMin = 4
	// streamSourceMin is the fewest titles a source's shelf has.
	streamSourceMin = 3
)

// streamNow is the landing's stream_now: the streams the caller's media
// libraries relay (catalog ListOptions.Remote) of kinds, best rated
// first, less what the caller has started or finished. First all of
// them ("Top rated to stream", rated titles only), then one shelf for
// each source of the catalog (see streamSourceRows), then one for each
// of the genres with the most of them, those with at least
// streamGenreMin: streamGenres less the source shelves, so a catalog
// with six sources or more has no genre shelves. Nil when the caller
// sees none.
func (s *Service) streamNow(ctx context.Context, a *access, kinds []source.ItemKind) ([]HomeRow, error) {
	remote := true
	counts := map[string]int{}
	for _, k := range kinds {
		gs, err := s.cat.GenresOf(ctx, a.catalog, k, 4*streamGenres, &remote)
		if err != nil {
			return nil, err
		}
		for _, g := range gs {
			counts[g.Name] += g.Items
		}
	}
	mine, err := s.watchedRefs(ctx, a, true)
	if err != nil {
		return nil, err
	}
	list := func(genre string) ([]Item, error) {
		var all []catalog.Entry
		for _, k := range kinds {
			p, err := s.cat.List(ctx, k, catalog.ListOptions{Access: a.catalog, Sort: catalog.SortRating, Limit: homeRow,
				Exclude: mine, Remote: &remote, Genre: genre})
			if err != nil {
				return nil, err
			}
			all = append(all, p.Items...)
		}
		slices.SortStableFunc(all, func(x, y catalog.Entry) int { return cmp.Compare(y.Rating, x.Rating) })
		items := s.entriesJSON(a, all)
		return items[:min(len(items), homeRow)], nil
	}
	top, err := list("")
	if err != nil {
		return nil, err
	}
	var rows []HomeRow
	if r := ratedOnly(top); len(r) > 0 {
		rows = append(rows, HomeRow{ID: "stream_top_rated", Title: "Top rated to stream", Items: r})
	}
	sources, err := s.streamSourceRows(ctx, a, kinds, mine)
	if err != nil {
		return nil, err
	}
	rows = append(rows, sources...)
	genres := max(0, streamGenres-len(sources))
	names := make([]string, 0, len(counts))
	for g, n := range counts {
		if n >= streamGenreMin {
			names = append(names, g)
		}
	}
	slices.SortFunc(names, func(x, y string) int { return cmp.Or(cmp.Compare(counts[y], counts[x]), strings.Compare(x, y)) })
	for i, g := range names[:min(len(names), genres)] {
		items, err := list(g)
		if err != nil {
			return nil, err
		}
		if len(items) >= streamGenreMin {
			rows = append(rows, HomeRow{ID: "stream_genre_" + strconv.Itoa(i+1), Title: g + " to stream", Items: homeItems(items)})
		}
	}
	return rows, nil
}

// streamSourceRows are stream_now's shelves of a streamed catalog's
// sources, stream_source_<n>: each collection the media server tags as a
// "Stream now" shelf (source.Collection.StreamNow), named after it, in the
// server's order. A shelf holds the collection's streams of kinds as the
// caller sees them, in the collection's order, less those in mine (what
// the caller has started or finished, every copy of it), and only one with
// at least streamSourceMin is kept. Each title is as the index lists it
// for the caller: one it doesn't list, or hides behind a better copy (the
// household's own file of it), is left out. A collection is listed
// only when the caller sees some of its items, so a member without the
// catalog gets none.
func (s *Service) streamSourceRows(ctx context.Context, a *access, kinds []source.ItemKind, mine []source.Ref) ([]HomeRow, error) {
	remote := true
	vs, lists := s.allCollections(ctx, a)
	var rows []HomeRow
	for i, v := range vs {
		for _, c := range lists[i] {
			if !c.StreamNow {
				continue
			}
			// Every title of kinds: whether it streams is the index's to
			// say (Remote below), since a series' own listing in the
			// collection can't tell (only its episodes are STRM files).
			var refs []source.Ref
			for _, it := range c.Items {
				if slices.Contains(kinds, it.Kind) {
					refs = append(refs, source.Ref{Source: v.id, Item: it.ID})
				}
			}
			if len(refs) < streamSourceMin {
				continue
			}
			// As the other shelves list them: indexed streams the caller
			// may see, not hidden behind a better copy of the title (the
			// household's own file wins), less every copy of what the
			// caller started or finished.
			var all []catalog.Entry
			for _, k := range kinds {
				p, err := s.cat.List(ctx, k, catalog.ListOptions{Access: a.catalog, Sort: catalog.SortRating, Limit: 500,
					Exclude: mine, Remote: &remote, Only: refs})
				if err != nil {
					return nil, err
				}
				all = append(all, p.Items...)
			}
			at := make(map[source.Ref]int, len(refs))
			for n, r := range refs {
				if _, ok := at[r]; !ok {
					at[r] = n
				}
			}
			slices.SortStableFunc(all, func(x, y catalog.Entry) int { return cmp.Compare(at[x.Key.Ref()], at[y.Key.Ref()]) })
			items := s.entriesJSON(a, all)
			items = items[:min(len(items), homeRow)]
			if len(items) >= streamSourceMin {
				rows = append(rows, HomeRow{ID: "stream_source_" + strconv.Itoa(len(rows)+1), Title: c.Title, Items: homeItems(items)})
			}
		}
	}
	return rows, nil
}

// overview is the caller's genre and decade counts of kind, kept for
// overviewTTL.
func (s *Service) overview(ctx context.Context, a *access, kind source.ItemKind) (catalog.Overview, error) {
	return s.overviews.get(ctx, overviewKey{user: a.userID, kind: kind, scope: a.scopeKey()}, time.Minute, time.Minute, overviewTTL, 0,
		func(ctx context.Context) (catalog.Overview, error) {
			return s.cat.Overview(ctx, a.catalog, kind, a.ownedSources())
		})
}

// favoritesCount is how many of the caller's favorites are films or
// series of kinds the index holds.
func (s *Service) favoritesCount(ctx context.Context, a *access, kinds []source.ItemKind) (int, error) {
	refs, err := s.favoriteRefs(ctx, a)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, ref := range refs {
		v, ok := a.sources[ref.Source]
		if !ok {
			continue
		}
		e, err := s.cat.Get(ctx, a.catalog, catalogKey(v, ref))
		if errors.Is(err, catalog.ErrNotFound) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if slices.Contains(kinds, e.Kind) {
			n++
		}
	}
	return n, nil
}

// collections are v's collections as the caller sees them, kept per
// account; nil when v keeps none, or couldn't list them in time.
func (s *Service) collections(ctx context.Context, a *access, v visible) []source.Collection {
	cs, ok := v.src.(source.Collectioner)
	if !ok || (v.src.Identity() == source.PerUser && v.account == "") {
		return nil
	}
	list, err := s.colls.get(ctx, keyOf(v), collectionsWait, collectionsFetch, collectionsTTL, collectionsFailTTL,
		func(ctx context.Context) ([]source.Collection, error) {
			return cs.Collections(ctx, v.viewer(a.userID))
		})
	switch {
	case err == nil:
	case errors.Is(err, errPending):
		s.log.Info("library: collections still loading", "source", v.id)
	case errors.Is(err, source.ErrNoAccount):
	default:
		s.log.Warn("library: collections unavailable", "source", v.id, "err", redactText(err.Error()))
	}
	return s.kidsCollections(ctx, a, v, list)
}

// kidsCollections is list with only the titles a kids profile may see; the
// kept list itself is every account's, so it is cut here, not there.
func (s *Service) kidsCollections(ctx context.Context, a *access, v visible, list []source.Collection) []source.Collection {
	if !a.restricted() {
		return list
	}
	out := make([]source.Collection, 0, len(list))
	for _, c := range list {
		c.Items = slices.DeleteFunc(slices.Clone(c.Items), func(it source.Item) bool {
			return !s.kidsAllowsSource(ctx, a, v, it)
		})
		if len(c.Items) > 0 {
			out = append(out, keepVisibleBackdrop(c))
		}
	}
	return out
}

// keepVisibleBackdrop is c without its backdrop when that is the artwork
// of a title no longer in its items (one a kids profile can't see).
func keepVisibleBackdrop(c source.Collection) source.Collection {
	if c.BackdropItem != "" && !slices.ContainsFunc(c.Items, func(it source.Item) bool { return it.ID == c.BackdropItem }) {
		c.Backdrop, c.BackdropItem = "", ""
	}
	return c
}

// collectionJSON describes c, counting only its items of kinds; ok is
// false when none are.
func (s *Service) collectionJSON(v visible, c source.Collection, kinds []source.ItemKind) (CollectionJSON, []source.Item, bool) {
	out := CollectionJSON{
		Ref: source.Ref{Source: v.id, Item: c.ID}.String(), Name: c.Title,
		Image: s.img.path(v.id, c.Image), Images: []string{}, Source: brief(v),
	}
	var items []source.Item
	for _, it := range c.Items {
		if !slices.Contains(kinds, it.Kind) {
			continue
		}
		items = append(items, it)
		out.Count++
		if !it.Remote {
			out.OwnedCount++
		}
		if len(out.Images) < collectionPosters && it.Image != "" {
			out.Images = append(out.Images, s.img.path(v.id, it.Image))
		}
	}
	return out, items, out.Count > 0
}

// allCollections are the sources the caller sees that keep collections,
// and each one's collections (see collections).
func (s *Service) allCollections(ctx context.Context, a *access) ([]visible, [][]source.Collection) {
	var vs []visible
	for _, v := range a.sortedSources() {
		if _, ok := v.src.(source.Collectioner); ok {
			vs = append(vs, v)
		}
	}
	lists := make([][]source.Collection, len(vs))
	var wg sync.WaitGroup
	for i, v := range vs {
		wg.Go(func() { lists[i] = s.collections(ctx, a, v) })
	}
	wg.Wait()
	return vs, lists
}

// collectionsJSON are the collections of every source the caller sees
// that keeps them, by name, less the stream_now shelves
// (Collection.StreamNow).
func (s *Service) collectionsJSON(ctx context.Context, a *access, kinds []source.ItemKind) []CollectionJSON {
	vs, lists := s.allCollections(ctx, a)
	out := []CollectionJSON{}
	for i, v := range vs {
		for _, c := range lists[i] {
			if c.StreamNow {
				continue // a stream_now shelf instead (see streamNow)
			}
			if cj, _, ok := s.collectionJSON(v, c, kinds); ok {
				out = append(out, cj)
			}
		}
	}
	slices.SortStableFunc(out, func(x, y CollectionJSON) int {
		return cmp.Or(strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)), strings.Compare(x.Ref, y.Ref))
	})
	return out
}

// collection is GET /api/v1/collections/{ref}.
func (s *Service) collection(w http.ResponseWriter, r *http.Request) {
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	ref, v, ok := s.refParse(w, a, r.PathValue("ref"))
	if !ok {
		return
	}
	if _, ok := v.src.(source.Collectioner); !ok {
		notFound(w)
		return
	}
	list := s.collections(r.Context(), a, v)
	i := slices.IndexFunc(list, func(c source.Collection) bool { return c.ID == ref.Item })
	if i < 0 {
		notFound(w)
		return
	}
	c := list[i]
	cj, items, _ := s.collectionJSON(v, c, []source.ItemKind{source.KindMovie, source.KindSeries})
	out := CollectionDetail{CollectionJSON: cj, Backdrop: s.img.path(v.id, c.Backdrop), Overview: c.Overview, Items: []Item{}}
	for _, it := range items {
		e, err := s.cat.Get(r.Context(), a.catalog, catalogKey(v, source.Ref{Source: v.id, Item: it.ID}))
		switch {
		case err == nil:
			if ij, ok := s.entryJSON(a, e); ok {
				out.Items = append(out.Items, ij)
				continue
			}
		case !errors.Is(err, catalog.ErrNotFound):
			s.internalError(w, r, err)
			return
		}
		out.Items = append(out.Items, s.itemJSON(v, it))
	}
	s.rateList(r.Context(), out.Items)
	httpapi.JSON(w, http.StatusOK, out)
}

// watchedRefs are the films and series the caller has finished (with
// started, also those partway, as far as Reeltinee's own watch state knows):
// Reeltinee's watch state for shared sources, and each per-user source's own
// list (source.WatchedLister), kept for watchedTTL. A source that can't
// say is left out, with a warning.
func (s *Service) watchedRefs(ctx context.Context, a *access, started bool) ([]source.Ref, error) {
	es, err := s.watch.Watched(ctx, a.profileID, started, maxWatched)
	if err != nil {
		return nil, err
	}
	out := slices.DeleteFunc(es, func(r source.Ref) bool {
		v, ok := a.sources[r.Source]
		if !ok {
			return true
		}
		_, atSource := tracksProgress(v)
		return atSource
	})
	vs := []visible{}
	for _, v := range a.sortedSources() {
		if _, ok := tracksProgress(v); !ok || v.account == "" {
			continue
		}
		if _, ok := v.src.(source.WatchedLister); ok {
			vs = append(vs, v)
		}
	}
	lists := make([][]string, len(vs))
	var wg sync.WaitGroup
	for i, v := range vs {
		wg.Go(func() {
			ids, err := s.watched.get(ctx, keyOf(v), watchedFetch, watchedFetch, watchedTTL, watchedFailTTL,
				func(ctx context.Context) ([]string, error) {
					return v.src.(source.WatchedLister).WatchedItems(ctx, v.viewer(a.userID))
				})
			if err != nil {
				s.log.Warn("library: watched list unavailable", "source", v.id, "err", redactText(err.Error()))
				return
			}
			lists[i] = ids
		})
	}
	wg.Wait()
	for i, v := range vs {
		for _, id := range lists[i] {
			out = append(out, source.Ref{Source: v.id, Item: id})
		}
	}
	return out, nil
}

// forgetWatched drops v's kept list of what the caller has watched, after
// they marked something played or unplayed.
func (s *Service) forgetWatched(v visible) { s.watched.forget(keyOf(v)) }

// scopeKey names the sources a sees, with its account on each.
func (a *access) scopeKey() string {
	parts := make([]string, 0, len(a.sources))
	for id, v := range a.sources {
		parts = append(parts, id+"\x00"+v.account)
	}
	slices.Sort(parts)
	return strings.Join(parts, "\x01") + "\x03" + a.scopeKids()
}
