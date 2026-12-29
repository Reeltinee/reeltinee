package jellyfin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/source/aiostreams"
)

const (
	testKey   = "0123456789abcdef0123456789abcdef"
	userA     = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	moviesLib = "11111111111111111111111111111111"
	showsLib  = "22222222222222222222222222222222"
	musicLib  = "33333333333333333333333333333333"
	movie1    = "a1000000000000000000000000000001"
	series1   = "b1000000000000000000000000000001"
	season1   = "c1000000000000000000000000000001"
	episode1  = "d1000000000000000000000000000001"
	otherSer  = "b9999999999999999999999999999999"
	// gelato1 is a Gelato item: a remote media source with no runtime.
	gelato1 = "a2000000000000000000000000000002"
	// trailer1 is movie1's local trailer.
	trailer1 = "f1000000000000000000000000000001"
	// person1 and person2 are movie1's director and lead actor.
	person1 = "e1000000000000000000000000000001"
	person2 = "e1000000000000000000000000000002"
	// movie2 is partway played with no play date, as Jellyfin can leave a
	// resume point.
	movie2 = "a3000000000000000000000000000003"
	// standIn1 is a search stand-in Jellyfin marks Remote: it can't be
	// opened.
	standIn1 = "a4000000000000000000000000000004"
	// gelatoStub1 is a Gelato stub (a gelato:// path), a search result
	// Gelato saved into its library: Reeltinee reads AIOStreams itself.
	gelatoStub1 = "a5000000000000000000000000000005"
	// gelatoStub2 is a Gelato stub series in the TV library.
	gelatoStub2 = "a6000000000000000000000000000006"
	// discoverLib is a TV library of streams (fakeJellyfin.discover):
	// strmSeries's episodes are all STRM files, mixedSeries holds one file,
	// and emptySeries has no episode yet.
	discoverLib = "44444444444444444444444444444444"
	strmSeries  = "b4000000000000000000000000000001"
	mixedSeries = "b4000000000000000000000000000002"
	emptySeries = "b4000000000000000000000000000003"
	// boxSet1 is a collection with films; boxSet2 an empty one.
	boxSet1 = "f2000000000000000000000000000001"
	boxSet2 = "f2000000000000000000000000000002"
)

// fakeJellyfin answers the handful of endpoints the adapter uses and
// records every request.
type fakeJellyfin struct {
	t       *testing.T
	nMovies int // movies in the movies library
	// discover adds a TV library of streams (STRM episodes), as the
	// Discover catalog's.
	discover bool
	mu       sync.Mutex
	reqs     []*http.Request
	bodies   []string
	status   int // if set, every request answers this
	favorite map[string]bool
}

