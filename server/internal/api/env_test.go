package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/agentapi"
	"github.com/reeltinee/reeltinee/internal/assistant"
	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/config"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

// Test-only adapters: "fake" is shared, "fakeuser" per-user. Their
// catalogs come from fakeData, by source name and then account.
//
// "fakeplay" (shared) and "fakeplayuser" (per-user, with progress and
// favorites kept at the source) also play: see playback_test.go.
// "fakeplayunplayed" is fakeplayuser with source.Unplayer, standing in for
// Jellyfin and Emby, which can clear a played mark.
func init() {
	source.Register("fake", func(c source.Config) (source.Source, error) { return newFake(c, "fake", source.Shared) })
	source.Register("fakeuser", func(c source.Config) (source.Source, error) { return newFake(c, "fakeuser", source.PerUser) })
	source.Register("fakeplay", func(c source.Config) (source.Source, error) {
		return newFake(c, "fakeplay", source.Shared, source.Play)
	})
	source.Register("fakeplayuser", func(c source.Config) (source.Source, error) {
		return newFake(c, "fakeplayuser", source.PerUser, source.Play, source.Progress, source.Favorites)
	})
	source.Register("fakeplayunplayed", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakeplayunplayed", source.PerUser, source.Play, source.Progress, source.Favorites)
		if err != nil {
			return nil, err
		}
		return &fakeUnplayer{s.(*fake)}, nil
	})
}

// fakeUnplayer is a per-user source that can clear a played mark. It is
// separate from fake so fakeplayuser still stands for a tracker without
// source.Unplayer.
type fakeUnplayer struct{ *fake }

func (f *fakeUnplayer) MarkUnplayed(_ context.Context, v source.Viewer, itemID string) error {
	if f.identity == source.PerUser && v.Account == "" {
		return source.ErrNoAccount
	}
	fakeMu.Lock()
	defer fakeMu.Unlock()
	fakeUnplayed[f.name] = append(fakeUnplayed[f.name], itemID)
	return nil
}

var fakeUnplayed = map[string][]string{} // by source name

var (
	fakeMu   sync.Mutex
	fakeData = map[string]map[string]source.Catalog{}
	// fakeViewers records the viewers detail and series calls were made as.
	fakeViewers = map[string][]source.Viewer{}
	// fakeDown makes a source's Detail fail as unavailable.
	fakeDown = map[string]bool{}
	// fakeListErr makes a source's List fail with the error.
	fakeListErr = map[string]error{}
	// fakeBlock makes a source's List signal entered and then wait for
	// release.
	fakeBlock = map[string]struct{ entered, release chan struct{} }{}
	// fakeExtras adds people, a trailer and local trailers to details, by
	// item ID.
	fakeExtras = map[string]source.Detail{}
	// fakeEpisodes replaces a series' episodes of season 1, by series ID.
	fakeEpisodes = map[string][]source.Item{}
)

func setCatalog(name, account string, c source.Catalog) {
	fakeMu.Lock()
	defer fakeMu.Unlock()
	if fakeData[name] == nil {
		fakeData[name] = map[string]source.Catalog{}
	}
	fakeData[name][account] = c
}

type fakeSettings struct {
	URL      string `json:"url"`
	Password string `json:"password"`
	Username string `json:"username"`
	APIKey   string `json:"api_key"`
}

type fake struct {
	id, name, kind, url string
	identity            source.Identity
	caps                []source.Capability
}

func newFake(c source.Config, kind string, identity source.Identity, caps ...source.Capability) (source.Source, error) {
	var s fakeSettings
	d := json.NewDecoder(bytes.NewReader(c.Settings))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return nil, errors.New("fake: bad settings")
	}
	if s.URL == "" {
		return nil, errors.New("fake: url is required")
	}
	if strings.Contains(s.URL, "unreachable") {
		return nil, errors.New("fake: cannot reach " + s.URL)
	}
	return &fake{id: c.ID, name: c.Name, kind: kind, url: s.URL, identity: identity, caps: caps}, nil
}

func (f *fake) ID() string                { return f.id }
func (f *fake) Kind() string              { return f.kind }
func (f *fake) Identity() source.Identity { return f.identity }
func (f *fake) Capabilities() []source.Capability {
	return append([]source.Capability{source.Live, source.Movies, source.Series}, f.caps...)
}

