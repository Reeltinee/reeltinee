package api

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Home's rows for the owner's 2026-12-01 layout ("A + favourites, top rated"): Start a series, Top rated you
// haven't seen, and recently added split into New films and New episodes.

func homeRowItems(t *testing.T, e *landingEnv, id string) []HomeItem {
	t.Helper()
	for _, r := range decode[Home](t, e.do("GET", "/api/v1/home", e.ann, nil)).Rows {
		if r.ID == id {
			return r.Items
		}
	}
	t.Fatalf("no %s row", id)
	return nil
}

func homeTitles(items []HomeItem) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.Title)
	}
	return out
}

func series(id, title string, rating float64) source.Item {
	return source.Item{ID: id, Kind: source.KindSeries, Title: title, Rating: rating}
}

// newHomeRowsEnv is ann's library with films and series, rated and not,
// added a day apart in this order, and an IPTV source with a better rated
// film and series she doesn't own.
func newHomeRowsEnv(t *testing.T) *landingEnv {
	t.Helper()
	e := newLandingEnv(t)
	day := func(d int) time.Time { return time.Date(2026, 11, d, 0, 0, 0, 0, time.UTC) }
	added := func(it source.Item, d int) source.Item { it.Added = day(d); return it }
	setCatalog("landlib", "acc-ann", source.Catalog{Items: []source.Item{
		added(rated(film("heat", "Heat", 1995, "949"), 8.3, ""), 1),
		added(rated(film("ronin", "Ronin", 1998, ""), 7.2, ""), 2),
		added(film("up", "Up", 2009, ""), 3),
		added(series("wire", "The Wire", 9.3), 4),
		added(series("sopranos", "The Sopranos", 9.2), 5),
		added(series("rome", "Rome", 8.9), 6),
		added(series("deadwood", "Deadwood", 8.6), 7),
		added(series("oz", "Oz", 0), 8),
	}})
	setCatalog("landiptv", "", source.Catalog{Items: []source.Item{
		added(rated(film("i-thief", "Thief", 1981, ""), 9.0, ""), 9),
		added(series("lost", "Lost", 9.5), 10),
	}})
	e.index()
	return e
}

// played marks the library's item played for ann, as the apps do, which
// drops the kept list of what she watched there.
func (e *landingEnv) played(item string) {
	e.t.Helper()
	expect(e.t, e.do("PUT", "/api/v1/items/"+source.Ref{Source: e.lib, Item: item}.String()+"/played", e.ann, nil), http.StatusNoContent, "")
}

// Top rated you haven't seen: the best rated films, less those the viewer
// finished (here at her library) or started; unrated ones are left out.
func TestHomeTopRatedUnwatched(t *testing.T) {
	e := newHomeRowsEnv(t)
	if got := homeTitles(homeRowItems(t, e, "top_rated")); !slices.Equal(got, []string{"Thief", "Heat", "Ronin"}) {
		t.Fatalf("top rated %v", got)
	}
	fakeMu.Lock()
	fakeWatched["landlib/acc-ann"] = []string{"heat"}
	fakeMu.Unlock()
	e.played("heat")
	if got := homeTitles(homeRowItems(t, e, "top_rated")); !slices.Equal(got, []string{"Thief", "Ronin"}) {
		t.Errorf("top rated after watching Heat %v", got)
	}
}

// Start a series: series from the viewer's libraries, best rated first,
// rated only, less those finished, in up_next or in continue_watching.
func TestHomeStartSeries(t *testing.T) {
	e := newHomeRowsEnv(t)
	if got := homeTitles(homeRowItems(t, e, "start_series")); !slices.Equal(got, []string{"The Wire", "The Sopranos", "Rome", "Deadwood"}) {
		t.Fatalf("start a series %v", got)
	}
	fakeMu.Lock()
	fakeWatched["landlib/acc-ann"] = []string{"sopranos"}
	fakeNextUp["landlib/acc-ann"] = []source.NextUp{{Item: source.Item{ID: "w-e2", Kind: source.KindEpisode, Title: "The Detail", Number: 2},
		SeriesID: "wire", SeriesTitle: "The Wire", Season: 1}}
	fakeMu.Unlock()
	e.played("sopranos")
	got := homeRowItems(t, e, "start_series")
	if !slices.Equal(homeTitles(got), []string{"Rome", "Deadwood"}) {
		t.Fatalf("start a series with The Wire in progress and The Sopranos finished %v", homeTitles(got))
	}
	if got[0].Kind != "series" || got[0].Rating != 8.9 || !got[0].Owned {
		t.Errorf("rome %+v", got[0])
	}
}

// New films and New episodes split recently_added by kind, newest first.
func TestHomeNewFilmsAndSeries(t *testing.T) {
	e := newHomeRowsEnv(t)
	if got := homeTitles(homeRowItems(t, e, "new_films")); !slices.Equal(got, []string{"Thief", "Up", "Ronin", "Heat"}) {
		t.Errorf("new films %v", got)
	}
	if got := homeTitles(homeRowItems(t, e, "new_series")); !slices.Equal(got, []string{"Lost", "Oz", "Deadwood", "Rome", "The Sopranos", "The Wire"}) {
		t.Errorf("new episodes %v", got)
	}
}
