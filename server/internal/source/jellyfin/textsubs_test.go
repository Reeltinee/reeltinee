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

// textSubServer is a Jellyfin whose movie1 is a file with embedded and
// external subtitles, and whose episode1 is a .strm item streamed from
// elsewhere. Only the item answers and subtitle reads are served:
// PlaybackInfo is never asked.
func textSubServer(t *testing.T, fetched *[]string) *Source {
	return segmentServer(t, Kind, func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == "/Items/"+movie1 && r.Method == http.MethodGet:
			writeJSON(w, map[string]any{"Id": movie1, "Type": "Movie", "Name": "Film", "OriginalLanguage": "fr",
				"MediaSources": []map[string]any{
					{"Id": "ms1", "Protocol": "File", "MediaStreams": []map[string]any{
						{"Index": 0, "Type": "Video", "Codec": "h264"},
						{"Index": 1, "Type": "Subtitle", "Codec": "subrip", "Language": "eng"},
						{"Index": 2, "Type": "Subtitle", "Codec": "PGSSUB", "Language": "eng"},
						{"Index": 3, "Type": "Subtitle", "Codec": "srt", "Language": "FRE", "IsExternal": true, "IsForced": true},
					}},
				}})
		case p == "/Items/"+episode1 && r.Method == http.MethodGet:
			writeJSON(w, map[string]any{"Id": episode1, "Type": "Episode", "Name": "Pilot", "Path": "/media/show/pilot.strm",
				"MediaSources": []map[string]any{
					{"Id": "ms9", "Protocol": "Http", "IsRemote": true, "MediaStreams": []map[string]any{
						{"Index": 2, "Type": "Subtitle", "Codec": "subrip", "Language": "eng"},
					}},
				}})
		case strings.HasPrefix(p, "/Videos/"):
			*fetched = append(*fetched, p)
			w.Write([]byte("WEBVTT\n\n00:01.000 --> 00:02.000\nHi\n\n"))
		default:
			t.Errorf("unexpected %s %s", r.Method, p)
			http.NotFound(w, r)
		}
	})
}

func TestTextSubtitles(t *testing.T) {
	var fetched []string
	s := textSubServer(t, &fetched)
	ctx := context.Background()
	set, err := s.TextSubtitles(ctx, viewer, movie1)
	if err != nil {
		t.Fatal(err)
	}
	want := []source.TextSubtitle{
		{Index: 1, Language: "eng", Format: "subrip"},
		{Index: 2, Language: "eng", Format: "pgssub"},
		{Index: 3, Language: "fre", Format: "srt", Forced: true, External: true},
	}
	if set.VersionID != "ms1" || set.Remote || set.OriginalLanguage != "fr" || !slices.Equal(set.Subtitles, want) {
		t.Errorf("set %+v", set)
	}
	b, err := s.TextSubtitleVTT(ctx, viewer, movie1, "ms1", 1)
	if err != nil || !strings.HasPrefix(string(b), "WEBVTT") {
		t.Fatalf("%q %v", b, err)
	}
	if want := "/Videos/" + movie1 + "/ms1/Subtitles/1/Stream.vtt"; !slices.Equal(fetched, []string{want}) {
		t.Errorf("fetched %v", fetched)
	}

	// A picture subtitle, an unknown index or version, and anything of a
	// streamed item are never asked of the server.
	fetched = nil
	for _, c := range []struct {
		item, version string
		index         int
	}{{movie1, "ms1", 2}, {movie1, "ms1", 7}, {movie1, "ms2", 1}, {episode1, "ms9", 2}} {
		if _, err := s.TextSubtitleVTT(ctx, viewer, c.item, c.version, c.index); !errors.Is(err, source.ErrNotFound) {
			t.Errorf("%v: %v", c, err)
		}
	}
	if len(fetched) != 0 {
		t.Errorf("fetched %v", fetched)
	}
	set, err = s.TextSubtitles(ctx, viewer, episode1)
	if err != nil || !set.Remote {
		t.Errorf("streamed episode %+v %v", set, err)
	}
	if _, err := s.TextSubtitles(ctx, source.Viewer{UserID: "u1"}, movie1); !errors.Is(err, source.ErrNoAccount) {
		t.Errorf("no account: %v", err)
	}
}

func TestTextSubtitlesNotOnEmby(t *testing.T) {
	s := segmentServer(t, EmbyKind, func(w http.ResponseWriter, r *http.Request) { t.Errorf("request %s", r.URL) })
	if _, err := s.TextSubtitles(context.Background(), viewer, movie1); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("%v", err)
	}
}
