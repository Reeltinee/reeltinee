package api

import (
	"bytes"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/reeltinee/reeltinee/internal/sports"
)

func TestSportsLogo(t *testing.T) {
	cache := t.TempDir()
	e := newEnvWith(t, func(o *Options) { o.ImageCacheDir, o.ImageCacheBytes = cache, 64<<20 })
	_, ann := e.user("ann", false)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/i/teamlogos/nfl/500/gb.png" {
			http.NotFound(w, r)
			return
		}
		var buf bytes.Buffer
		png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 500, 500)))
		w.Header().Set("Content-Type", "image/png")
		w.Write(buf.Bytes())
	}))
	defer srv.Close()
	e.svc.logos.logos = &sports.Logos{Base: srv.URL, Client: srv.Client()}

	// Members only.
	expect(t, e.do("GET", "/api/v1/sports/logos/nfl/gb.png", "", nil), http.StatusUnauthorized, "")

	w := e.do("GET", "/api/v1/sports/logos/nfl/gb.png", ann, nil)
	expect(t, w, http.StatusOK, "")
	if w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("ETag") == "" {
		t.Errorf("headers %v", w.Header())
	}
	if c, err := png.DecodeConfig(bytes.NewReader(w.Body.Bytes())); err != nil || c.Width != sports.DefaultLogoSize {
		t.Errorf("logo %+v %v", c, err)
	}
	w = e.do("GET", "/api/v1/sports/logos/nfl/gb.png?size=64", ann, nil)
	if c, _ := png.DecodeConfig(bytes.NewReader(w.Body.Bytes())); c.Width != 64 {
		t.Errorf("size 64: %d", c.Width)
	}
	// Asked again: one fetch per size, then the cache.
	n := hits.Load()
	expect(t, e.do("GET", "/api/v1/sports/logos/nfl/gb.png", ann, nil), http.StatusOK, "")
	if hits.Load() != n || n != 2 {
		t.Errorf("fetches %d then %d", n, hits.Load())
	}

	// A logo the CDN lacks: 404 with a placeholder, remembered.
	w = e.do("GET", "/api/v1/sports/logos/nfl/zz.png", ann, nil)
	expect(t, w, http.StatusNotFound, "")
	if w.Header().Get("X-Reeltinee-Placeholder") != "1" || w.Header().Get("Content-Type") != "image/png" {
		t.Errorf("placeholder headers %v", w.Header())
	}
	if _, err := png.Decode(bytes.NewReader(w.Body.Bytes())); err != nil {
		t.Errorf("placeholder: %v", err)
	}
	n = hits.Load()
	expect(t, e.do("GET", "/api/v1/sports/logos/nfl/zz.png", ann, nil), http.StatusNotFound, "")
	if hits.Load() != n {
		t.Error("a failed logo was asked for again at once")
	}

	// What isn't an allowed logo is never fetched.
	n = hits.Load()
	for _, p := range []string{
		"/api/v1/sports/logos/f1/gb.png", "/api/v1/sports/logos/nfl/gb.svg", "/api/v1/sports/logos/nfl/GB.png",
		"/api/v1/sports/logos/nfl/..%2Fx.png", "/api/v1/sports/logos/nfl/a%2Fb.png",
	} {
		if w := e.do("GET", p, ann, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	expect(t, e.do("GET", "/api/v1/sports/logos/nfl/gb.png?size=1000", ann, nil), http.StatusBadRequest, "")
	if hits.Load() != n {
		t.Errorf("fetched %d disallowed logos", hits.Load()-n)
	}
}
