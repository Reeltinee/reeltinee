package aiostreams

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// secretPath is the part of the fake addon's manifest URL that stands for
// AIOStreams's UUID and encrypted configuration: it must never show.
const secretPath = "/stremio/0b5e-uuid/eyJkZWJyaWQiOiJzZWNyZXQifQ"

const testEnv = "REELTINEE_AIOSTREAMS_TEST"

// fakeAddon is an AIOStreams instance: trending and searchable catalogs,
// a series meta with episodes, and streams for a film and an episode.
type fakeAddon struct {
	t *testing.T

	mu   sync.Mutex
	hits map[string]int
	fail map[string]int // status to answer, by path under the secret
	// cdn is the debrid CDN's URL: another host (localhost, where the
	// addon is 127.0.0.1).
	cdn string
	// hold, if set, holds each answer until it is closed.
	hold chan struct{}
}

func (f *fakeAddon) count(p string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[p]
}

func (f *fakeAddon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p, ok := strings.CutPrefix(r.URL.EscapedPath(), secretPath)
	if !ok {
		f.playLink(w, r)
		return
	}
	f.mu.Lock()
	f.hits[p]++
	status, hold := f.fail[p], f.hold
	f.mu.Unlock()
	if hold != nil {
		<-hold
	}
	if status != 0 {
		http.Error(w, "nope "+secretPath, status)
		return
	}
	js := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	self := "http://" + r.Host
	meta := func(id, typ, name string, year any) map[string]any {
		return map[string]any{"id": id, "type": typ, "name": name, "poster": "https://img.test/" + id + ".jpg",
			"releaseInfo": year, "imdbRating": "7.9", "genres": []string{"Crime"}, "description": name + "."}
	}
	switch p {
	case "/manifest.json":
		js(map[string]any{"id": "aiostreams", "catalogs": []map[string]any{
			{"type": "tv", "id": "abc1234.tv", "name": "TV"},
			{"type": "movie", "id": "abc1234.tmdb.popular", "name": "Popular Movies", "extra": []map[string]any{{"name": "search"}, {"name": "skip"}}},
			{"type": "movie", "id": "abc1234.tmdb.trending", "name": "Trending"},
			{"type": "series", "id": "abc1234.tmdb.trending", "name": "Trending", "extra": []map[string]any{{"name": "genre"}}},
			{"type": "series", "id": "abc1234.tmdb.search", "name": "Search Shows", "extra": []map[string]any{{"name": "search", "isRequired": true}}},
			{"type": "movie", "id": "abc1234.tmdb.genres", "name": "By genre", "extra": []map[string]any{
				{"name": "genre", "isRequired": true, "options": []string{"Action", "Science Fiction", "Drama"}}}},
			{"type": "movie", "id": "abc1234.cinemeta.year", "name": "By year", "extraSupported": []string{"genre"}, "extraRequired": []string{"genre"},
				"extra": []map[string]any{{"name": "genre", "isRequired": true, "options": []string{"2001", "1995", "1994"}}}},
		}})
	case "/catalog/movie/abc1234.tmdb.trending.json":
		js(map[string]any{"metas": []any{
			meta("tt0113277", "movie", "Heat", "1995"),
			meta("tmdb:1000949", "movie", "Heat 2", nextYear),
			map[string]any{"id": "", "type": "movie", "name": "No ID"},
		}})
	case "/catalog/series/abc1234.tmdb.trending.json":
		// Two shows yet to come out, and one just out, by their dates.
		soon, sooner, out := meta("tt0000901", "series", "Soon Show", nil), meta("tt0000902", "series", "Sooner Show", nil),
			meta("tt0000903", "series", "Just Out", nil)
		soon["released"] = daysFromNow(40).Format("2006-01-02T15:04:05.000Z")
		sooner["released"] = daysFromNow(10).Format(time.RFC3339)
		out["released"] = daysFromNow(-30).Format("2006-01-02T15:04:05.000Z")
		js(map[string]any{"metas": []any{meta("tt0903747", "series", "Breaking Bad", "2008–2013"), soon, out, sooner}})
	case "/catalog/movie/abc1234.tmdb.popular.json":
		js(map[string]any{"metas": []any{meta("tt0110912", "movie", "Pulp Fiction", "1994")}})
	case "/catalog/movie/abc1234.tmdb.popular/search=heat%20wave.json":
		js(map[string]any{"metas": []any{meta("tt0113277", "movie", "Heat", "1995"), meta("tt9999991", "movie", "Heat Wave", "2022"),
			meta("tt9999992", "movie", "Heatwave", "2020")}})
	case "/catalog/movie/abc1234.tmdb.popular/search=part.json":
		js(map[string]any{"metas": []any{meta("tt0000888", "movie", "Part", "2003")}})
	case "/catalog/movie/abc1234.tmdb.popular/search=late.json":
		// Empty the first time, as an addon still warming up answers.
		if f.count(p) == 1 {
			js(map[string]any{"metas": []any{}})
		} else {
			js(map[string]any{"metas": []any{meta("tt0000777", "movie", "Late", "2001")}})
		}
	case "/catalog/movie/abc1234.tmdb.genres/genre=Science%20Fiction.json":
		js(map[string]any{"metas": []any{meta("tt0000501", "movie", "Alien", "1979"), meta("tt0000502", "movie", "Aliens", "1986")}})
	case "/catalog/movie/abc1234.cinemeta.year/genre=1995.json":
		js(map[string]any{"metas": []any{meta("tt0113277", "movie", "Heat", "1995"), meta("tt0000504", "movie", "Se7en", "1995")}})
	case "/catalog/movie/abc1234.tmdb.popular/skip=1.json":
		js(map[string]any{"metas": []any{meta("tt0000503", "movie", "Page Two", "2003")}})
	case "/catalog/series/abc1234.tmdb.trending/genre=Crime.json":
		js(map[string]any{"metas": []any{meta("tt0903747", "series", "Breaking Bad", "2008–2013")}})
	case "/catalog/movie/abc1234.tmdb.popular/search=man.json":
		// Over maxBody, as a TMDB search catalog's answer to a short word can be.
		pad := strings.Repeat("x", 1<<20)
		var metas []any
		for i := range 10 {
			m := meta(fmt.Sprintf("tt%07d", 100+i), "movie", fmt.Sprintf("Man %d", i), "2001")
			m["description"] = pad
			metas = append(metas, m)
		}
		js(map[string]any{"metas": metas})
	case "/catalog/series/abc1234.tmdb.search/search=heat%20wave.json":
		js(map[string]any{"metas": []any{meta("tmdb:555", "series", "Heat Wave (series)", "2019-")}})
	case "/meta/series/tt0903747.json":
		m := meta("tt0903747", "series", "Breaking Bad", "2008–2013")
		m["runtime"] = "47 min"
		m["cast"] = []string{"Bryan Cranston"}
		m["logo"] = "https://img.test/bb-logo.png"
		// AIOStreams sends both lists, the same names in each.
		m["genre"] = []string{"crime", "Drama"}
		m["videos"] = []map[string]any{
			{"id": "tt0903747:2:1", "season": 2, "episode": 1, "title": "Seven Thirty-Seven", "released": "2009-03-08T00:00:00.000Z"},
			{"id": "tt0903747:1:2", "season": 1, "episode": 2, "name": "Cat's in the Bag...", "thumbnail": "https://img.test/e2.jpg"},
			{"id": "tt0903747:1:1", "season": 1, "episode": 1, "title": "Pilot", "overview": "Walt."},
			{"id": "tt0903747:0:1", "season": 0, "episode": 1, "title": "Special"},
		}
		js(map[string]any{"meta": m})
	case "/meta/movie/tt0113277.json":
		m := meta("tt0113277", "movie", "Heat", "1995")
		m["released"] = "1995-12-15T00:00:00.000Z"
		m["trailers"] = []map[string]any{{"source": "2GfZl4kuVNI", "type": "Trailer"}}
		m["runtime"] = "170"
		m["logo"] = "https://img.test/heat-logo.png"
		js(map[string]any{"meta": m})
	case "/meta/movie/tt0000404.json":
		js(map[string]any{"meta": nil})
	case "/stream/movie/tt0113277.json":
		js(map[string]any{"streams": []map[string]any{
			{"name": "[TB] 4K", "infoHash": "aabbccdd", "fileIdx": 0},
			{"name": "YouTube", "ytId": "2GfZl4kuVNI"},
			{"name": "magnet", "url": "magnet:?xt=urn:btih:aabbccdd"},
			{"name": "[RD+] 1080p", "url": self + "/dl/heat.mkv", "behaviorHints": map[string]any{
				"proxyHeaders": map[string]any{"request": map[string]string{"User-Agent": "AIOStreams", "Bad": "a\r\nInjected: 1"}}}},
			{"name": "[RD+] 720p", "url": self + "/dl/heat-720.mkv"},
		}})
	case "/stream/series/tt0903747:1:1.json":
		// AIOStreams's own play link, redirecting to the debrid CDN.
		js(map[string]any{"streams": []map[string]any{{"url": self + "/go/pilot", "behaviorHints": map[string]any{
			"proxyHeaders": map[string]any{"request": map[string]string{"X-Addon": "only-for-aiostreams"}}}}}})
	case "/meta/movie/tmdb:807.json":
		m := meta("tmdb:807", "movie", "Se7en", "1995")
		m["imdb_id"] = "tt0114369"
		js(map[string]any{"meta": m})
	case "/meta/movie/tmdb:950.json":
		js(map[string]any{"meta": meta("tmdb:950", "movie", "No IMDb", "2001")})
	case "/meta/series/tmdb:1399.json":
		m := meta("tmdb:1399", "series", "Thrones", "2011–2019")
		m["imdb_id"] = "tt0944947"
		m["videos"] = []map[string]any{{"id": "tmdb:1399:1:2", "season": 1, "episode": 2, "title": "Kingsroad"}}
		js(map[string]any{"meta": m})
	case "/stream/movie/tmdb:807.json", "/stream/series/tmdb:1399:1:2.json":
		// AIOStreams with no TMDB token of its own: one error stream.
		js(map[string]any{"streams": []map[string]any{{"name": "[❌] Prowlarr", "description": "Could not find metadata"}}})
	case "/stream/movie/tt0114369.json", "/stream/series/tt0944947:1:2.json", "/stream/movie/tmdb:950.json":
		js(map[string]any{"streams": []map[string]any{{"name": "[AIO] 2160p", "url": self + "/dl/ok.mkv"}}})
	case "/stream/movie/tmdb:949.json":
		js(map[string]any{"streams": []map[string]any{{"name": "[RD+] TMDB", "title": "Heat.1995.1080p.x264", "url": self + "/dl/ok.mkv"}}})
	case "/stream/movie/tt0000001.json":
		js(map[string]any{"streams": []map[string]any{{"infoHash": "ff"}}})
	case "/stream/movie/tt0000003.json":
		js(map[string]any{"streams": []map[string]any{{"url": self + "/dl/gone1"}, {"url": self + "/dl/ok.mkv"}}})
	case "/stream/movie/tt0000004.json":
		js(map[string]any{"streams": []map[string]any{{"url": self + "/go/metadata"}}})
	case "/stream/movie/tt0000005.json":
		js(map[string]any{"streams": []map[string]any{{"url": self + "/loop/0"}}})
	case "/stream/movie/tt0000006.json":
		js(map[string]any{"streams": []map[string]any{{"url": self + "/dl/gone1"}, {"url": self + "/dl/gone2"},
			{"url": self + "/dl/gone3"}, {"url": self + "/dl/gone4"}}})
	default:
		http.NotFound(w, r)
	}
}

