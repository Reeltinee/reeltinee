package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/reeltinee/reeltinee/internal/config"
)

// fakeIdP is an OpenID provider: discovery, JWKS, token (code with PKCE,
// refresh), userinfo. The authorization step is a method the test calls in
// place of the browser.
type fakeIdP struct {
	t      *testing.T
	srv    *httptest.Server
	key    *rsa.PrivateKey
	signer jose.Signer
	now    func() time.Time

	mu      sync.Mutex
	users   map[string]*idpUser // by sub
	codes   map[string]idpCode
	access  map[string]string // access token -> sub
	refresh map[string]string // refresh token -> sub
	// Knobs.
	wrongNonce    bool   // sign ID tokens with a nonce that isn't the request's
	down          bool   // every endpoint answers 503
	noRefresh     bool   // issue no refresh token
	authTimeUnix  int64  // seconds since Unix epoch when set
	noAuthTime    bool   // leave auth_time out of ID tokens
	infoNoGroups  bool   // leave groups out of userinfo
	tokenGroups   bool   // put groups in ID tokens
	refreshStatus int    // answer refresh grants with this status and invalid_grant
	infoDown      bool   // userinfo answers 503
	onRefresh     func() // called as a refresh grant is answered
	refreshCalls  int
	userinfoCalls int
}

type idpUser struct {
	sub, username, name, email string
	groups                     []string
	removed                    bool
	// emailVerified is the ID token's email_verified, left out if nil;
	// infoUnverified has userinfo say email_verified false, infoVerified
	// true.
	emailVerified  *bool
	infoUnverified bool
	infoVerified   bool
}

type idpCode struct {
	sub, nonce, challenge, redirect string
}

const testClientID, testClientSecret = "reeltinee", "client-secret"

