package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/watch"
)

// Item state: played and favorite marks, and the home rows.
//
// As with progress, a per-user source keeps the state it declares a
// tracker for (Progress, Favorites); everything else is Reeltinee's own
// (internal/watch).

const (
	// homeRow bounds each home row.
	homeRow = 20
	// continueRowCap is how many items Continue watching shows.
	continueRowCap = 12
	// progressRefs bounds the copies in progress fed to the catalog's
	// dedup (catalog.Access.Progress).
	progressRefs = 500
	// homeSourceTimeout bounds each source asked for a home row.
	homeSourceTimeout = 5 * time.Second
)

// shelfTimeout bounds the sources' shelves on Home, all asked at once.
var shelfTimeout = 3 * time.Second

func catalogKey(v visible, ref source.Ref) catalog.ItemKey {
	return catalog.ItemKey{SourceID: v.id, ViewKey: v.scope.ViewKey, ItemID: ref.Item}
}

// itemState resolves the {ref} item for a state change; on failure it
// has answered.
func (s *Service) itemState(w http.ResponseWriter, r *http.Request) (*access, source.Ref, visible, bool) {
	a, ok := s.access(w, r)
	if !ok {
		return nil, source.Ref{}, visible{}, false
	}
	ref, v, ok := s.refFor(w, r, a, "ref")
	return a, ref, v, ok
}

