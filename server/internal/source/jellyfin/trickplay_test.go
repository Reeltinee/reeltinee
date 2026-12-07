package jellyfin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

func TestPickTrickplay(t *testing.T) {
	d := func(w, count int) trickplayDTO {
		return trickplayDTO{Width: w, Height: w * 9 / 16, TileWidth: 10, TileHeight: 10, ThumbnailCount: count, Interval: 10000}
	}
	for _, c := range []struct {
		name  string
		sizes map[string]trickplayDTO
		want  int // width, 0 for none
	}{
		{"smallest from 240 up", map[string]trickplayDTO{"160": d(160, 50), "320": d(320, 50), "480": d(480, 50), "240": d(240, 50)}, 240},
		{"above only", map[string]trickplayDTO{"480": d(480, 50), "320": d(320, 50)}, 320},
		{"largest below", map[string]trickplayDTO{"100": d(100, 50), "200": d(200, 50), "160": d(160, 50)}, 200},
		{"240 up beats below", map[string]trickplayDTO{"200": d(200, 50), "640": d(640, 50)}, 640},
		{"width from the key", map[string]trickplayDTO{"320": {Height: 180, TileWidth: 5, TileHeight: 5, ThumbnailCount: 9, Interval: 5000}}, 320},
		{"unusable skipped", map[string]trickplayDTO{
			"320": {Width: 320, Height: 180, TileWidth: 0, TileHeight: 10, ThumbnailCount: 50, Interval: 10000},
			"480": {Width: 480, Height: 270, TileWidth: 10, TileHeight: 10, ThumbnailCount: 50, Interval: 0},
			"160": d(160, 50)}, 160},
		{"none", map[string]trickplayDTO{"320": {Width: 320, Height: 180, TileWidth: 10, TileHeight: 10}}, 0},
		{"empty", nil, 0},
	} {
		got, ok := pickTrickplay(c.sizes)
		if ok != (c.want != 0) || got.Width != c.want {
			t.Errorf("%s: width %d (%v), want %d", c.name, got.Width, ok, c.want)
		}
	}
	got, _ := pickTrickplay(map[string]trickplayDTO{"320": d(320, 250)})
	if got.Sheets() != 3 || got.Interval != 10*time.Second || got.Height != 180 {
		t.Errorf("%+v, %d sheets", got, got.Sheets())
	}
}

const trickMS2 = "e2000000000000000000000000000002"

// Trickplay reads BaseItemDto.Trickplay (asked for with fields=Trickplay)
// as the viewer and gives each media source its chosen size; the sheet
// request carries the key in a header and names the source in the query.
func TestTrickplayJellyfin(t *testing.T) {
	var got *http.Request
	s := segmentServer(t, Kind, func(w http.ResponseWriter, r *http.Request) {
		got = r
		if r.URL.Path != "/Items" || r.URL.Query().Get("ids") != episode1 {
			http.NotFound(w, r)
			return
		}
		tile := func(w int) map[string]any {
			return map[string]any{"Width": w, "Height": w * 9 / 16, "TileWidth": 10, "TileHeight": 10,
				"ThumbnailCount": 300, "Interval": 10000, "Bandwidth": 1}
		}
		writeJSON(w, map[string]any{"Items": []any{map[string]any{"Id": episode1, "Trickplay": map[string]any{
			episode1: map[string]any{"160": tile(160), "320": tile(320)},
			trickMS2: map[string]any{"120": tile(120)},
		}}}})
	})
	m, err := s.Trickplay(context.Background(), viewer, episode1)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Query().Get("fields") != "Trickplay" || got.URL.Query().Get("userId") == "" {
		t.Errorf("query %q", got.URL.RawQuery)
	}
	want := source.Trickplay{Width: 320, Height: 180, TileWidth: 10, TileHeight: 10, Count: 300, Interval: 10 * time.Second}
	if m[episode1] != want || m[trickMS2].Width != 120 || len(m) != 2 {
		t.Errorf("trickplay %+v", m)
	}

	u, h, err := s.TrickplaySheet(episode1, trickMS2, 320, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(u, "/Videos/"+episode1+"/Trickplay/320/2.jpg?mediaSourceId="+trickMS2) ||
		strings.Contains(u, testKey) || !strings.Contains(h.Get("Authorization"), `Token="`+testKey+`"`) {
		t.Errorf("sheet %q, %v", u, h)
	}
	for _, bad := range []struct {
		item, ver  string
		width, idx int
	}{{"../x", trickMS2, 320, 0}, {episode1, "a/b", 320, 0}, {episode1, trickMS2, 0, 0}, {episode1, trickMS2, 320, -1}} {
		if _, _, err := s.TrickplaySheet(bad.item, bad.ver, bad.width, bad.idx); !errors.Is(err, source.ErrNotFound) {
			t.Errorf("%+v: %v", bad, err)
		}
	}

	// An item without trickplay has none.
	none := segmentServer(t, Kind, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, map[string]any{"Id": episode1}) })
	if m, err := none.Trickplay(context.Background(), viewer, episode1); err != nil || len(m) != 0 {
		t.Errorf("none: %v, %v", m, err)
	}
}

// Emby has no trickplay: nothing is asked.
func TestTrickplayEmby(t *testing.T) {
	s := segmentServer(t, EmbyKind, func(w http.ResponseWriter, r *http.Request) { t.Errorf("asked %s", r.URL) })
	if m, err := s.Trickplay(context.Background(), viewer, "123"); err != nil || m != nil {
		t.Errorf("%v, %v", m, err)
	}
	if _, _, err := s.TrickplaySheet("123", "123", 320, 0); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("sheet: %v", err)
	}
}

// A server whose item query leaves Trickplay out still answers it on the
// one-item endpoint.
func TestTrickplayJellyfinItemFallback(t *testing.T) {
	s := segmentServer(t, Kind, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Items":
			writeJSON(w, map[string]any{"Items": []any{map[string]any{"Id": episode1}}})
		case "/Items/" + episode1:
			writeJSON(w, map[string]any{"Id": episode1, "Trickplay": map[string]any{
				episode1: map[string]any{"320": map[string]any{"Width": 320, "Height": 180, "TileWidth": 10, "TileHeight": 10,
					"ThumbnailCount": 100, "Interval": 10000}},
			}})
		default:
			http.NotFound(w, r)
		}
	})
	m, err := s.Trickplay(context.Background(), viewer, episode1)
	if err != nil || m[episode1].Width != 320 {
		t.Fatalf("got %v, %v", m, err)
	}
}
