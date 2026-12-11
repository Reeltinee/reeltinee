package catalog

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
)

func TestIndexListsDeclaredKinds(t *testing.T) {
	ctx := context.Background()
	x := xtream("x")
	x.caps = []source.Capability{source.Movies} // no live, no series
	x.set("", source.Catalog{
		Categories: []source.Category{{ID: "1", Kind: source.KindMovie, Name: "Action"}, {ID: "1", Kind: source.KindChannel, Name: "News"}},
		Items: []source.Item{
			{ID: "m1", Kind: source.KindMovie, Title: "Heat", Year: 1995, Category: "1", Genres: []string{"Crime"}},
			{ID: "c1", Kind: source.KindChannel, Title: "BBC One", Category: "1"},
			{ID: "s1", Kind: source.KindSeries, Title: "Lost"},
			{ID: "m1", Kind: source.KindMovie, Title: "Duplicate ID"},
			{ID: "", Kind: source.KindMovie, Title: "No ID"},
		},
	})
	c, _ := setup(t, x)
	mustIndex(t, c, x)
	all := listAll(t, c, source.KindMovie, ListOptions{Access: Access{Scopes: shared("x")}})
	if len(all) != 1 || all[0].Title != "Heat" || !slices.Equal(all[0].Genres, []string{"Crime"}) {
		t.Fatalf("movies %+v", all)
	}
	if ch := listAll(t, c, source.KindChannel, ListOptions{Access: Access{Scopes: shared("x")}}); len(ch) != 0 {
		t.Errorf("channels indexed from a source without live: %v", ids(ch))
	}
	cats, err := c.Categories(ctx, shared("x"), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(cats) != 1 || cats[0].Name != "Action" || cats[0].Items != 1 {
		t.Errorf("categories %+v", cats)
	}
	runs, err := c.Runs(ctx, "x", 0)
	if err != nil || len(runs) != 1 || runs[0].Error != "" || runs[0].Items != 1 {
		t.Errorf("runs %+v %v", runs, err)
	}
}

func TestReindexChangesOnlyWhatDiffers(t *testing.T) {
	ctx := context.Background()
	x := xtream("x")
	x.set("", source.Catalog{Items: []source.Item{movie("1", "A", 2000), movie("2", "B", 2000), movie("3", "C", 2000)}})
	c, st := setup(t, x)
	mustIndex(t, c, x)
	var before int64
	st.R.QueryRow(`SELECT id FROM catalog_items WHERE item_id = '1'`).Scan(&before)

	x.set("", source.Catalog{Items: []source.Item{movie("1", "A", 2000), movie("2", "B2", 2000), movie("4", "D", 2000)}})
	mustIndex(t, c, x)
	all := listAll(t, c, source.KindMovie, ListOptions{Access: Access{Scopes: shared("x")}})
	var titles []string
	for _, e := range all {
		titles = append(titles, e.Title)
	}
	if !slices.Equal(titles, []string{"A", "B2", "D"}) {
		t.Errorf("titles %v", titles)
	}
	var after int64
	st.R.QueryRow(`SELECT id FROM catalog_items WHERE item_id = '1'`).Scan(&after)
	if after != before {
		t.Error("an unchanged item was rewritten")
	}
	runs, _ := c.Runs(ctx, "x", 1)
	if runs[0].Changed != 3 { // 2 rewritten, 3 removed, 4 added
		t.Errorf("changed %d, want 3", runs[0].Changed)
	}
	if got, _ := c.Search(ctx, "c", Access{Scopes: shared("x")}, nil, 0); len(got) != 0 {
		t.Errorf("search finds a removed item: %v", ids(got))
	}
	if got, _ := c.Search(ctx, "b2", Access{Scopes: shared("x")}, nil, 0); len(got) != 1 {
		t.Errorf("search misses a rewritten item: %v", ids(got))
	}
}

func TestFailureKeepsPreviousIndex(t *testing.T) {
	ctx := context.Background()
	x := xtream("x")
	x.set("", source.Catalog{Items: []source.Item{movie("a", "Alpha", 2000), movie("b", "Beta", 2000)}})
	c, st := setup(t, x)
	mustIndex(t, c, x)
	want := []string{"x/a", "x/b"}
	check := func(when string) {
		t.Helper()
		got := ids(listAll(t, c, source.KindMovie, ListOptions{Access: Access{Scopes: shared("x")}}))
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", when, got, want)
		}
		if s, _ := c.Search(ctx, "alp", Access{Scopes: shared("x")}, nil, 0); len(s) != 1 {
			t.Errorf("%s: search %v", when, ids(s))
		}
	}

	// The source fails.
	x.fail(fmt.Errorf("GET http://provider.example/player_api.php?username=u&password=secret: %w", source.ErrUnavailable))
	if err := c.Index(ctx, x, nil); !errors.Is(err, source.ErrUnavailable) {
		t.Fatalf("err %v", err)
	}
	check("after the source failed")
	runs, _ := c.Runs(ctx, "x", 1)
	if runs[0].Error == "" || strings.Contains(runs[0].Error, "secret") {
		t.Errorf("run error %q", runs[0].Error)
	}

	// The write fails half way: the insert of item "boom" aborts after
	// "a" and "b" were deleted and others inserted.
	x.fail(nil)
	x.set("", source.Catalog{Items: []source.Item{movie("c", "Gamma", 2000), movie("d", "Delta", 2000), movie("boom", "Boom", 2000)}})
	boom := `CREATE TRIGGER boom BEFORE INSERT ON catalog_items WHEN new.item_id = 'boom'
		BEGIN SELECT RAISE(ABORT, 'boom'); END`
	if st.Postgres {
		boom = `/* reeltinee:raw */ CREATE FUNCTION boom() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN IF NEW.item_id = 'boom' THEN RAISE EXCEPTION 'boom'; END IF; RETURN NEW; END $$;
			CREATE TRIGGER boom BEFORE INSERT ON catalog_items FOR EACH ROW EXECUTE FUNCTION boom()`
	}
	if _, err := st.W.Exec(boom); err != nil {
		t.Fatal(err)
	}
	if err := c.Index(ctx, x, nil); err == nil {
		t.Fatal("index succeeded through an aborted insert")
	}
	check("after the write failed")
}

