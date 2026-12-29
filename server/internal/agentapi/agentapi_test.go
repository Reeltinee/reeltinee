package agentapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/config"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

var (
	anaToken = TokenPrefix + strings.Repeat("a", 43)
	bobToken = TokenPrefix + strings.Repeat("b", 43)
)

// env is a real store and auth service; the library routes are stubs
// behind auth's own RequireUser and RequireAdmin, recording who called.
type env struct {
	t      *testing.T
	st     *store.Store
	authn  *auth.Service
	api    *httpapi.Server
	agents *Service
	now    time.Time

	mu    sync.Mutex
	calls []string // "user method path"
	// recState is what GET /api/v1/recordings/{id} says.
	recState string
}

func newEnv(t *testing.T, tokens ...EnvToken) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg, err := config.Load(func(k string) string { return map[string]string{"REELTINEE_BASE_URL": "https://reeltinee.test"}[k] })
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	authn, err := auth.New(st, log, auth.Options{Config: cfg, Key: bytes.Repeat([]byte{7}, auth.KeySize)})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, st: st, authn: authn, now: time.Date(2026, 11, 28, 18, 0, 0, 0, time.UTC), recState: "scheduled"}
	e.api = httpapi.New(st, log, "test")
	authn.Register(e.api)
	stub := func(pattern string, admin bool, answer func(w http.ResponseWriter, r *http.Request)) {
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			e.mu.Lock()
			e.calls = append(e.calls, auth.UserFrom(r.Context()).Username+" "+r.Method+" "+r.URL.Path)
			e.mu.Unlock()
			answer(w, r)
		})
		if admin {
			e.api.Handle(pattern, authn.RequireAdmin(h))
		} else {
			e.api.Handle(pattern, authn.RequireUser(h))
		}
	}
	ok := func(v any) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) { httpapi.JSON(w, http.StatusOK, v) }
	}
	stub("GET /api/v1/guide", false, func(w http.ResponseWriter, r *http.Request) {
		// Each user sees their own channels.
		title := "News for " + auth.UserFrom(r.Context()).Username
		httpapi.JSON(w, 200, map[string]any{"from": r.URL.Query().Get("from"), "to": r.URL.Query().Get("to"), "channels": []any{
			map[string]any{"channel": map[string]any{"ref": "ch1", "kind": "channel", "title": title, "number": 101}, "recordable": true,
				"programmes": []any{map[string]any{"start": "2026-11-28T18:00:00Z", "stop": "2026-11-28T19:00:00Z", "title": "Evening News"}}},
			map[string]any{"channel": map[string]any{"ref": "ch2", "kind": "channel", "title": "Sports", "number": 102}, "recordable": false,
				"programmes": []any{map[string]any{"start": "2026-11-28T17:30:00Z", "stop": "2026-11-28T21:00:00Z", "title": "College Football"}}},
		}})
	})
	stub("GET /api/v1/search", false, ok(map[string]any{"items": []any{map[string]any{"ref": "m1", "kind": "movie", "title": "Heat", "year": 1995, "source": "x"}}}))
	stub("GET /api/v1/home", false, ok(map[string]any{"rows": []any{
		map[string]any{"id": "continue_watching", "title": "Continue", "items": []any{map[string]any{"ref": "e1", "kind": "episode", "title": "Pilot", "position_ms": 600000, "duration_ms": 2400000}}},
		map[string]any{"id": "favorites", "title": "Favorites", "items": []any{map[string]any{"ref": "m1", "kind": "movie", "title": "Heat"}}},
	}}))
	stub("PUT /api/v1/items/{ref}/favorite", false, func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("ref") == "hidden" {
			httpapi.Error(w, http.StatusNotFound, "not_found", "no such item")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	stub("DELETE /api/v1/items/{ref}/favorite", false, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	stub("GET /api/v1/dvr", false, ok(map[string]any{"enabled": true, "can_record": true, "quota_recordings": 10}))
	stub("GET /api/v1/recordings", false, ok(map[string]any{"recordings": []any{map[string]any{"id": "r1", "title": "Evening News", "state": "scheduled", "channel": "ch1", "programme_start": "x", "programme_stop": "y"}}}))
	stub("POST /api/v1/recordings", false, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["channel"] == "ch2" {
			httpapi.Error(w, http.StatusForbidden, "record_forbidden", "you may not record this channel")
			return
		}
		httpapi.JSON(w, http.StatusCreated, map[string]any{"recording": map[string]any{"id": "r2", "title": "Evening News", "state": "scheduled", "channel": body["channel"]},
			"warnings": []any{map[string]any{"code": "overlap", "message": "overlaps another recording"}}})
	})
	stub("GET /api/v1/recordings/{id}", false, func(w http.ResponseWriter, r *http.Request) {
		httpapi.JSON(w, 200, map[string]any{"id": r.PathValue("id"), "title": "Evening News", "state": e.recState, "channel": "ch1"})
	})
	stub("DELETE /api/v1/recordings/{id}", false, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	stub("DELETE /api/v1/recording-series/{id}", false, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	stub("GET /api/v1/admin/users", true, ok(map[string]any{"users": []any{}}))

	e.agents = New(Options{Store: st, Log: log, Auth: authn, Library: e.api, Env: tokens, Enabled: true, Now: func() time.Time { return e.now }})
	e.agents.Register(e.api, authn)
	return e
}

func (e *env) user(name string, admin bool) string {
	e.t.Helper()
	uid := id.New()
	ctx := context.Background()
	if _, err := e.st.W.ExecContext(ctx, `INSERT INTO users (id, username, email, is_admin) VALUES (?, ?, ?, ?)`, uid, name, name+"@example.org", admin); err != nil {
		e.t.Fatal(err)
	}
	if err := store.AddLoginHousehold(ctx, e.st.W, uid, name); err != nil {
		e.t.Fatal(err)
	}
	hash, err := auth.HashPassword(ctx, "pw-"+name+"-pw")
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
		e.t.Fatal(err)
	}
}

func (e *env) do(method, path, bearer string, body any, hdr ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		if s, ok := body.(string); ok {
			rd = strings.NewReader(s)
		} else {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
	}
	r := httptest.NewRequest(method, path, rd)
	r.RemoteAddr = "192.0.2.1:4321"
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	e.api.ServeHTTP(w, r)
	return w
}

func (e *env) login(name string) string {
	e.t.Helper()
	w := e.do("POST", "/api/v1/auth/login", "", map[string]string{"username": name, "password": "pw-" + name + "-pw"})
	if w.Code != 200 {
		e.t.Fatalf("login %s: %d %s", name, w.Code, w.Body)
	}
	var tr struct {
		AccessToken string `json:"access_token"`
	}
	json.Unmarshal(w.Body.Bytes(), &tr)
	return tr.AccessToken
}

func (e *env) rpc(token, method string, params any) map[string]any {
	e.t.Helper()
	w := e.do("POST", "/api/v1/agent/mcp", token, map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if w.Code != 200 {
		e.t.Fatalf("%s: %d %s", method, w.Code, w.Body)
	}
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

// tool calls a tool; its structured result, or its error text with isErr.
func (e *env) tool(token, name string, args map[string]any) (data map[string]any, errText string) {
	e.t.Helper()
	res, _ := e.rpc(token, "tools/call", map[string]any{"name": name, "arguments": args})["result"].(map[string]any)
	if res == nil {
		e.t.Fatalf("%s: no result", name)
	}
	if res["isError"] == true {
		return nil, res["content"].([]any)[0].(map[string]any)["text"].(string)
	}
	return res["structuredContent"].(map[string]any), ""
}

func (e *env) lastCall() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.calls) == 0 {
		return ""
	}
	return e.calls[len(e.calls)-1]
}

func standard(t *testing.T) (*env, string) {
	e := newEnv(t, EnvToken{Name: "Robin", Token: anaToken, User: "ana", Record: true}, EnvToken{Name: "Finch", Token: bobToken, User: "BOB@example.org", Record: false})
	anaID := e.user("ana", false)
	e.user("bob", false)
	if err := e.agents.Provision(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e, anaID
}

func TestEveryCallNeedsALiveToken(t *testing.T) {
	e, _ := standard(t)
	for _, tok := range []string{"", "kag_nope", TokenPrefix + strings.Repeat("z", 43)} {
		if w := e.do("POST", "/api/v1/agent/mcp", tok, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != 401 {
			t.Errorf("token %q: %d", tok, w.Code)
		}
	}
	// A member's own access token is no way in.
	if w := e.do("POST", "/api/v1/agent/mcp", e.login("ana"), `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != 401 {
		t.Errorf("member token: %d", w.Code)
	}
	if w := e.do("POST", "/api/v1/agent/mcp", anaToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, "Origin", "https://evil.example"); w.Code != 403 {
		t.Errorf("origin: %d", w.Code)
	}
	if w := e.do("POST", "/api/v1/agent/mcp", anaToken, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); w.Code != 202 {
		t.Errorf("notification: %d", w.Code)
	}
	init := e.rpc(anaToken, "initialize", map[string]any{"protocolVersion": "2025-03-26"})["result"].(map[string]any)
	if init["protocolVersion"] != "2025-03-26" || init["serverInfo"].(map[string]any)["name"] != "reeltinee" {
		t.Errorf("%v", init)
	}
}

func TestToolsActAsTheBoundUser(t *testing.T) {
	e, _ := standard(t)
	on, errText := e.tool(anaToken, "whats_on", nil)
	if errText != "" {
		t.Fatal(errText)
	}
	chans := on["channels"].([]any)
	if len(chans) != 2 || chans[0].(map[string]any)["title"] != "News for ana" || chans[0].(map[string]any)["now"].(map[string]any)["title"] != "Evening News" {
		t.Errorf("%v", on)
	}
	if got := e.lastCall(); got != "ana GET /api/v1/guide" {
		t.Errorf("called %q", got)
	}
	// Bound by email, case-insensitively.
	on, _ = e.tool(bobToken, "whats_on", map[string]any{"query": "news"})
	if chans := on["channels"].([]any); len(chans) != 1 || chans[0].(map[string]any)["title"] != "News for bob" {
		t.Errorf("%v", on)
	}
	g, _ := e.tool(anaToken, "guide", map[string]any{"query": "football"})
	if chans := g["channels"].([]any); len(chans) != 1 || chans[0].(map[string]any)["ref"] != "ch2" {
		t.Errorf("guide %v", g)
	}
	if _, errText := e.tool(anaToken, "guide", map[string]any{"from": "tonight"}); !strings.Contains(errText, "RFC 3339") {
		t.Errorf("%q", errText)
	}
	s, _ := e.tool(anaToken, "search", map[string]any{"query": "heat"})
	if items := s["items"].([]any); len(items) != 1 || items[0].(map[string]any)["year"] != float64(1995) {
		t.Errorf("%v", s)
	}
	cw, _ := e.tool(anaToken, "continue_watching", nil)
	if c := cw["continue_watching"].([]any); len(c) != 1 || c[0].(map[string]any)["watched_percent"] != float64(25) {
		t.Errorf("%v", cw)
	}
	ml, _ := e.tool(anaToken, "my_list", nil)
	if len(ml["items"].([]any)) != 1 {
		t.Errorf("%v", ml)
	}
	if _, errText := e.tool(anaToken, "add_to_my_list", map[string]any{"ref": "m 1/x"}); errText != "" {
		t.Error(errText)
	}
	if got := e.lastCall(); got != "ana PUT /api/v1/items/m 1/x/favorite" {
		t.Errorf("called %q", got)
	}
	if _, errText := e.tool(anaToken, "add_to_my_list", map[string]any{"ref": "hidden"}); !strings.Contains(errText, "not_found") {
		t.Errorf("%q", errText)
	}
}

func TestRecordingWithinTheMembersLimits(t *testing.T) {
	e, _ := standard(t)
	r, errText := e.tool(anaToken, "record", map[string]any{"channel": "ch1", "start": "2026-11-28T18:00:00Z"})
	if errText != "" || r["recording"].(map[string]any)["id"] != "r2" || len(r["warnings"].([]any)) != 1 {
		t.Errorf("%v %q", r, errText)
	}
	// The library's refusal reaches the agent in its own words.
	if _, errText := e.tool(anaToken, "record", map[string]any{"channel": "ch2", "start": "x"}); !strings.Contains(errText, "record_forbidden") {
		t.Errorf("%q", errText)
	}
	if _, errText := e.tool(anaToken, "record", map[string]any{"channel": "ch1", "start": "x", "series": "forever"}); errText == "" {
		t.Error("bad series accepted")
	}
	if _, errText := e.tool(anaToken, "cancel_recording", map[string]any{"id": "r1"}); errText != "" {
		t.Error(errText)
	}
	if got := e.lastCall(); got != "ana DELETE /api/v1/recordings/r1" {
		t.Errorf("called %q", got)
	}
	if got := e.lastCall(); got != "ana DELETE /api/v1/recordings/r1" {
		t.Errorf("called %q", got)
	}
	// One that is recording, or finished, is never touched by an agent.
	e.recState = "recording"
	if _, errText := e.tool(anaToken, "cancel_recording", map[string]any{"id": "r1"}); !strings.Contains(errText, "haven't started") {
		t.Errorf("%q", errText)
	}
	e.recState = "completed"
	if _, errText := e.tool(anaToken, "cancel_recording", map[string]any{"id": "r1"}); !strings.Contains(errText, "haven't started") {
		t.Errorf("%q", errText)
	}
	if got := e.lastCall(); got != "ana GET /api/v1/recordings/r1" {
		t.Errorf("deleted anyway: %q", got)
	}
	if _, errText := e.tool(anaToken, "cancel_series", map[string]any{"id": "s1"}); errText != "" {
		t.Error(errText)
	}
	// A read-only token neither sees nor may call the recording tools.
	list := e.rpc(bobToken, "tools/list", nil)["result"].(map[string]any)["tools"].([]any)
	for _, tl := range list {
		if n := tl.(map[string]any)["name"]; n == "record" || n == "cancel_recording" || n == "cancel_series" {
			t.Errorf("read-only token lists %s", n)
		}
	}
	if _, errText := e.tool(bobToken, "record", map[string]any{"channel": "ch1", "start": "x"}); !strings.Contains(errText, "may not") {
		t.Errorf("%q", errText)
	}
}

func TestAnAgentIsNeverAnAdmin(t *testing.T) {
	e := newEnv(t, EnvToken{Name: "Robin", Token: anaToken, User: "root", Record: true})
	e.user("root", true)
	e.agents.Provision(context.Background())
	ctx, err := e.authn.ActAs(context.Background(), e.tokenUser(anaToken))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/api/v1/admin/users", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	e.api.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("admin route as an agent: %d", w.Code)
	}
}

func (e *env) tokenUser(tok string) string {
	var uid string
	e.st.R.QueryRow(`SELECT user_id FROM agent_tokens WHERE hash = ?`, hash(tok)).Scan(&uid)
	return uid
}

func TestDisabledMemberStopsTheirAgent(t *testing.T) {
	e, anaID := standard(t)
	e.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, anaID)
	if _, errText := e.tool(anaToken, "whats_on", nil); !strings.Contains(errText, "disabled") {
		t.Errorf("%q", errText)
	}
	e.exec(`UPDATE users SET disabled = 0, oidc_revoked_at = 1 WHERE id = ?`, anaID)
	if _, errText := e.tool(anaToken, "whats_on", nil); !strings.Contains(errText, "no longer lets them in") {
		t.Errorf("%q", errText)
	}
}

func TestRateLimitPerToken(t *testing.T) {
	e, _ := standard(t)
	e.exec(`UPDATE agent_tokens SET per_minute = 2`)
	for i := range 2 {
		if w := e.do("POST", "/api/v1/agent/mcp", anaToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != 200 {
			t.Fatalf("%d: %d", i, w.Code)
		}
	}
	w := e.do("POST", "/api/v1/agent/mcp", anaToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	if w := e.do("POST", "/api/v1/agent/mcp", bobToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != 200 {
		t.Errorf("other token: %d", w.Code)
	}
	// A batch counts each message.
	e.exec(`UPDATE agent_tokens SET per_minute = 3`)
	batch := `[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","id":2,"method":"ping"},{"jsonrpc":"2.0","id":3,"method":"ping"}]`
	if w := e.do("POST", "/api/v1/agent/mcp", bobToken, batch); w.Code != 429 {
		t.Errorf("batch past the limit: %d", w.Code)
	}
	big := "[" + strings.TrimSuffix(strings.Repeat(`{"jsonrpc":"2.0","id":1,"method":"ping"},`, maxBatch+1), ",") + "]"
	if w := e.do("POST", "/api/v1/agent/mcp", bobToken, big); w.Code != 413 {
		t.Errorf("oversized batch: %d", w.Code)
	}
	e.now = e.now.Add(61 * time.Second)
	if w := e.do("POST", "/api/v1/agent/mcp", anaToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != 200 {
		t.Errorf("next minute: %d", w.Code)
	}
}

func TestProvisioning(t *testing.T) {
	e := newEnv(t, EnvToken{Name: "Robin", Token: anaToken, User: "ana", Record: true})
	ctx := context.Background()
	// The user hasn't signed in yet: the token waits.
	if err := e.agents.Provision(ctx); err != nil {
		t.Fatal(err)
	}
	if w := e.do("POST", "/api/v1/agent/mcp", anaToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != 401 {
		t.Errorf("before the user exists: %d", w.Code)
	}
	e.user("ana", false)
	e.agents.Provision(ctx)
	if w := e.do("POST", "/api/v1/agent/mcp", anaToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != 200 {
		t.Errorf("after: %d", w.Code)
	}
	// Revoked by an admin, it stays revoked while the environment holds it.
	e.exec(`UPDATE agent_tokens SET revoked_at = 1`)
	e.agents.Provision(ctx)
	if w := e.do("POST", "/api/v1/agent/mcp", anaToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != 401 {
		t.Errorf("revoked: %d", w.Code)
	}
	// Rebound to a user who doesn't exist yet: it stops acting as the old one.
	e.exec(`UPDATE agent_tokens SET revoked_at = NULL`)
	e.agents.env = []EnvToken{{Name: "Robin", Token: anaToken, User: "zoe", Record: true}}
	e.agents.Provision(ctx)
	if w := e.do("POST", "/api/v1/agent/mcp", anaToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != 401 {
		t.Errorf("rebound to a missing user: %d", w.Code)
	}
	e.agents.env = []EnvToken{{Name: "Robin", Token: anaToken, User: "ana", Record: true}}
	e.agents.Provision(ctx)
	// Gone from the environment: revoked.
	e.exec(`UPDATE agent_tokens SET revoked_at = NULL`)
	e.agents.env = nil
	e.agents.Provision(ctx)
	if w := e.do("POST", "/api/v1/agent/mcp", anaToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != 401 {
		t.Errorf("left the environment: %d", w.Code)
	}
}

func TestEmailBindsOnlyWhenOneUserHasIt(t *testing.T) {
	e := newEnv(t, EnvToken{Name: "Robin", Token: anaToken, User: "shared@example.org", Record: true})
	a, b := e.user("ana", false), e.user("ann", false)
	e.exec(`UPDATE users SET email = 'shared@example.org' WHERE id IN (?, ?)`, a, b)
	e.agents.Provision(context.Background())
	if w := e.do("POST", "/api/v1/agent/mcp", anaToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != 401 {
		t.Errorf("ambiguous email bound: %d", w.Code)
	}
	e.exec(`UPDATE users SET email = 'ann@example.org' WHERE id = ?`, b)
	e.agents.Provision(context.Background())
	if w := e.do("POST", "/api/v1/agent/mcp", anaToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != 200 {
		t.Errorf("unique email: %d", w.Code)
	}
}

// A user linked to the provider holds an email for binding only once the
// provider verified it (identities.email): users.email copies the claim,
// verified or not, so a member can't take an agent by claiming its email.
// A local account still binds by the email an admin gave it.
func TestEmailBindsLinkedUserOnlyByVerifiedEmail(t *testing.T) {
	e := newEnv(t, EnvToken{Name: "Robin", Token: anaToken, User: "Robin@Example.org", Record: true})
	ana := e.user("ana", false)
	e.exec(`UPDATE users SET email = 'robin@example.org' WHERE id = ?`, ana)
	later := time.Now().Add(time.Hour).Unix()
	e.exec(`INSERT INTO identities (issuer, subject, user_id, created_at, last_login_at, checked_at, email)
		VALUES ('https://id.test', 'sub-ana', ?, 0, 0, ?, NULL)`, ana, later)
	ping := func() int {
		e.agents.Provision(context.Background())
		return e.do("POST", "/api/v1/agent/mcp", anaToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`).Code
	}
	if code := ping(); code != 401 {
		t.Errorf("bound by an unverified claim: %d", code)
	}
	// The verified email alone binds, whatever the profile says; Unicode
	// folds as sign-in stores it (Go's ToLower, not SQLite's ASCII lower()).
	e.exec(`UPDATE users SET email = 'other@example.org' WHERE id = ?`, ana)
	e.exec(`UPDATE identities SET email = 'robin@example.org' WHERE user_id = ?`, ana)
	if code := ping(); code != 200 {
		t.Errorf("verified email didn't bind: %d", code)
	}
	var bound string
	if err := e.st.R.QueryRow(`SELECT user_id FROM agent_tokens WHERE name = 'Robin'`).Scan(&bound); err != nil || bound != ana {
		t.Errorf("bound to %q (%v), want ana", bound, err)
	}
	e.agents.env[0].User = "ÉVA@example.org"
	e.exec(`UPDATE identities SET email = 'éva@example.org' WHERE user_id = ?`, ana)
	if code := ping(); code != 200 {
		t.Errorf("Unicode verified email didn't bind: %d", code)
	}
	e.agents.env[0].User = "Robin@Example.org"
	e.exec(`UPDATE identities SET email = 'robin@example.org' WHERE user_id = ?`, ana)
	// A local account claiming the same email makes it ambiguous.
	ann := e.user("ann", false)
	e.exec(`UPDATE users SET email = 'robin@example.org' WHERE id = ?`, ann)
	if code := ping(); code != 401 {
		t.Errorf("ambiguous email bound: %d", code)
	}
}

func TestFromEnv(t *testing.T) {
	got, err := FromEnv([]string{"REELTINEE_AGENT_TOKEN_ROBIN=" + anaToken, "REELTINEE_AGENT_USER_ROBIN=ana", "REELTINEE_AGENT_TOKEN_WREN_X=" + bobToken,
		"REELTINEE_AGENT_USER_WREN_X=bob", "REELTINEE_AGENT_RECORD_WREN_X=false", "HOME=/root"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "Robin" || !got[0].Record || got[1].Name != "Wren x" || got[1].Record || got[1].User != "bob" {
		t.Errorf("%+v", got)
	}
	for _, bad := range [][]string{
		{"REELTINEE_AGENT_TOKEN_X=short", "REELTINEE_AGENT_USER_X=ana"},
		{"REELTINEE_AGENT_TOKEN_X=" + anaToken},
		{"REELTINEE_AGENT_TOKEN_X=" + anaToken, "REELTINEE_AGENT_USER_X=ana", "REELTINEE_AGENT_RECORD_X=maybe"},
	} {
		if _, err := FromEnv(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestAdminsMakeAndRevokeTokens(t *testing.T) {
	e, anaID := standard(t)
	e.user("root", true)
	root, ana := e.login("root"), e.login("ana")
	if w := e.do("GET", "/api/v1/admin/agents", ana, nil); w.Code != 403 {
		t.Errorf("member: %d", w.Code)
	}
	if w := e.do("POST", "/api/v1/admin/agents", root, map[string]any{"name": "Lark", "user": "nobody"}); w.Code != 400 {
		t.Errorf("unknown user: %d", w.Code)
	}
	w := e.do("POST", "/api/v1/admin/agents", root, map[string]any{"name": "Lark", "user": anaID, "can_record": false})
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var made Token
	json.Unmarshal(w.Body.Bytes(), &made)
	if !tokenRE.MatchString(made.Token) || made.CanRecord || made.User.Username != "ana" || made.Source != "app" {
		t.Errorf("%+v", made)
	}
	if _, errText := e.tool(made.Token, "whats_on", nil); errText != "" {
		t.Error(errText)
	}
	w = e.do("GET", "/api/v1/admin/agents", root, nil)
	if strings.Contains(w.Body.String(), made.Token) || strings.Count(w.Body.String(), `"id"`) < 3 {
		t.Errorf("list: %s", w.Body)
	}
	if w := e.do("PATCH", "/api/v1/admin/agents/"+made.ID, root, map[string]any{"can_record": true}); w.Code != 200 {
		t.Errorf("patch: %d", w.Code)
	}
	if w := e.do("DELETE", "/api/v1/admin/agents/"+made.ID, root, nil); w.Code != 204 {
		t.Errorf("revoke: %d", w.Code)
	}
	if w := e.do("POST", "/api/v1/agent/mcp", made.Token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != 401 {
		t.Errorf("after revoke: %d", w.Code)
	}
	if w := e.do("DELETE", "/api/v1/admin/agents/nope", root, nil); w.Code != 404 {
		t.Errorf("unknown: %d", w.Code)
	}
}

func TestIdentityEmailBinding(t *testing.T) {
	e := newEnv(t, EnvToken{Name: "Robin", Token: anaToken, User: "ana@example.org"})
	a := e.user("ana", false)
	e.exec("INSERT INTO identities(issuer,subject,user_id,created_at,last_login_at,checked_at) VALUES('provider','ana',?,1,1,1)", a)
	for _, code := range []int{401, 200} {
		e.agents.Provision(t.Context())
		if w := e.do("POST", "/api/v1/agent/mcp", anaToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != code {
			t.Errorf("got %d want %d", w.Code, code)
		}
		e.exec("UPDATE identities SET email='ana@example.org' WHERE user_id=?", a)
	}
}