func (f *fakeJellyfin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.reqs = append(f.reqs, r)
	f.bodies = append(f.bodies, string(b))
	f.mu.Unlock()

	if f.status != 0 {
		http.Error(w, "nope "+r.URL.String(), f.status)
		return
	}
	if !strings.Contains(r.Header.Get("Authorization"), `Token="`+testKey+`"`) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	q := r.URL.Query()
	if q.Get("userId") == "" && !strings.HasPrefix(r.URL.Path, "/Videos/") {
		// A real server would answer library-wide here: that's the bug.
		f.t.Errorf("%s %s without userId", r.Method, r.URL)
	}
	switch p := r.URL.Path; {
	case p == "/UserViews":
		views := []map[string]any{
			{"Id": moviesLib, "Name": "Movies", "CollectionType": "movies"},
			{"Id": showsLib, "Name": "TV Shows", "CollectionType": "tvshows"},
			{"Id": musicLib, "Name": "Music", "CollectionType": "music"},
		}
		if f.discover {
			views = append(views, map[string]any{"Id": discoverLib, "Name": "Discover Shows", "CollectionType": "tvshows"})
		}
		writeJSON(w, map[string]any{"Items": views})
	case p == "/Items" && q.Has("searchTerm"):
		if q.Get("recursive") != "true" || q.Get("includeItemTypes") != "Movie,Series,Episode" || q.Get("limit") == "" {
			f.t.Errorf("search query %v", q)
		}
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": movie1, "Name": "Heat", "Type": "Movie", "ProductionYear": 1995},
			{"Id": gelato1, "Name": "Heat 2", "Type": "Movie", "ProductionYear": 2027, "LocationType": "FileSystem",
				"ProviderIds": map[string]string{"Imdb": "tt9999999"}, "ImageTags": map[string]string{"Primary": "g"}},
			{"Id": standIn1, "Name": "Heat 4", "Type": "Movie", "LocationType": "Remote"},
			{"Id": gelatoStub1, "Name": "Heat 5", "Type": "Movie", "LocationType": "FileSystem", "Path": "gelato://movie/tt7777777"},
			{"Id": episode1, "Name": "Heat Wave", "Type": "Episode", "SeasonId": season1, "SeriesId": series1},
			{"Id": musicLib, "Name": "Heat (album)", "Type": "MusicAlbum"},
			{"Id": "not-an-id", "Name": "Heat 3", "Type": "Movie"},
		}, "TotalRecordCount": 7})
	case p == "/Items" && q.Get("filters") == "IsResumable":
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": episode1, "Name": "Pilot", "Type": "Episode", "RunTimeTicks": int64(60 * 60 * ticksPerSecond),
				"UserData": map[string]any{"PlaybackPositionTicks": int64(75 * ticksPerSecond), "LastPlayedDate": "2026-11-16T20:01:02.1234567Z"}},
			{"Id": movie1, "Name": "Heat", "Type": "Movie", "RunTimeTicks": int64(170 * 60 * ticksPerSecond),
				"UserData": map[string]any{"PlaybackPositionTicks": int64(90 * ticksPerSecond)}},
			{"Id": gelato1, "Name": "Heat 2", "Type": "Movie", "UserData": map[string]any{"Played": true}},
			{"Id": movie2, "Name": "Ronin", "Type": "Movie", "RunTimeTicks": int64(120 * 60 * ticksPerSecond),
				"UserData": map[string]any{"PlaybackPositionTicks": int64(30 * 60 * ticksPerSecond)}},
		}, "TotalRecordCount": 4})
	case p == "/Items" && q.Get("sortBy") == "DatePlayed" && q.Get("filters") == "":
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": episode1, "Type": "Episode", "SeriesId": series1, "SeasonId": season1,
				"UserData": map[string]any{"Played": true, "LastPlayedDate": "2026-11-16T20:01:02.1234567Z"}},
			{"Id": movie1, "Type": "Movie", "UserData": map[string]any{"PlaybackPositionTicks": int64(90 * ticksPerSecond),
				"LastPlayedDate": "2026-11-15T10:00:00Z"}},
			{"Id": gelato1, "Type": "Movie", "UserData": map[string]any{}}, // never played: sorts last
		}, "TotalRecordCount": 3})
	case p == "/Items/"+movie1+"/Similar":
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": gelato1, "Name": "Heat 2", "Type": "Movie", "ProductionYear": 2027,
				"ProviderIds": map[string]string{"Tmdb": "1"}, "Genres": []string{"Crime"}},
			{"Id": standIn1, "Name": "Heat 4", "Type": "Movie", "LocationType": "Remote"},
			{"Id": gelatoStub1, "Name": "Heat 5", "Type": "Movie", "LocationType": "FileSystem", "Path": "gelato://movie/tt7777777"},
			{"Id": series1, "Name": "The Wire", "Type": "Series"},
			{"Id": movie1, "Name": "Heat", "Type": "Movie"},
			{"Id": episode1, "Name": "The Target", "Type": "Episode"},
			{"Id": musicLib, "Name": "Heat (album)", "Type": "MusicAlbum"},
			{"Id": "not-an-id", "Name": "Heat 3", "Type": "Movie"},
		}, "TotalRecordCount": 6})
	case p == "/Items" && q.Get("includeItemTypes") == "BoxSet":
		if q.Get("recursive") != "true" || q.Get("fields") != "Tags,Overview" || q.Get("enableImageTypes") != "Primary,Backdrop" {
			f.t.Errorf("collections query %v", q)
		}
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": boxSet1, "Name": "Heat Collection", "Type": "BoxSet", "ImageTags": map[string]string{"Primary": "set"},
				"Tags": []string{"4K", "Reeltinee-Stream-Now"}, "Overview": "Michael Mann's crime films."},
			{"Id": boxSet2, "Name": "Empty", "Type": "BoxSet"},
			{"Id": "not-an-id", "Name": "Bad", "Type": "BoxSet"},
		}, "TotalRecordCount": 3})
	case p == "/Items" && q.Get("parentId") == boxSet1:
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": movie1, "Name": "Heat", "Type": "Movie", "ProductionYear": 1995, "ImageTags": map[string]string{"Primary": "p"}},
			{"Id": gelato1, "Name": "Heat 2", "Type": "Movie", "Path": "https://aio.example/heat2.strm"},
			{"Id": gelatoStub1, "Name": "Heat 5", "Type": "Movie", "Path": "gelato://movie/tt7777777", "BackdropImageTags": []string{"stubwide"}},
			{"Id": series1, "Name": "The Wire", "Type": "Series", "BackdropImageTags": []string{"wirewide"}},
			{"Id": episode1, "Name": "The Target", "Type": "Episode"},
		}, "TotalRecordCount": 5})
	case p == "/Items" && q.Get("parentId") == boxSet2:
		writeJSON(w, map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0})
	case p == "/Items" && q.Get("filters") == "IsPlayed":
		if q.Get("includeItemTypes") != "Movie,Series" || q.Get("recursive") != "true" {
			f.t.Errorf("watched query %v", q)
		}
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": movie1, "Type": "Movie"}, {"Id": series1, "Type": "Series"}, {"Id": "../x", "Type": "Movie"},
		}, "TotalRecordCount": 3})
	case p == "/Shows/NextUp":
		if q.Get("enableResumable") != "false" || q.Get("limit") == "" {
			f.t.Errorf("next up query %v", q)
		}
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": episode1, "Name": "The Target", "Type": "Episode", "IndexNumber": 2, "ParentIndexNumber": 1,
				"SeasonId": season1, "SeriesId": series1, "SeriesName": "The Wire", "PremiereDate": "2002-06-09T00:00:00.0000000Z"},
			{"Id": series1, "Name": "The Wire", "Type": "Series"},
			{"Id": "not-an-id", "Name": "Bad", "Type": "Episode"},
		}, "TotalRecordCount": 3})
	case p == "/Items" && q.Get("filters") == "IsFavorite":
		var items []map[string]any
		for id := range f.favorite {
			items = append(items, map[string]any{"Id": id, "Type": "Movie"})
		}
		writeJSON(w, map[string]any{"Items": items, "TotalRecordCount": len(items)})
	case p == "/Items" && q.Get("parentId") == moviesLib:
		if q.Get("includeItemTypes") != "Movie" || q.Get("recursive") != "true" || !strings.Contains(q.Get("fields"), "Path") {
			f.t.Errorf("movies query %v", q)
		}
		start, _ := strconv.Atoi(q.Get("startIndex"))
		limit, _ := strconv.Atoi(q.Get("limit"))
		var items []map[string]any
		for i := start; i < min(start+limit, f.nMovies); i++ {
			items = append(items, map[string]any{
				"Id": fmt.Sprintf("e%031x", i), "Name": fmt.Sprintf("Movie %d", i), "Type": "Movie",
			})
		}
		if start == 0 {
			items[0] = map[string]any{
				"Id": movie1, "Name": "Heat", "Type": "Movie", "ProductionYear": 1995,
				"CommunityRating": 8.3, "CriticRating": 87.0, "OfficialRating": "R", "Genres": []string{"Crime", "Drama"},
				"DateCreated": "2024-03-04T05:06:07.1234567Z",
				"ProviderIds": map[string]string{"Tmdb": "949", "Imdb": "tt0113277", "TmdbCollection": "x"},
				"ImageTags":   map[string]string{"Primary": "tag 1"},
			}
		}
		writeJSON(w, map[string]any{"Items": items, "TotalRecordCount": f.nMovies, "StartIndex": start})
	case p == "/Items" && q.Get("parentId") == discoverLib && q.Get("includeItemTypes") == "Episode":
		if q.Get("excludeLocationTypes") != "Virtual" || !strings.Contains(q.Get("fields"), "Path") || q.Get("recursive") != "true" {
			f.t.Errorf("episodes query %v", q)
		}
		eps := []map[string]any{
			{"Id": "e4000000000000000000000000000001", "Type": "Episode", "SeriesId": strmSeries, "Path": "/discover/shows/A/S01E01.strm"},
			{"Id": "e4000000000000000000000000000002", "Type": "Episode", "SeriesId": strmSeries, "Path": "/discover/shows/A/S01E02.STRM"},
			{"Id": "e4000000000000000000000000000003", "Type": "Episode", "SeriesId": mixedSeries, "Path": "/discover/shows/B/S01E01.strm"},
			{"Id": "e4000000000000000000000000000004", "Type": "Episode", "SeriesId": mixedSeries, "Path": "/discover/shows/B/S01E02.mkv"},
			// A missing episode the server listed anyway: no path, not a file.
			{"Id": "e4000000000000000000000000000005", "Type": "Episode", "SeriesId": strmSeries, "LocationType": "Virtual"},
		}
		if q.Get("limit") == "1" {
			eps = eps[:1]
		}
		writeJSON(w, map[string]any{"Items": eps, "TotalRecordCount": len(eps)})
	case p == "/Items" && q.Get("parentId") == discoverLib:
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": strmSeries, "Name": "Streamed", "Type": "Series", "Path": "/discover/shows/A"},
			{"Id": mixedSeries, "Name": "Mixed", "Type": "Series", "Path": "/discover/shows/B"},
			{"Id": emptySeries, "Name": "Not yet", "Type": "Series", "Path": "/discover/shows/C"},
		}, "TotalRecordCount": 3})
	case p == "/Items" && q.Get("parentId") == showsLib:
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": series1, "Name": "The Wire", "Type": "Series", "ProviderIds": map[string]string{"Tvdb": "79126"}},
			{"Id": gelatoStub2, "Name": "Heat: The Series", "Type": "Series", "Path": "gelato://series/tt6666666"},
		}, "TotalRecordCount": 2})
	case p == "/Items/"+movie1:
		writeJSON(w, map[string]any{
			"Id": movie1, "Name": "Heat", "Type": "Movie", "Overview": "A heist.",
			"OriginalLanguage":  "en,de",
			"RunTimeTicks":      int64(170 * 60 * ticksPerSecond),
			"BackdropImageTags": []string{"bd"},
			"People": []map[string]any{
				{"Id": person1, "Name": "Michael Mann", "Type": "Director", "PrimaryImageTag": "pm"},
				{"Id": person2, "Name": "Al Pacino", "Type": "Actor", "Role": "Vincent Hanna", "PrimaryImageTag": "pa"},
				{"Name": "Robert De Niro", "Type": "Actor", "Role": "Neil McCauley", "PrimaryImageTag": "pr"},
				{"Name": "Someone", "Type": "Producer"},
			},
			"RemoteTrailers":    []map[string]any{{"Url": "https://youtube.example/heat"}},
			"CriticRating":      87,
			"LocalTrailerCount": 1,
			"UserData":          map[string]any{"PlaybackPositionTicks": int64(90 * ticksPerSecond), "Played": false},
		})
	case p == "/Items/"+movie1+"/LocalTrailers":
		writeJSON(w, []map[string]any{
			{"Id": trailer1, "Name": "Heat (trailer)", "Type": "Trailer", "RunTimeTicks": int64(150 * ticksPerSecond)},
			{"Id": "../etc", "Name": "Not an ID"},
		})
	case p == "/Items/"+gelato1+"/PlaybackInfo" && r.Method == http.MethodPost:
		writeJSON(w, map[string]any{"MediaSources": []map[string]any{
			{"Id": "g1", "Protocol": "Http", "IsRemote": true, "Path": "https://aio.example/play/secret/heat2",
				"Container": "strm", "MediaStreams": []any{}},
		}})
	case p == "/Items/"+gelato1:
		writeJSON(w, map[string]any{"Id": gelato1, "Name": "Heat 2", "Type": "Movie",
			"RunTimeTicks": int64(130 * 60 * ticksPerSecond)})
	case p == "/Items/"+episode1:
		writeJSON(w, map[string]any{"Id": episode1, "Name": "The Target", "Type": "Episode", "SeriesId": series1, "SeasonId": season1})
	case p == "/Items/"+series1:
		// ChildCount counts a specials season the season list leaves out.
		writeJSON(w, map[string]any{"Id": series1, "Name": "The Wire", "Type": "Series", "OriginalLanguage": "en", "ChildCount": 2})
	case p == "/Items/"+musicLib:
		writeJSON(w, map[string]any{"Id": musicLib, "Type": "CollectionFolder"})
	case p == "/Shows/"+series1+"/Seasons":
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": season1, "Name": "Season 1", "Type": "Season", "IndexNumber": 1, "SeriesId": series1},
		}})
	case p == "/Shows/"+series1+"/Episodes":
		if q.Get("seasonId") != season1 {
			f.t.Errorf("episodes seasonId %q", q.Get("seasonId"))
		}
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": episode1, "Name": "The Target", "Type": "Episode", "IndexNumber": 1,
				"SeasonId": season1, "SeriesId": series1},
			{"Id": "d9999999999999999999999999999999", "Name": "Elsewhere", "Type": "Episode",
				"IndexNumber": 2, "SeasonId": season1, "SeriesId": otherSer},
		}, "TotalRecordCount": 2})
	case p == "/Items/"+movie1+"/PlaybackInfo" && r.Method == http.MethodPost:
		writeJSON(w, map[string]any{"MediaSources": []map[string]any{
			{"Id": "ms1", "Protocol": "Http", "Path": "https://debrid.example/secret/heat.mkv",
				"Container": "mkv", "RunTimeTicks": int64(170 * 60 * ticksPerSecond)},
			{"Id": "ms2", "Protocol": "File", "Container": "mov,mp4,m4a", "Name": "Heat 1080p", "Size": 4000000000,
				"Bitrate": 8000000, "RunTimeTicks": int64(170 * 60 * ticksPerSecond),
				"MediaStreams": []map[string]any{
					{"Type": "Video", "Codec": "h264", "Profile": "High", "Level": 41, "Height": 800, "Width": 1920,
						"BitDepth": 8, "PixelFormat": "yuv420p", "VideoRange": "SDR", "VideoRangeType": "SDR", "BitRate": 7000000},
					{"Type": "Audio", "Codec": "eac3", "Channels": 6, "SampleRate": 48000, "Language": "eng", "IsDefault": true},
					{"Type": "Audio", "Codec": "aac", "Profile": "LC", "Channels": 2, "Language": "fre"},
					{"Type": "Subtitle", "Codec": "subrip", "Language": "eng", "IsForced": true},
					{"Type": "Subtitle", "Codec": "PGSSUB", "Language": "spa"},
					{"Type": "Subtitle", "Codec": "srt", "Language": "ger", "IsExternal": true},
					{"Type": "EmbeddedImage", "Codec": "mjpeg"},
				}},
			{"Id": "ms3", "Protocol": "File", "Container": "mkv", "MediaStreams": []map[string]any{
				{"Type": "Video", "Codec": "hevc", "Level": 153, "Height": 2160, "Width": 3840, "BitDepth": 10,
					"VideoRange": "HDR", "VideoRangeType": "DOVIWithHDR10"},
			}},
		}})
	case p == "/UserItems/"+movie1+"/UserData" && r.Method == http.MethodPost:
		writeJSON(w, map[string]any{"PlaybackPositionTicks": 0})
	case p == "/UserPlayedItems/"+movie1 && r.Method == http.MethodDelete:
		writeJSON(w, map[string]any{"Played": false})
	case strings.HasPrefix(p, "/UserFavoriteItems/"):
		id := strings.TrimPrefix(p, "/UserFavoriteItems/")
		f.mu.Lock()
		f.favorite[id] = r.Method == http.MethodPost
		if r.Method == http.MethodDelete {
			delete(f.favorite, id)
		}
		f.mu.Unlock()
		writeJSON(w, map[string]any{"IsFavorite": r.Method == http.MethodPost})
	default:
		http.Error(w, "no such item", http.StatusNotFound)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func newTest(t *testing.T) (*Source, *fakeJellyfin, *httptest.Server) {
	t.Helper()
	f := &fakeJellyfin{t: t, nMovies: 3, favorite: map[string]bool{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	settings, _ := json.Marshal(Settings{URL: srv.URL + "/", APIKey: testKey})
	s, err := source.New(Kind, source.Config{ID: "jf1", Settings: settings, HTTP: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	// As in a typical setup: beside an AIOStreams source, so Gelato's stubs
	// are left out (TestGelatoStubsOnlyBesideAIOStreams has both cases).
	s.(source.PeerAware).SetPeerKinds([]string{Kind, aiostreamsKind})
	return s.(*Source), f, srv
}

var viewer = source.Viewer{UserID: "u1", Account: userA}

func (f *fakeJellyfin) checkScoped(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) == 0 {
		t.Fatal("no requests")
	}
	for _, r := range f.reqs {
		if got := r.URL.Query().Get("userId"); got != userA {
			t.Errorf("%s %s: userId %q", r.Method, r.URL.Path, got)
		}
		if strings.Contains(r.URL.String(), testKey) {
			t.Errorf("key in URL %s", r.URL)
		}
		a := r.Header.Get("Authorization")
		for _, want := range []string{`MediaBrowser Client="Reeltinee"`, `Device="Reeltinee Server"`, `DeviceId="klieg-`, `Version="`} {
			if !strings.Contains(a, want) {
				t.Errorf("Authorization %q lacks %s", a, want)
			}
		}
	}
}

func TestRegisteredAndDeclares(t *testing.T) {
	s, _, _ := newTest(t)
	if s.Kind() != "jellyfin" || s.ID() != "jf1" || s.Identity() != source.PerUser {
		t.Error("identity")
	}
	for _, c := range []source.Capability{source.Movies, source.Series, source.Play, source.Progress, source.Favorites} {
		if !source.Has(s, c) {
			t.Errorf("missing %s", c)
		}
	}
	if source.Has(s, source.Live) {
		t.Error("declares live")
	}
}

func TestSettings(t *testing.T) {
	bad := []string{
		``, `{}`, `{"url": "http://jf:8096"}`, `{"api_key": "k"}`,
		`{"url": "ftp://jf", "api_key": "k"}`,
		`{"url": "jf:8096", "api_key": "k"}`,
		`{"url": "http://u:p@jf", "api_key": "k"}`,
		`{"url": "http://jf/?a=b", "api_key": "k"}`,
		`{"url": "http://jf", "api_key": "k\" x"}`,
		`{"url": "http://jf", "api_key": "k", "extra": 1}`,
	}
	for _, b := range bad {
		if _, err := New(source.Config{Settings: json.RawMessage(b)}); err == nil {
			t.Errorf("%s accepted", b)
		}
	}
	// The decoder must not quote the key back.
	_, err := New(source.Config{Settings: json.RawMessage(`{"url": "http://jf", "api_key": "` + testKey + `", "x": 1}`)})
	if err == nil || strings.Contains(err.Error(), testKey) {
		t.Errorf("error %v", err)
	}
	s, err := New(source.Config{ID: "a", Settings: json.RawMessage(`{"url": " http://jellyfin.lan:8096/ ", "api_key": "k"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if s.c.base != "http://jellyfin.lan:8096" {
		t.Errorf("base %q", s.c.base)
	}
	s2, _ := New(source.Config{ID: "a", Settings: json.RawMessage(`{"url": "http://other", "api_key": "k"}`)})
	s3, _ := New(source.Config{ID: "b", Settings: json.RawMessage(`{"url": "http://other", "api_key": "k"}`)})
	if s.c.deviceID != s2.c.deviceID || s.c.deviceID == s3.c.deviceID {
		t.Error("device ID not stable per source")
	}
}

func TestNoAccountMakesNoRequest(t *testing.T) {
	s, f, _ := newTest(t)
	ctx := context.Background()
	for _, v := range []source.Viewer{{UserID: "u1"}, {UserID: "u1", Account: "../Users"}} {
		calls := map[string]error{}
		_, calls["List"] = s.List(ctx, v, []source.ItemKind{source.KindMovie})
		_, calls["Detail"] = s.Detail(ctx, v, movie1)
		_, calls["Seasons"] = s.Seasons(ctx, v, series1)
		_, calls["Episodes"] = s.Episodes(ctx, v, series1, season1)
		_, calls["Open"] = s.Open(ctx, v, movie1)
		_, calls["Progress"] = s.Progress(ctx, v, movie1)
		calls["ReportProgress"] = s.ReportProgress(ctx, v, movie1, source.Position{At: time.Second})
		calls["MarkUnplayed"] = s.MarkUnplayed(ctx, v, movie1)
		_, calls["Favorites"] = s.Favorites(ctx, v)
		calls["SetFavorite"] = s.SetFavorite(ctx, v, movie1, true)
		for name, err := range calls {
			if !errors.Is(err, source.ErrNoAccount) {
				t.Errorf("%s with account %q: %v", name, v.Account, err)
			}
		}
	}
	if len(f.reqs) != 0 {
		t.Errorf("%d requests made without an account", len(f.reqs))
	}
}

func TestInvalidIDsRejected(t *testing.T) {
	s, f, _ := newTest(t)
	ctx := context.Background()
	for _, id := range []string{
		"", "../../System/Info", movie1 + "/../x", "a1000000-0000-0000-0000-00000000000g",
		"a100000000000000000000000000000", "a1000000_0000_0000_0000_000000000001", movie1 + "?x=1",
	} {
		calls := map[string]error{}
		_, calls["Detail"] = s.Detail(ctx, viewer, id)
		_, calls["Seasons"] = s.Seasons(ctx, viewer, id)
		_, calls["Episodes"] = s.Episodes(ctx, viewer, id, "")
		_, calls["Episodes season"] = s.Episodes(ctx, viewer, series1, id+"x")
		_, calls["Open"] = s.Open(ctx, viewer, id)
		_, calls["Progress"] = s.Progress(ctx, viewer, id)
		calls["ReportProgress"] = s.ReportProgress(ctx, viewer, id, source.Position{})
		calls["MarkUnplayed"] = s.MarkUnplayed(ctx, viewer, id)
		calls["SetFavorite"] = s.SetFavorite(ctx, viewer, id, true)
		for name, err := range calls {
			if !errors.Is(err, source.ErrNotFound) {
				t.Errorf("%s(%q): %v", name, id, err)
			}
		}
	}
	if len(f.reqs) != 0 {
		t.Errorf("%d requests made for invalid IDs", len(f.reqs))
	}
	// A dashed GUID is accepted and sent in Jellyfin's own form.
	dashed := "a1000000-0000-0000-0000-000000000001"
	if _, err := s.Detail(ctx, viewer, dashed); err != nil {
		t.Fatal(err)
	}
	if p := f.reqs[0].URL.Path; p != "/Items/"+movie1 {
		t.Errorf("path %s", p)
	}
}

func TestListPagingAndMapping(t *testing.T) {
	s, f, _ := newTest(t)
	f.nMovies = 2*pageSize + 7
	cat, err := s.List(context.Background(), viewer, []source.ItemKind{source.KindMovie, source.KindSeries})
	if err != nil {
		t.Fatal(err)
	}
	f.checkScoped(t)
	if len(cat.Categories) != 2 ||
		cat.Categories[0] != (source.Category{ID: moviesLib, Kind: source.KindMovie, Name: "Movies"}) ||
		cat.Categories[1] != (source.Category{ID: showsLib, Kind: source.KindSeries, Name: "TV Shows"}) {
		t.Errorf("categories %+v", cat.Categories)
	}
	if len(cat.Items) != f.nMovies+1 {
		t.Fatalf("%d items, want %d", len(cat.Items), f.nMovies+1)
	}
	var pages []string
	for _, r := range f.reqs {
		if r.URL.Query().Get("parentId") == moviesLib {
			q := r.URL.Query()
			pages = append(pages, q.Get("startIndex")+"/"+q.Get("limit"))
			if q.Get("fields") != "ProviderIds,DateCreated,Genres,OfficialRating,Path" {
				t.Errorf("fields %q", q.Get("fields"))
			}
		}
	}
	if strings.Join(pages, " ") != "0/500 500/500 1000/500" {
		t.Errorf("pages %v", pages)
	}

	heat := cat.Items[0]
	want := source.Item{
		ID: movie1, Kind: source.KindMovie, Title: "Heat", Year: 1995, Category: moviesLib,
		Image:       s.c.base + "/Items/" + movie1 + "/Images/Primary?tag=tag+1&maxHeight=600&quality=80",
		Rating:      8.3,
		Ratings:     source.Ratings{RTCritic: 87},
		Genres:      []string{"Crime", "Drama"},
		Added:       time.Date(2024, 3, 4, 5, 6, 7, 123456700, time.UTC),
		ProviderIDs: source.ProviderIDs{"tmdb": "949", "imdb": "tt0113277"},

		ContentRating: "R",
	}
	if fmt.Sprintf("%+v", heat) != fmt.Sprintf("%+v", want) {
		t.Errorf("got  %+v\nwant %+v", heat, want)
	}
	if strings.Contains(heat.Image, testKey) {
		t.Error("key in image URL")
	}
	wire := cat.Items[len(cat.Items)-1]
	if wire.Kind != source.KindSeries || wire.Category != showsLib || wire.ProviderIDs["tvdb"] != "79126" {
		t.Errorf("series %+v", wire)
	}

	// Only the wanted kinds are fetched.
	f.reqs = nil
	cat, err = s.List(context.Background(), viewer, []source.ItemKind{source.KindSeries})
	// One request for the series, one for a first episode (a file).
	if err != nil || len(cat.Categories) != 1 || len(f.reqs) != 3 {
		t.Errorf("series only: %v %+v, %d requests", err, cat.Categories, len(f.reqs))
	}
}

// A series streams when every episode is a STRM file; in a library of
// streams, one with no episode yet is left out. A library of files is read
// no further than its first episode.
func TestListStreamedSeries(t *testing.T) {
	s, f, _ := newTest(t)
	f.discover = true
	cat, err := s.List(context.Background(), viewer, []source.ItemKind{source.KindSeries})
	if err != nil {
		t.Fatal(err)
	}
	f.checkScoped(t)
	got := map[string]bool{}
	for _, it := range cat.Items {
		got[it.ID] = it.Remote
	}
	want := map[string]bool{series1: false, strmSeries: true, mixedSeries: false}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("remote %v, want %v", got, want)
	}
	var full int
	for _, r := range f.reqs {
		q := r.URL.Query()
		if q.Get("includeItemTypes") == "Episode" && q.Get("limit") != "1" {
			full++
			if q.Get("parentId") != discoverLib {
				t.Errorf("listed every episode of %s", q.Get("parentId"))
			}
		}
	}
	if full != 1 {
		t.Errorf("%d full episode listings, want 1", full)
	}
}

func TestDetail(t *testing.T) {
	s, f, _ := newTest(t)
	ctx := context.Background()
	d, err := s.Detail(ctx, viewer, movie1)
	if err != nil {
		t.Fatal(err)
	}
	f.checkScoped(t)
	if d.Title != "Heat" || d.Overview != "A heist." || d.Runtime != 170*time.Minute ||
		strings.Join(d.Directors, ",") != "Michael Mann" ||
		strings.Join(d.Cast, ",") != "Al Pacino,Robert De Niro" ||
		d.Backdrop != s.c.base+"/Items/"+movie1+"/Images/Backdrop?tag=bd&maxWidth=1920&quality=80" ||
		d.Trailer != "https://youtube.example/heat" ||
		d.Resume != 90*time.Second || d.Played || d.OriginalLanguage != "en" ||
		d.Ratings != (source.Ratings{RTCritic: 87}) {
		t.Errorf("%+v", d)
	}
	wantPeople := []source.Person{
		{Name: "Michael Mann", Kind: "director",
			Image: s.c.base + "/Items/" + person1 + "/Images/Primary?tag=pm&maxHeight=300&quality=80"},
		{Name: "Al Pacino", Role: "Vincent Hanna", Kind: "actor",
			Image: s.c.base + "/Items/" + person2 + "/Images/Primary?tag=pa&maxHeight=300&quality=80"},
		// A person the server gives no valid ID for keeps no photo.
		{Name: "Robert De Niro", Role: "Neil McCauley", Kind: "actor"},
	}
	if !slices.Equal(d.People, wantPeople) {
		t.Errorf("people %+v, want %+v", d.People, wantPeople)
	}
	// Local trailers are listed, with IDs the server can't have dropped.
	if len(d.LocalTrailers) != 1 || d.LocalTrailers[0] != (source.Trailer{ID: trailer1, Title: "Heat (trailer)", Duration: 150 * time.Second}) {
		t.Errorf("local trailers %+v", d.LocalTrailers)
	}
	// An item without local trailers isn't asked for them.
	f.mu.Lock()
	f.reqs = nil
	f.mu.Unlock()
	if _, err := s.Detail(ctx, viewer, gelato1); err != nil {
		t.Fatal(err)
	}
	for _, r := range f.reqs {
		if strings.HasSuffix(r.URL.Path, "/LocalTrailers") {
			t.Errorf("asked for local trailers: %s", r.URL.Path)
		}
	}
	// An episode's original language is its series'.
	if d, err := s.Detail(ctx, viewer, episode1); err != nil || d.OriginalLanguage != "en" {
		t.Errorf("episode: %+v, %v", d, err)
	}
	for _, id := range []string{"f0000000000000000000000000000000", musicLib} {
		if _, err := s.Detail(ctx, viewer, id); !errors.Is(err, source.ErrNotFound) {
			t.Errorf("%s: %v", id, err)
		}
	}
}

func TestSeasonsAndEpisodes(t *testing.T) {
	s, f, _ := newTest(t)
	ctx := context.Background()
	seasons, err := s.Seasons(ctx, viewer, series1)
	if err != nil {
		t.Fatal(err)
	}
	if len(seasons) != 1 || seasons[0].ID != season1 || seasons[0].Kind != source.KindSeason ||
		seasons[0].Number != 1 || seasons[0].ParentID != series1 {
		t.Errorf("seasons %+v", seasons)
	}
	eps, err := s.Episodes(ctx, viewer, series1, season1)
	if err != nil {
		t.Fatal(err)
	}
	// The episode of another series is dropped.
	if len(eps) != 1 || eps[0].ID != episode1 || eps[0].Kind != source.KindEpisode ||
		eps[0].Number != 1 || eps[0].ParentID != season1 || eps[0].Title != "The Target" {
		t.Errorf("episodes %+v", eps)
	}
	f.checkScoped(t)
	if _, err := s.Seasons(ctx, viewer, otherSer); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("unknown series: %v", err)
	}
}

func TestOpen(t *testing.T) {
	s, f, _ := newTest(t)
	st, err := s.Open(context.Background(), viewer, movie1)
	if err != nil {
		t.Fatal(err)
	}
	f.checkScoped(t)
	r := f.reqs[0]
	if r.Method != http.MethodPost || !strings.Contains(f.bodies[0], `"UserId":"`+userA+`"`) {
		t.Errorf("%s %s", r.Method, f.bodies[0])
	}
	// The Http (Gelato) source still plays through Jellyfin.
	if st.URL != s.c.base+"/Videos/"+movie1+"/stream?mediaSourceId=ms1&static=true" {
		t.Errorf("URL %s", st.URL)
	}
	if strings.Contains(st.URL, "debrid") || strings.Contains(st.URL, testKey) {
		t.Errorf("URL leaks: %s", st.URL)
	}
	if st.Header.Get("Authorization") != s.c.authorization() || !strings.Contains(st.Header.Get("Authorization"), testKey) {
		t.Errorf("header %v", st.Header)
	}
	// It is marked remote: the probe, not the plugin, says what it is.
	if st.Container != "" || st.Duration != 170*time.Minute || st.DirectOK || st.Live || !st.Remote {
		t.Errorf("%+v", st)
	}
	if err := source.CheckURL(context.Background(), st.URL, source.URLPolicy{AllowHosts: []string{"127.0.0.1"}}); err != nil {
		t.Error(err)
	}
	if _, err := s.Open(context.Background(), viewer, "f0000000000000000000000000000000"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("unknown item: %v", err)
	}
}

// Versions lists every media source with the streams Jellyfin read;
// OpenVersion plays the one asked for.
func TestVersions(t *testing.T) {
	s, f, _ := newTest(t)
	vs, err := s.Versions(context.Background(), viewer, movie1)
	if err != nil {
		t.Fatal(err)
	}
	f.checkScoped(t)
	if len(vs) != 3 {
		t.Fatalf("%+v", vs)
	}
	if v := vs[0]; v.ID != "ms1" || !v.Remote || v.Video != nil || v.Container != "mkv" || v.Duration != 170*time.Minute {
		t.Errorf("ms1 %+v", v)
	}
	v := vs[1]
	if v.ID != "ms2" || v.Remote || v.Name != "Heat 1080p" || v.Container != "mov" || v.Size != 4000000000 || v.Bitrate != 8000000 {
		t.Errorf("ms2 %+v", v)
	}
	if vv := v.Video; vv == nil || vv.Codec != "h264" || vv.Level != 41 || vv.Height != 800 || vv.PixFmt != "yuv420p" ||
		vv.HDR != "" || vv.Bitrate != 7000000 {
		t.Errorf("ms2 video %+v", vv)
	}
	if len(v.Audio) != 2 || v.Audio[0].Codec != "eac3" || !v.Audio[0].Default || v.Audio[1].Language != "fre" {
		t.Errorf("ms2 audio %+v", v.Audio)
	}
	// The external file isn't in the stream.
	if len(v.Subtitles) != 2 || !v.Subtitles[0].Forced || v.Subtitles[1].Codec != "pgssub" {
		t.Errorf("ms2 subtitles %+v", v.Subtitles)
	}
	if vv := vs[2].Video; vv == nil || vv.Level != 51 || vv.HDR != "hdr10" || !vv.DolbyVision {
		t.Errorf("ms3 video %+v", vv)
	}

	st, err := s.OpenVersion(context.Background(), viewer, movie1, "ms2")
	if err != nil {
		t.Fatal(err)
	}
	if st.URL != s.c.base+"/Videos/"+movie1+"/stream?mediaSourceId=ms2&static=true" || st.Remote ||
		st.Container != "mov" || st.Duration != 170*time.Minute {
		t.Errorf("%+v", st)
	}
	if _, err := s.OpenVersion(context.Background(), viewer, movie1, "ms9"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("unknown version: %v", err)
	}
	var _ source.Versioner = s
}

func TestVideoRange(t *testing.T) {
	for _, c := range []struct {
		st  mediaStream
		hdr string
		dv  bool
	}{
		{mediaStream{VideoRangeType: "SDR"}, "", false},
		{mediaStream{VideoRangeType: "HDR10Plus"}, "hdr10", false},
		{mediaStream{VideoRangeType: "HLG"}, "hlg", false},
		{mediaStream{VideoRangeType: "DOVI"}, "dovi", true},
		{mediaStream{VideoRangeType: "DOVIWithHLG"}, "hlg", true},
		{mediaStream{VideoRangeType: "DOVIWithSDR"}, "", true},
		{mediaStream{ColorTransfer: "smpte2084"}, "hdr10", false},
		{mediaStream{ColorTransfer: "arib-std-b67"}, "hlg", false},
		{mediaStream{ExtendedVideoType: "DolbyVision"}, "dovi", true},
		{mediaStream{VideoRange: "HDR"}, "hdr10", false},
		{mediaStream{}, "", false},
	} {
		v := c.st.video()
		if v.HDR != c.hdr || v.DolbyVision != c.dv {
			t.Errorf("%+v: %q %v", c.st, v.HDR, v.DolbyVision)
		}
	}
}

// A Gelato item: IsRemote, a remote Path, no runtime and no streams. It
// plays from Jellyfin's own stream endpoint, marked Remote, with the
// item's runtime.
func TestOpenRemote(t *testing.T) {
	s, f, _ := newTest(t)
	st, err := s.Open(context.Background(), viewer, gelato1)
	if err != nil {
		t.Fatal(err)
	}
	f.checkScoped(t)
	if st.URL != s.c.base+"/Videos/"+gelato1+"/stream?mediaSourceId=g1&static=true" {
		t.Errorf("URL %s", st.URL)
	}
	if !st.Remote || st.DirectOK || st.Container != "" || st.Duration != 130*time.Minute {
		t.Errorf("%+v", st)
	}
	if strings.Contains(st.URL, "aio.example") || st.Header.Get("Authorization") != s.c.authorization() {
		t.Errorf("stream %+v", st)
	}
}

func TestMediaSourceRemote(t *testing.T) {
	for _, c := range []struct {
		ms   mediaSource
		want bool
	}{
		{mediaSource{Protocol: "File"}, false},
		{mediaSource{}, false},
		{mediaSource{Protocol: "file"}, false},
		{mediaSource{Protocol: "Http"}, true},
		{mediaSource{Protocol: "Rtsp"}, true},
		{mediaSource{Protocol: "File", IsRemote: true}, true},
	} {
		if got := c.ms.remote(); got != c.want {
			t.Errorf("%+v: %v", c.ms, got)
		}
	}
}

// Search runs Jellyfin's own search as the viewer, keeping films, series
// and episodes with valid IDs.
func TestSearch(t *testing.T) {
	s, f, _ := newTest(t)
	items, err := s.Search(context.Background(), viewer, " heat ", 10)
	if err != nil {
		t.Fatal(err)
	}
	f.checkScoped(t)
	if q := f.reqs[0].URL.Query(); f.reqs[0].URL.Path != "/Items" || q.Get("searchTerm") != "heat" {
		t.Errorf("request %s", f.reqs[0].URL)
	}
	var got []string
	for _, it := range items {
		got = append(got, string(it.Kind)+":"+it.ID+":"+it.Title)
	}
	// Not the Remote stand-in (Heat 4), which can't be opened; the Gelato
	// item a library holds stays.
	want := []string{"movie:" + movie1 + ":Heat", "movie:" + gelato1 + ":Heat 2", "episode:" + episode1 + ":Heat Wave"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %v", got)
	}
	if items[1].ProviderIDs["imdb"] != "tt9999999" || !strings.Contains(items[1].Image, "/Items/"+gelato1+"/Images/Primary") ||
		items[2].ParentID != season1 {
		t.Errorf("mapping %+v", items)
	}
	if items, err := s.Search(context.Background(), viewer, "heat", 1); err != nil || len(items) != 1 {
		t.Errorf("limit 1: %v %v", items, err)
	}
	if _, err := s.Search(context.Background(), source.Viewer{UserID: "u1"}, "heat", 10); !errors.Is(err, source.ErrNoAccount) {
		t.Errorf("no account: %v", err)
	}
}

func TestReportProgress(t *testing.T) {
	s, f, _ := newTest(t)
	ctx := context.Background()
	pinLastPlayed(t)
	cases := []struct {
		p    source.Position
		body string
	}{
		{source.Position{At: time.Second, WatchedAt: time.Unix(1, 0)}, `{"PlaybackPositionTicks":10000000,"LastPlayedDate":"1970-01-01T00:00:01Z"}`},
		{source.Position{At: 90 * time.Second, Duration: 100 * time.Minute}, `{"PlaybackPositionTicks":900000000,"LastPlayedDate":"2026-11-29T04:00:00Z"}`},
		{source.Position{At: 94 * time.Minute, Duration: 100 * time.Minute}, `{"PlaybackPositionTicks":56400000000,"LastPlayedDate":"2026-11-29T04:00:00Z"}`},
		{source.Position{At: 95 * time.Minute, Duration: 100 * time.Minute}, `{"PlaybackPositionTicks":0,"Played":true,"LastPlayedDate":"2026-11-29T04:00:00Z"}`},
		{source.Position{At: 99 * time.Minute, Duration: 100 * time.Minute}, `{"PlaybackPositionTicks":0,"Played":true,"LastPlayedDate":"2026-11-29T04:00:00Z"}`},
		{source.Position{At: 5 * time.Second}, `{"PlaybackPositionTicks":50000000,"LastPlayedDate":"2026-11-29T04:00:00Z"}`}, // unknown duration
		{source.Position{At: -time.Second}, `{"PlaybackPositionTicks":0,"LastPlayedDate":"2026-11-29T04:00:00Z"}`},
		{source.Position{Played: true}, `{"PlaybackPositionTicks":0,"Played":true,"LastPlayedDate":"2026-11-29T04:00:00Z"}`},
		// A paused player's write leaves when the item was last played
		// as it is.
		{source.Position{At: 90 * time.Second, Duration: 100 * time.Minute, Idle: true}, `{"PlaybackPositionTicks":900000000}`},
	}
	for _, c := range cases {
		f.reqs, f.bodies = nil, nil
		if err := s.ReportProgress(ctx, viewer, movie1, c.p); err != nil {
			t.Fatal(err)
		}
		r := f.reqs[0]
		if r.Method != http.MethodPost || r.URL.Path != "/UserItems/"+movie1+"/UserData" ||
			r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		if f.bodies[0] != c.body {
			t.Errorf("%+v: body %s, want %s", c.p, f.bodies[0], c.body)
		}
		f.checkScoped(t)
	}
	p, err := s.Progress(ctx, viewer, movie1)
	if err != nil || p != (source.Position{At: 90 * time.Second, Duration: 170 * time.Minute}) {
		t.Errorf("progress %+v %v", p, err)
	}
}

func TestMarkUnplayed(t *testing.T) {
	s, f, _ := newTest(t)
	ctx := context.Background()
	if err := s.MarkUnplayed(ctx, viewer, movie1); err != nil {
		t.Fatal(err)
	}
	r := f.reqs[0]
	if r.Method != http.MethodDelete || r.URL.Path != "/UserPlayedItems/"+movie1 {
		t.Errorf("%s %s", r.Method, r.URL.Path)
	}
	f.checkScoped(t)
	var _ source.Unplayer = s
}

func TestFavorites(t *testing.T) {
	s, f, _ := newTest(t)
	ctx := context.Background()
	if err := s.SetFavorite(ctx, viewer, movie1, true); err != nil {
		t.Fatal(err)
	}
	if r := f.reqs[0]; r.Method != http.MethodPost || r.URL.Path != "/UserFavoriteItems/"+movie1 {
		t.Errorf("%s %s", r.Method, r.URL.Path)
	}
	favs, err := s.Favorites(ctx, viewer)
	if err != nil || len(favs) != 1 || favs[0] != movie1 {
		t.Errorf("favorites %v %v", favs, err)
	}
	q := f.reqs[1].URL.Query()
	if q.Get("filters") != "IsFavorite" || q.Get("recursive") != "true" || q.Get("includeItemTypes") != "Movie,Series" {
		t.Errorf("favorites query %v", q)
	}
	if err := s.SetFavorite(ctx, viewer, movie1, false); err != nil {
		t.Fatal(err)
	}
	if r := f.reqs[2]; r.Method != http.MethodDelete {
		t.Errorf("unset with %s", r.Method)
	}
	if favs, _ := s.Favorites(ctx, viewer); len(favs) != 0 {
		t.Errorf("still favorite: %v", favs)
	}
	f.checkScoped(t)
}

func TestResuming(t *testing.T) {
	s, f, _ := newTest(t)
	ctx := context.Background()
	rs, err := s.Resuming(ctx, viewer, 5)
	if err != nil {
		t.Fatal(err)
	}
	want := []source.Resume{
		{ItemID: episode1, Position: source.Position{At: 75 * time.Second, Duration: time.Hour},
			LastPlayed: time.Date(2026, 11, 16, 20, 1, 2, 123456700, time.UTC)},
		{ItemID: movie1, Position: source.Position{At: 90 * time.Second, Duration: 170 * time.Minute}},
		{ItemID: movie2, Position: source.Position{At: 30 * time.Minute, Duration: 2 * time.Hour}},
	}
	if len(rs) != len(want) {
		t.Fatalf("resuming %+v", rs)
	}
	for i := range want {
		if rs[i].ItemID != want[i].ItemID || rs[i].Position != want[i].Position || !rs[i].LastPlayed.Equal(want[i].LastPlayed) {
			t.Errorf("resuming[%d] = %+v, want %+v", i, rs[i], want[i])
		}
	}
	q := f.reqs[0].URL.Query()
	if q.Get("recursive") != "true" || q.Get("includeItemTypes") != "Movie,Episode" ||
		q.Get("sortBy") != "DatePlayed" || q.Get("sortOrder") != "Descending" || q.Get("limit") != "5" {
		t.Errorf("resume query %v", q)
	}
	if rs, _ := s.Resuming(ctx, viewer, 1); len(rs) != 1 || rs[0].ItemID != episode1 {
		t.Errorf("limit 1: %+v", rs)
	}
	f.checkScoped(t)
}

func TestErrorsAndKeyNeverLeaks(t *testing.T) {
	ctx := context.Background()
	everything := func(s *Source) []error {
		var errs []error
		add := func(err error) { errs = append(errs, err) }
		_, err := s.List(ctx, viewer, []source.ItemKind{source.KindMovie})
		add(err)
		_, err = s.Detail(ctx, viewer, movie1)
		add(err)
		_, err = s.Seasons(ctx, viewer, series1)
		add(err)
		_, err = s.Episodes(ctx, viewer, series1, season1)
		add(err)
		_, err = s.Open(ctx, viewer, movie1)
		add(err)
		_, err = s.Progress(ctx, viewer, movie1)
		add(err)
		add(s.ReportProgress(ctx, viewer, movie1, source.Position{}))
		_, err = s.Favorites(ctx, viewer)
		add(err)
		add(s.SetFavorite(ctx, viewer, movie1, true))
		_, err = s.Resuming(ctx, viewer, 5)
		add(err)
		return errs
	}
	for _, c := range []struct {
		status int
		want   []error
	}{
		{http.StatusUnauthorized, []error{ErrKeyRejected, source.ErrUnavailable}},
		{http.StatusInternalServerError, []error{source.ErrUnavailable}},
		{http.StatusBadGateway, []error{source.ErrUnavailable}},
	} {
		s, f, _ := newTest(t)
		f.status = c.status
		for i, err := range everything(s) {
			for _, w := range c.want {
				if !errors.Is(err, w) {
					t.Errorf("HTTP %d call %d: %v, want %v", c.status, i, err, w)
				}
			}
			if err != nil && strings.Contains(err.Error(), testKey) {
				t.Errorf("key in error %q", err)
			}
		}
		if c.status == http.StatusUnauthorized {
			_, err := s.Detail(ctx, viewer, movie1)
			if !strings.Contains(err.Error(), "api key rejected") {
				t.Errorf("401 error %q", err)
			}
		}
	}

	// Unreachable.
	s, _, srv := newTest(t)
	srv.Close()
	for i, err := range everything(s) {
		if !errors.Is(err, source.ErrUnavailable) || strings.Contains(err.Error(), testKey) {
			t.Errorf("down, call %d: %v", i, err)
		}
	}
}

func TestResponseCapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Name":"`))
		chunk := strings.Repeat("x", 1<<20)
		for i := 0; i < maxBody>>20+2; i++ {
			w.Write([]byte(chunk))
		}
		w.Write([]byte(`"}`))
	}))
	defer srv.Close()
	settings, _ := json.Marshal(Settings{URL: srv.URL, APIKey: testKey})
	s, err := New(source.Config{ID: "x", Settings: settings, HTTP: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Detail(context.Background(), viewer, movie1); !errors.Is(err, source.ErrUnavailable) {
		t.Errorf("oversized response: %v", err)
	}
}

func TestNormID(t *testing.T) {
	for in, want := range map[string]string{
		movie1:                                 movie1,
		"A1000000000000000000000000000001":     movie1,
		"a1000000-0000-0000-0000-000000000001": movie1,
	} {
		if got, ok := normID(in); !ok || got != want {
			t.Errorf("%s: %s %v", in, got, ok)
		}
	}
	for _, in := range []string{"a10000000000-0000-0000-0000-00000001", "a1000000-0000-0000-0000-00000000000"} {
		if _, ok := normID(in); ok {
			t.Errorf("%s accepted", in)
		}
	}
}

func TestRecentlyPlayed(t *testing.T) {
	s, f, _ := newTest(t)
	ps, err := s.RecentlyPlayed(context.Background(), viewer, 5)
	if err != nil {
		t.Fatal(err)
	}
	// The history's two by date, then the resume item with no play date
	// (movie2); episode1 and movie1, in both lists, count once.
	if len(ps) != 3 || ps[0].ItemID != episode1 || ps[0].SeriesID != series1 ||
		!ps[0].LastPlayed.Equal(time.Date(2026, 11, 16, 20, 1, 2, 123456700, time.UTC)) ||
		ps[1].ItemID != movie1 || ps[1].SeriesID != "" ||
		!ps[1].LastPlayed.Equal(time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)) ||
		ps[2].ItemID != movie2 || !ps[2].LastPlayed.IsZero() {
		t.Errorf("played %+v", ps)
	}
	if len(f.reqs) != 2 {
		t.Fatalf("%d requests", len(f.reqs))
	}
	q := f.reqs[0].URL.Query()
	if q.Get("recursive") != "true" || q.Get("includeItemTypes") != "Movie,Episode" || q.Get("filters") != "" ||
		q.Get("sortOrder") != "Descending" || q.Get("limit") != "5" || q.Get("enableUserData") != "true" {
		t.Errorf("query %v", q)
	}
	if q := f.reqs[1].URL.Query(); q.Get("filters") != "IsResumable" || q.Get("limit") != "5" || q.Get("enableUserData") != "true" {
		t.Errorf("resume query %v", q)
	}
	if ps, _ := s.RecentlyPlayed(context.Background(), viewer, 1); len(ps) != 1 || ps[0].ItemID != episode1 {
		t.Errorf("limit 1: %+v", ps)
	}
	f.checkScoped(t)
}

func TestSimilar(t *testing.T) {
	s, f, _ := newTest(t)
	items, err := s.Similar(context.Background(), viewer, movie1, 10)
	if err != nil {
		t.Fatal(err)
	}
	f.checkScoped(t)
	var got []string
	for _, it := range items {
		got = append(got, string(it.Kind)+":"+it.ID)
	}
	// Not the film itself, a Remote stand-in, an episode, an album or an
	// ID that isn't one.
	if want := []string{"movie:" + gelato1, "series:" + series1}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("similar %v", got)
	}
	if items[0].ProviderIDs["tmdb"] != "1" || len(items[0].Genres) != 1 {
		t.Errorf("mapping %+v", items[0])
	}
	if r := f.reqs[0]; r.URL.Path != "/Items/"+movie1+"/Similar" || r.URL.Query().Get("limit") != "10" {
		t.Errorf("request %s", r.URL)
	}
	if items, _ := s.Similar(context.Background(), viewer, movie1, 1); len(items) != 1 {
		t.Errorf("limit 1: %+v", items)
	}
	if _, err := s.Similar(context.Background(), viewer, series1, 10); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("unknown item: %v", err)
	}
	if _, err := s.Similar(context.Background(), viewer, "../x", 10); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("bad id: %v", err)
	}
	if _, err := s.Similar(context.Background(), source.Viewer{UserID: "u1"}, movie1, 10); !errors.Is(err, source.ErrNoAccount) {
		t.Errorf("no account: %v", err)
	}
}

