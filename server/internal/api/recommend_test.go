package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Test-only adapters that suggest: "fakerec" is per-user, with progress
// and a play history at the source (Jellyfin, say); "fakerecshared" is
// shared (Plex, say). Suggestions come from fakeSimilar, by source name,
// account and item; history from fakeHistory, by source name and account.
// fakeRecDetail describes items the catalog doesn't list (episodes,
// seasons, stand-ins).
func init() {
	source.Register("fakerec", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakerec", source.PerUser, source.Progress)
		if err != nil {
			return nil, err
		}
		return &fakeRec{s.(*fake)}, nil
	})
	source.Register("fakerecshared", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakerecshared", source.Shared)
		if err != nil {
			return nil, err
		}
		return &fakeRec{s.(*fake)}, nil
	})
}

var (
	fakeSimilar    = map[string][]source.Item{} // by source name, account and item
	fakeSimilarN   = map[string]int{}           // calls, by source name
	fakeHistory    = map[string][]source.Played{}
	fakeHistoryErr error
	fakeRecDetail  = map[string]source.Detail{} // by source name and item
)

type fakeRec struct{ *fake }

func (f *fakeRec) Similar(_ context.Context, v source.Viewer, itemID string, limit int) ([]source.Item, error) {
	if f.identity == source.PerUser && v.Account == "" {
		return nil, source.ErrNoAccount
	}
	fakeMu.Lock()
	defer fakeMu.Unlock()
	fakeSimilarN[f.name]++
	items, ok := fakeSimilar[f.name+"/"+v.Account+"/"+itemID]
	if !ok {
		return nil, source.ErrNotFound
	}
	return slices.Clone(items[:min(limit, len(items))]), nil
}

func (f *fakeRec) RecentlyPlayed(_ context.Context, v source.Viewer, limit int) ([]source.Played, error) {
	fakeMu.Lock()
	defer fakeMu.Unlock()
	if fakeHistoryErr != nil {
		return nil, fakeHistoryErr
	}
	ps := fakeHistory[f.name+"/"+v.Account]
	return slices.Clone(ps[:min(limit, len(ps))]), nil
}

func (f *fakeRec) Progress(context.Context, source.Viewer, string) (source.Position, error) {
	return source.Position{}, nil
}

func (f *fakeRec) ReportProgress(context.Context, source.Viewer, string, source.Position) error {
	return nil
}

func (f *fakeRec) Detail(ctx context.Context, v source.Viewer, itemID string) (source.Detail, error) {
	fakeMu.Lock()
	d, ok := fakeRecDetail[f.name+"/"+itemID]
	fakeMu.Unlock()
	if ok {
		return d, nil
	}
	return f.fake.Detail(ctx, v, itemID)
}

func film(id, title string, year int, tmdb string, genres ...string) source.Item {
	it := source.Item{ID: id, Kind: source.KindMovie, Title: title, Year: year, Category: "c1", Genres: genres}
	if tmdb != "" {
		it.ProviderIDs = source.ProviderIDs{"tmdb": tmdb}
	}
	return it
}

// recEnv is ann's library (per-user, suggesting), an IPTV source, a
// shared source that suggests, and bob's library, which ann can't see.
type recEnv struct {
	*env
	admin           string
	ann, annID, bob string
	lib, iptv, plex string
	bobLib          string
}

