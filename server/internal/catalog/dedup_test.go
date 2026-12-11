package catalog

import (
	"context"
	"database/sql"
	"errors"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// dedupFixture is a Jellyfin-like library (per user, provider IDs on
// everything) and an Xtream-like IPTV source (shared, IDs on a few items,
// country prefixes and years in titles).
func dedupFixture(t *testing.T) (*Catalog, Access) {
	j, x := jellyfin("jf"), xtream("xt")
	j.set("ana", source.Catalog{Items: []source.Item{
		movie("j-matrix", "The Matrix", 1999, "tmdb", "603", "imdb", "tt0133093"),
		movie("j-alien", "Alien", 1979, "tmdb", "348", "imdb", "tt0078748"),
		movie("j-heat", "Heat", 1995, "tmdb", "949"),
		movie("j-twin1", "Twins", 2002, "tmdb", "1001"),
		movie("j-twin2", "Twins", 2002, "tmdb", "1002"),
		movie("j-solaris", "Solaris", 2002, "tmdb", "2103"),
		movie("j-ronin", "Ronin", 1998, "tmdb", "8195"),
		{ID: "j-lost", Kind: source.KindSeries, Title: "Lost", Year: 2004, ProviderIDs: source.ProviderIDs{"tvdb": "73739", "tmdb": "4607"}},
	}})
	x.set("", source.Catalog{Items: []source.Item{
		movie("x-matrix", "EN - The Matrix (1999)", 0, "tmdb", "603"),                                                    // TMDB match
		movie("x-alien", "EN - Alien", 1979, "imdb", "tt0078748"),                                                        // IMDb match
		movie("x-heat", "UK | Heat (1995)", 0),                                                                           // title and year
		movie("x-twins", "EN - Twins (2002)", 0),                                                                         // two library films of that name: unsure
		movie("x-solaris", "EN - Solaris", 0),                                                                            // no year: never merged
		movie("x-solaris-fr", "FR - Solaris (2002)", 0, "tmdb", "2103"),                                                  // a second language of one film
		movie("x-solaris-de", "DE - Solaris (2002)", 0, "tmdb", "2103"),                                                  // and a third
		movie("x-ronin", "Ronin (1998)", 0, "tmdb", "9999"),                                                              // a different TMDB ID: not merged
		movie("x-only", "EN - Nobody Else (2010)", 0),                                                                    // only here
		{ID: "x-603", Kind: source.KindSeries, Title: "Matrix Animated", ProviderIDs: source.ProviderIDs{"tmdb": "603"}}, // a series is never a film
		{ID: "x-lost", Kind: source.KindSeries, Title: "EN - Lost (2004)", ProviderIDs: source.ProviderIDs{"tvdb": "73739"}},
	}})
	c, _ := setup(t, j, x)
	view := ViewKey(map[string]string{"libraries": "all"})
	mustIndex(t, c, j, View{view, source.Viewer{UserID: "u1", Account: "ana"}})
	mustIndex(t, c, x)
	return c, Access{Scopes: []Scope{{"xt", ""}, {"jf", view}}}
}

// listed maps each listed item to its other copies.
func listed(t *testing.T, c *Catalog, kind source.ItemKind, o ListOptions) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, e := range listAll(t, c, kind, o) {
		var also []string
		for _, k := range e.AlsoIn {
			also = append(also, k.SourceID+"/"+k.ItemID)
		}
		out[e.Key.SourceID+"/"+e.Key.ItemID] = also
	}
	return out
}