// Only an item the server marks Remote is a stand-in; a .strm or URL
// path is a library item that opens.
func TestStandIn(t *testing.T) {
	for _, tc := range []struct {
		d    itemDTO
		want bool
	}{
		{itemDTO{LocationType: "Remote"}, true},
		{itemDTO{LocationType: "remote"}, true},
		{itemDTO{LocationType: "FileSystem", Path: "/media/gelato/movies/Heat 2/Heat 2.strm"}, false},
		{itemDTO{Path: "https://aio.example/play/secret/heat2"}, false},
		{itemDTO{LocationType: "Virtual"}, false},
		{itemDTO{}, false},
	} {
		if got := standIn(tc.d); got != tc.want {
			t.Errorf("standIn(%+v) = %v, want %v", tc.d, got, tc.want)
		}
	}
}

// Only a gelato:// path is a Gelato stub; a local file, a .strm or a URL
// isn't.
func TestGelato(t *testing.T) {
	for _, tc := range []struct {
		d    itemDTO
		want bool
	}{
		{itemDTO{Path: "gelato://movie/tt7777777"}, true},
		{itemDTO{Path: "Gelato://series/tt1234567"}, true},
		{itemDTO{Path: "/media/movies/Heat (1995)/Heat.mkv"}, false},
		{itemDTO{Path: "/media/gelato/movies/Heat 2/Heat 2.strm"}, false},
		{itemDTO{Path: "https://aio.example/play/secret/heat2"}, false},
		{itemDTO{}, false},
	} {
		if got := gelato(tc.d); got != tc.want {
			t.Errorf("gelato(%+v) = %v, want %v", tc.d, got, tc.want)
		}
	}
}

