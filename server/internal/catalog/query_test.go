package catalog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// tiedCatalog fills three sources with items whose sort values tie often:
// even items share a few titles and have no year; odd ones have unique
// titles and share three years. Nothing is a duplicate of anything.
func tiedCatalog(t *testing.T) (*Catalog, []Scope, []source.Item) {
	srcs := []*fakeSource{xtream("a"), xtream("b"), xtream("c")}
	c, _ := setup(t, srcs...)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var all []source.Item
	for _, s := range srcs {
		var cat source.Catalog
		for i := range 80 {
			it := source.Item{
				ID:     fmt.Sprintf("%02d", i),
				Kind:   source.KindMovie,
				Title:  fmt.Sprintf("Film %d", i%9),
				Added:  base.AddDate(0, 0, i%5),
				Rating: float64(i%4) / 2,
				Number: float64(i % 6),
			}
			if i%2 == 1 {
				it.Title = fmt.Sprintf("Film %d %s", i, s.id)
				it.Year = 2000 + i%3
			}
			cat.Items = append(cat.Items, it)
			it.Category = s.id // remember the source for the expectation
			all = append(all, it)
		}
		s.set("", cat)
		mustIndex(t, c, s)
	}
	return c, shared("c", "a", "b"), all
}

func TestPagingIsStableWithTies(t *testing.T) {
	c, scopes, items := tiedCatalog(t)
	value := map[Sort]func(source.Item) any{
		SortTitle:  func(it source.Item) any { return sortTitle(it.Title) },
		SortAdded:  func(it source.Item) any { return it.Added.Unix() },
		SortYear:   func(it source.Item) any { return int64(it.Year) },
		SortRating: func(it source.Item) any { return it.Rating },
		SortNumber: func(it source.Item) any { return it.Number },
	}
	for sort, val := range value {
		asc := sorts[sort].asc
		want := slices.Clone(items)
		slices.SortFunc(want, func(x, y source.Item) int {
			var r int
			switch a := val(x).(type) {
			case string:
				r = cmp.Compare(a, val(y).(string))
			case int64:
				r = cmp.Compare(a, val(y).(int64))
			case float64:
				r = cmp.Compare(a, val(y).(float64))
			}
			if r == 0 {
				r = cmp.Or(cmp.Compare(x.Category, y.Category), cmp.Compare(x.ID, y.ID))
			}
			if !asc {
				r = -r
			}
			return r
		})
		var wantIDs []string
		for _, it := range want {
			wantIDs = append(wantIDs, it.Category+"/"+it.ID)
		}
		for _, size := range []int{1, 7, 500} {
			got := ids(listAll(t, c, source.KindMovie, ListOptions{Access: Access{Scopes: scopes}, Sort: sort, Limit: size}))
			if !slices.Equal(got, wantIDs) {
				t.Errorf("sort %s, pages of %d:\n got %v\nwant %v", sort, size, got, wantIDs)
			}
		}
	}
}

func TestBadCursor(t *testing.T) {
	c, scopes, _ := tiedCatalog(t)
	ctx := context.Background()
	p, err := c.Movies(ctx, ListOptions{Access: Access{Scopes: scopes}, Limit: 5})
	if err != nil || p.Next == "" {
		t.Fatal(p, err)
	}
	for _, o := range []ListOptions{
		{Cursor: "!!!"},
		{Cursor: "eyJ4IjoxfQ"}, // {"x":1}
		{Cursor: p.Next, Sort: SortAdded},
	} {
		o.Access = Access{Scopes: scopes}
		if _, err := c.Movies(ctx, o); !errors.Is(err, ErrBadCursor) {
			t.Errorf("cursor %q sort %q: %v", o.Cursor, o.Sort, err)
		}
	}
	if _, err := c.Movies(ctx, ListOptions{Access: Access{Scopes: scopes}, Sort: "price"}); err == nil {
		t.Error("unknown sort accepted")
	}
}

func TestNoScopesNoItems(t *testing.T) {
	c, _, _ := tiedCatalog(t)
	ctx := context.Background()
	if p, err := c.Movies(ctx, ListOptions{}); err != nil || len(p.Items) != 0 {
		t.Errorf("%v %v", ids(p.Items), err)
	}
	if s, err := c.Search(ctx, "film", Access{}, nil, 0); err != nil || len(s) != 0 {
		t.Errorf("%v %v", ids(s), err)
	}
	if p, _ := c.Movies(ctx, ListOptions{Access: Access{Scopes: shared("nope")}}); len(p.Items) != 0 {
		t.Errorf("unknown scope lists %v", ids(p.Items))
	}
}