func newIdP(t *testing.T, now func() time.Time) *fakeIdP {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k1"}},
		(&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeIdP{t: t, key: key, signer: signer, now: now,
		users: map[string]*idpUser{}, codes: map[string]idpCode{}, access: map[string]string{}, refresh: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /jwks", p.jwks)
	mux.HandleFunc("POST /token", p.token)
	mux.HandleFunc("GET /userinfo", p.userinfo)
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		down := p.down
		p.mu.Unlock()
		if down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *fakeIdP) set(f func(p *fakeIdP)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
}

func (p *fakeIdP) addUser(u *idpUser) { p.set(func(p *fakeIdP) { p.users[u.sub] = u }) }

func (p *fakeIdP) discovery(w http.ResponseWriter, r *http.Request) {
	u := p.srv.URL
	json.NewEncoder(w).Encode(map[string]any{
		"issuer":                                u,
		"authorization_endpoint":                u + "/authorize",
		"token_endpoint":                        u + "/token",
		"userinfo_endpoint":                     u + "/userinfo",
		"jwks_uri":                              u + "/jwks",
		"id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

func (p *fakeIdP) jwks(w http.ResponseWriter, r *http.Request) {
	json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: &p.key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"},
	}})
}

// authorize plays the browser at the provider: it checks the request Reeltinee
// redirected to, signs sub in, and returns the callback path and query.
func (p *fakeIdP) authorize(authURL, sub string) string {
	t := p.t
	t.Helper()
	u, err := url.Parse(authURL)
	if err != nil || !strings.HasPrefix(authURL, p.srv.URL+"/authorize?") {
		t.Fatalf("redirected to %q", authURL)
	}
	q := u.Query()
	scopes := strings.Fields(q.Get("scope"))
	for _, want := range []string{"openid", "profile", "email", "groups", "offline_access"} {
		if !slices.Contains(scopes, want) {
			t.Errorf("scope %q missing from %v", want, scopes)
		}
	}
	if q.Get("client_id") != testClientID || q.Get("response_type") != "code" ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" ||
		q.Get("state") == "" || q.Get("nonce") == "" ||
		q.Get("redirect_uri") != "https://reeltinee.test/api/v1/auth/oidc/callback" {
		t.Fatalf("authorization request %v", q)
	}
	code := "code-" + q.Get("state")[:8]
	p.set(func(p *fakeIdP) {
		p.codes[code] = idpCode{sub: sub, nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri")}
	})
	return "/api/v1/auth/oidc/callback?" + url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
}

func (p *fakeIdP) token(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != testClientID || secret != testClientSecret {
		oauthError(w, 401, "invalid_client")
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var (
		u     *idpUser
		nonce string
	)
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		c, ok := p.codes[r.PostForm.Get("code")]
		delete(p.codes, r.PostForm.Get("code"))
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge || r.PostForm.Get("redirect_uri") != c.redirect {
			oauthError(w, 400, "invalid_grant")
			return
		}
		u, nonce = p.users[c.sub], c.nonce
	case "refresh_token":
		p.refreshCalls++
		if p.refreshStatus != 0 {
			oauthError(w, p.refreshStatus, "invalid_grant")
			return
		}
		rt := r.PostForm.Get("refresh_token")
		sub, ok := p.refresh[rt]
		delete(p.refresh, rt) // rotates
		if !ok || p.users[sub].removed {
			oauthError(w, 400, "invalid_grant")
			return
		}
		u = p.users[sub]
		if p.onRefresh != nil {
			p.onRefresh()
		}
	default:
		oauthError(w, 400, "unsupported_grant_type")
		return
	}
	at := "at-" + randHex()
	p.access[at] = u.sub
	resp := map[string]any{"access_token": at, "token_type": "Bearer", "expires_in": 300}
	if !p.noRefresh {
		rt := "rt-" + randHex()
		p.refresh[rt] = u.sub
		resp["refresh_token"] = rt
	}
	// An ID token at sign-in, and on refresh too (without a nonce), as
	// many providers do.
	{
		if nonce != "" && p.wrongNonce {
			nonce = "not-the-nonce"
		}
		now := p.now()
		c := map[string]any{
			"iss": p.srv.URL, "sub": u.sub, "aud": testClientID,
			"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(), "auth_time": now.Add(-time.Minute).Unix(),
			"preferred_username": u.username, "name": u.name, "email": u.email,
		}
		if nonce != "" {
			c["nonce"] = nonce
		}
		if p.authTimeUnix != 0 {
			c["auth_time"] = p.authTimeUnix
		}
		if p.noAuthTime {
			delete(c, "auth_time")
		}
		if p.tokenGroups {
			c["groups"] = u.groups
		}
		if u.emailVerified != nil {
			c["email_verified"] = *u.emailVerified
		}
		claims, _ := json.Marshal(c)
		jws, err := p.signer.Sign(claims)
		if err != nil {
			p.t.Error(err)
		}
		resp["id_token"], _ = jws.CompactSerialize()
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func (p *fakeIdP) userinfo(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.userinfoCalls++
	if p.infoDown {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	sub, ok := p.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok || p.users[sub].removed {
		http.Error(w, "no", http.StatusUnauthorized)
		return
	}
	u := p.users[sub]
	info := map[string]any{"sub": u.sub, "preferred_username": u.username, "groups": u.groups}
	if u.email != "" {
		info["email"] = u.email
	}
	if p.infoNoGroups {
		delete(info, "groups")
	}
	if u.infoUnverified {
		info["email_verified"] = false
	} else if u.infoVerified {
		info["email_verified"] = true
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(info)
}

func oauthError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func randHex() string {
	b := make([]byte, 12)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// oidcEnv is a server whose OIDC provider is a fresh fakeIdP. The provider
// group "friends" maps to the Reeltinee group "friends", which admits; with
// the default rules, a provider user needs it to sign in.
func oidcEnv(t *testing.T, edit ...func(*config.Config)) (*env, *fakeIdP) {
	t.Helper()
	c := newClock()
	idp := newIdP(t, c.Now)
	e := buildEnv(t, c, append([]func(*config.Config){func(cfg *config.Config) {
		cfg.OIDC.Issuer, cfg.OIDC.ClientID, cfg.OIDC.ClientSecret = idp.srv.URL, testClientID, testClientSecret
	}}, edit...)...)
	e.exec(`INSERT INTO groups (id, name, oidc_group) VALUES ('gf', 'friends', 'friends')`)
	return e, idp
}

// signIn runs the browser's side of an OIDC sign-in and returns the
// callback's response and the cookies it set.
func (e *env) oidcSignIn(idp *fakeIdP, sub string) (*httptest.ResponseRecorder, []*http.Cookie) {
	e.t.Helper()
	w := e.do(req{method: "GET", path: "/api/v1/auth/oidc/start?return_to=/movies&device_name=Laptop"})
	expect(e.t, w, 302, "")
	state := cookies(w)[oidcCookie]
	if state == nil || !state.HttpOnly || !state.Secure || state.Path != "/" || state.Name != "__Host-"+oidcCookie {
		e.t.Fatalf("state cookie %+v", state)
	}
	cb := idp.authorize(w.Header().Get("Location"), sub)
	w = e.do(req{method: "GET", path: cb, cookies: []*http.Cookie{state}})
	c := cookies(w)
	if c[oidcCookie] == nil || c[oidcCookie].MaxAge >= 0 {
		e.t.Error("state cookie not cleared")
	}
	var jar []*http.Cookie
	if c[accessCookie] != nil {
		jar = []*http.Cookie{c[accessCookie], c[refreshCookie]}
	}
	return w, jar
}

// dueForRecheck moves the clock until the session's re-check is due, keeping
// its access token valid by refreshing on the way.
func (e *env) dueForRecheck(jar []*http.Cookie) []*http.Cookie {
	e.t.Helper()
	e.clock.Advance(OIDCRecheck - time.Minute)
	w := e.do(req{method: "POST", path: "/api/v1/auth/refresh", cookies: jar, header: map[string]string{CSRFHeader: "1"}})
	expect(e.t, w, 200, "")
	e.clock.Advance(time.Minute)
	c := cookies(w)
	return []*http.Cookie{c[accessCookie], c[refreshCookie]}
}

func (e *env) me(jar []*http.Cookie) (int, Me) {
	e.t.Helper()
	w := e.do(req{method: "GET", path: "/api/v1/me", cookies: jar})
	if w.Code != 200 {
		return w.Code, Me{}
	}
	return 200, decode[Me](e.t, w)
}

func TestOIDCSignIn(t *testing.T) {
	e, idp := oidcEnv(t)
	e.exec(`INSERT INTO groups (id, name, oidc_group) VALUES ('ga', 'admins', 'reeltinee-admins')`)
	e.exec(`UPDATE groups SET policy = '{"admin": true}' WHERE id = 'ga'`)
	e.exec(`INSERT INTO groups (id, name) VALUES ('gm', 'manual')`)
	e.user("ana", "pw-pw-pw", false) // takes the name the provider will suggest
	idp.addUser(&idpUser{sub: "sub-1", username: "ana", name: "Ana S", email: "ana@example.test", groups: []string{"friends", "unmapped"}})

	w, jar := e.oidcSignIn(idp, "sub-1")
	expect(t, w, 302, "")
	if w.Header().Get("Location") != "/movies" {
		t.Errorf("redirected to %q", w.Header().Get("Location"))
	}
	code, me := e.me(jar)
	if code != 200 || me.Username != "ana-2" || me.DisplayName != "Ana S" || me.Email != "ana@example.test" ||
		me.IsAdmin || !slices.Equal(me.Groups, []string{"friends"}) || me.Session.Method != MethodOIDC {
		t.Fatalf("%d %+v", code, me)
	}
	// auth_time, a minute before, is the sign-in time.
	if !me.Session.SignedInAt.Equal(e.clock.Now().Add(-time.Minute)) {
		t.Errorf("signed in at %v", me.Session.SignedInAt)
	}
	if n := e.count(`SELECT count(*) FROM identities WHERE issuer = ? AND subject = 'sub-1'`, idp.srv.URL); n != 1 {
		t.Error("identity not linked")
	}
	var sealed string
	e.st.R.QueryRow(`SELECT refresh_token FROM identities`).Scan(&sealed)
	if !strings.HasPrefix(sealed, "v1.") || strings.Contains(sealed, "rt-") {
		t.Errorf("provider refresh token stored as %q", sealed)
	}
	e.exec(`INSERT INTO group_members VALUES ('gm', ?)`, me.ID)

	// Next sign-in: linked by sub, not name; groups follow the provider.
	idp.set(func(p *fakeIdP) {
		u := p.users["sub-1"]
		u.username, u.groups = "renamed", []string{"reeltinee-admins"}
	})
	_, jar = e.oidcSignIn(idp, "sub-1")
	_, me2 := e.me(jar)
	if me2.ID != me.ID || !me2.IsAdmin || !slices.Equal(me2.Groups, []string{"admins", "manual"}) {
		t.Fatalf("%+v", me2)
	}
	if n := e.count(`SELECT count(*) FROM users`); n != 2 {
		t.Errorf("%d users", n)
	}
}

func TestOIDCStateAndNonce(t *testing.T) {
	e, idp := oidcEnv(t)
	idp.addUser(&idpUser{sub: "s", username: "a", groups: []string{"friends"}})
	schema := `SELECT count(*) FROM sqlite_master`
	if e.st.Postgres {
		schema = `SELECT count(*) FROM pg_class WHERE relnamespace = 'public'::regnamespace`
	}
	before := e.count(schema)
	start := func() (string, *http.Cookie) {
		w := e.do(req{method: "GET", path: "/api/v1/auth/oidc/start"})
		expect(t, w, 302, "")
		return idp.authorize(w.Header().Get("Location"), "s"), cookies(w)[oidcCookie]
	}
	stateOf := func(cb string) string { return mustURL(t, cb).Query().Get("state") }

	t.Run("no state cookie", func(t *testing.T) {
		cb, _ := start()
		expect(t, e.do(req{method: "GET", path: cb}), 400, "oidc_state")
	})
	t.Run("another browser's state", func(t *testing.T) {
		cb, _ := start()
		_, other := start()
		expect(t, e.do(req{method: "GET", path: cb, cookies: []*http.Cookie{other}}), 400, "oidc_state")
	})
	t.Run("state not issued by Reeltinee", func(t *testing.T) {
		forged := &http.Cookie{Name: "__Host-" + oidcCookie, Value: "forged"}
		expect(t, e.do(req{method: "GET", path: "/api/v1/auth/oidc/callback?code=x&state=forged", cookies: []*http.Cookie{forged}}), 400, "oidc_state")
	})
	t.Run("replayed callback", func(t *testing.T) {
		// The browser drops the cookie; a kept copy still can't replay,
		// as the provider takes each code once.
		cb, c := start()
		expect(t, e.do(req{method: "GET", path: cb, cookies: []*http.Cookie{c}}), 302, "")
		expect(t, e.do(req{method: "GET", path: cb, cookies: []*http.Cookie{c}}), 502, "oidc_exchange")
	})
	t.Run("tampered cookie", func(t *testing.T) {
		cb, c := start()
		v := []byte(c.Value)
		v[len(v)-2] ^= 1
		bad := &http.Cookie{Name: c.Name, Value: string(v)}
		expect(t, e.do(req{method: "GET", path: cb, cookies: []*http.Cookie{bad}}), 400, "oidc_state")
	})
	t.Run("expired", func(t *testing.T) {
		cb, c := start()
		e.clock.Advance(oidcLoginTTL + time.Second)
		expect(t, e.do(req{method: "GET", path: cb, cookies: []*http.Cookie{c}}), 400, "oidc_state")
	})
	t.Run("nonce mismatch", func(t *testing.T) {
		idp.set(func(p *fakeIdP) { p.wrongNonce = true })
		defer idp.set(func(p *fakeIdP) { p.wrongNonce = false })
		cb, c := start()
		expect(t, e.do(req{method: "GET", path: cb, cookies: []*http.Cookie{c}}), 401, "oidc_nonce")
	})
	t.Run("provider error", func(t *testing.T) {
		cb, c := start()
		w := e.do(req{method: "GET", path: "/api/v1/auth/oidc/callback?error=access_denied&state=" + stateOf(cb), cookies: []*http.Cookie{c}})
		expect(t, w, 401, "oidc_denied")
	})
	t.Run("bad code", func(t *testing.T) {
		cb, c := start()
		w := e.do(req{method: "GET", path: "/api/v1/auth/oidc/callback?code=nope&state=" + stateOf(cb), cookies: []*http.Cookie{c}})
		expect(t, w, 502, "oidc_exchange")
	})
	t.Run("return_to off-site", func(t *testing.T) {
		expect(t, e.do(req{method: "GET", path: "/api/v1/auth/oidc/start?return_to=//evil.example"}), 400, "bad_request")
	})
	t.Run("reauth asks the provider to prompt", func(t *testing.T) {
		w := e.do(req{method: "GET", path: "/api/v1/auth/oidc/start?reauth=1"})
		loc := mustURL(t, w.Header().Get("Location")).Query()
		if loc.Get("prompt") != "login" || loc.Get("max_age") != "0" {
			t.Errorf("%v", loc)
		}
	})
	// Starting sign-ins writes nothing: the state lives in the cookie.
	if n := e.count(schema); n != before {
		t.Errorf("schema changed: %d -> %d", before, n)
	}
	for _, table := range []string{"sessions", "refresh_tokens", "identities"} {
		if n := e.count(`SELECT count(*) FROM ` + table + ` WHERE 1 = 0`); n != 0 {
			t.Error(table)
		}
	}
}

// Review: a return path that http.Redirect would clean into "/\\host" sent
// the browser off-site.
func TestOIDCReturnToStaysOnSite(t *testing.T) {
	e, idp := oidcEnv(t)
	idp.addUser(&idpUser{sub: "s", username: "a", groups: []string{"friends"}})
	for _, bad := range []string{`/./\evil.example`, `/a/../\evil.example`, `/%5Cevil.example`, `//evil.example`} {
		w := e.do(req{method: "GET", path: "/api/v1/auth/oidc/start?return_to=" + url.QueryEscape(bad)})
		expect(t, w, 400, "bad_request")
	}
	w := e.do(req{method: "GET", path: "/api/v1/auth/oidc/start?return_to=" + url.QueryEscape("/a/../movies/?q=1")})
	expect(t, w, 302, "")
	cb := idp.authorize(w.Header().Get("Location"), "s")
	w = e.do(req{method: "GET", path: cb, cookies: []*http.Cookie{cookies(w)[oidcCookie]}})
	expect(t, w, 302, "")
	if loc := w.Header().Get("Location"); loc != "/movies/?q=1" {
		t.Errorf("Location %q", loc)
	}
}

func TestOIDCProvisioningRules(t *testing.T) {
	t.Run("creation off", func(t *testing.T) {
		e, idp := oidcEnv(t, func(c *config.Config) { c.OIDC.CreateUsers, c.OIDC.RequireGroup = false, false })
		idp.addUser(&idpUser{sub: "s", username: "a"})
		w, _ := e.oidcSignIn(idp, "s")
		expect(t, w, 403, "not_provisioned")
		// A linked account still signs in.
		e.user("a", "pw-pw-pw", false)
		var uid string
		e.st.R.QueryRow(`SELECT id FROM users WHERE username = 'a'`).Scan(&uid)
		e.exec(`INSERT INTO identities (issuer, subject, user_id, created_at, last_login_at, checked_at) VALUES (?, 's', ?, 0, 0, 0)`, idp.srv.URL, uid)
		w, _ = e.oidcSignIn(idp, "s")
		expect(t, w, 302, "")
	})
	t.Run("group required by default", func(t *testing.T) {
		e, idp := oidcEnv(t) // CreateUsers is on, so RequireGroup is too
		if !e.svc.cfg.OIDC.CreateUsers || !e.svc.cfg.OIDC.RequireGroup {
			t.Fatal("defaults changed")
		}
		idp.addUser(&idpUser{sub: "s", username: "a", groups: []string{"other"}})
		w, _ := e.oidcSignIn(idp, "s")
		expect(t, w, 403, "no_access")
		if n := e.count(`SELECT count(*) FROM users`); n != 0 {
			t.Error("refused person got an account")
		}
		idp.set(func(p *fakeIdP) { p.users["s"].groups = []string{"friends"} })
		w, _ = e.oidcSignIn(idp, "s")
		expect(t, w, 302, "")
	})
	t.Run("no groups claim refused when required", func(t *testing.T) {
		e, idp := oidcEnv(t)
		idp.set(func(p *fakeIdP) { p.infoNoGroups = true })
		idp.addUser(&idpUser{sub: "s", username: "a", groups: []string{"friends"}})
		w, _ := e.oidcSignIn(idp, "s")
		expect(t, w, 403, "no_access")
		// ...but the ID token's groups count when userinfo has none.
		idp.set(func(p *fakeIdP) { p.tokenGroups = true })
		w, _ = e.oidcSignIn(idp, "s")
		expect(t, w, 302, "")
	})
	t.Run("no groups claim drops mapped groups when not required", func(t *testing.T) {
		e, idp := oidcEnv(t, func(c *config.Config) { c.OIDC.RequireGroup = false })
		e.exec(`INSERT INTO groups (id, name, oidc_group, policy) VALUES ('ga', 'admins', 'klieg-admins', '{"admin": true}')`)
		e.exec(`INSERT INTO groups (id, name) VALUES ('gm', 'manual')`)
		idp.addUser(&idpUser{sub: "s", username: "a", groups: []string{"friends", "klieg-admins"}})
		_, jar := e.oidcSignIn(idp, "s")
		if _, me := e.me(jar); !me.IsAdmin {
			t.Fatal("mapped admin group not applied")
		}
		e.exec(`INSERT INTO group_members (group_id, user_id) SELECT 'gm', id FROM users`)
		idp.set(func(p *fakeIdP) { p.infoNoGroups = true })
		w, jar := e.oidcSignIn(idp, "s")
		expect(t, w, 302, "")
		if _, me := e.me(jar); me.IsAdmin {
			t.Error("admin kept without a groups claim")
		}
		if n := e.count(`SELECT count(*) FROM group_members WHERE group_id IN ('ga', 'gf')`); n != 0 {
			t.Errorf("%d provider-mapped memberships kept", n)
		}
		if n := e.count(`SELECT count(*) FROM group_members WHERE group_id = 'gm'`); n != 1 {
			t.Error("unmapped group membership changed")
		}
	})
	t.Run("non-ASCII preferred_username", func(t *testing.T) {
		e, idp := oidcEnv(t)
		idp.addUser(&idpUser{sub: "s1", username: "Ünïcode", email: "Ana.S@example.test", groups: []string{"friends"}})
		idp.addUser(&idpUser{sub: "s2", username: "日本", groups: []string{"friends"}})
		_, jar := e.oidcSignIn(idp, "s1")
		if _, me := e.me(jar); me.Username != "ana.s" {
			t.Errorf("from email: %q", me.Username)
		}
		_, jar = e.oidcSignIn(idp, "s2")
		if _, me := e.me(jar); me.Username != "user" {
			t.Errorf("fallback: %q", me.Username)
		}
	})
	t.Run("disabled", func(t *testing.T) {
		e, idp := oidcEnv(t)
		idp.addUser(&idpUser{sub: "s", username: "a", groups: []string{"friends"}})
		e.oidcSignIn(idp, "s")
		e.exec(`UPDATE users SET disabled = 1`)
		w, _ := e.oidcSignIn(idp, "s")
		expect(t, w, 403, "account_disabled")
	})
}

func TestOIDCRecheck(t *testing.T) {
	e, idp := oidcEnv(t)
	e.exec(`INSERT INTO groups (id, name, oidc_group, policy) VALUES ('ga', 'admins', 'reeltinee-admins', '{"admin": true}')`)
	idp.addUser(&idpUser{sub: "s", username: "ana", groups: []string{"friends", "reeltinee-admins"}})
	_, jar := e.oidcSignIn(idp, "s")
	csrf := map[string]string{CSRFHeader: "1"}
	refresh := func() int {
		w := e.do(req{method: "POST", path: "/api/v1/auth/refresh", cookies: jar, header: csrf})
		if c := cookies(w); w.Code == 200 {
			jar = []*http.Cookie{c[accessCookie], c[refreshCookie]}
		}
		return w.Code
	}
	if _, me := e.me(jar); !me.IsAdmin {
		t.Fatal("not admin from group")
	}

	// Within 15 minutes the provider isn't asked.
	e.clock.Advance(OIDCRecheck - time.Minute)
	refresh()
	e.me(jar)
	if idp.refreshCalls != 0 {
		t.Fatalf("%d provider refreshes before the interval", idp.refreshCalls)
	}

	// After it, the next use refreshes, reads userinfo and applies groups.
	idp.set(func(p *fakeIdP) { p.users["s"].groups = []string{"friends"} })
	e.clock.Advance(2 * time.Minute)
	code, me := e.me(jar)
	if code != 200 || me.IsAdmin || !slices.Equal(me.Groups, []string{"friends"}) {
		t.Fatalf("after group removal: %d %+v", code, me)
	}
	if idp.refreshCalls != 1 {
		t.Errorf("%d provider refreshes", idp.refreshCalls)
	}
	e.me(jar)
	if idp.refreshCalls != 1 {
		t.Error("re-checked again within the interval")
	}

	// A provider outage doesn't end the session; the check is retried later.
	idp.set(func(p *fakeIdP) { p.down = true })
	e.clock.Advance(OIDCRecheck - time.Minute)
	refresh()
	e.clock.Advance(time.Minute)
	if code, _ := e.me(jar); code != 200 {
		t.Fatalf("outage ended the session: %d", code)
	}
	idp.set(func(p *fakeIdP) { p.down = false })
	e.me(jar) // within recheckRetry: not retried yet
	if idp.refreshCalls != 1 {
		t.Errorf("retried during back-off: %d", idp.refreshCalls)
	}
	e.clock.Advance(recheckRetry)
	refresh() // the refresh endpoint re-checks too
	if idp.refreshCalls != 2 {
		t.Errorf("not retried after back-off: %d", idp.refreshCalls)
	}

	// Removed at the provider: within 15 minutes the session ends.
	idp.set(func(p *fakeIdP) { p.users["s"].removed = true })
	e.clock.Advance(OIDCRecheck - time.Minute)
	if code := refresh(); code != 200 {
		t.Fatalf("refresh before re-check due: %d", code)
	}
	e.clock.Advance(time.Minute)
	w := e.do(req{method: "GET", path: "/api/v1/me", cookies: jar})
	expect(t, w, 401, "session_ended")
	if n := e.count(`SELECT count(*) FROM sessions`); n != 0 {
		t.Errorf("%d sessions left", n)
	}
	if !strings.Contains(e.logs.String(), "re-check ended the user's sessions") {
		t.Error("ending not logged")
	}
}

func TestOIDCRecheckConcurrent(t *testing.T) {
	e, idp := oidcEnv(t)
	idp.addUser(&idpUser{sub: "s", username: "ana", groups: []string{"friends"}})
	_, jar := e.oidcSignIn(idp, "s")
	jar = e.dueForRecheck(jar)
	var wg sync.WaitGroup
	codes := make([]int, 6)
	for i := range codes {
		wg.Go(func() { codes[i], _ = e.me(jar) })
	}
	wg.Wait()
	for _, c := range codes {
		if c != 200 {
			// A second refresh with the rotated provider token would fail.
			t.Fatalf("codes %v", codes)
		}
	}
	if idp.refreshCalls != 1 {
		t.Errorf("%d provider refreshes for one due check", idp.refreshCalls)
	}
}

func TestOIDCNoProviderRefreshToken(t *testing.T) {
	e, idp := oidcEnv(t)
	idp.set(func(p *fakeIdP) { p.noRefresh = true })
	idp.addUser(&idpUser{sub: "s", username: "ana", groups: []string{"friends"}})
	_, jar := e.oidcSignIn(idp, "s")
	if code, _ := e.me(jar); code != 200 {
		t.Fatal(code)
	}
	jar = e.dueForRecheck(jar)
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", cookies: jar}), 401, "session_ended")
}

func TestOIDCLazyDiscovery(t *testing.T) {
	e, idp := oidcEnv(t)
	idp.addUser(&idpUser{sub: "s", username: "ana", groups: []string{"friends"}})
	idp.set(func(p *fakeIdP) { p.down = true })
	// The server is up; local sign-in works; OIDC says so plainly.
	e.user("local", "pw-pw-pw", false)
	e.login("local", "pw-pw-pw")
	expect(t, e.do(req{method: "GET", path: "/api/v1/auth/oidc/start"}), 503, "oidc_unavailable")
	idp.set(func(p *fakeIdP) { p.down = false })
	// Not retried at once...
	expect(t, e.do(req{method: "GET", path: "/api/v1/auth/oidc/start"}), 503, "oidc_unavailable")
	// ...but after the retry interval.
	e.clock.Advance(discoveryRetry)
	w, _ := e.oidcSignIn(idp, "s")
	expect(t, w, 302, "")
	if !strings.Contains(e.do(req{method: "GET", path: "/api/v1/server"}).Body.String(), `"oidc"`) {
		t.Error("server info doesn't offer oidc")
	}
}

func TestOIDCDisabled(t *testing.T) {
	e := newEnv(t)
	expect(t, e.do(req{method: "GET", path: "/api/v1/auth/oidc/start"}), 404, "oidc_disabled")
	expect(t, e.do(req{method: "GET", path: "/api/v1/auth/oidc/callback"}), 404, "oidc_disabled")
}

// TestNoSecretsLogged runs every flow and checks no token, code or password
// reached the log.
func TestNoSecretsLogged(t *testing.T) {
	e, idp := oidcEnv(t)
	idp.addUser(&idpUser{sub: "s", username: "ana", groups: []string{"friends"}})
	e.user("local", "local-password", false)
	var secrets []string
	tr := e.login("local", "local-password")
	e.do(req{method: "POST", path: "/api/v1/auth/login", body: LoginRequest{Username: "local", Password: "wrong-password"}})
	secrets = append(secrets, "local-password", "wrong-password", tr.AccessToken, tr.RefreshToken)
	tr2 := e.refresh(tr.RefreshToken)
	secrets = append(secrets, tr2.AccessToken, tr2.RefreshToken)
	p := e.pairStart("TV")
	e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: tr2.AccessToken, body: PairCodeRequest{p.Code}})
	_, _, tv := e.poll(p.DeviceSecret)
	secrets = append(secrets, p.Code, strings.ReplaceAll(p.Code, "-", ""), p.DeviceSecret, tv.AccessToken, tv.RefreshToken)
	_, jar := e.oidcSignIn(idp, "s")
	for _, c := range jar {
		secrets = append(secrets, c.Value)
	}
	jar = e.dueForRecheck(jar)
	if code, _ := e.me(jar); code != 200 || idp.refreshCalls != 1 {
		t.Fatalf("re-check: %d, %d provider refreshes", code, idp.refreshCalls)
	}
	idp.mu.Lock()
	for rt := range idp.refresh {
		secrets = append(secrets, rt)
	}
	for at := range idp.access {
		secrets = append(secrets, at)
	}
	idp.mu.Unlock()
	e.clock.Advance(RefreshGrace + time.Second)
	e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{tr.RefreshToken}}) // reuse

	logs := e.logs.String()
	for _, s := range secrets {
		if s != "" && strings.Contains(logs, s) {
			t.Errorf("log contains a secret (%.6s...)", s)
		}
	}
}

// Review: removal at the provider ended only OIDC sessions; the same
// person's password and paired sessions carried on, and the password
// still worked.
func TestOIDCRemovalEndsAllSessions(t *testing.T) {
	e, idp := oidcEnv(t)
	idp.addUser(&idpUser{sub: "s", username: "ana", groups: []string{"friends"}})
	_, jar := e.oidcSignIn(idp, "s")
	_, me := e.me(jar)
	// The same account also has a password, a password session and a TV.
	hash, _ := HashPassword(context.Background(), "pw-pw-pw")
	e.exec(`INSERT INTO passwords (user_id, hash, updated_at) VALUES (?, ?, 0)`, me.ID, hash)
	pw := e.login("ana", "pw-pw-pw")
	p := e.pairStart("TV")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: pw.AccessToken, body: PairCodeRequest{p.Code}}), 200, "")
	_, _, tv := e.poll(p.DeviceSecret)

	idp.set(func(p *fakeIdP) { p.users["s"].removed = true })
	// The TV alone keeps using Reeltinee; its use triggers the check.
	e.clock.Advance(OIDCRecheck - time.Minute)
	tv = e.refresh(tv.RefreshToken)
	e.clock.Advance(time.Minute)
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: tv.AccessToken}), 401, "session_ended")
	if n := e.count(`SELECT count(*) FROM sessions`); n != 0 {
		t.Errorf("%d sessions left", n)
	}
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{pw.RefreshToken}}), 401, "")
	// The password no longer lets them in, even once the provider is back.
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/login", body: LoginRequest{Username: "ana", Password: "pw-pw-pw"}}), 403, "oidc_reauth_required")
	idp.set(func(p *fakeIdP) { p.users["s"].removed = false })
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/login", body: LoginRequest{Username: "ana", Password: "pw-pw-pw"}}), 403, "oidc_reauth_required")
	// A fresh OIDC sign-in lifts it.
	w, _ := e.oidcSignIn(idp, "s")
	expect(t, w, 302, "")
	e.login("ana", "pw-pw-pw")
}

