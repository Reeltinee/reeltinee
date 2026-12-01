package webui

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/reeltinee/reeltinee/internal/httpapi"
)

const index = `<!doctype html><script type="module" src="/assets/app-abc123.js"></script>`

func testFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":            {Data: []byte(index)},
		"assets/app-abc123.js":  {Data: []byte("console.log(1)")},
		"assets/app-abc123.css": {Data: []byte("body{}")},
		"icons/favicon-32.png":  {Data: []byte("\x89PNG\r\n\x1a\n")},
		"manifest.webmanifest":  {Data: []byte(`{"name":"Reeltinee"}`)},
	}
}

func get(t *testing.T, h http.Handler, method, target string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestServe(t *testing.T) {
	h, err := newCached(testFS())
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		target, body, cache, ctype string
		status                     int
	}{
		{"/", index, cacheRevalidate, "text/html; charset=utf-8", 200},
		{"/index.html", index, cacheRevalidate, "text/html; charset=utf-8", 200},
		// The app's own routes load the app.
		{"/movies/bW92aWU", index, cacheRevalidate, "text/html; charset=utf-8", 200},
		{"/settings/sources?x=1", index, cacheRevalidate, "text/html; charset=utf-8", 200},
		{"/icons", index, cacheRevalidate, "text/html; charset=utf-8", 200},
		{"/../../etc/passwd", index, cacheRevalidate, "text/html; charset=utf-8", 200},
		{"/assets/app-abc123.js", "console.log(1)", cacheImmutable, "text/javascript; charset=utf-8", 200},
		{"/assets/app-abc123.css", "body{}", cacheImmutable, "text/css; charset=utf-8", 200},
		{"/icons/favicon-32.png", "\x89PNG\r\n\x1a\n", cacheRevalidate, "image/png", 200},
		{"/manifest.webmanifest", `{"name":"Reeltinee"}`, cacheRevalidate, "application/manifest+json", 200},
		// A missing build file is a 404, never the app.
		{"/assets/app-old999.js", "not found\n", cacheRevalidate, "text/plain; charset=utf-8", 404},
	}
	for _, c := range cases {
		rec := get(t, h, "GET", c.target, nil)
		if rec.Code != c.status || rec.Body.String() != c.body {
			t.Errorf("%s: %d %q, want %d %q", c.target, rec.Code, rec.Body.String(), c.status, c.body)
		}
		if got := rec.Header().Get("Cache-Control"); got != c.cache {
			t.Errorf("%s: Cache-Control %q, want %q", c.target, got, c.cache)
		}
		if got := rec.Header().Get("Content-Type"); got != c.ctype {
			t.Errorf("%s: Content-Type %q, want %q", c.target, got, c.ctype)
		}
		if rec.Header().Get("Content-Security-Policy") != CSP || rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
			rec.Header().Get("Referrer-Policy") == "" {
			t.Errorf("%s: security headers missing: %v", c.target, rec.Header())
		}
	}
}

func TestCSP(t *testing.T) {
	for _, want := range []string{"script-src 'self' https://www.gstatic.com;", "style-src 'self';", "frame-ancestors 'none'", "object-src 'none'", "base-uri 'none'"} {
		if !strings.Contains(CSP, want) {
			t.Errorf("CSP lacks %q", want)
		}
	}
	if strings.Contains(CSP, "unsafe-inline") || strings.Contains(CSP, "unsafe-eval") {
		t.Error("CSP allows inline or eval")
	}
	// Trailers frame YouTube's privacy-enhanced player, and nothing else.
	for _, csp := range []string{CSP, CSPWithPlayer} {
		if strings.Count(csp, "frame-src") != 1 || !strings.Contains(csp, "frame-src https://www.youtube-nocookie.com;") {
			t.Errorf("frame-src in %q", csp)
		}
	}
}

func TestRevalidate(t *testing.T) {
	h, err := newCached(testFS())
	if err != nil {
		t.Fatal(err)
	}
	first := get(t, h, "GET", "/", nil)
	etag := first.Header().Get("ETag")
	if etag == "" {
		t.Fatal("no ETag")
	}
	if rec := get(t, h, "GET", "/movies", map[string]string{"If-None-Match": etag}); rec.Code != http.StatusNotModified {
		t.Errorf("If-None-Match: %d, want 304", rec.Code)
	}
	if rec := get(t, h, "HEAD", "/", nil); rec.Code != 200 || rec.Body.Len() != 0 {
		t.Errorf("HEAD: %d %q", rec.Code, rec.Body.String())
	}
}

func TestMethods(t *testing.T) {
	h, err := newCached(testFS())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		rec := get(t, h, m, "/movies", nil)
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("%s: %d, Allow %q", m, rec.Code, rec.Header().Get("Allow"))
		}
	}
}

