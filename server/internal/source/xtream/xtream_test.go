package xtream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// newFakeProvider serves a fixed Xtream-like catalog over httptest, with
// fields mixed between numbers and strings as real providers do.
func newFakeProvider() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch q.Get("action") {
		case "get_live_categories":
			writeJSON(w, []map[string]any{
				{"category_id": "1", "category_name": "News"},
				{"category_id": 2, "category_name": "Sports"},
			})
		case "get_live_streams":
			writeJSON(w, []map[string]any{
				{
					"num": "101", "name": "News 24 (2020)", "stream_id": "1",
					"stream_icon": "http://img/1.png", "epg_channel_id": "news24.example",
					"added": "1700000000", "category_id": 1, "rating": "4.5",
				},
				{
					"num": 202, "name": "ESPN", "stream_id": 2,
					"epg_channel_id": "espn.us", "added": 1700000001,
					"category_id": "2", "rating": 5,
				},
			})
		case "get_vod_categories":
			writeJSON(w, []map[string]any{{"category_id": "10", "category_name": "Action"}})
		case "get_vod_streams":
			writeJSON(w, []map[string]any{
				{
					"num": 1, "name": "Die Hard", "stream_id": 100,
					"stream_icon": "http://img/dh.png", "cover": "http://img/dh_big.png",
					"added": "1700000100", "category_id": "10", "rating": "8.5",
					"genre": "Action, Thriller", "year": "1988",
					"tmdb_id": "562", "container_extension": "mkv",
				},
				{
					"name": "Some Movie", "stream_id": 101, "category_id": 10,
					"year": 2001, "tmdb": 999, "container_extension": "mp4",
				},
			})
		case "get_series_categories":
			writeJSON(w, []map[string]any{{"category_id": 20, "category_name": "Drama"}})
		case "get_series":
			writeJSON(w, []map[string]any{
				{
					"num": 1, "name": "Breaking Bad", "series_id": 200,
					"cover": "http://img/bb.png", "last_modified": "1700000200",
					"category_id": "20", "rating": 9.5, "genre": "Drama, Crime",
					"releaseDate": "2008-01-20", "tmdb": "1396",
				},
				{
					"name": "The Wire (2002)", "series_id": 201, "category_id": 20,
				},
			})
		case "get_vod_info":
			if q.Get("vod_id") == "999" {
				writeJSON(w, map[string]any{"info": nil})
				return
			}
			writeJSON(w, map[string]any{
				"info": map[string]any{
					"name": "Die Hard", "year": "1988", "cover_big": "http://img/dh_big.png",
					"plot": "A man fights terrorists.", "director": "John McTiernan",
					"cast": "Bruce Willis, Alan Rickman", "genre": "Action, Thriller",
					"rating": "8.5", "tmdb_id": "562", "duration_secs": "7920",
					"backdrop_path":   []string{"http://img/dh_backdrop.jpg"},
					"youtube_trailer": "http://youtu.be/x",
				},
				"movie_data": map[string]any{"stream_id": 100, "container_extension": "mkv"},
			})
		case "get_series_info":
			if q.Get("series_id") == "999" {
				writeJSON(w, map[string]any{})
				return
			}
			writeJSON(w, map[string]any{
				"info": map[string]any{
					"name": "Breaking Bad", "year": "2008", "cover": "http://img/bb.png",
					"plot": "A teacher cooks meth.", "cast": "Bryan Cranston, Aaron Paul",
					"director": "Vince Gilligan", "genre": "Drama, Crime", "rating": "9.5",
					"rating_5based": 4.8, "tmdb_id": "1396", "episode_run_time": "47",
					"releaseDate": "2008-01-20",
				},
				"seasons": []map[string]any{
					{"id": 1, "season_number": 1, "name": "Season 1", "cover": "http://img/bb_s1.png"},
					{"id": 2, "season_number": "2", "name": "Season 2"},
				},
				"episodes": map[string]any{
					"1": []map[string]any{
						{"id": "1001", "episode_num": 1, "title": "Pilot", "container_extension": "mkv"},
						{"id": 1002, "episode_num": "2", "title": "Cat's in the Bag...", "container_extension": "mp4"},
						{"id": 3001, "episode_num": 3, "title": "No Ext"},
					},
					"2": []map[string]any{
						{"id": 2001, "episode_num": 1, "title": "Seven Thirty-Seven", "container_extension": "mkv"},
					},
				},
			})
		default:
			writeJSON(w, map[string]any{"user_info": map[string]any{"auth": 1}})
		}
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func newTestSource(t *testing.T, handler http.Handler, settingsJSON string) *Xtream {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	cfg := source.Config{ID: "test", HTTP: srv.Client()}
	if settingsJSON == "" {
		cfg.Settings = json.RawMessage(fmt.Sprintf(`{"url": %q, "username": "alice", "password": "s3cret"}`, srv.URL))
	} else {
		cfg.Settings = json.RawMessage(settingsJSON)
	}
	s, err := source.New("xtream", cfg)
	if err != nil {
		t.Fatalf("source.New: %v", err)
	}
	return s.(*Xtream)
}

