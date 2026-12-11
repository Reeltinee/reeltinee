package jellyfin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Emby item and library IDs are numbers; users are GUIDs.
const (
	eMoviesLib = "3"
	eShowsLib  = "4"
	eMusicLib  = "5"
	eMovie     = "101"
	eSeries    = "201"
	eSeason    = "202"
	eEpisode   = "203"
	eOtherSer  = "299"
)

// fakeEmby answers only the exact Emby paths the adapter should use, and
// records every request.
type fakeEmby struct {
	t        *testing.T
	mu       sync.Mutex
	reqs     []*http.Request
	bodies   []string
	status   int  // if set, every request answers this
	noData   bool // the item comes without UserData
	favorite map[string]bool
}

func (f *fakeEmby) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.reqs = append(f.reqs, r)
	f.bodies = append(f.bodies, string(b))
	f.mu.Unlock()

	if f.status != 0 {
		http.Error(w, "nope "+r.URL.String(), f.status)
		return
	}
	if r.Header.Get("X-Emby-Token") != testKey ||
		!strings.Contains(r.Header.Get("Authorization"), `Token="`+testKey+`"`) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	q := r.URL.Query()
	u := "/Users/" + userA
	switch p, m := r.URL.Path, r.Method; {
	case m == http.MethodGet && p == u+"/Views":
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": eMoviesLib, "Name": "Movies", "CollectionType": "movies"},
			{"Id": eShowsLib, "Name": "TV Shows", "CollectionType": "tvshows"},
			{"Id": eMusicLib, "Name": "Music", "CollectionType": "music"},
		}})
	case m == http.MethodGet && p == u+"/Items" && q.Has("searchTerm"):
		if q.Get("recursive") != "true" || q.Get("includeItemTypes") != "Movie,Series,Episode" {
			f.t.Errorf("search query %v", q)
		}
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": eMovie, "Name": "Heat", "Type": "Movie"},
			{"Id": eSeries, "Name": "The Wire", "Type": "Series"},
		}, "TotalRecordCount": 2})
	case m == http.MethodGet && p == u+"/Items" && q.Get("filters") == "IsResumable":
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": eEpisode, "Type": "Episode", "RunTimeTicks": int64(3600 * ticksPerSecond),
				"UserData": map[string]any{"PlaybackPositionTicks": int64(60 * ticksPerSecond), "LastPlayedDate": "2026-01-02T03:04:05.0000000Z"}},
		}, "TotalRecordCount": 1})
	case m == http.MethodGet && p == "/Items/"+eMovie+"/Similar":
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": eSeries, "Name": "The Wire", "Type": "Series"},
		}, "TotalRecordCount": 1})
	case m == http.MethodGet && p == u+"/Items" && q.Get("sortBy") == "DatePlayed" && q.Get("filters") == "":
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": eEpisode, "Type": "Episode", "SeriesId": eSeries,
				"UserData": map[string]any{"LastPlayedDate": "2026-01-02T03:04:05.0000000Z"}},
		}, "TotalRecordCount": 1})
	case m == http.MethodGet && p == u+"/Items" && q.Get("filters") == "IsFavorite":
		var items []map[string]any
		for id := range f.favorite {
			items = append(items, map[string]any{"Id": id, "Type": "Movie"})
		}
		writeJSON(w, map[string]any{"Items": items, "TotalRecordCount": len(items)})
	case m == http.MethodGet && p == u+"/Items" && q.Get("parentId") == eMoviesLib:
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": eMovie, "Name": "Heat", "Type": "Movie", "ProductionYear": 1995,
				"ProviderIds": map[string]string{"Tmdb": "949"}, "ImageTags": map[string]string{"Primary": "t"}},
		}, "TotalRecordCount": 1})
	case m == http.MethodGet && p == u+"/Items" && q.Get("parentId") == eShowsLib:
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": eSeries, "Name": "The Wire", "Type": "Series"},
		}, "TotalRecordCount": 1})
	case m == http.MethodGet && p == u+"/Items/"+eMovie:
		d := map[string]any{
			"Id": eMovie, "Name": "Heat", "Type": "Movie", "RunTimeTicks": int64(170 * 60 * ticksPerSecond),
		}
		if !f.noData {
			d["UserData"] = map[string]any{
				"PlaybackPositionTicks": int64(90 * ticksPerSecond), "PlayCount": 2,
				"IsFavorite": true, "Played": true, "LastPlayedDate": "2026-01-02T03:04:05.0000000Z",
				"Key": "tmdb-949", "ItemId": eMovie,
			}
		}
		writeJSON(w, d)
	case m == http.MethodGet && p == u+"/Items/"+eMovie+"/LocalTrailers":
		writeJSON(w, []map[string]any{{"Id": "4242", "Name": "Heat (trailer)", "RunTimeTicks": int64(90 * ticksPerSecond)}})
	case m == http.MethodGet && p == "/Shows/"+eSeries+"/Seasons":
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": eSeason, "Name": "Season 1", "Type": "Season", "IndexNumber": 1, "SeriesId": eSeries},
		}})
	case m == http.MethodGet && p == "/Shows/"+eSeries+"/Episodes":
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": eEpisode, "Name": "The Target", "Type": "Episode", "IndexNumber": 1,
				"SeasonId": eSeason, "SeriesId": eSeries},
			{"Id": "298", "Name": "Elsewhere", "Type": "Episode", "SeasonId": eSeason, "SeriesId": eOtherSer},
		}, "TotalRecordCount": 2})
	case m == http.MethodPost && p == "/Items/"+eMovie+"/PlaybackInfo":
		writeJSON(w, map[string]any{"PlaySessionId": "ps1", "MediaSources": []map[string]any{
			{"Id": "mediasource_101", "Protocol": "File", "Container": "mkv",
				"RunTimeTicks": int64(170 * 60 * ticksPerSecond)},
			{"Id": "mediasource_102", "Protocol": "File", "Container": "mp4", "Name": "4K", "Bitrate": 20000000,
				"MediaStreams": []map[string]any{
					{"Type": "Video", "Codec": "hevc", "Height": 2160, "Width": 3840, "BitDepth": 10,
						"ColorTransfer": "smpte2084", "ExtendedVideoType": "Hdr10"},
					{"Type": "Audio", "Codec": "eac3", "Channels": 6, "Language": "eng", "IsDefault": true},
				}},
		}})
	case m == http.MethodPost && p == u+"/Items/"+eMovie+"/UserData":
		w.WriteHeader(http.StatusOK)
	case (m == http.MethodPost || m == http.MethodDelete) && p == u+"/PlayedItems/"+eMovie:
		writeJSON(w, map[string]any{"Played": m == http.MethodPost})
	case (m == http.MethodPost || m == http.MethodDelete) && strings.HasPrefix(p, u+"/FavoriteItems/"):
		id := strings.TrimPrefix(p, u+"/FavoriteItems/")
		f.mu.Lock()
		if m == http.MethodPost {
			f.favorite[id] = true
		} else {
			delete(f.favorite, id)
		}
		f.mu.Unlock()
		writeJSON(w, map[string]any{"IsFavorite": m == http.MethodPost})
	default:
		http.Error(w, "no such item", http.StatusNotFound)
	}
}

