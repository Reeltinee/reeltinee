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
// 100 seconds; "pilot" has an intro; "slow" answers only when asked to stop; "broken" fails;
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
	case "pilot":
		return []source.Segment{{Kind: source.SegmentIntro, Start: 5 * time.Second, End: 30 * time.Second}}, nil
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

// Auto-skip: the server's default, an admin's override,
// each person's preference over both, and a series' first episode left
// alone.
func TestPlayAutoSkip(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	src := f.playSource(admin, "fakesegments", "shows")
	setCatalog("shows", "", source.Catalog{Items: []source.Item{
		{ID: "ep", Kind: source.KindEpisode, Title: "Third", Season: 2, Number: 3},
		{ID: "pilot", Kind: source.KindEpisode, Title: "Pilot", Season: 1, Number: 1},
		{ID: "plain", Kind: source.KindEpisode, Title: "No intro", Season: 2, Number: 4},
	}})
	autoSkip := func(tok, item string) []string {
		t.Helper()
		tk := f.play(tok, source.Ref{Source: src, Item: item}, "chrome")
		expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, tok, nil), http.StatusNoContent, "")
		return tk.AutoSkip
	}
	prefs := func(tok string) Preferences {
		t.Helper()
		w := f.do("GET", "/api/v1/me/preferences", tok, nil)
		expect(t, w, http.StatusOK, "")
		return decode[Preferences](t, w)
	}

	// Off by default: the button only.
	if got := autoSkip(ann, "ep"); got != nil {
		t.Errorf("default: auto_skip %v", got)
	}
	if p := prefs(ann); p.AutoSkipIntros != "default" || p.AutoSkipIntrosDefault {
		t.Errorf("default preferences: %+v", p)
	}
	// An admin turns it on for everyone who hasn't chosen.
	w := f.do("PUT", "/api/v1/admin/settings/playback", admin, `{"auto_skip_intros": true}`)
	expect(t, w, http.StatusOK, "")
	if got := decode[PlaybackSettingsBody](t, w); !got.Settings.AutoSkipIntros || got.Defaults.AutoSkipIntros ||
		!slices.Equal(got.Overridden, []string{"auto_skip_intros"}) {
		t.Errorf("override: %+v", got)
	}
	if got := autoSkip(ann, "ep"); !slices.Equal(got, []string{"intro"}) {
		t.Errorf("server on: auto_skip %v", got)
	}
	if p := prefs(ann); !p.AutoSkipIntrosDefault {
		t.Errorf("preferences don't show the server's default: %+v", p)
	}
	// Not on a series' first episode, and nothing without an intro.
	if got := autoSkip(ann, "pilot"); got != nil {
		t.Errorf("pilot: auto_skip %v", got)
	}
	if got := autoSkip(ann, "plain"); got != nil {
		t.Errorf("no intro: auto_skip %v", got)
	}
	// A person's own choice wins, either way.
	expect(t, f.do("PATCH", "/api/v1/me/preferences", ann, `{"auto_skip_intros": "off"}`), http.StatusOK, "")
	if got := autoSkip(ann, "ep"); got != nil {
		t.Errorf("ann off: auto_skip %v", got)
	}
	if got := autoSkip(bob, "ep"); !slices.Equal(got, []string{"intro"}) {
		t.Errorf("bob, default: auto_skip %v", got)
	}
	expect(t, f.do("PUT", "/api/v1/admin/settings/playback", admin, `{"auto_skip_intros": null}`), http.StatusOK, "")
	expect(t, f.do("PATCH", "/api/v1/me/preferences", bob, `{"auto_skip_intros": "on"}`), http.StatusOK, "")
	if got := autoSkip(bob, "ep"); !slices.Equal(got, []string{"intro"}) {
		t.Errorf("bob on, server off: auto_skip %v", got)
	}
	if got := autoSkip(ann, "ep"); got != nil {
		t.Errorf("ann off, server off: auto_skip %v", got)
	}
}

func TestAutoSkipIntros(t *testing.T) {
	for _, c := range []struct {
		pref     string
		def, out bool
	}{
		{"default", false, false}, {"default", true, true}, {"", true, true},
		{"on", false, true}, {"on", true, true}, {"off", true, false}, {"off", false, false},
	} {
		if got := autoSkipIntros(c.pref, c.def); got != c.out {
			t.Errorf("autoSkipIntros(%q, %v) = %v", c.pref, c.def, got)
		}
	}
}