// playLink serves the play links and what they redirect to.
func (f *fakeAddon) playLink(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	f.mu.Lock()
	f.hits[p]++
	f.mu.Unlock()
	switch {
	case p == "/dl/heat.mkv", p == "/dl/heat-720.mkv", p == "/dl/ok.mkv":
		if r.Header.Get("Range") != "bytes=0-0" {
			f.t.Errorf("%s asked for %q, not the first byte", p, r.Header.Get("Range"))
		}
		w.Header().Set("Content-Range", "bytes 0-0/1000")
		w.WriteHeader(http.StatusPartialContent)
		w.Write([]byte{0})
	case p == "/go/pilot":
		http.Redirect(w, r, f.cdn+"/dl/pilot.mkv?sig=cdn-secret", http.StatusFound)
	case p == "/go/metadata":
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	case strings.HasPrefix(p, "/loop/"):
		// Relative, each to the next.
		n := strings.TrimPrefix(p, "/loop/")
		http.Redirect(w, r, n+"x", http.StatusFound)
	default:
		http.NotFound(w, r)
	}
}

func newAddon(t *testing.T) (*Source, *fakeAddon, *httptest.Server) {
	t.Helper()
	f := &fakeAddon{t: t, hits: map[string]int{}, fail: map[string]int{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.hits["cdn"+r.URL.Path]++
		f.mu.Unlock()
		if r.Header.Get("X-Addon") != "" {
			t.Errorf("the addon's header went to the CDN")
		}
		if r.URL.Path != "/dl/pilot.mkv" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusPartialContent)
	}))
	t.Cleanup(cdn.Close)
	f.cdn = strings.Replace(cdn.URL, "127.0.0.1", "localhost", 1)
	t.Setenv(testEnv, srv.URL+secretPath+"/manifest.json")
	s, err := New(source.Config{ID: "src1", Settings: json.RawMessage(`{"manifest_url_env": "` + testEnv + `"}`), HTTP: srv.Client(),
		URLPolicy: source.URLPolicy{AllowHosts: []string{"127.0.0.1", "localhost"}}})
	if err != nil {
		t.Fatal(err)
	}
	return s, f, srv
}

