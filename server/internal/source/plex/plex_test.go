package plex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

const testToken = "PlexTok-0123456789abc_XYZ"

var viewer = source.Viewer{UserID: "u1"}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakePMS answers the endpoints the adapter uses from testdata fixtures
// (and generated movie pages) and records every request.
type fakePMS struct {
	t       *testing.T
	nMovies int
	mu      sync.Mutex
	reqs    []*http.Request
	status  int // if set, every request answers this
}

func (f *fakePMS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.reqs = append(f.reqs, r)
	f.mu.Unlock()
	if f.status != 0 {
		http.Error(w, "nope "+r.URL.String(), f.status)
		return
	}
	if r.Header.Get("X-Plex-Token") != testToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Header.Get("Accept") != "application/json" {
		// Plex answers XML then.
		w.Header().Set("Content-Type", "text/xml")
		w.Write([]byte(`<MediaContainer/>`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	q := r.URL.Query()
	switch p := r.URL.Path; p {
	case "/library/sections":
		w.Write(fixture(f.t, "sections.json"))
	case "/library/sections/1/all":
		if q.Get("type") != "1" || q.Get("includeGuids") != "1" {
			f.t.Errorf("movies query %v", q)
		}
		f.movies(w, q)
	case "/library/sections/2/all":
		if q.Get("type") != "2" {
			f.t.Errorf("shows query %v", q)
		}
		w.Write(fixture(f.t, "shows.json"))
	case "/library/sections/3/all":
		f.t.Errorf("music section read")
	case "/library/metadata/101":
		w.Write(fixture(f.t, "movie.json"))
	case "/library/metadata/151":
		w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"151","type":"clip","subtype":"trailer","extraType":1,"title":"Heat (trailer)","duration":150000,
			"Media":[{"id":5101,"container":"mp4","Part":[{"id":6101,"key":"/library/parts/6101/1700000151/file.mp4","container":"mp4"}]}]}]}}`))
	case "/library/metadata/153":
		w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"153","type":"clip","subtype":"behindTheScenes","extraType":5,
			"Media":[{"Part":[{"key":"/library/parts/6103/1700000153/file.mp4"}]}]}]}}`))
	case "/library/metadata/401":
		w.Write(fixture(f.t, "track.json"))
	case "/library/metadata/103":
		w.Write(fixture(f.t, "movie_versions.json"))
	case "/library/metadata/200":
		// childCount counts the Specials season show_children.json lists.
		w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"200","type":"show","title":"The Wire","childCount":2,"studio":"HBO"}]}}`))
	case "/library/metadata/200/children":
		w.Write(fixture(f.t, "show_children.json"))
	case "/library/metadata/210/children", "/library/metadata/200/allLeaves":
		w.Write(fixture(f.t, "season_children.json"))
	case "/library/metadata/101/similar":
		if q.Get("count") == "" {
			f.t.Errorf("similar query %v", q)
		}
		w.Write([]byte(`{"MediaContainer":{"Metadata":[
			{"ratingKey":"103","type":"movie","title":"Ronin","year":1998,"Genre":[{"tag":"Action"}]},
			{"ratingKey":"200","type":"show","title":"The Wire"},
			{"ratingKey":"101","type":"movie","title":"Heat"},
			{"ratingKey":"401","type":"track","title":"A song"},
			{"ratingKey":"../x","type":"movie","title":"bad key"}]}}`))
	case "/library/metadata/102":
		// A movie whose only part key isn't a file under /library/parts.
		w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"102","type":"movie","title":"X",
			"Media":[{"Part":[{"key":"http://elsewhere.example/file.mkv"}]},{"Part":[{"key":"/library/parts/7/../../x"}]}]}]}}`))
	default:
		http.NotFound(w, r)
	}
}

