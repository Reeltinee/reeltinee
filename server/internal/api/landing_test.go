package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Test-only adapters for the Library landing and Home's discovery rows:
// "fakecoll" is a per-user library with progress at the source that keeps
// collections, a watched list and a Next Up list (Jellyfin, say), from
// fakeColls, fakeWatched and fakeNextUp by source name and account;
// "fakesharedlib" is a shared media library (Plex, say), whose watch
// state Reeltinee keeps; "fakediscover" is a shared source that indexes
// nothing but offers fakeDiscover's titles to Home (AIOStreams, say),
// failing with fakeDiscoverErr, and records what it's asked in
// fakeDiscoverQ.
func init() {
	source.Register("fakecoll", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakecoll", source.PerUser, source.Progress)
		if err != nil {
			return nil, err
		}
		return &fakeColl{s.(*fake)}, nil
	})
	source.Register("fakediscover", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakediscover", source.Shared)
		if err != nil {
			return nil, err
		}
		return &fakeDisc{s.(*fake)}, nil
	})
	source.Register("fakesharedlib", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakesharedlib", source.Shared)
		if err != nil {
			return nil, err
		}
		return &fakeSharedLib{s.(*fake)}, nil
	})
}

var (
	fakeColls    = map[string][]source.Collection{}
	fakeCollsN   = map[string]int{}
	fakeWatched  = map[string][]string{}
	fakeWatchedN = map[string]int{}
	fakeNextUp   = map[string][]source.NextUp{}

	fakeDiscover    = map[string][]source.Item{}
	fakeDiscoverErr = map[string]error{}
	fakeDiscoverQ   = map[string][]source.Discovery{}
)

type fakeDisc struct{ *fake }

func (f *fakeDisc) Discover(_ context.Context, _ source.Viewer, q source.Discovery, limit int) ([]source.Item, error) {
	fakeMu.Lock()
	defer fakeMu.Unlock()
	fakeDiscoverQ[f.name] = append(fakeDiscoverQ[f.name], q)
	if err := fakeDiscoverErr[f.name]; err != nil {
		return nil, err
	}
	l := fakeDiscover[f.name]
	return slices.Clone(l[:min(limit, len(l))]), nil
}

// Detail describes what Discover offers.
func (f *fakeDisc) Detail(ctx context.Context, v source.Viewer, itemID string) (source.Detail, error) {
	fakeMu.Lock()
	l := fakeDiscover[f.name]
	fakeMu.Unlock()
	if i := slices.IndexFunc(l, func(it source.Item) bool { return it.ID == itemID }); i >= 0 {
		return source.Detail{Item: l[i]}, nil
	}
	return f.fake.Detail(ctx, v, itemID)
}

type fakeColl struct{ *fake }

func (f *fakeColl) Progress(context.Context, source.Viewer, string) (source.Position, error) {
	return source.Position{}, nil
}

func (f *fakeColl) ReportProgress(context.Context, source.Viewer, string, source.Position) error {
	return nil
}

func (f *fakeColl) Collections(_ context.Context, v source.Viewer) ([]source.Collection, error) {
	fakeMu.Lock()
	defer fakeMu.Unlock()
	fakeCollsN[f.name]++
	return slices.Clone(fakeColls[f.name+"/"+v.Account]), nil
}

func (f *fakeColl) WatchedItems(_ context.Context, v source.Viewer) ([]string, error) {
	fakeMu.Lock()
	defer fakeMu.Unlock()
	fakeWatchedN[f.name]++
	return slices.Clone(fakeWatched[f.name+"/"+v.Account]), nil
}

func (f *fakeColl) NextUp(_ context.Context, v source.Viewer, limit int) ([]source.NextUp, error) {
	fakeMu.Lock()
	defer fakeMu.Unlock()
	l := fakeNextUp[f.name+"/"+v.Account]
	return slices.Clone(l[:min(limit, len(l))]), nil
}

type fakeSharedLib struct{ *fake }

func (f *fakeSharedLib) Library() bool { return true }

func rated(it source.Item, rating float64, image string) source.Item {
	it.Rating, it.Image = rating, image
	return it
}

// landingEnv is ann's library (fakecoll, account acc-ann) and an IPTV
// source; bob sees the IPTV source only.
type landingEnv struct {
	*env
	root, ann, annID, bob string
	lib, iptv             string
}

