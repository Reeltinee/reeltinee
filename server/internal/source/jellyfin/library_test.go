package jellyfin

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

func TestCollections(t *testing.T) {
	s, f, _ := newTest(t)
	cs, err := s.Collections(context.Background(), viewer)
	if err != nil {
		t.Fatal(err)
	}
	f.checkScoped(t)
	// The empty collection and the one whose ID isn't one are left out.
	if len(cs) != 1 {
		t.Fatalf("collections %+v", cs)
	}
	c := cs[0]
	if c.ID != boxSet1 || c.Title != "Heat Collection" || !strings.Contains(c.Image, "/Items/"+boxSet1+"/Images/Primary?tag=set") {
		t.Errorf("collection %+v", c)
	}
	var got []string
	for _, it := range c.Items {
		got = append(got, string(it.Kind)+":"+it.ID)
	}
	// Films and series only, not Gelato's stub.
	if want := []string{"movie:" + movie1, "movie:" + gelato1, "series:" + series1}; !slices.Equal(got, want) {
		t.Errorf("items %v", got)
	}
	if c.Items[0].Remote || !c.Items[1].Remote || c.Items[0].Image == "" || c.Items[0].Year != 1995 {
		t.Errorf("mapping %+v", c.Items)
	}
	if _, err := s.Collections(context.Background(), source.Viewer{UserID: "u1"}); !errors.Is(err, source.ErrNoAccount) {
		t.Errorf("no account: %v", err)
	}
}

func TestWatchedItems(t *testing.T) {
	s, f, _ := newTest(t)
	ids, err := s.WatchedItems(context.Background(), viewer)
	if err != nil {
		t.Fatal(err)
	}
	f.checkScoped(t)
	if !slices.Equal(ids, []string{movie1, series1}) {
		t.Errorf("watched %v", ids)
	}
}

func TestNextUp(t *testing.T) {
	s, f, _ := newTest(t)
	list, err := s.NextUp(context.Background(), viewer, 10)
	if err != nil {
		t.Fatal(err)
	}
	f.checkScoped(t)
	if len(list) != 1 {
		t.Fatalf("next up %+v", list)
	}
	n := list[0]
	if n.Item.ID != episode1 || n.Item.Kind != source.KindEpisode || n.Item.Number != 2 || n.Item.ParentID != season1 ||
		n.SeriesID != series1 || n.SeriesTitle != "The Wire" || n.Season != 1 || !n.Aired.Equal(time.Date(2002, 6, 9, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("next up %+v", n)
	}
	if r := f.reqs[0]; r.URL.Path != "/Shows/NextUp" || r.URL.Query().Get("limit") != "10" {
		t.Errorf("request %s", r.URL)
	}
	if list, err := s.NextUp(context.Background(), viewer, 0); err != nil || len(list) != 0 {
		t.Errorf("limit 0: %v %v", list, err)
	}
}