// A password sign-in of a linked user who is due a check asks the provider
// first.
func TestOIDCPasswordLoginChecksProvider(t *testing.T) {
	e, idp := oidcEnv(t)
	idp.addUser(&idpUser{sub: "s", username: "ana", groups: []string{"friends"}})
	_, jar := e.oidcSignIn(idp, "s")
	_, me := e.me(jar)
	hash, _ := HashPassword(context.Background(), "pw-pw-pw")
	e.exec(`INSERT INTO passwords (user_id, hash, updated_at) VALUES (?, ?, 0)`, me.ID, hash)
	idp.set(func(p *fakeIdP) { p.users["s"].groups = []string{"other"} })
	e.clock.Advance(OIDCRecheck)
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/login", body: LoginRequest{Username: "ana", Password: "pw-pw-pw"}}), 403, "oidc_reauth_required")
	if idp.refreshCalls != 1 {
		t.Errorf("%d provider refreshes", idp.refreshCalls)
	}
}

// Review: a re-check whose userinfo had no groups claim kept the user in
// regardless; now the refreshed ID token's groups count, and no groups at
// all is refused as at sign-in.
func TestOIDCRecheckGroupsFromIDToken(t *testing.T) {
	e, idp := oidcEnv(t)
	e.exec(`INSERT INTO groups (id, name, oidc_group) VALUES ('gk', 'kids', 'kids')`)
	idp.set(func(p *fakeIdP) { p.infoNoGroups, p.tokenGroups = true, true })
	idp.addUser(&idpUser{sub: "s", username: "ana", groups: []string{"friends"}})
	_, jar := e.oidcSignIn(idp, "s")
	idp.set(func(p *fakeIdP) { p.users["s"].groups = []string{"friends", "kids"} })
	jar = e.dueForRecheck(jar)
	code, me := e.me(jar)
	if code != 200 || !slices.Equal(me.Groups, []string{"friends", "kids"}) {
		t.Fatalf("%d %+v", code, me)
	}
	// Neither says: refused, as at sign-in.
	idp.set(func(p *fakeIdP) { p.tokenGroups = false })
	jar = e.dueForRecheck(jar)
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", cookies: jar}), 401, "session_ended")
}