var ctx = context.Background()
var viewer = source.Viewer{}

func TestFactory(t *testing.T) {
	s := newTestSource(t, newFakeProvider(), "")
	if s.Kind() != "xtream" {
		t.Errorf("kind = %q", s.Kind())
	}
	if s.Identity() != source.Shared {
		t.Error("identity not shared")
	}
	for _, c := range []source.Capability{source.Live, source.Guide, source.Catchup, source.Movies, source.Series, source.Play} {
		if !source.Has(s, c) {
			t.Errorf("missing capability %q", c)
		}
	}
	if s.liveExt != "ts" {
		t.Errorf("liveExt = %q, want ts", s.liveExt)
	}

	bad := []struct {
		name     string
		settings string
	}{
		{"no url", `{"username": "u", "password": "p"}`},
		{"bad scheme", `{"url": "ftp://h", "username": "u", "password": "p"}`},
		{"no host", `{"url": "https://", "username": "u", "password": "p"}`},
		{"no username", `{"url": "http://h", "password": "p"}`},
		{"no password", `{"url": "http://h", "username": "u"}`},
		{"bad extension", `{"url": "http://h", "username": "u", "password": "p", "live_extension": "avi"}`},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			_, err := source.New("xtream", source.Config{Settings: json.RawMessage(tc.settings), HTTP: http.DefaultClient})
			if err == nil {
				t.Fatal("expected validation error")
			}
		})
	}

	// m3u8 is accepted.
	m3u8 := newTestSource(t, newFakeProvider(), `{"url": "http://h", "username": "u", "password": "p", "live_extension": "m3u8"}`)
	if m3u8.liveExt != "m3u8" {
		t.Errorf("liveExt = %q, want m3u8", m3u8.liveExt)
	}
}

func TestListLive(t *testing.T) {
	x := newTestSource(t, newFakeProvider(), "")
	cat, err := x.List(ctx, viewer, []source.ItemKind{source.KindChannel})
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Categories) != 2 {
		t.Fatalf("categories = %d, want 2", len(cat.Categories))
	}
	if cat.Categories[0].ID != "1" || cat.Categories[0].Name != "News" || cat.Categories[0].Kind != source.KindChannel {
		t.Errorf("category 0 = %+v", cat.Categories[0])
	}
	if cat.Categories[1].ID != "2" { // number category_id became a string
		t.Errorf("category 1 ID = %q", cat.Categories[1].ID)
	}
	if len(cat.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(cat.Items))
	}
	first := cat.Items[0]
	if first.ID != "live:1" || first.Kind != source.KindChannel || first.Title != "News 24 (2020)" {
		t.Errorf("first = %+v", first)
	}
	if first.Year != 2020 { // trailing "(YYYY)"
		t.Errorf("year = %d", first.Year)
	}
	if first.Number != 101 || first.Rating != 4.5 || first.Category != "1" || first.Image != "http://img/1.png" || first.EPGID != "news24.example" {
		t.Errorf("first fields = %+v", first)
	}
	if !first.Added.Equal(time.Unix(1700000000, 0)) {
		t.Errorf("added = %v", first.Added)
	}
	second := cat.Items[1]
	if second.ID != "live:2" || second.Number != 202 || second.Category != "2" {
		t.Errorf("second = %+v", second)
	}
}