// A plugin's item is told from a file by its path or location type when
// listing; the path itself goes nowhere.
func TestRemoteItem(t *testing.T) {
	for _, tc := range []struct {
		d    itemDTO
		want bool
	}{
		{itemDTO{Path: "/media/movies/Heat (1995)/Heat.mkv", LocationType: "FileSystem"}, false},
		{itemDTO{Path: "/media/gelato/movies/Heat 2/Heat 2.STRM", LocationType: "FileSystem"}, true},
		{itemDTO{Path: "https://aio.example/play/secret/heat2"}, true},
		{itemDTO{Path: "gelato://stub/heat2"}, true},
		{itemDTO{LocationType: "Remote"}, true},
		{itemDTO{LocationType: "Virtual"}, false},
		{itemDTO{}, false},
	} {
		if got := remoteItem(tc.d); got != tc.want {
			t.Errorf("%+v: %v", tc.d, got)
		}
	}
	c := &client{}
	it := c.mapItem(itemDTO{ID: gelato1, Type: "Movie", Name: "Heat 2", Path: "https://aio.example/play/secret/heat2"}, "")
	if !it.Remote || strings.Contains(fmt.Sprintf("%+v", it), "aio.example") {
		t.Errorf("%+v", it)
	}
}

// Gelato's stubs are left out of a listing, a search, Similar and a
// collection only while the server has an AIOStreams source, which lists
// the same titles itself; without one they are the only way to them, so
// they stay.
func TestGelatoStubsOnlyBesideAIOStreams(t *testing.T) {
	for _, tc := range []struct {
		name  string
		peers []string
		drop  bool
	}{
		{"jellyfin alone", []string{Kind}, false},
		{"beside plex", []string{Kind, "plex"}, false},
		{"beside aiostreams", []string{aiostreams.Kind, Kind}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := newTest(t)
			s.SetPeerKinds(tc.peers)
			ctx := context.Background()
			has := func(what string, items []source.Item, id string, err error) {
				t.Helper()
				if err != nil {
					t.Fatalf("%s: %v", what, err)
				}
				found := slices.ContainsFunc(items, func(it source.Item) bool { return it.ID == id })
				if found == tc.drop {
					t.Errorf("%s: stub %s listed %v, want %v", what, id, found, !tc.drop)
				}
				// The Gelato item a library holds stays either way.
				if what != "list" && !slices.ContainsFunc(items, func(it source.Item) bool { return it.ID == gelato1 }) {
					t.Errorf("%s: library Gelato item missing", what)
				}
			}
			cat, err := s.List(ctx, viewer, []source.ItemKind{source.KindMovie, source.KindSeries})
			has("list", cat.Items, gelatoStub2, err)
			found, err := s.Search(ctx, viewer, "heat", 50)
			has("search", found, gelatoStub1, err)
			similar, err := s.Similar(ctx, viewer, movie1, 50)
			has("similar", similar, gelatoStub1, err)
			cs, err := s.Collections(ctx, viewer)
			if err != nil || len(cs) != 1 {
				t.Fatalf("collections %v %v", cs, err)
			}
			has("collection", cs[0].Items, gelatoStub1, nil)
		})
	}
}