// Review: a missing auth_time counted as a fresh sign-in.
func TestOIDCMissingAuthTime(t *testing.T) {
	e, idp := oidcEnv(t)
	e.exec(`UPDATE groups SET policy = '{"admin": true}' WHERE id = 'gf'`)
	idp.set(func(p *fakeIdP) { p.noAuthTime = true })
	idp.addUser(&idpUser{sub: "s", username: "ana", groups: []string{"friends"}})
	_, jar := e.oidcSignIn(idp, "s")
	_, me := e.me(jar)
	if !me.Session.SignedInAt.Equal(time.Unix(0, 0)) {
		t.Errorf("signed in at %v", me.Session.SignedInAt)
	}
	csrf := map[string]string{CSRFHeader: "1"}
	expect(t, e.do(req{method: "POST", path: "/api/v1/test/admin", cookies: jar, header: csrf}), 403, "reauth_required")

	// With reauth=1 Reeltinee made the provider ask, so now is the sign-in time.
	w := e.do(req{method: "GET", path: "/api/v1/auth/oidc/start?reauth=1"})
	cb := idp.authorize(w.Header().Get("Location"), "s")
	w = e.do(req{method: "GET", path: cb, cookies: []*http.Cookie{cookies(w)[oidcCookie]}})
	expect(t, w, 302, "")
	c := cookies(w)
	jar = []*http.Cookie{c[accessCookie], c[refreshCookie]}
	_, me = e.me(jar)
	if !me.Session.SignedInAt.Equal(e.clock.Now()) {
		t.Errorf("reauth signed in at %v", me.Session.SignedInAt)
	}
	expect(t, e.do(req{method: "POST", path: "/api/v1/test/admin", cookies: jar, header: csrf}), 200, "")
}

