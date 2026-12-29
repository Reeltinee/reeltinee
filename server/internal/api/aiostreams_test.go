//go:build unix

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	_ "github.com/reeltinee/reeltinee/internal/source/aiostreams"
)

// An AIOStreams instance: a trending film catalog with Heat (which the
// household's library holds, by IMDb ID) and Heat 2 (which it doesn't), a
// trending series catalog, and a film catalog that searches. Its manifest
// URL's path stands for AIOStreams's UUID and encrypted configuration,
// which must never show.
var (
	aioNextYear = time.Now().Year() + 1
	aioSoon     = time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 20)
	aioSoonShow = time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 5)
)

const (
	aioSecret = "/stremio/5f1e-uuid/eyJkZWJyaWRLZXkiOiJzZWNyZXQifQ"
	aioEnv    = "REELTINEE_AIOSTREAMS_API_TEST"
)

type aioFixture struct {
	*fixture
	addon      *httptest.Server
	root, ann  string
	annID      string
	lib, aio   string
	heat       source.Ref // the library's
	aioHeat2   source.Ref
	manifest   string
	slowCalled chan struct{}
	// slowLeft gets a value when Home gives up on a slow request (its
	// context ends); slowRelease, closed at cleanup, ends the rest.
	slowLeft    chan struct{}
	slowRelease chan struct{}

	mu sync.Mutex
	// coldHold, if set, holds the addon's answer to a search for "cold"
	// until it is closed.
	coldHold chan struct{}
	// streamReqs are the stream requests the addon answered, by path.
	streamReqs []string
}

// streamRequests are the stream paths the addon was asked for.
func (x *aioFixture) streamRequests() []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return slices.Clone(x.streamReqs)
}