func newLandingEnv(t *testing.T) *landingEnv {
	t.Helper()
	e := &landingEnv{env: newEnv(t)}
	_, e.root = e.user("root", true)
	e.annID, e.ann = e.user("ann", false)
	_, e.bob = e.user("bob", false)
	setCatalog("landlib", "acc-ann", source.Catalog{Items: []source.Item{
		rated(film("heat", "Heat", 1995, "949", "Crime", "Drama"), 8.3, "http://192.0.2.1/heat.jpg"),
		rated(film("ronin", "Ronin", 1998, "", "Crime", "Thriller"), 7.2, "http://192.0.2.1/ronin.jpg"),
		film("up", "Up", 2009, "", "Animation"),
		rated(film("metropolis", "Metropolis", 1927, "", "Science Fiction", "Drama"), 8.1, "http://192.0.2.1/metropolis.jpg"),
		{ID: "wire", Kind: source.KindSeries, Title: "The Wire", Year: 2002, Rating: 9.3, Genres: []string{"Crime", "Drama"}},
	}})
	setCatalog("landiptv", "", source.Catalog{Items: []source.Item{
		// The library's Heat again: hidden behind it.
		rated(film("i-heat", "Heat", 1995, "949", "Crime"), 9.9, "http://192.0.2.2/iheat.jpg"),
		// Better rated than Heat, but not owned.
		rated(film("i-thief", "Thief", 1981, "", "Crime"), 9.0, "http://192.0.2.2/thief.jpg"),
		film("i-nothing", "Nothing", 0, "", "Crime"),
		// A series, and its season and episodes as Detail describes
		// them (the index keeps only the series).
		{ID: "lost", Kind: source.KindSeries, Title: "Lost"},
		{ID: "lost/s1", Kind: source.KindSeason, Title: "Season 1", Number: 1, ParentID: "lost"},
		{ID: "lost/s1/e1", Kind: source.KindEpisode, Title: "Pilot", Number: 1, ParentID: "lost/s1"},
	}})
	e.lib = e.source(e.root, "fakecoll", "landlib", map[string]any{"url": "http://192.0.2.1"})
	e.iptv = e.source(e.root, "fake", "landiptv", map[string]any{"url": "http://192.0.2.2"})
	expect(t, e.do("PUT", "/api/v1/admin/sources/"+e.lib+"/accounts/"+e.annID, e.root, map[string]any{"account_id": "acc-ann"}), http.StatusOK, "")
	e.index()
	fakeMu.Lock()
	fakeColls["landlib/acc-ann"] = []source.Collection{
		{ID: "wirebox", Title: "Wire box", Items: []source.Item{{ID: "wire", Kind: source.KindSeries, Title: "The Wire"}}},
		{ID: "heatset", Title: "Heat Collection", Image: "http://192.0.2.1/set.jpg", Backdrop: "http://192.0.2.1/setwide.jpg",
			Overview: "Two films about a heist crew.", Items: []source.Item{
				rated(film("heat", "Heat", 1995, "949"), 0, "http://192.0.2.1/heat.jpg"),
				{ID: "heat2", Kind: source.KindMovie, Title: "Heat 2", Remote: true, Image: "http://192.0.2.1/heat2.jpg"},
			}},
	}
	fakeMu.Unlock()
	t.Cleanup(func() {
		fakeMu.Lock()
		defer fakeMu.Unlock()
		clear(fakeColls)
		clear(fakeCollsN)
		clear(fakeWatched)
		clear(fakeWatchedN)
		clear(fakeNextUp)
	})
	return e
}

func (e *landingEnv) landing(tok, query string) Landing {
	e.t.Helper()
	w := e.do("GET", "/api/v1/library/landing"+query, tok, nil)
	expect(e.t, w, http.StatusOK, "")
	return decode[Landing](e.t, w)
}

// imageOf is the raw image URL behind a proxied image path.
func (e *landingEnv) imageOf(p string) string {
	e.t.Helper()
	_, raw, ok := e.svc.img.open(strings.TrimPrefix(p, "/api/v1/images/"))
	if !ok {
		e.t.Fatalf("image path %q", p)
	}
	return raw
}