func TestListMovies(t *testing.T) {
	x := newTestSource(t, newFakeProvider(), "")
	cat, err := x.List(ctx, viewer, []source.ItemKind{source.KindMovie})
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Categories) != 1 || cat.Categories[0].Kind != source.KindMovie {
		t.Errorf("categories = %+v", cat.Categories)
	}
	if len(cat.Items) != 2 {
		t.Fatalf("items = %d", len(cat.Items))
	}
	first := cat.Items[0]
	if first.ID != "movie:100.mkv" || first.Kind != source.KindMovie || first.Title != "Die Hard" || first.Year != 1988 {
		t.Errorf("first = %+v", first)
	}
	if first.Image != "http://img/dh.png" { // stream_icon preferred over cover
		t.Errorf("image = %q", first.Image)
	}
	if first.ProviderIDs["tmdb"] != "562" {
		t.Errorf("tmdb = %v", first.ProviderIDs)
	}
	if len(first.Genres) != 2 || first.Genres[0] != "Action" || first.Genres[1] != "Thriller" {
		t.Errorf("genres = %v", first.Genres)
	}
	second := cat.Items[1]
	if second.ID != "movie:101.mp4" || second.Year != 2001 || second.ProviderIDs["tmdb"] != "999" {
		t.Errorf("second = %+v", second)
	}
}

func TestListSeries(t *testing.T) {
	x := newTestSource(t, newFakeProvider(), "")
	cat, err := x.List(ctx, viewer, []source.ItemKind{source.KindSeries})
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Categories) != 1 || cat.Categories[0].Kind != source.KindSeries {
		t.Errorf("categories = %+v", cat.Categories)
	}
	if len(cat.Items) != 2 {
		t.Fatalf("items = %d", len(cat.Items))
	}
	first := cat.Items[0]
	if first.ID != "series:200" || first.Kind != source.KindSeries || first.Title != "Breaking Bad" || first.Year != 2008 {
		t.Errorf("first = %+v", first)
	}
	if !first.Added.Equal(time.Unix(1700000200, 0)) { // from last_modified
		t.Errorf("added = %v", first.Added)
	}
	if first.ProviderIDs["tmdb"] != "1396" {
		t.Errorf("tmdb = %v", first.ProviderIDs)
	}
	second := cat.Items[1]
	if second.ID != "series:201" || second.Year != 2002 { // trailing "(2002)"
		t.Errorf("second = %+v", second)
	}
}

func TestDetailMovie(t *testing.T) {
	x := newTestSource(t, newFakeProvider(), "")
	d, err := x.Detail(ctx, viewer, "movie:100.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "movie:100.mkv" || d.Kind != source.KindMovie || d.Title != "Die Hard" || d.Year != 1988 {
		t.Errorf("item = %+v", d.Item)
	}
	if d.Overview != "A man fights terrorists." {
		t.Errorf("overview = %q", d.Overview)
	}
	if len(d.Directors) != 1 || d.Directors[0] != "John McTiernan" {
		t.Errorf("directors = %v", d.Directors)
	}
	if len(d.Cast) != 2 || d.Cast[1] != "Alan Rickman" {
		t.Errorf("cast = %v", d.Cast)
	}
	if d.Runtime != 7920*time.Second {
		t.Errorf("runtime = %v", d.Runtime)
	}
	if d.Backdrop != "http://img/dh_backdrop.jpg" || d.Trailer != "http://youtu.be/x" {
		t.Errorf("backdrop/trailer = %q/%q", d.Backdrop, d.Trailer)
	}
	if d.ProviderIDs["tmdb"] != "562" {
		t.Errorf("tmdb = %v", d.ProviderIDs)
	}
}

