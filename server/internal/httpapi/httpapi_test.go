package httpapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

func newServer(t *testing.T) *Server {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
}

func do(s http.Handler, method, path, body string) *httptest.ResponseRecorder {
	return doWithHeader(s, method, path, body, nil)
}

func doWithHeader(s http.Handler, method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	s.ServeHTTP(w, req)
	return w
}

func TestHealthz(t *testing.T) {
	w := do(newServer(t), "GET", "/healthz", "")
	if w.Code != 200 || w.Body.String() != "ok\n" {
		t.Errorf("%d %q", w.Code, w.Body)
	}
}

func TestServerInfo(t *testing.T) {
	w := do(newServer(t), "GET", "/api/v1/server", "")
	var info ServerInfo
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || info.Name != "Reeltinee" || info.Version != "test" || info.APIVersion != "1" {
		t.Errorf("%d %+v", w.Code, info)
	}
	if w.Header().Get("X-Request-Id") == "" {
		t.Error("no request ID")
	}
	// capabilities is always a list, empty until a feature is switched on
	// (server/docs/profiles.md).
	if !strings.Contains(w.Body.String(), `"capabilities":[]`) {
		t.Errorf("capabilities missing or not an empty list: %s", w.Body)
	}
}

func TestUnknownAPIPathIsJSON404(t *testing.T) {
	w := do(newServer(t), "GET", "/api/v1/nope", "")
	var b ErrorBody
	if w.Code != 404 || json.Unmarshal(w.Body.Bytes(), &b) != nil || b.Error.Code != "not_found" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestPanicIs500(t *testing.T) {
	s := newServer(t)
	s.HandleFunc("GET /api/v1/boom", func(http.ResponseWriter, *http.Request) { panic("boom") })
	w := do(s, "GET", "/api/v1/boom", "")
	if w.Code != 500 || !strings.Contains(w.Body.String(), `"internal"`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestDecodeJSON(t *testing.T) {
	type req struct{ Name string }
	for body, want := range map[string]int{
		`{"Name":"a"}`:                         200,
		`{"Name":"a","x":1}`:                   400,
		`not json`:                             400,
		`"` + strings.Repeat("a", 2<<20) + `"`: 413,
	} {
		w := httptest.NewRecorder()
		var v req
		ok := DecodeJSON(w, httptest.NewRequest("POST", "/", strings.NewReader(body)), &v)
		if got := map[bool]int{true: 200, false: w.Code}[ok]; got != want {
			t.Errorf("%.20s: %d, want %d", body, got, want)
		}
	}
}

func TestJSONGzip(t *testing.T) {
	s := newServer(t)
	plain := do(s, "GET", "/api/v1/server", "")
	if plain.Code != 200 || plain.Header().Get("Content-Encoding") != "" {
		t.Fatalf("identity: %d %v", plain.Code, plain.Header())
	}

	w := doWithHeader(s, "GET", "/api/v1/server", "", map[string]string{"Accept-Encoding": "gzip"})
	if w.Code != 200 || w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("gzip: %d %v", w.Code, w.Header())
	}
	if !strings.Contains(w.Header().Get("Vary"), "Accept-Encoding") {
		t.Errorf("Vary: %q", w.Header().Get("Vary"))
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if err := zr.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, plain.Body.Bytes()) {
		t.Errorf("gzip body %s, want %s", body, plain.Body)
	}
	var info ServerInfo
	if err := json.Unmarshal(body, &info); err != nil || info.Name != "Reeltinee" || info.Version != "test" {
		t.Errorf("%v %+v", err, info)
	}
}

func TestNonJSONNotGzipped(t *testing.T) {
	w := doWithHeader(newServer(t), "GET", "/healthz", "", map[string]string{"Accept-Encoding": "gzip"})
	if w.Code != 200 || w.Header().Get("Content-Encoding") != "" || w.Body.String() != "ok\n" {
		t.Errorf("%d %q %v", w.Code, w.Body, w.Header())
	}
}

func TestGzipFlush(t *testing.T) {
	s := newServer(t)
	var flushErr error
	s.HandleFunc("GET /api/v1/flush", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":true}`))
		flushErr = http.NewResponseController(w).Flush()
	})
	w := doWithHeader(s, "GET", "/api/v1/flush", "", map[string]string{"Accept-Encoding": "gzip"})
	if flushErr != nil {
		t.Errorf("flush: %v", flushErr)
	}
	if !w.Flushed || w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("not flushed or not gzipped: %v", w.Header())
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"ok":true}` {
		t.Errorf("body %q", body)
	}
}

// /readyz follows Ready: 503 draining once the server shuts down, while
// /healthz (liveness) stays 200.
func TestReadyz(t *testing.T) {
	s := newServer(t)
	if w := do(s, "GET", "/readyz", ""); w.Code != 200 || w.Body.String() != "ok\n" {
		t.Errorf("no Ready: %d %q", w.Code, w.Body)
	}
	ready := true
	s.Ready = func() bool { return ready }
	if w := do(s, "GET", "/readyz", ""); w.Code != 200 {
		t.Errorf("ready: %d %q", w.Code, w.Body)
	}
	ready = false
	if w := do(s, "GET", "/readyz", ""); w.Code != 503 || !strings.Contains(w.Body.String(), `"draining"`) {
		t.Errorf("draining: %d %q", w.Code, w.Body)
	}
	if w := do(s, "GET", "/healthz", ""); w.Code != 200 {
		t.Errorf("healthz while draining: %d %q", w.Code, w.Body)
	}
}

// A database that stops answering fails /readyz on either backend; it fails
// /healthz (liveness) only on SQLite, where it is the server's own file. A
// Postgres failover must not restart every server.
func TestHealthWithDatabaseDown(t *testing.T) {
	s := newServer(t)
	s.Store.R.Close()
	if w := do(s, "GET", "/readyz", ""); w.Code != 503 || !strings.Contains(w.Body.String(), `"unhealthy"`) {
		t.Errorf("readyz with the database down: %d %q", w.Code, w.Body)
	}
	want := 503
	if storetest.Postgres() {
		want = 200
	}
	if w := do(s, "GET", "/healthz", ""); w.Code != want {
		t.Errorf("healthz with the database down: %d, want %d", w.Code, want)
	}
}