func (s *Service) setPlayed(played bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, ref, v, ok := s.itemState(w, r)
		if !ok {
			return
		}
		ctx, cancel := sourceCtx(r)
		defer cancel()
		var err error
		if pt, ok := tracksProgress(v); ok {
			if !played {
				up, ok := pt.(source.Unplayer)
				if !ok {
					httpapi.Error(w, http.StatusNotImplemented, "not_supported", "this source can't mark items unplayed from Reeltinee yet")
					return
				}
				err = up.MarkUnplayed(ctx, v.viewer(a.userID), ref.Item)
			} else {
				err = pt.ReportProgress(ctx, v.viewer(a.userID), ref.Item, source.Position{Played: true})
			}
		} else {
			err = s.watch.Put(ctx, a.profileID, ref, source.Position{Played: played})
		}
		if err != nil {
			s.stateError(w, r, v, err)
			return
		}
		s.forgetWatched(v)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Service) setFavorite(favorite bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, ref, v, ok := s.itemState(w, r)
		if !ok {
			return
		}
		ctx, cancel := sourceCtx(r)
		defer cancel()
		var err error
		if ft, ok := tracksFavorites(v); ok {
			err = ft.SetFavorite(ctx, v.viewer(a.userID), ref.Item, favorite)
		} else {
			err = s.watch.SetFavorite(ctx, a.profileID, ref, favorite)
		}
		if err != nil {
			s.stateError(w, r, v, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// stateError answers a failed state write: the source's errors as
// sourceError does, Reeltinee's own as 500.
func (s *Service) stateError(w http.ResponseWriter, r *http.Request, v visible, err error) {
	if _, ok := tracksProgress(v); ok {
		s.sourceError(w, r, v, err)
		return
	}
	if _, ok := tracksFavorites(v); ok {
		s.sourceError(w, r, v, err)
		return
	}
	s.internalError(w, r, err)
}

// tracksFavorites is v's FavoriteTracker if favorites live at the source:
// never for a profile other than its login's default, whose favorites stay
// its own rather than the login's account's (localState).
func tracksFavorites(v visible) (source.FavoriteTracker, bool) {
	ft, ok := v.src.(source.FavoriteTracker)
	return ft, ok && !v.localState && v.src.Identity() == source.PerUser && source.Has(v.src, source.Favorites)
}

// progressRefs are the copies the user is partway through, as Reeltinee's
// watch state has them, for the catalog's dedup.
func (s *Service) progressRefs(ctx context.Context, userID string) ([]source.Ref, error) {
	es, err := s.watch.ContinueWatching(ctx, userID, progressRefs)
	if err != nil {
		return nil, err
	}
	out := make([]source.Ref, 0, len(es))
	for _, e := range es {
		out = append(out, e.Ref)
	}
	return out, nil
}

// HomeItem is an item in a home row; PositionMs and DurationMs are set in
// continue watching. An item the index doesn't hold (an episode) has
// only its ref, kind and title when its source can describe it. Owned is
// true for an item from one of the caller's media libraries
// (source.IsLibrary: Jellyfin, Emby, Plex), false for one only streamed
// (AIOStreams) or from IPTV. An episode's Series, SeriesTitle and Season
// (on Item) name its show, in up_next and, where the source says, in
// continue_watching.
type HomeItem struct {
	Item
	PositionMs int64 `json:"position_ms,omitempty"`
	DurationMs int64 `json:"duration_ms,omitempty"`
	Owned      bool  `json:"owned"`
	// Ready is set on the ready_for_you row's items (see notify.go).
	Ready *ReadyNote `json:"ready,omitempty"`
}

// HomeRow is one row of GET /api/v1/home. Because is the film or series
// a "Because you watched" row is for.
type HomeRow struct {
	ID      string     `json:"id"`
	Title   string     `json:"title"`
	Items   []HomeItem `json:"items"`
	Because *Item      `json:"because,omitempty"`
}

// Home is GET /api/v1/home: continue_watching, up_next (see
// discover.go), recordings (finished recordings the caller sees, newest
// first; see dvr.go), favorites, recently_added, top_rated, on_now and
// recent_channels, then start_series, new_films and new_series, in that order, each present even when empty. The
// "Because you watched" rows (because_you_watched, because_you_watched_2,
// ...; see recommend.go) come after favorites, only those with something
// in them, then the sources' shelves (shelf_<source>_<shelf>; see
// shelfRows), then coming_soon (titles yet to come out, from the same
// shelves, soonest first; see comingSoonRow) when it has any, then
// todays_pick when a theme has enough in it: owned films
// shuffled for the day, alternating with streamed ones from the sources'
// catalogs (see discover.go), and last ready_for_you (what became ready for
// the caller: see notify.go). Owned is set on every row's items alike.
type Home struct {
	Rows []HomeRow `json:"rows"`
}

func (s *Service) home(w http.ResponseWriter, r *http.Request) {
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	// Favorites and On now both start from the favorites: read once.
	ctx := withFavoritesOnce(r.Context())
	// The rows don't depend on each other, and some ask the sources.
	var ready, cont, upNext, recs, favs, top, recent, newFilms, newSeries, start, onNow, recentCh []HomeItem
	rows := []struct {
		items *[]HomeItem
		build func(context.Context, *access) ([]HomeItem, error)
	}{{&ready, s.readyRow}, {&cont, s.continueRow}, {&upNext, s.upNextRow}, {&recs, s.recordingsRow}, {&favs, s.favoritesRow}, {&top, s.topRatedRow},
		{&recent, s.recentRow}, {&newFilms, s.newFilmsRow}, {&newSeries, s.newSeriesRow}, {&start, s.startSeriesRow},
		{&onNow, s.onNowRow}, {&recentCh, s.recentChannelsRow}}
	errs := make([]error, len(rows)+2)
	var because, shelves []HomeRow
	var pick, soon HomeRow
	var picked bool
	// The rows a viewer hid aren't built: "Because you watched" and Today's
	// pick ask the sources, and no app would show them.
	prefs, err := s.preferences(ctx, s.st.R, a.profileID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var wg sync.WaitGroup
	for i, row := range rows {
		wg.Go(func() {
			*row.items, errs[i] = row.build(ctx, a)
		})
	}
	if !homeRowHidden(prefs.HomeRows, homeRowBecause) {
		wg.Go(func() { because, errs[len(rows)] = s.becauseRows(ctx, a) })
	}
	if !homeRowHidden(prefs.HomeRows, homeRowTodaysPick) {
		wg.Go(func() { pick, picked, errs[len(rows)+1] = s.todaysPick(ctx, a) })
	}
	wg.Go(func() { shelves, soon = s.shelfRows(ctx, a) })
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		s.internalError(w, r, err)
		return
	}
	start = notStarted(start, cont, upNext)
	var rated []*Item
	for _, row := range [][]HomeItem{cont, favs, top, recent, newFilms, newSeries, start, pick.Items} {
		for i := range row {
			rated = append(rated, &row[i].Item)
		}
	}
	for _, row := range slices.Concat(because, shelves, []HomeRow{soon}) {
		for i := range row.Items {
			rated = append(rated, &row.Items[i].Item)
		}
	}
	s.rate(ctx, false, rated...)
	out := []HomeRow{
		{ID: "continue_watching", Title: "Continue watching", Items: cont},
		{ID: "up_next", Title: "Up next", Items: upNext},
		{ID: "recordings", Title: "Recordings", Items: recs},
		{ID: "favorites", Title: "Favorites", Items: favs},
	}
	out = append(out, because...)
	out = append(out, shelves...)
	if len(soon.Items) > 0 {
		out = append(out, soon)
	}
	if picked {
		out = append(out, pick)
	}
	out = append(out,
		HomeRow{ID: "recently_added", Title: "Recently added", Items: recent},
		HomeRow{ID: "top_rated", Title: "Top rated you haven't seen", Items: top},
		HomeRow{ID: "on_now", Title: "On now", Items: onNow},
		HomeRow{ID: "recent_channels", Title: "Recently watched", Items: recentCh},
		HomeRow{ID: "start_series", Title: "Start a series", Items: start},
		HomeRow{ID: "new_films", Title: "New films", Items: newFilms},
		HomeRow{ID: "new_series", Title: "New episodes", Items: newSeries},
		// Last, so clients that read rows by position before it existed
		// still find theirs; Home draws it where home_rows puts it.
		HomeRow{ID: "ready_for_you", Title: "Ready for you", Items: ready},
	)
	for _, row := range out {
		for i := range row.Items {
			v, ok := a.sources[row.Items[i].Source.ID]
			row.Items[i].Owned = ok && source.IsLibrary(v.src) && !row.Items[i].Streams
		}
	}
	httpapi.JSON(w, http.StatusOK, Home{Rows: out})
}

// resolve describes ref for a home row: from the index, else (an
// episode) from its source's Detailer; ok is false if neither knows it.
func (s *Service) resolve(ctx context.Context, a *access, ref source.Ref) (Item, bool, error) {
	v, ok := a.sources[ref.Source]
	if !ok {
		return Item{}, false, nil
	}
	if _, rec := source.RecordingID(ref.Item); rec {
		d, ok, err := s.recordingItem(ctx, a, ref)
		return d.Item, ok, err
	}
	// Continue watching, favorites and the seeds of recommendations may
	// hold what a kids profile has since been kept from, or an episode of
	// it, which the index doesn't hold: none of it is a row's to show.
	if !s.kidsAllows(ctx, a, v, ref) {
		return Item{}, false, nil
	}
	e, err := s.cat.Get(ctx, a.catalog, catalogKey(v, ref))
	if err == nil {
		it, ok := s.entryJSON(a, e)
		return it, ok, nil
	}
	if !errors.Is(err, catalog.ErrNotFound) {
		return Item{}, false, err
	}
	det, ok := v.src.(source.Detailer)
	if !ok {
		return Item{}, false, nil
	}
	dctx, cancel := context.WithTimeout(ctx, homeSourceTimeout)
	defer cancel()
	d, err := det.Detail(dctx, v.viewer(a.userID), ref.Item)
	if err != nil {
		return Item{}, false, nil
	}
	d.ID = ref.Item
	return s.itemJSON(v, d.Item), true, nil
}

// resolveRow describes refs in order until n of them are known (and kept,
// when keep isn't nil), a row's worth at a time: an episode's description
// comes from its source. It returns each item with its index in refs.
func (s *Service) resolveRow(ctx context.Context, a *access, refs []source.Ref, n int, keep func(Item) bool) ([]Item, []int, error) {
	return s.resolveRowBy(ctx, a, refs, n, func(it Item) int {
		if keep == nil || keep(it) {
			return 0
		}
		return -1
	}, 1)
}

// resolveRowBy is resolveRow with up to n items of each of classes
// classes, in refs' order: class names an item's class, 0 to classes-1,
// or a negative number to leave it out. It stops once every class has n.
func (s *Service) resolveRowBy(ctx context.Context, a *access, refs []source.Ref, n int, class func(Item) int, classes int) ([]Item, []int, error) {
	type found struct {
		it  Item
		ok  bool
		err error
	}
	var items []Item
	var at []int
	counts := make([]int, classes)
	full := func() bool { return !slices.ContainsFunc(counts, func(c int) bool { return c < n }) }
	for start := 0; start < len(refs) && !full(); start += n {
		batch := refs[start:min(start+n, len(refs))]
		res := make([]found, len(batch))
		var wg sync.WaitGroup
		for i, ref := range batch {
			wg.Go(func() {
				res[i].it, res[i].ok, res[i].err = s.resolve(ctx, a, ref)
			})
		}
		wg.Wait()
		for i, f := range res {
			if f.err != nil {
				return nil, nil, f.err
			}
			if !f.ok {
				continue
			}
			if c := class(f.it); c >= 0 && c < classes && counts[c] < n {
				counts[c]++
				items = append(items, f.it)
				at = append(at, start+i)
			}
		}
	}
	return items, at, nil
}

// continueRow is what the viewer is partway through, newest first: Reeltinee's
// watch state for shared sources, and each per-user source's own resume
// list (a Resumer), whose failure only leaves that source out.
func (s *Service) continueRow(ctx context.Context, a *access) ([]HomeItem, error) {
	es, err := s.watch.ContinueWatching(ctx, a.profileID, 4*homeRow)
	if err != nil {
		return nil, err
	}
	// Reeltinee keeps no watch state for a per-user source; its own resume
	// list does.
	es = slices.DeleteFunc(es, func(e watch.Entry) bool {
		v, ok := a.sources[e.Ref.Source]
		if !ok {
			return true
		}
		_, atSource := tracksProgress(v)
		return atSource
	})
	for _, v := range a.sortedSources() {
		if _, ok := tracksProgress(v); !ok {
			continue
		}
		rs, ok := v.src.(source.Resumer)
		if !ok {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, homeSourceTimeout)
		list, err := rs.Resuming(rctx, v.viewer(a.userID), 4*homeRow)
		cancel()
		if err != nil {
			s.log.Warn("home: continue watching unavailable", "source", v.id, "err", redactText(err.Error()))
			continue
		}
		for _, r := range list {
			es = append(es, watch.Entry{Ref: source.Ref{Source: v.id, Item: r.ItemID}, Position: r.Position, Updated: r.LastPlayed})
		}
	}
	// Newest first; a source that gives no date keeps its order, last.
	slices.SortStableFunc(es, func(x, y watch.Entry) int { return y.Updated.Compare(x.Updated) })
	refs := make([]source.Ref, len(es))
	for i, e := range es {
		refs[i] = e.Ref
	}
	items, at, err := s.resolveRow(ctx, a, refs, continueRowCap, nil)
	if err != nil {
		return nil, err
	}
	out := []HomeItem{}
	for i, it := range items {
		e := es[at[i]]
		out = append(out, HomeItem{Item: it, PositionMs: e.Position.At.Milliseconds(), DurationMs: e.Position.Duration.Milliseconds()})
	}
	return out, nil
}

// favoritesRow is Reeltinee's favorites, newest first, then each per-user
// source's own: up to homeRow titles and up to homeRow channels, so
// starring channels never pushes a saved film or show off the row (the
// web shows its titles, the Apple TV guide its channels).
func (s *Service) favoritesRow(ctx context.Context, a *access) ([]HomeItem, error) {
	refs, err := s.favoriteRefs(ctx, a)
	if err != nil {
		return nil, err
	}
	items, _, err := s.resolveRowBy(ctx, a, refs, homeRow, func(it Item) int {
		if it.Kind == string(source.KindChannel) {
			return 1
		}
		return 0
	}, 2)
	if err != nil {
		return nil, err
	}
	return homeItems(items), nil
}

// favoritesPage is how many favorites a page of GET /favorites has when
// ?limit= is absent, and favoritesMax the most it may ask for.
const (
	favoritesPage = 100
	favoritesMax  = 500
)

// listFavorites is GET /api/v1/favorites: every favorite of the caller, in
// the favorites row's order (Reeltinee's newest first, then each per-user
// source's own), a page at a time; ?kind= (movie, series or channel)
// narrows it. The cursor is where the next page starts in that order.
func (s *Service) listFavorites(w http.ResponseWriter, r *http.Request) {
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	var keep func(Item) bool
	switch k := source.ItemKind(q.Get("kind")); k {
	case "":
	case source.KindMovie, source.KindSeries, source.KindChannel:
		keep = func(it Item) bool { return it.Kind == string(k) }
	default:
		badRequest(w, "kind must be movie, series or channel")
		return
	}
	limit, ok := limitParam(w, r, favoritesMax)
	if !ok {
		return
	}
	if limit == 0 {
		limit = favoritesPage
	}
	from := 0
	if c := q.Get("cursor"); c != "" {
		n, err := strconv.Atoi(c)
		if err != nil || n < 0 {
			httpapi.Error(w, http.StatusBadRequest, "bad_cursor", "invalid cursor")
			return
		}
		from = n
	}
	refs, err := s.favoriteRefs(r.Context(), a)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	from = min(from, len(refs))
	items, at, err := s.resolveRow(r.Context(), a, refs[from:], limit, keep)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := Page{Items: items}
	if out.Items == nil {
		out.Items = []Item{}
	}
	if len(items) == limit {
		if after := from + at[len(at)-1] + 1; after < len(refs) {
			out.Next = strconv.Itoa(after)
		}
	}
	httpapi.JSON(w, http.StatusOK, out)
}

type favoritesKey struct{}

// favoritesMemo is one reading of the favorites, shared by everything
// under a context from withFavoritesOnce.
type favoritesMemo struct {
	once sync.Once
	refs []source.Ref
	err  error
}

// withFavoritesOnce has every favoriteRefs under ctx share one reading: a
// /home's rows, which would otherwise each ask every per-user source.
func withFavoritesOnce(ctx context.Context) context.Context {
	return context.WithValue(ctx, favoritesKey{}, &favoritesMemo{})
}

// favoriteRefs is Reeltinee's favorites, newest first, then each per-user
// source's own; a source that can't list them is left out. Under
// withFavoritesOnce, they are read once.
func (s *Service) favoriteRefs(ctx context.Context, a *access) ([]source.Ref, error) {
	m, ok := ctx.Value(favoritesKey{}).(*favoritesMemo)
	if !ok {
		return s.readFavoriteRefs(ctx, a)
	}
	m.once.Do(func() { m.refs, m.err = s.readFavoriteRefs(ctx, a) })
	return slices.Clone(m.refs), m.err
}

func (s *Service) readFavoriteRefs(ctx context.Context, a *access) ([]source.Ref, error) {
	refs, err := s.watch.Favorites(ctx, a.profileID)
	if err != nil {
		return nil, err
	}
	refs = slices.DeleteFunc(refs, func(r source.Ref) bool {
		v, ok := a.sources[r.Source]
		if !ok {
			return true
		}
		_, atSource := tracksFavorites(v)
		return atSource
	})
	for _, v := range a.sortedSources() {
		ft, ok := tracksFavorites(v)
		if !ok {
			continue
		}
		fctx, cancel := context.WithTimeout(ctx, homeSourceTimeout)
		ids, err := ft.Favorites(fctx, v.viewer(a.userID))
		cancel()
		if err != nil {
			s.log.Warn("home: favorites unavailable", "source", v.id, "err", redactText(err.Error()))
			continue
		}
		for _, id := range ids {
			refs = append(refs, source.Ref{Source: v.id, Item: id})
		}
	}
	return refs, nil
}

func homeItems(items []Item) []HomeItem {
	out := []HomeItem{}
	for _, it := range items {
		out = append(out, HomeItem{Item: it})
	}
	return out
}

func isChannel(it Item) bool { return it.Kind == string(source.KindChannel) }

// recentChannelsRow is the live channels the viewer watched, the most
// recent first.
func (s *Service) recentChannelsRow(ctx context.Context, a *access) ([]HomeItem, error) {
	refs, err := s.watch.RecentLive(ctx, a.profileID, 4*homeRow)
	if err != nil {
		return nil, err
	}
	items, _, err := s.resolveRow(ctx, a, refs, homeRow, isChannel)
	if err != nil {
		return nil, err
	}
	return homeItems(items), nil
}

// onNowRow is live channels for the viewer, never empty while they can see
// one: their favorite channels, newest first, then the ones they watch
// most, then the ones everyone watches most; with none of those, the first
// channels by number.
func (s *Service) onNowRow(ctx context.Context, a *access) ([]HomeItem, error) {
	favs, err := s.favoriteRefs(ctx, a)
	if err != nil {
		return nil, err
	}
	usual, err := s.watch.UsualLive(ctx, a.profileID, 4*homeRow)
	if err != nil {
		return nil, err
	}
	popular, err := s.watch.PopularLive(ctx, 4*homeRow)
	if err != nil {
		return nil, err
	}
	var refs []source.Ref
	seen := map[source.Ref]bool{}
	for _, r := range slices.Concat(favs, usual, popular) {
		if !seen[r] {
			seen[r] = true
			refs = append(refs, r)
		}
	}
	items, _, err := s.resolveRow(ctx, a, refs, homeRow, isChannel)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		p, err := s.cat.List(ctx, source.KindChannel, catalog.ListOptions{Access: a.catalog, Sort: catalog.SortNumber, Limit: homeRow})
		if err != nil {
			return nil, err
		}
		items = s.entriesJSON(a, p.Items)
	}
	return homeItems(items), nil
}

// recentRow is the newest films and series in the catalog.
func (s *Service) recentRow(ctx context.Context, a *access) ([]HomeItem, error) {
	var all []catalog.Entry
	for _, kind := range []source.ItemKind{source.KindMovie, source.KindSeries} {
		p, err := s.cat.List(ctx, kind, catalog.ListOptions{Access: a.catalog, Sort: catalog.SortAdded, Limit: homeRow, Remote: &notRemote})
		if err != nil {
			return nil, err
		}
		all = append(all, p.Items...)
	}
	slices.SortStableFunc(all, func(x, y catalog.Entry) int { return y.Added.Compare(x.Added) })
	out := []HomeItem{}
	for _, it := range s.entriesJSON(a, all) {
		if len(out) == homeRow {
			break
		}
		out = append(out, HomeItem{Item: it})
	}
	return out, nil
}

// topRatedRow is the best-rated films in the catalog the viewer hasn't
// started or finished ("Top rated you haven't seen").
func (s *Service) topRatedRow(ctx context.Context, a *access) ([]HomeItem, error) {
	mine, err := s.watchedRefs(ctx, a, true)
	if err != nil {
		return nil, err
	}
	p, err := s.cat.List(ctx, source.KindMovie, catalog.ListOptions{Access: a.catalog, Sort: catalog.SortRating, Limit: homeRow, Exclude: mine})
	if err != nil {
		return nil, err
	}
	return ratedOnly(s.entriesJSON(a, p.Items)), nil
}

// ratedOnly is items up to the first unrated one: unrated titles sort
// last, and they aren't "top rated" or "best rated".
func ratedOnly(items []Item) []HomeItem {
	out := []HomeItem{}
	for _, it := range items {
		if it.Rating == 0 {
			break
		}
		out = append(out, HomeItem{Item: it})
	}
	return out
}

// notRemote leaves the streams media libraries relay (catalog
// ListOptions.Remote) out of recently_added, new_films and new_series:
// a streamed catalog adds hundreds of titles at once, which would push
// the household's own new arrivals out. They have the Library's
// stream_now shelves instead (see streamNow).
var notRemote = false

// newFilmsRow is the newest films in the catalog: recently_added's films.
func (s *Service) newFilmsRow(ctx context.Context, a *access) ([]HomeItem, error) {
	return s.newestRow(ctx, a, source.KindMovie)
}

// newSeriesRow is the newest series in the catalog: recently_added's
// series, which Home calls New episodes.
func (s *Service) newSeriesRow(ctx context.Context, a *access) ([]HomeItem, error) {
	return s.newestRow(ctx, a, source.KindSeries)
}

func (s *Service) newestRow(ctx context.Context, a *access, kind source.ItemKind) ([]HomeItem, error) {
	p, err := s.cat.List(ctx, kind, catalog.ListOptions{Access: a.catalog, Sort: catalog.SortAdded, Limit: homeRow, Remote: &notRemote})
	if err != nil {
		return nil, err
	}
	return homeItems(s.entriesJSON(a, p.Items)), nil
}

// startSeriesRow is series to start ("Start a series"):
// series from the viewer's media libraries (source.IsLibrary; with none,
// from everything the index lists), best rated first, rated only, less
// those they have finished or, as far as their history says, started.
// Home then drops the series of continue_watching and up_next too (see
// notStarted), so it asks for more than a row's worth.
func (s *Service) startSeriesRow(ctx context.Context, a *access) ([]HomeItem, error) {
	acc := a.catalog
	if owned := a.ownedSources(); len(owned) > 0 {
		acc.Scopes = nil
		for _, sc := range a.catalog.Scopes {
			if slices.Contains(owned, sc.SourceID) {
				acc.Scopes = append(acc.Scopes, sc)
			}
		}
	}
	mine, err := s.watchedRefs(ctx, a, true)
	if err != nil {
		return nil, err
	}
	plays, err := s.recentPlays(ctx, a)
	if err != nil {
		return nil, err
	}
	for _, p := range plays {
		if p.series != "" {
			mine = append(mine, source.Ref{Source: p.ref.Source, Item: p.series})
		}
	}
	p, err := s.cat.List(ctx, source.KindSeries, catalog.ListOptions{Access: acc, Sort: catalog.SortRating, Limit: 2 * homeRow, Exclude: mine})
	if err != nil {
		return nil, err
	}
	return ratedOnly(s.entriesJSON(a, p.Items)), nil
}

// notStarted is start less the series an item of cont or upNext is of,
// at most a row's worth.
func notStarted(start []HomeItem, cont, upNext []HomeItem) []HomeItem {
	begun := map[string]bool{}
	for _, it := range slices.Concat(cont, upNext) {
		if it.Series != "" {
			begun[it.Series] = true
		}
		if it.Kind == string(source.KindSeries) {
			begun[it.Ref] = true
		}
	}
	out := []HomeItem{}
	for _, it := range start {
		if len(out) == homeRow {
			break
		}
		if begun[it.Ref] || slices.ContainsFunc(it.AlsoIn, func(c Copy) bool { return begun[c.Ref] }) {
			continue
		}
		out = append(out, it)
	}
	return out
}

// sortedSources are the visible sources in position order.
func (a *access) sortedSources() []visible {
	out := make([]visible, 0, len(a.sources))
	for _, v := range a.sources {
		out = append(out, v)
	}
	slices.SortFunc(out, func(x, y visible) int {
		if x.position != y.position {
			return x.position - y.position
		}
		return cmp.Compare(x.id, y.id)
	})
	return out
}

// shelfRows are Home's rows from the sources' shelves (source.Sheller:
// AIOStreams's trending catalogs), in source order and each source's own,
// with something in them, and the coming_soon row (see comingSoonRow).
// Every source the caller sees that offers shelves is asked at once, for
// at most shelfTimeout, beside the other rows: one that fails or is slow
// only leaves its rows out (with a warning), never failing Home or
// holding it up longer than that.
//
// A shelf's film or series with the provider IDs of one the caller can
// see in the index is shown as the index has it (catalog.Copy), so an
// owned film opens the owned file; others are shown as the source gives
// them, which its Detailer and Player resolve on demand. An item is listed
// once per row, and one yet to come out (source.Unreleased) only in
// coming_soon.
func (s *Service) shelfRows(ctx context.Context, a *access) ([]HomeRow, HomeRow) {
	all := s.sourceShelves(ctx, a, "home")
	now := time.Now()
	var rows []HomeRow
	for _, ss := range all {
		r, err := s.shelfItems(ctx, a, ss.v, ss.shelves, now)
		if err != nil {
			s.log.Warn("home: shelves left out", "source", ss.v.id, "err", redactText(err.Error()))
			continue
		}
		rows = append(rows, r...)
	}
	soon, err := s.comingSoonRow(ctx, a, all, nil)
	if err != nil {
		s.log.Warn("home: coming soon left out", "err", redactText(err.Error()))
	}
	return rows, soon
}

// visibleShelves are a source's shelves.
type visibleShelves struct {
	v       visible
	shelves []source.Shelf
}

// sourceShelves asks every source the caller sees that offers shelves
// for them at once, for at most shelfTimeout, in source order; one that
// fails or is slow is left out with a warning (on page where).
func (s *Service) sourceShelves(ctx context.Context, a *access, where string) []visibleShelves {
	var vs []visible
	for _, v := range a.sortedSources() {
		if _, ok := v.src.(source.Sheller); ok {
			vs = append(vs, v)
		}
	}
	if len(vs) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, shelfTimeout)
	defer cancel()
	got := make([]visibleShelves, len(vs))
	var wg sync.WaitGroup
	for i, v := range vs {
		wg.Go(func() {
			shelves, err := v.src.(source.Sheller).Shelves(ctx, v.viewer(a.userID), homeRow)
			if err != nil {
				s.log.Warn(where+": shelves unavailable", "source", v.id, "err", redactText(err.Error()))
				return
			}
			got[i] = visibleShelves{v, shelves}
		})
	}
	wg.Wait()
	return slices.DeleteFunc(got, func(x visibleShelves) bool { return x.shelves == nil })
}

// shelfItems are v's shelves as home rows, each item swapped for the
// index's copy of it if the caller can see one; the coming soon shelf
// and titles yet to come out at now are left to comingSoonRow.
func (s *Service) shelfItems(ctx context.Context, a *access, v visible, shelves []source.Shelf, now time.Time) ([]HomeRow, error) {
	var out []HomeRow
	for _, sh := range shelves {
		if sh.ID == source.ComingSoonShelf {
			continue
		}
		items := []HomeItem{}
		seen := map[string]bool{}
		for _, it := range sh.Items {
			if len(items) == homeRow || source.Unreleased(it, now) {
				continue
			}
			item, ok, err := s.shelfItem(ctx, a, v, it)
			if err != nil {
				return nil, err
			}
			if !ok || seen[item.Ref] {
				continue
			}
			seen[item.Ref] = true
			items = append(items, HomeItem{Item: item})
		}
		if len(items) > 0 {
			out = append(out, HomeRow{ID: "shelf_" + v.id + "_" + sh.ID, Title: sh.Title, Items: items})
		}
	}
	return out, nil
}

// shelfItem is v's film or series it as the caller sees it: the index's
// copy if they can see one, else the source's own; ok is false for
// anything else.
func (s *Service) shelfItem(ctx context.Context, a *access, v visible, it source.Item) (Item, bool, error) {
	if it.ID == "" || (it.Kind != source.KindMovie && it.Kind != source.KindSeries) {
		return Item{}, false, nil
	}
	e, err := s.cat.Copy(ctx, a.catalog, it.Kind, it.ProviderIDs)
	switch {
	case err == nil:
		item, ok := s.entryJSON(a, e)
		if ok && item.Released == "" && !it.Released.IsZero() {
			item.Released = it.Released.UTC().Format(time.DateOnly)
		}
		return item, ok, nil
	case errors.Is(err, catalog.ErrNotFound):
		if !s.kidsAllowsSource(ctx, a, v, it) {
			return Item{}, false, nil
		}
		return s.itemJSON(v, it), true, nil
	default:
		return Item{}, false, err
	}
}

// comingSoonMax bounds the coming_soon row.
const comingSoonMax = 20

// comingSoonRow is the coming_soon row: the films and series yet to come
// out on every source's coming soon shelf (source.ComingSoonShelf), of
// kinds (any, when nil), once each, soonest first (source.CompareRelease;
// those with no date last), up to comingSoonMax. It has no items when
// there are none.
func (s *Service) comingSoonRow(ctx context.Context, a *access, all []visibleShelves, kinds []source.ItemKind) (HomeRow, error) {
	type cand struct {
		v  visible
		it source.Item
	}
	var cands []cand
	for _, ss := range all {
		for _, sh := range ss.shelves {
			if sh.ID != source.ComingSoonShelf {
				continue
			}
			for _, it := range sh.Items {
				if kinds == nil || slices.Contains(kinds, it.Kind) {
					cands = append(cands, cand{ss.v, it})
				}
			}
		}
	}
	slices.SortStableFunc(cands, func(x, y cand) int { return source.CompareRelease(x.it, y.it) })
	row := HomeRow{ID: "coming_soon", Title: "Coming soon", Items: []HomeItem{}}
	seen := map[string]bool{}
	for _, c := range cands {
		if len(row.Items) == comingSoonMax {
			break
		}
		item, ok, err := s.shelfItem(ctx, a, c.v, c.it)
		if err != nil {
			return HomeRow{}, err
		}
		if !ok || seen[item.Ref] {
			continue
		}
		seen[item.Ref] = true
		row.Items = append(row.Items, HomeItem{Item: item})
	}
	return row, nil
}

// itemPtrs are pointers to items' Items, to rate them in place.
func itemPtrs(items []HomeItem) []*Item {
	out := make([]*Item, len(items))
	for i := range items {
		out[i] = &items[i].Item
	}
	return out
}