func TestChannelsAndCategories(t *testing.T) {
	ctx := context.Background()
	x := xtream("x")
	x.set("", source.Catalog{
		Categories: []source.Category{{ID: "2", Kind: source.KindChannel, Name: "Sport"}, {ID: "1", Kind: source.KindChannel, Name: "News"}},
		Items: []source.Item{
			{ID: "c3", Kind: source.KindChannel, Title: "Sky Sports", Number: 3, Category: "2", EPGID: "sky.uk"},
			{ID: "c1", Kind: source.KindChannel, Title: "BBC News", Number: 1, Category: "1"},
			{ID: "c2", Kind: source.KindChannel, Title: "News 24", Number: 2, Category: "1"},
		},
	})
	c, _ := setup(t, x)
	mustIndex(t, c, x)
	a := Access{Scopes: shared("x")}
	p, err := c.Channels(ctx, ListOptions{Access: a})
	if err != nil || !slices.Equal(ids(p.Items), []string{"x/c1", "x/c2", "x/c3"}) || p.Items[2].EPGID != "sky.uk" {
		t.Fatalf("channels %v %v", ids(p.Items), err)
	}
	p, _ = c.Channels(ctx, ListOptions{Access: a, Category: CategoryRef{"x", "1"}, Sort: SortTitle})
	if !slices.Equal(ids(p.Items), []string{"x/c1", "x/c2"}) {
		t.Errorf("news %v", ids(p.Items))
	}
	p, _ = c.Channels(ctx, ListOptions{Access: a, Category: CategoryRef{"other", "1"}})
	if len(p.Items) != 0 {
		t.Errorf("a category of a source out of scope lists %v", ids(p.Items))
	}
	cats, _ := c.Categories(ctx, a.Scopes, source.KindChannel)
	if len(cats) != 2 || cats[0].Name != "Sport" || cats[1].Items != 2 {
		t.Errorf("categories keep the source's order: %+v", cats)
	}
}

func TestSearch(t *testing.T) {
	ctx := context.Background()
	x := xtream("x")
	x.set("", source.Catalog{Items: []source.Item{
		movie("1", "Café Society", 2016),
		movie("2", "The Matrix", 1999),
		movie("3", "The Matrix Reloaded", 2003),
		movie("4", "Spider-Man", 2002),
		movie("5", "Ocean's Eleven", 2001),
		movie("6", "S.W.A.T.", 2003),
		{ID: "s1", Kind: source.KindSeries, Title: "Matrix: The Series"},
		{ID: "c1", Kind: source.KindChannel, Title: "Matrix TV"},
	}})
	c, _ := setup(t, x)
	mustIndex(t, c, x)
	a := Access{Scopes: shared("x")}
	for _, tc := range []struct {
		q     string
		kinds []source.ItemKind
		want  []string
	}{
		{"cafe", nil, []string{"x/1"}},
		{"CAFÉ soc", nil, []string{"x/1"}},
		{"matr relo", nil, []string{"x/3"}},
		{"spider man", nil, []string{"x/4"}},
		{"spider-m", nil, []string{"x/4"}},
		{"matrix", []source.ItemKind{source.KindSeries, source.KindChannel}, []string{"x/c1", "x/s1"}},
		{`"; DROP TABLE x --`, nil, nil},
		{"ocean eleven", nil, []string{"x/5"}},
		{"oceans", nil, nil},
		{"s w a t", nil, []string{"x/6"}},
		{"ŉ ' :* & !", nil, nil},
		{"  ", nil, nil},
	} {
		got, err := c.Search(ctx, tc.q, a, tc.kinds, 0)
		if err != nil {
			t.Errorf("%q: %v", tc.q, err)
			continue
		}
		g := ids(got)
		slices.Sort(g)
		if !slices.Equal(g, tc.want) {
			t.Errorf("%q: %v, want %v", tc.q, g, tc.want)
		}
	}
	got, _ := c.Search(ctx, "matrix", a, []source.ItemKind{source.KindMovie}, 0)
	if len(got) != 2 || got[0].Key.ItemID != "2" {
		t.Errorf("best match first: %v", ids(got))
	}
	if got, _ := c.Search(ctx, "matrix", a, nil, 1); len(got) != 1 {
		t.Errorf("limit: %v", ids(got))
	}
}