func TestDetailSeries(t *testing.T) {
	x := newTestSource(t, newFakeProvider(), "")
	d, err := x.Detail(ctx, viewer, "series:200")
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "series:200" || d.Kind != source.KindSeries || d.Title != "Breaking Bad" || d.Year != 2008 {
		t.Errorf("item = %+v", d.Item)
	}
	if d.Overview != "A teacher cooks meth." {
		t.Errorf("overview = %q", d.Overview)
	}
	if d.Runtime != 47*time.Minute {
		t.Errorf("runtime = %v", d.Runtime)
	}
	if d.Rating != 9.5 {
		t.Errorf("rating = %v", d.Rating)
	}
	if d.ProviderIDs["tmdb"] != "1396" {
		t.Errorf("tmdb = %v", d.ProviderIDs)
	}
}

func TestDetailNotFound(t *testing.T) {
	x := newTestSource(t, newFakeProvider(), "")
	if _, err := x.Detail(ctx, viewer, "movie:999.mkv"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("movie: want ErrNotFound, got %v", err)
	}
	if _, err := x.Detail(ctx, viewer, "series:999"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("series: want ErrNotFound, got %v", err)
	}
	if _, err := x.Detail(ctx, viewer, "garbage"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("garbage: want ErrNotFound, got %v", err)
	}
}

func TestSeasons(t *testing.T) {
	x := newTestSource(t, newFakeProvider(), "")
	seasons, err := x.Seasons(ctx, viewer, "series:200")
	if err != nil {
		t.Fatal(err)
	}
	if len(seasons) != 2 {
		t.Fatalf("seasons = %d, want 2", len(seasons))
	}
	if seasons[0].ID != "season:200:1" || seasons[0].Title != "Season 1" || seasons[0].Number != 1 || seasons[0].ParentID != "series:200" {
		t.Errorf("season 0 = %+v", seasons[0])
	}
	if seasons[0].Image != "http://img/bb_s1.png" {
		t.Errorf("season 0 image = %q", seasons[0].Image)
	}
	if seasons[1].ID != "season:200:2" || seasons[1].Title != "Season 2" {
		t.Errorf("season 1 = %+v", seasons[1])
	}
}

func TestEpisodes(t *testing.T) {
	x := newTestSource(t, newFakeProvider(), "")
	eps, err := x.Episodes(ctx, viewer, "series:200", "season:200:1")
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 3 {
		t.Fatalf("episodes = %d, want 3", len(eps))
	}
	if eps[0].ID != "episode:1001.mkv" || eps[0].Kind != source.KindEpisode || eps[0].Title != "Pilot" || eps[0].Number != 1 || eps[0].ParentID != "season:200:1" {
		t.Errorf("episode 0 = %+v", eps[0])
	}
	if eps[1].ID != "episode:1002.mp4" {
		t.Errorf("episode 1 ID = %q", eps[1].ID)
	}
	if eps[2].ID != "episode:3001.mkv" { // missing container_extension defaults to mkv
		t.Errorf("episode 2 ID = %q", eps[2].ID)
	}
}

func TestOpen(t *testing.T) {
	x := newTestSource(t, newFakeProvider(), "")
	live, err := x.Open(ctx, viewer, "live:1")
	if err != nil {
		t.Fatal(err)
	}
	if live.URL != x.base+"/live/alice/s3cret/1.ts" || live.Container != "ts" || !live.Live || live.DirectOK {
		t.Errorf("live = %+v", live)
	}

	movie, err := x.Open(ctx, viewer, "movie:100.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if movie.URL != x.base+"/movie/alice/s3cret/100.mkv" || movie.Container != "mkv" || movie.Live {
		t.Errorf("movie = %+v", movie)
	}

	ep, err := x.Open(ctx, viewer, "episode:1001.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if ep.URL != x.base+"/series/alice/s3cret/1001.mkv" || ep.Container != "mkv" || ep.Live {
		t.Errorf("episode = %+v", ep)
	}

	if _, err := x.Open(ctx, viewer, "series:200"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("series open: want ErrNotFound, got %v", err)
	}
	if _, err := x.Open(ctx, viewer, "garbage"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("garbage open: want ErrNotFound, got %v", err)
	}
}

