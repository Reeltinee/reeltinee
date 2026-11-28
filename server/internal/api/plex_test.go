package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	_ "github.com/reeltinee/reeltinee/internal/source/plex"
)

const plexToken = "PlexOwnerTok-9f8e7d6c5b4a"

// fakePlex is a tiny Plex Media Server: one movie section with one movie,
// and its poster, which needs the token.
type fakePlex struct {
	mu        sync.Mutex
	imageHdrs []http.Header
}

func (f *fakePlex) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Plex-Token") != plexToken || strings.Contains(r.URL.RawQuery, plexToken) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/library/sections":
		w.Write([]byte(`{"MediaContainer":{"Directory":[{"key":"1","type":"movie","title":"Movies"}]}}`))
	case "/library/sections/1/all":
		w.Write([]byte(`{"MediaContainer":{"totalSize":1,"Metadata":[{"ratingKey":"101","type":"movie","title":"Heat","year":1995,
			"thumb":"/library/metadata/101/thumb/17","Guid":[{"id":"imdb://tt0113277"},{"id":"tmdb://949"}]}]}}`))
	case "/library/metadata/101":
		w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"101","type":"movie","title":"Heat","year":1995,"summary":"A heist.",
			"thumb":"/library/metadata/101/thumb/17","art":"/library/metadata/101/art/17","viewOffset":60000,"viewCount":1,
			"Guid":[{"id":"imdb://tt0113277"}]}]}}`))
	case "/photo/:/transcode":
		f.mu.Lock()
		f.imageHdrs = append(f.imageHdrs, r.Header.Clone())
		f.mu.Unlock()
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write([]byte("JPEGDATA"))
	default:
		http.NotFound(w, r)
	}
}

// A Plex source end to end: its token is redacted from the admin view,
// its films carry provider IDs, its images come through the image route
// with the token sent to Plex but never to the client, and the owner's
// Plex watch state is not shown as the viewer's.
func TestPlexSource(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	f := &fakePlex{}
	pms := httptest.NewServer(f)
	defer pms.Close()

	w := e.do("POST", "/api/v1/admin/sources", root, map[string]any{"kind": "plex", "name": "Plex",
		"config": map[string]any{"url": pms.URL, "token": plexToken}, "allow_hosts": []string{"127.0.0.1"}})
	expect(t, w, http.StatusCreated, "")
	src := decode[Source](t, w)
	if src.Config["token"] != Redacted || strings.Contains(w.Body.String(), plexToken) {
		t.Fatalf("token not redacted: %s", w.Body.String())
	}
	w = e.do("GET", "/api/v1/admin/sources/"+src.ID, root, nil)
	expect(t, w, http.StatusOK, "")
	if got := decode[Source](t, w); got.Status == nil || got.Status.Identity != "shared" || strings.Contains(w.Body.String(), plexToken) {
		t.Fatalf("source %s", w.Body.String())
	}
	kinds := e.do("GET", "/api/v1/admin/source-kinds", root, nil)
	if !strings.Contains(kinds.Body.String(), `"plex"`) {
		t.Errorf("source kinds %s", kinds.Body.String())
	}

	e.index()
	w = e.do("GET", "/api/v1/movies", root, nil)
	expect(t, w, http.StatusOK, "")
	items := decode[Page](t, w).Items
	if len(items) != 1 || items[0].Title != "Heat" || items[0].ProviderIDs["imdb"] != "tt0113277" || items[0].ProviderIDs["tmdb"] != "949" ||
		!strings.HasPrefix(items[0].Image, "/api/v1/images/") {
		t.Fatalf("movies %s", w.Body.String())
	}

	img := e.do("GET", items[0].Image, root, nil)
	expect(t, img, http.StatusOK, "")
	if img.Body.String() != "JPEGDATA" {
		t.Fatalf("image %q", img.Body.String())
	}
	f.mu.Lock()
	if len(f.imageHdrs) != 1 || f.imageHdrs[0].Get("X-Plex-Token") != plexToken || f.imageHdrs[0].Get("Authorization") != "" {
		t.Errorf("image request headers %v", f.imageHdrs)
	}
	f.mu.Unlock()

	w = e.do("GET", "/api/v1/items/"+items[0].Ref, root, nil)
	expect(t, w, http.StatusOK, "")
	d := decode[Detail](t, w)
	if d.Overview != "A heist." || d.Backdrop == "" || strings.Contains(w.Body.String(), "viewOffset") {
		t.Errorf("detail %s", w.Body.String())
	}
	if d.ResumeSeconds != 0 || d.Played {
		t.Errorf("the owner's Plex state shown as the viewer's: %s", w.Body.String())
	}

	for name, body := range map[string]string{"logs": e.logs.String(), "movies": items[0].Image, "detail": w.Body.String()} {
		if strings.Contains(body, plexToken) {
			t.Errorf("token in %s", name)
		}
	}
}