func TestLibraryLanding(t *testing.T) {
	e := newLandingEnv(t)
	ref := func(src, item string) string { return source.Ref{Source: src, Item: item}.String() }
	expect(t, e.do("PUT", "/api/v1/items/"+ref(e.iptv, "i-thief")+"/favorite", e.ann, nil), http.StatusNoContent, "")
	expect(t, e.do("PUT", "/api/v1/items/"+ref(e.lib, "wire")+"/favorite", e.ann, nil), http.StatusNoContent, "")

	l := e.landing(e.ann, "?kind=movie")
	type gc struct {
		name string
		n    int
	}
	var got []gc
	for _, g := range l.Genres {
		got = append(got, gc{g.Name, g.Count})
	}
	// Heat once (the IPTV copy is the same film); every genre, most
	// common first.
	want := []gc{{"Crime", 4}, {"Drama", 2}, {"Animation", 1}, {"Science Fiction", 1}, {"Thriller", 1}}
	if !slices.Equal(got, want) {
		t.Errorf("genres %v, want %v", got, want)
	}
	// Crime's artwork is the best-rated owned film's (Heat), not the
	// better-rated IPTV Thief's nor the hidden IPTV Heat's.
	if g := l.Genres[0]; e.imageOf(g.Image) != "http://192.0.2.1/heat.jpg" {
		t.Errorf("crime artwork %q", e.imageOf(g.Image))
	}
	// Drama's best is Heat too, already Crime's: its next, Metropolis,
	// stands for it. Science Fiction has only Metropolis, so repeats it.
	if g := l.Genres[1]; e.imageOf(g.Image) != "http://192.0.2.1/metropolis.jpg" {
		t.Errorf("drama artwork %q", e.imageOf(g.Image))
	}
	if g := l.Genres[3]; e.imageOf(g.Image) != "http://192.0.2.1/metropolis.jpg" {
		t.Errorf("science fiction artwork %q", e.imageOf(g.Image))
	}
	if g := l.Genres[2]; g.Name != "Animation" || g.Image != "" {
		t.Errorf("animation has no artwork to show: %+v", g)
	}
	// Decades newest first, Older last; Nothing has no year.
	wantDecades := []LandingDecade{{2000, "2000s", 1}, {1990, "1990s", 2}, {1980, "1980s", 1}, {0, "Older", 1}}
	if !slices.Equal(l.Decades, wantDecades) {
		t.Errorf("decades %+v", l.Decades)
	}
	if len(l.Collections) != 1 {
		t.Fatalf("film collections %+v", l.Collections)
	}
	c := l.Collections[0]
	if c.Name != "Heat Collection" || c.Count != 2 || c.OwnedCount != 1 || len(c.Images) != 2 || c.Ref != ref(e.lib, "heatset") ||
		e.imageOf(c.Image) != "http://192.0.2.1/set.jpg" || e.imageOf(c.Images[1]) != "http://192.0.2.1/heat2.jpg" {
		t.Errorf("collection %+v", c)
	}
	if l.FavoritesCount != 1 {
		t.Errorf("film favorites %d", l.FavoritesCount)
	}

	// Both kinds: counts add up, and collections are by name.
	both := e.landing(e.ann, "")
	if both.Genres[0].Name != "Crime" || both.Genres[0].Count != 5 || both.Genres[1].Count != 3 {
		t.Errorf("both genres %+v", both.Genres)
	}
	if both.Decades[0] != (LandingDecade{2000, "2000s", 2}) {
		t.Errorf("both decades %+v", both.Decades)
	}
	if len(both.Collections) != 2 || both.Collections[0].Name != "Heat Collection" || both.Collections[1].Name != "Wire box" {
		t.Errorf("both collections %+v", both.Collections)
	}
	if both.FavoritesCount != 2 {
		t.Errorf("favorites %d", both.FavoritesCount)
	}
	series := e.landing(e.ann, "?kind=series")
	if len(series.Collections) != 1 || series.Collections[0].Name != "Wire box" || len(series.Collections[0].Images) != 0 {
		t.Errorf("series collections %+v", series.Collections)
	}
	// The collections were listed once and kept.
	fakeMu.Lock()
	n := fakeCollsN["landlib"]
	fakeMu.Unlock()
	if n != 1 {
		t.Errorf("collections listed %d times", n)
	}

	// Bob sees no library: IPTV's films, IPTV's Heat's artwork, no
	// collections.
	bob := e.landing(e.bob, "?kind=movie")
	if bob.Genres[0].Name != "Crime" || bob.Genres[0].Count != 3 || e.imageOf(bob.Genres[0].Image) != "http://192.0.2.2/iheat.jpg" {
		t.Errorf("bob genres %+v", bob.Genres)
	}
	if bob.Collections == nil || len(bob.Collections) != 0 || bob.FavoritesCount != 0 {
		t.Errorf("bob %+v", bob)
	}
	expect(t, e.do("GET", "/api/v1/library/landing?kind=channel", e.ann, nil), http.StatusBadRequest, "bad_request")
	expect(t, e.do("GET", "/api/v1/library/landing", "", nil), http.StatusUnauthorized, "")
}

func TestCollectionDetail(t *testing.T) {
	e := newLandingEnv(t)
	w := e.do("GET", "/api/v1/collections/"+source.Ref{Source: e.lib, Item: "heatset"}.String(), e.ann, nil)
	expect(t, w, http.StatusOK, "")
	d := decode[CollectionDetail](t, w)
	if d.Name != "Heat Collection" || d.Count != 2 || d.OwnedCount != 1 || len(d.Items) != 2 {
		t.Fatalf("collection %+v", d)
	}
	// The hero band's artwork and description.
	if e.imageOf(d.Backdrop) != "http://192.0.2.1/setwide.jpg" || d.Overview != "Two films about a heist crew." {
		t.Errorf("hero %q %q", d.Backdrop, d.Overview)
	}
	// Heat as the index lists it, with its IPTV copy; Heat 2 as the
	// source gives it.
	if h := d.Items[0]; h.Title != "Heat" || h.Year != 1995 || len(h.AlsoIn) != 1 || h.AlsoIn[0].Source.ID != e.iptv {
		t.Errorf("heat %+v", h)
	}
	if h := d.Items[1]; h.Title != "Heat 2" || h.Ref != (source.Ref{Source: e.lib, Item: "heat2"}).String() {
		t.Errorf("heat 2 %+v", h)
	}
	for _, path := range []string{
		"/api/v1/collections/" + source.Ref{Source: e.lib, Item: "nope"}.String(),
		"/api/v1/collections/" + source.Ref{Source: e.iptv, Item: "heatset"}.String(),
		"/api/v1/collections/garbage",
	} {
		expect(t, e.do("GET", path, e.ann, nil), http.StatusNotFound, "not_found")
	}
	// Bob has no account on the library.
	expect(t, e.do("GET", "/api/v1/collections/"+source.Ref{Source: e.lib, Item: "heatset"}.String(), e.bob, nil), http.StatusNotFound, "not_found")
}