// A newly built source keeps Gelato's stubs until told it has an
// AIOStreams peer, and drops them again if that peer goes.
func TestGelatoStubsFollowPeers(t *testing.T) {
	settings, _ := json.Marshal(Settings{URL: "http://jf", APIKey: testKey})
	s, err := New(source.Config{ID: "x", Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	stub := itemDTO{ID: gelatoStub1, Type: "Movie", Path: "gelato://movie/tt7777777"}
	if s.stub(stub) {
		t.Error("dropped before any peers were known")
	}
	s.SetPeerKinds([]string{Kind, aiostreams.Kind})
	if !s.stub(stub) || s.stub(itemDTO{ID: gelato1, Type: "Movie", Path: "https://aio.example/heat2.strm"}) {
		t.Error("beside aiostreams: only the gelato:// stub is dropped")
	}
	s.SetPeerKinds([]string{Kind})
	if s.stub(stub) {
		t.Error("kept dropping after the aiostreams source went")
	}
}

// pinLastPlayed fixes the LastPlayedDate a progress write sends.
func pinLastPlayed(t *testing.T) {
	t.Helper()
	old := lastPlayedNow
	lastPlayedNow = func() string { return "2026-11-29T04:00:00Z" }
	t.Cleanup(func() { lastPlayedNow = old })
}

// The SSO plugin's lookup (sso.go).
func TestLinkedAccount(t *testing.T) {
	const iss = "https://id.example.test"
	var gotPath, gotKey, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotKey = r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		switch {
		case strings.Contains(gotBody, "linked-sub"):
			w.Write([]byte(`{"user_id":"A1000000-0000-0000-0000-000000000001"}`))
		case strings.Contains(gotBody, "junk-sub"):
			w.Write([]byte(`{"user_id":"../../Users"}`))
		case strings.Contains(gotBody, "down-sub"):
			w.WriteHeader(http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	build := func(st Settings) *Source {
		t.Helper()
		b, _ := json.Marshal(st)
		s, err := New(source.Config{ID: "x", Settings: b, HTTP: srv.Client()})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := build(Settings{URL: srv.URL, APIKey: testKey, SSOProvider: "Pocket ID", SSOIssuer: iss + "/"})
	ctx := context.Background()

	id, err := s.LinkedAccount(ctx, iss, "linked-sub")
	if err != nil || id != movie1 {
		t.Fatalf("linked: %q %v", id, err)
	}
	if gotPath != "/sso/OID/AdminLookup/Pocket ID" || !strings.Contains(gotKey, testKey) || gotBody != `{"sub":"linked-sub"}` {
		t.Errorf("request %q %q %q", gotPath, gotKey, gotBody)
	}
	for sub, want := range map[string]error{"no-link": source.ErrNotFound, "junk-sub": source.ErrNotFound, "down-sub": source.ErrUnavailable} {
		if _, err := s.LinkedAccount(ctx, iss, sub); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", sub, err, want)
		}
	}
	// Another issuer, or no SSO settings: nothing is asked.
	gotPath = ""
	if _, err := s.LinkedAccount(ctx, "https://evil.example.test", "linked-sub"); !errors.Is(err, source.ErrNotFound) || gotPath != "" {
		t.Errorf("other issuer: %v, asked %q", err, gotPath)
	}
	if _, err := build(Settings{URL: srv.URL, APIKey: testKey}).LinkedAccount(ctx, iss, "linked-sub"); !errors.Is(err, source.ErrNotFound) || gotPath != "" {
		t.Errorf("no settings: %v, asked %q", err, gotPath)
	}
}

func TestSSOSettings(t *testing.T) {
	ok := Settings{URL: "http://jf.lan:8096", APIKey: testKey, SSOProvider: "Pocket ID", SSOIssuer: "https://id.example.test"}
	if _, err := ok.Validate(); err != nil {
		t.Errorf("valid: %v", err)
	}
	for name, s := range map[string]Settings{
		"provider only": {URL: ok.URL, APIKey: testKey, SSOProvider: "Pocket ID"},
		"issuer only":   {URL: ok.URL, APIKey: testKey, SSOIssuer: ok.SSOIssuer},
		"path in name":  {URL: ok.URL, APIKey: testKey, SSOProvider: "../x", SSOIssuer: ok.SSOIssuer},
		"bad issuer":    {URL: ok.URL, APIKey: testKey, SSOProvider: "P", SSOIssuer: "id.example.test"},
	} {
		if _, err := s.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := ok.validate("emby"); err == nil {
		t.Error("Emby with SSO settings: accepted")
	}
}

// An episode names its show and season, so Home's Continue Watching can
// say whose episode "Low Tide" is.
func TestEpisodeNamesItsSeries(t *testing.T) {
	s, _, _ := newTest(t)
	season := 1
	it := s.c.mapItem(itemDTO{ID: episode1, Name: "Low Tide", Type: "Episode", SeriesID: series1, SeriesName: "Harbor Lights",
		SeasonID: season1, ParentIndexNumber: &season}, "")
	if it.SeriesID != series1 || it.SeriesTitle != "Harbor Lights" || it.Season != 1 || it.ParentID != season1 {
		t.Errorf("episode %+v", it)
	}
	if m := s.c.mapItem(itemDTO{ID: movie1, Name: "Heat", Type: "Movie", SeriesName: "x"}, ""); m.SeriesTitle != "" {
		t.Errorf("a film named a series: %+v", m)
	}
}

func TestImageWidth(t *testing.T) {
	s, _, srv := newTest(t)
	poster := s.c.imageURL("m1", "Primary", "t1", "maxHeight=600&quality=80")
	u, _ := url.Parse(s.ImageWidth(poster, 240))
	q := u.Query()
	if q.Get("maxWidth") != "240" || q.Get("maxHeight") != "600" || q.Get("quality") != "80" || q.Get("tag") != "t1" || u.Path != "/Items/m1/Images/Primary" {
		t.Errorf("poster at 240: %s", u)
	}
	backdrop := s.c.imageURL("m1", "Backdrop", "t2", "maxWidth=1920&quality=80")
	if u, _ := url.Parse(s.ImageWidth(backdrop, 960)); u.Query().Get("maxWidth") != "960" {
		t.Errorf("backdrop at 960: %s", u)
	}
	// No wider than it is, or not this server's image: as it was.
	for _, raw := range []string{
		s.c.imageURL("m1", "Logo", "t3", "maxWidth=800&quality=90"),
		"http://elsewhere.example/Items/m1/Images/Primary?maxHeight=600",
		srv.URL + "/Users/x",
	} {
		if got := s.ImageWidth(raw, 960); got != raw {
			t.Errorf("%s became %s", raw, got)
		}
	}
}
