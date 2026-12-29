package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// imageEnv is a scope env with an image cache and a source T, which the
// kid may not see, whose images come from a counting upstream.
type imageEnv struct {
	*scopeEnv
	tid  string
	up   *httptest.Server
	hits *atomic.Int32
}

func newImageEnv(t *testing.T, h http.HandlerFunc) *imageEnv {
	t.Helper()
	e := &imageEnv{scopeEnv: newScopeEnv(t)}
	if h == nil {
		h = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte("PNG" + r.URL.Path))
		}
	}
	e.up, e.hits = countingServer(t, h)
	w := e.do("POST", "/api/v1/admin/sources", e.root, map[string]any{"kind": "fake", "name": "T",
		"config": map[string]any{"url": e.up.URL + "/"}, "allow_hosts": []string{"127.0.0.1"}})
	expect(t, w, http.StatusCreated, "")
	e.tid = decode[Source](t, w).ID
	cache, err := openImageCache(filepath.Join(t.TempDir(), "images"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.img.cache = cache
	return e
}

func (e *imageEnv) get(token, name string, hdr ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequest("GET", e.svc.img.path(e.tid, e.up.URL+name), nil)
	r.Header.Set("Authorization", "Bearer "+token)
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	e.api.ServeHTTP(w, r)
	return w
}

// maxAge is the response's Cache-Control max-age in seconds, which must
// be private.
func maxAge(t *testing.T, w *httptest.ResponseRecorder) int {
	t.Helper()
	v, ok := strings.CutPrefix(w.Header().Get("Cache-Control"), "private, max-age=")
	n, err := strconv.Atoi(v)
	if !ok || err != nil {
		t.Fatalf("Cache-Control %q", w.Header().Get("Cache-Control"))
	}
	return n
}

// A cached image is fetched once, whoever asks, and still only sent to
// those who may see its source.
func TestImageCache(t *testing.T) {
	e := newImageEnv(t, nil)
	first := e.get(e.adult, "/x.png")
	expect(t, first, http.StatusOK, "")
	for _, tok := range []string{e.adult, e.root} {
		w := e.get(tok, "/x.png")
		expect(t, w, http.StatusOK, "")
		if w.Body.String() != "PNG/x.png" || w.Header().Get("Content-Type") != "image/png" ||
			w.Header().Get("Content-Length") != "9" || w.Header().Get("ETag") != first.Header().Get("ETag") {
			t.Errorf("cached image %q, headers %v", w.Body.String(), w.Header())
		}
	}
	expect(t, e.get(e.kid, "/x.png"), http.StatusNotFound, "not_found")
	if n := e.hits.Load(); n != 1 {
		t.Errorf("%d upstream requests, want 1", n)
	}
	// Another image is another entry, and one source's entry isn't another's.
	expect(t, e.get(e.adult, "/y.png"), http.StatusOK, "")
	expect(t, e.do("GET", e.svc.img.path(e.a, e.up.URL+"/x.png"), e.adult, nil), http.StatusBadGateway, "image_unavailable")
	if n := e.hits.Load(); n != 2 {
		t.Errorf("%d upstream requests, want 2", n)
	}
	// A hit needs no fetch slot.
	for range imagePerUser {
		rel, err := e.svc.img.acquire(t.Context(), e.adultID)
		if err != nil {
			t.Fatal(err)
		}
		defer rel()
	}
	expect(t, e.get(e.adult, "/x.png"), http.StatusOK, "")
}

func TestImageETag(t *testing.T) {
	e := newImageEnv(t, nil)
	w := e.get(e.adult, "/x.png")
	expect(t, w, http.StatusOK, "")
	etag := w.Header().Get("ETag")
	if age := maxAge(t, w); len(etag) != 34 || etag[0] != '"' || age < 604700 || age > 604800 {
		t.Fatalf("headers %v", w.Header())
	}
	for _, inm := range []string{etag, `"other", W/` + etag, "*"} {
		w = e.get(e.adult, "/x.png", "If-None-Match", inm)
		if w.Code != http.StatusNotModified || w.Body.Len() != 0 || w.Header().Get("ETag") != etag || maxAge(t, w) < 604700 {
			t.Errorf("If-None-Match %s: %d %q, headers %v", inm, w.Code, w.Body.String(), w.Header())
		}
	}
	expect(t, e.get(e.adult, "/x.png", "If-None-Match", `"other"`), http.StatusOK, "")
	// Knowing the ETag doesn't get past the access check.
	expect(t, e.get(e.kid, "/x.png", "If-None-Match", etag), http.StatusNotFound, "not_found")
	if n := e.hits.Load(); n != 1 {
		t.Errorf("%d upstream requests, want 1", n)
	}
}

// Requests for an image that isn't cached share one upstream request.
func TestImageFetchShared(t *testing.T) {
	release := make(chan struct{})
	e := newImageEnv(t, func(w http.ResponseWriter, r *http.Request) {
		<-release
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte("PNG"))
	})
	const n = 12
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			tok := e.adult
			if i%2 == 1 {
				tok = e.root
			}
			codes[i] = e.get(tok, "/x.png").Code
		})
	}
	key := imageKey(e.tid, e.up.URL+"/x.png")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		e.svc.img.mu.Lock()
		f := e.svc.img.flights[key]
		waiting := f != nil && f.waiters == n
		e.svc.img.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the requests never all waited on one fetch")
		}
	}
	close(release)
	wg.Wait()
	for i, c := range codes {
		if c != http.StatusOK {
			t.Errorf("request %d: status %d", i, c)
		}
	}
	if n := e.hits.Load(); n != 1 {
		t.Errorf("%d upstream requests, want 1", n)
	}
	e.svc.img.mu.Lock()
	if len(e.svc.img.flights) != 0 || len(e.svc.img.users) != 0 {
		t.Errorf("left %d flights, %d users", len(e.svc.img.flights), len(e.svc.img.users))
	}
	e.svc.img.mu.Unlock()
}