// Review: any 4xx from the token endpoint ended the session; a 429 is an
// outage, and only invalid_grant/invalid_client with 400/401 a refusal.
func TestOIDCRecheckRateLimitedIsOutage(t *testing.T) {
	e, idp := oidcEnv(t)
	idp.addUser(&idpUser{sub: "s", username: "ana", groups: []string{"friends"}})
	_, jar := e.oidcSignIn(idp, "s")
	jar = e.dueForRecheck(jar)
	for _, status := range []int{429, 403, 500} {
		idp.set(func(p *fakeIdP) { p.refreshStatus = status })
		if code, _ := e.me(jar); code != 200 {
			t.Fatalf("%d from the provider ended the session: %d", status, code)
		}
		e.clock.Advance(recheckRetry)
	}
	// Three checks; oauth2 tries each refused request twice (auth-style probing).
	if idp.refreshCalls != 6 {
		t.Fatalf("%d provider refreshes", idp.refreshCalls)
	}
	idp.set(func(p *fakeIdP) { p.refreshStatus = 401 })
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", cookies: jar}), 401, "session_ended")
}

// A refresh that rotates the provider's token and then can't read userinfo
// still keeps the new token: the old one no longer works.
func TestOIDCRecheckKeepsRotatedTokenInOutage(t *testing.T) {
	e, idp := oidcEnv(t)
	idp.addUser(&idpUser{sub: "s", username: "ana", groups: []string{"friends"}})
	_, jar := e.oidcSignIn(idp, "s")
	jar = e.dueForRecheck(jar)
	info := idp.userinfoCalls
	idp.set(func(p *fakeIdP) { p.infoDown = true })
	if code, _ := e.me(jar); code != 200 {
		t.Fatalf("outage ended the session: %d", code)
	}
	idp.set(func(p *fakeIdP) { p.infoDown = false })
	e.clock.Advance(recheckRetry)
	if code, _ := e.me(jar); code != 200 {
		t.Fatalf("re-check after the outage: %d", code)
	}
	if idp.refreshCalls != 2 || idp.userinfoCalls-info != 2 {
		t.Fatalf("%d refreshes, %d userinfo", idp.refreshCalls, idp.userinfoCalls-info)
	}
}