// A backdrop borrowed from a title goes when the title does (a kids
// profile's cut); the collection's own stays.
func TestKeepVisibleBackdrop(t *testing.T) {
	items := []source.Item{{ID: "a"}, {ID: "b"}}
	own := source.Collection{Backdrop: "own", Items: items[:1]}
	if keepVisibleBackdrop(own).Backdrop != "own" {
		t.Error("own backdrop dropped")
	}
	borrowed := source.Collection{Backdrop: "b.jpg", BackdropItem: "b", Items: items}
	if keepVisibleBackdrop(borrowed).Backdrop != "b.jpg" {
		t.Error("visible title's backdrop dropped")
	}
	borrowed.Items = items[:1]
	if c := keepVisibleBackdrop(borrowed); c.Backdrop != "" || c.BackdropItem != "" {
		t.Errorf("hidden title's backdrop kept: %+v", c)
	}
}

func TestListDecadeAndUnwatched(t *testing.T) {
	e := newLandingEnv(t)
	list := func(q string) []string {
		t.Helper()
		w := e.do("GET", "/api/v1/movies?"+q, e.ann, nil)
		expect(t, w, http.StatusOK, "")
		return titles(decode[Page](t, w).Items)
	}
	if got := list("decade=1990"); !slices.Equal(got, []string{"Heat", "Ronin"}) {
		t.Errorf("1990s %v", got)
	}
	for _, q := range []string{"decade=older", "decade=0"} {
		if got := list(q); !slices.Equal(got, []string{"Metropolis"}) {
			t.Errorf("%s: %v", q, got)
		}
	}
	if got := list("decade=1990&genre=Thriller"); !slices.Equal(got, []string{"Ronin"}) {
		t.Errorf("1990s thrillers %v", got)
	}
	for _, q := range []string{"decade=1995", "decade=199", "decade=x", "unwatched=yes"} {
		expect(t, e.do("GET", "/api/v1/movies?"+q, e.ann, nil), http.StatusBadRequest, "bad_request")
	}

	// Ann finished Ronin at the library and the IPTV copy of Heat, which
	// is the same film as the library's; Thief she is partway through.
	fakeMu.Lock()
	fakeWatched["landlib/acc-ann"] = []string{"ronin"}
	fakeMu.Unlock()
	expect(t, e.do("PUT", "/api/v1/items/"+source.Ref{Source: e.iptv, Item: "i-heat"}.String()+"/played", e.ann, nil), http.StatusNoContent, "")
	e.svc.watch.Put(context.Background(), e.annID, source.Ref{Source: e.iptv, Item: "i-thief"}, source.Position{At: time.Minute, Duration: time.Hour})
	if got := list("unwatched=true"); !slices.Equal(got, []string{"Metropolis", "Nothing", "Thief", "Up"}) {
		t.Errorf("unwatched %v", got)
	}
	if got := list("unwatched=true&decade=1990"); len(got) != 0 {
		t.Errorf("unwatched 1990s %v", got)
	}
	if got := list("unwatched=false"); len(got) != 6 {
		t.Errorf("unwatched=false %v", got)
	}
	// The library's list is kept, until ann marks something there.
	list("unwatched=true")
	fakeMu.Lock()
	fakeWatched["landlib/acc-ann"] = []string{"ronin", "up"}
	n := fakeWatchedN["landlib"]
	fakeMu.Unlock()
	if n != 1 {
		t.Errorf("watched list asked %d times", n)
	}
	expect(t, e.do("PUT", "/api/v1/items/"+source.Ref{Source: e.lib, Item: "up"}.String()+"/played", e.ann, nil), http.StatusNoContent, "")
	if got := list("unwatched=true"); !slices.Equal(got, []string{"Metropolis", "Nothing", "Thief"}) {
		t.Errorf("unwatched after marking Up %v", got)
	}
	// Paging still works with the filters.
	w := e.do("GET", "/api/v1/movies?unwatched=true&limit=2", e.ann, nil)
	p := decode[Page](t, w)
	if len(p.Items) != 2 || p.Next == "" {
		t.Fatalf("page 1 %+v", p)
	}
	if got := list("unwatched=true&limit=2&cursor=" + p.Next); !slices.Equal(got, []string{"Thief"}) {
		t.Errorf("page 2 %v", got)
	}
}