func TestBroadSearch(t *testing.T) {
	defer func(n int) { rankedHits = n }(rankedHits)
	rankedHits = 2
	ctx := context.Background()
	j, x := jellyfin("j"), xtream("x")
	j.set("", source.Catalog{Items: []source.Item{movie("j2", "The Matrix", 1999, "tmdb", "603")}})
	x.set("", source.Catalog{Items: []source.Item{
		movie("1", "Café Society", 2016),
		movie("2", "EN - The Matrix", 1999, "tmdb", "603"),
		movie("3", "The Matrix Reloaded", 2003),
		{ID: "s1", Kind: source.KindSeries, Title: "Matrix: The Series"},
		{ID: "c1", Kind: source.KindChannel, Title: "Matrix TV"},
	}})
	c, _ := setup(t, j, x)
	mustIndex(t, c, j, View{Key: "v"})
	mustIndex(t, c, x)
	a := Access{Scopes: []Scope{{"x", ""}, {"j", "v"}}}
	for _, tc := range []struct {
		q    string
		want []string
	}{
		// Titles starting with the query, A to Z; the IPTV copy of The
		// Matrix is merged into the library's.
		{"matrix", []string{"j/j2", "x/3", "x/c1", "x/s1"}},
		// None starts with it: other matches, A to Z.
		{"the", []string{"j/j2", "x/3", "x/s1"}},
		// Some start with it, then the others.
		{"reloaded", []string{"x/3"}},
	} {
		got, err := c.Search(ctx, tc.q, a, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ids(got), tc.want) {
			t.Errorf("%q: %v, want %v", tc.q, ids(got), tc.want)
		}
	}
	if got, _ := c.Search(ctx, "matrix", a, nil, 2); !slices.Equal(ids(got), []string{"j/j2", "x/3"}) {
		t.Errorf("limit: %v", ids(got))
	}
}

func TestChannelsNumberedAndByEPG(t *testing.T) {
	ctx := context.Background()
	x, y := xtream("x"), xtream("y")
	x.set("", source.Catalog{Items: []source.Item{
		{ID: "c1", Kind: source.KindChannel, Title: "BBC One", Number: 101, EPGID: " BBC1.uk"},
		{ID: "c2", Kind: source.KindChannel, Title: "BBC Two", Number: 102, EPGID: "bbc2.uk"},
		{ID: "c3", Kind: source.KindChannel, Title: "Plus one", Number: 101.5, EPGID: "bbc2.uk"},
		{ID: "m1", Kind: source.KindMovie, Title: "Film 101", Number: 101},
	}})
	y.set("", source.Catalog{Items: []source.Item{
		{ID: "c9", Kind: source.KindChannel, Title: "Elsewhere", Number: 101, EPGID: "bbc1.uk"},
	}})
	c, _ := setup(t, x, y)
	mustIndex(t, c, x)
	mustIndex(t, c, y)
	a := Access{Scopes: shared("x")}

	got, err := c.ChannelsNumbered(ctx, a, 101, 0)
	if err != nil || !slices.Equal(ids(got), []string{"x/c1"}) {
		t.Errorf("101: %v %v", ids(got), err)
	}
	if got, _ := c.ChannelsNumbered(ctx, a, 101.5, 0); !slices.Equal(ids(got), []string{"x/c3"}) {
		t.Errorf("101.5: %v", ids(got))
	}
	if got, _ := c.ChannelsNumbered(ctx, Access{Scopes: shared("x", "y")}, 101, 0); !slices.Equal(ids(got), []string{"x/c1", "y/c9"}) {
		t.Errorf("both sources: %v", ids(got))
	}
	if got, _ := c.ChannelsNumbered(ctx, Access{}, 101, 0); len(got) != 0 {
		t.Errorf("no scopes: %v", ids(got))
	}

	epg := map[Scope][]string{{SourceID: "x"}: {"bbc1.uk", "bbc2.uk"}, {SourceID: "y"}: {"bbc1.uk"}}
	got, err = c.ChannelsByEPG(ctx, a, epg, 0)
	if err != nil || !slices.Equal(ids(got), []string{"x/c1", "x/c3", "x/c2"}) {
		t.Errorf("by EPG: %v %v", ids(got), err)
	}
	if got, _ := c.ChannelsByEPG(ctx, a, epg, 1); !slices.Equal(ids(got), []string{"x/c1"}) {
		t.Errorf("limit: %v", ids(got))
	}
	// Only the caller's scopes: y's channel is out of reach here.
	if got, _ := c.ChannelsByEPG(ctx, a, map[Scope][]string{{SourceID: "y"}: {"bbc1.uk"}}, 0); len(got) != 0 {
		t.Errorf("out of scope: %v", ids(got))
	}
}