func newRecEnv(t *testing.T, on bool, rows int) *recEnv {
	t.Helper()
	e := &recEnv{env: newEnvWith(t, func(o *Options) { o.Recommendations, o.RecommendationRows = on, rows })}
	_, admin := e.user("root", true)
	e.admin = admin
	e.annID, e.ann = e.user("ann", false)
	bobID, bob := e.user("bob", false)
	e.bob = bob
	setCatalog("reclib", "jf-ann", source.Catalog{Items: []source.Item{
		film("heat", "Heat", 1995, "949", "Crime", "Drama"),
		film("ronin", "Ronin", 1998, "8195", "Crime", "Thriller"),
		film("collateral", "Collateral", 2004, "", "Crime"),
		film("insider", "The Insider", 1999, "", "Drama"),
		film("up", "Up", 2009, "", "Animation"),
		film("fargo", "Fargo", 1996, "", "Crime"),
		film("drive", "Drive", 2011, "", "Crime"),
		{ID: "wire", Kind: source.KindSeries, Title: "The Wire", Genres: []string{"Crime", "Drama"}},
	}})
	// Ronin again (the same TMDB ID), and a crime film only IPTV has.
	setCatalog("reciptv", "", source.Catalog{Items: []source.Item{
		film("i-ronin", "Ronin", 1998, "8195", "Crime"),
		film("i-thief", "Thief", 1981, "", "Crime"),
		film("i-airplane", "Airplane!", 1980, "", "Comedy"),
	}})
	setCatalog("recplex", "", source.Catalog{Items: []source.Item{
		film("p-heat", "Heat (Plex)", 1995, "", "Crime"),
		film("p-se7en", "Se7en", 1995, "", "Crime"),
	}})
	setCatalog("reclib", "jf-bob", source.Catalog{Items: []source.Item{
		film("b-casino", "Casino", 1995, "", "Crime", "Drama"),
	}})
	e.lib = e.source(admin, "fakerec", "reclib", map[string]any{"url": "http://192.0.2.1"})
	e.iptv = e.source(admin, "fake", "reciptv", map[string]any{"url": "http://192.0.2.2"})
	e.plex = e.source(admin, "fakerecshared", "recplex", map[string]any{"url": "http://192.0.2.3"})
	for _, m := range []struct{ user, acct string }{{e.annID, "jf-ann"}, {bobID, "jf-bob"}} {
		expect(t, e.do("PUT", "/api/v1/admin/sources/"+e.lib+"/accounts/"+m.user, admin, map[string]any{"account_id": m.acct}),
			http.StatusOK, "")
	}
	e.index()
	fakeMu.Lock()
	fakeSimilar["reclib/jf-ann/heat"] = []source.Item{
		film("ronin", "Ronin", 1998, "8195", "Crime"),
		film("heat", "Heat", 1995, "949"), // the film itself
		film("gelato-1", "Heat 2", 2027, "", "Crime"),
		{ID: "wire", Kind: source.KindSeries, Title: "The Wire"},
		{ID: "ep", Kind: source.KindEpisode, Title: "An episode"},
	}
	fakeSimilar["recplex//p-heat"] = []source.Item{
		film("p-se7en", "Se7en", 1995, ""),
		film("p-elsewhere", "Not in the index", 2000, ""),
	}
	fakeMu.Unlock()
	t.Cleanup(func() {
		fakeMu.Lock()
		defer fakeMu.Unlock()
		clear(fakeSimilar)
		clear(fakeSimilarN)
		clear(fakeHistory)
		clear(fakeRecDetail)
		fakeHistoryErr = nil
	})
	return e
}

func (e *recEnv) similar(tok string, src, item string) []string {
	e.t.Helper()
	w := e.do("GET", "/api/v1/items/"+source.Ref{Source: src, Item: item}.String()+"/similar", tok, nil)
	expect(e.t, w, http.StatusOK, "")
	var out []string
	for _, it := range decode[Items](e.t, w).Items {
		out = append(out, it.Title)
	}
	return out
}