func TestUpNext(t *testing.T) {
	e := newLandingEnv(t)
	day := func(m time.Month) time.Time { return time.Date(2026, m, 1, 0, 0, 0, 0, time.UTC) }
	ep := func(id, title string) source.Item {
		return source.Item{ID: id, Kind: source.KindEpisode, Title: title, Number: 2, ParentID: "season"}
	}
	fakeMu.Lock()
	fakeNextUp["landlib/acc-ann"] = []source.NextUp{
		{Item: ep("w-e2", "The Detail"), SeriesID: "wire", SeriesTitle: "The Wire", Season: 1, Aired: day(1)},
		{Item: ep("x-e2", "Newer"), SeriesID: "x", SeriesTitle: "X", Season: 3, Aired: day(3)},
		{Item: ep("y-e2", "Undated"), SeriesID: "y", SeriesTitle: "Y", Season: 1},
	}
	fakeMu.Unlock()
	upNext := func() []HomeItem {
		t.Helper()
		for _, r := range decode[Home](t, e.do("GET", "/api/v1/home", e.ann, nil)).Rows {
			if r.ID == "up_next" {
				return r.Items
			}
		}
		t.Fatal("no up_next row")
		return nil
	}
	if got := upNext(); len(got) != 3 || got[0].Title != "Newer" || got[1].Title != "The Detail" || got[2].Title != "Undated" {
		t.Fatalf("up next %+v", got)
	}
	// Ann finished Lost's pilot on IPTV: its next episode follows, with
	// its series, the undated last.
	lost := func(item string) string { return source.Ref{Source: e.iptv, Item: item}.String() }
	expect(t, e.do("PUT", "/api/v1/items/"+lost("lost/s1/e1")+"/played", e.ann, nil), http.StatusNoContent, "")
	got := upNext()
	if len(got) != 4 {
		t.Fatalf("up next %+v", got)
	}
	if n := got[3]; n.Ref != lost("lost/s1/e2") || n.Title != "Second" || n.SeriesTitle != "Lost" || n.Series != lost("lost") || n.Owned {
		t.Errorf("lost %+v", n)
	}
	if w := got[1]; w.Series != (source.Ref{Source: e.lib, Item: "wire"}).String() || w.SeriesTitle != "The Wire" || w.Season != 1 || !w.Owned {
		t.Errorf("wire %+v", w)
	}
	// Started the next one: it's in continue watching instead. Finished
	// it, and Lost has no more.
	e.svc.watch.Put(context.Background(), e.annID, source.Ref{Source: e.iptv, Item: "lost/s1/e2"}, source.Position{At: time.Minute, Duration: time.Hour})
	if got := upNext(); len(got) != 3 {
		t.Errorf("up next with the next episode started %+v", got)
	}
	expect(t, e.do("PUT", "/api/v1/items/"+lost("lost/s1/e2")+"/played", e.ann, nil), http.StatusNoContent, "")
	if got := upNext(); len(got) != 3 {
		t.Errorf("up next with Lost finished %+v", got)
	}
	// Bob has watched nothing.
	for _, r := range decode[Home](t, e.do("GET", "/api/v1/home", e.bob, nil)).Rows {
		if r.ID == "up_next" && len(r.Items) != 0 {
			t.Errorf("bob's up next %+v", r.Items)
		}
	}
}

func TestThemeOrder(t *testing.T) {
	d := time.Date(2026, 11, 17, 23, 59, 0, 0, time.UTC)
	a, b := themeOrder(16, d), themeOrder(16, d.Add(-23*time.Hour))
	if !slices.Equal(a, b) {
		t.Errorf("same day, different order: %v %v", a, b)
	}
	next := themeOrder(16, d.Add(time.Hour))
	if next[0] != (a[0]+1)%16 || len(next) != 16 {
		t.Errorf("next day %v after %v", next, a)
	}
	seen := map[int]bool{}
	for _, i := range a {
		seen[i] = true
	}
	if len(seen) != 16 {
		t.Errorf("not every theme: %v", a)
	}
	themes := pickThemes()
	if len(themes) != 16 || themes[0].title != "Hidden gems" || themes[1].title != "A 70s classic" || themes[2].title != "Sci-fi thrillers" ||
		themes[9].title != "A 2010s classic" {
		var ts []string
		for _, th := range themes {
			ts = append(ts, th.title)
		}
		t.Errorf("themes %q", ts)
	}
}

// pickEnv is a shared media library and an IPTV source everyone sees.
type pickEnv struct {
	*env
	root, ann, annID, bobID string
	lib, iptv               string
}

func newPickEnv(t *testing.T) *pickEnv {
	t.Helper()
	e := &pickEnv{env: newEnv(t)}
	_, e.root = e.user("root", true)
	root := e.root
	e.annID, e.ann = e.user("ann", false)
	e.bobID, _ = e.user("bob", false)
	var items []source.Item
	add := func(prefix string, n, year int, rating float64, genres ...string) {
		for i := range n {
			id := prefix + string(rune('1'+i))
			items = append(items, rated(film(id, id, year, "t"+id, genres...), rating, ""))
		}
	}
	add("gem", 6, 2015, 8.0, "Drama")                   // hidden gems, and 2010s classics
	add("classic", 7, 1994, 7.2, "Comedy")              // 90s classics
	add("mystery", 6, 2003, 6.6, "Mystery", "Thriller") // mystery thrillers
	add("lone", 1, 2003, 6.6, "Mystery")
	setCatalog("picklib", "", source.Catalog{Items: items})
	setCatalog("pickiptv", "", source.Catalog{Items: []source.Item{rated(film("i-gem", "IPTV gem", 2015, "", "Drama"), 9.5, "")}})
	e.lib = e.source(root, "fakesharedlib", "picklib", map[string]any{"url": "http://192.0.2.1"})
	e.iptv = e.source(root, "fake", "pickiptv", map[string]any{"url": "http://192.0.2.2"})
	e.index()
	return e
}