// A client that goes away mid-check doesn't cut the check short: the
// rotated token is kept, and nothing is logged as an outage or an error.
func TestOIDCRecheckOutlivesTheRequest(t *testing.T) {
	e, idp := oidcEnv(t)
	idp.addUser(&idpUser{sub: "s", username: "ana", groups: []string{"friends"}})
	_, jar := e.oidcSignIn(idp, "s")
	jar = e.dueForRecheck(jar)
	ctx, cancel := context.WithCancel(context.Background())
	idp.set(func(p *fakeIdP) { p.onRefresh = cancel })
	e.do(req{method: "GET", path: "/api/v1/me", cookies: jar, ctx: ctx})
	idp.set(func(p *fakeIdP) { p.onRefresh = nil })
	if ctx.Err() == nil {
		t.Fatal("request not canceled")
	}
	for _, s := range []string{"provider unreachable", "level=ERROR"} {
		if strings.Contains(e.logs.String(), s) {
			t.Errorf("logged %q:\n%s", s, e.logs.String())
		}
	}
	// The check finished: it isn't due again, and the stored token works.
	if code, _ := e.me(jar); code != 200 || idp.refreshCalls != 1 {
		t.Fatalf("%d after the canceled request, %d refreshes", code, idp.refreshCalls)
	}
	e.clock.Advance(OIDCRecheck + time.Minute)
	jar = e.dueForRecheck(jar)
	if code, _ := e.me(jar); code != 200 || idp.refreshCalls != 2 {
		t.Fatalf("next re-check: %d, %d refreshes", code, idp.refreshCalls)
	}
}