func TestDedupLibraryWins(t *testing.T) {
	c, a := dedupFixture(t)
	got := listed(t, c, source.KindMovie, ListOptions{Access: a})
	want := map[string][]string{
		"jf/j-matrix":  {"xt/x-matrix"},
		"jf/j-alien":   {"xt/x-alien"},
		"jf/j-heat":    {"xt/x-heat"},
		"jf/j-twin1":   nil,
		"jf/j-twin2":   nil,
		"xt/x-twins":   nil,
		"jf/j-solaris": {"xt/x-solaris-de", "xt/x-solaris-fr"},
		"xt/x-solaris": nil,
		"jf/j-ronin":   nil,
		"xt/x-ronin":   nil,
		"xt/x-only":    nil,
	}
	checkListed(t, "default", got, want)

	series := listed(t, c, source.KindSeries, ListOptions{Access: a})
	checkListed(t, "series", series, map[string][]string{"jf/j-lost": {"xt/x-lost"}, "xt/x-603": nil})
}

func checkListed(t *testing.T, name string, got, want map[string][]string) {
	t.Helper()
	for k, w := range want {
		g, ok := got[k]
		if !ok {
			t.Errorf("%s: %s not listed", name, k)
		} else if !slices.Equal(g, w) {
			t.Errorf("%s: %s also in %v, want %v", name, k, g, w)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("%s: %s listed", name, k)
		}
	}
}

func TestDedupPreferenceAndProgress(t *testing.T) {
	c, a := dedupFixture(t)
	jfView := a.Scopes[1].ViewKey

	// The server prefers IPTV.
	pa := a
	pa.Prefer = []string{"xtream", "jellyfin"}
	got := listed(t, c, source.KindMovie, ListOptions{Access: pa})
	if _, ok := got["xt/x-matrix"]; !ok {
		t.Errorf("preferred IPTV copy not listed: %v", got)
	}
	if also := got["xt/x-solaris-fr"]; !slices.Equal(also, []string{"xt/x-solaris-de", "jf/j-solaris"}) {
		t.Errorf("both IPTV languages listed, library copy in AlsoIn: %v", also)
	}
	if _, ok := got["xt/x-solaris-de"]; !ok {
		t.Error("an IPTV language copy hidden by its sibling")
	}

	// The person is part way through the IPTV copy of Heat: it wins for
	// them, whatever the preference.
	pr := a
	pr.Progress = []source.Ref{{Source: "xt", Item: "x-heat"}}
	got = listed(t, c, source.KindMovie, ListOptions{Access: pr})
	if also, ok := got["xt/x-heat"]; !ok || !slices.Equal(also, []string{"jf/j-heat"}) {
		t.Errorf("copy in progress: %v", got)
	}
	if _, ok := got["jf/j-matrix"]; !ok {
		t.Error("progress elsewhere changed another film's winner")
	}

	// Progress on one IPTV language hides the other for them.
	pr.Progress = []source.Ref{{Source: "xt", Item: "x-solaris-fr"}}
	got = listed(t, c, source.KindMovie, ListOptions{Access: pr})
	if also := got["xt/x-solaris-fr"]; !slices.Equal(also, []string{"jf/j-solaris", "xt/x-solaris-de"}) {
		t.Errorf("progress copy also in %v", also)
	}
	if _, ok := got["xt/x-solaris-de"]; ok {
		t.Error("the other language is still listed")
	}

	// Get and Search agree.
	e, err := c.Get(context.Background(), a, ItemKey{"jf", jfView, "j-matrix"})
	if err != nil || len(e.AlsoIn) != 1 || e.AlsoIn[0].ItemID != "x-matrix" {
		t.Errorf("Get %v %v", e.AlsoIn, err)
	}
	s, _ := c.Search(context.Background(), "matrix", a, []source.ItemKind{source.KindMovie}, 0)
	if !slices.Equal(ids(s), []string{"jf/j-matrix"}) {
		t.Errorf("search %v", ids(s))
	}
	s, _ = c.Search(context.Background(), "heat", pr, nil, 0)
	if !slices.Equal(ids(s), []string{"jf/j-heat"}) {
		t.Errorf("search with progress elsewhere %v", ids(s))
	}
}