// dayFor is a day on which themeOrder tries theme i first.
func dayFor(t *testing.T, i int) time.Time {
	t.Helper()
	n := len(pickThemes())
	d := time.Date(2026, 11, 1, 12, 0, 0, 0, time.Local)
	for range n {
		if themeOrder(n, d)[0] == i {
			return d
		}
		d = d.AddDate(0, 0, 1)
	}
	t.Fatalf("no day for theme %d", i)
	return d
}

func (e *pickEnv) pick(tok string) (HomeRow, []string) {
	e.t.Helper()
	rows := decode[Home](e.t, e.do("GET", "/api/v1/home", tok, nil)).Rows
	ids := rowIDs(rows)
	i := slices.Index(ids, "todays_pick")
	if i < 0 {
		return HomeRow{}, ids
	}
	if ids[i+1] != "recently_added" {
		e.t.Errorf("todays_pick isn't before recently_added: %v", ids)
	}
	return rows[i], ids
}

func TestTodaysPick(t *testing.T) {
	e := newPickEnv(t)
	t.Cleanup(func() { today = time.Now })
	today = func() time.Time { return dayFor(t, 0) }

	row, _ := e.pick(e.ann)
	if row.Title != "Hidden gems" || len(row.Items) != 6 {
		t.Fatalf("pick %q %v", row.Title, titles(itemsOf(row)))
	}
	for _, it := range row.Items {
		// Owned films only: never the better-rated IPTV one.
		if !strings.HasPrefix(it.Title, "gem") || !it.Owned || it.Source.ID != e.lib {
			t.Errorf("hidden gem %+v", it)
		}
	}
	// The same pick all day.
	if again, _ := e.pick(e.ann); again.Title != row.Title || !slices.Equal(titles(itemsOf(again)), titles(itemsOf(row))) {
		t.Errorf("pick changed: %q", again.Title)
	}

	// Bob watched a gem: five left isn't enough, and the next themes
	// along with enough are the 90s classics.
	ref := func(item string) source.Ref { return source.Ref{Source: e.lib, Item: item} }
	e.svc.watch.Put(context.Background(), e.bobID, ref("gem1"), source.Position{Played: true})
	if row, _ := e.pick(e.ann); row.Title != "A 90s classic" || len(row.Items) != 7 {
		t.Fatalf("pick %q %v", row.Title, titles(itemsOf(row)))
	}
	// Ann has seen one (still six) and started another (five): on to
	// the 2010s classics, which bob's viewing doesn't affect.
	e.svc.watch.Put(context.Background(), e.annID, ref("classic1"), source.Position{Played: true})
	if row, _ := e.pick(e.ann); row.Title != "A 90s classic" || len(row.Items) != 6 || slices.Contains(titles(itemsOf(row)), "classic1") {
		t.Fatalf("pick %q %v", row.Title, titles(itemsOf(row)))
	}
	e.svc.watch.Put(context.Background(), e.annID, ref("classic2"), source.Position{At: time.Minute, Duration: time.Hour})
	if row, _ := e.pick(e.ann); row.Title != "A 2010s classic" || len(row.Items) != 6 {
		t.Fatalf("pick %q %v", row.Title, titles(itemsOf(row)))
	}

	// A genre blend: titles with both genres only.
	today = func() time.Time { return dayFor(t, 13) }
	row, _ = e.pick(e.ann)
	if row.Title != "Mystery thrillers" || len(row.Items) != 6 || slices.Contains(titles(itemsOf(row)), "lone1") {
		t.Fatalf("pick %q %v", row.Title, titles(itemsOf(row)))
	}

	// Nothing has enough: no row.
	for _, it := range items(e) {
		e.svc.watch.Put(context.Background(), e.annID, ref(it), source.Position{Played: true})
	}
	if row, ids := e.pick(e.ann); row.ID != "" || slices.Contains(ids, "todays_pick") {
		t.Errorf("pick with everything seen %+v", row)
	}
}

func itemsOf(r HomeRow) []Item {
	var out []Item
	for _, it := range r.Items {
		out = append(out, it.Item)
	}
	return out
}

func items(e *pickEnv) []string {
	fakeMu.Lock()
	defer fakeMu.Unlock()
	var out []string
	for _, it := range fakeData["picklib"][""].Items {
		out = append(out, it.ID)
	}
	return out
}

func TestHomeOwned(t *testing.T) {
	e := newPickEnv(t)
	for _, r := range decode[Home](t, e.do("GET", "/api/v1/home", e.ann, nil)).Rows {
		if r.ID != "recently_added" {
			continue
		}
		if len(r.Items) == 0 {
			t.Fatal("nothing recently added")
		}
		for _, it := range r.Items {
			if want := it.Source.ID == e.lib; it.Owned != want {
				t.Errorf("%s owned %v", it.Title, it.Owned)
			}
		}
	}
}