// An entry older than imageTTL is fetched again.
func TestImageCacheExpiry(t *testing.T) {
	e := newImageEnv(t, nil)
	expect(t, e.get(e.adult, "/x.png"), http.StatusOK, "")
	c := e.svc.img.cache
	key := imageKey(e.tid, e.up.URL+"/x.png")
	c.mu.Lock()
	c.entries[key].stored = time.Now().Add(-imageTTL + time.Hour + time.Minute)
	c.mu.Unlock()
	w := e.get(e.adult, "/x.png")
	// Browsers keep it only for as long as the cache will.
	if age := maxAge(t, w); w.Code != http.StatusOK || age < 3600 || age > 3660 {
		t.Errorf("aging entry: %d, %v", w.Code, w.Header())
	}
	if n := e.hits.Load(); n != 1 {
		t.Fatalf("%d upstream requests, want 1", n)
	}
	c.mu.Lock()
	c.entries[key].stored = time.Now().Add(-imageTTL - time.Minute)
	c.mu.Unlock()
	w = e.get(e.adult, "/x.png")
	if w.Code != http.StatusOK || w.Body.String() != "PNG/x.png" || maxAge(t, w) < 604700 {
		t.Errorf("expired entry: %d %q, %v", w.Code, w.Body.String(), w.Header())
	}
	expect(t, e.get(e.adult, "/x.png"), http.StatusOK, "")
	if n := e.hits.Load(); n != 2 {
		t.Errorf("%d upstream requests, want 2", n)
	}
}