// movies answers a page of nMovies generated movies; the first is Heat as
// a legacy (com.plexapp.agents) match.
func (f *fakePMS) movies(w http.ResponseWriter, q url.Values) {
	start, _ := strconv.Atoi(q.Get("X-Plex-Container-Start"))
	size, _ := strconv.Atoi(q.Get("X-Plex-Container-Size"))
	var items []map[string]any
	for i := start; i < min(start+size, f.nMovies); i++ {
		items = append(items, map[string]any{
			"ratingKey": strconv.Itoa(1000 + i), "type": "movie", "title": fmt.Sprintf("Movie %d", i),
		})
	}
	if start == 0 && len(items) > 0 {
		items[0] = map[string]any{
			"ratingKey": "101", "type": "movie", "title": "Heat", "year": 1995, "rating": 8.7,
			"guid":    "com.plexapp.agents.imdb://tt0113277?lang=en",
			"addedAt": 1700000101, "thumb": "/library/metadata/101/thumb/1730000101",
			"Genre": []map[string]any{{"tag": "Crime"}, {"tag": "Drama"}},
		}
		if len(items) > 1 {
			items[1] = map[string]any{"ratingKey": "../x", "type": "movie", "title": "bad key"}
		}
	}
	b, _ := json.Marshal(map[string]any{"MediaContainer": map[string]any{
		"size": len(items), "totalSize": f.nMovies, "offset": start, "Metadata": items,
	}})
	w.Write(b)
}

func newTest(t *testing.T) (*Source, *fakePMS, *httptest.Server) {
	t.Helper()
	f := &fakePMS{t: t, nMovies: 3}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	s, err := New(source.Config{ID: "px1", HTTP: srv.Client(),
		Settings: json.RawMessage(`{"url": "` + srv.URL + `/", "token": "` + testToken + `"}`)})
	if err != nil {
		t.Fatal(err)
	}
	return s, f, srv
}

func (f *fakePMS) requests() []*http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reqs)
}

// checkRequests: every request carries the token and client headers, and
// the token is in no URL.
func checkRequests(t *testing.T, f *fakePMS) {
	t.Helper()
	reqs := f.requests()
	if len(reqs) == 0 {
		t.Fatal("no requests")
	}
	for _, r := range reqs {
		if strings.Contains(r.URL.String(), testToken) {
			t.Errorf("token in URL %s", r.URL)
		}
		if r.Method != http.MethodGet {
			t.Errorf("%s %s: Reeltinee never writes to Plex", r.Method, r.URL)
		}
		if r.Header.Get("X-Plex-Product") != "Reeltinee" || !strings.HasPrefix(r.Header.Get("X-Plex-Client-Identifier"), "klieg-") {
			t.Errorf("client headers %v", r.Header)
		}
	}
}

func TestRegisteredAndDeclares(t *testing.T) {
	if !slices.Contains(source.Kinds(), "plex") {
		t.Fatal("plex not registered")
	}
	s, _, _ := newTest(t)
	if s.Kind() != "plex" || s.ID() != "px1" || s.Identity() != source.Shared || !source.IsLibrary(s) {
		t.Error("identity")
	}
	for _, c := range []source.Capability{source.Movies, source.Series, source.Play} {
		if !source.Has(s, c) {
			t.Errorf("missing %s", c)
		}
	}
	// Watch state is Reeltinee's: Plex's is the owner's, not the viewer's.
	for _, c := range []source.Capability{source.Live, source.Progress, source.Favorites} {
		if source.Has(s, c) {
			t.Errorf("declares %s", c)
		}
	}
	var src source.Source = s
	if _, ok := src.(source.ProgressTracker); ok {
		t.Error("tracks progress at the source")
	}
	if _, ok := src.(source.FavoriteTracker); ok {
		t.Error("tracks favorites at the source")
	}
}