func TestOIDCPendingAccounts(t *testing.T) {
	e, idp := oidcEnv(t)
	yes, no := true, false
	e.exec(`INSERT INTO sources (id, kind, name) VALUES ('j1', 'jellyfin', 'J1'), ('j2', 'jellyfin', 'J2')`)
	pending := func() int { return e.count(`SELECT count(*) FROM pending_source_accounts`) }
	account := func(source, userID string) string {
		var acct string
		e.st.R.QueryRow(`SELECT account_id FROM source_accounts WHERE source_id = ? AND user_id = ?`, source, userID).Scan(&acct)
		return acct
	}
	var applied []string
	e.svc.OnAccountsApplied(func(ids []string) { applied = append(applied, ids...) })

	// First sign-in: the account set aside for the email is theirs, matched
	// without case, and the entry is gone.
	e.exec(`INSERT INTO pending_source_accounts (source_id, email, account_id) VALUES ('j1', 'new@example.test', 'jf-new')`)
	idp.addUser(&idpUser{sub: "s1", username: "new", email: " New@Example.TEST", emailVerified: &yes, groups: []string{"friends"}})
	w, jar := e.oidcSignIn(idp, "s1")
	expect(t, w, 302, "")
	_, me := e.me(jar)
	if got := account("j1", me.ID); got != "jf-new" || pending() != 0 || !slices.Equal(applied, []string{"j1"}) {
		t.Fatalf("account %q, %d pending, applied %v", got, pending(), applied)
	}

	// An existing user keeps the account they have; one on another source
	// is added.
	e.exec(`INSERT INTO pending_source_accounts (source_id, email, account_id) VALUES
		('j1', 'new@example.test', 'jf-other'), ('j2', 'new@example.test', 'jf-2')`)
	applied = nil
	e.oidcSignIn(idp, "s1")
	if account("j1", me.ID) != "jf-new" || account("j2", me.ID) != "jf-2" || pending() != 0 || !slices.Equal(applied, []string{"j2"}) {
		t.Fatalf("j1 %q, j2 %q, %d pending, applied %v", account("j1", me.ID), account("j2", me.ID), pending(), applied)
	}

	// Never by name: an entry under the username isn't theirs.
	e.exec(`INSERT INTO pending_source_accounts (source_id, email, account_id) VALUES ('j1', 'name', 'jf-x')`)
	idp.addUser(&idpUser{sub: "s2", username: "name", groups: []string{"friends"}})
	_, jar = e.oidcSignIn(idp, "s2")
	_, me2 := e.me(jar)
	if account("j1", me2.ID) != "" || pending() != 1 {
		t.Fatal("matched by name")
	}

	// An email the provider says is unverified, in the ID token or in
	// userinfo, or doesn't say is verified, maps nothing and leaves the
	// entry; verified in the token and unverified in userinfo is
	// unverified.
	e.exec(`INSERT INTO pending_source_accounts (source_id, email, account_id) VALUES ('j1', 'unverified@example.test', 'jf-u')`)
	idp.addUser(&idpUser{sub: "s3", username: "u3", email: "unverified@example.test", emailVerified: &no, groups: []string{"friends"}})
	idp.addUser(&idpUser{sub: "s4", username: "u4", email: "unverified@example.test", infoUnverified: true, groups: []string{"friends"}})
	idp.addUser(&idpUser{sub: "s4a", username: "u4a", email: "unverified@example.test", groups: []string{"friends"}})
	idp.addUser(&idpUser{sub: "s4b", username: "u4b", email: "unverified@example.test", emailVerified: &yes, infoUnverified: true, groups: []string{"friends"}})
	for _, sub := range []string{"s3", "s4", "s4a", "s4b"} {
		w, jar = e.oidcSignIn(idp, sub)
		expect(t, w, 302, "")
		_, m := e.me(jar)
		if account("j1", m.ID) != "" || pending() != 2 {
			t.Fatalf("%s: unverified email mapped", sub)
		}
	}
	// ...but one verified, in the ID token (or, below, in userinfo alone), does.
	idp.addUser(&idpUser{sub: "s5", username: "u5", email: "unverified@example.test", emailVerified: &yes, groups: []string{"friends"}})
	_, jar = e.oidcSignIn(idp, "s5")
	_, me5 := e.me(jar)
	if account("j1", me5.ID) != "jf-u" || pending() != 1 {
		t.Fatalf("verified email not mapped: %q", account("j1", me5.ID))
	}
	e.exec(`INSERT INTO pending_source_accounts (source_id, email, account_id) VALUES ('j2', 'info@example.test', 'jf-i')`)
	idp.addUser(&idpUser{sub: "s5b", username: "u5b", email: "info@example.test", infoVerified: true, groups: []string{"friends"}})
	_, jar = e.oidcSignIn(idp, "s5b")
	_, me5b := e.me(jar)
	if account("j2", me5b.ID) != "jf-i" || pending() != 1 {
		t.Fatalf("email verified in userinfo not mapped: %q", account("j2", me5b.ID))
	}

	// A refused sign-in maps nothing.
	e.exec(`INSERT INTO pending_source_accounts (source_id, email, account_id) VALUES ('j1', 'out@example.test', 'jf-out')`)
	idp.addUser(&idpUser{sub: "s6", username: "out", email: "out@example.test", groups: []string{"other"}})
	w, _ = e.oidcSignIn(idp, "s6")
	expect(t, w, 403, "no_access")
	if pending() != 2 || e.count(`SELECT count(*) FROM source_accounts WHERE account_id = 'jf-out'`) != 0 {
		t.Fatal("a refused sign-in took the account")
	}
}