func TestReadersSeeWholeIndexes(t *testing.T) {
	ctx := context.Background()
	x := xtream("x")
	c, st := setup(t, x)
	const n = 2000
	catalogs := [2]source.Catalog{}
	for v := range catalogs {
		for i := range n {
			catalogs[v].Items = append(catalogs[v].Items, movie(fmt.Sprintf("%d-%d", v, i), fmt.Sprintf("Film %d", i), 2000))
		}
	}
	x.set("", catalogs[0])
	mustIndex(t, c, x)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; i <= 6; i++ {
			x.set("", catalogs[i%2])
			mustIndex(t, c, x)
		}
		close(stop)
	}()
	for done := false; !done; {
		select {
		case <-stop:
			done = true
		default:
		}
		var count, distinct int
		if err := st.R.QueryRowContext(ctx, `SELECT count(*), count(DISTINCT substr(item_id, 1, 1)) FROM catalog_items`).Scan(&count, &distinct); err != nil {
			t.Fatal(err)
		}
		if count != n || distinct != 1 {
			t.Fatalf("a reader saw %d items from %d generations", count, distinct)
		}
	}
	wg.Wait()
}

func TestViewsAreSeparate(t *testing.T) {
	ctx := context.Background()
	j := jellyfin("j")
	j.set("kid", source.Catalog{
		Categories: []source.Category{{ID: "lib-kids", Kind: source.KindMovie, Name: "Kids"}},
		Items:      []source.Item{movie("toy", "Toy Story", 1995, "tmdb", "862")},
	})
	j.set("adult", source.Catalog{
		Categories: []source.Category{{ID: "lib-all", Kind: source.KindMovie, Name: "Films"}},
		Items:      []source.Item{movie("toy", "Toy Story", 1995, "tmdb", "862"), movie("heat", "Heat", 1995, "tmdb", "949")},
	})
	c, st := setup(t, j)
	kids, adults := ViewKey(map[string]any{"rating": "G"}), ViewKey(map[string]any{"rating": "R"})
	mustIndex(t, c, j, View{kids, source.Viewer{UserID: "u1", Account: "kid"}}, View{adults, source.Viewer{UserID: "u2", Account: "adult"}})

	kidScope := Access{Scopes: []Scope{{"j", kids}}}
	got := listAll(t, c, source.KindMovie, ListOptions{Access: kidScope})
	if !slices.Equal(ids(got), []string{"j/toy"}) || len(got[0].AlsoIn) != 0 {
		t.Fatalf("kids see %v (also in %v)", ids(got), got[0].AlsoIn)
	}
	if _, err := c.Get(ctx, kidScope, ItemKey{"j", adults, "heat"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get across views: %v", err)
	}
	if _, err := c.Get(ctx, kidScope, ItemKey{"j", kids, "heat"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get of an item the view lacks: %v", err)
	}
	if s, _ := c.Search(ctx, "heat", kidScope, nil, 0); len(s) != 0 {
		t.Errorf("search across views: %v", ids(s))
	}
	if cats, _ := c.Categories(ctx, kidScope.Scopes, source.KindMovie); len(cats) != 1 || cats[0].ID != "lib-kids" {
		t.Errorf("categories %+v", cats)
	}
	e, err := c.Get(ctx, Access{Scopes: []Scope{{"j", adults}}}, ItemKey{"j", adults, "heat"})
	if err != nil || e.Title != "Heat" || e.ProviderIDs["tmdb"] != "949" {
		t.Errorf("Get %+v %v", e, err)
	}

	// The kids' policy went away: its view is dropped.
	mustIndex(t, c, j, View{adults, source.Viewer{UserID: "u2", Account: "adult"}})
	var n int
	st.R.QueryRow(`SELECT count(*) FROM catalog_items WHERE view_key = ?`, kids).Scan(&n)
	if n != 0 {
		t.Errorf("%d items left in a dropped view", n)
	}
	n = searchRows(t, st, "toy")
	if n != 1 {
		t.Errorf("%d search rows for Toy Story, want 1", n)
	}
}

func TestSharedSourceRejectsViews(t *testing.T) {
	x := xtream("x")
	c, _ := setup(t, x)
	if err := c.Index(context.Background(), x, []View{{Key: "v1"}}); err == nil {
		t.Error("a shared source was indexed under a view key")
	}
}

func TestDropAndSourceDeletion(t *testing.T) {
	ctx := context.Background()
	x, y := xtream("x"), xtream("y")
	x.set("", source.Catalog{Items: []source.Item{movie("1", "Alien", 1979, "tmdb", "348")}})
	y.set("", source.Catalog{Items: []source.Item{movie("1", "Alien", 1979, "tmdb", "348")}})
	c, st := setup(t, x, y)
	mustIndex(t, c, x)
	mustIndex(t, c, y)
	if err := c.Drop(ctx, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.Exec(`DELETE FROM sources WHERE id = 'y'`); err != nil {
		t.Fatal(err)
	}
	var items, fts int
	st.R.QueryRow(`SELECT count(*) FROM catalog_items`).Scan(&items)
	fts = searchRows(t, st, "alien")
	if items != 0 || fts != 0 {
		t.Errorf("%d items and %d search rows left", items, fts)
	}
}

func TestRedact(t *testing.T) {
	for in, want := range map[string]string{
		"GET http://h/player_api.php?username=u&password=p: EOF": "GET http://h/player_api.php?… EOF",
		"dial https://user:pw@h:8096/x failed":                   "dial https://…@h:8096/x failed",
		"plain error":                                            "plain error",
		// Credentials in the path (review finding 2).
		`Get "http://h:8080/live/alice/s3cret/1.ts": EOF`:                     `Get "http://h:8080/live/…/…/1.ts": EOF`,
		"GET http://h/get/alice/s3cret/ failed":                               "GET http://h/get/…/…/ failed",
		"GET http://h/movie/alice/s3cret/9.mkv: 404":                          "GET http://h/movie/…/…/9.mkv: 404",
		"GET https://cdn.example/p/AbCdEfGhIjKlMnOpQrStUv_-12/list.m3u8: 403": "GET https://cdn.example/p/…/list.m3u8: 403",
		"GET http://h/series/12: 404":                                         "GET http://h/series/12: 404",
		// Xtream catch-up: /timeshift/USER/PASS/<minutes>/<start>/<id>.ts.
		`Get "http://h:8080/timeshift/alice/s3cret/120/2026-12-10:08-00/7.ts": dial tcp: refused`: `Get "http://h:8080/timeshift/…/…/120/2026-12-10:08-00/7.ts": dial tcp: refused`,
	} {
		if got := Redact(in); got != want {
			t.Errorf("redact(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIndexRecordsCancellation(t *testing.T) {
	x := xtream("x")
	x.block = make(chan struct{})
	c, _ := setup(t, x)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := c.Index(ctx, x, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	runs, _ := c.Runs(context.Background(), "x", 0)
	if len(runs) != 1 || runs[0].Error == "" {
		t.Errorf("runs %+v", runs)
	}
}

// searchRows counts the search index's rows for a word.
func searchRows(t *testing.T, st *store.Store, word string) int {
	t.Helper()
	q := `SELECT count(*) FROM catalog_fts WHERE catalog_fts MATCH ?`
	if st.Postgres {
		q = `SELECT count(*) FROM catalog_fts WHERE tsv @@ to_tsquery('simple', ?)`
	}
	var n int
	if err := st.R.QueryRow(q, word).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
