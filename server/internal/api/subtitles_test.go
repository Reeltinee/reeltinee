package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// fakeSubtitles is a shared source whose server searches subtitle
// providers: item "nope" is one the viewer can't see, "down" fails, and
// "pm-m000" has results.
type fakeSubtitles struct{ *fake }

// fakeSubtitleCalls records the calls made, as "search item lang as user".
var (
	fakeSubtitleMu    sync.Mutex
	fakeSubtitleCalls []string
)

func subtitleCalls() []string {
	fakeSubtitleMu.Lock()
	defer fakeSubtitleMu.Unlock()
	return slices.Clone(fakeSubtitleCalls)
}

func init() {
	source.Register("fakesubtitles", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakesubtitles", source.Shared)
		if err != nil {
			return nil, err
		}
		return &fakeSubtitles{s.(*fake)}, nil
	})
}

func (f *fakeSubtitles) SearchSubtitles(_ context.Context, v source.Viewer, itemID, language string) ([]source.RemoteSubtitle, error) {
	fakeSubtitleMu.Lock()
	fakeSubtitleCalls = append(fakeSubtitleCalls, fmt.Sprintf("search %s %s as %s", itemID, language, v.UserID))
	fakeSubtitleMu.Unlock()
	switch itemID {
	case "nope":
		return nil, source.ErrNotFound
	case "down":
		return nil, fmt.Errorf("GET http://u:pw@192.0.2.1/x?token=s3cret: %w", source.ErrUnavailable)
	case "none-m000":
		return nil, nil
	}
	return []source.RemoteSubtitle{{ID: "p/1", Name: "Heat.1995", Provider: "OpenSubtitles", Format: "srt", Downloads: 12, HashMatch: true}}, nil
}

func (f *fakeSubtitles) DownloadSubtitle(_ context.Context, v source.Viewer, itemID, subtitleID string) error {
	fakeSubtitleMu.Lock()
	fakeSubtitleCalls = append(fakeSubtitleCalls, fmt.Sprintf("download %s %s as %s", itemID, subtitleID, v.UserID))
	fakeSubtitleMu.Unlock()
	if itemID == "nope" {
		return source.ErrNotFound
	}
	return nil
}