func TestNeverServesAPI(t *testing.T) {
	h, err := newCached(testFS())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/api", "/api/", "/api/v1/nope"} {
		rec := get(t, h, "GET", p, nil)
		var body httpapi.ErrorBody
		if rec.Code != 404 || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Error.Code != "not_found" {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body.String())
		}
	}
}

// The handler sits at "/" beside the API's routes; the mux must accept
// both and send /api/ to the API.
func TestWithAPIRoutes(t *testing.T) {
	h, err := newCached(testFS())
	if err != nil {
		t.Fatal(err)
	}
	s := httpapi.New(nil, slog.New(slog.DiscardHandler), "test")
	s.Handle("/", h)
	if rec := get(t, s, "GET", "/api/v1/server", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"name":"Reeltinee"`) {
		t.Errorf("/api/v1/server: %d %s", rec.Code, rec.Body.String())
	}
	if rec := get(t, s, "GET", "/api/v1/nope", nil); rec.Code != 404 || !strings.Contains(rec.Body.String(), "not_found") {
		t.Errorf("/api/v1/nope: %d %s", rec.Code, rec.Body.String())
	}
	if rec := get(t, s, "GET", "/series", nil); rec.Code != 200 || rec.Body.String() != index {
		t.Errorf("/series: %d %s", rec.Code, rec.Body.String())
	}
}

func TestEmbedded(t *testing.T) {
	h, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	rec := get(t, h, "GET", "/", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<title>Reeltinee</title>") {
		t.Errorf("embedded index: %d %s", rec.Code, rec.Body.String())
	}
}

func TestDir(t *testing.T) {
	dir := t.TempDir()
	if _, err := New(dir); err == nil {
		t.Error("a directory without index.html was accepted")
	}
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	h, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if rec := get(t, h, "GET", "/movies", nil); rec.Body.String() != "v1" {
		t.Errorf("got %q", rec.Body.String())
	}
	// Served from disk: a rebuild shows without a restart.
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := get(t, h, "GET", "/", nil); rec.Body.String() != "v2" {
		t.Errorf("got %q after a rebuild", rec.Body.String())
	}
	if rec := get(t, h, "GET", "/assets", nil); rec.Code != 200 || rec.Body.String() != "v2" {
		t.Errorf("a directory: %d %q", rec.Code, rec.Body.String())
	}
}

// A build with the new player serves its files, lets it compile its
// WebAssembly and start blob: workers, and 404s its missing files; a build
// without it keeps the strict policy.
func TestPlayer(t *testing.T) {
	plain, err := newCached(testFS())
	if err != nil {
		t.Fatal(err)
	}
	fsys := testFS()
	fsys[PlayerEntry] = &fstest.MapFile{Data: []byte("export {}")}
	fsys["webgpu/wgpud/mpeg2.wasm"] = &fstest.MapFile{Data: []byte("\x00asm")}
	with, err := newCached(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if rec := get(t, plain, "GET", "/", nil); rec.Header().Get("Content-Security-Policy") != CSP {
		t.Errorf("CSP without the player: %q", rec.Header().Get("Content-Security-Policy"))
	}
	if rec := get(t, plain, "GET", "/"+PlayerEntry, nil); rec.Code != 404 {
		t.Errorf("player entry without the player: %d", rec.Code)
	}
	for _, target := range []string{"/", "/live/x", "/" + PlayerEntry} {
		if rec := get(t, with, "GET", target, nil); rec.Header().Get("Content-Security-Policy") != CSPWithPlayer {
			t.Errorf("%s CSP: %q", target, rec.Header().Get("Content-Security-Policy"))
		}
	}
	rec := get(t, with, "GET", "/"+PlayerEntry, nil)
	if rec.Code != 200 || rec.Body.String() != "export {}" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/javascript") ||
		rec.Header().Get("Cache-Control") != cacheRevalidate {
		t.Errorf("player entry: %d %v", rec.Code, rec.Header())
	}
	if rec := get(t, with, "GET", "/webgpu/wgpud/mpeg2.wasm", nil); rec.Code != 200 || rec.Header().Get("Content-Type") != "application/wasm" {
		t.Errorf("decoder: %d %v", rec.Code, rec.Header())
	}
	if rec := get(t, with, "GET", "/webgpu/wgpud/gone.wasm", nil); rec.Code != 404 {
		t.Errorf("missing player file: %d", rec.Code)
	}
	for _, want := range []string{"'wasm-unsafe-eval'", "https://www.gstatic.com", "worker-src 'self' blob:", "frame-ancestors 'none'", "object-src 'none'", "img-src 'self' data:;"} {
		if !strings.Contains(CSPWithPlayer, want) {
			t.Errorf("CSPWithPlayer lacks %q", want)
		}
	}
	if strings.Contains(CSPWithPlayer, "unsafe-inline") || strings.Contains(CSPWithPlayer, "'unsafe-eval'") {
		t.Error("CSPWithPlayer allows inline or eval")
	}

	// From disk, the player shows up with a rebuild.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	h, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if rec := get(t, h, "GET", "/", nil); rec.Header().Get("Content-Security-Policy") != CSP {
		t.Error("player CSP without the player on disk")
	}
	if err := os.MkdirAll(filepath.Join(dir, "webgpu"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, PlayerEntry), []byte("export {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := get(t, h, "GET", "/", nil); rec.Header().Get("Content-Security-Policy") != CSPWithPlayer {
		t.Error("no player CSP with the player on disk")
	}
}

func gunzip(t *testing.T, b []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	got, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestGzip(t *testing.T) {
	big := bytes.Repeat([]byte("console.log('hello');\n"), 200)
	fsys := testFS()
	fsys["assets/big.js"] = &fstest.MapFile{Data: big}
	fsys["assets/small.js"] = &fstest.MapFile{Data: []byte("console.log(1)")}
	png := make([]byte, 2048)
	for i := range png {
		png[i] = byte(i)
	}
	fsys["icons/big.png"] = &fstest.MapFile{Data: png}
	h, err := newCached(fsys)
	if err != nil {
		t.Fatal(err)
	}

	gzRec := get(t, h, "GET", "/assets/big.js", map[string]string{"Accept-Encoding": "gzip"})
	if gzRec.Code != 200 || gzRec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("gzip: %d %v", gzRec.Code, gzRec.Header())
	}
	if !strings.Contains(gzRec.Header().Get("Vary"), "Accept-Encoding") {
		t.Errorf("Vary: %q", gzRec.Header().Get("Vary"))
	}
	if got := gzRec.Header().Get("Content-Type"); got != "text/javascript; charset=utf-8" {
		t.Errorf("Content-Type: %q", got)
	}
	gzETag := gzRec.Header().Get("ETag")
	if !strings.HasSuffix(gzETag, `-gz"`) {
		t.Errorf("gzip ETag: %q", gzETag)
	}
	if got := gunzip(t, gzRec.Body.Bytes()); !bytes.Equal(got, big) {
		t.Errorf("gzip body differs: %d bytes", len(got))
	}

	for _, tc := range []struct {
		name string
		hdr  map[string]string
	}{
		{"identity", nil},
		{"q=0", map[string]string{"Accept-Encoding": "gzip;q=0"}},
	} {
		rec := get(t, h, "GET", "/assets/big.js", tc.hdr)
		if rec.Header().Get("Content-Encoding") != "" || !bytes.Equal(rec.Body.Bytes(), big) {
			t.Errorf("%s: %d %v", tc.name, rec.Code, rec.Header())
		}
		if etag := rec.Header().Get("ETag"); etag == gzETag {
			t.Errorf("%s: got the gzip ETag", tc.name)
		}
		if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
			t.Errorf("%s: no Vary", tc.name)
		}
	}

	rangeRec := get(t, h, "GET", "/assets/big.js", map[string]string{
		"Accept-Encoding": "gzip",
		"Range":           "bytes=0-9",
	})
	if rangeRec.Code != http.StatusPartialContent || rangeRec.Header().Get("Content-Encoding") != "" ||
		!bytes.Equal(rangeRec.Body.Bytes(), big[:10]) {
		t.Errorf("range: %d %q %v", rangeRec.Code, rangeRec.Body.String(), rangeRec.Header())
	}

	if rec := get(t, h, "GET", "/assets/big.js", map[string]string{
		"Accept-Encoding": "gzip",
		"If-None-Match":   gzETag,
	}); rec.Code != http.StatusNotModified {
		t.Errorf("If-None-Match gzip ETag: %d", rec.Code)
	}

	for _, target := range []string{"/assets/small.js", "/icons/big.png"} {
		rec := get(t, h, "GET", target, map[string]string{"Accept-Encoding": "gzip"})
		if rec.Header().Get("Content-Encoding") != "" || !bytes.Equal(rec.Body.Bytes(), fsys[strings.TrimPrefix(target, "/")].Data) {
			t.Errorf("%s: %d %v", target, rec.Code, rec.Header())
		}
		if got := rec.Header().Get("ETag"); strings.HasSuffix(got, `-gz"`) {
			t.Errorf("%s: gzip ETag %q", target, got)
		}
	}
}