func TestDedupOnlyWithinScopes(t *testing.T) {
	c, a := dedupFixture(t)
	only := Access{Scopes: a.Scopes[:1]}
	got := listed(t, c, source.KindMovie, ListOptions{Access: only})
	if also, ok := got["xt/x-matrix"]; !ok || also != nil {
		t.Errorf("without the library, the IPTV copy is listed alone: %v", got)
	}
}

func TestCategoryListsEveryCopy(t *testing.T) {
	ctx := context.Background()
	j, x := jellyfin("jf"), xtream("xt")
	j.set("", source.Catalog{Items: []source.Item{movie("j1", "Heat", 1995, "tmdb", "949")}})
	m := movie("x1", "Heat", 1995, "tmdb", "949")
	m.Category = "crime"
	x.set("", source.Catalog{Items: []source.Item{m}})
	c, _ := setup(t, j, x)
	mustIndex(t, c, j, View{Key: "v"})
	mustIndex(t, c, x)
	a := Access{Scopes: []Scope{{"jf", "v"}, {"xt", ""}}}
	p, err := c.Movies(ctx, ListOptions{Access: a, Category: CategoryRef{"xt", "crime"}})
	if err != nil || !slices.Equal(ids(p.Items), []string{"xt/x1"}) || len(p.Items[0].AlsoIn) != 1 {
		t.Errorf("category %v %v", p.Items, err)
	}
}

func TestRegroupWhenAnotherSourceChanges(t *testing.T) {
	ctx := context.Background()
	j, x := jellyfin("jf"), xtream("xt")
	j.set("", source.Catalog{Items: []source.Item{movie("j1", "Heat", 1995, "tmdb", "949")}})
	x.set("", source.Catalog{Items: []source.Item{movie("x1", "Heat (1995)", 0)}})
	c, st := setup(t, j, x)
	mustIndex(t, c, j, View{Key: "v"})
	mustIndex(t, c, x)
	a := Access{Scopes: []Scope{{"jf", "v"}, {"xt", ""}}}
	if got := listed(t, c, source.KindMovie, ListOptions{Access: a}); len(got) != 1 {
		t.Fatalf("not merged: %v", got)
	}
	// The IPTV copy goes; the library copy is alone again.
	x.set("", source.Catalog{})
	mustIndex(t, c, x)
	var dup int
	st.R.QueryRow(`SELECT dup FROM catalog_items WHERE item_id = 'j1'`).Scan(&dup)
	if dup != 0 {
		t.Error("a film left alone is still marked as having copies")
	}
	// It comes back under another title, matched by IMDb ID: indexing the
	// IPTV source regroups the library's row too.
	x.set("", source.Catalog{Items: []source.Item{movie("x2", "EN - Heat", 1995, "imdb", "tt0113277")}})
	j.set("", source.Catalog{Items: []source.Item{movie("j1", "Heat", 1995, "tmdb", "949", "imdb", "tt0113277")}})
	mustIndex(t, c, j, View{Key: "v"})
	mustIndex(t, c, x)
	e, err := c.Get(ctx, a, ItemKey{"jf", "v", "j1"})
	if err != nil || len(e.AlsoIn) != 1 || e.AlsoIn[0].ItemID != "x2" {
		t.Errorf("regrouped: %v %v", e.AlsoIn, err)
	}
}

func TestPagingWithDedup(t *testing.T) {
	c, a := dedupFixture(t)
	whole := ids(listAll(t, c, source.KindMovie, ListOptions{Access: a, Limit: 500}))
	for _, sort := range []Sort{SortTitle, SortYear, SortAdded} {
		want := ids(listAll(t, c, source.KindMovie, ListOptions{Access: a, Sort: sort, Limit: 500}))
		got := ids(listAll(t, c, source.KindMovie, ListOptions{Access: a, Sort: sort, Limit: 1}))
		if !slices.Equal(got, want) || len(got) != len(whole) {
			t.Errorf("sort %s: pages of one %v, one page %v", sort, got, want)
		}
	}
}