func TestOpenM3U8(t *testing.T) {
	x := newTestSource(t, newFakeProvider(), `{"url": "http://h", "username": "u", "password": "p", "live_extension": "m3u8"}`)
	live, err := x.Open(ctx, viewer, "live:7")
	if err != nil {
		t.Fatal(err)
	}
	if live.URL != x.base+"/live/u/p/7.m3u8" || live.Container != "hls" || !live.Live {
		t.Errorf("live m3u8 = %+v", live)
	}
}

// catchupProvider serves get_live_streams with archive flags and a server
// time zone, for OpenCatchup tests.
func catchupProvider(calls *int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch q.Get("action") {
		case "get_live_streams":
			if calls != nil {
				*calls++
			}
			writeJSON(w, []map[string]any{
				{"stream_id": 42, "name": "Archived", "tv_archive": 1, "tv_archive_duration": "3"},
				{"stream_id": 43, "name": "Live Only", "tv_archive": 0},
			})
		case "get_live_categories":
			writeJSON(w, []map[string]any{})
		default:
			writeJSON(w, map[string]any{
				"user_info":   map[string]any{"auth": 1},
				"server_info": map[string]any{"timezone": "Europe/Amsterdam"},
			})
		}
	}
}

func TestTimeshiftURL(t *testing.T) {
	x := &Xtream{base: "http://upstream.test:8080", user: "user", pass: "p#ss"}
	amsterdam, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		t.Fatal(err)
	}
	// Summer: 18:30Z is 20:30 in Amsterdam.
	u := x.timeshiftURL("42", time.Date(2026, 7, 1, 18, 30, 0, 0, time.UTC), 60, amsterdam)
	if u != "http://upstream.test:8080/timeshift/user/p%23ss/60/2026-07-01:20-30/42.ts" {
		t.Errorf("url = %q", u)
	}
	// Winter: 23:15Z rolls into the next day.
	u = x.timeshiftURL("7", time.Date(2026, 1, 15, 23, 15, 0, 0, time.UTC), 45, amsterdam)
	if !strings.HasSuffix(u, "/45/2026-01-16:00-15/7.ts") {
		t.Errorf("url = %q", u)
	}
}

func TestOpenCatchupArchive(t *testing.T) {
	var calls int
	x := newTestSource(t, catchupProvider(&calls), "")
	now := time.Now()

	// No archive: tv_archive == 0.
	if _, err := x.OpenCatchup(ctx, viewer, "live:43", now.Add(-time.Hour), time.Hour); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("no archive: want ErrNotFound, got %v", err)
	}
	// Outside the 3-day window.
	if _, err := x.OpenCatchup(ctx, viewer, "live:42", now.AddDate(-1, 0, 0), time.Hour); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("outside window: want ErrNotFound, got %v", err)
	}
	// Inside the window.
	s, err := x.OpenCatchup(ctx, viewer, "live:42", now.Add(-time.Hour), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.URL, "/timeshift/") || !strings.HasSuffix(s.URL, "/42.ts") {
		t.Errorf("url = %q", s.URL)
	}
	if s.Container != "ts" || s.Live || s.DirectOK {
		t.Errorf("stream = %+v", s)
	}
	// The archive list was fetched exactly once and then cached.
	if calls != 1 {
		t.Errorf("get_live_streams calls = %d, want 1", calls)
	}
}

