package agentapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/httpapi"
)

var searchToken = DelegatePrefix + strings.Repeat("d", 43)

// delegateEnv is env with a search-page delegate, a keep stub and two members
// linked to the provider: ana (verified email ana@id.test) and bob (none).
func delegateEnv(t *testing.T) (*env, string) {
	t.Helper()
	e := newEnv(t)
	ds, err := DelegatesFromEnv([]string{"REELTINEE_DELEGATE_TOKEN_SEARCH=" + searchToken})
	if err != nil {
		t.Fatal(err)
	}
	e.agents.delegates, e.agents.baseURL = ds, "https://reeltinee.test"
	// httptest's requests come to example.com: the private name here.
	e.agents.delegateHost = func(r *http.Request) bool { return e.authn.HostAllowed(r, []string{"example.com"}) }
	for _, m := range []string{"GET", "POST"} {
		e.api.Handle(m+" /api/v1/tmdb/{kind}/{tmdb}/keep", e.authn.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			e.mu.Lock()
			e.calls = append(e.calls, auth.UserFrom(r.Context()).Username+" "+r.Method+" "+r.URL.Path)
			e.mu.Unlock()
			if r.PathValue("tmdb") == "429" {
				httpapi.Error(w, http.StatusTooManyRequests, "keep_quota", "you've reached your request limit for now")
				return
			}
			state := "none"
			if r.Method == "POST" {
				state = "requested"
			}
			httpapi.JSON(w, 200, map[string]any{"state": state})
		})))
	}
	ana := e.user("ana", false)
	e.user("bob", false)
	// Checked in the future, so ActAs doesn't ask a provider the test lacks.
	later := time.Now().Add(time.Hour).Unix()
	e.exec(`INSERT INTO identities (issuer, subject, user_id, created_at, last_login_at, checked_at, email)
		VALUES ('https://id.test', 'sub-ana', ?, 0, 0, ?, 'ana@id.test')`, ana, later)
	return e, ana
}

func (e *env) delegate(method, path, email string, hdr ...string) (int, map[string]any) {
	e.t.Helper()
	if email != "" {
		hdr = append(hdr, MemberEmailHeader, email)
	}
	w := e.do(method, path, searchToken, nil, hdr...)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code == 200 && !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		e.t.Errorf("%s %s: Cache-Control %q", method, path, w.Header().Get("Cache-Control"))
	}
	return w.Code, out
}

func errCode(out map[string]any) string {
	m, _ := out["error"].(map[string]any)
	c, _ := m["code"].(string)
	return c
}

func TestDelegateLive(t *testing.T) {
	e, _ := delegateEnv(t)
	// The member's own channels, matched by programme words, with filler
	// words ignored and the email's case too.
	code, out := e.delegate("GET", "/api/v1/delegate/live?q=watch+college+football+live", " Ana@ID.test ")
	if code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	chs := out["channels"].([]any)
	if len(chs) != 1 {
		t.Fatalf("channels %v", chs)
	}
	c := chs[0].(map[string]any)
	if c["title"] != "Sports" || c["watch_url"] != "https://reeltinee.test/play/ch2?start=0&from=guide" ||
		c["now"].(map[string]any)["title"] != "College Football" || c["number"] != float64(102) {
		t.Fatalf("channel %v", c)
	}
	// By channel name: only the member's own.
	_, out = e.delegate("GET", "/api/v1/delegate/live?q=news", "ana@id.test")
	if chs := out["channels"].([]any); len(chs) != 1 || chs[0].(map[string]any)["title"] != "News for ana" {
		t.Fatalf("news %v", out)
	}
	// Nothing matching: an empty list.
	if _, out = e.delegate("GET", "/api/v1/delegate/live?q=cricket", "ana@id.test"); len(out["channels"].([]any)) != 0 {
		t.Fatalf("cricket %v", out)
	}
	for _, bad := range []string{"", "?q=", "?q=news&limit=0", "?q=news&limit=21"} {
		if code, _ := e.delegate("GET", "/api/v1/delegate/live"+bad, "ana@id.test"); code != 400 {
			t.Errorf("%q: %d", bad, code)
		}
	}
}