func TestSubtitleSearchAndDownload(t *testing.T) {
	e := newEnv(t)
	// The limit has its own test.
	e.svc.subtitles.burst = 1000
	_, root := e.user("root", true)
	annID, ann := e.user("ann", false)
	kidID, kid := e.user("kid", false)
	setCatalog("subs", "", movies(1, "pm"))
	setCatalog("plain", "", movies(1, "pl"))
	subs := e.source(root, "fakesubtitles", "subs", map[string]any{"url": "http://192.0.2.1/s"})
	plain := e.source(root, "fake", "plain", map[string]any{"url": "http://192.0.2.1/p"})
	// kid sees only the plain source.
	g := e.do("POST", "/api/v1/admin/groups", root, map[string]any{"name": "kids", "policy": map[string]any{"sources": []string{plain}}})
	expect(t, g, http.StatusCreated, "")
	expect(t, e.do("PUT", "/api/v1/admin/groups/"+decode[Group](t, g).ID+"/members/"+kidID, root, nil), http.StatusOK, "")
	e.index()
	ref := func(src, item string) string { return source.Ref{Source: src, Item: item}.String() }
	search := func(tok, r, q string) *httptest.ResponseRecorder {
		return e.do("GET", "/api/v1/items/"+r+"/subtitles/search"+q, tok, nil)
	}

	// Results carry the name, provider, format, downloads and hash match, as the viewer.
	w := search(ann, ref(subs, "pm-m000"), "?language=ENG")
	expect(t, w, http.StatusOK, "")
	got := decode[SubtitleResults](t, w).Subtitles
	if len(got) != 1 || got[0] != (SubtitleResult{ID: "p/1", Name: "Heat.1995", Provider: "OpenSubtitles", Format: "srt", Downloads: 12, HashMatch: true}) {
		t.Errorf("results %+v", got)
	}
	if want := "search pm-m000 eng as " + annID; !slices.Contains(subtitleCalls(), want) {
		t.Errorf("calls %v, want %q", subtitleCalls(), want)
	}
	// No provider: an empty list, not null.
	if w := search(ann, ref(subs, "none-m000"), "?language=eng"); w.Code != 200 || !contains(w.Body.String(), `"subtitles":[`) {
		t.Errorf("no results: %d %s", w.Code, w.Body.String())
	}

	// The detail offers it for films of such a source, and not for the others.
	if d := decode[Detail](t, e.do("GET", "/api/v1/items/"+ref(subs, "pm-m000"), ann, nil)); !d.SubtitleSearch {
		t.Error("subtitle_search is off for a film of a searchable source")
	}
	if d := decode[Detail](t, e.do("GET", "/api/v1/items/"+ref(plain, "pl-m000"), root, nil)); d.SubtitleSearch {
		t.Error("subtitle_search is on for a source that can't search")
	}

	// Download is a 204, as the viewer, and the ID is passed through whole.
	expect(t, e.do("POST", "/api/v1/items/"+ref(subs, "pm-m000")+"/subtitles/p%2F1", ann, nil), http.StatusNoContent, "")
	if want := "download pm-m000 p/1 as " + annID; !slices.Contains(subtitleCalls(), want) {
		t.Errorf("calls %v, want %q", subtitleCalls(), want)
	}

	// Bad input.
	for _, q := range []string{"", "?language=", "?language=english", "?language=e", "?language=en/x"} {
		expect(t, search(ann, ref(subs, "pm-m000"), q), http.StatusBadRequest, "bad_request")
	}
	expect(t, e.do("POST", "/api/v1/items/"+ref(subs, "pm-m000")+"/subtitles/"+url.PathEscape("a\x00b"), ann, nil), http.StatusBadRequest, "bad_request")
	expect(t, e.do("POST", "/api/v1/items/"+ref(subs, "pm-m000")+"/subtitles/"+strings.Repeat("x", maxSubtitleID+1), ann, nil), http.StatusBadRequest, "bad_request")

	// Not Jellyfin-like, not found, a source that is down, malformed ref, no sign-in.
	expect(t, search(root, ref(plain, "pl-m000"), "?language=eng"), http.StatusNotFound, "subtitle_search_unavailable")
	expect(t, e.do("POST", "/api/v1/items/"+ref(plain, "pl-m000")+"/subtitles/x", root, nil), http.StatusNotFound, "subtitle_search_unavailable")
	expect(t, search(ann, ref(subs, "nope"), "?language=eng"), http.StatusNotFound, "not_found")
	expect(t, e.do("POST", "/api/v1/items/"+ref(subs, "nope")+"/subtitles/x", ann, nil), http.StatusNotFound, "not_found")
	w = search(ann, ref(subs, "down"), "?language=eng")
	expect(t, w, http.StatusBadGateway, "source_unavailable")
	if contains(w.Body.String(), "s3cret") {
		t.Errorf("source error leaked: %s", w.Body.String())
	}
	expect(t, search(ann, "garbage", "?language=eng"), http.StatusNotFound, "not_found")
	expect(t, search("", ref(subs, "pm-m000"), "?language=eng"), http.StatusUnauthorized, "")

	// A source the viewer's policy hides is a plain 404, for both calls.
	expect(t, search(kid, ref(subs, "pm-m000"), "?language=eng"), http.StatusNotFound, "not_found")
	expect(t, e.do("POST", "/api/v1/items/"+ref(subs, "pm-m000")+"/subtitles/x", kid, nil), http.StatusNotFound, "not_found")
}

// Searching and downloading share a limit for each user: 10 a minute.
func TestSubtitleRateLimit(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	_, ann := e.user("ann", false)
	_, bob := e.user("bob", false)
	setCatalog("subs", "", movies(1, "pm"))
	subs := e.source(root, "fakesubtitles", "subs", map[string]any{"url": "http://192.0.2.1/s"})
	e.index()
	now := time.Now()
	e.svc.subtitles.now = func() time.Time { return now }
	path := "/api/v1/items/" + source.Ref{Source: subs, Item: "pm-m000"}.String() + "/subtitles/"
	for i := range subtitleBurst {
		tok := ann
		method, p := "GET", path+"search?language=eng"
		if i%2 == 1 {
			method, p = "POST", path+"x"
		}
		if w := e.do(method, p, tok, nil); w.Code != 200 && w.Code != 204 {
			t.Fatalf("request %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	w := e.do("GET", path+"search?language=eng", ann, nil)
	expect(t, w, http.StatusTooManyRequests, "rate_limited")
	if w.Header().Get("Retry-After") != "6" {
		t.Errorf("Retry-After %q", w.Header().Get("Retry-After"))
	}
	// Another user has their own bucket, and ann gets one back every 6 seconds.
	expect(t, e.do("GET", path+"search?language=eng", bob, nil), http.StatusOK, "")
	now = now.Add(subtitleEvery)
	expect(t, e.do("GET", path+"search?language=eng", ann, nil), http.StatusOK, "")
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