func TestTitleKey(t *testing.T) {
	for _, tc := range []struct {
		title string
		year  int
		key   string
	}{
		{"EN - The Matrix (1999)", 0, "the matrix|1999"},
		{"The Matrix", 1999, "the matrix|1999"},
		{"UK | Heat (1995)", 0, "heat|1995"},
		{"FRA: Amélie", 2001, "am lie|2001"},
		{"Se7en!", 1995, "se7en|1995"},
		{"Heat (1995)", 1996, "heat|1996"}, // the item's year wins
		{"uk - lowercase prefix", 2000, "uk lowercase prefix|2000"},
		{"No Year", 0, ""},
		{"(1999)", 0, ""},
	} {
		got, ok := titleKey(tc.title, tc.year)
		if got != tc.key || ok != (tc.key != "") {
			t.Errorf("titleKey(%q, %d) = %q, %v; want %q", tc.title, tc.year, got, ok, tc.key)
		}
	}
	if got := sortTitle("EN - The Matrix"); got != "matrix" {
		t.Errorf("sortTitle %q", got)
	}
}

func TestGroupingIgnoresOrder(t *testing.T) {
	mk := func(src, id, tmdb, imdb, title string) *member {
		m := &member{key: ItemKey{SourceID: src, ItemID: id}, kind: source.KindMovie}
		m.ids[0], m.ids[1] = tmdb, imdb
		m.title, _ = titleKey(title, 0)
		return m
	}
	base := []*member{
		mk("a", "1", "603", "tt1", "Matrix (1999)"),
		mk("b", "1", "", "tt1", ""),
		mk("c", "1", "603", "", ""),
		mk("d", "1", "", "", "Matrix (1999)"),
		mk("e", "1", "604", "tt1", ""), // shares IMDb, conflicting TMDB
		mk("f", "1", "", "", "Other (2000)"),
	}
	first := group(slices.Clone(base))
	for range 50 {
		shuffled := slices.Clone(base)
		rand.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		if got := group(shuffled); !mapsEqual(got, first) {
			t.Fatalf("order changed the groups:\n%v\n%v", got, first)
		}
	}
	k := func(src string) assignment { return first[ItemKey{SourceID: src, ItemID: "1"}] }
	for _, src := range []string{"b", "c", "d"} {
		if k(src) != k("a") {
			t.Errorf("%s not grouped with a: %v %v", src, k(src), k("a"))
		}
	}
	if k("e") == k("a") || k("e").dup || k("f").dup {
		t.Errorf("e %v f %v", k("e"), k("f"))
	}
}

func mapsEqual(a, b map[ItemKey]assignment) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// library is a shared source that is a media server's library (as Plex is).
type library struct{ *fakeSource }

func (library) Library() bool { return true }

func TestDedupSharedLibraryWins(t *testing.T) {
	for _, lib := range []bool{true, false} {
		// The IPTV source's ID sorts first, so only the library rank can
		// make the other copy win.
		x, p := xtream("aa"), &fakeSource{id: "zz", kind: "plex", identity: source.Shared,
			caps: []source.Capability{source.Movies, source.Series, source.Play}, catalogs: map[string]source.Catalog{}}
		x.set("", source.Catalog{Items: []source.Item{movie("x-matrix", "EN - The Matrix (1999)", 0, "tmdb", "603")}})
		p.set("", source.Catalog{Items: []source.Item{movie("p-matrix", "The Matrix", 1999, "tmdb", "603", "imdb", "tt0133093")}})
		c, _ := setup(t, x, p)
		var ps source.Source = p
		if lib {
			ps = library{p}
		}
		if source.IsLibrary(ps) != lib {
			t.Fatal("IsLibrary")
		}
		mustIndex(t, c, x)
		mustIndex(t, c, ps)
		got := listed(t, c, source.KindMovie, ListOptions{Access: Access{Scopes: []Scope{{"aa", ""}, {"zz", ""}}}})
		want := map[string][]string{"aa/x-matrix": {"zz/p-matrix"}}
		if lib {
			want = map[string][]string{"zz/p-matrix": {"aa/x-matrix"}}
		}
		checkListed(t, "library "+strconv.FormatBool(lib), got, want)
	}
}

