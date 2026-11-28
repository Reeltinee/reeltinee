package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// fakeShow is a source with one series, "sh": specials ("sp", season 0,
// one episode), season 1 (two episodes), season 2 (none) and season 3
// (one), and a film, "film".
type fakeShow struct{ *fake }

func init() {
	source.Register("fakeshow", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakeshow", source.Shared)
		if err != nil {
			return nil, err
		}
		return &fakeShow{fake: s.(*fake)}, nil
	})
}

var showSeasons = []source.Item{
	{ID: "sp", Kind: source.KindSeason, Title: "Specials", Number: 0, ParentID: "sh"},
	{ID: "s1", Kind: source.KindSeason, Title: "Season 1", Number: 1, ParentID: "sh"},
	{ID: "s2", Kind: source.KindSeason, Title: "Season 2", Number: 2, ParentID: "sh"},
	{ID: "s3", Kind: source.KindSeason, Title: "Season 3", Number: 3, ParentID: "sh"},
}

var showEpisodes = map[string][]string{"sp": {"sp-e1"}, "s1": {"s1-e1", "s1-e2"}, "s3": {"s3-e1"}}

// folderSeason is a season 1 that the series' season list leaves out, as
// Jellyfin does for one show in several folders. Episode "s1-e1f" (number
// 1) records it, as does "f-e9", which has no number to be found by.
var folderSeason = source.Item{ID: "f1", Kind: source.KindSeason, Title: "Season 1", Number: 1, ParentID: "sh"}

func (f *fakeShow) Detail(_ context.Context, _ source.Viewer, itemID string) (source.Detail, error) {
	switch itemID {
	case "film":
		return source.Detail{Item: source.Item{ID: itemID, Kind: source.KindMovie}}, nil
	case "sh":
		return source.Detail{Item: source.Item{ID: itemID, Kind: source.KindSeries}}, nil
	case "f1":
		return source.Detail{Item: folderSeason}, nil
	case "s1-e1f":
		return source.Detail{Item: source.Item{ID: itemID, Kind: source.KindEpisode, Number: 1, ParentID: "f1"}}, nil
	case "f-e9":
		return source.Detail{Item: source.Item{ID: itemID, Kind: source.KindEpisode, ParentID: "f1"}}, nil
	}
	for _, s := range showSeasons {
		if s.ID == itemID {
			return source.Detail{Item: s}, nil
		}
		for i, e := range showEpisodes[s.ID] {
			if e == itemID {
				return source.Detail{Item: source.Item{ID: e, Kind: source.KindEpisode, Number: float64(i + 1), ParentID: s.ID}}, nil
			}
		}
	}
	return source.Detail{}, source.ErrNotFound
}

func (f *fakeShow) Seasons(_ context.Context, _ source.Viewer, seriesID string) ([]source.Item, error) {
	if seriesID != "sh" {
		return nil, source.ErrNotFound
	}
	return showSeasons, nil
}

func (f *fakeShow) Episodes(_ context.Context, _ source.Viewer, seriesID, seasonID string) ([]source.Item, error) {
	if seriesID != "sh" {
		return nil, source.ErrNotFound
	}
	out := []source.Item{}
	for i, e := range showEpisodes[seasonID] {
		out = append(out, source.Item{ID: e, Kind: source.KindEpisode, Title: strings.ToUpper(e), Number: float64(i + 1), ParentID: seasonID})
	}
	return out, nil
}

func TestNextEpisode(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	_, ann := e.user("ann", false)
	src := e.source(root, "fakeshow", "Show", map[string]any{"url": "http://192.0.2.1"})
	next := func(item string) NextEpisode {
		t.Helper()
		w := e.do("GET", "/api/v1/items/"+source.Ref{Source: src, Item: item}.String()+"/next", ann, nil)
		expect(t, w, http.StatusOK, "")
		return decode[NextEpisode](t, w)
	}
	for _, c := range []struct {
		item, want string
		season     float64
	}{
		{"s1-e1", "s1-e2", 1},
		// Past the end of a season, over an empty one; never into specials.
		{"s1-e2", "s3-e1", 3},
		{"s3-e1", "", 0},
		// Specials lead on to season 1.
		{"sp-e1", "s1-e1", 1},
		// A season the series doesn't list: the one with its number, and the
		// episode there with its number when its ID isn't listed either.
		{"s1-e1f", "s1-e2", 1},
		{"f-e9", "", 0},
		{"film", "", 0},
		{"sh", "", 0},
	} {
		got := next(c.item)
		if c.want == "" {
			if got.Item != nil {
				t.Errorf("%s: next %+v", c.item, got)
			}
			continue
		}
		if got.Item == nil || got.Item.Ref != (source.Ref{Source: src, Item: c.want}).String() || got.Season != c.season ||
			got.Item.Kind != "episode" || got.Item.Title != strings.ToUpper(c.want) {
			t.Errorf("%s: next %+v", c.item, got)
		}
	}
	expect(t, e.do("GET", "/api/v1/items/"+source.Ref{Source: src, Item: "gone"}.String()+"/next", ann, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("GET", "/api/v1/items/x/next", ann, nil), http.StatusNotFound, "not_found")
}

func TestSameID(t *testing.T) {
	if !sameID("C1000000-0000-0000-0000-000000000001", "c1000000000000000000000000000001") || sameID("a", "b") {
		t.Error("sameID")
	}
}
