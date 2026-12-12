// Package httpapi serves Reeltinee's HTTP API, /api/v1, and the health probe.
package httpapi

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/store"
)

// Server holds what handlers need.
type Server struct {
	Store   *store.Store
	Log     *slog.Logger
	Version string
	// SignInMethods gives the ways to sign in offered to a request, for
	// GET /api/v1/server; set by the auth package when it registers.
	SignInMethods func(*http.Request) []string
	// OIDCName is what the OIDC provider is called, when there is one.
	OIDCName string
	// Capabilities gives the optional features switched on for a request
	// (ServerInfo.Capabilities); nil offers none.
	Capabilities func(*http.Request) []string

	// Ready, if set, reports whether the server takes new work; /readyz
	// answers 503 draining when it doesn't (at shutdown).
	Ready func() bool

	mux        *http.ServeMux
	operations []string
}

// New builds the server and its routes.
func New(st *store.Store, log *slog.Logger, version string) *Server {
	s := &Server{Store: st, Log: log, Version: version, mux: http.NewServeMux()}
	s.routes()
	return s
}

// Handle adds a route; later packages (auth, catalog, playback) register theirs here.
func (s *Server) Handle(pattern string, h http.Handler) {
	s.mux.Handle(pattern, h)
	s.track(pattern)
}

// HandleFunc adds a route.
func (s *Server) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	s.mux.HandleFunc(pattern, h)
	s.track(pattern)
}

// track records a method-qualified route (an operation), for the OpenAPI
// test; the catch-all "/api/" pattern isn't one.
func (s *Server) track(pattern string) {
	if strings.Contains(pattern, " ") {
		s.operations = append(s.operations, pattern)
	}
}

// Routes returns the registered method-qualified routes, "METHOD /path".
func (s *Server) Routes() []string { return slices.Clone(s.operations) }

func (s *Server) routes() {
	s.HandleFunc("GET /healthz", s.healthz)
	s.HandleFunc("GET /readyz", s.readyz)
	s.HandleFunc("GET /api/v1/server", s.serverInfo)
	s.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		Error(w, http.StatusNotFound, "not_found", "no such endpoint")
	})
}

// ServeHTTP runs every request through recovery and logging.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rid := id.Token(8)
	w.Header().Set("X-Request-Id", rid)
	var rw http.ResponseWriter = w
	var gz *gzipWriter
	if AcceptsGzip(r) {
		gz = &gzipWriter{ResponseWriter: w}
		rw = gz
	}
	rec := &statusRecorder{ResponseWriter: rw, status: http.StatusOK}
	defer func() {
		if p := recover(); p != nil {
			if p == http.ErrAbortHandler {
				panic(p)
			}
			s.Log.Error("panic", "request_id", rid, "panic", p, "stack", string(debug.Stack()))
			if !rec.wrote {
				Error(rec, http.StatusInternalServerError, "internal", "internal error")
			}
		}
		if gz != nil {
			gz.Close()
		}
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			return
		}
		// Path only: query strings can carry signed tokens.
		s.Log.Info("request", "request_id", rid, "method", r.Method, "path", r.URL.Path,
			"status", rec.status, "duration_ms", time.Since(start).Milliseconds())
	}()
	s.mux.ServeHTTP(rec, r)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if !r.wrote {
		r.status, r.wrote = code, true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	r.wrote = true
	return r.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach Flush for event streams.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// gzipWriter compresses JSON responses when the client accepts gzip.
type gzipWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	wroteHeader bool
}

var gzipPool = sync.Pool{New: func() any {
	zw, err := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	if err != nil {
		panic(err)
	}
	return zw
}}

