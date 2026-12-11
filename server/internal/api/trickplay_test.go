//go:build unix

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// fakeTrickplay is fakeVersions with sheets: "single" (version "only") has
// 25 thumbnails, every 10 s, 4 across and 3 down, so 3 sheets; "broken"
// fails; the rest have none. A sheet is fetched from sheetURL, and wants
// the key header.
type fakeTrickplay struct{ *fakeVersions }

func init() {
	source.Register("faketrickplay", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "faketrickplay", source.Shared, source.Play)
		if err != nil {
			return nil, err
		}
		return &fakeTrickplay{&fakeVersions{fake: s.(*fake)}}, nil
	})
}

var (
	sheetMu  sync.Mutex
	sheetURL string
)

func (f *fakeTrickplay) Trickplay(_ context.Context, _ source.Viewer, itemID string) (map[string]source.Trickplay, error) {
	switch itemID {
	case "single":
		return map[string]source.Trickplay{"only": {Width: 320, Height: 180, TileWidth: 4, TileHeight: 3, Count: 25, Interval: 10 * time.Second}}, nil
	case "broken":
		return nil, source.ErrUnavailable
	}
	return nil, nil
}

func (f *fakeTrickplay) TrickplaySheet(itemID, versionID string, width, index int) (string, http.Header, error) {
	sheetMu.Lock()
	defer sheetMu.Unlock()
	return sheetURL + "/" + itemID + "/" + versionID + "/" + strconv.Itoa(index) + ".jpg",
		http.Header{"Authorization": {upstreamSecret}}, nil
}

func TestTrickplaySheets(t *testing.T) {
	var seen []string
	var mu sync.Mutex
	sheets := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path)
		mu.Unlock()
		if r.Header.Get("Authorization") != upstreamSecret {
			http.Error(w, "no key", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write([]byte("\xff\xd8sheet" + r.URL.Path))
	}))
	t.Cleanup(sheets.Close)
	sheetMu.Lock()
	sheetURL = sheets.URL
	sheetMu.Unlock()

	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	src := f.playSource(admin, "faketrickplay", "films", strings.TrimPrefix(sheets.URL, "http://"))
	play := func(tok, item string) Ticket {
		t.Helper()
		return f.play(tok, source.Ref{Source: src, Item: item}, "chrome")
	}

	tk := play(ann, "single")
	want := Trickplay{Width: 320, Height: 180, TileWidth: 4, TileHeight: 3, Count: 25, IntervalMs: 10_000, Sheets: 3}
	if tk.Trickplay == nil || *tk.Trickplay != want {
		t.Fatalf("trickplay %+v, want %+v", tk.Trickplay, want)
	}
	path := "/api/v1/playback/" + tk.ID + "/trickplay/"

	w := f.do("GET", path+"1.jpg", ann, nil)
	expect(t, w, http.StatusOK, "")
	if ct := w.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("content type %q", ct)
	}
	if !strings.HasSuffix(w.Body.String(), "/single/only/1.jpg") || w.Header().Get("ETag") == "" ||
		!strings.HasPrefix(w.Header().Get("Cache-Control"), "private, max-age=") {
		t.Errorf("sheet %q, headers %v", w.Body.String(), w.Header())
	}
	// Neither Jellyfin's address nor its key reach the caller.
	if strings.Contains(w.Header().Get("Location"), sheets.URL) || strings.Contains(w.Body.String(), upstreamSecret) {
		t.Error("the source's address or key leaked")
	}
	// A conditional read with the ETag is a 304.
	if w2 := f.get(path+"1.jpg", ann, http.Header{"If-None-Match": {w.Header().Get("ETag")}}); w2.Code != http.StatusNotModified {
		t.Errorf("conditional read: %d", w2.Code)
	}

	// No sign-in, another user's session, a bad or out-of-range index.
	expect(t, f.do("GET", path+"0.jpg", "", nil), http.StatusUnauthorized, "")
	expect(t, f.do("GET", path+"0.jpg", bob, nil), http.StatusGone, "ticket_gone")
	for _, name := range []string{"3.jpg", "-1.jpg", "x.jpg", "1", "1.png"} {
		expect(t, f.do("GET", path+name, ann, nil), http.StatusNotFound, "")
	}
	expect(t, f.do("GET", "/api/v1/playback/nope/trickplay/0.jpg", ann, nil), http.StatusGone, "ticket_gone")

	// An item without sheets, and a source that fails, play without.
	for _, item := range []string{"broken", "plain"} {
		tk := play(ann, item)
		if tk.Trickplay != nil {
			t.Errorf("%s: trickplay %+v", item, tk.Trickplay)
		}
		expect(t, f.do("GET", "/api/v1/playback/"+tk.ID+"/trickplay/0.jpg", ann, nil), http.StatusNotFound, "")
	}
	// A source that isn't a Trickplayer has none.
	plain := f.playSource(admin, "fakeplay", "others")
	tk = f.play(ann, source.Ref{Source: plain, Item: "ep"}, "chrome")
	if tk.Trickplay != nil {
		t.Errorf("fakeplay: trickplay %+v", tk.Trickplay)
	}
	expect(t, f.do("GET", "/api/v1/playback/"+tk.ID+"/trickplay/0.jpg", ann, nil), http.StatusNotFound, "")
}
