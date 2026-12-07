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