func (f *fake) catalog(v source.Viewer) (source.Catalog, error) {
	if f.identity == source.PerUser && v.Account == "" {
		return source.Catalog{}, source.ErrNoAccount
	}
	fakeMu.Lock()
	defer fakeMu.Unlock()
	return fakeData[f.name][v.Account], nil
}

func (f *fake) record(v source.Viewer) {
	fakeMu.Lock()
	fakeViewers[f.name] = append(fakeViewers[f.name], v)
	fakeMu.Unlock()
}

func (f *fake) List(ctx context.Context, v source.Viewer, kinds []source.ItemKind) (source.Catalog, error) {
	fakeMu.Lock()
	err, block := fakeListErr[f.name], fakeBlock[f.name]
	fakeMu.Unlock()
	if block.entered != nil {
		close(block.entered)
		<-block.release
	}
	if err != nil {
		return source.Catalog{}, err
	}
	return f.catalog(v)
}

func (f *fake) Detail(ctx context.Context, v source.Viewer, itemID string) (source.Detail, error) {
	f.record(v)
	fakeMu.Lock()
	down := fakeDown[f.name]
	fakeMu.Unlock()
	if down {
		return source.Detail{}, fmt.Errorf("GET http://u:pw@192.0.2.1/x?token=s3cret: %w", source.ErrUnavailable)
	}
	c, err := f.catalog(v)
	if err != nil {
		return source.Detail{}, err
	}
	for _, it := range c.Items {
		if it.ID == itemID {
			fakeMu.Lock()
			x := fakeExtras[itemID]
			fakeMu.Unlock()
			return source.Detail{Item: it, Overview: "about " + it.Title, Runtime: 90 * time.Minute,
				Backdrop: "http://192.0.2.1/backdrop.jpg?token=s3cret",
				Logo:     "http://192.0.2.1/logo.png?token=s3cret", Network: "HBO", SeasonCount: 5, EndYear: 2008,
				People: x.People, Trailer: x.Trailer, LocalTrailers: x.LocalTrailers}, nil
		}
	}
	return source.Detail{}, source.ErrNotFound
}

func (f *fake) Seasons(ctx context.Context, v source.Viewer, seriesID string) ([]source.Item, error) {
	f.record(v)
	if _, err := f.Detail(ctx, v, seriesID); err != nil {
		return nil, err
	}
	return []source.Item{{ID: seriesID + "/s1", Kind: source.KindSeason, Title: "Season 1", ParentID: seriesID}}, nil
}

func (f *fake) Episodes(ctx context.Context, v source.Viewer, seriesID, seasonID string) ([]source.Item, error) {
	f.record(v)
	if seasonID != seriesID+"/s1" {
		return nil, source.ErrNotFound
	}
	fakeMu.Lock()
	eps, ok := fakeEpisodes[seriesID]
	fakeMu.Unlock()
	if ok {
		return eps, nil
	}
	return []source.Item{
		{ID: seasonID + "/e1", Kind: source.KindEpisode, Title: "Pilot", Number: 1, ParentID: seasonID},
		{ID: seasonID + "/e2", Kind: source.KindEpisode, Title: "Second", Number: 2, ParentID: seasonID},
	}, nil
}

// syncBuffer collects logs from concurrent handlers.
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

type env struct {
	t    *testing.T
	st   *store.Store
	cat  *catalog.Catalog
	svc  *Service
	api  *httpapi.Server
	logs *syncBuffer
	dns  *testResolver
	// authn is the auth service, for handlers a test wraps itself.
	authn *auth.Service
}

// testResolver answers for the names set on it and asks the system for
// the rest.
type testResolver struct {
	mu sync.Mutex
	m  map[string][]netip.Addr
	// hold makes a lookup of the host signal entered and wait for release.
	hold map[string]struct{ entered, release chan struct{} }
}

func (r *testResolver) set(host string, addrs ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var as []netip.Addr
	for _, a := range addrs {
		as = append(as, netip.MustParseAddr(a))
	}
	r.m[host] = as
}

