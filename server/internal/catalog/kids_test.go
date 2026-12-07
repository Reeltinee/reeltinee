package catalog

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

func rated(it source.Item, rating string) source.Item {
	it.ContentRating = rating
	return it
}

// kidsFixture is a library whose Matrix is rated R and an IPTV source with
// the same film unrated, so the better copy is one a kids profile can't
// see, and films of other ratings, two series and live channels.
func kidsFixture(t *testing.T) (*Catalog, Access) {
	j, x := jellyfin("jf"), xtream("xt")
	view := ViewKey(map[string]string{"libraries": "all"})
	j.set("ana", source.Catalog{Items: []source.Item{
		rated(movie("j-matrix", "The Matrix", 1999, "tmdb", "603"), "R"),
		rated(movie("j-up", "Up", 2009, "tmdb", "14160"), "PG"),
		rated(movie("j-heat", "Heat", 1995, "tmdb", "949"), "TV-MA"),
		{ID: "j-bluey", Kind: source.KindSeries, Title: "Bluey", ProviderIDs: source.ProviderIDs{"tvdb": "1"}, ContentRating: "TV-Y"},
	}})
	x.set("", source.Catalog{
		Categories: []source.Category{{ID: "k", Kind: source.KindChannel, Name: "Kids TV"}, {ID: "n", Kind: source.KindChannel, Name: "News"}},
		Items: []source.Item{
			movie("x-matrix", "EN - The Matrix (1999)", 0, "tmdb", "603"),
			rated(movie("x-up", "EN - Up (2009)", 0, "tmdb", "14160"), "G"),
			movie("x-lone", "Lone Film", 2001),
			{ID: "x-ch1", Kind: source.KindChannel, Title: "Cartoons", Category: "k", Number: 101},
			{ID: "x-ch2", Kind: source.KindChannel, Title: "Headlines", Category: "n", Number: 102},
		}})
	c, _ := setup(t, j, x)
	mustIndex(t, c, j, View{view, source.Viewer{UserID: "u1", Account: "ana"}})
	mustIndex(t, c, x)
	return c, Access{Scopes: []Scope{{"xt", ""}, {"jf", view}}}
}

