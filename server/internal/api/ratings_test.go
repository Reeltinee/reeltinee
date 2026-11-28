package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/ratings"
	"github.com/reeltinee/reeltinee/internal/source"
)

func TestYouTubeID(t *testing.T) {
	for raw, want := range map[string]string{
		"dQw4w9WgXcQ": "dQw4w9WgXcQ",
		" https://www.youtube.com/watch?v=dQw4w9WgXcQ ":                        "dQw4w9WgXcQ",
		"https://youtube.com/watch?v=dQw4w9WgXcQ&t=10s":                        "dQw4w9WgXcQ",
		"https://m.youtube.com/watch?v=dQw4w9WgXcQ":                            "dQw4w9WgXcQ",
		"http://youtu.be/dQw4w9WgXcQ?si=x":                                     "dQw4w9WgXcQ",
		"https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ":                   "dQw4w9WgXcQ",
		"https://www.youtube.com/shorts/dQw4w9WgXcQ":                           "dQw4w9WgXcQ",
		"plugin://plugin.video.youtube/?action=play_video&videoid=dQw4w9WgXcQ": "",
		"https://vimeo.com/123456789":                                          "",
		"https://youtube.com.evil.test/watch?v=dQw4w9WgXcQ":                    "",
		"https://www.youtube.com/watch?v=short":                                "",
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ\"><x":                     "",
		"javascript:alert(1)":                                                  "",
		"":                                                                     "",
	} {
		if got := youtubeID(raw); got != want {
			t.Errorf("youtubeID(%q) = %q, want %q", raw, got, want)
		}
	}
	if got := trailerURL("youtu.be/dQw4w9WgXcQ"); got != "" {
		t.Errorf("schemeless link: %q", got)
	}
	if got := trailerURL("dQw4w9WgXcQ"); got != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Errorf("trailerURL %q", got)
	}
}

// Scores: the source's own in lists, search and detail, with MDBList's
// laid over them where kept; and a detail's trailers.
func TestRatingsAndTrailers(t *testing.T) {
	e := newEnv(t)
	e.svc.ratings = ratings.New(e.st, nil, ratings.Options{})
	_, root := e.user("root", true)
	c := movies(3, "rt")
	c.Items[0].ProviderIDs = source.ProviderIDs{"imdb": "tt0113277"}
	c.Items[0].Ratings = source.Ratings{RTCritic: 80, IMDb: 8.0}
	c.Items[1].Ratings = source.Ratings{RTCritic: 55}
	setCatalog("RT", "", c)
	src := e.source(root, "fake", "RT", map[string]any{"url": "http://192.0.2.1/rt"})
	e.index()
	e.exec(`INSERT INTO external_ratings (key, ratings, fetched_at) VALUES ('imdb:tt0113277', '{"imdb":8.3,"rt_critic":83,"rt_audience":94}', ?)`, time.Now().Unix())
	fakeMu.Lock()
	fakeExtras["rt-m000"] = source.Detail{
		Trailer:       "https://youtu.be/dQw4w9WgXcQ",
		LocalTrailers: []source.Trailer{{ID: "rt-t1", Title: "Trailer", Duration: 150 * time.Second}},
	}
	fakeExtras["rt-m001"] = source.Detail{Trailer: "https://vimeo.com/1"}
	fakeMu.Unlock()
	t.Cleanup(func() {
		fakeMu.Lock()
		delete(fakeExtras, "rt-m000")
		delete(fakeExtras, "rt-m001")
		fakeMu.Unlock()
	})

	heat := Ratings{IMDb: 8.3, RTCritic: 83, RTAudience: 94}
	byTitle := func(items []Item) map[string]*Ratings {
		m := map[string]*Ratings{}
		for _, it := range items {
			m[it.Title] = it.Ratings
		}
		return m
	}
	check := func(what string, got map[string]*Ratings) {
		t.Helper()
		if r := got["rt film 000"]; r == nil || *r != heat {
			t.Errorf("%s: film 000 %+v", what, r)
		}
		if r := got["rt film 001"]; r == nil || *r != (Ratings{RTCritic: 55}) {
			t.Errorf("%s: film 001 %+v", what, r)
		}
		if r := got["rt film 002"]; r != nil {
			t.Errorf("%s: film 002 %+v", what, r)
		}
	}
	w := e.do("GET", "/api/v1/movies", root, nil)
	expect(t, w, http.StatusOK, "")
	check("list", byTitle(decode[Page](t, w).Items))
	w = e.do("GET", "/api/v1/search?q=rt+film", root, nil)
	expect(t, w, http.StatusOK, "")
	check("search", byTitle(decode[Items](t, w).Items))

	w = e.do("GET", "/api/v1/items/"+source.Ref{Source: src, Item: "rt-m000"}.String(), root, nil)
	expect(t, w, http.StatusOK, "")
	d := decode[Detail](t, w)
	if d.Ratings == nil || *d.Ratings != heat {
		t.Errorf("detail ratings %+v", d.Ratings)
	}
	if d.Trailer != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Errorf("trailer %q", d.Trailer)
	}
	want := LocalTrailer{Ref: source.Ref{Source: src, Item: "rt-t1"}.String(), Title: "Trailer", DurationSeconds: 150}
	if len(d.LocalTrailers) != 1 || d.LocalTrailers[0] != want {
		t.Errorf("local trailers %+v", d.LocalTrailers)
	}

	// A trailer link that isn't YouTube is left out.
	w = e.do("GET", "/api/v1/items/"+source.Ref{Source: src, Item: "rt-m001"}.String(), root, nil)
	expect(t, w, http.StatusOK, "")
	if d := decode[Detail](t, w); d.Trailer != "" || d.LocalTrailers != nil {
		t.Errorf("non-YouTube trailer %+v", d)
	}

	// Without the service, the source's scores alone.
	e.svc.ratings = nil
	w = e.do("GET", "/api/v1/movies", root, nil)
	if r := byTitle(decode[Page](t, w).Items)["rt film 000"]; r == nil || *r != (Ratings{IMDb: 8.0, RTCritic: 80}) {
		t.Errorf("no service: %+v", r)
	}
}

// A trailer's ticket keeps no watch state.
func TestTrailerTicket(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	shared := f.playSource(admin, "fakeplay", "films")
	w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": source.Ref{Source: shared, Item: "m1"}.String(),
		"start_ms": 0, "profile": "chrome", "trailer": true})
	expect(t, w, http.StatusCreated, "")
	tk := decode[Ticket](t, w)
	expect(t, f.do("POST", "/api/v1/playback/"+tk.ID+"/progress", ann, map[string]any{"position_ms": 30000, "paused": false}),
		http.StatusNoContent, "")
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
	p, err := f.svc.watch.Get(t.Context(), annID, source.Ref{Source: shared, Item: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	if p != (source.Position{}) {
		t.Errorf("trailer wrote watch state %+v", p)
	}
}
