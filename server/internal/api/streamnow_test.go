package api

import (
	"net/http"
	"slices"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// strm is a film ann's library relays from elsewhere (a STRM file, as the
// Discover catalog's are).
func strm(id string, rating float64, genres ...string) source.Item {
	it := rated(film(id, id, 2020, "", genres...), rating, "")
	it.Remote = true
	return it
}

// The Library's stream_now: the films ann's library streams, as shelves
// of their own, kept out of Home's new rows and not owned; Bob, who sees
// no such library, gets none.
func TestStreamNow(t *testing.T) {
	e := newLandingEnv(t)
	items := []source.Item{
		rated(film("heat", "Heat", 1995, "949", "Crime", "Drama"), 8.3, "http://192.0.2.1/heat.jpg"),
		rated(film("ronin", "Ronin", 1998, "", "Crime", "Thriller"), 7.2, "http://192.0.2.1/ronin.jpg"),
		strm("s-dune", 8.0, "Science Fiction", "Adventure"),
		strm("s-arrival", 7.9, "Science Fiction", "Drama"),
		strm("s-alien", 8.5, "Science Fiction", "Horror"),
		strm("s-moon", 7.8, "Science Fiction"),
		strm("s-unrated", 0, "Comedy"),
	}
	setCatalog("landlib", "acc-ann", source.Catalog{Items: items})
	e.index()

	l := e.landing(e.ann, "?kind=movie")
	var ids []string
	for _, r := range l.StreamNow {
		ids = append(ids, r.ID+"="+r.Title)
	}
	if want := []string{"stream_top_rated=Top rated to stream", "stream_genre_1=Science Fiction to stream"}; !slices.Equal(ids, want) {
		t.Fatalf("stream_now %v, want %v", ids, want)
	}
	var top []string
	for _, it := range l.StreamNow[0].Items {
		top = append(top, it.Title)
		if !it.Streams || it.Owned {
			t.Errorf("%s streams %v owned %v", it.Title, it.Streams, it.Owned)
		}
	}
	// Best rated first, rated only, and none of the library's own files.
	if want := []string{"s-alien", "s-dune", "s-arrival", "s-moon"}; !slices.Equal(top, want) {
		t.Errorf("top rated to stream %v, want %v", top, want)
	}
	if n := len(l.StreamNow[1].Items); n != 4 {
		t.Errorf("science fiction shelf has %d", n)
	}
	if bob := e.landing(e.bob, "?kind=movie"); bob.StreamNow != nil {
		t.Errorf("bob's stream_now %+v", bob.StreamNow)
	}

	// Home: streams stay out of the new rows; anywhere else they aren't
	// owned.
	for _, r := range decode[Home](t, e.do("GET", "/api/v1/home", e.ann, nil)).Rows {
		for _, it := range r.Items {
			if it.Streams && (r.ID == "recently_added" || r.ID == "new_films" || it.Owned) {
				t.Errorf("%s in %s, owned %v", it.Title, r.ID, it.Owned)
			}
		}
	}

	// The detail page says it streams; the library's own file doesn't.
	ref := func(item string) string { return source.Ref{Source: e.lib, Item: item}.String() }
	w := e.do("GET", "/api/v1/items/"+ref("s-dune"), e.ann, nil)
	expect(t, w, http.StatusOK, "")
	if !decode[Detail](t, w).Streams {
		t.Error("s-dune doesn't say it streams")
	}
	w = e.do("GET", "/api/v1/items/"+ref("heat"), e.ann, nil)
	expect(t, w, http.StatusOK, "")
	if decode[Detail](t, w).Streams {
		t.Error("heat says it streams")
	}
}

// A collection the media server tags as a "Stream now" shelf
// (Collection.StreamNow) is a stream_now shelf of its own, after "Top
// rated to stream", in the server's order, with its streams only; it
// leaves the Collections row. One with too few streams is no shelf.
func TestStreamNowSources(t *testing.T) {
	e := newLandingEnv(t)
	items := []source.Item{
		rated(film("heat", "Heat", 1995, "949", "Crime", "Drama"), 8.3, "http://192.0.2.1/heat.jpg"),
		strm("s-dune", 8.0, "Science Fiction", "Adventure"),
		strm("s-arrival", 7.9, "Science Fiction", "Drama"),
		strm("s-alien", 8.5, "Science Fiction", "Horror"),
		strm("s-moon", 7.8, "Science Fiction"),
		strm("s-solaris", 7.5, "Science Fiction"),
	}
	// A stream of a film the household owns (Heat, TMDB 949): its own file
	// wins, as everywhere else.
	sheat := strm("s-heat", 8.3, "Crime")
	sheat.ProviderIDs = items[0].ProviderIDs
	items = append(items, sheat)
	setCatalog("landlib", "acc-ann", source.Catalog{Items: items})
	e.index()
	fakeMu.Lock()
	fakeWatched["landlib/acc-ann"] = []string{"s-solaris"}
	fakeColls["landlib/acc-ann"] = append(fakeColls["landlib/acc-ann"],
		source.Collection{ID: "netflix", Title: "Popular on Netflix", StreamNow: true,
			Items: []source.Item{items[2], items[0], sheat, strm("s-ghost", 9, "Drama"), items[1], items[5], items[4]}},
		source.Collection{ID: "hulu", Title: "Popular on Hulu", StreamNow: true, Items: []source.Item{items[3], items[1]}},
	)
	fakeMu.Unlock()

	l := e.landing(e.ann, "?kind=movie")
	var ids []string
	for _, r := range l.StreamNow {
		ids = append(ids, r.ID+"="+r.Title)
	}
	want := []string{"stream_top_rated=Top rated to stream", "stream_source_1=Popular on Netflix", "stream_genre_1=Science Fiction to stream"}
	if !slices.Equal(ids, want) {
		t.Fatalf("stream_now %v, want %v", ids, want)
	}
	var netflix []string
	for _, it := range l.StreamNow[1].Items {
		netflix = append(netflix, it.Title)
		if !it.Streams || it.Owned {
			t.Errorf("%s streams %v owned %v", it.Title, it.Streams, it.Owned)
		}
	}
	// The collection's order, without the library's own Heat, its stream
	// s-heat, s-ghost (which the index doesn't list) or s-solaris (seen).
	if want := []string{"s-arrival", "s-dune", "s-moon"}; !slices.Equal(netflix, want) {
		t.Errorf("popular on netflix %v, want %v", netflix, want)
	}
	for _, c := range l.Collections {
		if c.Name == "Popular on Netflix" || c.Name == "Popular on Hulu" {
			t.Errorf("%s in collections", c.Name)
		}
	}
	if len(l.Collections) != 1 {
		t.Errorf("collections %+v", l.Collections)
	}
	if bob := e.landing(e.bob, "?kind=movie"); bob.StreamNow != nil {
		t.Errorf("bob's stream_now %+v", bob.StreamNow)
	}
}

// A series a media library streams (every episode a STRM file, which the
// source tells by reading them: the series' own listing in a collection
// can't) is in stream_now and in its source's shelf, marked Streams, and so
// are its seasons and episodes; a series of files is not.
func TestStreamNowSeries(t *testing.T) {
	e := newLandingEnv(t)
	show := rated(source.Item{ID: "s-show", Kind: source.KindSeries, Title: "s-show", Year: 2024, Genres: []string{"Drama"}}, 8.7, "")
	show.Remote = true
	items := []source.Item{
		rated(source.Item{ID: "wire", Kind: source.KindSeries, Title: "The Wire", Year: 2002, Genres: []string{"Drama"}}, 9.3, ""),
		strm("s-dune", 8.0, "Science Fiction"),
		strm("s-arrival", 7.9, "Science Fiction"),
		show,
	}
	setCatalog("landlib", "acc-ann", source.Catalog{Items: items})
	e.index()
	// As Jellyfin lists a collection: the series' folder isn't a STRM file.
	listed := show
	listed.Remote = false
	fakeMu.Lock()
	fakeColls["landlib/acc-ann"] = append(fakeColls["landlib/acc-ann"],
		source.Collection{ID: "trending", Title: "Trending", StreamNow: true, Items: []source.Item{listed, items[1], items[2], items[0]}})
	fakeMu.Unlock()

	l := e.landing(e.ann, "")
	shelf := map[string][]string{}
	for _, r := range l.StreamNow {
		for _, it := range r.Items {
			shelf[r.Title] = append(shelf[r.Title], it.Title)
			if !it.Streams || it.Owned {
				t.Errorf("%s in %s: streams %v owned %v", it.Title, r.Title, it.Streams, it.Owned)
			}
		}
	}
	if got, want := shelf["Top rated to stream"], []string{"s-show", "s-dune", "s-arrival"}; !slices.Equal(got, want) {
		t.Errorf("top rated to stream %v, want %v", got, want)
	}
	if got, want := shelf["Trending"], []string{"s-show", "s-dune", "s-arrival"}; !slices.Equal(got, want) {
		t.Errorf("trending %v, want %v", got, want)
	}

	ref := func(item string) string { return source.Ref{Source: e.lib, Item: item}.String() }
	for series, want := range map[string]bool{"s-show": true, "wire": false} {
		w := e.do("GET", "/api/v1/items/"+ref(series), e.ann, nil)
		expect(t, w, http.StatusOK, "")
		if got := decode[Detail](t, w).Streams; got != want {
			t.Errorf("%s detail streams %v", series, got)
		}
		w = e.do("GET", "/api/v1/series/"+ref(series)+"/seasons", e.ann, nil)
		expect(t, w, http.StatusOK, "")
		seasons := decode[Items](t, w).Items
		if len(seasons) != 1 || seasons[0].Streams != want {
			t.Fatalf("%s seasons %+v", series, seasons)
		}
		w = e.do("GET", "/api/v1/series/"+ref(series)+"/seasons/"+seasons[0].Ref+"/episodes", e.ann, nil)
		expect(t, w, http.StatusOK, "")
		eps := decode[Items](t, w).Items
		if len(eps) == 0 {
			t.Fatalf("%s: no episodes", series)
		}
		for _, ep := range eps {
			if ep.Streams != want || (want && ep.Downloadable) {
				t.Errorf("%s episode %s: streams %v downloadable %v", series, ep.Title, ep.Streams, ep.Downloadable)
			}
		}
	}
}