// A local file beats a relayed stream (a Gelato item) of the same title:
// in the same Jellyfin view, where copies would otherwise all be listed,
// and in another source of equal preference whose ID sorts first. Progress
// still wins.
func TestDedupLocalBeatsRemote(t *testing.T) {
	remote := func(it source.Item) source.Item { it.Remote = true; return it }
	g, j := jellyfin("aa"), jellyfin("jf")
	j.set("ana", source.Catalog{Items: []source.Item{
		movie("j-heat", "Heat", 1995, "tmdb", "949"),
		remote(movie("j-heat-g", "Heat", 1995, "tmdb", "949")),
		remote(movie("j-heat2-g", "Heat 2", 2027, "imdb", "tt9999999")),
	}})
	g.set("ana", source.Catalog{Items: []source.Item{
		remote(movie("g-heat", "Heat", 1995, "tmdb", "949")),
	}})
	c, _ := setup(t, g, j)
	view := ViewKey(map[string]string{"libraries": "all"})
	ana := source.Viewer{UserID: "u1", Account: "ana"}
	mustIndex(t, c, j, View{view, ana})
	mustIndex(t, c, g, View{view, ana})
	a := Access{Scopes: []Scope{{"aa", view}, {"jf", view}}}

	got := listed(t, c, source.KindMovie, ListOptions{Access: a})
	checkListed(t, "default", got, map[string][]string{
		"jf/j-heat":    {"aa/g-heat", "jf/j-heat-g"},
		"jf/j-heat2-g": nil, // only a stream: still listed
	})
	s, _ := c.Search(context.Background(), "heat", a, nil, 0)
	if !slices.Equal(ids(s), []string{"jf/j-heat", "jf/j-heat2-g"}) {
		t.Errorf("search %v", ids(s))
	}

	pr := a
	pr.Progress = []source.Ref{{Source: "jf", Item: "j-heat-g"}}
	got = listed(t, c, source.KindMovie, ListOptions{Access: pr})
	if _, ok := got["jf/j-heat-g"]; !ok {
		t.Errorf("the stream in progress isn't listed: %v", got)
	}
	if _, ok := got["jf/j-heat"]; ok {
		t.Errorf("the local copy is listed beside the one in progress: %v", got)
	}
}

func TestRemoteInRowHash(t *testing.T) {
	r := buildRows(Scope{SourceID: "j"}, []source.Item{movie("m", "Heat", 1995)}, []source.ItemKind{source.KindMovie}, 0)[0]
	rem := *r
	rem.remote = true
	if r.contentHash() == rem.contentHash() {
		t.Error("remote isn't in the row hash")
	}
}

