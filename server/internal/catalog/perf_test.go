package catalog

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// raceEnabled is set under -race, where timings mean nothing and a large
// catalog takes minutes.
var raceEnabled bool

// bigCatalog is an Xtream-like source of n items (60% films, 10% series,
// 30% channels, in 200 categories; one film in five has a TMDB ID) and a
// Jellyfin-like library of n/10 films, a third of them also in the IPTV
// source by TMDB ID and a third by title and year.
func bigCatalog(n int) (x, j source.Catalog) {
	base := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range n {
		it := source.Item{
			ID:       strconv.Itoa(i),
			Title:    fmt.Sprintf("EN - Film %d", i),
			Category: strconv.Itoa(i % 200),
			Added:    base.Add(time.Duration(i) * time.Minute),
			Rating:   float64(i%100) / 10,
			Image:    fmt.Sprintf("http://provider.example/images/%d.jpg", i),
		}
		switch i % 10 {
		case 0:
			it.Kind = source.KindSeries
		case 1, 2, 3:
			it.Kind = source.KindChannel
			it.Number = float64(i)
			it.EPGID = fmt.Sprintf("ch%d.example", i)
		default:
			it.Kind = source.KindMovie
			it.Year = 1950 + i%75
			if i%5 == 4 {
				it.ProviderIDs = source.ProviderIDs{"tmdb": strconv.Itoa(i)}
			}
		}
		x.Items = append(x.Items, it)
	}
	for i := range 200 {
		for _, k := range []source.ItemKind{source.KindMovie, source.KindSeries, source.KindChannel} {
			x.Categories = append(x.Categories, source.Category{ID: strconv.Itoa(i), Kind: k, Name: fmt.Sprintf("Category %d", i)})
		}
	}
	for i := range n / 10 {
		m := source.Item{ID: fmt.Sprintf("j%d", i), Kind: source.KindMovie, Title: fmt.Sprintf("Library Film %d", i), Year: 2000 + i%25,
			ProviderIDs: source.ProviderIDs{"tmdb": fmt.Sprintf("lib%d", i), "imdb": fmt.Sprintf("tt%d", i)}}
		switch i % 3 {
		case 0: // the IPTV film i*10+4 by TMDB ID
			src := x.Items[i*10+4]
			m.Title, m.Year, m.ProviderIDs["tmdb"] = src.Title[5:], src.Year, src.ProviderIDs["tmdb"]
		case 1: // the IPTV film i*10+5, which has no IDs, by title and year
			src := x.Items[i*10+5]
			m.Title, m.Year = src.Title[5:], src.Year
		}
		j.Items = append(j.Items, m)
	}
	return x, j
}

// measure reports the median and fastest elapsed times and the mean Go heap
// allocation in this serial test. A busy runner can stall the test or its
// database without doing more work; the fastest run shows that least.
func measure(n int, f func()) (median, fastest time.Duration, bytes uint64) {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	ds := make([]time.Duration, n)
	for i := range ds {
		start := time.Now()
		f()
		ds[i] = time.Since(start)
	}
	runtime.ReadMemStats(&after)
	slices.Sort(ds)
	return ds[n/2], ds[0], (after.TotalAlloc - before.TotalAlloc) / uint64(n)
}