func TestRestrictedQueries(t *testing.T) {
	ctx := context.Background()
	c, all := kidsFixture(t)
	kid := all
	kid.Kids = &Restriction{MaxAge: 10, AllowUnrated: false, LiveCategories: []string{"kids tv"}}
	lax := all
	lax.Kids = &Restriction{MaxAge: 10, AllowUnrated: true}

	list := func(a Access, kind source.ItemKind) []string {
		got := ids(listAll(t, c, kind, ListOptions{Access: a, Sort: SortTitle}))
		slices.Sort(got)
		return got
	}
	if got := list(all, source.KindMovie); len(got) != 4 {
		t.Fatalf("unrestricted %v", got)
	}
	// The library's R copy is hidden; the IPTV copy isn't rated, and a kid who
	// doesn't take unrated films has neither. Up is the library's PG copy
	// (G on IPTV is its own, hidden by the library's better one).
	if got := list(kid, source.KindMovie); !slices.Equal(got, []string{"jf/j-up"}) {
		t.Errorf("kid films %v", got)
	}
	// With unrated allowed, a better copy they can't see doesn't hide the
	// one they can.
	if got := list(lax, source.KindMovie); !slices.Equal(got, []string{"jf/j-up", "xt/x-lone", "xt/x-matrix"}) {
		t.Errorf("lax films %v", got)
	}
	if got := list(kid, source.KindSeries); !slices.Equal(got, []string{"jf/j-bluey"}) {
		t.Errorf("kid series %v", got)
	}
	if got := list(kid, source.KindChannel); !slices.Equal(got, []string{"xt/x-ch1"}) {
		t.Errorf("kid channels %v", got)
	}
	// No categories, no live TV.
	none := kid
	none.Kids = &Restriction{MaxAge: 18, AllowUnrated: true}
	if got := list(none, source.KindChannel); len(got) != 0 {
		t.Errorf("channels with no categories %v", got)
	}
	// A listed copy names only the other copies they may see.
	for _, e := range listAll(t, c, source.KindMovie, ListOptions{Access: lax}) {
		if e.Key.ItemID == "j-up" && len(e.AlsoIn) != 1 {
			t.Errorf("up also in %v", e.AlsoIn)
		}
		if e.Key.ItemID == "x-matrix" && len(e.AlsoIn) != 0 {
			t.Errorf("matrix also in %v", e.AlsoIn)
		}
	}

	// Search, in a ranked and a prefix query.
	for _, tc := range []struct {
		q    string
		a    Access
		want int
	}{{"matrix", all, 1}, {"matrix", kid, 0}, {"matrix", lax, 1}, {"heat", kid, 0}, {"heat", all, 1}, {"bluey", kid, 1}, {"lone", kid, 0}, {"lone", lax, 1},
		{"cartoons", kid, 1}, {"headlines", kid, 0}, {"headlines", all, 1}} {
		es, err := c.Search(ctx, tc.q, tc.a, nil, 10)
		if err != nil || len(es) != tc.want {
			t.Errorf("search %q: %v %v", tc.q, ids(es), err)
		}
	}
	// Get: a forbidden item is not found.
	jf := all.Scopes[1]
	for _, tc := range []struct {
		a    Access
		item string
		ok   bool
	}{{kid, "j-up", true}, {kid, "j-matrix", false}, {kid, "j-heat", false}, {all, "j-matrix", true}, {lax, "j-matrix", false}} {
		_, err := c.Get(ctx, tc.a, ItemKey{jf.SourceID, jf.ViewKey, tc.item})
		if (err == nil) != tc.ok {
			t.Errorf("get %s: %v", tc.item, err)
		}
		known, allowed, err := c.Allowed(ctx, tc.a, ItemKey{jf.SourceID, jf.ViewKey, tc.item})
		if err != nil || !known || allowed != tc.ok {
			t.Errorf("allowed %s: %v %v %v", tc.item, known, allowed, err)
		}
	}
	if known, _, _ := c.Allowed(ctx, kid, ItemKey{jf.SourceID, jf.ViewKey, "no-such"}); known {
		t.Error("an item that isn't indexed is known")
	}
	if known, _, _ := c.Allowed(ctx, Access{Scopes: nil, Kids: kid.Kids}, ItemKey{jf.SourceID, jf.ViewKey, "j-up"}); known {
		t.Error("an item outside the scopes is known")
	}
	// Copies and titles of what they can't see are not there to match.
	if has, err := c.HasCopy(ctx, kid, source.KindMovie, source.ProviderIDs{"tmdb": "603"}); has || err != nil {
		t.Errorf("HasCopy of the R film %v %v", has, err)
	}
	if has, err := c.HasCopy(ctx, all, source.KindMovie, source.ProviderIDs{"tmdb": "603"}); !has || err != nil {
		t.Errorf("HasCopy %v %v", has, err)
	}
	if has, _ := c.HasTitle(ctx, kid, source.KindMovie, "The Matrix", 1999); has {
		t.Error("HasTitle of the R film")
	}
	if _, err := c.Copy(ctx, kid, source.KindMovie, source.ProviderIDs{"tmdb": "603"}); err == nil {
		t.Error("Copy of the R film")
	}
	if e, err := c.Copy(ctx, kid, source.KindMovie, source.ProviderIDs{"tmdb": "14160"}); err != nil || e.Key.ItemID != "j-up" || e.ContentRating != "PG" {
		t.Errorf("Copy of Up: %+v %v", e, err)
	}
	// Channels by number and by guide ID.
	if es, _ := c.ChannelsNumbered(ctx, kid, 102, 10); len(es) != 0 {
		t.Errorf("channel 102 %v", ids(es))
	}
	if es, _ := c.ChannelsNumbered(ctx, kid, 101, 10); len(es) != 1 {
		t.Errorf("channel 101 %v", ids(es))
	}
	if es, _ := c.ChannelsNumbered(ctx, all, 102, 10); len(es) != 1 {
		t.Errorf("channel 102 unrestricted %v", ids(es))
	}
}

