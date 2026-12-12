package api

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// defaultHomeRowsJSON is the default list as the API writes it.
const defaultHomeRowsJSON = `[{"id":"continue_watching","hidden":false},{"id":"favorites","hidden":false},{"id":"ready_for_you","hidden":false},{"id":"sports_now","hidden":false},` +
	`{"id":"recent_channels","hidden":false},{"id":"favorite_channels","hidden":false},{"id":"new_films","hidden":false},{"id":"new_episodes","hidden":false},` +
	`{"id":"because_you_watched","hidden":false},{"id":"featured_lists","hidden":false},{"id":"trending_movies","hidden":false},{"id":"trending_shows","hidden":false},` +
	`{"id":"unfinished_series","hidden":false},{"id":"your_channels","hidden":false},{"id":"collections","hidden":false},{"id":"top_rated","hidden":false},` +
	`{"id":"todays_pick","hidden":false}]`

func prefRowIDs(rows []HomeRowPref) []string {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	return ids
}

func TestResolveHomeRows(t *testing.T) {
	if got := prefRowIDs(resolveHomeRows(nil)); !reflect.DeepEqual(got, defaultHomeRowIDs) {
		t.Errorf("default order %v, want %v", got, defaultHomeRowIDs)
	}

	// Unknown ids and repeats are dropped; the first of a repeat counts.
	got := resolveHomeRows([]HomeRowPref{{ID: "favorites", Hidden: true}, {ID: "from_the_future"}, {ID: "favorites"}, {ID: ""}})
	if !reflect.DeepEqual(prefRowIDs(got), defaultHomeRowIDs) || !got[homeRowIndex(got, "favorites")].Hidden {
		t.Errorf("unknown and repeated ids: %v", got)
	}
	seen := map[string]bool{}
	for _, r := range got {
		if !knownHomeRow(r.ID) || seen[r.ID] {
			t.Errorf("row %q unknown or repeated in %v", r.ID, got)
		}
		seen[r.ID] = true
	}

	// A row the saved list lacks (added in a later release) appears, visible,
	// beside its default neighbors, whatever else was moved.
	saved := []HomeRowPref{{ID: "new_episodes"}, {ID: "continue_watching"}, {ID: "ready_for_you"}, {ID: "unfinished_series", Hidden: true},
		{ID: "your_channels"}, {ID: "top_rated"}, {ID: "new_films"}}
	want := []string{"new_episodes", "because_you_watched", "featured_lists", "trending_movies", "trending_shows", "continue_watching", "favorites", "ready_for_you", "sports_now", "recent_channels", "favorite_channels", "unfinished_series", "your_channels", "collections", "top_rated", "todays_pick", "new_films"}
	got = resolveHomeRows(saved)
	if !reflect.DeepEqual(prefRowIDs(got), want) {
		t.Errorf("new row placed: %v, want %v", prefRowIDs(got), want)
	}
	if got[1].Hidden || got[2].Hidden || got[6].Hidden || got[8].Hidden || got[13].Hidden || !got[11].Hidden {
		t.Errorf("hidden flags: %v", got)
	}

	// Rows missing before the saved ones go before the nearest later one; the rest follow their default predecessor.
	got = resolveHomeRows([]HomeRowPref{{ID: "new_films"}, {ID: "ready_for_you"}})
	if want := []string{"new_films", "new_episodes", "because_you_watched", "featured_lists", "trending_movies", "trending_shows", "unfinished_series", "your_channels", "collections", "top_rated", "todays_pick", "continue_watching", "favorites", "ready_for_you", "sports_now", "recent_channels", "favorite_channels"}; !reflect.DeepEqual(prefRowIDs(got), want) {
		t.Errorf("missing first rows: %v, want %v", prefRowIDs(got), want)
	}
}

func TestHomeRowsPreference(t *testing.T) {
	e := newEnv(t)
	_, ann := e.user("ann", false)
	const path = "/api/v1/me/preferences"

	w := e.do("PATCH", path, ann, `{"home_rows": [{"id":"top_rated","hidden":true},{"id":"nope"},{"id":"top_rated"},{"id":"favorites"}]}`)
	expect(t, w, http.StatusOK, "")
	p := decode[Preferences](t, w)
	if len(p.HomeRows) != len(defaultHomeRowIDs) || p.HomeRows[0] != (HomeRowPref{ID: "top_rated", Hidden: true}) || p.HomeRows[3].ID != "favorites" {
		t.Errorf("saved rows %v", p.HomeRows)
	}
	w = e.do("GET", path, ann, nil)
	if got := decode[Preferences](t, w); !reflect.DeepEqual(got.HomeRows, p.HomeRows) {
		t.Errorf("GET rows %v, want %v", got.HomeRows, p.HomeRows)
	}

	expect(t, e.do("PATCH", path, ann, `{"home_rows": "favorites"}`), http.StatusBadRequest, "bad_request")

	// null is the default order, and nothing is stored for it.
	w = e.do("PATCH", path, ann, `{"home_rows": null}`)
	expect(t, w, http.StatusOK, "")
	if !strings.Contains(w.Body.String(), `"home_rows":`+defaultHomeRowsJSON) {
		t.Errorf("after reset: %s", w.Body)
	}
}
