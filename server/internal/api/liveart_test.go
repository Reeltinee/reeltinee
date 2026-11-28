package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/source"
)

// A programme title matches a film or series exactly as normalized, with
// the guide's year when it gives one, a series only for an episode; news
// and the like are never matched; each title's result, a miss included,
// is cached.
func TestArtMatch(t *testing.T) {
	s := &Service{}
	key := func(id string) catalog.ItemKey { return catalog.ItemKey{SourceID: "lib", ItemID: id} }
	s.art.index = newArtIndex([]catalog.Titled{
		{Key: key("m1"), Kind: source.KindMovie, Title: "The Grey's Anatomy of Film", Year: 2019, Image: "http://lib/m1.jpg"},
		{Key: key("m2"), Kind: source.KindMovie, Title: "EN - Heat (1995)", Image: "http://lib/m2.jpg"},
		{Key: key("m3"), Kind: source.KindMovie, Title: "Heat", Year: 1995, Image: "http://lib/m3.jpg", Remote: true},
		{Key: key("s1"), Kind: source.KindSeries, Title: "Doctor Who", Year: 2005, Image: "http://lib/s1.jpg"},
		{Key: key("m4"), Kind: source.KindMovie, Title: "Doctor Who", Year: 1996, Image: "http://lib/m4.jpg"},
		{Key: key("m5"), Kind: source.KindMovie, Title: "Breaking News", Year: 2004, Image: "http://lib/m5.jpg"},
	})
	s.art.builtAt = time.Now() // no read of the index is due
	ids := func(p source.Programme) string {
		var out []string
		for _, c := range s.artCandidates(p) {
			out = append(out, c.key.ItemID)
		}
		return strings.Join(out, ",")
	}
	for _, tc := range []struct {
		name string
		p    source.Programme
		want string
	}{
		{"exact, punctuation and case aside", source.Programme{Title: "grey’s anatomy of film!", Year: 2019}, "m1"},
		{"no year in the guide; the apostrophe goes", source.Programme{Title: "Greys  Anatomy of Film"}, "m1"},
		{"year mismatch", source.Programme{Title: "Grey's Anatomy of Film", Year: 2020}, ""},
		{"year from either side, local first", source.Programme{Title: "Heat", Year: 1995}, "m2,m3"},
		{"no fuzzy match", source.Programme{Title: "Heat 2"}, ""},
		{"an episode matches the series only, its date aside", source.Programme{Title: "Doctor Who", Year: 2023, Episode: true}, "s1"},
		{"not an episode: the year decides", source.Programme{Title: "Doctor Who", Year: 1996}, "m4"},
		{"news title", source.Programme{Title: "Breaking News", Year: 2004}, ""},
		{"news category", source.Programme{Title: "Heat", Year: 1995, Categories: []string{"News / Current affairs"}}, ""},
		{"sports category", source.Programme{Title: "Heat", Categories: []string{"Sports event"}}, ""},
		{"live title", source.Programme{Title: "Heat Live"}, ""},
		{"sportscenter", source.Programme{Title: "SportsCenter"}, ""},
	} {
		if got := ids(tc.p); got != tc.want {
			t.Errorf("%s: matched %q, want %q", tc.name, got, tc.want)
		}
	}

	// The cache answers, hits and misses alike, until it expires.
	s.art.mu.Lock()
	s.art.index = map[string][]artCandidate{}
	hit, miss := s.art.matches["heat|1995|false"], s.art.matches["heat 2|0|false"]
	s.art.mu.Unlock()
	if len(hit.cands) != 2 || miss.cands != nil || miss.until.IsZero() {
		t.Fatalf("cached %+v, %+v", hit, miss)
	}
	if got := ids(source.Programme{Title: "HEAT", Year: 1995}); got != "m2,m3" {
		t.Errorf("cached hit: %q", got)
	}
	s.art.mu.Lock()
	s.art.matches["heat|1995|false"] = artMatch{cands: hit.cands, until: time.Now().Add(-time.Second)}
	s.art.mu.Unlock()
	if got := ids(source.Programme{Title: "Heat", Year: 1995}); got != "" {
		t.Errorf("expired entry used: %q", got)
	}
}