func newEmbyTest(t *testing.T) (*Source, *fakeEmby, *httptest.Server) {
	t.Helper()
	f := &fakeEmby{t: t, favorite: map[string]bool{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	settings, _ := json.Marshal(Settings{URL: srv.URL + "/", APIKey: testKey})
	s, err := source.New(EmbyKind, source.Config{ID: "em1", Settings: settings, HTTP: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return s.(*Source), f, srv
}

// requests lists the recorded requests as "METHOD path", with the query
// parameters named in keep.
func (f *fakeEmby) requests(keep ...string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.reqs {
		s := r.Method + " " + r.URL.Path
		q := r.URL.Query()
		for _, k := range keep {
			if q.Has(k) {
				s += " " + k + "=" + q.Get(k)
			}
		}
		out = append(out, s)
	}
	return out
}

// checkScoped asserts every request names the viewer's user, in the path
// or as UserId, and carries the key in headers only.
func (f *fakeEmby) checkScoped(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) == 0 {
		t.Fatal("no requests")
	}
	for _, r := range f.reqs {
		inPath := strings.HasPrefix(r.URL.Path, "/Users/"+userA+"/")
		if q := r.URL.Query().Get("UserId"); !inPath && q != userA {
			t.Errorf("%s %s: not scoped to the user (UserId %q)", r.Method, r.URL, q)
		}
		if strings.Contains(r.URL.String(), testKey) {
			t.Errorf("key in URL %s", r.URL)
		}
		a := r.Header.Get("Authorization")
		for _, want := range []string{`MediaBrowser Client="Reeltinee"`, `Device="Reeltinee Server"`, `DeviceId="klieg-`, `Version="`, `Token="` + testKey + `"`} {
			if !strings.Contains(a, want) {
				t.Errorf("Authorization %q lacks %s", a, want)
			}
		}
	}
}

func (f *fakeEmby) reset() {
	f.mu.Lock()
	f.reqs, f.bodies = nil, nil
	f.mu.Unlock()
}

func TestEmbyRegistered(t *testing.T) {
	s, _, _ := newEmbyTest(t)
	if s.Kind() != "emby" || s.ID() != "em1" || s.Identity() != source.PerUser {
		t.Error("identity")
	}
	for _, c := range []source.Capability{source.Movies, source.Series, source.Play, source.Progress, source.Favorites} {
		if !source.Has(s, c) {
			t.Errorf("missing %s", c)
		}
	}
	if k := source.Kinds(); !slices.Contains(k, "emby") || !slices.Contains(k, "jellyfin") {
		t.Errorf("kinds %v", k)
	}
	_, err := NewEmby(source.Config{Settings: json.RawMessage(`{"url": "http://emby", "api_key": "` + testKey + `", "x": 1}`)})
	if err == nil || !strings.HasPrefix(err.Error(), "emby: ") || strings.Contains(err.Error(), testKey) {
		t.Errorf("error %v", err)
	}
	if _, err := NewEmby(source.Config{Settings: json.RawMessage(`{"url": "ftp://emby", "api_key": "k"}`)}); err == nil || !strings.HasPrefix(err.Error(), "emby: ") {
		t.Errorf("error %v", err)
	}
}

// TestEmbyEndpoints pins the exact request each operation makes.
func TestEmbyEndpoints(t *testing.T) {
	s, f, _ := newEmbyTest(t)
	ctx := context.Background()
	u := "/Users/" + userA
	keep := []string{"UserId", "userId", "IncludeExternalContent", "GroupItemsIntoCollections", "parentId", "filters", "seasonId"}
	for _, c := range []struct {
		name string
		run  func() error
		want []string
	}{
		{"List", func() error {
			_, err := s.List(ctx, viewer, []source.ItemKind{source.KindMovie, source.KindSeries})
			return err
		}, []string{
			"GET " + u + "/Views IncludeExternalContent=false",
			"GET " + u + "/Items GroupItemsIntoCollections=false parentId=" + eMoviesLib,
			"GET " + u + "/Items GroupItemsIntoCollections=false parentId=" + eShowsLib,
			"GET " + u + "/Items GroupItemsIntoCollections=false parentId=" + eShowsLib,
		}},
		{"Detail", func() error { _, err := s.Detail(ctx, viewer, eMovie); return err },
			[]string{"GET " + u + "/Items/" + eMovie}},
		{"LocalTrailers", func() error {
			ts, err := s.localTrailers(ctx, viewer, eMovie)
			if err == nil && (len(ts) != 1 || ts[0].ID != "4242" || ts[0].Duration != 90*time.Second) {
				return fmt.Errorf("trailers %+v", ts)
			}
			return err
		}, []string{"GET " + u + "/Items/" + eMovie + "/LocalTrailers"}},
		{"Seasons", func() error { _, err := s.Seasons(ctx, viewer, eSeries); return err },
			[]string{"GET /Shows/" + eSeries + "/Seasons UserId=" + userA}},
		{"Episodes", func() error { _, err := s.Episodes(ctx, viewer, eSeries, eSeason); return err },
			[]string{"GET /Shows/" + eSeries + "/Episodes UserId=" + userA + " seasonId=" + eSeason}},
		{"Open", func() error { _, err := s.Open(ctx, viewer, eMovie); return err },
			[]string{"POST /Items/" + eMovie + "/PlaybackInfo UserId=" + userA}},
		{"Progress", func() error { _, err := s.Progress(ctx, viewer, eMovie); return err },
			[]string{"GET " + u + "/Items/" + eMovie}},
		{"ReportProgress position", func() error {
			return s.ReportProgress(ctx, viewer, eMovie, source.Position{At: time.Minute, Duration: time.Hour})
		}, []string{"GET " + u + "/Items/" + eMovie, "POST " + u + "/Items/" + eMovie + "/UserData"}},
		{"ReportProgress played", func() error {
			return s.ReportProgress(ctx, viewer, eMovie, source.Position{At: 58 * time.Minute, Duration: time.Hour})
		}, []string{"POST " + u + "/PlayedItems/" + eMovie}},
		{"MarkUnplayed", func() error { return s.MarkUnplayed(ctx, viewer, eMovie) },
			[]string{"DELETE " + u + "/PlayedItems/" + eMovie}},
		{"Favorites", func() error { _, err := s.Favorites(ctx, viewer); return err },
			[]string{"GET " + u + "/Items GroupItemsIntoCollections=false filters=IsFavorite"}},
		{"Resuming", func() error {
			rs, err := s.Resuming(ctx, viewer, 5)
			if err == nil && (len(rs) != 1 || rs[0].ItemID != eEpisode || rs[0].Position.At != time.Minute || rs[0].LastPlayed.IsZero()) {
				return fmt.Errorf("resuming %+v", rs)
			}
			return err
		}, []string{"GET " + u + "/Items GroupItemsIntoCollections=false filters=IsResumable"}},
		{"Similar", func() error {
			items, err := s.Similar(ctx, viewer, eMovie, 5)
			if err == nil && (len(items) != 1 || items[0].ID != eSeries) {
				return fmt.Errorf("similar %+v", items)
			}
			return err
		}, []string{"GET /Items/" + eMovie + "/Similar UserId=" + userA}},
		{"RecentlyPlayed", func() error {
			ps, err := s.RecentlyPlayed(ctx, viewer, 5)
			if err == nil && (len(ps) != 1 || ps[0].ItemID != eEpisode || ps[0].SeriesID != eSeries) {
				return fmt.Errorf("played %+v", ps)
			}
			return err
		}, []string{"GET " + u + "/Items GroupItemsIntoCollections=false",
			"GET " + u + "/Items GroupItemsIntoCollections=false filters=IsResumable"}},
		{"SetFavorite", func() error { return s.SetFavorite(ctx, viewer, eMovie, true) },
			[]string{"POST " + u + "/FavoriteItems/" + eMovie}},
		{"UnsetFavorite", func() error { return s.SetFavorite(ctx, viewer, eMovie, false) },
			[]string{"DELETE " + u + "/FavoriteItems/" + eMovie}},
	} {
		f.reset()
		if err := c.run(); err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got := f.requests(keep...); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got  %q\n want %q", c.name, got, c.want)
		}
		f.checkScoped(t)
	}
}

func TestEmbyMapping(t *testing.T) {
	s, _, _ := newEmbyTest(t)
	ctx := context.Background()
	cat, err := s.List(ctx, viewer, []source.ItemKind{source.KindMovie, source.KindSeries})
	if err != nil {
		t.Fatal(err)
	}
	// Numeric library IDs are libraries; music is skipped.
	if len(cat.Categories) != 2 || cat.Categories[0].ID != eMoviesLib || cat.Categories[1].ID != eShowsLib {
		t.Errorf("categories %+v", cat.Categories)
	}
	if len(cat.Items) != 2 || cat.Items[0].ID != eMovie || cat.Items[0].Category != eMoviesLib ||
		cat.Items[0].ProviderIDs["tmdb"] != "949" ||
		cat.Items[0].Image != s.c.base+"/Items/"+eMovie+"/Images/Primary?tag=t&maxHeight=600&quality=80" {
		t.Errorf("items %+v", cat.Items)
	}
	seasons, err := s.Seasons(ctx, viewer, eSeries)
	if err != nil || len(seasons) != 1 || seasons[0].ID != eSeason || seasons[0].ParentID != eSeries {
		t.Errorf("seasons %+v %v", seasons, err)
	}
	// The episode of another series is dropped: numeric series IDs compare.
	eps, err := s.Episodes(ctx, viewer, eSeries, eSeason)
	if err != nil || len(eps) != 1 || eps[0].ID != eEpisode || eps[0].ParentID != eSeason {
		t.Errorf("episodes %+v %v", eps, err)
	}
	d, err := s.Detail(ctx, viewer, eMovie)
	if err != nil || d.Title != "Heat" || d.Resume != 90*time.Second || !d.Played || !d.Favorite {
		t.Errorf("detail %+v %v", d, err)
	}
}

func TestEmbyIDs(t *testing.T) {
	s, f, _ := newEmbyTest(t)
	ctx := context.Background()
	for _, id := range []string{"", "-1", "1.5", "12a", "../1", eMovie + "/..", eMovie + "?x=1", "12345678901234567890"} {
		calls := map[string]error{}
		_, calls["Detail"] = s.Detail(ctx, viewer, id)
		_, calls["Open"] = s.Open(ctx, viewer, id)
		calls["ReportProgress"] = s.ReportProgress(ctx, viewer, id, source.Position{})
		calls["MarkUnplayed"] = s.MarkUnplayed(ctx, viewer, id)
		calls["SetFavorite"] = s.SetFavorite(ctx, viewer, id, true)
		for name, err := range calls {
			if !errors.Is(err, source.ErrNotFound) || !strings.HasPrefix(err.Error(), "emby: ") {
				t.Errorf("%s(%q): %v", name, id, err)
			}
		}
	}
	for _, v := range []source.Viewer{{UserID: "u1"}, {UserID: "u1", Account: "../Users"}, {UserID: "u1", Account: "12a"}} {
		if _, err := s.List(ctx, v, []source.ItemKind{source.KindMovie}); !errors.Is(err, source.ErrNoAccount) {
			t.Errorf("account %q: %v", v.Account, err)
		}
		if err := s.ReportProgress(ctx, v, eMovie, source.Position{At: time.Second}); !errors.Is(err, source.ErrNoAccount) {
			t.Errorf("account %q: %v", v.Account, err)
		}
		if err := s.MarkUnplayed(ctx, v, eMovie); !errors.Is(err, source.ErrNoAccount) {
			t.Errorf("MarkUnplayed account %q: %v", v.Account, err)
		}
	}
	if len(f.reqs) != 0 {
		t.Errorf("%d requests made for invalid IDs or accounts", len(f.reqs))
	}
	// A dashed user GUID is sent in its 32-digit form.
	dashed := source.Viewer{UserID: "u1", Account: "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"}
	if _, err := s.Detail(ctx, dashed, eMovie); err != nil {
		t.Fatal(err)
	}
	if p := f.reqs[0].URL.Path; p != "/Users/"+userA+"/Items/"+eMovie {
		t.Errorf("path %s", p)
	}
}

func TestEmbyOpen(t *testing.T) {
	s, f, _ := newEmbyTest(t)
	st, err := s.Open(context.Background(), viewer, eMovie)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.bodies[0], `"UserId":"`+userA+`"`) {
		t.Errorf("body %s", f.bodies[0])
	}
	if st.URL != s.c.base+"/Videos/"+eMovie+"/stream?PlaySessionId=ps1&mediaSourceId=mediasource_101&static=true" {
		t.Errorf("URL %s", st.URL)
	}
	if strings.Contains(st.URL, testKey) {
		t.Errorf("key in URL %s", st.URL)
	}
	if st.Header.Get("Authorization") != s.c.authorization() || st.Header.Get("X-Emby-Token") != testKey {
		t.Errorf("header %v", st.Header)
	}
	if st.Container != "mkv" || st.Duration != 170*time.Minute || st.DirectOK || st.Live {
		t.Errorf("%+v", st)
	}
	if err := source.CheckURL(context.Background(), st.URL, source.URLPolicy{AllowHosts: []string{"127.0.0.1"}}); err != nil {
		t.Error(err)
	}
}

func TestEmbyVersions(t *testing.T) {
	s, _, _ := newEmbyTest(t)
	vs, err := s.Versions(context.Background(), viewer, eMovie)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 2 || vs[0].ID != "mediasource_101" || vs[0].Video != nil || vs[1].ID != "mediasource_102" ||
		vs[1].Video == nil || vs[1].Video.HDR != "hdr10" || vs[1].Video.Height != 2160 || vs[1].Bitrate != 20000000 {
		t.Fatalf("%+v", vs)
	}
	st, err := s.OpenVersion(context.Background(), viewer, eMovie, "mediasource_102")
	if err != nil {
		t.Fatal(err)
	}
	if st.URL != s.c.base+"/Videos/"+eMovie+"/stream?PlaySessionId=ps1&mediaSourceId=mediasource_102&static=true" ||
		st.Container != "mp4" {
		t.Errorf("%+v", st)
	}
}

func TestEmbyReportProgress(t *testing.T) {
	s, f, _ := newEmbyTest(t)
	ctx := context.Background()

	// A position is written back over the user data Emby holds, so the
	// favorite, played flag and play count survive.
	if err := s.ReportProgress(ctx, viewer, eMovie, source.Position{At: 90 * time.Second, Duration: 100 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(f.bodies[1]), &body); err != nil {
		t.Fatalf("body %s: %v", f.bodies[1], err)
	}
	if body["PlaybackPositionTicks"] != float64(900000000) || body["IsFavorite"] != true || body["Played"] != true ||
		body["PlayCount"] != float64(2) || body["Key"] != "tmdb-949" {
		t.Errorf("body %s", f.bodies[1])
	}
	if ct := f.reqs[1].Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type %q", ct)
	}

	// Without user data only the position is sent.
	f.reset()
	f.noData = true
	pinLastPlayed(t)
	if err := s.ReportProgress(ctx, viewer, eMovie, source.Position{At: -time.Second}); err != nil {
		t.Fatal(err)
	}
	if f.bodies[1] != `{"LastPlayedDate":"2026-11-29T04:00:00Z","PlaybackPositionTicks":0}` {
		t.Errorf("body %s", f.bodies[1])
	}
	// An idle write (a paused player's) leaves LastPlayedDate as Emby has
	// it.
	f.reset()
	f.noData = true
	if err := s.ReportProgress(ctx, viewer, eMovie, source.Position{At: time.Second, Idle: true}); err != nil {
		t.Fatal(err)
	}
	if f.bodies[1] != `{"PlaybackPositionTicks":10000000}` {
		t.Errorf("idle body %s", f.bodies[1])
	}

	// Past 95%, or when played, the item is marked played; nothing else.
	for _, p := range []source.Position{{At: 95 * time.Minute, Duration: 100 * time.Minute}, {Played: true}} {
		f.reset()
		if err := s.ReportProgress(ctx, viewer, eMovie, p); err != nil {
			t.Fatal(err)
		}
		if got := f.requests(); !slices.Equal(got, []string{"POST /Users/" + userA + "/PlayedItems/" + eMovie}) || f.bodies[0] != "" {
			t.Errorf("%+v: %q %q", p, got, f.bodies)
		}
	}
	f.checkScoped(t)

	f.noData = false
	p, err := s.Progress(ctx, viewer, eMovie)
	if err != nil || p != (source.Position{At: 90 * time.Second, Duration: 170 * time.Minute, Played: true}) {
		t.Errorf("progress %+v %v", p, err)
	}
}

func TestEmbyFavorites(t *testing.T) {
	s, f, _ := newEmbyTest(t)
	ctx := context.Background()
	if err := s.SetFavorite(ctx, viewer, eMovie, true); err != nil {
		t.Fatal(err)
	}
	favs, err := s.Favorites(ctx, viewer)
	if err != nil || !slices.Equal(favs, []string{eMovie}) {
		t.Errorf("favorites %v %v", favs, err)
	}
	q := f.reqs[1].URL.Query()
	if q.Get("filters") != "IsFavorite" || q.Get("recursive") != "true" || q.Get("includeItemTypes") != "Movie,Series" {
		t.Errorf("favorites query %v", q)
	}
	if err := s.SetFavorite(ctx, viewer, eMovie, false); err != nil {
		t.Fatal(err)
	}
	if favs, _ := s.Favorites(ctx, viewer); len(favs) != 0 {
		t.Errorf("still favorite: %v", favs)
	}
	f.checkScoped(t)
}

func TestEmbyErrorsAndKeyNeverLeaks(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		status int
		want   []error
	}{
		{http.StatusUnauthorized, []error{ErrKeyRejected, source.ErrUnavailable}},
		{http.StatusInternalServerError, []error{source.ErrUnavailable}},
		{http.StatusNotFound, []error{source.ErrNotFound}},
	} {
		s, f, _ := newEmbyTest(t)
		f.status = c.status
		var errs []error
		_, err := s.Detail(ctx, viewer, eMovie)
		errs = append(errs, err)
		_, err = s.Open(ctx, viewer, eMovie)
		errs = append(errs, err)
		errs = append(errs, s.ReportProgress(ctx, viewer, eMovie, source.Position{At: time.Second}))
		errs = append(errs, s.ReportProgress(ctx, viewer, eMovie, source.Position{Played: true}))
		errs = append(errs, s.SetFavorite(ctx, viewer, eMovie, true))
		for i, err := range errs {
			for _, w := range c.want {
				if !errors.Is(err, w) {
					t.Errorf("HTTP %d call %d: %v, want %v", c.status, i, err, w)
				}
			}
			if err != nil && (strings.Contains(err.Error(), testKey) || !strings.HasPrefix(err.Error(), "emby ")) {
				t.Errorf("error %q", err)
			}
		}
	}
}

func TestEmbySearch(t *testing.T) {
	s, f, _ := newEmbyTest(t)
	items, err := s.Search(context.Background(), viewer, "the", 5)
	if err != nil {
		t.Fatal(err)
	}
	f.checkScoped(t)
	if len(items) != 2 || items[0].ID != eMovie || items[1].Kind != source.KindSeries {
		t.Errorf("items %+v", items)
	}
	if got := f.requests("searchTerm", "limit"); !slices.Equal(got, []string{"GET /Users/" + userA + "/Items searchTerm=the limit=5"}) {
		t.Errorf("requests %v", got)
	}
}
