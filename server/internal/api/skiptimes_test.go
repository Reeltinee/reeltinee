//go:build unix

package api

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/skiptimes"
	"github.com/reeltinee/reeltinee/internal/source"
)

// A title whose source has no markers gets the community databases',
// credited, by its IMDb ID; the source's own markers win kind by kind;
// a community intro is never skipped by itself.
func TestPlayCommunitySegments(t *testing.T) {
	var (
		mu    sync.Mutex
		asked []string
	)
	seen := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(asked)
	}
	db := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.RawQuery)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"segments":{
		 "intro":{"start_ms":20000,"end_ms":50000,"match":"exact","confidence":0.9},
		 "outro":{"start_ms":80000,"end_ms":100000,"match":"exact","confidence":0.9}}}`))
	}))
	t.Cleanup(db.Close)
	st := &skiptimes.Client{SkipDBBase: db.URL, HTTP: &http.Client{Timeout: 5 * time.Second}}
	f := newFixtureWith(t, 0, mp4Probe, func(o *Options) { o.SkipTimes = st }, "FAKE_MODE=forever")
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakesegments", "shows")
	setCatalog("shows", "", source.Catalog{Items: []source.Item{
		{ID: "film", Kind: source.KindMovie, Title: "Film", ProviderIDs: source.ProviderIDs{"imdb": "tt0111161"}},
		{ID: "pilot", Kind: source.KindMovie, Title: "Has an intro", ProviderIDs: source.ProviderIDs{"imdb": "tt0111162"}},
		{ID: "noid", Kind: source.KindMovie, Title: "No IDs"},
	}})
	w := f.do("PUT", "/api/v1/admin/settings/playback", admin, `{"auto_skip_intros": true}`)
	expect(t, w, http.StatusOK, "")
	play := func(item string) Ticket {
		t.Helper()
		tk := f.play(ann, source.Ref{Source: src, Item: item}, "chrome")
		expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
		return tk
	}

	tk := play("film")
	credit := skiptimes.Credits[skiptimes.SkipDB]
	want := []Segment{{Type: "intro", StartMs: 20_000, EndMs: 50_000, Credit: "SkipDB", CreditText: credit},
		{Type: "credits", StartMs: 80_000, EndMs: 100_000, Credit: "SkipDB", CreditText: credit}}
	if !slices.Equal(tk.Segments, want) {
		t.Errorf("segments %+v", tk.Segments)
	}
	if tk.AutoSkip != nil {
		t.Errorf("a community intro is auto-skipped: %v", tk.AutoSkip)
	}
	if a := seen(); len(a) != 1 || !strings.Contains(a[0], "imdb_id=tt0111161") || !strings.Contains(a[0], "duration=5400") {
		t.Errorf("asked %q", a)
	}

	// The source's own intro stays (and is auto-skipped); the credits
	// come from the database.
	tk = play("pilot")
	if len(tk.Segments) != 2 || tk.Segments[0].Credit != "" || tk.Segments[0].StartMs != 5_000 || tk.Segments[1].Credit != "SkipDB" {
		t.Errorf("pilot segments %+v", tk.Segments)
	}
	if !slices.Equal(tk.AutoSkip, []string{"intro"}) {
		t.Errorf("pilot auto_skip %v", tk.AutoSkip)
	}

	// No IMDb ID: nothing asked.
	n := len(seen())
	if tk := play("noid"); tk.Segments != nil || len(seen()) != n {
		t.Errorf("noid: segments %+v, asked %d", tk.Segments, len(seen())-n)
	}
}