// addDiscover adds a streaming source offering items to pickEnv, and
// clears what it is asked when the test ends.
func (e *pickEnv) addDiscover(name string, items []source.Item) string {
	e.t.Helper()
	setCatalog(name, "", source.Catalog{})
	fakeMu.Lock()
	fakeDiscover[name] = items
	fakeMu.Unlock()
	e.t.Cleanup(func() {
		fakeMu.Lock()
		defer fakeMu.Unlock()
		delete(fakeDiscover, name)
		delete(fakeDiscoverErr, name)
		delete(fakeDiscoverQ, name)
	})
	id := e.source(e.root, "fakediscover", name, map[string]any{"url": "http://192.0.2.9"})
	e.index()
	return id
}

func discoverAsked(name string) []source.Discovery {
	fakeMu.Lock()
	defer fakeMu.Unlock()
	return slices.Clone(fakeDiscoverQ[name])
}

func streamed(id string, year int, rating float64, genres ...string) source.Item {
	it := rated(film(id, id, year, "", genres...), rating, "")
	it.ProviderIDs = source.ProviderIDs{"imdb": "tt" + id}
	return it
}

// Today's pick fills out with what a streaming source offers for the
// theme, alternating with the owned films (owned first), shuffled the
// same all day.
func TestTodaysPickStreamed(t *testing.T) {
	e := newPickEnv(t)
	t.Cleanup(func() { today = time.Now })
	var offered []source.Item
	for i := range 8 {
		offered = append(offered, streamed("s9"+strconv.Itoa(i), 1990+i, 7.5, "Comedy"))
	}
	dup := streamed("dup", 1994, 7.2, "Comedy")
	dup.ProviderIDs["tmdb"] = "tclassic1" // the library's classic1
	offered = append(offered,
		streamed("old", 1985, 7.5, "Comedy"), // not the 90s
		streamed("low", 1995, 6.0, "Comedy"), // rated too low
		streamed("seen", 1996, 8.0, "Comedy"),
		dup,
		// Sci-fi thrillers by another genre name, for another day.
		streamed("sf1", 2001, 7.0, "Sci-Fi", "Thriller"), streamed("sf2", 2002, 7.0, "Science Fiction", "Thriller"),
		streamed("sf3", 2003, 7.0, "sci-fi", "thriller"), streamed("sf4", 2004, 7.0, "Sci-Fi", "Thriller"),
		streamed("sf5", 2005, 7.0, "Sci-Fi", "Thriller"), streamed("sf6", 2006, 7.0, "Sci-Fi", "Thriller"),
		streamed("sf7", 2007, 7.0, "Sci-Fi"), // not a thriller
	)
	// A 90s comedy by its year, but not out until next month: not picked.
	future := streamed("future", 1995, 9.0, "Comedy")
	future.Released = time.Now().AddDate(0, 1, 0)
	offered = append([]source.Item{future}, offered...)
	aio := e.addDiscover("pickaio", offered)
	e.svc.watch.Put(context.Background(), e.annID, source.Ref{Source: aio, Item: "seen"}, source.Position{Played: true})

	day := dayFor(t, 5) // A 90s classic
	today = func() time.Time { return day }
	row, _ := e.pick(e.ann)
	got := titles(itemsOf(row))
	if row.Title != "A 90s classic" || len(row.Items) != 15 {
		t.Fatalf("pick %q %v", row.Title, got)
	}
	for i, it := range row.Items {
		// Seven owned, eight streamed: in turn, owned first, then the
		// eighth streamed one.
		mine := i%2 == 0 && i < 14
		if it.Owned != mine || (it.Source.ID == e.lib) != mine {
			t.Errorf("item %d %s owned %v from %s", i, it.Title, it.Owned, it.Source.ID)
		}
		if !mine && !strings.HasPrefix(it.Title, "s9") {
			t.Errorf("streamed %s isn't a 90s classic", it.Title)
		}
	}
	if slices.Contains(got, "future") {
		t.Errorf("today's pick has a film not out yet: %v", got)
	}
	if n := slices.Index(got, "classic1"); n < 0 || slices.Contains(got, "dup") {
		t.Errorf("the library's classic1 isn't instead of the streamed one: %v", got)
	}
	if q := discoverAsked("pickaio"); len(q) != 1 || q[0].Kind != source.KindMovie || q[0].Year < 1990 || q[0].Year > 1999 || q[0].Genre != "" {
		t.Errorf("asked %+v", q)
	}

	// The same all day; shuffled otherwise the next time the theme
	// comes round.
	if again, _ := e.pick(e.ann); !slices.Equal(titles(itemsOf(again)), got) {
		t.Errorf("pick changed within the day: %v, then %v", got, titles(itemsOf(again)))
	}
	later := day.AddDate(0, 0, len(pickThemes()))
	today = func() time.Time { return later }
	if next, _ := e.pick(e.ann); next.Title != row.Title || slices.Equal(titles(itemsOf(next)), got) {
		t.Errorf("pick on a later day %q %v, was %v", next.Title, titles(itemsOf(next)), got)
	}

	// A blend nobody owns, filled by streamed films with both genres,
	// however spelled, asked for by its first genre.
	today = func() time.Time { return dayFor(t, 2) }
	row, _ = e.pick(e.ann)
	got = titles(itemsOf(row))
	slices.Sort(got)
	if row.Title != "Sci-fi thrillers" || !slices.Equal(got, []string{"sf1", "sf2", "sf3", "sf4", "sf5", "sf6"}) {
		t.Fatalf("pick %q %v", row.Title, got)
	}
	if q := discoverAsked("pickaio"); q[len(q)-1].Genre != "Science Fiction" {
		t.Errorf("asked %+v", q[len(q)-1])
	}

	// The source failing: the owned films only, and a warning.
	fakeMu.Lock()
	fakeDiscoverErr["pickaio"] = errors.New("addon down http://user:pw@192.0.2.9/x")
	fakeMu.Unlock()
	today = func() time.Time { return day }
	row, _ = e.pick(e.ann)
	if row.Title != "A 90s classic" || len(row.Items) != 7 {
		t.Fatalf("pick %q %v with the source failing", row.Title, titles(itemsOf(row)))
	}
	for _, it := range row.Items {
		if !it.Owned {
			t.Errorf("%s isn't owned", it.Title)
		}
	}
	if logs := e.logs.String(); !strings.Contains(logs, "home: today's pick streams unavailable") || strings.Contains(logs, "pw@") {
		t.Errorf("logs %s", logs)
	}
	// ... and the day's blend has too few to show.
	today = func() time.Time { return dayFor(t, 2) }
	if row, _ := e.pick(e.ann); row.Title == "Sci-fi thrillers" {
		t.Errorf("pick %q %v with the source failing", row.Title, titles(itemsOf(row)))
	}
}