func TestGenres(t *testing.T) {
	ctx := context.Background()
	genre := func(it source.Item, g ...string) source.Item {
		it.Genres = g
		return it
	}
	x, y := xtream("x"), xtream("y")
	x.set("", source.Catalog{Items: []source.Item{
		genre(movie("1", "Heat", 1995, "tmdb", "949"), "Crime", "Drama"),
		genre(movie("2", "Up", 2009), "Animation", "Comedy"),
		genre(movie("3", "Airplane!", 1980), "Comedy"),
		genre(source.Item{ID: "s1", Kind: source.KindSeries, Title: "Lost"}, "Drama"),
	}})
	// The same Heat in a second source counts and lists once.
	y.set("", source.Catalog{Items: []source.Item{genre(movie("9", "Heat", 1995, "tmdb", "949"), "Crime", "Drama")}})
	c, _ := setup(t, x, y)
	mustIndex(t, c, x)
	mustIndex(t, c, y)
	a := Access{Scopes: append(shared("x"), shared("y")...)}
	gs, err := c.Genres(ctx, a, source.KindMovie, 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []Genre{{"Comedy", 2}, {"Animation", 1}, {"Crime", 1}, {"Drama", 1}}
	if !slices.Equal(gs, want) {
		t.Errorf("genres %+v, want %+v", gs, want)
	}
	if gs, _ := c.Genres(ctx, a, source.KindMovie, 1); len(gs) != 1 {
		t.Errorf("limit 1 gave %+v", gs)
	}
	p, err := c.Movies(ctx, ListOptions{Access: a, Genre: "Comedy", Sort: SortYear})
	if err != nil || !slices.Equal(ids(p.Items), []string{"x/2", "x/3"}) {
		t.Errorf("comedies %v %v", ids(p.Items), err)
	}
	p, _ = c.Movies(ctx, ListOptions{Access: a, Genre: "Drama"})
	if len(p.Items) != 1 || p.Items[0].Title != "Heat" {
		t.Errorf("dramas %v", ids(p.Items))
	}
	p, _ = c.Movies(ctx, ListOptions{Access: a, Genre: "Comed"})
	if len(p.Items) != 0 {
		t.Errorf("a partial genre name matched %v", ids(p.Items))
	}
}

// TestBroadSearchOtherScopes: a query broad across the whole index (here
// because of a source the caller can't see) still finds the caller's own
// matches, not only titles that start with it.
func TestBroadSearchOtherScopes(t *testing.T) {
	defer func(n int) { rankedHits = n }(rankedHits)
	rankedHits = 2
	ctx := context.Background()
	x, y := xtream("x"), xtream("y")
	var films []source.Item
	for i := range 10 {
		films = append(films, movie(fmt.Sprint(i), fmt.Sprintf("Love Story %d", i), 2000+i))
	}
	x.set("", source.Catalog{Items: films})
	y.set("", source.Catalog{Items: []source.Item{movie("y1", "Big Love", 2006), movie("y2", "Love Actually", 2003), movie("y3", "Crazy Love", 2010)}})
	c, _ := setup(t, x, y)
	mustIndex(t, c, x)
	mustIndex(t, c, y)
	got, err := c.Search(ctx, "love", Access{Scopes: shared("y")}, nil, 20)
	if err != nil {
		t.Fatal(err)
	}
	// Three matches the caller may see are still broad: the title starting
	// with the query, then the others A to Z.
	if want := []string{"y/y2", "y/y1", "y/y3"}; !slices.Equal(ids(got), want) {
		t.Errorf("got %v, want %v", ids(got), want)
	}
}