// TestLargeCatalog indexes 50,000 IPTV items and 5,000 library films and
// times index runs and page queries.
func TestLargeCatalog(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("large catalog: not under -short or -race")
	}
	const n = 50000
	ctx := context.Background()
	xc, jc := bigCatalog(n)
	x, j := xtream("x"), jellyfin("j")
	x.set("", xc)
	j.set("", jc)
	c, _ := setup(t, x, j)

	first, _, allocated := measure(1, func() { mustIndex(t, c, x) })
	t.Logf("first index: %d bytes/item", allocated/n)
	start := time.Now()
	mustIndex(t, c, j, View{Key: "v"})
	library := time.Since(start)
	start = time.Now()
	mustIndex(t, c, x)
	unchanged := time.Since(start)
	for i := range xc.Items {
		if i%100 == 0 {
			xc.Items[i].Title += " (HD)"
		}
	}
	x.set("", xc)
	start = time.Now()
	mustIndex(t, c, x)
	onePercent := time.Since(start)
	t.Logf("index %d IPTV items: first %v, unchanged %v, 1%% changed %v; %d library films %v",
		n, first, unchanged, onePercent, n/10, library)

	runs, err := c.Runs(ctx, "x", 3)
	if err != nil || len(runs) != 3 {
		t.Fatalf("index runs: %+v, %v", runs, err)
	}
	// A refresh must not rewrite unchanged items. Runs is newest first.
	for i, want := range []int{n / 100, 0, n} {
		if runs[i].Items != n || runs[i].Changed != want {
			t.Errorf("run %d: %d items, %d changed, want %d and %d", 3-i, runs[i].Items, runs[i].Changed, n, want)
		}
	}
	// Allow for both drivers: SQLite uses about 6.5 KB/item and Postgres
	// 21 KB, and a query up to about 430 and 510 KB. Catch repeated copies
	// of the index or loading whole result sets for a page. Work inside the
	// database shows only in the time limits below.
	const maxItemBytes = 32 << 10
	if allocated > n*maxItemBytes {
		t.Errorf("index allocated %d bytes/item, limit %d", allocated/n, maxItemBytes)
	}

	a := Access{Scopes: []Scope{{"x", ""}, {"j", "v"}}}
	page := func(o ListOptions) Page {
		o.Access = a
		p, err := c.Movies(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := page(ListOptions{})
	if len(p.Items) != 50 {
		t.Fatalf("first page %d items", len(p.Items))
	}
	deep := ListOptions{}
	for range 200 {
		deep.Cursor = page(deep).Next
	}
	var merged int
	for _, e := range listAll(t, c, source.KindMovie, ListOptions{Access: a, Limit: 500}) {
		if len(e.AlsoIn) > 0 {
			merged++
		}
	}
	if want := 2 * (n / 10) / 3; merged < want-2 || merged > want+2 {
		t.Errorf("%d films merged, want about %d", merged, want)
	}
	timings := []struct {
		name string
		f    func()
	}{
		{"first page by title", func() { page(ListOptions{}) }},
		{"page 200 by title", func() { page(deep) }},
		{"first page by added", func() { page(ListOptions{Sort: SortAdded}) }},
		{"first page by rating", func() { page(ListOptions{Sort: SortRating}) }},
		{"category page", func() { page(ListOptions{Category: CategoryRef{"x", "7"}, Sort: SortYear}) }},
		{"channels by number", func() {
			if _, err := c.Channels(ctx, ListOptions{Access: a}); err != nil {
				t.Fatal(err)
			}
		}},
		{"search \"film 123\"", func() {
			if _, err := c.Search(ctx, "film 123", a, nil, 20); err != nil {
				t.Fatal(err)
			}
		}},
		{"search \"f\"", func() {
			if _, err := c.Search(ctx, "f", a, nil, 20); err != nil {
				t.Fatal(err)
			}
		}},
		{"search \"film\", library", func() {
			// Every IPTV film matches too, ahead of the library's by row:
			// the caller's own matches are listed past them (the worst
			// case: about 25 ms on SQLite and 35 to 90 ms on Postgres in the
			// product pod).
			got, err := c.Search(ctx, "film", Access{Scopes: []Scope{{"j", "v"}}}, nil, 20)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 20 {
				t.Fatalf("library search found %d", len(got))
			}
		}},
		{"get", func() {
			if _, err := c.Get(ctx, a, ItemKey{"j", "v", "j3"}); err != nil {
				t.Fatal(err)
			}
		}},
		{"categories", func() {
			if _, err := c.Categories(ctx, a.Scopes, source.KindMovie); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tm := range timings {
		d, fastest, b := measure(15, tm.f)
		t.Logf("%-22s %v (%d bytes/op)", tm.name, d, b)
		const maxQueryBytes = 2 << 20
		if b > maxQueryBytes {
			t.Errorf("%s allocated %d bytes/op, limit %d", tm.name, b, maxQueryBytes)
		}
		// A busy machine can push a median past 100 ms, so that is only
		// noted. Even the fastest run past 500 ms is a slower query.
		if fastest > 500*time.Millisecond {
			t.Errorf("%s took %v at its fastest", tm.name, fastest)
		} else if d > 100*time.Millisecond {
			t.Logf("%s exceeded 100 ms", tm.name)
		}
	}
	// Generous, so that only much more work can reach it.
	if first > 2*time.Minute {
		t.Errorf("indexing took %v", first)
	}
}