// Hidden gems are what's here that nobody has watched: never streamed.
func TestTodaysPickGemsOwned(t *testing.T) {
	e := newPickEnv(t)
	t.Cleanup(func() { today = time.Now })
	e.addDiscover("gemaio", []source.Item{streamed("g1", 2015, 9.0, "Drama"), streamed("g2", 2016, 9.0, "Drama")})
	today = func() time.Time { return dayFor(t, 0) }
	row, _ := e.pick(e.ann)
	if row.Title != "Hidden gems" || len(row.Items) != 6 {
		t.Fatalf("pick %q %v", row.Title, titles(itemsOf(row)))
	}
	for _, it := range row.Items {
		if !it.Owned {
			t.Errorf("hidden gem %s isn't owned", it.Title)
		}
	}
	if q := discoverAsked("gemaio"); len(q) != 0 {
		t.Errorf("asked %+v for hidden gems", q)
	}
}

func TestAlternate(t *testing.T) {
	mk := func(p string, n int) []Item {
		var out []Item
		for i := range n {
			out = append(out, Item{Title: p + strconv.Itoa(i)})
		}
		return out
	}
	for _, tc := range []struct {
		a, b, n int
		want    string
	}{
		{3, 3, 20, "o0 s0 o1 s1 o2 s2"},
		{4, 1, 20, "o0 s0 o1 o2 o3"},
		{1, 4, 20, "o0 s0 s1 s2 s3"},
		{5, 5, 3, "o0 s0 o1"},
		{0, 2, 20, "s0 s1"},
	} {
		got := strings.Join(titles(alternate(mk("o", tc.a), mk("s", tc.b), tc.n)), " ")
		if got != tc.want {
			t.Errorf("alternate(%d, %d, %d) = %q, want %q", tc.a, tc.b, tc.n, got, tc.want)
		}
	}
}

func TestLikeMix(t *testing.T) {
	mk := func(p string, n int) []Item {
		var out []Item
		for i := range n {
			out = append(out, Item{Title: p + strconv.Itoa(i)})
		}
		return out
	}
	for _, tc := range []struct {
		o, s, limit int
		capped      bool
		want        string
	}{
		// The owned would fill it: a third streamed, in turn.
		{9, 5, 9, false, "o0 o1 s0 o2 o3 s1 o4 o5 s2"},
		{12, 12, 12, false, "o0 o1 s0 o2 o3 s1 o4 o5 s2 o6 o7 s3"},
		// Too few streamed: owned in their place, the rest after.
		{9, 1, 9, false, "o0 o1 s0 o2 o3 o4 o5 o6 o7"},
		{9, 0, 9, false, "o0 o1 o2 o3 o4 o5 o6 o7 o8"},
		// Too few owned: streamed fill the rest, after.
		{3, 9, 9, false, "o0 o1 s0 o2 s1 s2 s3 s4 s5"},
		{3, 9, 9, true, "o0 o1 s0 o2 s1 s2"},
		{0, 3, 9, false, "s0 s1 s2"},
		{0, 3, 9, true, ""},
		// Too short a list for a share.
		{9, 5, 6, false, "o0 o1 o2 o3 o4 o5"},
		{4, 5, 6, false, "o0 o1 s0 o2 o3 s1"},
		{1, 1, 0, false, ""},
	} {
		got := strings.Join(titles(likeMix(mk("o", tc.o), mk("s", tc.s), tc.limit, tc.capped)), " ")
		if got != tc.want {
			t.Errorf("likeMix(%d, %d, %d, %v) = %q, want %q", tc.o, tc.s, tc.limit, tc.capped, got, tc.want)
		}
	}
}