// The cache stays under its cap by deleting what was used longest ago,
// and finds its files again after a restart.
func TestImageCacheEviction(t *testing.T) {
	dir := t.TempDir()
	c, err := openImageCache(dir, 4096)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.Repeat([]byte{1}, 1000)
	put := func(c *imageCache, key string) {
		t.Helper()
		if err := c.put(key, newCachedImage(body, "image/png")); err != nil {
			t.Fatal(err)
		}
	}
	has := func(c *imageCache, key string) bool {
		img, ok := c.get(key)
		if ok {
			img.file.Close()
		}
		return ok
	}
	for _, key := range []string{"a", "b", "c"} {
		put(c, key)
		time.Sleep(2 * time.Millisecond)
	}
	if !has(c, "a") { // now b is the one used longest ago
		t.Fatal("a missing under the cap")
	}
	put(c, "d")
	put(c, "e")
	if has(c, "b") || !has(c, "a") || !has(c, "d") || !has(c, "e") {
		t.Errorf("kept %v, want b (and c) gone", c.entries)
	}
	if c.size > c.max {
		t.Errorf("size %d over the cap %d", c.size, c.max)
	}
	des, _ := os.ReadDir(dir)
	if len(des) != len(c.entries) {
		t.Errorf("%d files for %d entries", len(des), len(c.entries))
	}
	// One image bigger than the whole cache isn't kept.
	if err := c.put("big", newCachedImage(make([]byte, 5000), "image/png")); err != nil || has(c, "big") {
		t.Errorf("oversize image kept (err %v)", err)
	}

	os.WriteFile(filepath.Join(dir, imageTmp+"1"), body, 0o600)
	os.WriteFile(filepath.Join(dir, "bad"), []byte("no header"), 0o600)
	c2, err := openImageCache(dir, 4096)
	if err != nil {
		t.Fatal(err)
	}
	img, ok := c2.get("a")
	if !ok || img.size != 1000 || img.contentType != "image/png" || img.etag != newCachedImage(body, "").etag {
		t.Fatalf("after reopening: %+v, %v", img, ok)
	}
	img.file.Close()
	if has(c2, "bad") || has(c2, imageTmp+"1") {
		t.Error("a broken or temporary file served")
	}
	if _, err := os.Stat(filepath.Join(dir, "bad")); !os.IsNotExist(err) {
		t.Errorf("broken file left: %v", err)
	}
}

// An extra guide's logos share one strict guard and client, so their
// connections are reused rather than a transport made per logo.
func TestGuideImagesClientMadeOnce(t *testing.T) {
	s := &Service{}
	g1, c1 := s.guideImages()
	g2, c2 := s.guideImages()
	if g1 != g2 || c1 != c2 {
		t.Fatal("guideImages made a second guard or client")
	}
	if !g1.strict || g1.maxRedirects != 3 || !g1.ownHeaders {
		t.Fatalf("guide image guard = %+v, want strict, 3 redirects, own headers", g1)
	}
}

// fakeSized scales its images the way Jellyfin does, by a maxWidth query.
type fakeSized struct{ *fake }

func (f fakeSized) ImageWidth(raw string, width int) string {
	return raw + "?maxWidth=" + strconv.Itoa(width)
}

func init() {
	source.Register("fakesized", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakesized", source.Shared)
		if err != nil {
			return nil, err
		}
		return fakeSized{s.(*fake)}, nil
	})
}

func TestImageWidthSteps(t *testing.T) {
	for q, want := range map[string]int{"": 0, "x": 0, "-5": 0, "0": 0, "1": 160, "160": 160, "161": 240, "700": 960, "1280": 1280, "1281": 0, "9999": 0} {
		if got := imageWidth(q); got != want {
			t.Errorf("imageWidth(%q) = %d, want %d", q, got, want)
		}
	}
}

// ?w= asks a source that scales its images for the next step up, each size
// its own cache entry; a source that can't scale sends the image as named.
func TestImageWidth(t *testing.T) {
	e := newImageEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte("PNG" + r.URL.RequestURI()))
	})
	sized := e.do("POST", "/api/v1/admin/sources", e.root, map[string]any{"kind": "fakesized", "name": "S",
		"config": map[string]any{"url": e.up.URL + "/"}, "allow_hosts": []string{"127.0.0.1"}})
	expect(t, sized, http.StatusCreated, "")
	sid := decode[Source](t, sized).ID
	get := func(id, w string) string {
		t.Helper()
		r := httptest.NewRequest("GET", e.svc.img.path(id, e.up.URL+"/p.jpg")+w, nil)
		r.Header.Set("Authorization", "Bearer "+e.adult)
		rec := httptest.NewRecorder()
		e.api.ServeHTTP(rec, r)
		expect(t, rec, http.StatusOK, "")
		return rec.Body.String()
	}
	for w, want := range map[string]string{"": "PNG/p.jpg", "?w=200": "PNG/p.jpg?maxWidth=240", "?w=640": "PNG/p.jpg?maxWidth=640", "?w=4000": "PNG/p.jpg"} {
		if got := get(sid, w); got != want {
			t.Errorf("%q: %q, want %q", w, got, want)
		}
	}
	// Asked again, each size comes from the cache.
	get(sid, "?w=240")
	if n := e.hits.Load(); n != 3 {
		t.Errorf("%d upstream requests, want 3", n)
	}
	if got := get(e.tid, "?w=200"); got != "PNG/p.jpg" {
		t.Errorf("a source that can't scale: %q", got)
	}
}