func TestRestrictedSimilarGenresOverview(t *testing.T) {
	ctx := context.Background()
	j := jellyfin("jf")
	view := ViewKey(map[string]string{"libraries": "all"})
	film := func(id, rating string) source.Item {
		it := rated(movie(id, id, 2000), rating)
		it.Genres = []string{"Comedy"}
		return it
	}
	j.set("ana", source.Catalog{Items: []source.Item{film("a", "G"), film("b", "R"), film("c", "PG"), film("d", "")}})
	c, _ := setup(t, j)
	mustIndex(t, c, j, View{view, source.Viewer{UserID: "u1", Account: "ana"}})
	a := Access{Scopes: []Scope{{"jf", view}}, Kids: &Restriction{MaxAge: 10}}
	es, err := c.Similar(ctx, a, source.KindMovie, []string{"Comedy"}, 2000, nil, 10)
	if err != nil || len(es) != 2 {
		t.Fatalf("similar %v %v", ids(es), err)
	}
	gs, err := c.Genres(ctx, a, source.KindMovie, 10)
	if err != nil || len(gs) != 1 || gs[0].Items != 2 {
		t.Fatalf("genres %+v %v", gs, err)
	}
	ov, err := c.Overview(ctx, a, source.KindMovie, nil)
	if err != nil || len(ov.Genres) != 1 || ov.Genres[0].Items != 2 || len(ov.Decades) != 1 || ov.Decades[0].Items != 2 {
		t.Fatalf("overview %+v %v", ov, err)
	}
	a.Kids.AllowUnrated = true
	if gs, _ := c.Genres(ctx, a, source.KindMovie, 10); gs[0].Items != 3 {
		t.Fatalf("genres with unrated %+v", gs)
	}
}

// A rating the source starts to give, or changes, is written at the next
// index run, with its age; one it leaves out is cleared.
func TestRatingReindexed(t *testing.T) {
	ctx := context.Background()
	j := jellyfin("jf")
	view := ViewKey(map[string]string{"libraries": "all"})
	v := View{view, source.Viewer{UserID: "u1", Account: "ana"}}
	j.set("ana", source.Catalog{Items: []source.Item{movie("m", "M", 2000, "tmdb", "1")}})
	c, st := setup(t, j)
	mustIndex(t, c, j, v)
	read := func() (string, int) {
		var r string
		var age int
		if err := st.R.QueryRowContext(ctx, `SELECT content_rating, content_age FROM catalog_items WHERE item_id = 'm'`).Scan(&r, &age); err != nil {
			t.Fatal(err)
		}
		return r, age
	}
	if r, age := read(); r != "" || age != Unrated {
		t.Fatalf("unrated row %q %d", r, age)
	}
	for _, tc := range []struct {
		rating string
		age    int
	}{{"PG-13", 13}, {" TV-Y7 ", 7}, {"banana", Unrated}, {"", Unrated}} {
		j.set("ana", source.Catalog{Items: []source.Item{rated(movie("m", "M", 2000, "tmdb", "1"), tc.rating)}})
		mustIndex(t, c, j, v)
		if r, age := read(); r != strings.TrimSpace(tc.rating) || age != tc.age {
			t.Errorf("%q: stored %q %d", tc.rating, r, age)
		}
	}
}

// A season or episode with no rating of its own is its series'.
func TestEpisodesInheritTheSeriesRating(t *testing.T) {
	items := []source.Item{
		{ID: "s", Kind: source.KindSeries, Title: "S", ContentRating: "TV-PG"},
		{ID: "s/1", Kind: source.KindSeason, ParentID: "s"},
		{ID: "s/1/1", Kind: source.KindEpisode, ParentID: "s/1", SeriesID: "s"},
		{ID: "s/1/2", Kind: source.KindEpisode, ParentID: "s/1", SeriesID: "s", ContentRating: "TV-MA"},
		{ID: "t/1/1", Kind: source.KindEpisode, ParentID: "t/1", SeriesID: "t"},
		{ID: "t/1", Kind: source.KindSeason, ParentID: "t", ContentRating: "TV-Y"},
		{ID: "u/1/1", Kind: source.KindEpisode, ParentID: "u/1"},
	}
	rows := buildRows(Scope{"x", ""}, items, []source.ItemKind{source.KindSeries, source.KindSeason, source.KindEpisode}, 0)
	got := map[string]string{}
	for _, r := range rows {
		got[r.key.ItemID] = r.contentRating
	}
	want := map[string]string{"s": "TV-PG", "s/1": "TV-PG", "s/1/1": "TV-PG", "s/1/2": "TV-MA", "t/1": "TV-Y", "t/1/1": "TV-Y", "u/1/1": ""}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: %q, want %q", id, got[id], w)
		}
	}
}