// noURL fails if err quotes the addon's URL or its secret path.
func noURL(t *testing.T, err error, srvURL string) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	for _, s := range []string{secretPath, "eyJkZWJyaWQi", srvURL + "/stremio"} {
		if strings.Contains(err.Error(), s) {
			t.Fatalf("error %q quotes the URL (%s)", err, s)
		}
	}
}

// nextYear is a year no title has come out in yet.
var nextYear = time.Now().Year() + 1

// daysFromNow is midnight UTC n days from today.
func daysFromNow(n int) time.Time {
	return time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, n)
}

// A meta's released is an ISO timestamp, or sometimes a bare date; it
// gives the year when the meta has none.
func TestReleased(t *testing.T) {
	for in, want := range map[string]time.Time{
		"2026-12-12T00:00:00.000Z":  time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC),
		"2026-12-12T05:00:00Z":      time.Date(2026, 12, 12, 5, 0, 0, 0, time.UTC),
		"2026-12-12T05:00:00+02:00": time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC),
		"2026-12-12":                time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC),
		" 2026-12-12T00:00:00 ":     time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC),
		"":                          {},
		"soon":                      {},
		"12/12/2026":                {},
		"0001-01-01T00:00:00Z":      {},
	} {
		got, ok := released(in)
		if ok != !want.IsZero() || !got.Equal(want) {
			t.Errorf("released(%q) = %v, %v; want %v", in, got, ok, want)
		}
	}
	var m metaDTO
	if err := json.Unmarshal([]byte(`{"id":"tt1","type":"movie","name":"A","released":"2027-03-05T00:00:00.000Z"}`), &m); err != nil {
		t.Fatal(err)
	}
	it, ok := m.item("")
	if !ok || it.Year != 2027 || !it.Released.Equal(time.Date(2027, 3, 5, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("item %+v", it)
	}
	// A year the meta gives is kept.
	m.Year = "2026"
	if it, _ := m.item(""); it.Year != 2026 {
		t.Fatalf("year %d", it.Year)
	}
}

// The coming soon shelf lists each title once, soonest first: dates, then
// years alone, then neither, in their order; up to comingSoonMax.
func TestComingSoon(t *testing.T) {
	day := func(n int) time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, n) }
	got := ids(comingSoon([]source.Item{
		{ID: "none-1"},
		{ID: "year-2028", Year: 2028},
		{ID: "day-9", Released: day(9), Year: 2027},
		{ID: "year-2027", Year: 2027},
		{ID: "day-2", Released: day(2)},
		{ID: "none-2"},
		{ID: "day-9", Released: day(9), Year: 2027},
	}))
	if want := []string{"day-2", "day-9", "year-2027", "year-2028", "none-1", "none-2"}; !slices.Equal(got, want) {
		t.Fatalf("coming soon %v, want %v", got, want)
	}
	var many []source.Item
	for i := range 30 {
		many = append(many, source.Item{ID: strconv.Itoa(i), Released: day(30 - i)})
	}
	if got := comingSoon(many); len(got) != comingSoonMax || got[0].ID != "29" {
		t.Fatalf("%d items, first %v", len(got), ids(got[:1]))
	}
}