func newAIOFixture(t *testing.T) *aioFixture {
	t.Helper()
	f := newFixture(t, 0)
	x := &aioFixture{fixture: f, slowCalled: make(chan struct{}, 10), slowLeft: make(chan struct{}, 10), slowRelease: make(chan struct{})}
	media := f.up.URL + "/media/heat2.mkv"
	x.addon = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/slow/") {
			// It never answers: only the caller's giving up ends it.
			x.slowCalled <- struct{}{}
			select {
			case <-r.Context().Done():
				select {
				case x.slowLeft <- struct{}{}:
				default:
				}
			case <-x.slowRelease:
			}
			return
		}
		p, ok := strings.CutPrefix(r.URL.EscapedPath(), aioSecret)
		if !ok {
			http.NotFound(w, r)
			return
		}
		js := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(v)
		}
		if strings.HasPrefix(p, "/stream/") {
			x.mu.Lock()
			x.streamReqs = append(x.streamReqs, p)
			x.mu.Unlock()
		}
		if streamedAddon(w, r, p, f.up.URL) {
			return
		}
		heat := map[string]any{"id": "tt0113277", "type": "movie", "name": "Heat", "releaseInfo": "1995", "imdbRating": "8.3"}
		// Heat 2 is out next year, Soon in a few weeks and Soon Show in
		// a few days; Thief is long out.
		heat2 := map[string]any{"id": "tmdb:1000949", "type": "movie", "name": "Heat 2", "year": aioNextYear, "poster": "https://img.test/h2.jpg",
			"description": "The sequel."}
		thief := map[string]any{"id": "tt0083190", "type": "movie", "name": "Thief", "releaseInfo": "1981", "released": "1981-03-27T00:00:00.000Z"}
		soon := map[string]any{"id": "tmdb:2000001", "type": "movie", "name": "Soon", "released": aioSoon.Format("2006-01-02T15:04:05.000Z"),
			"description": "Not out yet."}
		soonShow := map[string]any{"id": "tmdb:3000001", "type": "series", "name": "Soon Show", "released": aioSoonShow.Format(time.RFC3339)}
		switch p {
		case "/manifest.json":
			js(map[string]any{"catalogs": []map[string]any{
				{"type": "movie", "id": "f00dbabe.tmdb.trending", "name": "Trending Movies"},
				{"type": "series", "id": "f00dbabe.tmdb.trending", "name": "Trending Shows"},
				{"type": "movie", "id": "f00dbabe.tmdb.search", "name": "Search", "extra": []map[string]any{{"name": "search", "isRequired": true}}},
			}})
		case "/catalog/movie/f00dbabe.tmdb.trending.json":
			js(map[string]any{"metas": []any{heat, heat2, soon, thief}})
		case "/catalog/series/f00dbabe.tmdb.trending.json":
			js(map[string]any{"metas": []any{map[string]any{"id": "tt0903747", "type": "series", "name": "Breaking Bad"}, soonShow}})
		case "/meta/movie/tmdb:2000001.json":
			js(map[string]any{"meta": soon})
		case "/catalog/movie/f00dbabe.tmdb.search/search=cold.json":
			// A cold TMDB search: it answers, but late.
			x.mu.Lock()
			hold := x.coldHold
			x.mu.Unlock()
			if hold != nil {
				<-hold
			}
			js(map[string]any{"metas": []any{
				map[string]any{"id": "tmdb:8000001", "type": "movie", "name": "Cold One", "releaseInfo": "2001"},
				map[string]any{"id": "tmdb:8000002", "type": "movie", "name": "Cold Two", "releaseInfo": "2002"},
				map[string]any{"id": "tmdb:8000003", "type": "movie", "name": "Cold Three", "releaseInfo": "2003"},
			}})
		case "/catalog/movie/f00dbabe.tmdb.search/search=heat.json":
			js(map[string]any{"metas": []any{heat, map[string]any{"id": "tt9999991", "type": "movie", "name": "Heat Wave"}}})
		case "/catalog/movie/f00dbabe.tmdb.search/search=comet.json":
			// The library's The Paper Comet (2026) under two other TMDB
			// records; then another year's and one with
			// no year, which are other films as far as anyone can tell.
			js(map[string]any{"metas": []any{
				map[string]any{"id": "tmdb:9000011", "type": "movie", "name": "The Paper Comet", "year": 2026},
				map[string]any{"id": "tmdb:9000012", "type": "movie", "name": "The Paper Comet", "releaseInfo": "2026"},
				map[string]any{"id": "tmdb:5000097", "type": "movie", "name": "The Paper Comet", "releaseInfo": "1997"},
				map[string]any{"id": "tmdb:5000000", "type": "movie", "name": "The Paper Comet"},
			}})
		case "/catalog/movie/f00dbabe.tmdb.search/search=moana.json":
			// The library's Moana (2026) by another TMDB ID; then Moana
			// (2016) three times: by TMDB ID, by its IMDb ID (shared with
			// the first) and by another TMDB record.
			js(map[string]any{"metas": []any{
				map[string]any{"id": "tmdb:6000026", "type": "movie", "name": "Moana", "releaseInfo": "2026"},
				map[string]any{"id": "tmdb:277834", "type": "movie", "name": "Moana", "releaseInfo": "2016", "imdb_id": "tt3521164"},
				map[string]any{"id": "tt3521164", "type": "movie", "name": "Moana"},
				map[string]any{"id": "tmdb:7000016", "type": "movie", "name": "Moana!", "year": "2016"},
			}})
		case "/meta/movie/tmdb:1000949.json":
			js(map[string]any{"meta": heat2})
		case "/meta/series/tt7777777.json":
			// A meta whose links and an unknown key point back at the
			// addon, plainly and query-escaped (for the raw meta view).
			addon := "http://" + r.Host + aioSecret
			js(map[string]any{"meta": map[string]any{
				"id": "tt7777777", "type": "series", "name": "Raw Show", "releaseInfo": "2008-2013", "status": "Ended",
				"runtime": "47 min", "year": 2008, "big": json.Number("12345678901234567890"),
				"links":         []any{map[string]any{"name": "AMC", "category": "Networks", "url": "stremio:///discover/" + url.QueryEscape(addon+"/manifest.json") + "/series/x"}},
				"poster":        addon + "/poster/tt7777777.jpg",
				"behaviorHints": map[string]any{"configurable": true, "5f1e-uuid-note": "seen at eyJkZWJyaWRLZXkiOiJzZWNyZXQifQ"},
				"videos":        []any{map[string]any{"id": "tt7777777:1:1", "season": 1, "episode": 1, "title": "Pilot", "released": "2008-01-20T00:00:00.000Z"}},
			}})
		case "/stream/movie/tmdb:1000949.json":
			js(map[string]any{"streams": []map[string]any{{"name": "torrent", "infoHash": "abcdef"}, {"name": "RD 1080p", "url": media}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(x.addon.Close)
	t.Cleanup(func() { close(x.slowRelease) }) // before Close, which waits for handlers
	x.manifest = x.addon.URL + aioSecret + "/manifest.json"
	t.Setenv(aioEnv, x.manifest)

	_, x.root = f.user("root", true)
	x.annID, x.ann = f.user("ann", false)
	setCatalog("aiolib", "", source.Catalog{Items: []source.Item{
		{ID: "lib-heat", Kind: source.KindMovie, Title: "Heat", Year: 1995, Category: "c1", ProviderIDs: source.ProviderIDs{"imdb": "tt0113277"}},
	}})
	x.lib = f.playSource(x.root, "fakeplay", "aiolib")
	// The addon and the media are on loopback: allow-listed by host.
	w := f.do("POST", "/api/v1/admin/sources", x.root, map[string]any{"kind": "aiostreams", "name": "AIOStreams",
		"config": map[string]any{"manifest_url_env": aioEnv}, "allow_hosts": []string{"127.0.0.1"}})
	expect(t, w, http.StatusCreated, "")
	x.aio = decode[Source](t, w).ID
	f.index()
	x.heat = source.Ref{Source: x.lib, Item: "lib-heat"}
	x.aioHeat2 = source.Ref{Source: x.aio, Item: "movie:tmdb:1000949"}
	return x
}

// assertNoAIOURL fails if s shows the manifest URL or its secret path.
func assertNoAIOURL(t *testing.T, s string) {
	t.Helper()
	for _, x := range []string{aioSecret, "eyJkZWJyaWRLZXki", "5f1e-uuid"} {
		if strings.Contains(s, x) {
			t.Fatalf("%q shows the manifest URL", s)
		}
	}
}

// The admin API takes the variable's name, never a URL, and shows whether
// the variable is set.
func TestAIOStreamsAdmin(t *testing.T) {
	x := newAIOFixture(t)
	url := "https://aio.test" + aioSecret + "/manifest.json"
	for _, cfg := range []map[string]any{
		{"manifest_url": url},
		{"manifest_url_env": url},
		{"manifest_url_env": aioEnv, "url": "https://aio.test/"},
		{"manifest_url_env": aioEnv, "extra": map[string]any{"base": url}},
	} {
		w := x.do("POST", "/api/v1/admin/sources", x.root, map[string]any{"kind": "aiostreams", "name": "A", "config": cfg})
		expect(t, w, http.StatusBadRequest, "")
		if !strings.Contains(w.Body.String(), "manifest_url_env") || !strings.Contains(w.Body.String(), "REELTINEE_AIOSTREAMS_") {
			t.Errorf("%v: answer %s doesn't say what to do", cfg, w.Body.String())
		}
		assertNoAIOURL(t, w.Body.String())
	}
	for _, name := range []string{"HOME", "REELTINEE_SECRET", "reeltinee_aiostreams_x"} {
		w := x.do("POST", "/api/v1/admin/sources", x.root, map[string]any{"kind": "aiostreams", "name": "A",
			"config": map[string]any{"manifest_url_env": name}})
		expect(t, w, http.StatusBadRequest, "")
	}
	w := x.do("PATCH", "/api/v1/admin/sources/"+x.aio, x.root, map[string]any{"config": map[string]any{"manifest_url": url}})
	expect(t, w, http.StatusBadRequest, "")
	assertNoAIOURL(t, w.Body.String())

	w = x.do("GET", "/api/v1/admin/sources/"+x.aio, x.root, nil)
	expect(t, w, http.StatusOK, "")
	assertNoAIOURL(t, w.Body.String())
	got := decode[Source](t, w)
	if got.Config["manifest_url_env"] != aioEnv || !got.EnvSet["manifest_url_env"] || got.Status == nil || !got.Status.Loaded ||
		got.Status.Identity != "shared" {
		t.Fatalf("source %s", w.Body.String())
	}
	t.Setenv(aioEnv, "")
	if got := decode[Source](t, x.do("GET", "/api/v1/admin/sources/"+x.aio, x.root, nil)); got.EnvSet["manifest_url_env"] {
		t.Fatalf("env_set with the variable empty: %v", got.EnvSet)
	}
	// Other sources show none.
	if got := decode[Source](t, x.do("GET", "/api/v1/admin/sources/"+x.lib, x.root, nil)); got.EnvSet != nil {
		t.Fatalf("env_set on a fake source: %v", got.EnvSet)
	}
	if !slices.Contains(decode[SourceKinds](t, x.do("GET", "/api/v1/admin/source-kinds", x.root, nil)).Kinds, "aiostreams") {
		t.Fatal("aiostreams is not a source kind")
	}
}

func (x *aioFixture) home(tok string) []HomeRow {
	x.t.Helper()
	w := x.do("GET", "/api/v1/home", tok, nil)
	expect(x.t, w, http.StatusOK, "")
	assertNoAIOURL(x.t, w.Body.String())
	return decode[Home](x.t, w).Rows
}

func rowIDs(rows []HomeRow) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

// Home has AIOStreams's trending rows after favorites and before
// recently_added, then coming_soon; a film the library holds is the
// library's copy. An addon that fails or is slow leaves them out, never
// failing Home.
func TestAIOStreamsHome(t *testing.T) {
	x := newAIOFixture(t)
	rows := x.home(x.ann)
	movies, series := "shelf_"+x.aio+"_movie_tmdb_trending", "shelf_"+x.aio+"_series_tmdb_trending"
	ids := rowIDs(rows)
	want := []string{"continue_watching", "up_next", "recordings", "favorites", movies, series, "coming_soon", "recently_added", "top_rated", "on_now", "recent_channels", "start_series", "new_films", "new_series", "ready_for_you"}
	if !slices.Equal(ids, want) {
		t.Fatalf("rows %v, want %v", ids, want)
	}
	m := rows[4]
	if m.Title != "Trending Movies" || len(m.Items) != 2 {
		t.Fatalf("row %+v", m)
	}
	if m.Items[0].Ref != x.heat.String() || m.Items[0].Source.Kind != "fakeplay" {
		t.Errorf("Heat is %+v, want the library's copy", m.Items[0])
	}
	if it := m.Items[1]; it.Title != "Thief" || it.Year != 1981 || it.Released != "1981-03-27" || it.Source.Kind != "aiostreams" {
		t.Errorf("Thief is %+v", it)
	}
	// Neither is from a media library: the household's Heat here is a
	// shared non-library source's.
	if m.Items[0].Owned || m.Items[1].Owned {
		t.Errorf("owned: Heat %v, Thief %v", m.Items[0].Owned, m.Items[1].Owned)
	}
	if s := rows[5]; s.Title != "Trending Shows" || len(s.Items) != 1 || s.Items[0].Kind != "series" {
		t.Errorf("series row %+v", s)
	}
	// Not out yet: coming soon, soonest first, Heat 2 (a year, no date)
	// last.
	soon := rows[6]
	if soon.Title != "Coming soon" || !slices.Equal(titles(itemsOf(soon)), []string{"Soon Show", "Soon", "Heat 2"}) {
		t.Fatalf("coming soon %+v", soon)
	}
	if it := soon.Items[1]; it.Ref != (source.Ref{Source: x.aio, Item: "movie:tmdb:2000001"}).String() || it.Released != aioSoon.Format("2006-01-02") ||
		it.Kind != "movie" || it.Owned {
		t.Errorf("Soon is %+v", it)
	}
	if it := soon.Items[2]; it.Ref != x.aioHeat2.String() || it.Year != aioNextYear || it.Released != "" {
		t.Errorf("Heat 2 is %+v", it)
	}
	if it := soon.Items[0]; it.Kind != "series" || it.Released != aioSoonShow.Format("2006-01-02") {
		t.Errorf("Soon Show is %+v", it)
	}

	// The variable unset: Home without the rows, and a warning.
	t.Setenv(aioEnv, "")
	if ids := rowIDs(x.home(x.ann)); slices.Contains(ids, movies) || slices.Contains(ids, "coming_soon") || len(ids) != 12 {
		t.Fatalf("rows %v with the addon failing", ids)
	}
	if !strings.Contains(x.logs.String(), "home: shelves unavailable") {
		t.Errorf("no warning logged")
	}

	// A slow addon holds Home up for no more than shelfTimeout: it never
	// answers, so Home answering at all is shelfTimeout ending the wait,
	// and the addon sees its request given up. (No bound on how long Home
	// took: on a loaded runner under -race the other rows alone can take
	// seconds.)
	old := shelfTimeout
	shelfTimeout = 200 * time.Millisecond
	t.Cleanup(func() { shelfTimeout = old })
	t.Setenv(aioEnv, x.addon.URL+"/slow"+aioSecret+"/manifest.json")
	ids = rowIDs(x.home(x.ann))
	if slices.Contains(ids, movies) || len(ids) != 12 {
		t.Fatalf("rows %v with a slow addon", ids)
	}
	select {
	case <-x.slowCalled:
	default:
		t.Fatal("the slow addon was never asked")
	}
	select {
	case <-x.slowLeft:
	case <-time.After(time.Minute):
		t.Error("Home never gave up on the slow addon")
	}
	assertNoAIOURL(t, x.logs.String())
}

// AIOStreams's search results join the index's; one the library holds
// (by provider ID) is the library's. The live-only result opens and plays
// as a remote stream, from its first stream with a URL.
func TestAIOStreamsSearchAndPlay(t *testing.T) {
	x := newAIOFixture(t)
	w := x.do("GET", "/api/v1/search?q=heat", x.ann, nil)
	expect(t, w, http.StatusOK, "")
	items := decode[Items](t, w).Items
	if got := titles(items); !slices.Equal(got, []string{"Heat", "Heat Wave"}) {
		t.Fatalf("search %v", got)
	}
	if items[0].Ref != x.heat.String() || items[1].Source.Kind != "aiostreams" {
		t.Fatalf("results %+v", items)
	}
	if got := titles(decode[Items](t, x.do("GET", "/api/v1/search?q=heat&kinds=series", x.ann, nil)).Items); len(got) != 0 {
		t.Errorf("series search %v", got)
	}

	w = x.do("GET", "/api/v1/items/"+x.aioHeat2.String(), x.ann, nil)
	expect(t, w, http.StatusOK, "")
	if d := decode[Detail](t, w); d.Title != "Heat 2" || d.Overview != "The sequel." {
		t.Errorf("detail %s", w.Body.String())
	}
	tk := x.play(x.ann, x.aioHeat2, "chrome")
	if tk.Method == "direct" || tk.Method == "" {
		t.Errorf("ticket %+v: a remote stream is never played direct", tk)
	}
	seen := false
	for _, r := range x.up.requests() {
		seen = seen || r.URL.Path == "/media/heat2.mkv"
	}
	if !seen {
		t.Error("the stream's URL was never read")
	}
	assertNoAIOURL(t, x.logs.String())
}

// A cold catalog search that misses the search's deadline makes the
// answer incomplete, and keeps "more" for the kinds that source serves,
// on the first page and on a kind's own (Show more): a short list isn't
// presented as all there is ("man" found 7 films on a cold search, with no
// "more", and 44 once warm). Asked again once the catalog has answered,
// the search is complete, with no "more" beyond what was found.
func TestAIOStreamsColdSearchIncomplete(t *testing.T) {
	x := newAIOFixture(t)
	old := sourceSearchTimeout
	sourceSearchTimeout = 100 * time.Millisecond
	t.Cleanup(func() { sourceSearchTimeout = old })
	hold := make(chan struct{})
	answer := sync.OnceFunc(func() { close(hold) })
	defer answer()
	x.mu.Lock()
	x.coldHold = hold
	x.mu.Unlock()
	search := func(query string) Items {
		t.Helper()
		w := x.do("GET", "/api/v1/search?"+query, x.ann, nil)
		expect(t, w, http.StatusOK, "")
		return decode[Items](t, w)
	}
	r := search("q=cold&limit=50")
	if len(r.Items) != 0 || !r.Incomplete || !slices.Equal(r.More, []string{"movie", "series"}) {
		t.Fatalf("cold search: %v, incomplete %v, more %v", titles(r.Items), r.Incomplete, r.More)
	}
	r = search("q=cold&kinds=movie&limit=100")
	if !r.Incomplete || !slices.Equal(r.More, []string{"movie"}) {
		t.Fatalf("cold show more: %v, incomplete %v, more %v", titles(r.Items), r.Incomplete, r.More)
	}
	// The catalog's search went on, and answers the same search.
	answer()
	waitLateSearches(t, x.svc)
	r = search("q=cold&limit=50")
	if got := titles(r.Items); !slices.Equal(got, []string{"Cold One", "Cold Two", "Cold Three"}) || r.Incomplete || len(r.More) != 0 {
		t.Errorf("warm search: %v, incomplete %v, more %v", got, r.Incomplete, r.More)
	}
	r = search("q=cold&kinds=movie&limit=100")
	if len(r.Items) != 3 || r.Incomplete || len(r.More) != 0 {
		t.Errorf("warm show more: %v, incomplete %v, more %v", titles(r.Items), r.Incomplete, r.More)
	}
}

// A streamed search result for a film the library holds is dropped when
// its title and year match the library's copy, though its provider IDs
// don't; streamed results for one
// film are kept once; another year's film, or one with no year, is kept.
// Owned tells the library's results from the streamed ones.
func TestAIOStreamsSearchSameTitle(t *testing.T) {
	x := newAIOFixture(t)
	// A media library (Plex, say) holding The Paper Comet and Moana (2026).
	setCatalog("aioown", "", source.Catalog{Items: []source.Item{
		{ID: "own-comet", Kind: source.KindMovie, Title: "The Paper Comet", Year: 2026, Category: "c1",
			ProviderIDs: source.ProviderIDs{"tmdb": "9000013", "imdb": "tt9999981"}},
		{ID: "own-moana", Kind: source.KindMovie, Title: "Moana", Year: 2026, Category: "c1", ProviderIDs: source.ProviderIDs{"tmdb": "1087192"}},
	}})
	own := x.playSource(x.root, "fakesharedlib", "aioown")
	x.index()
	type hit struct {
		title string
		year  int
		owned bool
	}
	search := func(q string) []hit {
		t.Helper()
		w := x.do("GET", "/api/v1/search?kinds=movie&q="+q, x.ann, nil)
		expect(t, w, http.StatusOK, "")
		var out []hit
		for _, it := range decode[Items](t, w).Items {
			if it.Owned == nil {
				t.Fatalf("%s %q: no owned", q, it.Title)
			}
			if *it.Owned != (it.Source.ID == own) {
				t.Errorf("%s %q from %s: owned %v", q, it.Title, it.Source.Kind, *it.Owned)
			}
			out = append(out, hit{it.Title, it.Year, *it.Owned})
		}
		return out
	}
	if got, want := search("comet"), []hit{{"The Paper Comet", 2026, true}, {"The Paper Comet", 1997, false}, {"The Paper Comet", 0, false}}; !slices.Equal(got, want) {
		t.Errorf("comet %v, want %v", got, want)
	}
	if got, want := search("moana"), []hit{{"Moana", 2026, true}, {"Moana", 2016, false}}; !slices.Equal(got, want) {
		t.Errorf("moana %v, want %v", got, want)
	}
	// With channels searched too, results carry owned alike: Heat here
	// is from a shared source that is no media library (IPTV, say).
	w := x.do("GET", "/api/v1/search?q=heat", x.ann, nil)
	expect(t, w, http.StatusOK, "")
	for _, it := range decode[Items](t, w).Items {
		if it.Owned == nil || *it.Owned {
			t.Errorf("heat %q from %s: owned %v", it.Title, it.Source.Kind, it.Owned)
		}
	}
}

func (x *aioFixture) landing(tok, query string) Landing {
	x.t.Helper()
	w := x.do("GET", "/api/v1/library/landing"+query, tok, nil)
	expect(x.t, w, http.StatusOK, "")
	assertNoAIOURL(x.t, w.Body.String())
	return decode[Landing](x.t, w)
}

// The library's landing has Home's coming soon row, of its kind; with
// nothing coming (the addon down), none.
func TestAIOStreamsLandingComingSoon(t *testing.T) {
	x := newAIOFixture(t)
	l := x.landing(x.ann, "")
	if l.ComingSoon == nil || l.ComingSoon.ID != "coming_soon" || l.ComingSoon.Title != "Coming soon" ||
		!slices.Equal(titles(itemsOf(*l.ComingSoon)), []string{"Soon Show", "Soon", "Heat 2"}) {
		t.Fatalf("coming soon %+v", l.ComingSoon)
	}
	if l := x.landing(x.ann, "?kind=movie"); l.ComingSoon == nil || !slices.Equal(titles(itemsOf(*l.ComingSoon)), []string{"Soon", "Heat 2"}) {
		t.Fatalf("films coming soon %+v", l.ComingSoon)
	}
	if l := x.landing(x.ann, "?kind=series"); l.ComingSoon == nil || !slices.Equal(titles(itemsOf(*l.ComingSoon)), []string{"Soon Show"}) {
		t.Fatalf("shows coming soon %+v", l.ComingSoon)
	}
	t.Setenv(aioEnv, "")
	w := x.do("GET", "/api/v1/library/landing", x.ann, nil)
	expect(t, w, http.StatusOK, "")
	if strings.Contains(w.Body.String(), "coming_soon") {
		t.Fatalf("landing %s with the addon down", w.Body.String())
	}
}

// A title not out yet has its page, with its release date, and can be
// a favorite ahead of time: on Home's favorites until it is taken off.
func TestAIOStreamsUnreleasedFavorite(t *testing.T) {
	x := newAIOFixture(t)
	soon := source.Ref{Source: x.aio, Item: "movie:tmdb:2000001"}
	path := "/api/v1/items/" + soon.String()
	w := x.do("GET", path, x.ann, nil)
	expect(t, w, http.StatusOK, "")
	if d := decode[Detail](t, w); d.Title != "Soon" || d.Released != aioSoon.Format("2006-01-02") || d.Overview != "Not out yet." || d.Favorite {
		t.Fatalf("detail %s", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"released":"`+aioSoon.Format("2006-01-02")+`"`) {
		t.Errorf("released isn't a date: %s", w.Body.String())
	}
	// Heat 2, out next year by its year alone, has no date to show.
	w = x.do("GET", "/api/v1/items/"+x.aioHeat2.String(), x.ann, nil)
	expect(t, w, http.StatusOK, "")
	if strings.Contains(w.Body.String(), `"released"`) {
		t.Errorf("Heat 2 %s", w.Body.String())
	}

	favs := func() []string {
		for _, r := range x.home(x.ann) {
			if r.ID == "favorites" {
				var out []string
				for _, it := range r.Items {
					out = append(out, it.Ref)
				}
				return out
			}
		}
		t.Fatal("no favorites row")
		return nil
	}
	expect(t, x.do("PUT", path+"/favorite", x.ann, nil), http.StatusNoContent, "")
	if d := decode[Detail](t, x.do("GET", path, x.ann, nil)); !d.Favorite {
		t.Error("not a favorite after PUT")
	}
	if got := favs(); !slices.Equal(got, []string{soon.String()}) {
		t.Errorf("favorites %v", got)
	}
	// Someone else's favorites are their own.
	if d := decode[Detail](t, x.do("GET", path, x.root, nil)); d.Favorite {
		t.Error("root's favorite too")
	}
	expect(t, x.do("DELETE", path+"/favorite", x.ann, nil), http.StatusNoContent, "")
	if d := decode[Detail](t, x.do("GET", path, x.ann, nil)); d.Favorite {
		t.Error("still a favorite after DELETE")
	}
	if got := favs(); len(got) != 0 {
		t.Errorf("favorites %v after DELETE", got)
	}
}

// Admins can read the addon's raw meta for one of the source's items, with
// the manifest URL redacted wherever it shows; no one else can.
func TestAIOStreamsRawMeta(t *testing.T) {
	x := newAIOFixture(t)
	path := func(src string, ref source.Ref) string {
		return "/api/v1/admin/sources/" + src + "/raw?ref=" + url.QueryEscape(ref.String())
	}
	show := source.Ref{Source: x.aio, Item: "series:tt7777777"}

	w := x.do("GET", path(x.aio, show), x.root, nil)
	expect(t, w, http.StatusOK, "")
	body := w.Body.String()
	assertNoAIOURL(t, body)
	if strings.Contains(body, "eyJkZWJyaWRLZXkiOiJzZWNyZXQifQ") || strings.Contains(body, url.QueryEscape(aioSecret)) {
		t.Fatalf("raw meta shows the configuration: %s", body)
	}
	got := decode[RawMeta](t, w)
	if got.Ref != show.String() {
		t.Errorf("ref %q", got.Ref)
	}
	var raw struct {
		Meta map[string]json.RawMessage `json:"meta"`
	}
	if err := json.Unmarshal(got.Raw, &raw); err != nil {
		t.Fatalf("raw %s: %v", got.Raw, err)
	}
	m := raw.Meta
	for k, want := range map[string]string{
		"releaseInfo": `"2008-2013"`, "status": `"Ended"`, "year": "2008", "big": "12345678901234567890",
		"poster": `"[redacted]/poster/tt7777777.jpg"`,
	} {
		if string(m[k]) != want {
			t.Errorf("%s = %s, want %s", k, m[k], want)
		}
	}
	for _, want := range []string{`"season":1`, `"category":"Networks"`, `stremio:///discover/[redacted]`, `"[redacted]-note":"seen at [redacted]"`} {
		if !strings.Contains(string(got.Raw), want) {
			t.Errorf("raw meta lacks %s: %s", want, got.Raw)
		}
	}
	// An episode's is its series'.
	ep := source.Ref{Source: x.aio, Item: "episode:tt7777777/tt7777777:1:1"}
	if w := x.do("GET", path(x.aio, ep), x.root, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Raw Show") {
		t.Errorf("episode: %d %s", w.Code, w.Body.String())
	}

	// Admins only.
	expect(t, x.do("GET", path(x.aio, show), x.ann, nil), http.StatusForbidden, "")
	expect(t, x.do("GET", path(x.aio, show), "", nil), http.StatusUnauthorized, "")

	// The ref must be the source's own, and the source must have a raw view.
	expect(t, x.do("GET", "/api/v1/admin/sources/"+x.aio+"/raw?ref=nope!", x.root, nil), http.StatusBadRequest, "bad_request")
	expect(t, x.do("GET", "/api/v1/admin/sources/"+x.aio+"/raw", x.root, nil), http.StatusBadRequest, "bad_request")
	expect(t, x.do("GET", path(x.aio, x.heat), x.root, nil), http.StatusBadRequest, "bad_request")
	expect(t, x.do("GET", path(x.lib, x.heat), x.root, nil), http.StatusBadRequest, "not_supported")
	expect(t, x.do("GET", path("nosuch", show), x.root, nil), http.StatusNotFound, "")
	expect(t, x.do("GET", path(x.aio, source.Ref{Source: x.aio, Item: "series:tt0000001"}), x.root, nil), http.StatusNotFound, "")
	expect(t, x.do("GET", path(x.aio, source.Ref{Source: x.aio, Item: "bogus"}), x.root, nil), http.StatusNotFound, "")

	// The addon unreachable: an error that doesn't show the URL either.
	t.Setenv(aioEnv, x.addon.URL+"/gone"+aioSecret+"/manifest.json")
	w = x.do("GET", path(x.aio, show), x.root, nil)
	expect(t, w, http.StatusNotFound, "")
	assertNoAIOURL(t, w.Body.String())
	x.addon.Close()
	w = x.do("GET", path(x.aio, show), x.root, nil)
	expect(t, w, http.StatusBadGateway, "source_unavailable")
	assertNoAIOURL(t, w.Body.String())
	assertNoAIOURL(t, x.logs.String())
}