func TestUserAgent(t *testing.T) {
	var gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		writeJSON(w, []map[string]any{})
	}))
	t.Cleanup(srv.Close)
	cfg := source.Config{
		ID:       "ua",
		Settings: json.RawMessage(fmt.Sprintf(`{"url": %q, "username": "u", "password": "p", "user_agent": "reeltinee/1.0"}`, srv.URL)),
		HTTP:     srv.Client(),
	}
	src, err := source.New("xtream", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.(source.Lister).List(ctx, viewer, []source.ItemKind{source.KindChannel}); err != nil {
		t.Fatal(err)
	}
	if gotUA != "reeltinee/1.0" {
		t.Errorf("user-agent = %q", gotUA)
	}
}

func TestErrUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	src, err := source.New("xtream", source.Config{
		ID:       "err",
		Settings: json.RawMessage(fmt.Sprintf(`{"url": %q, "username": "u", "password": "p"}`, srv.URL)),
		HTTP:     srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = src.(source.Lister).List(ctx, viewer, []source.ItemKind{source.KindChannel})
	if !errors.Is(err, source.ErrUnavailable) {
		t.Errorf("want ErrUnavailable, got %v", err)
	}
}

func TestAuthFailure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"http 401", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }},
		{"http 403", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) }},
		{"auth 0 body", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]any{"user_info": map[string]any{"auth": 0}})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newTestSource(t, tc.handler, "")
			_, err := x.List(ctx, viewer, []source.ItemKind{source.KindChannel})
			if !errors.Is(err, errAuth) {
				t.Fatalf("want errAuth, got %v", err)
			}
			if errors.Is(err, source.ErrUnavailable) {
				t.Error("auth failure wrapped as ErrUnavailable")
			}
		})
	}
}

func TestTransportErrorRedacted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	x := &Xtream{base: srv.URL, user: "alice", pass: "s3cret", http: srv.Client()}
	srv.Close() // now connection refused
	_, _, err := x.get(context.Background(), x.apiURL("get_live_categories", nil))
	if err == nil {
		t.Fatal("expected transport error")
	}
	if !errors.Is(err, source.ErrUnavailable) {
		t.Errorf("want ErrUnavailable, got %v", err)
	}
	if strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "alice") {
		t.Errorf("error leaks credentials: %v", err)
	}
}

func TestRedact(t *testing.T) {
	cases := []struct {
		in       string
		user     string
		pass     string
		leakFree bool
	}{
		{"http://h/player_api.php?username=alice&password=s3cret", "alice", "s3cret", true},
		{"Get \"http://h/player_api.php?password=s3cret&username=alice\": dial tcp", "alice", "s3cret", true},
		{"http://h/live/alice/p%23ss/1.ts", "alice", "p#ss", true},
	}
	for _, c := range cases {
		got := redact(c.in, c.user, c.pass)
		if strings.Contains(got, c.user) || strings.Contains(got, c.pass) {
			t.Errorf("redact(%q) = %q still leaks", c.in, got)
		}
		if c.leakFree && got == c.in {
			t.Errorf("redact(%q) unchanged", c.in)
		}
	}
}