func TestDelegateRefusals(t *testing.T) {
	e, ana := delegateEnv(t)
	live := "/api/v1/delegate/live?q=news"
	// users.email is the user's own to edit, so it names nobody.
	if code, out := e.delegate("GET", live, "bob@example.org"); code != 403 || errCode(out) != "not_a_member" {
		t.Fatalf("users.email: %d %v", code, out)
	}
	if code, out := e.delegate("GET", live, "nobody@id.test"); code != 403 || errCode(out) != "not_a_member" {
		t.Fatalf("unknown: %d %v", code, out)
	}
	for _, bad := range []string{"", "ana", "@id.test", "ana@id.test, bob@id.test", "ana@id.test bob", "änä@id.test"} {
		if code, _ := e.delegate("GET", live, bad); code != 400 {
			t.Errorf("email %q: %d", bad, code)
		}
	}
	// Two headers: refused, not the first taken.
	r := httptest.NewRequest("GET", live, nil)
	r.Header.Set("Authorization", "Bearer "+searchToken)
	r.Header.Add(MemberEmailHeader, "ana@id.test")
	r.Header.Add(MemberEmailHeader, "bob@id.test")
	w := httptest.NewRecorder()
	e.api.ServeHTTP(w, r)
	if w.Code != 400 {
		t.Errorf("two emails: %d", w.Code)
	}
	// An agent's token, a wrong one, none: 401.
	for _, tok := range []string{anaToken, DelegatePrefix + strings.Repeat("x", 43), ""} {
		w := e.do("GET", live, tok, nil, MemberEmailHeader, "ana@id.test")
		if w.Code != 401 {
			t.Errorf("token %q: %d", tok, w.Code)
		}
	}
	// Any other host (the public edge's): no such route, token or not.
	pub := httptest.NewRequest("GET", live, nil)
	pub.Host = "media.example.org"
	pub.Header.Set("Authorization", "Bearer "+searchToken)
	pub.Header.Set(MemberEmailHeader, "ana@id.test")
	w = httptest.NewRecorder()
	e.api.ServeHTTP(w, pub)
	if w.Code != 404 {
		t.Errorf("public host: %d", w.Code)
	}
	// A browser page: refused.
	if code, _ := e.delegate("GET", live, "ana@id.test", "Origin", "https://evil.test"); code != 403 {
		t.Errorf("origin: %d", code)
	}
	// An email two members' identities claim (never written by sign-in,
	// which moves it): nobody.
	bob := ""
	e.st.R.QueryRow(`SELECT id FROM users WHERE username = 'bob'`).Scan(&bob)
	e.exec(`INSERT INTO identities (issuer, subject, user_id, created_at, last_login_at, checked_at, email)
		VALUES ('https://old.test', 'sub-bob', ?, 0, 0, ?, 'ana@id.test')`, bob, time.Now().Add(time.Hour).Unix())
	if code, out := e.delegate("GET", live, "ana@id.test"); code != 403 || errCode(out) != "not_a_member" {
		t.Fatalf("ambiguous: %d %v", code, out)
	}
	e.exec(`DELETE FROM identities WHERE subject = 'sub-bob'`)
	// A disabled member can't be acted for.
	e.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, ana)
	if code, out := e.delegate("GET", live, "ana@id.test"); code != 403 || errCode(out) != "member_cannot_act" {
		t.Fatalf("disabled: %d %v", code, out)
	}
	e.exec(`UPDATE users SET disabled = 0 WHERE id = ?`, ana)
	// Agents off: delegates too.
	e.agents.on.Store(false)
	if code, out := e.delegate("GET", live, "ana@id.test"); code != 404 || errCode(out) != "agents_off" {
		t.Fatalf("off: %d %v", code, out)
	}
	e.agents.on.Store(true)
	// Nothing but the three routes.
	for _, p := range []string{"/api/v1/delegate/my_list", "/api/v1/delegate/request/person/1", "/api/v1/delegate/request/movie/01"} {
		if code, _ := e.delegate("GET", p, "ana@id.test"); code != 404 {
			t.Errorf("%s: %d", p, code)
		}
	}
}

func TestDelegateRequest(t *testing.T) {
	e, _ := delegateEnv(t)
	code, out := e.delegate("GET", "/api/v1/delegate/request/movie/949", "ana@id.test")
	if code != 200 || out["state"] != "none" {
		t.Fatalf("status: %d %v", code, out)
	}
	code, out = e.delegate("POST", "/api/v1/delegate/request/tv/1399", "ana@id.test")
	if code != 200 || out["state"] != "requested" {
		t.Fatalf("request: %d %v", code, out)
	}
	if code, out = e.delegate("POST", "/api/v1/delegate/request/movie/429", "ana@id.test"); code != 429 || errCode(out) != "keep_quota" {
		t.Fatalf("quota: %d %v", code, out)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	want := []string{"ana GET /api/v1/tmdb/movie/949/keep", "ana POST /api/v1/tmdb/tv/1399/keep", "ana POST /api/v1/tmdb/movie/429/keep"}
	if strings.Join(e.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls %v", e.calls)
	}
}

func TestDelegatesFromEnv(t *testing.T) {
	ds, err := DelegatesFromEnv([]string{"REELTINEE_DELEGATE_TOKEN_SEARCH=" + searchToken, "OTHER=1"})
	if err != nil || len(ds) != 1 || ds[0].Name != "Search" {
		t.Fatalf("%v %v", ds, err)
	}
	for _, bad := range [][]string{
		{"REELTINEE_DELEGATE_TOKEN_SEARCH=kag_" + strings.Repeat("d", 43)},
		{"REELTINEE_DELEGATE_TOKEN_SEARCH=short"},
		{"REELTINEE_DELEGATE_TOKEN_=" + searchToken},
		{"REELTINEE_DELEGATE_TOKEN_A=" + searchToken, "REELTINEE_DELEGATE_TOKEN_B=" + searchToken},
	} {
		if _, err := DelegatesFromEnv(bad); err == nil {
			t.Errorf("%v: no error", bad)
		}
	}
}
