//go:build unix

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/source"
)

// withKidsItems adds items to the source's catalog (replacing those with
// the same ID) and indexes it again.
func (e *kidsEnv) withKidsItems(items ...source.Item) {
	e.t.Helper()
	fakeMu.Lock()
	c := fakeData["kidslib"][""]
	fakeMu.Unlock()
	c.Items = slices.DeleteFunc(slices.Clone(c.Items), func(it source.Item) bool {
		return slices.ContainsFunc(items, func(n source.Item) bool { return n.ID == it.ID })
	})
	c.Items = append(c.Items, items...)
	setCatalog("kidslib", "", c)
	e.index()
}

// An episode or season is as allowed as every title above it and its own
// rating: the strictest decides, whichever way it is nested.
func TestKidsStrictestAncestor(t *testing.T) {
	e := newKidsEnv(t)
	e.withKidsItems(
		source.Item{ID: "mix", Kind: source.KindSeries, Title: "Mix", Category: "c1", ContentRating: "TV-Y"},
		source.Item{ID: "mix/s1", Kind: source.KindSeason, Title: "Season 1", ParentID: "mix", ContentRating: "TV-MA"},
		source.Item{ID: "mix/s1/e1", Kind: source.KindEpisode, Title: "A", ParentID: "mix/s1", SeriesID: "mix"},
		source.Item{ID: "mix/s2", Kind: source.KindSeason, Title: "Season 2", ParentID: "mix"},
		source.Item{ID: "mix/s2/e1", Kind: source.KindEpisode, Title: "B", ParentID: "mix/s2", SeriesID: "mix"},
		source.Item{ID: "mix/s2/e2", Kind: source.KindEpisode, Title: "C", ParentID: "mix/s2", SeriesID: "mix", ContentRating: "TV-MA"},
		source.Item{ID: "tough", Kind: source.KindSeries, Title: "Tough", Category: "c1", ContentRating: "TV-MA"},
		source.Item{ID: "tough/s1/e1", Kind: source.KindEpisode, Title: "D", ParentID: "tough/s1", SeriesID: "tough", ContentRating: "TV-Y"},
	)
	item := func(id string) string { return "/api/v1/items/" + source.Ref{Source: e.src, Item: id}.String() }
	for id, want := range map[string]int{
		"mix": http.StatusOK, "mix/s2": http.StatusOK, "mix/s2/e1": http.StatusOK,
		"mix/s1": http.StatusNotFound, "mix/s1/e1": http.StatusNotFound, "mix/s2/e2": http.StatusNotFound,
		"tough/s1/e1": http.StatusNotFound,
	} {
		if got := e.status(item(id), e.kid); got != want {
			t.Errorf("kid %s: %d, want %d", id, got, want)
		}
	}
	for _, id := range []string{"mix/s1", "mix/s1/e1", "tough/s1/e1"} {
		if got := e.status(item(id), e.adult); got != http.StatusOK {
			t.Errorf("adult %s: %d", id, got)
		}
	}
	// The episodes of a season they may not see are not listed either.
	seasons := "/api/v1/series/" + source.Ref{Source: e.src, Item: "mix"}.String() + "/seasons/"
	expect(t, e.do("GET", seasons+source.Ref{Source: e.src, Item: "mix/s1"}.String()+"/episodes", e.kid, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("GET", seasons+source.Ref{Source: e.src, Item: "mix/s1"}.String()+"/episodes", e.adult, nil), http.StatusOK, "")
}

// Children rated above the profile are left out of a season or episode
// list, whatever their series is rated.
func TestKidsChildListsDropRatedAbove(t *testing.T) {
	e := newKidsEnv(t)
	ctx := context.Background()
	a, err := e.svc.accessFor(ctx, e.kidID, false)
	if err != nil {
		t.Fatal(err)
	}
	v := a.sources[e.src]
	items := []source.Item{
		{ID: "x/1", Kind: source.KindEpisode, Title: "Fine", ContentRating: "TV-Y"},
		{ID: "x/2", Kind: source.KindEpisode, Title: "Unrated"},
		{ID: "x/3", Kind: source.KindEpisode, Title: "Mature", ContentRating: "TV-MA-L"},
	}
	w := httptest.NewRecorder()
	e.svc.writeChildren(w, a, v, items, false, false)
	if got := titles(decode[Items](t, w).Items); !slices.Equal(got, []string{"Fine", "Unrated"}) {
		t.Errorf("kid children %v", got)
	}
	ra, err := e.svc.accessFor(ctx, e.adultID, false)
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	e.svc.writeChildren(w, ra, ra.sources[e.src], items, false, false)
	if got := titles(decode[Items](t, w).Items); len(got) != 3 {
		t.Errorf("adult children %v", got)
	}
}

// Home's up next leaves out an episode its profile may not see, though
// its series is fine.
func TestKidsUpNextEpisodeOwnRating(t *testing.T) {
	e := newKidsEnv(t)
	e.withKidsItems(source.Item{ID: "bluey/s1/e2", Kind: source.KindEpisode, Title: "Second", Number: 2,
		ParentID: "bluey/s1", SeriesID: "bluey", ContentRating: "TV-MA-L"})
	ctx := context.Background()
	for _, id := range []string{e.kidID, e.adultID} {
		e.svc.watch.Put(ctx, id, e.blueyEp1, source.Position{Played: true})
	}
	if got := e.homeRefs(e.kid, "up_next"); len(got) != 0 {
		t.Errorf("kid up next %v", got)
	}
	if got := e.homeRefs(e.adult, "up_next"); len(got) != 1 {
		t.Errorf("adult up next %v", got)
	}
}

// A stored policy this server can't read is the strictest kids profile for
// the people it was meant for; admins are not locked out.
func TestKidsCorruptPolicyFailsClosed(t *testing.T) {
	e := newKidsEnv(t)
	if got := e.films(e.tiny); !slices.Equal(got, []string{"Bambi", "Mystery Film", "Odd Film"}) {
		t.Fatalf("tiny films before %v", got)
	}
	e.exec(`UPDATE groups SET policy = '"damaged"' WHERE id = ?`, e.tinyGroup)
	if got := e.films(e.tiny); !slices.Equal(got, []string{"Bambi"}) {
		t.Errorf("tiny films with a damaged policy %v", got)
	}
	if got := e.channels(e.tiny); len(got) != 0 {
		t.Errorf("tiny channels with a damaged policy %v", got)
	}
	if got := e.films(e.root); len(got) != 6 {
		t.Errorf("admin films %v", got)
	}
	expect(t, e.do("GET", "/api/v1/admin/groups", e.root, nil), http.StatusOK, "")
	if got := e.films(e.adult); len(got) != 6 {
		t.Errorf("adult films %v", got)
	}
	// A damaged default policy restricts those in no group (and, naming
	// no sources, gives them none).
	e.exec(`INSERT INTO settings (key, value) VALUES ('default_policy', '"damaged"') ON CONFLICT (key) DO UPDATE SET value = excluded.value`)
	if got := e.films(e.adult); len(got) != 0 {
		t.Errorf("adult films with a damaged default policy %v", got)
	}
	if got := e.films(e.root); len(got) != 6 {
		t.Errorf("admin films with a damaged default policy %v", got)
	}
}

// Category counts are what the profile may see, and a category with
// nothing for it is left out.
func TestKidsCategoryCounts(t *testing.T) {
	e := newKidsEnv(t)
	count := func(tok string) int {
		for _, c := range decode[CategoryList](t, e.do("GET", "/api/v1/categories?kind=movie", tok, nil)).Categories {
			if c.Name == "Films" {
				return c.Items
			}
		}
		return -1
	}
	if got := count(e.adult); got != 6 {
		t.Errorf("adult count %d", got)
	}
	if got := count(e.kid); got != 2 {
		t.Errorf("kid count %d", got)
	}
	e.exec(`UPDATE groups SET policy = ? WHERE id = ?`, `{"kids":{"max_age":0,"allow_unrated":false}}`, e.kidsGroup)
	if got := count(e.kid); got != 1 {
		t.Errorf("max age 0 count %d", got)
	}
	e.withKidsItems(kidsFilm("bambi", "Bambi", "R"))
	if got := count(e.kid); got != -1 {
		t.Errorf("a category with nothing for them is listed (%d)", got)
	}
}

// Local trailers can't be played by a profile: Detail offers none.
func TestKidsNoLocalTrailers(t *testing.T) {
	e := newKidsEnv(t)
	fakeMu.Lock()
	fakeExtras["bambi"] = source.Detail{LocalTrailers: []source.Trailer{{ID: "t1", Title: "Teaser"}}}
	fakeMu.Unlock()
	d := func(tok string) Detail {
		w := e.do("GET", "/api/v1/items/"+e.bambi.String(), tok, nil)
		expect(t, w, http.StatusOK, "")
		return decode[Detail](t, w)
	}
	if n := len(d(e.adult).LocalTrailers); n != 1 {
		t.Errorf("adult trailers %d", n)
	}
	if n := len(d(e.kid).LocalTrailers); n != 0 {
		t.Errorf("kid trailers %d", n)
	}
}

func TestKidsScopeKeyIgnoresOrder(t *testing.T) {
	a := &access{catalog: catalog.Access{Kids: &catalog.Restriction{MaxAge: 7, LiveCategories: []string{"News", "kids"}}}}
	b := &access{catalog: catalog.Access{Kids: &catalog.Restriction{MaxAge: 7, LiveCategories: []string{"KIDS", "news"}}}}
	if a.scopeKids() != b.scopeKids() {
		t.Errorf("%q != %q", a.scopeKids(), b.scopeKids())
	}
}

// A recording on a channel the profile doesn't list can't be marked
// played or favorited, like it can't be opened.
func TestKidsRecordingStateFollowsChannel(t *testing.T) {
	x := newDVRFixture(t)
	x.record(x.bob, x.news, x.evening, nil)
	x.d.SetStatus(1, "completed", 5000)
	x.sync()
	var item string
	for _, rec := range x.list(x.bob, "finished") {
		item = rec.Item
	}
	if item == "" {
		t.Fatal("no finished recording")
	}
	gid := decode[Group](t, x.do("POST", "/api/v1/admin/groups", x.root, map[string]any{"name": "kids", "policy": map[string]any{
		"kids": map[string]any{"max_age": 18, "allow_unrated": true, "live_categories": []string{"tv"}}}})).ID
	expect(t, x.do("PUT", "/api/v1/admin/groups/"+gid+"/members/"+x.annID, x.root, nil), http.StatusOK, "")
	path := "/api/v1/items/" + item
	expect(t, x.do("PUT", path+"/played", x.ann, nil), http.StatusNoContent, "")
	expect(t, x.do("PUT", path+"/favorite", x.ann, nil), http.StatusNoContent, "")
	expect(t, x.do("PATCH", "/api/v1/admin/groups/"+gid, x.root, map[string]any{"policy": map[string]any{
		"kids": map[string]any{"max_age": 18, "allow_unrated": true, "live_categories": []string{"Sports"}}}}), http.StatusOK, "")
	expect(t, x.do("PUT", path+"/played", x.ann, nil), http.StatusNotFound, "not_found")
	expect(t, x.do("PUT", path+"/favorite", x.ann, nil), http.StatusNotFound, "not_found")
	expect(t, x.do("PUT", path+"/played", x.bob, nil), http.StatusNoContent, "")
}