func TestSettings(t *testing.T) {
	bad := []string{
		``, `{}`, `{"url": "http://plex:32400"}`, `{"token": "k"}`,
		`{"url": "ftp://plex", "token": "k"}`,
		`{"url": "plex:32400", "token": "k"}`,
		`{"url": "http://u:p@plex", "token": "k"}`,
		`{"url": "http://plex/?X-Plex-Token=k", "token": "k"}`,
		`{"url": "http://plex", "token": "k x"}`,
		`{"url": "http://plex", "token": "k", "extra": 1}`,
		`{"url": "http://plex", "api_key": "k"}`,
	}
	for _, b := range bad {
		if _, err := New(source.Config{Settings: json.RawMessage(b)}); err == nil {
			t.Errorf("%s accepted", b)
		}
	}
	// The decoder must not quote the token back.
	_, err := New(source.Config{Settings: json.RawMessage(`{"url": "http://plex", "token": "` + testToken + `", "x": 1}`)})
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Errorf("error %v", err)
	}
	s, err := New(source.Config{ID: "a", Settings: json.RawMessage(`{"url": " http://plex.local:32400/ ", "token": "k"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if s.c.base != "http://plex.local:32400" {
		t.Errorf("base %q", s.c.base)
	}
	s2, _ := New(source.Config{ID: "a", Settings: json.RawMessage(`{"url": "http://other", "token": "k"}`)})
	s3, _ := New(source.Config{ID: "b", Settings: json.RawMessage(`{"url": "http://other", "token": "k"}`)})
	if s.c.clientID != s2.c.clientID || s.c.clientID == s3.c.clientID {
		t.Error("client identifier not stable per source")
	}
}

func TestListPagingAndMapping(t *testing.T) {
	s, f, srv := newTest(t)
	f.nMovies = pageSize + 7
	cat, err := s.List(context.Background(), viewer, []source.ItemKind{source.KindMovie, source.KindSeries})
	if err != nil {
		t.Fatal(err)
	}
	checkRequests(t, f)
	if len(cat.Categories) != 2 || cat.Categories[0] != (source.Category{ID: "1", Kind: source.KindMovie, Name: "Movies"}) ||
		cat.Categories[1] != (source.Category{ID: "2", Kind: source.KindSeries, Name: "TV Shows"}) {
		t.Fatalf("categories %+v", cat.Categories)
	}
	var movies, shows []source.Item
	for _, it := range cat.Items {
		switch it.Kind {
		case source.KindMovie:
			movies = append(movies, it)
		case source.KindSeries:
			shows = append(shows, it)
		}
	}
	if len(movies) != f.nMovies-1 || len(shows) != 2 { // less the bad key
		t.Fatalf("%d movies, %d shows", len(movies), len(shows))
	}
	heat := movies[0]
	if heat.ID != "101" || heat.Title != "Heat" || heat.Year != 1995 || heat.Category != "1" || heat.Rating != 8.7 ||
		!slices.Equal(heat.Genres, []string{"Crime", "Drama"}) || !heat.Added.Equal(time.Unix(1700000101, 0)) {
		t.Errorf("heat %+v", heat)
	}
	// Same form as Jellyfin's: lowercase provider, the ID as text.
	if !maps.Equal(heat.ProviderIDs, source.ProviderIDs{"imdb": "tt0113277"}) {
		t.Errorf("legacy provider IDs %v", heat.ProviderIDs)
	}
	wantImg := srv.URL + "/photo/:/transcode?height=600&minSize=1&upscale=0&url=%2Flibrary%2Fmetadata%2F101%2Fthumb%2F1730000101&width=400"
	if heat.Image != wantImg {
		t.Errorf("image %q", heat.Image)
	}
	wire := shows[0]
	if wire.ID != "200" || wire.Rating != 9.3 || !maps.Equal(wire.ProviderIDs, source.ProviderIDs{"imdb": "tt0306414", "tmdb": "1438", "tvdb": "79126"}) {
		t.Errorf("wire %+v", wire)
	}
	if bb := shows[1]; !maps.Equal(bb.ProviderIDs, source.ProviderIDs{"tvdb": "81189"}) || bb.Category != "2" {
		t.Errorf("legacy tvdb %+v", bb)
	}
	for _, it := range cat.Items {
		if strings.Contains(it.Image, testToken) || !validKey(it.ID) {
			t.Errorf("item %+v", it)
		}
	}
	pages := 0
	for _, r := range f.requests() {
		if r.URL.Path == "/library/sections/1/all" {
			pages++
		}
	}
	if pages != 2 {
		t.Errorf("%d movie pages", pages)
	}

	// Only what's wanted is read.
	f.reqs = nil
	cat, err = s.List(context.Background(), viewer, []source.ItemKind{source.KindSeries})
	if err != nil || len(cat.Categories) != 1 || cat.Categories[0].ID != "2" {
		t.Fatalf("series only: %+v %v", cat.Categories, err)
	}
	for _, r := range f.requests() {
		if r.URL.Path == "/library/sections/1/all" {
			t.Error("movies read for a series-only list")
		}
	}
}

func TestDetail(t *testing.T) {
	s, f, srv := newTest(t)
	d, err := s.Detail(context.Background(), viewer, "101")
	if err != nil {
		t.Fatal(err)
	}
	checkRequests(t, f)
	if q := f.requests()[0].URL.Query(); q.Get("includeGuids") != "1" || q.Get("includeExtras") != "1" {
		t.Errorf("detail query %v", q)
	}
	if d.Title != "Heat" || d.Overview != "A heist." || d.Runtime != 10227*time.Second || d.Rating != 9.4 ||
		!slices.Equal(d.Directors, []string{"Michael Mann"}) || !slices.Equal(d.Cast, []string{"Al Pacino", "Robert De Niro"}) {
		t.Errorf("detail %+v", d)
	}
	if !maps.Equal(d.ProviderIDs, source.ProviderIDs{"imdb": "tt0113277", "tmdb": "949", "tvdb": "1234"}) {
		t.Errorf("provider IDs %v", d.ProviderIDs)
	}
	if !strings.HasPrefix(d.Backdrop, srv.URL+"/photo/:/transcode?") || !strings.Contains(d.Backdrop, "url=%2Flibrary%2Fmetadata%2F101%2Fart%2F1730000101") ||
		strings.Contains(d.Backdrop, testToken) {
		t.Errorf("backdrop %q", d.Backdrop)
	}
	if d.Ratings != (source.Ratings{RTCritic: 87, RTAudience: 94}) {
		t.Errorf("ratings %+v", d.Ratings)
	}
	// Only the trailer extra that is a file on the server is listed.
	if len(d.LocalTrailers) != 1 || d.LocalTrailers[0] != (source.Trailer{ID: "151", Title: "Heat (trailer)", Duration: 150 * time.Second}) {
		t.Errorf("trailers %+v", d.LocalTrailers)
	}
	// Plex's own view state is the owner's, not the viewer's.
	if d.Resume != 0 || d.Played || d.Favorite {
		t.Errorf("owner's state leaked: %+v", d)
	}

	for _, id := range []string{"401", "555", "../library/sections", "1?x=y", "", "12345678901234567890"} {
		f.reqs = nil
		_, err := s.Detail(context.Background(), viewer, id)
		if !errors.Is(err, source.ErrNotFound) {
			t.Errorf("%q: %v", id, err)
		}
		if !validKey(id) && len(f.requests()) != 0 {
			t.Errorf("%q: requested", id)
		}
	}
}

// Plex's markers are the intro and credits; commercials and bad ranges
// are dropped, and the request asks for them.
func TestSegments(t *testing.T) {
	s, f, _ := newTest(t)
	ctx := context.Background()
	segs, err := s.Segments(ctx, viewer, "101")
	if err != nil {
		t.Fatal(err)
	}
	want := []source.Segment{
		{Kind: source.SegmentIntro, Start: 12 * time.Second, End: 75 * time.Second},
		{Kind: source.SegmentCredits, Start: 9800 * time.Second, End: 10227 * time.Second},
	}
	if !slices.Equal(segs, want) {
		t.Errorf("segments %+v", segs)
	}
	var asked bool
	for _, r := range f.requests() {
		if r.URL.Path == "/library/metadata/101" {
			asked = true
			if q := r.URL.Query(); q.Get("includeMarkers") != "1" {
				t.Errorf("markers query %v", q)
			}
		}
	}
	if !asked {
		t.Error("no marker request")
	}
	// No Marker field: no segments, and no error.
	if segs, err := s.Segments(ctx, viewer, "103"); err != nil || segs != nil {
		t.Errorf("no markers: %v %v", segs, err)
	}
	// An item Plex doesn't know is none too, as for Jellyfin.
	if segs, err := s.Segments(ctx, viewer, "555"); err != nil || segs != nil {
		t.Errorf("missing item: %v %v", segs, err)
	}
}

func TestSeasonsAndEpisodes(t *testing.T) {
	s, f, _ := newTest(t)
	ctx := context.Background()
	seasons, err := s.Seasons(ctx, viewer, "200")
	if err != nil {
		t.Fatal(err)
	}
	if len(seasons) != 2 || seasons[0].ID != "210" || seasons[0].Kind != source.KindSeason || seasons[0].Number != 1 ||
		seasons[0].ParentID != "200" || !strings.Contains(seasons[0].Image, "%2Flibrary%2Fmetadata%2F200%2Fthumb") ||
		seasons[1].Number != 0 || seasons[1].Title != "Specials" {
		t.Fatalf("seasons %+v", seasons)
	}
	eps, err := s.Episodes(ctx, viewer, "200", "210")
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 2 || eps[0].ID != "211" || eps[0].Number != 1 || eps[0].ParentID != "210" || eps[0].Kind != source.KindEpisode ||
		!maps.Equal(eps[0].ProviderIDs, source.ProviderIDs{"imdb": "tt0749451", "tvdb": "349232"}) ||
		!strings.Contains(eps[1].Image, "%2Flibrary%2Fmetadata%2F200%2Fthumb") {
		t.Fatalf("episodes %+v", eps)
	}
	all, err := s.Episodes(ctx, viewer, "200", "")
	if err != nil || len(all) != 2 {
		t.Fatalf("all episodes %+v %v", all, err)
	}
	// A season of another show lists nothing of it.
	other, err := s.Episodes(ctx, viewer, "900", "210")
	if err != nil || len(other) != 0 {
		t.Errorf("other show's season: %+v %v", other, err)
	}
	checkRequests(t, f)
	for _, c := range [][2]string{{"../x", ""}, {"200", "../x"}} {
		if _, err := s.Episodes(ctx, viewer, c[0], c[1]); !errors.Is(err, source.ErrNotFound) {
			t.Errorf("%v: %v", c, err)
		}
	}
	if _, err := s.Seasons(ctx, viewer, "x"); !errors.Is(err, source.ErrNotFound) {
		t.Error(err)
	}
}

func TestOpen(t *testing.T) {
	s, f, srv := newTest(t)
	st, err := s.Open(context.Background(), viewer, "101")
	if err != nil {
		t.Fatal(err)
	}
	if st.URL != srv.URL+"/library/parts/6001/1700000101/file.mkv" || st.Container != "mkv" || st.Duration != 10227*time.Second ||
		st.DirectOK || st.Live {
		t.Errorf("stream %+v", st)
	}
	if strings.Contains(st.URL, testToken) || st.Header.Get("X-Plex-Token") != testToken ||
		st.Header.Get("X-Plex-Client-Identifier") != s.c.clientID || st.Header.Get("X-Plex-Product") != "Reeltinee" {
		t.Errorf("stream auth %q %v", st.URL, st.Header)
	}
	if err := source.CheckURL(context.Background(), st.URL, source.URLPolicy{AllowHosts: []string{"127.0.0.1"}}); err != nil {
		t.Error(err)
	}
	// What a relay would send gets the file.
	req, _ := http.NewRequest(http.MethodGet, st.URL, nil)
	req.Header = st.Header.Clone()
	f.reqs = nil
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if r := f.requests(); len(r) != 1 || r[0].Header.Get("X-Plex-Token") != testToken {
		t.Error("stream request without the token")
	}

	for _, id := range []string{"102", "200", "401", "x"} {
		if _, err := s.Open(context.Background(), viewer, id); !errors.Is(err, source.ErrNotFound) {
			t.Errorf("open %s: %v", id, err)
		}
	}
}

// Versions lists each Media with its first part's streams (or the
// Media's own summary), leaving out one with no file on the server;
// OpenVersion opens the Media asked for.
func TestVersions(t *testing.T) {
	s, _, srv := newTest(t)
	vs, err := s.Versions(context.Background(), viewer, "103")
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 2 {
		t.Fatalf("%+v", vs)
	}
	v := vs[0]
	if v.ID != "7001" || v.Container != "mkv" || v.Size != 33000000000 || v.Bitrate != 31000000 || v.Duration != 144*time.Minute {
		t.Errorf("7001 %+v", v)
	}
	if vv := v.Video; vv == nil || vv.Codec != "hevc" || vv.Level != 51 || vv.BitDepth != 10 || vv.PixFmt != "yuv420p10le" ||
		vv.HDR != "hdr10" || !vv.DolbyVision || vv.Height != 1600 || vv.Bitrate != 28000000 || vv.Interlaced {
		t.Errorf("7001 video %+v", vv)
	}
	if len(v.Audio) != 2 || v.Audio[0].Codec != "truehd" || !v.Audio[0].Default || v.Audio[1].Language != "fra" {
		t.Errorf("7001 audio %+v", v.Audio)
	}
	if len(v.Subtitles) != 2 || v.Subtitles[0].Codec != "pgs" || !v.Subtitles[1].Forced {
		t.Errorf("7001 subtitles %+v", v.Subtitles)
	}
	v = vs[1]
	if v.ID != "7002" || v.Video == nil || v.Video.Codec != "h264" || v.Video.Height != 800 ||
		len(v.Audio) != 1 || v.Audio[0].Codec != "eac3" || v.Audio[0].Channels != 6 || v.Bitrate != 10500000 {
		t.Errorf("7002 %+v %+v", v, v.Video)
	}

	st, err := s.OpenVersion(context.Background(), viewer, "103", "7002")
	if err != nil {
		t.Fatal(err)
	}
	if st.URL != srv.URL+"/library/parts/8002/1700000103/file.mkv" || st.Header.Get("X-Plex-Token") != testToken ||
		st.Duration != 144*time.Minute {
		t.Errorf("%+v", st)
	}
	// The first Media by default, and nothing for an unknown or fileless one.
	if st, err := s.Open(context.Background(), viewer, "103"); err != nil || !strings.Contains(st.URL, "/8001/") {
		t.Errorf("open: %v %+v", err, st)
	}
	for _, id := range []string{"7003", "9999"} {
		if _, err := s.OpenVersion(context.Background(), viewer, "103", id); !errors.Is(err, source.ErrNotFound) {
			t.Errorf("version %s: %v", id, err)
		}
	}
	if _, err := s.Versions(context.Background(), viewer, "102"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("no files: %v", err)
	}
	var _ source.Versioner = s
}

func TestImageHeader(t *testing.T) {
	s, _, srv := newTest(t)
	cat, err := s.List(context.Background(), viewer, []source.ItemKind{source.KindMovie})
	if err != nil {
		t.Fatal(err)
	}
	h := s.ImageHeader(cat.Items[0].Image)
	if h.Get("X-Plex-Token") != testToken {
		t.Fatalf("own image header %v", h)
	}
	u, _ := url.Parse(srv.URL)
	for _, raw := range []string{
		"http://elsewhere.example/photo/:/transcode?url=x",
		"https://" + u.Host + "/photo/:/transcode?url=x",
		"http://" + u.Hostname() + ":1/photo/:/transcode?url=x",
		srv.URL + "/library/sections",
		srv.URL + "/:/prefs",
		"http://user@" + u.Host + "/photo/:/transcode",
		"::",
	} {
		if h := s.ImageHeader(raw); h != nil {
			t.Errorf("token offered for %s", raw)
		}
	}
	if h := s.ImageHeader(srv.URL + "/library/metadata/101/thumb/1"); h == nil {
		t.Error("no token for a thumb path")
	}
}

func TestErrorsAndTokenNeverLeaks(t *testing.T) {
	ctx := context.Background()
	everything := func(s *Source) []error {
		var errs []error
		add := func(err error) { errs = append(errs, err) }
		_, err := s.List(ctx, viewer, []source.ItemKind{source.KindMovie})
		add(err)
		_, err = s.Detail(ctx, viewer, "101")
		add(err)
		_, err = s.Seasons(ctx, viewer, "200")
		add(err)
		_, err = s.Episodes(ctx, viewer, "200", "210")
		add(err)
		_, err = s.Open(ctx, viewer, "101")
		add(err)
		return errs
	}
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	for _, c := range []struct {
		status int
		want   []error
	}{
		{http.StatusUnauthorized, []error{ErrTokenRejected, source.ErrUnavailable}},
		{http.StatusInternalServerError, []error{source.ErrUnavailable}},
		{http.StatusBadGateway, []error{source.ErrUnavailable}},
		{http.StatusNotFound, []error{source.ErrNotFound}},
	} {
		s, f, _ := newTest(t)
		f.status = c.status
		for i, err := range everything(s) {
			for _, w := range c.want {
				if !errors.Is(err, w) {
					t.Errorf("HTTP %d call %d: %v, want %v", c.status, i, err, w)
				}
			}
			log.Error("source failed", "err", err)
		}
	}
	// A token the server refuses.
	s, _, srv := newTest(t)
	s.c.token = "wrong"
	_, err := s.Detail(ctx, viewer, "101")
	if !errors.Is(err, ErrTokenRejected) || !strings.Contains(err.Error(), "token rejected") {
		t.Errorf("401: %v", err)
	}
	srv.Close()

	// XML (Accept not honored) is a failure, not an empty library.
	xs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		w.Write([]byte(`<MediaContainer size="0"></MediaContainer>`))
	}))
	defer xs.Close()
	x, _ := New(source.Config{HTTP: xs.Client(), Settings: json.RawMessage(`{"url": "` + xs.URL + `", "token": "` + testToken + `"}`)})
	if _, err := x.List(ctx, viewer, []source.ItemKind{source.KindMovie}); !errors.Is(err, source.ErrUnavailable) {
		t.Errorf("XML: %v", err)
	}

	// Unreachable.
	s, _, srv = newTest(t)
	srv.Close()
	for i, err := range everything(s) {
		if !errors.Is(err, source.ErrUnavailable) {
			t.Errorf("down, call %d: %v", i, err)
		}
		log.Error("source failed", "err", err)
	}
	if strings.Contains(logs.String(), testToken) {
		t.Errorf("token in logs: %s", logs.String())
	}
	if !strings.Contains(logs.String(), "plex GET /library") {
		t.Errorf("logs don't name the operation: %s", logs.String())
	}
}

func TestResponseCapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"MediaContainer":{"Directory":[{"title":"`))
		chunk := bytes.Repeat([]byte("x"), 1<<20)
		for i := 0; i < maxBody>>20+2; i++ {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	s, _ := New(source.Config{HTTP: srv.Client(), Settings: json.RawMessage(`{"url": "` + srv.URL + `", "token": "k"}`)})
	if _, err := s.List(context.Background(), viewer, []source.ItemKind{source.KindMovie}); !errors.Is(err, source.ErrUnavailable) {
		t.Errorf("got %v", err)
	}
}

func TestValidPartKey(t *testing.T) {
	for k, want := range map[string]bool{
		"/library/parts/6001/1700000101/file.mkv": true,
		"/library/parts/6001/file.mp4":            true,
		"/library/parts/6001":                     true,
		"/library/parts/x/1/file.mkv":             false,
		"/library/parts/1/../../:/prefs":          false,
		"/library/parts/1//x":                     false,
		"/library/parts/1/f.mkv?X-Plex-Token=a":   false,
		"http://h/library/parts/1/f.mkv":          false,
		"/library/metadata/1":                     false,
	} {
		if validPartKey(k) != want {
			t.Errorf("%s: %v", k, !want)
		}
	}
}

// A trailer extra plays from its file; another kind of clip doesn't.
func TestOpenTrailer(t *testing.T) {
	s, _, srv := newTest(t)
	st, err := s.Open(context.Background(), viewer, "151")
	if err != nil {
		t.Fatal(err)
	}
	if st.URL != srv.URL+"/library/parts/6101/1700000151/file.mp4" || st.Duration != 150*time.Second {
		t.Errorf("stream %+v", st)
	}
	if _, err := s.Open(context.Background(), viewer, "153"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("behind the scenes: %v", err)
	}
	// Detail still refuses a clip: it isn't something the library shows.
	if _, err := s.Detail(context.Background(), viewer, "151"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("detail of a clip: %v", err)
	}
}

func TestRatingImages(t *testing.T) {
	for _, c := range []struct {
		m    metadata
		want source.Ratings
	}{
		{metadata{Rating: 9.2, RatingImage: "rottentomatoes://image.rating.ripe", AudienceRating: 8.6, AudienceRatingImage: "rottentomatoes://image.rating.upright"},
			source.Ratings{RTCritic: 92, RTAudience: 86}},
		{metadata{Rating: 7.8, RatingImage: "imdb://image.rating", AudienceRating: 7.1, AudienceRatingImage: "themoviedb://image.rating"},
			source.Ratings{IMDb: 7.8, TMDb: 7.1}},
		{metadata{AudienceRating: 8.1, AudienceRatingImage: "imdb://image.rating"}, source.Ratings{IMDb: 8.1}},
		// No image: whose score it is isn't known.
		{metadata{Rating: 8.7, AudienceRating: 9.4}, source.Ratings{}},
		{metadata{Rating: 87, RatingImage: "rottentomatoes://image.rating.ripe"}, source.Ratings{}},
	} {
		if got := ratings(c.m); got != c.want {
			t.Errorf("%+v: got %+v, want %+v", c.m, got, c.want)
		}
	}
}

func TestSimilar(t *testing.T) {
	s, f, _ := newTest(t)
	items, err := s.Similar(context.Background(), source.Viewer{}, "101", 10)
	if err != nil {
		t.Fatal(err)
	}
	checkRequests(t, f)
	var got []string
	for _, it := range items {
		got = append(got, string(it.Kind)+":"+it.ID+":"+it.Title)
	}
	if want := []string{"movie:103:Ronin", "series:200:The Wire"}; !slices.Equal(got, want) {
		t.Errorf("similar %v", got)
	}
	if r := f.requests()[0]; r.URL.Path != "/library/metadata/101/similar" || r.URL.Query().Get("count") != "10" {
		t.Errorf("request %s", r.URL)
	}
	if items, _ := s.Similar(context.Background(), source.Viewer{}, "101", 1); len(items) != 1 {
		t.Errorf("limit 1: %v", items)
	}
	if _, err := s.Similar(context.Background(), source.Viewer{}, "../x", 10); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("bad key: %v", err)
	}
	if _, err := s.Similar(context.Background(), source.Viewer{}, "999", 10); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("unknown item: %v", err)
	}
}