// The guide gives each programme its guide icon, else the poster and then
// the backdrop of the film it matches, through the image proxy; now/next
// does too.
func TestGuideArt(t *testing.T) {
	e := newEnv(t)
	_, admin := e.user("root", true)
	_, ann := e.user("ann", false)
	src := e.source(admin, "fakeguide", "artenna", map[string]any{"url": "http://192.0.2.1"})
	setCatalog("artenna", "", source.Catalog{Items: []source.Item{
		{ID: "ch1", Kind: source.KindChannel, Title: "One", Number: 1, EPGID: "one.uk"},
		{ID: "m1", Kind: source.KindMovie, Title: "The Big Film", Year: 2001, Image: "http://192.0.2.1/poster.jpg?token=s3cret"},
	}})
	now := time.Now().Truncate(time.Hour)
	fakeMu.Lock()
	fakeGuides["artenna"] = []source.Programme{
		{EPGID: "one.uk", Title: "Big Film", Year: 2001, Start: now, Stop: now.Add(time.Hour)},
		{EPGID: "one.uk", Title: "Iconic", Icon: "https://dtil.tmsimg.com/p.jpg", Start: now.Add(time.Hour), Stop: now.Add(2 * time.Hour)},
		{EPGID: "one.uk", Title: "The Big Film", Categories: []string{"News"}, Start: now.Add(2 * time.Hour), Stop: now.Add(3 * time.Hour)},
	}
	fakeMu.Unlock()
	e.index()
	defer e.svc.guides.fetchWG.Wait()
	defer e.svc.art.wg.Wait()

	get := func() []Programme {
		t.Helper()
		w := e.do("GET", "/api/v1/guide", ann, nil)
		expect(t, w, http.StatusOK, "")
		assertNoSecrets(t, w.Body.String(), "192.0.2.1", "s3cret", "tmsimg")
		g := decode[Guide](t, w)
		if len(g.Channels) != 1 || len(g.Channels[0].Programmes) != 3 {
			t.Fatalf("guide %+v", g)
		}
		return g.Channels[0].Programmes
	}
	opens := func(path, want string) {
		t.Helper()
		sid, raw, ok := e.svc.img.open(strings.TrimPrefix(path, "/api/v1/images/"))
		if !strings.HasPrefix(path, "/api/v1/images/") || !ok || sid != src || raw != want {
			t.Errorf("%q opens to %q %q %v, want %q", path, sid, raw, ok, want)
		}
	}

	// The titles are read in the background: at first only the icon.
	ps := get()
	opens(ps[1].Image, "https://dtil.tmsimg.com/p.jpg")
	if ps[0].Image != "" || ps[1].Backdrop != "" {
		t.Errorf("first answer %+v", ps)
	}
	e.svc.art.wg.Wait()
	ps = get()
	opens(ps[0].Image, "http://192.0.2.1/poster.jpg?token=s3cret")
	if ps[0].Backdrop != "" || ps[2].Image != "" || ps[2].Backdrop != "" {
		t.Errorf("second answer %+v", ps)
	}
	e.svc.art.wg.Wait()
	ps = get()
	opens(ps[0].Backdrop, "http://192.0.2.1/backdrop.jpg?token=s3cret")

	w := e.do("GET", "/api/v1/channels/"+source.Ref{Source: src, Item: "ch1"}.String()+"/now", ann, nil)
	expect(t, w, http.StatusOK, "")
	nn := decode[NowNext](t, w)
	if nn.Now == nil || nn.Next == nil || nn.Now.Image != ps[0].Image || nn.Now.Backdrop != ps[0].Backdrop || nn.Next.Image != ps[1].Image {
		t.Errorf("now/next %+v", nn)
	}
}