func (r *testResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	as, ok := r.m[host]
	h, held := r.hold[host]
	delete(r.hold, host)
	r.mu.Unlock()
	if held {
		close(h.entered)
		select {
		case <-h.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if ok {
		return as, nil
	}
	return net.DefaultResolver.LookupNetIP(ctx, network, host)
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvWith(t, nil)
}

// newEnvWith is newEnv with the service's options adjusted by opt.
func newEnvWith(t *testing.T, opt func(*Options)) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.Path(t))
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
	logs := &syncBuffer{}
	storetest.ErrorLogs(t, logs)
	log := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	key := bytes.Repeat([]byte{7}, auth.KeySize)
	authn, err := auth.New(st, log, auth.Options{Config: cfg, Key: key})
	if err != nil {
		t.Fatal(err)
	}
	cat := catalog.New(st, log)
	sched := &catalog.Scheduler{Catalog: cat, Log: log}
	dns := &testResolver{m: map[string][]netip.Addr{}, hold: map[string]struct{ entered, release chan struct{} }{}}
	opts := Options{Catalog: cat, Scheduler: sched, Key: key, Resolver: dns}
	if opt != nil {
		opt(&opts)
	}
	svc, err := New(st, log, opts)
	if err != nil {
		t.Fatal(err)
	}
	sched.Targets = svc.Targets
	if err := svc.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	a := httpapi.New(st, log, "test")
	authn.Register(a)
	authn.OnRestricted(svc.Restricted)
	authn.OnLibrary(svc.LibraryState)
	authn.OnNewMember(svc.NewMember)
	authn.OnNewLogin(svc.LimitNewLogin)
	svc.Register(a, authn)
	// The agent API too: its routes are in the spec, and agent tests drive it.
	agentapi.New(agentapi.Options{Store: st, Log: log, Auth: authn, Library: a, Enabled: true}).Register(a, authn)
	// The assistant, off (no API key): its route is in the spec.
	assistant.New(assistant.Options{Store: st, Log: log, Library: a, CapUSD: 15}).Register(a, authn)
	return &env{t: t, st: st, cat: cat, svc: svc, api: a, logs: logs, dns: dns, authn: authn}
}

// user creates a user with a fresh session and returns its ID and an
// access token.
func (e *env) user(name string, admin bool) (string, string) {
	e.t.Helper()
	uid, sid, tok := id.New(), id.New(), id.Token(32)
	now := time.Now().Unix()
	e.exec(`INSERT INTO users (id, username, is_admin) VALUES (?, ?, ?)`, uid, name, admin)
	if err := store.AddLoginHousehold(context.Background(), e.st.W, uid, name); err != nil {
		e.t.Fatal(err)
	}
	e.exec(`INSERT INTO sessions (id, user_id, method, created_at, last_seen_at, expires_at, last_auth_at)
		VALUES (?, ?, 'password', ?, ?, ?, ?)`, sid, uid, now, now, now+3600, now)
	h := sha256.Sum256([]byte(tok))
	e.exec(`INSERT INTO access_tokens (hash, session_id, expires_at) VALUES (?, ?, ?)`, h[:], sid, now+3600)
	return uid, tok
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.st.W.ExecContext(context.Background(), q, args...); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

func (e *env) do(method, path, token string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		j, err := json.Marshal(b)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(j)
	}
	r := httptest.NewRequest(method, path, rd)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	e.api.ServeHTTP(w, r)
	return w
}

// index indexes every target, as the scheduler would.
func (e *env) index() {
	e.t.Helper()
	ctx := context.Background()
	ts, err := e.svc.Targets(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, t := range ts {
		if err := e.cat.Index(ctx, t.Source, t.Views); err != nil {
			e.t.Fatal(err)
		}
	}
}

// source creates a source through the API and returns its ID.
func (e *env) source(admin, kind, name string, cfg map[string]any) string {
	e.t.Helper()
	w := e.do("POST", "/api/v1/admin/sources", admin, map[string]any{"kind": kind, "name": name, "config": cfg})
	expect(e.t, w, http.StatusCreated, "")
	return decode[Source](e.t, w).ID
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decoding %q: %v", w.Body.String(), err)
	}
	return v
}

func expect(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body.String())
	}
	if code != "" {
		if got := decode[httpapi.ErrorBody](t, w).Error.Code; got != code {
			t.Fatalf("error code %q, want %q", got, code)
		}
	}
}

func movies(n int, prefix string) source.Catalog {
	c := source.Catalog{Categories: []source.Category{{ID: "c1", Kind: source.KindMovie, Name: prefix + " films"}}}
	for i := range n {
		c.Items = append(c.Items, source.Item{
			ID: fmt.Sprintf("%s-m%03d", prefix, i), Kind: source.KindMovie, Category: "c1",
			Title: fmt.Sprintf("%s film %03d", prefix, i), Year: 2000 + i%20,
			Image: fmt.Sprintf("http://192.0.2.1/%s/%d.jpg?token=s3cret", prefix, i),
		})
	}
	return c
}

func titles(items []Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.Title)
	}
	return out
}
