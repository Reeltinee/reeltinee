package catalog

import (
	"context"
	"slices"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

func TestSimilar(t *testing.T) {
	ctx := context.Background()
	genre := func(it source.Item, rating float64, g ...string) source.Item {
		it.Genres, it.Rating = g, rating
		return it
	}
	x, y, z := xtream("x"), xtream("y"), xtream("z")
	x.set("", source.Catalog{Items: []source.Item{
		genre(movie("1", "Heat", 1995, "tmdb", "949"), 8, "Crime", "Drama", "Thriller"),
		genre(movie("2", "Ronin", 1998), 7, "Crime", "Thriller"),
		genre(movie("3", "Collateral", 2004), 7.5, "Crime", "Thriller"),
		genre(movie("4", "The Insider", 1999), 7.8, "Drama"),
		genre(movie("5", "Up", 2009), 8.2, "Animation"),
		genre(source.Item{ID: "s1", Kind: source.KindSeries, Title: "The Wire"}, 9, "Crime", "Drama"),
	}})
	// Heat again, in a second source: neither copy is like Heat.
	y.set("", source.Catalog{Items: []source.Item{genre(movie("9", "Heat", 1995, "tmdb", "949"), 8, "Crime", "Drama")}})
	// A source the caller can't see.
	z.set("", source.Catalog{Items: []source.Item{genre(movie("7", "Thief", 1981), 7, "Crime", "Thriller")}})
	c, _ := setup(t, x, y, z)
	mustIndex(t, c, x)
	mustIndex(t, c, y)
	mustIndex(t, c, z)
	a := Access{Scopes: append(shared("x"), shared("y")...)}
	heat := ItemKey{SourceID: "x", ItemID: "1"}

	es, err := c.Similar(ctx, a, source.KindMovie, []string{"Crime", "Drama", "Thriller"}, 1995, []ItemKey{heat}, 10)
	if err != nil {
		t.Fatal(err)
	}
	// Two genres shared, the nearer year first; then one genre. No series,
	// no Heat in either source, nothing from z, nothing sharing no genre.
	if got, want := ids(es), []string{"x/2", "x/3", "x/4"}; !slices.Equal(got, want) {
		t.Errorf("similar %v, want %v", got, want)
	}
	if es, _ := c.Similar(ctx, a, source.KindMovie, []string{"Crime", "Drama", "Thriller"}, 1995, []ItemKey{heat}, 1); len(es) != 1 {
		t.Errorf("limit 1 gave %v", ids(es))
	}
	// With no year to go by, the best rated first.
	es, _ = c.Similar(ctx, a, source.KindMovie, []string{"Crime", "Thriller"}, 0, []ItemKey{heat}, 10)
	if got, want := ids(es), []string{"x/3", "x/2"}; !slices.Equal(got, want) {
		t.Errorf("no year %v", got)
	}
	es, _ = c.Similar(ctx, a, source.KindSeries, []string{"Crime"}, 0, nil, 10)
	if got := ids(es); !slices.Equal(got, []string{"x/s1"}) {
		t.Errorf("series %v", got)
	}
	if es, _ := c.Similar(ctx, a, source.KindMovie, nil, 1995, nil, 10); len(es) != 0 {
		t.Errorf("no genres gave %v", ids(es))
	}
	if es, _ := c.Similar(ctx, a, source.KindChannel, []string{"Crime"}, 0, nil, 10); len(es) != 0 {
		t.Errorf("channels gave %v", ids(es))
	}
}