func ids(items []source.Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

func TestSettings(t *testing.T) {
	for _, tc := range []struct {
		settings string
		ok       bool
	}{
		{`{"manifest_url_env": "REELTINEE_AIOSTREAMS_MAIN"}`, true},
		{`{"manifest_url_env": " REELTINEE_AIOSTREAMS_2 "}`, true},
		{`{"manifest_url_env": "KLIEG_AIOSTREAMS_MAIN"}`, true}, // saved before the rename
		{`{"manifest_url_env": "KLIEG_AIOSTREAMS_"}`, false},
		{`{}`, false},
		{`{"manifest_url_env": "HOME"}`, false},
		{`{"manifest_url_env": "REELTINEE_AIOSTREAMS_"}`, false},
		{`{"manifest_url_env": "REELTINEE_AIOSTREAMS_lower"}`, false},
		{`{"manifest_url_env": "REELTINEE_SECRET_KEY"}`, false},
		{`{"manifest_url": "https://aio.test` + secretPath + `/manifest.json"}`, false},
		{`{"manifest_url_env": "REELTINEE_AIOSTREAMS_MAIN", "url": "https://aio.test` + secretPath + `"}`, false},
	} {
		_, err := New(source.Config{Settings: json.RawMessage(tc.settings)})
		if (err == nil) != tc.ok {
			t.Errorf("%s: err %v, want ok %v", tc.settings, err, tc.ok)
		}
		if err != nil && strings.Contains(err.Error(), secretPath) {
			t.Errorf("%s: error quotes the URL: %v", tc.settings, err)
		}
	}
	if s, err := New(source.Config{ID: "x", Settings: json.RawMessage(`{"manifest_url_env": "REELTINEE_AIOSTREAMS_MAIN"}`)}); err != nil {
		t.Fatal(err)
	} else if s.Identity() != source.Shared || s.Kind() != Kind || !source.Has(s, source.Play) || source.Has(s, source.Live) {
		t.Fatalf("identity %v kind %s capabilities %v", s.Identity(), s.Kind(), s.Capabilities())
	} else if _, lists := any(s).(source.Lister); lists {
		t.Fatal("an AIOStreams source must not be a Lister: its catalogs are unbounded")
	}
	if s, err := New(source.Config{ID: "x", Settings: json.RawMessage(`{"manifest_url_env": "KLIEG_AIOSTREAMS_MAIN"}`)}); err != nil || s.env != "REELTINEE_AIOSTREAMS_MAIN" {
		t.Fatalf("a source saved before the rename: %v, %v", s, err)
	}
}

// The manifest URL comes from the environment on every call: unset,
// empty or malformed, calls fail soft as unavailable, naming the variable
// and never the URL; set again, they work, with no rebuild.
func TestEnvResolution(t *testing.T) {
	s, _, srv := newAddon(t)
	ctx := context.Background()
	good := srv.URL + secretPath + "/manifest.json"
	for _, val := range []string{"", "   ", srv.URL + secretPath + "/other.json", "ftp://x" + secretPath + "/manifest.json",
		srv.URL + secretPath + "/manifest.json?token=1"} {
		t.Setenv(testEnv, val)
		_, err := s.Shelves(ctx, source.Viewer{}, 10)
		if !errors.Is(err, source.ErrUnavailable) || !strings.Contains(err.Error(), testEnv) {
			t.Fatalf("%q: Shelves err %v, want unavailable naming %s", val, err, testEnv)
		}
		noURL(t, err, srv.URL)
		if _, err := s.Search(ctx, source.Viewer{}, "heat wave", 10); !errors.Is(err, source.ErrUnavailable) {
			t.Fatalf("%q: Search err %v", val, err)
		}
		if _, err := s.Open(ctx, source.Viewer{}, "movie:tt0113277"); !errors.Is(err, source.ErrUnavailable) {
			t.Fatalf("%q: Open err %v", val, err)
		}
		if _, err := s.Detail(ctx, source.Viewer{}, "movie:tt0113277"); !errors.Is(err, source.ErrUnavailable) {
			t.Fatalf("%q: Detail err %v", val, err)
		}
	}
	t.Setenv(testEnv, good)
	if _, err := s.Shelves(ctx, source.Viewer{}, 10); err != nil {
		t.Fatal(err)
	}
}

// Shelves are the trending catalogs, films and series, in manifest order,
// with stable slugs less AIOStreams's hash; their items carry provider
// IDs, years and ratings. Without trending catalogs, the first film and
// series catalog that can be read plain.
func TestShelves(t *testing.T) {
	s, f, _ := newAddon(t)
	ctx := context.Background()
	shelves, err := s.Shelves(ctx, source.Viewer{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, sh := range shelves {
		got = append(got, sh.ID+"="+sh.Title+"/"+string(sh.Kind))
	}
	if want := []string{"movie_tmdb_trending=Trending movies/movie", "series_tmdb_trending=Trending shows/series", "coming_soon=Coming soon/"}; !slices.Equal(got, want) {
		t.Fatalf("shelves %v, want %v", got, want)
	}
	// What is yet to come out is on the coming soon shelf instead, soonest
	// first, a year without a date after the dates.
	if got, want := ids(shelves[0].Items), []string{"movie:tt0113277"}; !slices.Equal(got, want) {
		t.Fatalf("films %v, want %v", got, want)
	}
	if got, want := ids(shelves[1].Items), []string{"series:tt0903747", "series:tt0000903"}; !slices.Equal(got, want) {
		t.Fatalf("shows %v, want %v", got, want)
	}
	if got, want := ids(shelves[2].Items), []string{"series:tt0000902", "series:tt0000901", "movie:tmdb:1000949"}; !slices.Equal(got, want) {
		t.Fatalf("coming soon %v, want %v", got, want)
	}
	if sooner := shelves[2].Items[0]; sooner.Released.IsZero() || sooner.Year != daysFromNow(10).Year() {
		t.Fatalf("Sooner Show %+v", sooner)
	}
	heat, heat2 := shelves[0].Items[0], shelves[2].Items[2]
	if heat.Title != "Heat" || heat.Year != 1995 || heat.Rating != 7.9 || heat.Ratings.IMDb != 7.9 || heat.Image != "https://img.test/tt0113277.jpg" ||
		heat.ProviderIDs["imdb"] != "tt0113277" || heat.Kind != source.KindMovie || !slices.Equal(heat.Genres, []string{"Crime"}) {
		t.Fatalf("Heat %+v", heat)
	}
	if heat2.Year != nextYear || !heat2.Released.IsZero() || heat2.ProviderIDs["tmdb"] != "1000949" {
		t.Fatalf("Heat 2 %+v", heat2)
	}
	if bb := shelves[1].Items[0]; bb.ID != "series:tt0903747" || bb.Year != 2008 || bb.Kind != source.KindSeries {
		t.Fatalf("Breaking Bad %+v", bb)
	}
	if one, _ := s.Shelves(ctx, source.Viewer{}, 1); len(one[0].Items) != 1 {
		t.Fatalf("limit 1: %v", ids(one[0].Items))
	}
	// The manifest and the catalogs are cached.
	if n := f.count("/manifest.json"); n != 1 {
		t.Fatalf("manifest read %d times, want 1", n)
	}
	if n := f.count("/catalog/movie/abc1234.tmdb.trending.json"); n != 1 {
		t.Fatalf("catalog read %d times, want 1", n)
	}
	// ... for a while.
	s.c.now = func() time.Time { return time.Now().Add(cacheTTL + time.Second) }
	s.Shelves(ctx, source.Viewer{}, 10)
	if n := f.count("/manifest.json"); n != 2 {
		t.Fatalf("manifest read %d times after expiry, want 2", n)
	}

	cats := shelfCatalogs([]catalogDTO{
		{Type: "series", ID: "abc1234.search", Extra: []extraDTO{{Name: "search", IsRequired: true}}},
		{Type: "movie", ID: "abc1234.popular", Name: "Popular"},
		{Type: "movie", ID: "abc1234.top"},
		{Type: "series", ID: "abc1234.popular", Name: "Popular Shows"},
	})
	if len(cats) != 2 || cats[0].Type != "movie" || cats[0].ID != "abc1234.popular" || cats[1].Type != "series" {
		t.Fatalf("fallback shelves %+v", cats)
	}
	if got := shelfID(catalogDTO{Type: "movie", ID: "Gelato.TMDB Trending!"}); got != "movie_gelato_tmdb_trending" {
		t.Fatalf("slug %q", got)
	}
}

// One catalog failing leaves its shelf out; all failing is an error that
// names no URL.
func TestShelvesFailing(t *testing.T) {
	s, f, srv := newAddon(t)
	ctx := context.Background()
	f.fail["/catalog/series/abc1234.tmdb.trending.json"] = http.StatusInternalServerError
	shelves, err := s.Shelves(ctx, source.Viewer{}, 10)
	if err != nil || len(shelves) != 2 || shelves[0].Kind != source.KindMovie || shelves[1].ID != source.ComingSoonShelf {
		t.Fatalf("shelves %+v, %v", shelves, err)
	}
	f.fail["/catalog/movie/abc1234.tmdb.trending.json"] = http.StatusBadGateway
	s.c.cache = map[string]cached{}
	_, err = s.Shelves(ctx, source.Viewer{}, 10)
	if !errors.Is(err, source.ErrUnavailable) {
		t.Fatalf("err %v", err)
	}
	noURL(t, err, srv.URL)

	// Unreachable: the transport's error quotes the URL, which is cut.
	srv.Close()
	s.c.cache = map[string]cached{}
	_, err = s.Shelves(ctx, source.Viewer{}, 10)
	if !errors.Is(err, source.ErrUnavailable) {
		t.Fatalf("err %v", err)
	}
	noURL(t, err, srv.URL)
}

// Search asks the searchable film and series catalogs, merges them by
// rank, once each, up to the limit.
func TestSearch(t *testing.T) {
	s, f, srv := newAddon(t)
	ctx := context.Background()
	items, err := s.Search(ctx, source.Viewer{}, " heat wave ", 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"movie:tt0113277", "series:tmdb:555", "movie:tt9999991", "movie:tt9999992"}
	if got := ids(items); !slices.Equal(got, want) {
		t.Fatalf("search %v, want %v", got, want)
	}
	if items[1].Kind != source.KindSeries || items[1].ProviderIDs["tmdb"] != "555" || items[1].Year != 2019 {
		t.Fatalf("series hit %+v", items[1])
	}
	if items, _ := s.Search(ctx, source.Viewer{}, "heat wave", 2); !slices.Equal(ids(items), want[:2]) {
		t.Fatalf("limit 2: %v", ids(items))
	}
	if items, err := s.Search(ctx, source.Viewer{}, "  ", 10); err != nil || len(items) != 0 {
		t.Fatalf("empty query: %v, %v", items, err)
	}
	// The trending catalogs take no search and aren't asked.
	if n := f.count("/catalog/movie/abc1234.tmdb.trending/search=heat%20wave.json"); n != 0 {
		t.Fatalf("a catalog without search was searched")
	}
	// An empty answer isn't cached: the next search asks again.
	if items, _ := s.Search(ctx, source.Viewer{}, "late", 10); len(items) != 0 {
		t.Fatalf("late, first: %v", ids(items))
	}
	if items, _ := s.Search(ctx, source.Viewer{}, "late", 10); !slices.Equal(ids(items), []string{"movie:tt0000777"}) {
		t.Fatalf("late, again: %v", ids(items))
	}
	// A failing catalog leaves the other's results, which say some are
	// missing; all failing is an error.
	f.fail["/catalog/series/abc1234.tmdb.search/search=part.json"] = http.StatusInternalServerError
	if items, err := s.Search(ctx, source.Viewer{}, "part", 10); !errors.Is(err, source.ErrPartial) || !slices.Equal(ids(items), []string{"movie:tt0000888"}) {
		t.Fatalf("one failing: %v, %v", ids(items), err)
	}
	f.fail["/catalog/series/abc1234.tmdb.search/search=other.json"] = http.StatusInternalServerError
	f.fail["/catalog/movie/abc1234.tmdb.popular/search=other.json"] = http.StatusInternalServerError
	_, err = s.Search(ctx, source.Viewer{}, "other", 10)
	if !errors.Is(err, source.ErrUnavailable) {
		t.Fatalf("all failing: %v", err)
	}
	noURL(t, err, srv.URL)
}

// Discover asks the catalogs that take the hint for it first (a genre by
// another spelling, or a year of a by-year catalog), then reads plain
// ones, a page and the next where they take skip, at most discoverReads
// catalogs; search-only catalogs and ones needing a genre they can't be
// given are passed over.
func TestDiscover(t *testing.T) {
	s, f, srv := newAddon(t)
	ctx := context.Background()
	items, err := s.Discover(ctx, source.Viewer{}, source.Discovery{Kind: source.KindMovie, Genre: "sci-fi"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	// By genre, popular (and its next page), trending, by rank.
	want := []string{"movie:tt0000501", "movie:tt0110912", "movie:tt0113277", "movie:tt0000502", "movie:tt0000503", "movie:tmdb:1000949"}
	if got := ids(items); !slices.Equal(got, want) {
		t.Fatalf("discover %v, want %v", got, want)
	}
	if n := f.count("/catalog/movie/abc1234.cinemeta.year.json") + f.count("/catalog/movie/abc1234.tmdb.genres.json"); n != 0 {
		t.Errorf("a catalog that needs a genre was read plain")
	}
	if items, _ := s.Discover(ctx, source.Viewer{}, source.Discovery{Kind: source.KindMovie, Genre: "sci-fi"}, 2); len(items) != 2 {
		t.Errorf("limit 2: %v", ids(items))
	}

	items, err = s.Discover(ctx, source.Viewer{}, source.Discovery{Kind: source.KindMovie, Year: 1995}, 10)
	want = []string{"movie:tt0113277", "movie:tt0110912", "movie:tt0000504", "movie:tt0000503", "movie:tmdb:1000949"}
	if got := ids(items); err != nil || !slices.Equal(got, want) {
		t.Fatalf("discover 1995 %v, %v, want %v", got, err, want)
	}
	// A year a by-year catalog lacks, and no genre: plain catalogs only.
	plan := discoverPlan(mustManifest(t, s).Catalogs, source.Discovery{Kind: source.KindMovie, Year: 1970})
	if len(plan) != 2 || plan[0].cat.ID != "abc1234.tmdb.popular" || plan[1].cat.ID != "abc1234.tmdb.trending" || plan[0].genre != "" {
		t.Errorf("plan %+v", plan)
	}
	// A genre extra with no options is asked for the genre as it is.
	items, err = s.Discover(ctx, source.Viewer{}, source.Discovery{Kind: source.KindSeries, Genre: "Crime"}, 10)
	if got := ids(items); err != nil || !slices.Equal(got, []string{"series:tt0903747"}) {
		t.Fatalf("series %v, %v", got, err)
	}
	// Each catalog page once, from the cache after.
	before := f.count("/catalog/movie/abc1234.tmdb.popular/skip=1.json")
	s.Discover(ctx, source.Viewer{}, source.Discovery{Kind: source.KindMovie, Genre: "sci-fi"}, 10)
	if n := f.count("/catalog/movie/abc1234.tmdb.popular/skip=1.json"); n != before || n != 1 {
		t.Errorf("next page read %d times", n)
	}

	// A next page failing only leaves it out; every catalog failing is an
	// error that names no URL.
	s.c.cache = map[string]cached{}
	f.fail["/catalog/movie/abc1234.tmdb.popular/skip=1.json"] = http.StatusInternalServerError
	f.fail["/catalog/movie/abc1234.tmdb.genres/genre=Science%20Fiction.json"] = http.StatusInternalServerError
	items, err = s.Discover(ctx, source.Viewer{}, source.Discovery{Kind: source.KindMovie, Genre: "Science Fiction"}, 10)
	if got := ids(items); err != nil || !slices.Equal(got, []string{"movie:tt0110912", "movie:tt0113277", "movie:tmdb:1000949"}) {
		t.Fatalf("with failures %v, %v", got, err)
	}
	f.fail["/catalog/movie/abc1234.tmdb.popular.json"] = http.StatusInternalServerError
	f.fail["/catalog/movie/abc1234.tmdb.trending.json"] = http.StatusInternalServerError
	s.c.cache = map[string]cached{}
	_, err = s.Discover(ctx, source.Viewer{}, source.Discovery{Kind: source.KindMovie, Genre: "Science Fiction"}, 10)
	if !errors.Is(err, source.ErrUnavailable) {
		t.Fatalf("all failing: %v", err)
	}
	noURL(t, err, srv.URL)
}

// Requests for the same cacheable answer at once make one request.
func TestSharedRequest(t *testing.T) {
	s, f, _ := newAddon(t)
	hold := make(chan struct{})
	f.mu.Lock()
	f.hold = hold
	f.mu.Unlock()
	var wg sync.WaitGroup
	errs := make([]error, 5)
	for i := range errs {
		wg.Go(func() { _, errs[i] = s.c.manifest(context.Background()) })
	}
	for f.count("/manifest.json") == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	close(hold)
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	if n := f.count("/manifest.json"); n != 1 {
		t.Errorf("manifest asked %d times", n)
	}
	// One waiting gives up at its own deadline.
	f.mu.Lock()
	f.hold = make(chan struct{})
	f.mu.Unlock()
	s.c.cache = map[string]cached{}
	go s.c.manifest(context.Background())
	for f.count("/manifest.json") == 1 {
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.c.manifest(ctx); !errors.Is(err, source.ErrUnavailable) {
		t.Errorf("err %v", err)
	}
	f.mu.Lock()
	close(f.hold)
	f.mu.Unlock()
}

// slowCatalog serves the addon in process so synctest controls both the
// response delay and the client's deadlines. Only catalog requests stall.
type slowCatalog struct{ *fakeAddon }

func (s slowCatalog) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, "/catalog/") {
		select {
		case <-time.After(requestTimeout + time.Second):
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w.Result(), nil
}

// A cold catalog search that takes longer than requestTimeout (AIOStreams'
// TMDB search paging through TMDB) is waited for, up to searchTimeout,
// rather than answered partial without that catalog's films and series.
func TestColdCatalogSearchWaited(t *testing.T) {
	t.Setenv(testEnv, "https://addon.test"+secretPath+"/manifest.json")
	synctest.Test(t, func(t *testing.T) {
		f := &fakeAddon{t: t, hits: map[string]int{}}
		s := &Source{c: newClient(testEnv, &http.Client{Transport: slowCatalog{f}})}
		mustManifest(t, s)
		items, err := s.Search(context.Background(), source.Viewer{}, "heat wave", 10)
		if err != nil {
			t.Fatalf("slow search: %v", err)
		}
		want := []string{"movie:tt0113277", "series:tmdb:555", "movie:tt9999991", "movie:tt9999992"}
		if got := ids(items); !slices.Equal(got, want) {
			t.Fatalf("slow search %v, want %v", got, want)
		}
		// Other requests keep requestTimeout: a slow one fails.
		start := time.Now()
		_, err = s.c.catalog(context.Background(), catalogDTO{Type: "movie", ID: "abc1234.tmdb.popular"}, "")
		if !errors.Is(err, source.ErrUnavailable) || time.Since(start) != requestTimeout {
			t.Fatalf("slow plain catalog after %v: %v", time.Since(start), err)
		}
	})
}

// A catalog search's answer may run past maxBody, up to maxSearchBody: it
// is used, but not cached.
func TestLargeCatalogSearch(t *testing.T) {
	s, f, _ := newAddon(t)
	for range 2 {
		// The series catalog has nothing for "man" (404): partial.
		items, err := s.Search(context.Background(), source.Viewer{}, "man", 50)
		if (err != nil && !errors.Is(err, source.ErrPartial)) || len(items) != 10 {
			t.Fatalf("large search: %d items, %v", len(items), err)
		}
	}
	if n := f.count("/catalog/movie/abc1234.tmdb.popular/search=man.json"); n != 2 {
		t.Fatalf("large answer read %d times, want 2 (not cached)", n)
	}
}

// A search that gives up before a cold manifest read is answered leaves
// that read running, and its answer cached for the next search
// .
func TestColdStartOutlivesSearch(t *testing.T) {
	s, f, _ := newAddon(t)
	hold := make(chan struct{})
	f.mu.Lock()
	f.hold = hold
	f.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.Search(ctx, source.Viewer{}, "heat wave", 10); !errors.Is(err, source.ErrUnavailable) {
		t.Fatalf("cold search: %v", err)
	}
	f.mu.Lock()
	f.hold = nil
	f.mu.Unlock()
	close(hold)
	// The read the search left finishes on its own.
	for range 200 {
		if _, ok := s.c.cached(s.c.mustBase(t) + "/manifest.json"); ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	items, err := s.Search(context.Background(), source.Viewer{}, "heat wave", 10)
	if err != nil || len(items) == 0 {
		t.Fatalf("warm search: %v, %v", ids(items), err)
	}
	if n := f.count("/manifest.json"); n != 1 {
		t.Fatalf("manifest read %d times, want 1", n)
	}
}

// A manifest with no catalogs, as an addon still warming up may answer,
// isn't cached.
func TestEmptyManifestNotKept(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id": "aiostreams", "catalogs": []}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv(testEnv, srv.URL+secretPath+"/manifest.json")
	s, err := New(source.Config{Settings: json.RawMessage(`{"manifest_url_env": "` + testEnv + `"}`), HTTP: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if m := mustManifest(t, s); len(m.Catalogs) != 0 {
			t.Fatalf("catalogs %v", m.Catalogs)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if hits != 2 {
		t.Fatalf("manifest read %d times, want 2", hits)
	}
}

func (c *client) mustBase(t *testing.T) string {
	t.Helper()
	b, err := c.base()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustManifest(t *testing.T, s *Source) manifestDTO {
	t.Helper()
	m, err := s.c.manifest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// Details, seasons and episodes come from the meta, the series' for a
// season or episode.
func TestMetaAndEpisodes(t *testing.T) {
	s, f, _ := newAddon(t)
	ctx := context.Background()
	v := source.Viewer{}
	d, err := s.Detail(ctx, v, "movie:tt0113277")
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "Heat" || d.Overview != "Heat." || d.Runtime != 170*time.Minute || d.Trailer != "https://www.youtube.com/watch?v=2GfZl4kuVNI" || d.Logo != "https://img.test/heat-logo.png" ||
		d.ID != "movie:tt0113277" || !d.Released.Equal(time.Date(1995, 12, 15, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("detail %+v", d)
	}
	seasons, err := s.Seasons(ctx, v, "series:tt0903747")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ids(seasons), []string{"season:tt0903747/1", "season:tt0903747/2", "season:tt0903747/0"}; !slices.Equal(got, want) {
		t.Fatalf("seasons %v, want %v", got, want)
	}
	if seasons[2].Title != "Specials" || seasons[0].Title != "Season 1" || seasons[0].ParentID != "series:tt0903747" {
		t.Fatalf("seasons %+v", seasons)
	}
	eps, err := s.Episodes(ctx, v, "series:tt0903747", "season:tt0903747/1")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ids(eps), []string{"episode:tt0903747/tt0903747:1:1", "episode:tt0903747/tt0903747:1:2"}; !slices.Equal(got, want) {
		t.Fatalf("episodes %v, want %v", got, want)
	}
	if eps[1].Title != "Cat's in the Bag..." || eps[1].Number != 2 || eps[1].Image != "https://img.test/e2.jpg" ||
		eps[1].ParentID != "season:tt0903747/1" || eps[1].Kind != source.KindEpisode {
		t.Fatalf("episode %+v", eps[1])
	}
	ep, err := s.Detail(ctx, v, eps[0].ID)
	if err != nil || ep.Title != "Pilot" || ep.Overview != "Walt." || ep.Logo != "https://img.test/bb-logo.png" {
		t.Fatalf("episode detail %+v, %v", ep, err)
	}
	// An episode names its show and season, for Continue Watching.
	for _, e := range []source.Item{eps[1], ep.Item} {
		if e.SeriesID != "series:tt0903747" || e.SeriesTitle != "Breaking Bad" || e.Season != 1 {
			t.Fatalf("episode's series %q %q %v", e.SeriesID, e.SeriesTitle, e.Season)
		}
	}
	// The browse preview: numbered seasons (no specials) and the end year
	// from releaseInfo; Stremio metas name no network.
	sr, err := s.Detail(ctx, v, "series:tt0903747")
	if err != nil || sr.SeasonCount != 2 || sr.EndYear != 2013 || sr.Network != "" || !slices.Equal(sr.Genres, []string{"Crime", "Drama"}) {
		t.Fatalf("series detail %+v, %v", sr, err)
	}
	se, err := s.Detail(ctx, v, "season:tt0903747/2")
	if err != nil || se.Logo != "https://img.test/bb-logo.png" || se.Kind != source.KindSeason || se.Number != 2 || se.ParentID != "series:tt0903747" {
		t.Fatalf("season detail %+v, %v", se, err)
	}
	if n := f.count("/meta/series/tt0903747.json"); n != 1 {
		t.Fatalf("meta read %d times, want 1 (cached)", n)
	}
	for _, id := range []string{"movie:tt0000404", "season:tt0903747/9", "episode:tt0903747/tt0903747:9:9", "movie:", "bogus",
		"movie:a/b", "channel:1"} {
		if _, err := s.Detail(ctx, v, id); !errors.Is(err, source.ErrNotFound) {
			t.Errorf("Detail(%q): %v, want not found", id, err)
		}
	}
	if _, err := s.Episodes(ctx, v, "series:other", "season:tt0903747/1"); !errors.Is(err, source.ErrNotFound) {
		t.Fatalf("a season of another series: %v", err)
	}
}

// Open plays the first stream with an http(s) URL that opens, in the
// addon's order, skipping torrent-only and other entries, marked Remote,
// with the addon's proxy headers that are safe to send.
func TestOpen(t *testing.T) {
	s, f, srv := newAddon(t)
	ctx := context.Background()
	st, err := s.Open(ctx, source.Viewer{}, "movie:tt0113277")
	if err != nil {
		t.Fatal(err)
	}
	if st.URL != srv.URL+"/dl/heat.mkv" || !st.Remote || st.DirectOK || st.Live {
		t.Fatalf("stream %+v", st)
	}
	if st.Header.Get("User-Agent") != "AIOStreams" || st.Header.Get("Bad") != "" {
		t.Fatalf("headers %v", st.Header)
	}
	if f.count("/dl/heat-720.mkv") != 0 {
		t.Error("the second stream was opened too")
	}
	_, err = s.Open(ctx, source.Viewer{}, "movie:tt0000001")
	if !errors.Is(err, source.ErrNotFound) {
		t.Fatalf("torrent only: %v", err)
	}
	if _, err := s.Open(ctx, source.Viewer{}, "series:tt0903747"); !errors.Is(err, source.ErrNotFound) {
		t.Fatalf("a series: %v", err)
	}
	_, err = s.Open(ctx, source.Viewer{}, "movie:tt0000002")
	if !errors.Is(err, source.ErrNotFound) {
		t.Fatalf("no streams: %v", err)
	}
	noURL(t, err, srv.URL)
}

// A film or episode keyed by a TMDB ID is asked for by the IMDb ID its
// meta names, as AIOStreams can't resolve "tmdb:" IDs without a token of
// its own; with no IMDb ID, or no meta, by its own ID.
func TestOpenTMDB(t *testing.T) {
	s, f, srv := newAddon(t)
	ctx := context.Background()
	for _, tc := range []struct{ item, asked, notAsked string }{
		{"movie:tmdb:807", "/stream/movie/tt0114369.json", "/stream/movie/tmdb:807.json"},
		{"episode:tmdb:1399/tmdb:1399:1:2", "/stream/series/tt0944947:1:2.json", "/stream/series/tmdb:1399:1:2.json"},
		{"movie:tmdb:950", "/stream/movie/tmdb:950.json", ""},
		{"movie:tmdb:949", "/stream/movie/tmdb:949.json", ""},
	} {
		st, err := s.Open(ctx, source.Viewer{}, tc.item)
		if err != nil || st.URL != srv.URL+"/dl/ok.mkv" {
			t.Fatalf("%s: %+v, %v", tc.item, st, err)
		}
		if f.count(tc.asked) != 1 {
			t.Errorf("%s: %s asked %d times", tc.item, tc.asked, f.count(tc.asked))
		}
		if tc.notAsked != "" && f.count(tc.notAsked) != 0 {
			t.Errorf("%s: asked by its TMDB ID", tc.item)
		}
	}
	if f.count("/meta/movie/tt0113277.json") != 0 {
		t.Error("an IMDb-keyed film read its meta")
	}
}

// A play link that redirects to the debrid CDN, another host, plays from
// where the redirect ends, without the addon's headers.
func TestOpenRedirect(t *testing.T) {
	s, f, _ := newAddon(t)
	st, err := s.Open(context.Background(), source.Viewer{}, "episode:tt0903747/tt0903747:1:1")
	if err != nil {
		t.Fatal(err)
	}
	if st.URL != f.cdn+"/dl/pilot.mkv?sig=cdn-secret" || !st.Remote || st.Header != nil {
		t.Fatalf("stream %+v", st)
	}
	if f.count("cdn/dl/pilot.mkv") != 1 {
		t.Fatal("the CDN wasn't checked")
	}
}

// A 404 passes the stream over for the next; a redirect the URL policy
// refuses is never followed; redirects are bounded; at most
// maxStreamTries streams are tried. No error names a URL.
func TestOpenFailing(t *testing.T) {
	s, f, srv := newAddon(t)
	ctx := context.Background()
	st, err := s.Open(ctx, source.Viewer{}, "movie:tt0000003")
	if err != nil || st.URL != srv.URL+"/dl/ok.mkv" {
		t.Fatalf("after a 404: %+v, %v", st, err)
	}

	_, err = s.Open(ctx, source.Viewer{}, "movie:tt0000004")
	if !errors.Is(err, source.ErrUnavailable) || !strings.Contains(err.Error(), "redirect 1: refused") {
		t.Fatalf("redirect to a metadata address: %v", err)
	}
	noURL(t, err, srv.URL)
	if strings.Contains(err.Error(), "169.254") {
		t.Fatalf("error %q names the URL", err)
	}

	_, err = s.Open(ctx, source.Viewer{}, "movie:tt0000005")
	if !errors.Is(err, source.ErrUnavailable) || !strings.Contains(err.Error(), "more than 5 redirects") {
		t.Fatalf("redirect loop: %v", err)
	}
	loops := 0
	f.mu.Lock()
	for p, n := range f.hits {
		if strings.HasPrefix(p, "/loop/") {
			loops += n
		}
	}
	f.mu.Unlock()
	if loops != maxHops+1 {
		t.Fatalf("%d requests in the loop, want %d", loops, maxHops+1)
	}

	_, err = s.Open(ctx, source.Viewer{}, "movie:tt0000006")
	if !errors.Is(err, source.ErrUnavailable) || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("all failing: %v", err)
	}
	noURL(t, err, srv.URL)
	if f.count("/dl/gone4") != 0 {
		t.Fatalf("a fourth stream was tried")
	}
}

// A request that outlasts requestTimeout fails as unavailable, naming no
// URL.
func TestTimeout(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(block); srv.Close() })
	t.Setenv(testEnv, srv.URL+secretPath+"/manifest.json")
	s, err := New(source.Config{Settings: json.RawMessage(`{"manifest_url_env": "` + testEnv + `"}`), HTTP: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err = s.Shelves(ctx, source.Viewer{}, 10)
	if !errors.Is(err, source.ErrUnavailable) || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err %v", err)
	}
	noURL(t, err, srv.URL)
}

// A series' end year is the second year of an ended run's releaseInfo;
// a running one, a bare year, a missing releaseInfo or a backwards span
// has none.
func TestEndYear(t *testing.T) {
	for _, c := range []struct {
		info  string
		start int
		want  int
	}{
		{"2008–2013", 2008, 2013}, {"2008-2013", 0, 2013}, {" 2011 – 2019 ", 2011, 2019},
		{"2008\u20112013", 0, 2013}, {"2008\u00a0\u2212\u00a02013", 0, 2013}, {"2018–", 2018, 0}, {"2018", 2018, 0}, {"", 0, 0}, {"2013–2008", 0, 0}, {"2008–2013", 2015, 0}, {"abc", 0, 0},
	} {
		if got := endYear(c.info, c.start); got != c.want {
			t.Errorf("endYear(%q, %d) = %d, want %d", c.info, c.start, got, c.want)
		}
	}
	// A meta with no releaseInfo and no videos: no season count, no end
	// year, no genres.
	if d := (metaDTO{ID: "tt1", Type: "series", Name: "Bare"}).detail(source.KindSeries); d.SeasonCount != 0 || d.EndYear != 0 || d.Genres != nil {
		t.Errorf("bare meta %+v", d)
	}
	if got := uniqueGenres([]string{"Sci-Fi", "Drama"}, []string{"science fiction", " drama ", ""}); !slices.Equal(got, []string{"Sci-Fi", "Drama"}) {
		t.Errorf("genres %v", got)
	}
	// A film has neither, whatever its releaseInfo says.
	if d := (metaDTO{ID: "tt2", Type: "movie", Name: "Film", ReleaseInfo: "1995–1996"}).detail(source.KindMovie); d.EndYear != 0 {
		t.Errorf("film end year %d", d.EndYear)
	}
}

// A raw meta shows nothing of the manifest URL: not the base, its path or
// a long segment, plain or escaped; short segments and the host stay.
func TestRawMetaRedact(t *testing.T) {
	base := "https://aio.example/stremio/5f1e-uuid-0000/eyJjb25maWciOiJ4In0%3D"
	in := map[string]any{
		"a":                           base + "/poster.jpg",
		"b":                           "x?u=" + url.QueryEscape(base+"/manifest.json"),
		"c":                           []any{"/stremio/5f1e-uuid-0000/eyJjb25maWciOiJ4In0%3D", "eyJjb25maWciOiJ4In0=", json.Number("7")},
		"5f1e-uuid-0000":              "https://aio.example/other",
		"stremio short segment stays": "stremio",
	}
	b, _ := json.Marshal(redact(in, secrets(base)))
	for _, bad := range []string{"5f1e-uuid-0000", "eyJjb25maWciOiJ4In0", "%2Fstremio%2F"} {
		if strings.Contains(string(b), bad) {
			t.Fatalf("%s shows %q", b, bad)
		}
	}
	for _, want := range []string{`"a":"[redacted]/poster.jpg"`, `"[redacted]":"https://aio.example/other"`, `"stremio"`, `7]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%s lacks %s", b, want)
		}
	}
}