func (g *gzipWriter) WriteHeader(code int) {
	if code >= 100 && code < 200 {
		g.ResponseWriter.WriteHeader(code)
		return
	}
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	if g.shouldGzip(code) {
		g.start()
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipWriter) Write(b []byte) (int, error) {
	if !g.wroteHeader {
		g.WriteHeader(http.StatusOK)
	}
	if g.gz != nil {
		return g.gz.Write(b)
	}
	return g.ResponseWriter.Write(b)
}

// shouldGzip reports whether a response with code is compressed JSON.
func (g *gzipWriter) shouldGzip(code int) bool {
	if code < 200 || code == http.StatusNoContent || code == http.StatusNotModified {
		return false
	}
	h := g.Header()
	if h.Get("Content-Encoding") != "" {
		return false
	}
	return strings.HasPrefix(strings.ToLower(h.Get("Content-Type")), "application/json")
}

func (g *gzipWriter) start() {
	h := g.Header()
	h.Set("Content-Encoding", "gzip")
	h.Add("Vary", "Accept-Encoding")
	h.Del("Content-Length")
	g.gz = gzipPool.Get().(*gzip.Writer)
	g.gz.Reset(g.ResponseWriter)
}

// Close finishes the gzip stream and returns the writer to the pool.
func (g *gzipWriter) Close() error {
	if g.gz == nil {
		return nil
	}
	err := g.gz.Close()
	g.gz.Reset(io.Discard)
	gzipPool.Put(g.gz)
	g.gz = nil
	return err
}

// Flush flushes the gzip stream, then the underlying writer.
func (g *gzipWriter) Flush() {
	if g.gz != nil {
		g.gz.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach Flush for event streams.
func (g *gzipWriter) Unwrap() http.ResponseWriter { return g.ResponseWriter }

// AcceptsGzip reports whether r's Accept-Encoding accepts gzip.
func AcceptsGzip(r *http.Request) bool {
	gzipQ, wildcardQ := -1.0, -1.0
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		fields := strings.Split(part, ";")
		token := strings.ToLower(strings.TrimSpace(fields[0]))
		if token != "gzip" && token != "*" {
			continue
		}
		q := 1.0
		for _, p := range fields[1:] {
			p = strings.TrimSpace(p)
			if !strings.HasPrefix(p, "q=") {
				continue
			}
			if v, err := strconv.ParseFloat(strings.TrimSpace(p[2:]), 64); err == nil {
				q = v
			}
		}
		if token == "gzip" {
			gzipQ = q
		} else {
			wildcardQ = q
		}
	}
	if gzipQ >= 0 {
		return gzipQ != 0
	}
	return wildcardQ > 0
}

// healthz is the liveness probe: the process answers and, on SQLite, its
// database file does. A Postgres database is another service: its outage
// (a failover) fails readiness, not liveness, so it doesn't restart every
// server and end the plays they could keep serving. It stays 200 while the
// server drains, so a probe doesn't kill a pod that is shutting down on
// purpose.
func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	if !s.Store.Postgres && !s.databaseUp(w, r) {
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte("ok\n"))
}

// readyz is the readiness probe: the database answers, and 503 draining
// from the moment the server starts shutting down, so no new viewer is
// sent to it.
func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	if s.Ready != nil && !s.Ready() {
		Error(w, http.StatusServiceUnavailable, "draining", "the server is shutting down")
		return
	}
	if !s.databaseUp(w, r) {
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte("ok\n"))
}

// databaseUp pings the database; if it doesn't answer it has written 503.
func (s *Server) databaseUp(w http.ResponseWriter, r *http.Request) bool {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.Store.R.PingContext(ctx); err != nil {
		s.Log.Warn("health check: database", "err", err)
		Error(w, http.StatusServiceUnavailable, "unhealthy", "database unavailable")
		return false
	}
	return true
}

// ServerInfo is GET /api/v1/server: what a client needs before signing in.
type ServerInfo struct {
	Name       string `json:"name"`
	Version    string `json:"version"`
	APIVersion string `json:"api_version"`
	// SignIn lists the sign-in methods offered: "password", "pairing", "oidc".
	SignIn []string `json:"sign_in"`
	// OIDCName is what to call the OIDC provider ("Sign in with ..."),
	// present when sign_in has "oidc".
	OIDCName string `json:"oidc_name,omitempty"`
	// Capabilities lists the optional features this server has switched
	// on, such as "profiles" (server/docs/profiles.md). Always present;
	// a client treats a name it doesn't know as absent.
	Capabilities []string `json:"capabilities"`
}

func (s *Server) serverInfo(w http.ResponseWriter, r *http.Request) {
	var methods []string
	if s.SignInMethods != nil {
		methods = s.SignInMethods(r)
	}
	if methods == nil {
		methods = []string{}
	}
	var caps []string
	if s.Capabilities != nil {
		caps = s.Capabilities(r)
	}
	if caps == nil {
		caps = []string{}
	}
	info := ServerInfo{Name: "Reeltinee", Version: s.Version, APIVersion: "1", SignIn: methods, Capabilities: caps}
	if slices.Contains(methods, "oidc") {
		info.OIDCName = s.OIDCName
	}
	JSON(w, http.StatusOK, info)
}

// JSON writes v as the response body.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// ErrorBody is every error response: {"error": {"code": ..., "message": ...}}.
type ErrorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// Error writes an error response. code is a stable machine-readable string;
// message is for people and may change.
func Error(w http.ResponseWriter, status int, code, message string) {
	var b ErrorBody
	b.Error.Code, b.Error.Message = code, message
	JSON(w, status, b)
}

// BodyTimeout is how long a handler waits for a request's body (see
// LimitBody). The server sets no ReadTimeout, which would cut off media
// streams and uploads, so a body sent a byte at a time would otherwise hold
// a handler and its connection for as long as the client liked.
var BodyTimeout = 30 * time.Second

// LimitBody is r's body, at most n bytes (http.MaxBytesReader), to be read
// within BodyTimeout from now: past it, a read fails. For the small bodies
// handlers decode (JSON), not uploads or streams.
func LimitBody(w http.ResponseWriter, r *http.Request, n int64) io.ReadCloser {
	// Not every ResponseWriter can (a test's recorder can't): then no deadline.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(BodyTimeout))
	return http.MaxBytesReader(w, r.Body, n)
}

// DecodeJSON reads a JSON request body of at most 1 MiB into v, refusing
// unknown fields. On failure it has already written a 400.
func DecodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(LimitBody(w, r, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			Error(w, http.StatusRequestEntityTooLarge, "too_large", "request body too large")
		} else {
			Error(w, http.StatusBadRequest, "bad_request", "invalid JSON: "+err.Error())
		}
		return false
	}
	return true
}