// identities.email is the provider's verified email,
// lower-cased, held by one identity at a time, and kept up to date at
// re-checks; a user's own edit of users.email never touches it.
func TestOIDCIdentityEmail(t *testing.T) {
	e, idp := oidcEnv(t)
	yes, no := true, false
	email := func(sub string) string {
		var v sql.NullString
		e.st.R.QueryRow(`SELECT email FROM identities WHERE subject = ?`, sub).Scan(&v)
		return v.String
	}
	idp.addUser(&idpUser{sub: "s1", username: "ana", email: " Ana@Example.TEST", emailVerified: &yes, infoVerified: true, groups: []string{"friends"}})
	_, jar := e.oidcSignIn(idp, "s1")
	if got := email("s1"); got != "ana@example.test" {
		t.Fatalf("signed in: %q", got)
	}
	// Unverified: none.
	idp.addUser(&idpUser{sub: "s2", username: "bo", email: "bo@example.test", emailVerified: &no, groups: []string{"friends"}})
	e.oidcSignIn(idp, "s2")
	if got := email("s2"); got != "" {
		t.Fatalf("unverified kept: %q", got)
	}
	// The email moves to whoever the provider vouches for last.
	idp.addUser(&idpUser{sub: "s3", username: "cy", email: "ana@example.test", emailVerified: &yes, groups: []string{"friends"}})
	e.oidcSignIn(idp, "s3")
	if email("s1") != "" || email("s3") != "ana@example.test" {
		t.Fatalf("not moved: %q %q", email("s1"), email("s3"))
	}
	// A re-check picks up a change at the provider.
	idp.set(func(p *fakeIdP) { p.users["s1"].email = "ana.new@example.test" })
	jar = e.dueForRecheck(jar)
	if code, _ := e.me(jar); code != 200 {
		t.Fatalf("me: %d", code)
	}
	if got := email("s1"); got != "ana.new@example.test" {
		t.Fatalf("after re-check: %q", got)
	}
	// users.email is the user's to edit; the identity's isn't.
	e.exec(`UPDATE users SET email = 'cy@example.test' WHERE username = 'ana'`)
	if got := email("s1"); got != "ana.new@example.test" {
		t.Fatalf("followed users.email: %q", got)
	}
}