// tzSource builds a source whose provider serves the given handler.
func tzSource(t *testing.T, handler http.HandlerFunc) *Xtream {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	s, err := source.New("xtream", source.Config{
		ID:       "tz",
		Settings: json.RawMessage(fmt.Sprintf(`{"url": %q, "username": "u", "password": "p"}`, srv.URL)),
		HTTP:     srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return s.(*Xtream)
}

func TestServerTimezone(t *testing.T) {
	t.Run("reads and caches", func(t *testing.T) {
		calls := 0
		x := tzSource(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			writeJSON(w, map[string]any{"server_info": map[string]any{"timezone": "Europe/Amsterdam"}})
		})
		if loc := x.serverTimezone(ctx); loc.String() != "Europe/Amsterdam" {
			t.Errorf("loc = %q", loc.String())
		}
		if loc := x.serverTimezone(ctx); loc.String() != "Europe/Amsterdam" {
			t.Errorf("cached loc = %q", loc.String())
		}
		if calls != 1 {
			t.Errorf("calls = %d, want 1", calls)
		}
	})
	t.Run("unknown zone cached as UTC", func(t *testing.T) {
		calls := 0
		x := tzSource(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			writeJSON(w, map[string]any{"server_info": map[string]any{"timezone": "Nowhere/Special"}})
		})
		if loc := x.serverTimezone(ctx); loc.String() != "UTC" {
			t.Errorf("loc = %q", loc.String())
		}
		if loc := x.serverTimezone(ctx); loc.String() != "UTC" {
			t.Errorf("cached loc = %q", loc.String())
		}
		if calls != 1 {
			t.Errorf("calls = %d, want 1", calls)
		}
	})
	t.Run("missing zone is UTC", func(t *testing.T) {
		x := tzSource(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]any{"server_info": map[string]any{}})
		})
		if loc := x.serverTimezone(ctx); loc.String() != "UTC" {
			t.Errorf("loc = %q", loc.String())
		}
	})
	t.Run("transient failure not cached", func(t *testing.T) {
		calls := 0
		x := tzSource(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			writeJSON(w, map[string]any{"server_info": map[string]any{"timezone": "UTC"}})
		})
		if loc := x.serverTimezone(ctx); loc.String() != "UTC" {
			t.Errorf("first = %q", loc.String())
		}
		if loc := x.serverTimezone(ctx); loc.String() != "UTC" {
			t.Errorf("second = %q", loc.String())
		}
		if calls != 2 {
			t.Errorf("calls = %d, want 2", calls)
		}
	})
}

func TestArchiveDays(t *testing.T) {
	if got := archiveDays(1, 3); got != 3 {
		t.Errorf("3 days = %d", got)
	}
	if got := archiveDays(0, 3); got != 0 {
		t.Errorf("tv_archive 0 = %d", got)
	}
	if got := archiveDays(1, -2); got != 0 {
		t.Errorf("negative = %d", got)
	}
	if got := archiveDays(1, 90); got != 14 {
		t.Errorf("clamp = %d", got)
	}
	var s struct {
		A jsonNumber `json:"a"`
		D jsonNumber `json:"d"`
	}
	if err := json.Unmarshal([]byte(`{"a":"1","d":"3"}`), &s); err != nil {
		t.Fatal(err)
	}
	if got := archiveDays(s.A, s.D); got != 3 {
		t.Errorf("string form = %d", got)
	}
	if err := json.Unmarshal([]byte(`{"a":"1","d":"bad"}`), &s); err != nil {
		t.Fatal(err)
	}
	if got := archiveDays(s.A, s.D); got != 0 {
		t.Errorf("bad duration = %d", got)
	}
}

func TestCanPlay(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	if !canPlay(3, now.Add(-5*time.Hour), now) {
		t.Error("5h ago should play")
	}
	if !canPlay(3, now.Add(-72*time.Hour), now) {
		t.Error("exactly 3 days ago should play")
	}
	if canPlay(3, now.Add(-72*time.Hour-time.Second), now) {
		t.Error("just outside window should not play")
	}
	if canPlay(3, now, now) {
		t.Error("now should not play")
	}
	if canPlay(3, now.Add(time.Hour), now) {
		t.Error("future should not play")
	}
	if canPlay(0, now.Add(-time.Hour), now) {
		t.Error("no archive should not play")
	}
}

func TestCatchupMinutes(t *testing.T) {
	if got := catchupMinutes(29*time.Minute + 30*time.Second); got != 30 {
		t.Errorf("round up = %d", got)
	}
	if got := catchupMinutes(0); got != 1 {
		t.Errorf("floor = %d", got)
	}
	if got := catchupMinutes(24 * time.Hour); got != 720 {
		t.Errorf("clamp = %d", got)
	}
}

