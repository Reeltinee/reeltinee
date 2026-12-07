package jellyfin

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// extServer is a Jellyfin whose movie1 has two media sources: "ms1" with
// an embedded subtitle and external ones, "ms2" with none.
func extServer(t *testing.T, fetched *[]string) *Source {
	return segmentServer(t, Kind, func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == "/Items/"+movie1+"/PlaybackInfo" && r.Method == http.MethodPost:
			writeJSON(w, map[string]any{"MediaSources": []map[string]any{
				{"Id": "ms1", "MediaStreams": []map[string]any{
					{"Index": 0, "Type": "Video", "Codec": "h264"},
					{"Index": 1, "Type": "Audio", "Codec": "aac", "Language": "eng"},
					{"Index": 2, "Type": "Subtitle", "Codec": "subrip", "Language": "eng"},
					{"Index": 3, "Type": "Subtitle", "Codec": "srt", "Language": "SPA", "Title": "Latin", "IsExternal": true, "IsForced": true},
					{"Index": 4, "Type": "Subtitle", "Codec": "ass", "Language": "fre", "IsExternal": true, "IsDefault": true},
					{"Index": 5, "Type": "Subtitle", "Codec": "pgssub", "Language": "ger", "IsExternal": true},
					{"Index": 6, "Type": "Audio", "Codec": "aac", "IsExternal": true},
				}},
				{"Id": "ms2", "MediaStreams": []map[string]any{{"Index": 0, "Type": "Video", "Codec": "h264"}}},
			}})
		case strings.HasPrefix(p, "/Videos/"+movie1+"/ms1/Subtitles/"):
			*fetched = append(*fetched, r.URL.Path)
			w.Write([]byte("WEBVTT\n\n00:01.000 --> 00:02.000\nHi\n\n"))
		default:
			http.NotFound(w, r)
		}
	})
}

func TestExternalSubtitles(t *testing.T) {
	var fetched []string
	s := extServer(t, &fetched)
	ctx := context.Background()

	// Only external text subtitles, with the server's own index; embedded, picture-based and audio ones are left out.
	got, err := s.ExternalSubtitles(ctx, viewer, movie1, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []source.ExternalSubtitle{
		{Index: 3, Language: "spa", Title: "Latin", Format: "srt", Forced: true},
		{Index: 4, Language: "fre", Format: "ass", Default: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("subtitles %+v", got)
	}
	// Versions are their own.
	if got, err := s.ExternalSubtitles(ctx, viewer, movie1, "ms2"); err != nil || len(got) != 0 {
		t.Errorf("ms2: %v %v", got, err)
	}
	if _, err := s.ExternalSubtitles(ctx, viewer, movie1, "nope"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("no such version: %v", err)
	}
	if _, err := s.ExternalSubtitles(ctx, source.Viewer{UserID: "u1"}, movie1, ""); !errors.Is(err, source.ErrNoAccount) {
		t.Errorf("no account: %v", err)
	}
	// The embedded subtitles still map as before.
	if len(fetched) != 0 {
		t.Errorf("fetched %v", fetched)
	}
}

func TestExternalSubtitleVTT(t *testing.T) {
	var fetched []string
	s := extServer(t, &fetched)
	ctx := context.Background()
	b, err := s.ExternalSubtitleVTT(ctx, viewer, movie1, "ms1", 3)
	if err != nil || !strings.HasPrefix(string(b), "WEBVTT") {
		t.Fatalf("%q %v", b, err)
	}
	if want := "/Videos/" + movie1 + "/ms1/Subtitles/3/Stream.vtt"; !slices.Equal(fetched, []string{want}) {
		t.Errorf("fetched %v, want %s", fetched, want)
	}
	// An index the viewer's version doesn't list as an external text subtitle is never asked of the server.
	fetched = nil
	for _, c := range []struct {
		version string
		index   int
	}{{"ms1", 2}, {"ms1", 5}, {"ms1", 6}, {"ms1", 99}, {"ms2", 3}, {"gone", 3}} {
		if _, err := s.ExternalSubtitleVTT(ctx, viewer, movie1, c.version, c.index); !errors.Is(err, source.ErrNotFound) {
			t.Errorf("%v: %v", c, err)
		}
	}
	if _, err := s.ExternalSubtitleVTT(ctx, source.Viewer{UserID: "u1"}, movie1, "ms1", 3); !errors.Is(err, source.ErrNoAccount) {
		t.Errorf("no account: %v", err)
	}
	if len(fetched) != 0 {
		t.Errorf("fetched %v", fetched)
	}
}

func TestExternalSubtitlesNotOnEmby(t *testing.T) {
	s := segmentServer(t, EmbyKind, func(w http.ResponseWriter, r *http.Request) { t.Errorf("request %s", r.URL) })
	if got, err := s.ExternalSubtitles(context.Background(), viewer, movie1, ""); got != nil || err != nil {
		t.Errorf("%v %v", got, err)
	}
	if _, err := s.ExternalSubtitleVTT(context.Background(), viewer, movie1, "", 3); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("%v", err)
	}
}
