package catalog

import (
	"context"
	"slices"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

func TestContentAgeDescriptors(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
	}{
		{"TV-MA-L", 17}, {"TV-MA-S", 17}, {"TV-MA-LSV", 17}, {"TV-14-DLSV", 14}, {"TV-14-D", 14},
		{"TV-PG-L", 10}, {"TV-PG-V", 10}, {"TV-PG L", 10}, {"TV-G-L", 0}, {"TV-Y-FV", 0}, {"TV-Y7-FV", 7},
		{"tv-ma-l", 17}, {" TV-MA-L ", 17}, {"US-TV-MA-L", 17}, {"US:TV-14-DLSV", 14},
		// A bare "L" is Brazil's all ages, but never what follows a US rating.
		{"BR-L", 0}, {"L", 0},
		{"TV-MA-", Unrated}, {"TV-XX-L", Unrated},
	} {
		if got := ContentAge(tc.in); got != tc.want {
			t.Errorf("ContentAge(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
	// A descriptor never lets a mature show through a strict profile.
	strict := &Restriction{MaxAge: 0, AllowUnrated: false}
	for _, r := range []string{"TV-MA-L", "TV-PG-L", "TV-14-DLSV"} {
		if strict.AllowsRating(r) {
			t.Errorf("max age 0 allows %q", r)
		}
	}
}

// Matching a category by name folds case the way Go does, for letters
// SQLite's lower() leaves alone.
func TestKidsNonASCIICategory(t *testing.T) {
	ctx := context.Background()
	x := xtream("xt")
	x.set("", source.Catalog{
		Categories: []source.Category{{ID: "k", Kind: source.KindChannel, Name: "NIÑOS"}, {ID: "d", Kind: source.KindChannel, Name: "ДЕТСКИЕ"},
			{ID: "n", Kind: source.KindChannel, Name: "News"}},
		Items: []source.Item{
			{ID: "ch1", Kind: source.KindChannel, Title: "Dibujos", Category: "k", Number: 1},
			{ID: "ch2", Kind: source.KindChannel, Title: "Мультики", Category: "d", Number: 2},
			{ID: "ch3", Kind: source.KindChannel, Title: "Headlines", Category: "n", Number: 3},
		}})
	c, _ := setup(t, x)
	mustIndex(t, c, x)
	a := Access{Scopes: []Scope{{"xt", ""}}, Kids: &Restriction{MaxAge: 10, LiveCategories: []string{"Niños", "детские"}}}
	got := ids(listAll(t, c, source.KindChannel, ListOptions{Access: a, Sort: SortTitle}))
	slices.Sort(got)
	if !slices.Equal(got, []string{"xt/ch1", "xt/ch2"}) {
		t.Errorf("channels %v", got)
	}
	for _, id := range []string{"ch1", "ch2"} {
		if known, ok, err := c.Allowed(ctx, a, ItemKey{"xt", "", id}); err != nil || !known || !ok {
			t.Errorf("allowed %s: %v %v %v", id, known, ok, err)
		}
	}
	if _, ok, _ := c.Allowed(ctx, a, ItemKey{"xt", "", "ch3"}); ok {
		t.Error("a channel of another category is allowed")
	}
}

func TestCopyAges(t *testing.T) {
	ctx := context.Background()
	c, all := kidsFixture(t)
	// The Matrix is R in the library and unrated on IPTV: both count.
	ages, err := c.CopyAges(ctx, all, source.KindMovie, source.ProviderIDs{"tmdb": "603"})
	slices.Sort(ages)
	if err != nil || !slices.Equal(ages, []int{Unrated, 17}) {
		t.Errorf("ages of The Matrix %v %v", ages, err)
	}
	if ages, err := c.CopyAges(ctx, all, source.KindMovie, source.ProviderIDs{"tmdb": "nope"}); err != nil || len(ages) != 0 {
		t.Errorf("ages of nothing %v %v", ages, err)
	}
	if ages, err := c.CopyAges(ctx, all, source.KindMovie, nil); err != nil || len(ages) != 0 {
		t.Errorf("ages without IDs %v %v", ages, err)
	}
}

// A restricted user's categories count what they may see and leave out
// those with nothing.
func TestCategoriesForRestriction(t *testing.T) {
	ctx := context.Background()
	x := xtream("xt")
	film := func(id, cat, rating string) source.Item {
		it := rated(movie(id, id, 2001), rating)
		it.Category = cat
		return it
	}
	x.set("", source.Catalog{
		Categories: []source.Category{
			{ID: "fam", Kind: source.KindMovie, Name: "Family"}, {ID: "adult", Kind: source.KindMovie, Name: "Adult"},
			{ID: "k", Kind: source.KindChannel, Name: "Kids TV"}, {ID: "n", Kind: source.KindChannel, Name: "News"}},
		Items: []source.Item{
			film("a", "fam", "G"), film("b", "fam", "R"), film("c", "adult", "R"), film("d", "adult", "NC-17"),
			{ID: "ch1", Kind: source.KindChannel, Title: "Cartoons", Category: "k", Number: 1},
			{ID: "ch2", Kind: source.KindChannel, Title: "Headlines", Category: "n", Number: 2},
		}})
	c, _ := setup(t, x)
	mustIndex(t, c, x)
	open := Access{Scopes: []Scope{{"xt", ""}}}
	kid := open
	kid.Kids = &Restriction{MaxAge: 10, LiveCategories: []string{"kids tv"}}
	summary := func(a Access) map[string]int {
		cs, err := c.CategoriesFor(ctx, a, "")
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]int{}
		for _, ct := range cs {
			m[ct.Name] = ct.Items
		}
		return m
	}
	if got := summary(open); got["Family"] != 2 || got["Adult"] != 2 || got["News"] != 1 || len(got) != 4 {
		t.Errorf("unrestricted %v", got)
	}
	if got := summary(kid); len(got) != 2 || got["Family"] != 1 || got["Kids TV"] != 1 {
		t.Errorf("restricted %v", got)
	}
}