func TestImageWidth(t *testing.T) {
	s, _, srv := newTest(t)
	cat, err := s.List(context.Background(), viewer, []source.ItemKind{source.KindMovie})
	if err != nil {
		t.Fatal(err)
	}
	raw := cat.Items[0].Image
	u, _ := url.Parse(s.ImageWidth(raw, 160))
	q := u.Query()
	orig, _ := url.Parse(raw)
	ow, _ := strconv.Atoi(orig.Query().Get("width"))
	oh, _ := strconv.Atoi(orig.Query().Get("height"))
	if q.Get("width") != "160" || q.Get("height") != strconv.Itoa(oh*160/ow) || q.Get("url") != orig.Query().Get("url") || u.Host != orig.Host {
		t.Errorf("160 wide: %s from %s", u, raw)
	}
	if s.ImageHeader(u.String()) == nil {
		t.Error("no token for the scaled image")
	}
	for _, other := range []string{"http://elsewhere.example/photo/:/transcode?url=x&width=400&height=600", srv.URL + "/library/metadata/101/thumb/1"} {
		if got := s.ImageWidth(other, 160); got != other {
			t.Errorf("%s became %s", other, got)
		}
	}
	if got := s.ImageWidth(raw, 4000); got != raw {
		t.Errorf("no wider: %s became %s", raw, got)
	}
}
