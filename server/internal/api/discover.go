package api

import (
	"context"
	"errors"
	"hash/fnv"
	"math/rand/v2"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Home's discovery rows: up_next (the next episode of the series the
// viewer is watching) and todays_pick (one theme a day from what they
// own and haven't seen, and what the streaming sources offer).

const (
	// upNextSeeds bounds the finished episodes of shared sources looked
	// past for up_next, each a few requests to the source.
	upNextSeeds = 8
	// pickMin and pickMax bound todays_pick: a theme with fewer matches
	// is passed over.
	pickMin = 6
	pickMax = 20
	// pickPool is how many owned films a theme lists, and how many each
	// Discoverer is asked for, before the day's shuffle.
	pickPool = 48
	// pickAsks bounds the themes the Discoverers are asked for on one
	// Home.
	pickAsks = 2
	// gemRating is the least rating of a hidden gem, classicRating of a
	// decade's classic and blendRating of a genre blend's title.
	gemRating     = 7.5
	classicRating = 7.0
	blendRating   = 6.5
)

// today is the clock todays_pick rotates by, replaceable in tests.
var today = time.Now

// upNextRow is the next episode of each series the viewer has finished
// episodes of and is not partway through, the newest aired first (those
// with no air date last, the most recently played first): each per-user
// source's own list (source.NextUpper), and for shared sources the
// episode after each of the latest finished episodes in Reeltinee's watch
// state (see episodeAfter). A source that fails is only left out.
func (s *Service) upNextRow(ctx context.Context, a *access) ([]HomeItem, error) {
	var out []source.NextUp
	var from []visible
	for _, v := range a.sortedSources() {
		nu, ok := v.src.(source.NextUpper)
		if _, tracked := tracksProgress(v); !ok || !tracked || v.account == "" {
			continue
		}
		nctx, cancel := context.WithTimeout(ctx, homeSourceTimeout)
		list, err := nu.NextUp(nctx, v.viewer(a.userID), homeRow)
		cancel()
		if err != nil {
			s.log.Warn("home: up next unavailable", "source", v.id, "err", redactText(err.Error()))
			continue
		}
		for _, n := range list {
			out = append(out, n)
			from = append(from, v)
		}
	}
	shared, sharedFrom, err := s.sharedUpNext(ctx, a)
	if err != nil {
		return nil, err
	}
	out, from = append(out, shared...), append(from, sharedFrom...)
	idx := make([]int, len(out))
	for i := range idx {
		idx[i] = i
	}
	slices.SortStableFunc(idx, func(x, y int) int {
		ax, ay := out[x].Aired, out[y].Aired
		if ax.IsZero() != ay.IsZero() {
			if ax.IsZero() {
				return 1
			}
			return -1
		}
		return ay.Compare(ax)
	})
	items := []HomeItem{}
	seen := map[string]bool{}
	for _, i := range idx {
		n, v := out[i], from[i]
		if n.Item.ID == "" || len(items) == homeRow {
			continue
		}
		if a.restricted() && !(s.kidsAllows(ctx, a, v, source.Ref{Source: v.id, Item: n.Item.ID}) &&
			s.kidsAllows(ctx, a, v, source.Ref{Source: v.id, Item: firstNonEmpty(n.SeriesID, n.Item.ID)})) {
			// The episode as well as its series: it may be rated above it.
			continue
		}
		it := HomeItem{Item: s.itemJSON(v, n.Item)}
		if n.SeriesTitle != "" {
			it.SeriesTitle = n.SeriesTitle
		}
		if n.Season != 0 {
			it.Season = n.Season
		}
		if n.SeriesID != "" {
			it.Series = source.Ref{Source: v.id, Item: n.SeriesID}.String()
		}
		key := it.Ref
		if it.Series != "" {
			key = it.Series
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, it)
	}
	return items, nil
}

// sharedUpNext is up_next from Reeltinee's watch state: the episode after each
// of the viewer's latest finished episodes on a shared source, once per
// series (its latest), unless they have started or finished that one too.
func (s *Service) sharedUpNext(ctx context.Context, a *access) ([]source.NextUp, []visible, error) {
	es, err := s.watch.Recent(ctx, a.profileID, historyAsk)
	if err != nil {
		return nil, nil, err
	}
	type seed struct {
		v    visible
		item string
	}
	var seeds []seed
	for _, e := range es {
		v, ok := a.sources[e.Ref.Source]
		if !ok || !e.Position.Played {
			continue
		}
		if _, atSource := tracksProgress(v); atSource {
			continue
		}
		_, det := v.src.(source.Detailer)
		_, sr := v.src.(source.SeriesReader)
		if !det || !sr {
			continue
		}
		seeds = append(seeds, seed{v, e.Ref.Item})
		if len(seeds) == upNextSeeds {
			break
		}
	}
	nexts := make([]source.NextUp, len(seeds))
	found := make([]bool, len(seeds))
	var wg sync.WaitGroup
	for i, sd := range seeds {
		wg.Go(func() {
			nctx, cancel := context.WithTimeout(ctx, homeSourceTimeout)
			defer cancel()
			n, ok, err := s.episodeAfter(nctx, a, sd.v, sd.item)
			if err != nil {
				if !errors.Is(err, source.ErrNotFound) && ctx.Err() == nil {
					s.log.Warn("home: up next unavailable", "source", sd.v.id, "err", redactText(err.Error()))
				}
				return
			}
			nexts[i], found[i] = n, ok
		})
	}
	wg.Wait()
	var out []source.NextUp
	var from []visible
	series := map[string]bool{}
	for i, sd := range seeds {
		n := nexts[i]
		if !found[i] || n.Item.ID == "" {
			continue
		}
		key := sd.v.id + "\x00" + n.SeriesID
		if series[key] {
			continue
		}
		series[key] = true
		ref := source.Ref{Source: sd.v.id, Item: n.Item.ID}
		p, err := s.watch.Get(ctx, a.profileID, ref)
		if err != nil {
			return nil, nil, err
		}
		if p.Played || p.At > 0 {
			continue
		}
		if it, ok, err := s.resolve(ctx, a, source.Ref{Source: sd.v.id, Item: n.SeriesID}); err != nil {
			return nil, nil, err
		} else if ok {
			n.SeriesTitle = it.Title
		}
		out = append(out, n)
		from = append(from, sd.v)
	}
	return out, from, nil
}

// pickTheme is one of todays_pick's themes: the films it lists are those
// of the caller's owned sources that List finds with opts, less what they
// have started or finished (and, for a hidden gem, what anyone here has),
// and, but for hidden gems, the streamed ones it admits.
type pickTheme struct {
	id, title string
	opts      catalog.ListOptions
	anyone    bool
}

// admits reports whether a streamed film fits the theme as List would
// judge an owned one: its year in the range, every one of the genres
// (see source.SameGenre) and at least the rating.
func (th pickTheme) admits(it source.Item) bool {
	o := th.opts
	if (o.YearFrom > 0 && it.Year < o.YearFrom) || (o.YearTo > 0 && (it.Year == 0 || it.Year > o.YearTo)) || it.Rating < o.MinRating {
		return false
	}
	for _, g := range o.Genres {
		if !slices.ContainsFunc(it.Genres, func(x string) bool { return source.SameGenre(x, g) }) {
			return false
		}
	}
	return true
}

// genreBlends are todays_pick's genre pairs, by the genre names TMDb
// gives (which Jellyfin, Emby and Plex use).
var genreBlends = []struct{ a, b, title string }{
	{"Science Fiction", "Thriller", "Sci-fi thrillers"},
	{"Comedy", "Romance", "Romantic comedies"},
	{"Action", "Comedy", "Action comedies"},
	{"Crime", "Drama", "Crime dramas"},
	{"Horror", "Comedy", "Horror comedies"},
	{"Animation", "Family", "Animated family films"},
	{"Science Fiction", "Adventure", "Sci-fi adventures"},
	{"Mystery", "Thriller", "Mystery thrillers"},
	{"War", "Drama", "War dramas"},
	{"Fantasy", "Adventure", "Fantasy adventures"},
}

// pickThemes are todays_pick's themes in the order they rotate through:
// hidden gems, then a decade's classics and a genre blend in turn.
func pickThemes() []pickTheme {
	out := []pickTheme{{id: "hidden_gems", title: "Hidden gems", opts: catalog.ListOptions{MinRating: gemRating}, anyone: true}}
	decades := []int{1970, 1980, 1990, 2000, 2010}
	for i := 0; i < max(len(decades), len(genreBlends)); i++ {
		if i < len(decades) {
			d := decades[i]
			label := strconv.Itoa(d%100) + "s"
			if d >= 2000 {
				label = strconv.Itoa(d) + "s"
			}
			out = append(out, pickTheme{id: "classic_" + strconv.Itoa(d), title: "A " + label + " classic",
				opts: catalog.ListOptions{YearFrom: d, YearTo: d + 9, MinRating: classicRating}})
		}
		if i < len(genreBlends) {
			g := genreBlends[i]
			out = append(out, pickTheme{id: "blend_" + strconv.Itoa(i), title: g.title,
				opts: catalog.ListOptions{Genres: []string{g.a, g.b}, MinRating: blendRating}})
		}
	}
	return out
}

// themeOrder is the order themes are tried on day: a different first
// theme each day, the next one along each following day.
func themeOrder(n int, day time.Time) []int {
	y, m, d := day.Date()
	days := int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
	out := make([]int, n)
	for i := range out {
		out[i] = ((days+i)%n + n) % n
	}
	return out
}

// pickRand is the shuffle for theme on day: the same all day, another
// the next.
func pickRand(day time.Time, theme string) *rand.Rand {
	y, m, d := day.Date()
	h := fnv.New64a()
	h.Write([]byte(theme))
	return rand.New(rand.NewPCG(uint64(y*10000+int(m)*100+d), h.Sum64()))
}

// todaysPick is Home's todays_pick row: today's theme (see themeOrder),
// the first with at least pickMin films the caller hasn't started or
// finished, up to pickMax of them; ok is false when no theme has enough.
//
// A theme's films are the best rated pickPool it finds among those the
// caller owns, shuffled for the day (see pickRand), and, but for hidden
// gems, those the streaming sources offer for it (source.Discoverer:
// AIOStreams's catalogs; see pickStreamed), shuffled too. The row
// alternates the two, owned first, so owned films are at least half of it
// while there are enough. Owned are the caller's media libraries
// (source.IsLibrary); a caller with none is picked for from everything
// the index lists.
//
// The Discoverers are asked for at most pickAsks themes, all within
// shelfTimeout: one that fails or is slow leaves the row to the owned
// films (with a warning), as if it weren't there.
func (s *Service) todaysPick(ctx context.Context, a *access) (HomeRow, bool, error) {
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
		return HomeRow{}, false, err
	}
	var ds []visible
	for _, v := range a.sortedSources() {
		if _, ok := v.src.(source.Discoverer); ok {
			ds = append(ds, v)
		}
	}
	dctx, cancel := context.WithTimeout(ctx, shelfTimeout)
	defer cancel()
	asks, failed := 0, map[string]bool{}
	var everyone []source.Ref
	day := today()
	themes := pickThemes()
	for _, i := range themeOrder(len(themes), day) {
		th := themes[i]
		o := th.opts
		o.Access, o.Sort, o.Limit, o.Exclude = acc, catalog.SortRating, pickPool, mine
		o.Remote = &notRemote // the owned half is the household's own files
		if th.anyone {
			if everyone == nil {
				if everyone, err = s.watch.Watched(ctx, "", true, maxWatched); err != nil {
					return HomeRow{}, false, err
				}
			}
			o.Exclude = slices.Concat(mine, everyone)
		}
		p, err := s.cat.List(ctx, source.KindMovie, o)
		if err != nil {
			return HomeRow{}, false, err
		}
		owned := s.entriesJSON(a, p.Items)
		r := pickRand(day, th.id)
		r.Shuffle(len(owned), func(i, j int) { owned[i], owned[j] = owned[j], owned[i] })
		var streamed []Item
		if !th.anyone && len(ds) > len(failed) && asks < pickAsks && dctx.Err() == nil {
			asks++
			q := source.Discovery{Kind: source.KindMovie}
			if len(o.Genres) > 0 {
				q.Genre = o.Genres[0]
			}
			if o.YearFrom > 0 && o.YearTo >= o.YearFrom {
				q.Year = o.YearFrom + r.IntN(o.YearTo-o.YearFrom+1)
			}
			if streamed, err = s.pickStreamed(ctx, dctx, a, ds, failed, th, q, mine, owned); err != nil {
				return HomeRow{}, false, err
			}
			r.Shuffle(len(streamed), func(i, j int) { streamed[i], streamed[j] = streamed[j], streamed[i] })
		}
		if len(owned)+len(streamed) < pickMin {
			continue
		}
		return HomeRow{ID: "todays_pick", Title: th.title, Items: homeItems(alternate(owned, streamed, pickMax))}, true, nil
	}
	return HomeRow{}, false, nil
}

