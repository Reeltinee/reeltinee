package jellyfin

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// xrayAnswer is made up, in the format of the plugin's API guide, with
// entries a later version or a fault could bring.
const xrayAnswer = `{
  "Preview": true,
  "NewField": {"x": 1},
  "People": [
    {"Id": "E1000000-0000-0000-0000-000000000002", "Name": "Al Pacino", "Role": "Vincent Hanna"},
    {"Name": "Somebody Else"},
    {"Id": "../../System/Info", "Name": "Odd ID"},
    {"Name": ""},
    {"Id": "e1000000000000000000000000000009", "Name": "A Series Regular", "Role": "Dr. O\u0027Hara"},
    {"Id": "e1000000000000000000000000000008", "Name": "Never Seen"}
  ],
  "Scenes": [
    {"Start": 0, "End": 29.029, "People": [1]},
    {"Start": 29.029, "End": 40.04, "People": [1, null, 0, 1]},
    {"Start": 50, "End": 50, "People": [0]},
    {"Start": -1, "End": 5, "People": [0]},
    {"Start": 60, "End": 1e300, "People": [0]},
    {"Start": 70, "End": 80, "People": [9, -1, 3]},
    {"Start": 90, "End": 100, "People": []},
    {"End": 45, "People": [0]},
    {"Start": null, "End": 45, "People": [0]},
    {"Start": 105, "People": [0]},
    {"Start": 110, "End": 120.5, "People": [2, 4]}
  ]
}`

const xrayMS2 = "e2000000000000000000000000000002"

// xrayServer is a Jellyfin where userA may see movie1, of two versions, and
// whose plugin gives any title to the API key, as the real one does.
func xrayServer(t *testing.T, plugin http.HandlerFunc) (*Source, *[]string) {
	t.Helper()
	var asked []string
	s := segmentServer(t, Kind, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/XRay/") {
			asked = append(asked, r.URL.Path)
			plugin(w, r)
			return
		}
		files := []any{map[string]any{"Id": movie1}, map[string]any{"Id": xrayMS2}}
		switch {
		case r.URL.Query().Get("userId") != userA:
			http.NotFound(w, r)
			return
		case r.URL.Path == "/Items/"+movie1+"/PlaybackInfo":
			writeJSON(w, map[string]any{"MediaSources": files})
			return
		case r.URL.Path == "/Items/"+movie2+"/PlaybackInfo":
			// Seen, but not for this user to play.
			writeJSON(w, map[string]any{"MediaSources": []any{map[string]any{"Id": movie2}}, "ErrorCode": "NotAllowed"})
			return
		case r.URL.Path == "/Items/"+movie2:
			writeJSON(w, map[string]any{"Id": movie2, "Type": "Movie", "MediaSources": []any{map[string]any{"Id": movie2}}})
			return
		case r.URL.Path != "/Items/"+movie1:
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{"Id": movie1, "Type": "Movie",
			"People":       []any{map[string]any{"Id": person2, "Name": "Al Pacino", "Type": "Actor", "PrimaryImageTag": "pa"}},
			"MediaSources": files})
	})
	return s, &asked
}

func TestOnScreen(t *testing.T) {
	s, asked := xrayServer(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(xrayAnswer)) })
	got, err := s.OnScreen(context.Background(), viewer, movie1, xrayMS2)
	if err != nil {
		t.Fatal(err)
	}
	// The version playing is asked for, not the item.
	if !reflect.DeepEqual(*asked, []string{"/XRay/Items/" + xrayMS2}) {
		t.Errorf("asked %q", *asked)
	}
	want := source.OnScreen{
		Preview: true,
		People: []source.Person{
			{Name: "Somebody Else", Kind: "actor"},
			{Name: "Al Pacino", Role: "Vincent Hanna", Kind: "actor",
				Image: s.c.base + "/Items/" + person2 + "/Images/Primary?tag=pa&maxHeight=300&quality=80"},
			{Name: "Odd ID", Kind: "actor"},
			// Not in the item's own cast, so without a tag.
			{Name: "A Series Regular", Role: "Dr. O'Hara", Kind: "actor",
				Image: s.c.base + "/Items/e1000000000000000000000000000009/Images/Primary?maxHeight=300&quality=80"},
		},
		Scenes: []source.Scene{
			{Start: 0, End: 29029 * time.Millisecond, People: []int{0}},
			{Start: 29029 * time.Millisecond, End: 40040 * time.Millisecond, People: []int{0, 1}},
			{Start: 110 * time.Second, End: 120500 * time.Millisecond, People: []int{2, 3}},
		},
	}
	for i := range got.Scenes {
		got.Scenes[i].Start = got.Scenes[i].Start.Round(time.Millisecond)
		got.Scenes[i].End = got.Scenes[i].End.Round(time.Millisecond)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// The plugin takes the API key for an admin and would answer for any title,
// so a title or version the viewer may not see must never be asked for.
func TestOnScreenRights(t *testing.T) {
	s, asked := xrayServer(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(xrayAnswer)) })
	for _, c := range []struct {
		name          string
		v             source.Viewer
		item, version string
		want          error
	}{
		{"another viewer", source.Viewer{UserID: "u2", Account: person1}, movie1, movie1, source.ErrNotFound},
		{"no account", source.Viewer{UserID: "u3"}, movie1, movie1, source.ErrNoAccount},
		{"seen but not to play", viewer, movie2, movie2, source.ErrNotFound},
		{"another title", viewer, episode1, episode1, source.ErrNotFound},
		{"another title as version", viewer, movie1, episode1, source.ErrNotFound},
		{"two versions, none named", viewer, movie1, "", source.ErrNotFound},
		{"bad item", viewer, "../XRay", movie1, source.ErrNotFound},
	} {
		if _, err := s.OnScreen(context.Background(), c.v, c.item, c.version); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	if len(*asked) != 0 {
		t.Errorf("the plugin was asked: %q", *asked)
	}
}

func TestOnScreenFailures(t *testing.T) {
	for _, c := range []struct {
		name   string
		plugin http.HandlerFunc
		want   error
	}{
		{"no plugin or no result", http.NotFound, source.ErrNotFound},
		{"broken", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }, source.ErrUnavailable},
		{"not JSON", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("<html>")) }, source.ErrUnavailable},
	} {
		s, _ := xrayServer(t, c.plugin)
		if _, err := s.OnScreen(context.Background(), viewer, movie1, movie1); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	emby := segmentServer(t, EmbyKind, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("Emby was asked %s", r.URL) })
	if _, err := emby.OnScreen(context.Background(), viewer, eMovie, eMovie); !errors.Is(err, source.ErrNotFound) || emby.OffersOnScreen() {
		t.Errorf("emby: %v, offers %v", err, emby.OffersOnScreen())
	}
}
