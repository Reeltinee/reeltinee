package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/config"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

func TestMain(m *testing.M) {
	// Real parameters take a second per hash under the race detector.
	passwordParams = argonParams{memory: 64, time: 1, threads: 1}
	os.Exit(m.Run())
}

// clock is a settable time source.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// syncBuffer collects log output from concurrent handlers.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// env is a server with auth registered, on a temporary database.
type env struct {
	t     *testing.T
	st    *store.Store
	svc   *Service
	api   *httpapi.Server
	clock *clock
	logs  *syncBuffer
	path  string // the database's, for replica
	edit  []func(*config.Config)
}

func newEnv(t *testing.T, edit ...func(*config.Config)) *env {
	t.Helper()
	return buildEnv(t, newClock(), edit...)
}

func buildEnv(t *testing.T, c *clock, edit ...func(*config.Config)) *env {
	t.Helper()
	return serveEnv(t, c, storetest.Path(t), edit...)
}

// replica is another server on e's Postgres database, as a cluster runs
// them. A server writes on one connection, so only between two can one
// write meet another half done. On SQLite, which has one server, it is e.
func (e *env) replica() *env {
	e.t.Helper()
	if !storetest.Postgres() {
		return e
	}
	return serveEnv(e.t, e.clock, e.path, e.edit...)
}

func serveEnv(t *testing.T, c *clock, path string, edit ...func(*config.Config)) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg, err := config.Load(func(k string) string {
		return map[string]string{"REELTINEE_BASE_URL": "https://reeltinee.test"}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range edit {
		f(&cfg)
	}
	logs := &syncBuffer{}
	storetest.ErrorLogs(t, logs)
	log := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	key := bytes.Repeat([]byte{7}, KeySize)
	svc, err := New(st, log, Options{Config: cfg, Key: key, Now: c.Now})
	if err != nil {
		t.Fatal(err)
	}
	api := httpapi.New(st, log, "test")
	svc.Register(api)
	// Routes only tests use, to exercise the middleware.
	api.Handle("POST /api/v1/test/admin", svc.RequireAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpapi.JSON(w, 200, map[string]string{"user": UserFrom(r.Context()).Username})
	})))
	api.Handle("GET /api/v1/test/user", svc.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpapi.JSON(w, 200, map[string]string{"user": UserFrom(r.Context()).Username})
	})))
	return &env{t: t, st: st, svc: svc, api: api, clock: c, logs: logs, path: path, edit: edit}
}

// req is one request to the server.
type req struct {
	method, path string
	body         any // marshalled as JSON unless a string
	bearer       string
	cookies      []*http.Cookie
	header       map[string]string
	addr         string
	host         string          // the Host header, if set
	ctx          context.Context // the request's, if set
}

func (e *env) do(r req) *httptest.ResponseRecorder {
	e.t.Helper()
	var body io.Reader
	switch b := r.body.(type) {
	case nil:
	case string:
		body = strings.NewReader(b)
	default:
		j, err := json.Marshal(b)
		if err != nil {
			e.t.Fatal(err)
		}
		body = bytes.NewReader(j)
	}
	hr := httptest.NewRequest(r.method, r.path, body)
	hr.RemoteAddr = "192.0.2.1:4321"
	if r.host != "" {
		hr.Host = r.host
	}
	if r.addr != "" {
		hr.RemoteAddr = r.addr + ":4321"
	}
	if r.bearer != "" {
		hr.Header.Set("Authorization", "Bearer "+r.bearer)
	}
	for _, c := range r.cookies {
		hr.AddCookie(c)
	}
	for k, v := range r.header {
		hr.Header.Set(k, v)
	}
	if r.ctx != nil {
		hr = hr.WithContext(r.ctx)
	}
	w := httptest.NewRecorder()
	e.api.ServeHTTP(w, hr)
	return w
}

// user creates a local user.
func (e *env) user(name, password string, admin bool) string {
	e.t.Helper()
	uid := id.New()
	ctx := context.Background()
	if _, err := e.st.W.ExecContext(ctx, `INSERT INTO users (id, username, is_admin) VALUES (?, ?, ?)`, uid, name, admin); err != nil {
		e.t.Fatal(err)
	}
	if err := store.AddLoginHousehold(ctx, e.st.W, uid, name); err != nil {
		e.t.Fatal(err)
	}
	hash, err := HashPassword(ctx, password)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.st.W.ExecContext(ctx, `INSERT INTO passwords (user_id, hash, updated_at) VALUES (?, ?, 0)`, uid, hash); err != nil {
		e.t.Fatal(err)
	}
	return uid
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.st.W.ExecContext(context.Background(), q, args...); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

func (e *env) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.st.R.QueryRowContext(context.Background(), q, args...).Scan(&n); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	return n
}

// login signs in with a password and returns the tokens.
func (e *env) login(name, password string) TokenResponse {
	e.t.Helper()
	w := e.do(req{method: "POST", path: "/api/v1/auth/login", body: LoginRequest{Username: name, Password: password, DeviceName: "test"}})
	if w.Code != 200 {
		e.t.Fatalf("login %s: %d %s", name, w.Code, w.Body)
	}
	return decode[TokenResponse](e.t, w)
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %T from %q: %v", v, w.Body, err)
	}
	return v
}

// errCode is the error code of a JSON error response.
func errCode(w *httptest.ResponseRecorder) string {
	var b httpapi.ErrorBody
	json.Unmarshal(w.Body.Bytes(), &b)
	return b.Error.Code
}

// expect fails unless w has the status and, if code isn't "", error code.
func expect(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status || code != "" && errCode(w) != code {
		t.Fatalf("got %d %s, want %d %q", w.Code, strings.TrimSpace(w.Body.String()), status, code)
	}
}

// cookies returns the cookies a response set, by name without the
// __Host- prefix.
func cookies(w *httptest.ResponseRecorder) map[string]*http.Cookie {
	m := map[string]*http.Cookie{}
	for _, c := range w.Result().Cookies() {
		m[strings.TrimPrefix(c.Name, "__Host-")] = c
	}
	return m
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func mustPrefix(t *testing.T, s string) netip.Prefix {
	t.Helper()
	p, err := netip.ParsePrefix(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