func TestRejectBadIDs(t *testing.T) {
	x := newTestSource(t, newFakeProvider(), "")
	bad := []string{
		"live:../etc",
		"live:1/2",
		"live:",
		"live:-1",
		"movie:1..",
		"movie:abc.mkv",
		"movie:1.MKV",
		"movie:1.abcdef",
		"movie:1",
		"episode:1.MKV",
		"episode:12/3.mkv",
		"episode:../1.ts",
		"episode:1.mkv/../../",
		"episode:1.",
		"../../x.ts",
		"1.mkv",
		"series:200",
		"season:200:1",
	}
	for _, id := range bad {
		if _, err := x.Open(ctx, viewer, id); !errors.Is(err, source.ErrNotFound) {
			t.Errorf("Open(%q): want ErrNotFound, got %v", id, err)
		}
	}
	for _, id := range []string{"live:../etc", "live:1/2", "../../x.ts"} {
		if _, err := x.OpenCatchup(ctx, viewer, id, time.Now(), time.Hour); !errors.Is(err, source.ErrNotFound) {
			t.Errorf("OpenCatchup(%q): want ErrNotFound, got %v", id, err)
		}
	}
}

func TestShortID(t *testing.T) {
	if got := shortID("abc"); got != "abc" {
		t.Errorf("short = %q", got)
	}
	got := shortID(strings.Repeat("x", 100))
	if len(got) != 67 || !strings.HasSuffix(got, "...") {
		t.Errorf("truncated = %q (%d)", got, len(got))
	}
}

func TestErrorIDTruncated(t *testing.T) {
	x := newTestSource(t, newFakeProvider(), "")
	_, err := x.Open(ctx, viewer, strings.Repeat("a", 200))
	if err == nil {
		t.Fatal("expected error")
	}
	if len(err.Error()) > 80 {
		t.Errorf("error too long (%d): %q", len(err.Error()), err.Error())
	}
}

func TestReadBodyLimit(t *testing.T) {
	body, tooLarge, err := readBody(strings.NewReader(strings.Repeat("x", 11)), 10)
	if err != nil || !tooLarge || len(body) != 11 {
		t.Errorf("over limit: body=%d tooLarge=%v err=%v", len(body), tooLarge, err)
	}
	body, tooLarge, err = readBody(strings.NewReader(strings.Repeat("x", 10)), 10)
	if err != nil || tooLarge || len(body) != 10 {
		t.Errorf("at limit: body=%d tooLarge=%v err=%v", len(body), tooLarge, err)
	}
	body, tooLarge, err = readBody(strings.NewReader(strings.Repeat("x", 5)), 10)
	if err != nil || tooLarge || len(body) != 5 {
		t.Errorf("under limit: body=%d tooLarge=%v err=%v", len(body), tooLarge, err)
	}
}

// Channels carry their archive length into the catalog, and a catch-up
// stream is finite with the length asked for (capped by whole minutes).
func TestCatchupDaysAndDuration(t *testing.T) {
	x := newTestSource(t, catchupProvider(nil), "")
	cat, err := x.List(ctx, viewer, []source.ItemKind{source.KindChannel})
	if err != nil {
		t.Fatal(err)
	}
	days := map[string]int{}
	for _, it := range cat.Items {
		days[it.ID] = it.CatchupDays
	}
	if days["live:42"] != 3 || days["live:43"] != 0 {
		t.Errorf("catchup days %v", days)
	}
	start := time.Now().Add(-2 * time.Hour).Truncate(time.Minute)
	s, err := x.OpenCatchup(ctx, viewer, "live:42", start, 29*time.Minute+30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if s.Duration != 29*time.Minute+30*time.Second || !strings.Contains(s.URL, "/30/") {
		t.Errorf("stream %+v", s)
	}
	amsterdam, _ := time.LoadLocation("Europe/Amsterdam")
	if want := "/" + start.In(amsterdam).Format("2006-01-02:15-04") + "/42.ts"; !strings.HasSuffix(s.URL, want) {
		t.Errorf("url %q, want suffix %q", s.URL, want)
	}
}