// pickStreamed are the films the Discoverers ds offer for th, asked for q
// at once within dctx: those th admits, each swapped for the index's copy
// of it if the caller can see one (as shelfItems does), less what the
// caller has started or finished (mine), what owned lists, repeats and
// what is yet to come out (source.Unreleased; see comingSoonRow). A
// source that fails is left out with a warning and put in failed, not to
// be asked again.
func (s *Service) pickStreamed(ctx, dctx context.Context, a *access, ds []visible, failed map[string]bool, th pickTheme,
	q source.Discovery, mine []source.Ref, owned []Item) ([]Item, error) {
	lists := make([][]source.Item, len(ds))
	errs := make([]error, len(ds))
	var wg sync.WaitGroup
	for i, v := range ds {
		if failed[v.id] {
			continue
		}
		wg.Go(func() {
			lists[i], errs[i] = v.src.(source.Discoverer).Discover(dctx, v.viewer(a.userID), q, pickPool)
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			s.log.Warn("home: today's pick streams unavailable", "source", ds[i].id, "err", redactText(err.Error()))
			failed[ds[i].id] = true
		}
	}
	seen := map[string]bool{}
	for _, r := range mine {
		seen[r.String()] = true
	}
	// A title is known by its ref and by each of its provider IDs.
	mark := func(ref string, ids source.ProviderIDs) {
		seen[ref] = true
		for k, id := range ids {
			seen[k+":"+id] = true
		}
	}
	known := func(ids source.ProviderIDs) bool {
		for k, id := range ids {
			if seen[k+":"+id] {
				return true
			}
		}
		return false
	}
	for _, it := range owned {
		mark(it.Ref, it.ProviderIDs)
	}
	var out []Item
	now := time.Now()
	for i, l := range lists {
		v := ds[i]
		for _, it := range l {
			if it.ID == "" || it.Kind != source.KindMovie || source.Unreleased(it, now) || !th.admits(it) || known(it.ProviderIDs) {
				continue
			}
			var item Item
			e, err := s.cat.Copy(ctx, a.catalog, it.Kind, it.ProviderIDs)
			switch {
			case err == nil:
				var ok bool
				if item, ok = s.entryJSON(a, e); !ok || slices.ContainsFunc(e.AlsoIn, func(k catalog.ItemKey) bool { return seen[k.Ref().String()] }) {
					continue
				}
			case errors.Is(err, catalog.ErrNotFound):
				if !s.kidsAllowsSource(ctx, a, v, it) {
					continue
				}
				item = s.itemJSON(v, it)
			default:
				return nil, err
			}
			if seen[item.Ref] || known(item.ProviderIDs) {
				continue
			}
			mark(item.Ref, item.ProviderIDs)
			mark(source.Ref{Source: v.id, Item: it.ID}.String(), it.ProviderIDs)
			out = append(out, item)
		}
	}
	return out, nil
}

// alternate is a's and b's items in turn, a's first, then the rest of
// whichever is longer, up to n.
func alternate(a, b []Item, n int) []Item {
	out := make([]Item, 0, min(n, len(a)+len(b)))
	for i := 0; len(out) < n && (i < len(a) || i < len(b)); i++ {
		if i < len(a) {
			out = append(out, a[i])
		}
		if i < len(b) && len(out) < n {
			out = append(out, b[i])
		}
	}
	return out
}
