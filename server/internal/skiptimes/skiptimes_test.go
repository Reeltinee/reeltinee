package skiptimes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// fakeDB serves one JSON body for every request and counts them.
func fakeDB(t *testing.T, status int, body string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "120")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func client(skip, intro string) *Client {
	return &Client{SkipDBBase: skip, IntroDBBase: intro, HTTP: &http.Client{Timeout: 5 * time.Second}}
}

const skipBody = `{"segments":{
 "intro":{"start_ms":61000,"end_ms":91000,"match":"exact","confidence":0.93},
 "recap":{"start_ms":0,"end_ms":20000,"match":"shifted","confidence":0.4},
 "outro":{"start_ms":2760000,"end_ms":2820000,"match":"shifted","confidence":0.8},
 "preview":{"start_ms":2700000,"end_ms":2760000,"match":"out-of-range","confidence":0.9}}}`

const introBody = `{"intro":{"start_ms":60000,"end_ms":90000,"confidence":0.95,"submission_count":9},
 "recap":{"start_ms":0,"end_ms":15000,"confidence":0.9,"submission_count":4},
 "outro":{"start_ms":2765000,"end_ms":2815000,"confidence":0.9,"submission_count":3}}`

func kinds(segs []Segment) map[source.SegmentKind]Segment {
	out := map[source.SegmentKind]Segment{}
	for _, s := range segs {
		out[s.Kind] = s
	}
	return out
}

// SkipDB's runtime-matched markers come first; IntroDB fills the kinds it
// lacks; nothing uncertain is taken.
func TestLookupTakesOnlyTrustedMarkers(t *testing.T) {
	skip, _ := fakeDB(t, 200, skipBody)
	intro, _ := fakeDB(t, 200, introBody)
	c := client(skip.URL, intro.URL)
	got := kinds(c.Lookup(context.Background(), Query{IMDb: "tt0903747", Season: 1, Episode: 1, Runtime: 2820 * time.Second}))
	if s := got[source.SegmentIntro]; s.Credit != SkipDB || s.Start != 61*time.Second || s.End != 91*time.Second {
		t.Errorf("intro %+v", s)
	}
	if s := got[source.SegmentCredits]; s.Credit != SkipDB || s.Start != 2760*time.Second {
		t.Errorf("credits %+v", s)
	}
	// SkipDB's recap is low confidence: IntroDB's, timed by four people.
	if s := got[source.SegmentRecap]; s.Credit != IntroDB || s.End != 15*time.Second {
		t.Errorf("recap %+v", s)
	}
	// An out-of-range preview is never taken.
	if s, ok := got[source.SegmentPreview]; ok {
		t.Errorf("preview taken: %+v", s)
	}
}

// IntroDB matches no runtime: its credits count only when they end where
// the copy ends, and a marker one person timed doesn't count.
func TestIntroDBCreditsNeedTheCopysEnd(t *testing.T) {
	intro, _ := fakeDB(t, 200, introBody)
	c := client("", intro.URL)
	if got := kinds(c.Lookup(context.Background(), Query{IMDb: "tt0903747", Season: 1, Episode: 2, Runtime: 2820 * time.Second})); got[source.SegmentCredits].Credit != IntroDB {
		t.Errorf("credits ending with the copy not taken: %+v", got)
	}
	if got := kinds(c.Lookup(context.Background(), Query{IMDb: "tt0903747", Season: 1, Episode: 3, Runtime: 3000 * time.Second})); got[source.SegmentCredits].Credit != "" {
		t.Errorf("credits of a longer copy taken: %+v", got)
	}
	if got := kinds(c.Lookup(context.Background(), Query{IMDb: "tt0903747", Season: 1, Episode: 4})); got[source.SegmentCredits].Credit != "" {
		t.Errorf("credits taken with no runtime: %+v", got)
	}
	lone, _ := fakeDB(t, 200, `{"intro":{"start_ms":60000,"end_ms":90000,"confidence":0.99,"submission_count":1}}`)
	if got := client("", lone.URL).Lookup(context.Background(), Query{IMDb: "tt0903747", Season: 1, Episode: 1}); len(got) != 0 {
		t.Errorf("a marker one person timed was taken: %+v", got)
	}
}

// Answers are kept, so a title is asked about once; a rate-limited
// service is left alone for its Retry-After.
func TestLookupCachesAndBacksOff(t *testing.T) {
	skip, n := fakeDB(t, 200, skipBody)
	c := client(skip.URL, "")
	q := Query{IMDb: "tt0903747", Season: 1, Episode: 1, Runtime: 2820 * time.Second}
	for range 3 {
		c.Lookup(context.Background(), q)
	}
	if n.Load() != 1 {
		t.Errorf("%d asks, want 1", n.Load())
	}

	busy, m := fakeDB(t, http.StatusTooManyRequests, `{}`)
	c = client(busy.URL, "")
	c.Lookup(context.Background(), Query{IMDb: "tt0000001", Runtime: time.Hour})
	c.Lookup(context.Background(), Query{IMDb: "tt0000002", Runtime: time.Hour})
	if m.Load() != 1 {
		t.Errorf("%d asks during the backoff, want 1", m.Load())
	}
}

func TestQueryValid(t *testing.T) {
	for _, c := range []struct {
		q  Query
		ok bool
	}{
		{Query{IMDb: "tt0111161"}, true},
		{Query{IMDb: "tt0903747", Season: 1, Episode: 2}, true},
		{Query{IMDb: "tt0903747", Season: 1}, false},
		{Query{IMDb: "nm0000001"}, false},
		{Query{IMDb: "tt12x45678"}, false},
		{Query{}, false},
	} {
		if got := c.q.Valid(); got != c.ok {
			t.Errorf("%+v: valid %v", c.q, got)
		}
	}
}

// A caller whose wait ends gets nothing, and the answer is kept for the
// next.
func TestLookupOutlivesTheCaller(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.Write([]byte(skipBody))
	}))
	t.Cleanup(slow.Close)
	c := client(slow.URL, "")
	q := Query{IMDb: "tt0903747", Season: 1, Episode: 1, Runtime: 2820 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if got := c.Lookup(ctx, q); got != nil {
		t.Errorf("got %+v before the answer", got)
	}
	time.Sleep(500 * time.Millisecond)
	if got := c.Lookup(context.Background(), q); len(got) == 0 {
		t.Error("the late answer wasn't kept")
	}
}
