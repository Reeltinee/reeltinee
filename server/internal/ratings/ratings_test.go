package ratings

import (
	"context"

	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
)

const testKey = "mdb-secret-key"

// fakeMDBList answers Get Media Info for a few titles and records every
// request path.
type fakeMDBList struct {
	mu     sync.Mutex
	paths  []string
	status int    // if set, every request answers this
	header string // X-RateLimit-Remaining, if set
}

func (f *fakeMDBList) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.paths = append(f.paths, r.URL.Path)
	status, remaining := f.status, f.header
	f.mu.Unlock()
	if r.URL.Query().Get("apikey") != testKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if status != 0 {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(status)
		w.Write([]byte(`{"error":"Daily API limit exceeded!"}`))
		return
	}
	if remaining != "" {
		w.Header().Set("X-RateLimit-Remaining", remaining)
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/imdb/movie/tt0113277":
		w.Write([]byte(`{"title":"Heat","ratings":[
			{"source":"imdb","value":8.3,"score":83,"votes":700000},
			{"source":"metacritic","value":76,"score":76},
			{"source":"tomatoes","value":83,"score":83},
			{"source":"popcorn","value":"94","score":94},
			{"source":"tmdb","value":79,"score":79},
			{"source":"letterboxd","value":4.1,"score":82}]}`))
	case "/tmdb/show/1399":
		w.Write([]byte(`{"title":"A show","ratings":[{"source":"imdb","value":null,"score":92},{"source":"tomatoes","value":null,"score":null}]}`))
	case "/imdb/movie/tt0000001":
		w.Write([]byte(`{"title":"Too new","ratings":[{"source":"imdb","value":null,"score":null}]}`))
	default:
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"error":"Not found"}`))
	}
}

func newTest(t *testing.T) (*Service, *fakeMDBList, *store.Store) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "reeltinee.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &fakeMDBList{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	s := New(st, nil, Options{APIKey: testKey, Base: srv.URL, HTTP: srv.Client(), Budget: 5})
	s.pace = time.Millisecond
	return s, f, st
}

func TestKeyFor(t *testing.T) {
	for _, c := range []struct {
		kind source.ItemKind
		ids  source.ProviderIDs
		want string
	}{
		{source.KindMovie, source.ProviderIDs{"imdb": "tt0113277", "tmdb": "949"}, "imdb:tt0113277"},
		{source.KindMovie, source.ProviderIDs{"imdb": " TT0113277 "}, "imdb:tt0113277"},
		{source.KindSeries, source.ProviderIDs{"tmdb": "01399"}, "tmdb:show:1399"},
		{source.KindMovie, source.ProviderIDs{"imdb": "nm0000001", "tmdb": "949"}, "tmdb:movie:949"},
		{source.KindMovie, source.ProviderIDs{"imdb": "tt12", "tmdb": "9a"}, ""},
		{source.KindMovie, source.ProviderIDs{"tmdb": "../x"}, ""},
		{source.KindEpisode, source.ProviderIDs{"imdb": "tt0113277"}, ""},
		{source.KindChannel, nil, ""},
	} {
		k, ok := KeyFor(c.kind, c.ids)
		got := ""
		if ok {
			got = k.String()
		}
		if got != c.want {
			t.Errorf("%s %v: got %q, want %q", c.kind, c.ids, got, c.want)
		}
	}
}

func TestFetchAndLookup(t *testing.T) {
	s, f, st := newTest(t)
	ctx := context.Background()
	heat := Key{"imdb", "movie", "tt0113277"}
	show := Key{"tmdb", "show", "1399"}
	gone := Key{"imdb", "movie", "tt9999999"}
	empty := Key{"imdb", "movie", "tt0000001"}
	for _, k := range []Key{heat, show, gone, empty} {
		if err := s.Fetch(ctx, k); err != nil {
			t.Fatalf("%s: %v", k, err)
		}
	}
	got, err := s.Lookup(ctx, []Key{heat, show, gone, empty, heat})
	if err != nil {
		t.Fatal(err)
	}
	if r := got[heat.String()]; r != (source.Ratings{IMDb: 8.3, RTCritic: 83, RTAudience: 94, TMDb: 7.9}) {
		t.Errorf("heat %+v", r)
	}
	if r := got[show.String()]; r != (source.Ratings{IMDb: 9.2}) {
		t.Errorf("show %+v", r)
	}
	if _, ok := got[gone.String()]; ok || len(got) != 2 {
		t.Errorf("lookup %v", got)
	}
	// A miss is kept as NULL, a title without scores as {}: neither is
	// asked for again at once.
	var n int
	st.R.QueryRow(`SELECT COUNT(*) FROM external_ratings WHERE ratings IS NULL`).Scan(&n)
	if n != 1 {
		t.Errorf("%d misses kept", n)
	}
	for _, k := range []Key{heat, gone, empty} {
		if fresh, err := s.fresh(ctx, k); err != nil || !fresh {
			t.Errorf("%s: fresh %v, %v", k, fresh, err)
		}
	}
	// A title without scores is asked again after a week, others after
	// a month.
	s.now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
	if fresh, _ := s.fresh(ctx, empty); fresh {
		t.Error("empty title still fresh after 8 days")
	}
	if fresh, _ := s.fresh(ctx, heat); !fresh {
		t.Error("scores stale after 8 days")
	}
	for _, p := range f.paths {
		if strings.Contains(p, testKey) {
			t.Errorf("key in path %s", p)
		}
	}
}

func TestBudgetAndPause(t *testing.T) {
	s, f, _ := newTest(t)
	ctx := context.Background()
	for i := range 5 {
		s.Fetch(ctx, Key{"imdb", "movie", "tt100000" + string(rune('0'+i))})
	}
	if w := s.blocked(); w <= 0 || w > 24*time.Hour {
		t.Errorf("after the budget: wait %v", w)
	}
	// A restart counts what today already spent.
	s2 := New(s.st, nil, Options{APIKey: testKey, Budget: 5})
	if w := s2.blocked(); w <= 0 {
		t.Errorf("restart forgot the day's requests: wait %v", w)
	}

	s3, f3, _ := newTest(t)
	f3.status = http.StatusTooManyRequests
	err := s3.Fetch(ctx, Key{"imdb", "movie", "tt0113277"})
	if err == nil || strings.Contains(err.Error(), testKey) {
		t.Errorf("429: %v", err)
	}
	if w := s3.blocked(); w < 100*time.Second || w > 121*time.Second {
		t.Errorf("429: wait %v, want Retry-After's 120 s", w)
	}
	_ = f

	s4, f4, _ := newTest(t)
	f4.header = "0"
	if err := s4.Fetch(ctx, Key{"imdb", "movie", "tt0113277"}); err != nil {
		t.Fatal(err)
	}
	if w := s4.blocked(); w <= 0 {
		t.Error("no pause once MDBList says none remain")
	}

	// A refused key pauses until tomorrow, and the error doesn't carry it.
	s5, _, _ := newTest(t)
	s5.key = "wrong-key"
	if err := s5.Fetch(ctx, Key{"imdb", "movie", "tt0113277"}); err == nil || strings.Contains(err.Error(), "wrong-key") {
		t.Errorf("401: %v", err)
	}
	if w := s5.blocked(); w <= 0 {
		t.Error("no pause after the key was refused")
	}
}

// Run fetches the catalog's films and series newest first, skips those
// kept, and takes wanted titles first.
func TestRun(t *testing.T) {
	s, f, st := newTest(t)
	s.budget = 100
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	seed(t, st)
	if _, err := st.W.Exec(`INSERT INTO external_ratings (key, ratings, fetched_at) VALUES ('imdb:tt0000002', '{"imdb":5}', ?)`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		s.Run(ctx)
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		n := len(f.paths)
		f.mu.Unlock()
		if n >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Join(f.paths, " ") != "/tmdb/show/1399 /imdb/movie/tt0113277" {
		t.Errorf("requests %v", f.paths)
	}
}

func TestNoKey(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "reeltinee.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := New(st, nil, Options{})
	if s.Enabled() {
		t.Error("enabled without a key")
	}
	s.Want(Key{"imdb", "movie", "tt0113277"})
	done := make(chan struct{})
	go func() { s.Run(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run didn't return without a key")
	}
	var nilService *Service
	if got, err := nilService.Lookup(context.Background(), []Key{{"imdb", "movie", "tt0113277"}}); got != nil || err != nil {
		t.Errorf("nil service: %v, %v", got, err)
	}
}

// seed adds catalog rows: Heat (added first), a show added later, an
// episode (never asked for) and a film whose scores are kept.
func seed(t *testing.T, st *store.Store) {
	t.Helper()
	exec := func(q string, args ...any) {
		if _, err := st.W.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO sources (id, kind, name) VALUES ('s1', 'jellyfin', 'S')`)
	exec(`INSERT INTO catalog_views (source_id, view_key, source_kind, per_user, indexed_at) VALUES ('s1', '', 'jellyfin', 1, 1)`)
	row := func(item, kind, imdb, tmdb string, added int64) {
		exec(`INSERT INTO catalog_items (source_id, view_key, item_id, kind, title, sort_title, imdb, tmdb, added, dedup_key, row_hash, indexed_at)
			VALUES ('s1', '', ?, ?, ?, ?, ?, ?, ?, ?, 0, 1)`, item, kind, item, item, imdb, tmdb, added, kind+":"+item)
	}
	row("heat", "movie", "tt0113277", "949", 100)
	row("show", "series", "", "1399", 200)
	row("ep", "episode", "tt5555555", "", 300)
	row("kept", "movie", "tt0000002", "", 400)
}