// HasCopy matches provider IDs as dedup groups do, within the caller's
// scopes and the kind.
func TestHasCopy(t *testing.T) {
	c, a := dedupFixture(t)
	ctx := context.Background()
	ids := func(kv ...string) source.ProviderIDs {
		m := source.ProviderIDs{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	for _, tc := range []struct {
		name string
		a    Access
		kind source.ItemKind
		ids  source.ProviderIDs
		want bool
	}{
		{"tmdb", a, source.KindMovie, ids("tmdb", "603"), true},
		{"tmdb with leading zeros", a, source.KindMovie, ids("tmdb", "0603"), true},
		{"imdb only", a, source.KindMovie, ids("imdb", "TT0078748"), true},
		{"tmdb decides over imdb", a, source.KindMovie, ids("tmdb", "1", "imdb", "tt0133093"), false},
		{"imdb where the copy has no tmdb", a, source.KindMovie, ids("tmdb", "1", "imdb", "tt0078748"), true},
		{"tvdb", a, source.KindSeries, ids("tvdb", "73739"), true},
		{"another kind", a, source.KindSeries, ids("tmdb", "348"), false},
		{"unknown", a, source.KindMovie, ids("tmdb", "424242"), false},
		{"no ids", a, source.KindMovie, nil, false},
		{"outside the scopes", Access{Scopes: a.Scopes[:1]}, source.KindMovie, ids("tmdb", "348"), false},
	} {
		got, err := c.HasCopy(ctx, tc.a, tc.kind, tc.ids)
		if err != nil || got != tc.want {
			t.Errorf("%s: %v %v", tc.name, got, err)
		}
		// Copy finds what HasCopy does, as the listings show it.
		e, err := c.Copy(ctx, tc.a, tc.kind, tc.ids)
		switch {
		case tc.want && err != nil:
			t.Errorf("%s: Copy: %v", tc.name, err)
		case tc.want && e.Kind != tc.kind:
			t.Errorf("%s: Copy found %+v", tc.name, e)
		case !tc.want && !errors.Is(err, ErrNotFound):
			t.Errorf("%s: Copy: %+v, %v; want not found", tc.name, e, err)
		}
		if tc.want {
			// It is the copy the listings show: no copy of the caller's
			// is preferred to it.
			if _, err := c.Get(ctx, tc.a, e.Key); err != nil {
				t.Errorf("%s: Copy's entry %v: %v", tc.name, e.Key, err)
			}
		}
	}
}

// HasTitle matches a title and year as the dedup groups' title fallback
// does, within the caller's scopes, and never without a year.
func TestHasTitle(t *testing.T) {
	c, a := dedupFixture(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		a     Access
		kind  source.ItemKind
		title string
		year  int
		want  bool
	}{
		{"same title and year", a, source.KindMovie, "The Matrix", 1999, true},
		{"case and punctuation", a, source.KindMovie, "the matrix!", 1999, true},
		{"year in the title", a, source.KindMovie, "Heat (1995)", 0, true},
		{"a row's year in its title", a, source.KindMovie, "Nobody Else", 2010, true},
		{"another year", a, source.KindMovie, "The Matrix", 2003, false},
		{"no year", a, source.KindMovie, "The Matrix", 0, false},
		{"a row with no year", a, source.KindMovie, "Solaris", 2002, true}, // the library's has one
		{"another kind", a, source.KindSeries, "Heat", 1995, false},
		{"a series", a, source.KindSeries, "Lost", 2004, true},
		{"unknown", a, source.KindMovie, "Thief", 1981, false},
		{"outside the scopes", Access{Scopes: a.Scopes[1:]}, source.KindMovie, "Nobody Else", 2010, false},
		{"inside the scopes", Access{Scopes: a.Scopes[:1]}, source.KindMovie, "Nobody Else", 2010, true},
		{"no scopes", Access{}, source.KindMovie, "The Matrix", 1999, false},
	} {
		got, err := c.HasTitle(ctx, tc.a, tc.kind, tc.title, tc.year)
		if err != nil || got != tc.want {
			t.Errorf("%s: %v %v", tc.name, got, err)
		}
	}
}

// HasTitle is a lookup on the per-view year index, not a scan.
func TestHasTitlePlan(t *testing.T) {
	c, a := dedupFixture(t)
	if c.st.Postgres {
		t.Skip("SQLite's query plan")
	}
	rows, err := c.st.R.QueryContext(context.Background(), `EXPLAIN QUERY PLAN `+hasTitleSQL,
		append(accessArgs(a), sql.Named("kind", "movie"), sql.Named("year", 1999), sql.Named("inTitle", "%(1999)%"))...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	got := strings.Join(plan, "\n")
	if !strings.Contains(got, "SEARCH i USING INDEX catalog_items_year") || strings.Contains(got, "SCAN i") {
		t.Errorf("plan:\n%s", got)
	}
}
