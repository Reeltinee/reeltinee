package jellyfin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// segmentServer is a server of the given kind that answers h, with the
// key checked.
func segmentServer(t *testing.T, kind string, h http.HandlerFunc) *Source {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), `Token="`+testKey+`"`) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	settings, _ := json.Marshal(Settings{URL: srv.URL, APIKey: testKey})
	s, err := source.New(kind, source.Config{ID: "s1", Settings: settings, HTTP: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return s.(*Source)
}

// Jellyfin's media segments come from /MediaSegments/{id}, asked as the
// viewer for the four types a player skips; Commercial, Unknown and
// empty ones are dropped.
func TestSegmentsJellyfin(t *testing.T) {
	var got *http.Request
	s := segmentServer(t, Kind, func(w http.ResponseWriter, r *http.Request) {
		got = r
		if r.URL.Path != "/MediaSegments/"+episode1 {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": "x1", "ItemId": episode1, "Type": "Intro", "StartTicks": 30 * ticksPerSecond, "EndTicks": 95 * ticksPerSecond},
			{"Id": "x2", "ItemId": episode1, "Type": "Outro", "StartTicks": 2500 * ticksPerSecond, "EndTicks": 2600 * ticksPerSecond},
			{"Id": "x3", "ItemId": episode1, "Type": "Commercial", "StartTicks": 0, "EndTicks": 10 * ticksPerSecond},
			{"Id": "x4", "ItemId": episode1, "Type": "Recap", "StartTicks": 5 * ticksPerSecond, "EndTicks": 5 * ticksPerSecond},
		}, "TotalRecordCount": 4})
	})
	segs, err := s.Segments(context.Background(), viewer, episode1)
	if err != nil {
		t.Fatal(err)
	}
	want := []source.Segment{
		{Kind: source.SegmentIntro, Start: 30 * time.Second, End: 95 * time.Second},
		{Kind: source.SegmentCredits, Start: 2500 * time.Second, End: 2600 * time.Second},
	}
	if !slices.Equal(segs, want) {
		t.Errorf("segments %+v", segs)
	}
	q := got.URL.Query()
	if q.Get("userId") != userA || !slices.Equal(q["includeSegmentTypes"], []string{"Intro", "Outro", "Recap", "Preview"}) {
		t.Errorf("query %v", q)
	}

	// A server before 10.10 has no such endpoint: none, and no error.
	if segs, err := s.Segments(context.Background(), viewer, movie1); err != nil || segs != nil {
		t.Errorf("old server: %v %v", segs, err)
	}
	if _, err := s.Segments(context.Background(), source.Viewer{UserID: "u1"}, episode1); !errors.Is(err, source.ErrNoAccount) {
		t.Errorf("no account: %v", err)
	}
}

// A server that fails is an error, which the caller ignores.
func TestSegmentsUnavailable(t *testing.T) {
	s := segmentServer(t, Kind, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	})
	if _, err := s.Segments(context.Background(), viewer, episode1); !errors.Is(err, source.ErrUnavailable) {
		t.Errorf("err %v", err)
	}
}

// Emby's segments are its chapter markers: IntroStart to IntroEnd, and
// CreditsStart to the end.
func TestSegmentsEmby(t *testing.T) {
	var got *http.Request
	s := segmentServer(t, EmbyKind, func(w http.ResponseWriter, r *http.Request) {
		got = r
		switch r.URL.Path {
		case "/Users/" + userA + "/Items/" + eEpisode:
			writeJSON(w, map[string]any{"Id": eEpisode, "Type": "Episode", "RunTimeTicks": 2600 * ticksPerSecond,
				"Chapters": []map[string]any{
					{"StartPositionTicks": 0, "Name": "Chapter 1", "MarkerType": "Chapter"},
					{"StartPositionTicks": 12 * ticksPerSecond, "MarkerType": "IntroStart"},
					{"StartPositionTicks": 70 * ticksPerSecond, "MarkerType": "IntroEnd"},
					{"StartPositionTicks": 2480 * ticksPerSecond, "MarkerType": "CreditsStart"},
				}})
		case "/Users/" + userA + "/Items/" + eMovie:
			writeJSON(w, map[string]any{"Id": eMovie, "Type": "Movie", "Chapters": []map[string]any{
				{"StartPositionTicks": 70 * ticksPerSecond, "MarkerType": "IntroEnd"},
			}})
		default:
			http.NotFound(w, r)
		}
	})
	segs, err := s.Segments(context.Background(), viewer, eEpisode)
	if err != nil {
		t.Fatal(err)
	}
	want := []source.Segment{
		{Kind: source.SegmentIntro, Start: 12 * time.Second, End: 70 * time.Second},
		{Kind: source.SegmentCredits, Start: 2480 * time.Second, End: 2600 * time.Second},
	}
	if !slices.Equal(segs, want) {
		t.Errorf("segments %+v", segs)
	}
	if got.Header.Get("X-Emby-Token") != testKey {
		t.Errorf("headers %v", got.Header)
	}
	// An intro end with no start is no intro.
	if segs, err := s.Segments(context.Background(), viewer, eMovie); err != nil || len(segs) != 0 {
		t.Errorf("movie: %v %v", segs, err)
	}
}