func TestMoreLikeThis(t *testing.T) {
	e := newRecEnv(t, true, 1)

	// The library's suggestions first: Ronin once (its IPTV copy is the
	// same film), the stand-in, the series; not Heat itself or an
	// episode. Then the index's films sharing Heat's genres, nearest year
	// first, Ronin not again; nothing of bob's, no comedy.
	got := e.similar(e.ann, e.lib, "heat")
	want := []string{"Ronin", "Heat 2", "The Wire", "Heat (Plex)", "Se7en", "Fargo", "The Insider", "Collateral", "Thief", "Drive"}
	if !slices.Equal(got, want) {
		t.Errorf("more like Heat\n got  %q\n want %q", got, want)
	}
	// Asked once; the second answer is the cache's.
	e.similar(e.ann, e.lib, "heat")
	fakeMu.Lock()
	n := fakeSimilarN["reclib"]
	fakeMu.Unlock()
	if n != 1 {
		t.Errorf("source asked %d times", n)
	}
	if got := e.do("GET", "/api/v1/items/"+source.Ref{Source: e.lib, Item: "heat"}.String()+"/similar?limit=2", e.ann, nil); len(decode[Items](t, got).Items) != 2 {
		t.Errorf("limit 2: %s", got.Body)
	}

	// A shared source's suggestion must be in the index.
	if got := e.similar(e.ann, e.plex, "p-heat"); len(got) == 0 || got[0] != "Se7en" || slices.Contains(got, "Not in the index") {
		t.Errorf("more like Plex's Heat %q", got)
	}
	// IPTV suggests nothing: the index's films sharing a genre.
	if got := e.similar(e.ann, e.iptv, "i-airplane"); len(got) != 0 {
		t.Errorf("more like Airplane! %q", got)
	}
	if got := e.similar(e.ann, e.iptv, "i-thief"); len(got) == 0 || slices.Contains(got, "Thief") || slices.Contains(got, "Casino") {
		t.Errorf("more like Thief %q", got)
	}
	// Bob sees his own library's films, and none of ann's.
	if got := e.similar(e.bob, e.lib, "b-casino"); slices.Contains(got, "Heat") || slices.Contains(got, "The Wire") {
		t.Errorf("bob sees ann's library: %q", got)
	}
	// Ann can't ask about bob's film, nor about a source she can't see.
	expect(t, e.do("GET", "/api/v1/items/"+source.Ref{Source: e.lib, Item: "b-casino"}.String()+"/similar", e.ann, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("GET", "/api/v1/items/"+source.Ref{Source: "nope", Item: "x"}.String()+"/similar", e.ann, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("GET", "/api/v1/items/"+source.Ref{Source: e.lib, Item: "heat"}.String()+"/similar?limit=51", e.ann, nil), http.StatusBadRequest, "bad_request")
	expect(t, e.do("GET", "/api/v1/items/"+source.Ref{Source: e.lib, Item: "heat"}.String()+"/similar", "", nil), http.StatusUnauthorized, "")

	// A stand-in the index doesn't hold is described by its source.
	fakeMu.Lock()
	fakeRecDetail["reclib/gelato-1"] = source.Detail{Item: film("gelato-1", "Heat 2", 2027, "", "Crime")}
	fakeRecDetail["reclib/ep"] = source.Detail{Item: source.Item{ID: "ep", Kind: source.KindEpisode, Title: "An episode"}}
	fakeMu.Unlock()
	if got := e.similar(e.ann, e.lib, "gelato-1"); len(got) == 0 || slices.Contains(got, "Heat 2") || slices.Contains(got, "Casino") {
		t.Errorf("more like the stand-in %q", got)
	}
	// An episode has nothing like it.
	if got := e.similar(e.ann, e.lib, "ep"); len(got) != 0 {
		t.Errorf("more like an episode %q", got)
	}
}

func TestMoreLikeThisOff(t *testing.T) {
	e := newRecEnv(t, false, 1)
	if got := e.similar(e.ann, e.lib, "heat"); len(got) != 0 {
		t.Errorf("with recommendations off %q", got)
	}
	e.svc.watch.Put(context.Background(), e.annID, source.Ref{Source: e.iptv, Item: "i-thief"}, source.Position{Played: true})
	for _, r := range decode[Home](t, e.do("GET", "/api/v1/home", e.ann, nil)).Rows {
		if strings.HasPrefix(r.ID, "because") {
			t.Errorf("with recommendations off: %+v", r)
		}
	}
}

func TestBecauseYouWatched(t *testing.T) {
	e := newRecEnv(t, true, 2)
	now := time.Now()
	fakeMu.Lock()
	// Ann played an episode of The Wire last, Heat before it, and an
	// unknown item.
	fakeHistory["reclib/jf-ann"] = []source.Played{
		{ItemID: "wire-e1", SeriesID: "wire", LastPlayed: now},
		{ItemID: "heat", LastPlayed: now.Add(-time.Hour)},
		{ItemID: "gone", LastPlayed: now.Add(-2 * time.Hour)},
	}
	fakeSimilar["reclib/jf-ann/wire"] = []source.Item{
		film("heat", "Heat", 1995, "949"), // played lately: not listed
		film("ronin", "Ronin", 1998, "8195"),
		film("fargo", "Fargo", 1996, ""),
		film("drive", "Drive", 2011, ""),
		film("collateral", "Collateral", 2004, ""),
	}
	fakeMu.Unlock()

	home := decode[Home](t, e.do("GET", "/api/v1/home", e.ann, nil))
	var ids []string
	for _, r := range home.Rows {
		ids = append(ids, r.ID)
	}
	if want := []string{"continue_watching", "up_next", "recordings", "favorites", "because_you_watched", "because_you_watched_2", "recently_added",
		"top_rated", "on_now", "recent_channels", "start_series", "new_films", "new_series", "ready_for_you"}; !slices.Equal(ids, want) {
		t.Fatalf("rows %q", ids)
	}
	row := func(r HomeRow) []string {
		var out []string
		for _, it := range r.Items {
			out = append(out, it.Title)
		}
		return out
	}
	wire, heat := home.Rows[4], home.Rows[5]
	if wire.Title != "Because you watched The Wire" || wire.Because == nil || wire.Because.Ref != (source.Ref{Source: e.lib, Item: "wire"}).String() {
		t.Errorf("first row %+v", wire)
	}
	// The Wire's suggestions, Heat (played) left out; no other series
	// shares its genres.
	if got := row(wire); !slices.Equal(got, []string{"Ronin", "Fargo", "Drive", "Collateral"}) {
		t.Errorf("because The Wire %q", got)
	}
	// Heat's row lists nothing The Wire's does.
	if heat.Title != "Because you watched Heat" {
		t.Errorf("second row %+v", heat)
	}
	for _, it := range row(heat) {
		if slices.Contains(row(wire), it) || it == "Heat" || it == "The Wire" || it == "Casino" {
			t.Errorf("because Heat lists %q", it)
		}
	}
	if len(row(heat)) < minBecause {
		t.Errorf("because Heat %q", row(heat))
	}

	// With the library's history unavailable, Reeltinee's own watch state
	// seeds the row.
	fakeMu.Lock()
	fakeHistoryErr = fmt.Errorf("GET http://lib/x?token=s3cret: %w", source.ErrUnavailable)
	fakeMu.Unlock()
	e.svc.watch.Put(context.Background(), e.annID, source.Ref{Source: e.iptv, Item: "i-thief"}, source.Position{Played: true})
	home = decode[Home](t, e.do("GET", "/api/v1/home", e.ann, nil))
	var because []HomeRow
	for _, r := range home.Rows {
		if strings.HasPrefix(r.ID, "because") {
			because = append(because, r)
		}
	}
	if len(because) != 1 || because[0].Title != "Because you watched Thief" || slices.Contains(row(because[0]), "Thief") {
		t.Errorf("rows from Reeltinee's watch state %+v", because)
	}
	if strings.Contains(e.logs.String(), "s3cret") {
		t.Error("a source's error text reached the log")
	}
}

func TestBecauseYouWatchedEpisode(t *testing.T) {
	// A shared source's episode, in Reeltinee's watch state, stands for its
	// series, found through its season.
	e := newRecEnv(t, true, 1)
	fakeMu.Lock()
	fakeRecDetail["recplex/p-e1"] = source.Detail{Item: source.Item{ID: "p-e1", Kind: source.KindEpisode, Title: "Pilot", ParentID: "p-s1"}}
	fakeRecDetail["recplex/p-s1"] = source.Detail{Item: source.Item{ID: "p-s1", Kind: source.KindSeason, Title: "Season 1", ParentID: "p-heat"}}
	fakeSimilar["recplex//p-heat"] = []source.Item{
		film("p-se7en", "Se7en", 1995, ""),
	}
	fakeMu.Unlock()
	e.svc.watch.Put(context.Background(), e.annID, source.Ref{Source: e.plex, Item: "p-e1"}, source.Position{At: time.Minute, Duration: time.Hour})
	home := decode[Home](t, e.do("GET", "/api/v1/home", e.ann, nil))
	for _, r := range home.Rows {
		if r.ID == "because_you_watched" {
			if r.Because == nil || r.Because.Title != "Heat (Plex)" || len(r.Items) < minBecause || r.Items[0].Title != "Se7en" {
				t.Errorf("row %+v", r)
			}
			return
		}
	}
	t.Errorf("no row in %+v", home.Rows)
}

// addStreams adds to recEnv a streaming source offering items, and a
// shared library holding Mann, whose index genres share none of Heat's.
func (e *recEnv) addStreams(items []source.Item) (aio, lib string) {
	e.t.Helper()
	setCatalog("recaio", "", source.Catalog{})
	setCatalog("recaiolib", "", source.Catalog{Items: []source.Item{film("l-mann", "Mann (library)", 1990, "5555", "Biography")}})
	fakeMu.Lock()
	fakeDiscover["recaio"] = items
	fakeMu.Unlock()
	e.t.Cleanup(func() {
		fakeMu.Lock()
		defer fakeMu.Unlock()
		delete(fakeDiscover, "recaio")
		delete(fakeDiscoverErr, "recaio")
		delete(fakeDiscoverQ, "recaio")
	})
	aio = e.source(e.admin, "fakediscover", "recaio", map[string]any{"url": "http://192.0.2.9"})
	lib = e.source(e.admin, "fakesharedlib", "recaiolib", map[string]any{"url": "http://192.0.2.8"})
	e.index()
	return aio, lib
}

func (e *recEnv) similarItems(tok, src, item, query string) []Item {
	e.t.Helper()
	w := e.do("GET", "/api/v1/items/"+source.Ref{Source: src, Item: item}.String()+"/similar"+query, tok, nil)
	expect(e.t, w, http.StatusOK, "")
	return decode[Items](e.t, w).Items
}

// unreleased is it coming out at released (when not zero), and in year
// (when not 0).
func unreleased(it source.Item, released time.Time, year int) source.Item {
	it.Released = released
	if year != 0 {
		it.Year = year
	}
	return it
}

func streamedFilm(id string, year int, rating float64, ids source.ProviderIDs, genres ...string) source.Item {
	it := rated(film(id, id, year, "", genres...), rating, "")
	it.ProviderIDs = ids
	return it
}

// More like this fills from the streaming sources, two of the library's
// and the index's own then one streamed, in turn: the most shared genres
// first, then the best rated, then the nearest year; an index copy
// instead of the stream; nothing already listed, nor the seed. From
// likeShareMin up, a third of the list is streamed even when the owned
// would fill it.
func TestMoreLikeThisStreamed(t *testing.T) {
	e := newRecEnv(t, true, 1)
	imdb := func(id string) source.ProviderIDs { return source.ProviderIDs{"imdb": id} }
	aio, lib := e.addStreams([]source.Item{
		streamedFilm("a-crime-lo", 2000, 6.0, imdb("tt1"), "Crime"),
		streamedFilm("a-far", 2020, 7.5, imdb("tt2"), "crime"),
		streamedFilm("a-near", 1994, 7.5, imdb("tt3"), "Crime"),
		streamedFilm("a-comedy", 1995, 9.0, imdb("tt4"), "Comedy"),
		streamedFilm("a-heat", 1995, 8.3, source.ProviderIDs{"tmdb": "949"}, "Crime", "Drama"),   // Heat itself
		streamedFilm("a-ronin", 1998, 7.2, source.ProviderIDs{"tmdb": "8195"}, "Crime", "Drama"), // listed already
		streamedFilm("a-crime-hi", 2001, 8.5, imdb("tt5"), "Crime"),
		streamedFilm("a-mann", 1990, 9.0, source.ProviderIDs{"tmdb": "5555"}, "Crime"),
		streamedFilm("a-both", 2010, 7.0, imdb("tt6"), "Drama", "Crime"),
		{ID: "a-show", Kind: source.KindSeries, Title: "a-show", Rating: 9, Genres: []string{"Crime", "Drama"}},
		// Not out yet, by date and by year: coming soon, not like Heat.
		unreleased(streamedFilm("a-soon", 1995, 9.9, imdb("tt7"), "Crime", "Drama"), time.Now().AddDate(0, 0, 30), 0),
		unreleased(streamedFilm("a-next-year", 1995, 9.8, imdb("tt8"), "Crime", "Drama"), time.Time{}, time.Now().Year()+1),
	})
	owned := []string{"Ronin", "Heat 2", "The Wire", "Heat (Plex)", "Se7en", "Fargo", "The Insider", "Collateral", "Thief", "Drive"}
	items := e.similarItems(e.ann, e.lib, "heat", "")
	// Ten owned, too few for the list: every streamed one, in turn.
	want := []string{"Ronin", "Heat 2", "a-both", "The Wire", "Heat (Plex)", "Mann (library)", "Se7en", "Fargo", "a-crime-hi",
		"The Insider", "Collateral", "a-near", "Thief", "Drive", "a-far", "a-crime-lo"}
	if got := titles(items); !slices.Equal(got, want) {
		t.Fatalf("more like Heat\n got  %q\n want %q", got, want)
	}
	for _, it := range items {
		v := it.Source.ID
		if it.Owned == nil || *it.Owned != (v == e.lib || v == lib) {
			t.Errorf("%s from %s owned %v", it.Title, v, it.Owned)
		}
		if it.Title == "Mann (library)" && it.Ref != (source.Ref{Source: lib, Item: "l-mann"}).String() {
			t.Errorf("Mann is %+v, want the library's", it)
		}
	}
	if q := discoverAsked("recaio"); len(q) != 1 || q[0] != (source.Discovery{Kind: source.KindMovie, Genre: "Crime", Year: 1995}) {
		t.Errorf("asked %+v", q)
	}
	// The owned would fill 12 or 9: a third streamed all the same, in
	// turn, owned first.
	if got := titles(e.similarItems(e.ann, e.lib, "heat", "?limit=12")); !slices.Equal(got, want[:12]) {
		t.Errorf("limit 12: %q", got)
	}
	if got := titles(e.similarItems(e.ann, e.lib, "heat", "?limit=9")); !slices.Equal(got, want[:9]) {
		t.Errorf("limit 9: %q", got)
	}
	// Below likeShareMin, nothing streamed (nor asked) when the owned
	// fill the list.
	n := len(discoverAsked("recaio"))
	if got := titles(e.similarItems(e.ann, e.lib, "heat", "?limit=5")); !slices.Equal(got, owned[:5]) || len(discoverAsked("recaio")) != n {
		t.Errorf("limit 5: %q", got)
	}

	// A streamed seed: like it, not it.
	got := titles(e.similarItems(e.ann, aio, "a-near", ""))
	if slices.Contains(got, "a-near") || !slices.Contains(got, "a-crime-hi") || !slices.Contains(got, "Heat") || slices.Index(got, "Heat") > slices.Index(got, "a-crime-hi") {
		t.Errorf("more like a-near %q", got)
	}

	// The source failing: the owned only, and a warning.
	fakeMu.Lock()
	fakeDiscoverErr["recaio"] = errors.New("addon down http://user:pw@192.0.2.9/x")
	fakeMu.Unlock()
	if got := titles(e.similarItems(e.ann, e.lib, "heat", "")); !slices.Equal(got, owned) {
		t.Errorf("with the source failing %q", got)
	}
	// ... and a list the owned fill is all owned, and full.
	if got := titles(e.similarItems(e.ann, e.lib, "heat", "?limit=9")); !slices.Equal(got, owned[:9]) {
		t.Errorf("limit 9 with the source failing %q", got)
	}
	if logs := e.logs.String(); !strings.Contains(logs, "more like this: streams unavailable") || strings.Contains(logs, "pw@") {
		t.Errorf("logs %s", logs)
	}
}

// A "Because you watched" row short of items is filled from the streaming
// sources, in turn with the owned, with no more streamed than owned.
func TestBecauseYouWatchedStreamed(t *testing.T) {
	e := newRecEnv(t, true, 2)
	var offered []source.Item
	for i := range 6 {
		offered = append(offered, source.Item{ID: fmt.Sprintf("a-show%d", i), Kind: source.KindSeries, Title: fmt.Sprintf("a-show%d", i),
			Rating: 8, Genres: []string{"Crime"}, ProviderIDs: source.ProviderIDs{"imdb": fmt.Sprintf("tt%d", i)}})
	}
	offered = append(offered, streamedFilm("a-film", 1995, 8, source.ProviderIDs{"imdb": "tt99"}, "Crime"))
	// Shows not out yet, the best rated: left out.
	offered = append([]source.Item{
		unreleased(source.Item{ID: "a-soon", Kind: source.KindSeries, Title: "a-soon", Rating: 9, Genres: []string{"Crime"},
			ProviderIDs: source.ProviderIDs{"imdb": "tt97"}}, time.Now().Add(time.Hour), 0),
		unreleased(source.Item{ID: "a-next", Kind: source.KindSeries, Title: "a-next", Rating: 9, Genres: []string{"Crime"},
			ProviderIDs: source.ProviderIDs{"imdb": "tt98"}}, time.Time{}, time.Now().Year()+1),
	}, offered...)
	aio, _ := e.addStreams(offered)
	now := time.Now()
	fakeMu.Lock()
	fakeHistory["reclib/jf-ann"] = []source.Played{
		{ItemID: "wire-e1", SeriesID: "wire", LastPlayed: now},
		{ItemID: "heat", LastPlayed: now.Add(-time.Hour)},
	}
	fakeSimilar["reclib/jf-ann/wire"] = []source.Item{
		film("ronin", "Ronin", 1998, "8195"),
		film("fargo", "Fargo", 1996, ""),
		film("drive", "Drive", 2011, ""),
		film("collateral", "Collateral", 2004, ""),
	}
	fakeMu.Unlock()
	// Ann watched one of the shows lately: not listed.
	e.svc.watch.Put(context.Background(), e.annID, source.Ref{Source: aio, Item: "a-show0"}, source.Position{Played: true})

	var wire, heat HomeRow
	for _, r := range decode[Home](t, e.do("GET", "/api/v1/home", e.ann, nil)).Rows {
		switch r.Title {
		case "Because you watched The Wire":
			wire = r
		case "Because you watched Heat":
			heat = r
		}
	}
	got := titles(itemsOf(wire))
	if want := []string{"Ronin", "Fargo", "a-show1", "Drive", "Collateral", "a-show2", "a-show3", "a-show4"}; !slices.Equal(got, want) {
		t.Errorf("because The Wire %q, want %q", got, want)
	}
	for _, it := range wire.Items {
		if it.Owned != (it.Source.ID == e.lib) {
			t.Errorf("%s owned %v", it.Title, it.Owned)
		}
	}
	mine, theirs := 0, 0
	for _, it := range heat.Items {
		if it.Source.ID == aio {
			theirs++
		} else {
			mine++
		}
	}
	if len(heat.Items) < minBecause || theirs == 0 || theirs > mine || slices.Contains(titles(itemsOf(heat)), "a-show1") ||
		slices.Contains(titles(itemsOf(heat)), "a-soon") || slices.Contains(titles(itemsOf(heat)), "a-next") {
		t.Errorf("because Heat %q", titles(itemsOf(heat)))
	}
	// (Today's pick asks too.)
	if q := discoverAsked("recaio"); !slices.Contains(q, source.Discovery{Kind: source.KindSeries, Genre: "Crime"}) ||
		!slices.Contains(q, source.Discovery{Kind: source.KindMovie, Genre: "Crime", Year: 1995}) {
		t.Errorf("asked %+v", q)
	}
}

// A "Because you watched" row the owned would fill still has a third
// streamed, in turn, owned first; nothing played lately.
func TestBecauseYouWatchedStreamedFull(t *testing.T) {
	e := newRecEnv(t, true, 1)
	var offered []source.Item
	for i := range 10 {
		offered = append(offered, source.Item{ID: fmt.Sprintf("a-show%d", i), Kind: source.KindSeries, Title: fmt.Sprintf("a-show%d", i),
			Rating: float64(9 - i/2), Genres: []string{"Crime"}, ProviderIDs: source.ProviderIDs{"imdb": fmt.Sprintf("tt%d", i)}})
	}
	aio, _ := e.addStreams(offered)
	var suggested []source.Item
	for i := range 2 * homeRow {
		suggested = append(suggested, film(fmt.Sprintf("own%d", i), fmt.Sprintf("own%d", i), 2000+i, "", "Crime"))
	}
	fakeMu.Lock()
	fakeHistory["reclib/jf-ann"] = []source.Played{{ItemID: "wire-e1", SeriesID: "wire", LastPlayed: time.Now()}}
	fakeSimilar["reclib/jf-ann/wire"] = suggested
	fakeMu.Unlock()
	e.svc.watch.Put(context.Background(), e.annID, source.Ref{Source: aio, Item: "a-show0"}, source.Position{Played: true})

	var wire HomeRow
	for _, r := range decode[Home](t, e.do("GET", "/api/v1/home", e.ann, nil)).Rows {
		if r.Title == "Because you watched The Wire" {
			wire = r
		}
	}
	var want []string
	own, str := 0, 1 // a-show0 was played
	for i := range homeRow {
		if i%3 == 2 && str <= likeShare(homeRow) {
			want = append(want, fmt.Sprintf("a-show%d", str))
			str++
		} else {
			want = append(want, fmt.Sprintf("own%d", own))
			own++
		}
	}
	if got := titles(itemsOf(wire)); !slices.Equal(got, want) {
		t.Errorf("because The Wire\n got  %q\n want %q", got, want)
	}
}

// A finished film is in no "Because you watched" row, and a viewer who hid
// the row gets none.
func TestBecauseYouWatchedFinishedAndHidden(t *testing.T) {
	e := newRecEnv(t, true, 1)
	fakeMu.Lock()
	fakeHistoryErr = source.ErrUnavailable
	fakeMu.Unlock()
	ctx := context.Background()
	e.svc.watch.Put(ctx, e.annID, source.Ref{Source: e.iptv, Item: "i-thief"}, source.Position{Played: true})
	because := func() []string {
		t.Helper()
		var out []string
		for _, r := range decode[Home](t, e.do("GET", "/api/v1/home", e.ann, nil)).Rows {
			if strings.HasPrefix(r.ID, "because") {
				for _, it := range r.Items {
					out = append(out, it.Title)
				}
			}
		}
		return out
	}
	if got := because(); !slices.Contains(got, "Se7en") {
		t.Fatalf("because Thief %q, want Se7en in it", got)
	}
	// Ann finished Se7en, then played more than the recent plays a Home
	// looks at (historyAsk), then Thief again: Se7en is left out as
	// finished, not as played lately.
	e.svc.watch.Put(ctx, e.annID, source.Ref{Source: e.plex, Item: "p-se7en"}, source.Position{Played: true})
	for i := range historyAsk + 1 {
		e.svc.watch.Put(ctx, e.annID, source.Ref{Source: e.iptv, Item: fmt.Sprintf("gone-%d", i)}, source.Position{At: time.Minute})
	}
	e.svc.watch.Put(ctx, e.annID, source.Ref{Source: e.iptv, Item: "i-thief"}, source.Position{Played: true})
	if got := because(); slices.Contains(got, "Se7en") {
		t.Errorf("because Thief lists Se7en, which Ann finished: %q", got)
	}

	expect(t, e.do("PATCH", "/api/v1/me/preferences", e.ann, `{"home_rows":[{"id":"because_you_watched","hidden":true}]}`), http.StatusOK, "")
	if got := because(); len(got) != 0 {
		t.Errorf("hidden row still built: %q", got)
	}
}
