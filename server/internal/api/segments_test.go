//go:build unix

package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// fakeSegments is the fake adapter with segments: "ep" has an intro, a
// commercial, a too-short recap and credits that run past the item's
// 100 seconds; "slow" answers only when asked to stop; "broken" fails;
// anything else has none.
type fakeSegments struct{ *fake }

func init() {
	source.Register("fakesegments", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakesegments", source.Shared, source.Play)
		if err != nil {
			return nil, err
		}
		return &fakeSegments{fake: s.(*fake)}, nil
	})
}

func (f *fakeSegments) Segments(ctx context.Context, _ source.Viewer, itemID string) ([]source.Segment, error) {
	switch itemID {
	case "ep":
		return []source.Segment{
			{Kind: source.SegmentCredits, Start: 90 * time.Second, End: 130 * time.Second},
			{Kind: "commercial", Start: 50 * time.Second, End: 60 * time.Second},
			{Kind: source.SegmentRecap, Start: 0, End: 500 * time.Millisecond},
			{Kind: source.SegmentIntro, Start: 10 * time.Second, End: 40500 * time.Millisecond},
			// The same intro again, from a second segment provider, and
			// one that overlaps it.
			{Kind: source.SegmentIntro, Start: 10 * time.Second, End: 40500 * time.Millisecond},
			{Kind: source.SegmentIntro, Start: 10200 * time.Millisecond, End: 40 * time.Second},
			// A recap may overlap the intro: it stays.
			{Kind: source.SegmentRecap, Start: 2 * time.Second, End: 12 * time.Second},
		}, nil
	case "slow":
		<-ctx.Done()
		return nil, ctx.Err()
	case "broken":
		return nil, errors.New("segments: HTTP 500")
	}
	return nil, nil
}

func TestPlaySegments(t *testing.T) {
	old := segmentsWait
	segmentsWait = 200 * time.Millisecond
	t.Cleanup(func() { segmentsWait = old })
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakesegments", "shows")
	play := func(item string) Ticket {
		t.Helper()
		tk := f.play(ann, source.Ref{Source: src, Item: item}, "chrome")
		expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
		return tk
	}

	// In order, cut to the item, each once, and only the kinds a player skips.
	tk := play("ep")
	want := []Segment{{Type: "recap", StartMs: 2_000, EndMs: 12_000}, {Type: "intro", StartMs: 10_000, EndMs: 40_500},
		{Type: "credits", StartMs: 90_000, EndMs: 100_000}}
	if !slices.Equal(tk.Segments, want) {
		t.Errorf("segments %+v", tk.Segments)
	}
	// A slow or failing source plays all the same, with none.
	for _, item := range []string{"slow", "broken", "plain"} {
		if tk := play(item); tk.Segments != nil {
			t.Errorf("%s: segments %+v", item, tk.Segments)
		}
	}
	// A source without segments has none either.
	plain := f.playSource(admin, "fakeplay", "films")
	tk = f.play(ann, source.Ref{Source: plain, Item: "ep"}, "chrome")
	if tk.Segments != nil {
		t.Errorf("fakeplay: segments %+v", tk.Segments)
	}
}
