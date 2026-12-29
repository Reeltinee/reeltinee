package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/config"
)

func TestLogin(t *testing.T) {
	e := newEnv(t)
	uid := e.user("ana", "correct horse", false)
	for _, tc := range []struct {
		name, user, password string
		status               int
		code                 string
	}{
		{"wrong password", "ana", "wrong", 401, "invalid_credentials"},
		{"no such user", "nobody", "correct horse", 401, "invalid_credentials"},
		{"missing password", "ana", "", 400, "bad_request"},
		{"right", "ana", "correct horse", 200, ""},
		{"username ignores case", "ANA", "correct horse", 200, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := e.do(req{method: "POST", path: "/api/v1/auth/login", body: LoginRequest{Username: tc.user, Password: tc.password}})
			expect(t, w, tc.status, tc.code)
			if tc.status != 200 {
				return
			}
			tr := decode[TokenResponse](t, w)
			if !strings.HasPrefix(tr.AccessToken, "ka_") || !strings.HasPrefix(tr.RefreshToken, "kr_") ||
				tr.TokenType != "Bearer" || tr.ExpiresIn != 900 || tr.RefreshExpiresIn != 30*24*3600 ||
				tr.User == nil || tr.User.ID != uid || tr.User.IsAdmin {
				t.Errorf("%+v", tr)
			}
			if len(cookies(w)) != 0 {
				t.Error("token mode set cookies")
			}
		})
	}
	// Only hashes are stored.
	if n := e.count(`SELECT count(*) FROM access_tokens WHERE length(hash) = 32`); n != 2 {
		t.Errorf("%d hashed access tokens", n)
	}
}

func TestLoginDisabled(t *testing.T) {
	e := newEnv(t)
	uid := e.user("ana", "pw-pw-pw", false)
	e.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, uid)
	// The right password answers as the wrong one does, so a guess at a
	// disabled account's password learns nothing, and costs as much.
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/login", body: LoginRequest{Username: "ana", Password: "pw-pw-pw"}}), 401, "invalid_credentials")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/login", body: LoginRequest{Username: "ana", Password: "x"}}), 401, "invalid_credentials")
}

func TestLoginUpgradesPythonHash(t *testing.T) {
	e := newEnv(t)
	e.exec(`INSERT INTO users (id, username) VALUES ('u1', 'old')`)
	e.exec(`INSERT INTO passwords (user_id, hash, updated_at) VALUES ('u1', ?, 0)`, pythonHash)
	e.login("old", "hunter22")
	var h string
	e.st.R.QueryRow(`SELECT hash FROM passwords WHERE user_id = 'u1'`).Scan(&h)
	if !strings.HasPrefix(h, "$argon2id$") {
		t.Fatalf("hash not upgraded: %q", h)
	}
	e.login("old", "hunter22")
}

func TestLoginRateLimit(t *testing.T) {
	login := func(e *env, addr, name, pw string) *httptest.ResponseRecorder {
		return e.do(req{method: "POST", path: "/api/v1/auth/login", addr: addr, body: LoginRequest{Username: name, Password: pw}})
	}
	t.Run("per username and address", func(t *testing.T) {
		e := newEnv(t)
		e.user("ana", "right-password", false)
		for range 5 {
			expect(t, login(e, "198.51.100.1", "ana", "wrong"), 401, "invalid_credentials")
		}
		w := login(e, "198.51.100.1", "ANA", "right-password")
		expect(t, w, 429, "rate_limited")
		if w.Header().Get("Retry-After") != "60" {
			t.Errorf("Retry-After %q", w.Header().Get("Retry-After"))
		}
		// A guesser elsewhere mustn't lock the account's owner out.
		expect(t, login(e, "203.0.113.5", "ana", "right-password"), 200, "")
		e.clock.Advance(time.Minute)
		expect(t, login(e, "198.51.100.1", "ana", "right-password"), 200, "")
	})
	t.Run("per username ceiling", func(t *testing.T) {
		e := newEnv(t)
		e.user("ana", "right-password", false)
		// From many addresses, a few guesses each: 50 an hour in all.
		for i := range 50 {
			expect(t, login(e, fmt.Sprintf("198.51.%d.%d", i/5, i%5+1), "ana", "wrong"), 401, "invalid_credentials")
		}
		expect(t, login(e, "203.0.113.5", "ana", "right-password"), 429, "rate_limited")
		e.clock.Advance(time.Hour / 50)
		expect(t, login(e, "203.0.113.5", "ana", "right-password"), 200, "")
	})
	t.Run("IPv6 by /64", func(t *testing.T) {
		e := newEnv(t)
		for i := range 20 {
			expect(t, login(e, fmt.Sprintf("[2001:db8:1:2::%x]", i+1), fmt.Sprintf("u%d", i), "x"), 401, "")
		}
		expect(t, login(e, "[2001:db8:1:2:ffff::1]", "new", "x"), 429, "rate_limited")
		expect(t, login(e, "[2001:db8:1:3::1]", "new", "x"), 401, "")
	})
	t.Run("busy", func(t *testing.T) {
		e := newEnv(t)
		e.user("ana", "right-password", false)
		old := maxHashWaiters
		maxHashWaiters = 0
		for range cap(hashSlots) {
			hashSlots <- struct{}{}
		}
		w := login(e, "198.51.100.1", "ana", "right-password")
		for range cap(hashSlots) {
			<-hashSlots
		}
		maxHashWaiters = old
		expect(t, w, 503, "busy")
		if w.Header().Get("Retry-After") == "" {
			t.Error("no Retry-After")
		}
		// Not counted against the person.
		for range 5 {
			expect(t, login(e, "198.51.100.1", "ana", "wrong"), 401, "")
		}
	})
	t.Run("per address", func(t *testing.T) {
		e := newEnv(t)
		for i := range 20 {
			w := e.do(req{method: "POST", path: "/api/v1/auth/login", body: LoginRequest{Username: "user" + string(rune('a'+i)), Password: "x"}})
			expect(t, w, 401, "")
		}
		expect(t, e.do(req{method: "POST", path: "/api/v1/auth/login", body: LoginRequest{Username: "new", Password: "x"}}), 429, "rate_limited")
		expect(t, e.do(req{method: "POST", path: "/api/v1/auth/login", addr: "198.51.100.9", body: LoginRequest{Username: "new", Password: "x"}}), 401, "")
	})
	t.Run("successes are free", func(t *testing.T) {
		e := newEnv(t)
		e.user("ana", "right-password", false)
		for range 12 {
			e.login("ana", "right-password")
		}
	})
	t.Run("behind a trusted proxy", func(t *testing.T) {
		e := newEnv(t, func(c *config.Config) {
			c.TrustedProxies = append(c.TrustedProxies, mustPrefix(t, "10.0.0.0/8"))
		})
		for i := range 20 {
			w := e.do(req{method: "POST", path: "/api/v1/auth/login", addr: "10.0.0.2",
				header: map[string]string{"X-Forwarded-For": "203.0.113.7"},
				body:   LoginRequest{Username: "u" + string(rune('a'+i)), Password: "x"}})
			expect(t, w, 401, "")
		}
		// Another client through the same proxy isn't limited.
		w := e.do(req{method: "POST", path: "/api/v1/auth/login", addr: "10.0.0.2",
			header: map[string]string{"X-Forwarded-For": "203.0.113.8"}, body: LoginRequest{Username: "z", Password: "x"}})
		expect(t, w, 401, "")
		w = e.do(req{method: "POST", path: "/api/v1/auth/login", addr: "10.0.0.2",
			header: map[string]string{"X-Forwarded-For": "203.0.113.7"}, body: LoginRequest{Username: "z", Password: "x"}})
		expect(t, w, 429, "rate_limited")
	})
}

func TestBearerAndMe(t *testing.T) {
	e := newEnv(t)
	uid := e.user("ana", "pw-pw-pw", false)
	e.exec(`INSERT INTO groups (id, name) VALUES ('g1', 'family')`)
	e.exec(`INSERT INTO group_members VALUES ('g1', ?)`, uid)
	tr := e.login("ana", "pw-pw-pw")

	expect(t, e.do(req{method: "GET", path: "/api/v1/me"}), 401, "unauthenticated")
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: "ka_nope"}), 401, "invalid_token")
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", header: map[string]string{"Authorization": "Basic abc"}}), 401, "invalid_token")
	w := e.do(req{method: "GET", path: "/api/v1/me", bearer: tr.AccessToken})
	expect(t, w, 200, "")
	me := decode[Me](t, w)
	if me.ID != uid || me.Username != "ana" || len(me.Groups) != 1 || me.Groups[0] != "family" ||
		me.Session == nil || me.Session.ID != tr.SessionID || me.Session.Method != MethodPassword ||
		me.HasPassword == nil || !*me.HasPassword {
		t.Errorf("%+v %+v", me, me.Session)
	}
	if w.Header().Get("WWW-Authenticate") != "" {
		t.Error("WWW-Authenticate on success")
	}

	// Access tokens last 15 minutes.
	e.clock.Advance(AccessTTL - time.Second)
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: tr.AccessToken}), 200, "")
	e.clock.Advance(time.Second)
	w = e.do(req{method: "GET", path: "/api/v1/me", bearer: tr.AccessToken})
	expect(t, w, 401, "invalid_token")
	if !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Bearer") {
		t.Error("no WWW-Authenticate")
	}
}

func TestDisablingEndsAccess(t *testing.T) {
	e := newEnv(t)
	uid := e.user("ana", "pw-pw-pw", false)
	tr := e.login("ana", "pw-pw-pw")
	e.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, uid)
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: tr.AccessToken}), 403, "account_disabled")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{tr.RefreshToken}}), 403, "account_disabled")
}

func (e *env) refresh(token string) TokenResponse {
	e.t.Helper()
	w := e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{token}})
	expect(e.t, w, 200, "")
	return decode[TokenResponse](e.t, w)
}

func TestRefreshRotation(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw", false)
	t0 := e.login("ana", "pw-pw-pw")

	t1 := e.refresh(t0.RefreshToken)
	if t1.RefreshToken == t0.RefreshToken || t1.AccessToken == t0.AccessToken || t1.SessionID != t0.SessionID {
		t.Fatalf("not rotated: %+v", t1)
	}
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: t1.AccessToken}), 200, "")
	// The old access token runs out on its own.
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: t0.AccessToken}), 200, "")

	// A retry with the old token inside the grace window gets the same successor.
	e.clock.Advance(RefreshGrace)
	retry := e.refresh(t0.RefreshToken)
	if retry.RefreshToken != t1.RefreshToken {
		t.Fatal("retry in the grace window got a different refresh token")
	}
	t2 := e.refresh(t1.RefreshToken)

	// After the window, the old token is a copy: the whole session ends.
	e.clock.Advance(time.Second)
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{t0.RefreshToken}}), 401, "token_reused")
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: t2.AccessToken}), 401, "invalid_token")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{t2.RefreshToken}}), 401, "invalid_token")
	if n := e.count(`SELECT count(*) FROM sessions`); n != 0 {
		t.Errorf("%d sessions left", n)
	}
	if !strings.Contains(e.logs.String(), "refresh token reused") {
		t.Error("reuse not logged")
	}
}

// Review: a retry in the grace window returned the successor even after
// it had itself been used, handing a live token to whoever held the old.
func TestRefreshGraceOnlyForUnusedSuccessor(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw", false)
	t0 := e.login("ana", "pw-pw-pw")
	t1 := e.refresh(t0.RefreshToken)
	e.refresh(t1.RefreshToken) // the successor is used
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{t0.RefreshToken}}), 401, "token_reused")
	if n := e.count(`SELECT count(*) FROM sessions`); n != 0 {
		t.Errorf("%d sessions left", n)
	}
}

func TestRefreshReuseOfOlderGeneration(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw", false)
	t0 := e.login("ana", "pw-pw-pw")
	t1 := e.refresh(t0.RefreshToken)
	e.clock.Advance(time.Minute)
	t2 := e.refresh(t1.RefreshToken)
	e.clock.Advance(time.Minute)
	e.refresh(t2.RefreshToken)
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{t0.RefreshToken}}), 401, "token_reused")
}

func TestRefreshConcurrent(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw", false)
	t0 := e.login("ana", "pw-pw-pw")
	var wg sync.WaitGroup
	got := make([]string, 8)
	for i := range got {
		wg.Go(func() {
			w := e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{t0.RefreshToken}})
			if w.Code == 200 {
				got[i] = decode[TokenResponse](t, w).RefreshToken
			}
		})
	}
	wg.Wait()
	for i, g := range got {
		if g == "" || g != got[0] {
			t.Fatalf("request %d got %q, first got %q", i, g, got[0])
		}
	}
	if n := e.count(`SELECT count(*) FROM refresh_tokens WHERE rotated_at IS NULL`); n != 1 {
		t.Errorf("%d current refresh tokens", n)
	}
}

func TestRefreshSlidingExpiry(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw", false)
	tr := e.login("ana", "pw-pw-pw")
	for range 3 {
		e.clock.Advance(RefreshTTL - time.Hour)
		tr = e.refresh(tr.RefreshToken)
	}
	e.clock.Advance(RefreshTTL)
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{tr.RefreshToken}}), 401, "invalid_token")
}

func TestRefreshBadRequests(t *testing.T) {
	e := newEnv(t)
	for _, tc := range []struct {
		name, body string
		status     int
		code       string
	}{
		{"unknown token", `{"refresh_token":"kr_nope"}`, 401, "invalid_token"},
		{"empty token", `{"refresh_token":""}`, 400, "bad_request"},
		{"unknown field", `{"token":"x"}`, 400, "bad_request"},
		{"no body, no cookie", ``, 401, "invalid_token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expect(t, e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: tc.body}), tc.status, tc.code)
		})
	}
}

func TestCookieMode(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw", false)
	csrf := map[string]string{CSRFHeader: "1"}
	body := LoginRequest{Username: "ana", Password: "pw-pw-pw", Cookie: true}

	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/login", body: body}), 403, "csrf_required")
	w := e.do(req{method: "POST", path: "/api/v1/auth/login", body: body, header: csrf})
	expect(t, w, 200, "")
	tr := decode[TokenResponse](t, w)
	if tr.AccessToken != "" || tr.RefreshToken != "" {
		t.Error("cookie mode returned tokens in the body")
	}
	c := cookies(w)
	access, refresh := c[accessCookie], c[refreshCookie]
	if access == nil || refresh == nil {
		t.Fatalf("cookies %v", c)
	}
	for _, ck := range []*http.Cookie{access, refresh} {
		if !ck.HttpOnly || !ck.Secure || ck.SameSite != http.SameSiteLaxMode {
			t.Errorf("%s flags: %+v", ck.Name, ck)
		}
	}
	// __Host- names on https: the cookies can't be set by a sibling
	// subdomain or for another path.
	if access.Name != "__Host-reeltinee_access" || refresh.Name != "__Host-reeltinee_refresh" {
		t.Errorf("names %q %q", access.Name, refresh.Name)
	}
	if access.Path != "/" || access.MaxAge != 900 || refresh.Path != "/" || refresh.MaxAge != 30*24*3600 || access.Domain != "" {
		t.Errorf("access %s %d, refresh %s %d", access.Path, access.MaxAge, refresh.Path, refresh.MaxAge)
	}
	jar := []*http.Cookie{access, refresh}

	// Safe methods need only the cookie; unsafe ones the CSRF header too.
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", cookies: jar}), 200, "")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", cookies: jar, body: PairCodeRequest{"AAAA-AAAA"}}), 403, "csrf_required")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", cookies: jar, header: csrf, body: PairCodeRequest{"AAAA-AAAA"}}), 404, "pairing_not_found")
	// A bearer request needs no CSRF header.
	bearer := e.login("ana", "pw-pw-pw")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: bearer.AccessToken, body: PairCodeRequest{"AAAA-AAAA"}}), 404, "pairing_not_found")

	// Refresh by cookie.
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/refresh", cookies: jar}), 403, "csrf_required")
	w = e.do(req{method: "POST", path: "/api/v1/auth/refresh", cookies: jar, header: csrf})
	expect(t, w, 200, "")
	if decode[TokenResponse](t, w).RefreshToken != "" {
		t.Error("cookie refresh returned the token in the body")
	}
	c = cookies(w)
	if c[refreshCookie] == nil || c[refreshCookie].Value == refresh.Value {
		t.Fatal("refresh cookie not rotated")
	}
	jar = []*http.Cookie{c[accessCookie], c[refreshCookie]}

	// Signing in again in the same browser replaces its session.
	before := e.count(`SELECT count(*) FROM sessions`)
	w = e.do(req{method: "POST", path: "/api/v1/auth/login", body: body, header: csrf, cookies: jar})
	expect(t, w, 200, "")
	if after := e.count(`SELECT count(*) FROM sessions`); after != before {
		t.Errorf("sessions %d -> %d", before, after)
	}
	c = cookies(w)
	jar = []*http.Cookie{c[accessCookie], c[refreshCookie]}

	// Logout by cookie needs the header, ends the session and clears the cookies.
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/logout", cookies: jar}), 403, "csrf_required")
	w = e.do(req{method: "POST", path: "/api/v1/auth/logout", cookies: jar, header: csrf})
	expect(t, w, 204, "")
	if c := cookies(w); c[accessCookie] == nil || c[accessCookie].MaxAge >= 0 || c[refreshCookie].MaxAge >= 0 {
		t.Errorf("cookies not cleared: %v", c)
	}
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", cookies: jar}), 401, "invalid_token")
}

func TestCookiesNotSecureOnHTTP(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.BaseURL = mustURL(t, "http://tv.lan:8080") })
	e.user("ana", "pw-pw-pw", false)
	w := e.do(req{method: "POST", path: "/api/v1/auth/login", header: map[string]string{CSRFHeader: "1"},
		body: LoginRequest{Username: "ana", Password: "pw-pw-pw", Cookie: true}})
	expect(t, w, 200, "")
	c := cookies(w)[accessCookie]
	if c.Secure || c.Name != accessCookie {
		t.Errorf("on an http base URL: %+v", c)
	}
	// And they work.
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", cookies: []*http.Cookie{c}}), 200, "")
	if !strings.Contains(e.logs.String(), "not https") {
		t.Error("no warning for a non-https, non-loopback base URL")
	}
}

func TestLogout(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw", false)
	t.Run("bearer", func(t *testing.T) {
		tr := e.login("ana", "pw-pw-pw")
		expect(t, e.do(req{method: "POST", path: "/api/v1/auth/logout", bearer: tr.AccessToken}), 204, "")
		expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: tr.AccessToken}), 401, "invalid_token")
		expect(t, e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{tr.RefreshToken}}), 401, "invalid_token")
	})
	t.Run("refresh token", func(t *testing.T) {
		tr := e.login("ana", "pw-pw-pw")
		expect(t, e.do(req{method: "POST", path: "/api/v1/auth/logout", body: RefreshRequest{tr.RefreshToken}}), 204, "")
		expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: tr.AccessToken}), 401, "invalid_token")
	})
	t.Run("nothing to end", func(t *testing.T) {
		expect(t, e.do(req{method: "POST", path: "/api/v1/auth/logout"}), 204, "")
	})
}

func TestDevices(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw", false)
	e.user("sam", "pw-pw-pw", false)
	phone := e.login("ana", "pw-pw-pw")
	e.clock.Advance(2 * time.Minute)
	w := e.do(req{method: "POST", path: "/api/v1/auth/login", body: LoginRequest{Username: "ana", Password: "pw-pw-pw", DeviceName: "Living room", DeviceKind: "tv"}})
	tv := decode[TokenResponse](t, w)
	sam := e.login("sam", "pw-pw-pw")

	w = e.do(req{method: "GET", path: "/api/v1/me/devices", bearer: phone.AccessToken})
	expect(t, w, 200, "")
	list := decode[DeviceList](t, w).Items
	if len(list) != 2 {
		t.Fatalf("%d devices: %+v", len(list), list)
	}
	byID := map[string]Device{}
	for _, d := range list {
		byID[d.ID] = d
	}
	if d := byID[tv.SessionID]; d.Name != "Living room" || d.Kind != "tv" || d.Method != MethodPassword || d.Current {
		t.Errorf("tv %+v", d)
	}
	if d := byID[phone.SessionID]; !d.Current || !d.LastSeenAt.After(d.CreatedAt) {
		t.Errorf("phone %+v (the request should have touched last_seen)", d)
	}

	expect(t, e.do(req{method: "DELETE", path: "/api/v1/me/devices/" + sam.SessionID, bearer: phone.AccessToken}), 404, "not_found")
	expect(t, e.do(req{method: "DELETE", path: "/api/v1/me/devices/nope", bearer: phone.AccessToken}), 404, "not_found")
	expect(t, e.do(req{method: "DELETE", path: "/api/v1/me/devices/" + tv.SessionID, bearer: phone.AccessToken}), 204, "")
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: tv.AccessToken}), 401, "invalid_token")
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: sam.AccessToken}), 200, "")
}

func TestRequireAdmin(t *testing.T) {
	e := newEnv(t)
	e.user("admin", "pw-pw-pw", true)
	uid := e.user("ana", "pw-pw-pw", false)
	admin := e.login("admin", "pw-pw-pw")
	user := e.login("ana", "pw-pw-pw")

	expect(t, e.do(req{method: "POST", path: "/api/v1/test/admin"}), 401, "unauthenticated")
	expect(t, e.do(req{method: "POST", path: "/api/v1/test/admin", bearer: user.AccessToken}), 403, "forbidden")
	expect(t, e.do(req{method: "POST", path: "/api/v1/test/admin", bearer: admin.AccessToken}), 200, "")

	// An hour on, still signed in (refreshed), but not recently enough.
	e.clock.Advance(AdminReauth - time.Minute)
	admin = e.refresh(admin.RefreshToken)
	expect(t, e.do(req{method: "POST", path: "/api/v1/test/admin", bearer: admin.AccessToken}), 200, "")
	e.clock.Advance(2 * time.Minute)
	expect(t, e.do(req{method: "POST", path: "/api/v1/test/admin", bearer: admin.AccessToken}), 403, "reauth_required")
	expect(t, e.do(req{method: "GET", path: "/api/v1/test/user", bearer: admin.AccessToken}), 200, "")
	fresh := e.login("admin", "pw-pw-pw")
	expect(t, e.do(req{method: "POST", path: "/api/v1/test/admin", bearer: fresh.AccessToken}), 200, "")

	// Admin can come from a group's policy.
	e.exec(`INSERT INTO groups (id, name, policy) VALUES ('ga', 'admins', '{"admin": true}')`)
	e.exec(`INSERT INTO group_members VALUES ('ga', ?)`, uid)
	user = e.login("ana", "pw-pw-pw")
	expect(t, e.do(req{method: "POST", path: "/api/v1/test/admin", bearer: user.AccessToken}), 200, "")
}

func TestBootstrap(t *testing.T) {
	ctx := context.Background()
	admin := func(name, pw string) func(*config.Config) {
		return func(c *config.Config) { c.Admin = config.Admin{Username: name, Password: pw} }
	}
	t.Run("creates the first admin", func(t *testing.T) {
		e := newEnv(t, admin("root", "a long password"))
		if err := e.svc.Bootstrap(ctx); err != nil {
			t.Fatal(err)
		}
		tr := e.login("root", "a long password")
		if !tr.User.IsAdmin {
			t.Error("not admin")
		}
		if err := e.svc.Bootstrap(ctx); err != nil {
			t.Fatal(err)
		}
		if n := e.count(`SELECT count(*) FROM users`); n != 1 {
			t.Errorf("%d users after a second start", n)
		}
		if strings.Contains(e.logs.String(), "a long password") {
			t.Error("password logged")
		}
	})
	t.Run("not once users exist", func(t *testing.T) {
		e := newEnv(t, admin("root", "a long password"))
		e.user("ana", "pw-pw-pw", false)
		if err := e.svc.Bootstrap(ctx); err != nil {
			t.Fatal(err)
		}
		if n := e.count(`SELECT count(*) FROM users WHERE username = 'root'`); n != 0 {
			t.Error("admin created alongside existing users")
		}
		// ana is no admin, and nobody else is: said at startup.
		if !strings.Contains(e.logs.String(), "no enabled admin") {
			t.Error("no warning without an admin")
		}
	})
	t.Run("an admin by group policy is an admin", func(t *testing.T) {
		e := newEnv(t)
		uid := e.user("ana", "pw-pw-pw", false)
		e.exec(`INSERT INTO groups (id, name, policy) VALUES ('ga', 'admins', '{"admin": true}')`)
		e.exec(`INSERT INTO group_members VALUES ('ga', ?)`, uid)
		if err := e.svc.Bootstrap(ctx); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(e.logs.String(), "no enabled admin") {
			t.Error("warned with an admin by group")
		}
	})
	t.Run("short password", func(t *testing.T) {
		e := newEnv(t, admin("root", "short"))
		if err := e.svc.Bootstrap(ctx); err == nil {
			t.Error("short password accepted")
		}
	})
	t.Run("username rules", func(t *testing.T) {
		for _, name := range []string{"röot", "a b", "root@home"} {
			if err := newEnv(t, admin(name, "a long password")).svc.Bootstrap(ctx); err == nil {
				t.Errorf("%q accepted", name)
			}
		}
		e := newEnv(t, admin("Root", "a long password"))
		if err := e.svc.Bootstrap(ctx); err != nil {
			t.Fatal(err)
		}
		if n := e.count(`SELECT count(*) FROM users WHERE username = 'root'`); n != 1 {
			t.Error("not stored lower-case")
		}
		e.login("ROOT", "a long password")
	})
	t.Run("provider only, no users", func(t *testing.T) {
		e, _ := oidcEnv(t)
		if err := e.svc.Bootstrap(ctx); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(e.logs.String(), "get ordinary accounts") {
			t.Error("no warning with only a provider")
		}
	})
	t.Run("nothing set", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.Bootstrap(ctx); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(e.logs.String(), "REELTINEE_ADMIN_USERNAME") {
			t.Error("no hint logged")
		}
	})
}

func TestCleanup(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw", false)
	tr := e.login("ana", "pw-pw-pw")
	e.refresh(tr.RefreshToken)
	e.do(req{method: "POST", path: "/api/v1/auth/pair/start", body: PairStartRequest{}})
	e.clock.Advance(RefreshTTL + time.Hour)
	if err := e.svc.cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"sessions", "access_tokens", "refresh_tokens", "pairings"} {
		if n := e.count(`SELECT count(*) FROM ` + table); n != 0 {
			t.Errorf("%s: %d rows left", table, n)
		}
	}
}

func TestServerAdvertisesMethods(t *testing.T) {
	e := newEnv(t)
	w := e.do(req{method: "GET", path: "/api/v1/server"})
	if !strings.Contains(w.Body.String(), `"sign_in":["password","pairing"]`) {
		t.Errorf("%s", w.Body)
	}
}

func TestPasswordLoginHosts(t *testing.T) {
	e := newEnv(t, func(c *config.Config) {
		c.PasswordLoginHosts = []string{"reeltinee-server.reeltinee-server:8080", "localhost"}
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	})
	e.user("ana", "pw-pw-pw", false)
	login := func(host string, header map[string]string) *httptest.ResponseRecorder {
		return e.do(req{method: "POST", path: "/api/v1/auth/login", host: host, header: header,
			body: LoginRequest{Username: "ana", Password: "pw-pw-pw"}})
	}
	methods := func(host string) string {
		return e.do(req{method: "GET", path: "/api/v1/server", host: host}).Body.String()
	}
	for _, host := range []string{"reeltinee-server.reeltinee-server:8080", "REELTINEE-SERVER.reeltinee-server:8080", "localhost", "localhost:8080"} {
		expect(t, login(host, nil), 200, "")
		if !strings.Contains(methods(host), `"sign_in":["password","pairing"]`) {
			t.Errorf("%s: %s", host, methods(host))
		}
	}
	for _, host := range []string{"media.example.com", "reeltinee-server.reeltinee-server", "reeltinee-server.reeltinee-server:9090"} {
		expect(t, login(host, nil), 403, "password_login_disabled")
		if !strings.Contains(methods(host), `"sign_in":["pairing"]`) {
			t.Errorf("%s: %s", host, methods(host))
		}
	}
	// A forwarded host, even from a trusted proxy, does not count.
	expect(t, login("media.example.com", map[string]string{"X-Forwarded-Host": "localhost"}), 403, "password_login_disabled")
}

func TestPasswordLoginOff(t *testing.T) {
	e, idp := oidcEnv(t, func(c *config.Config) {
		c.PasswordLoginOff, c.PasswordLoginHosts, c.OIDC.Name = true, []string{"localhost"}, "Pocket ID"
	})
	_ = idp
	e.user("ana", "pw-pw-pw", false)
	w := e.do(req{method: "POST", path: "/api/v1/auth/login", host: "localhost",
		body: LoginRequest{Username: "ana", Password: "pw-pw-pw"}})
	expect(t, w, 403, "password_login_disabled")
	body := e.do(req{method: "GET", path: "/api/v1/server", host: "localhost"}).Body.String()
	if !strings.Contains(body, `"sign_in":["pairing","oidc"],"oidc_name":"Pocket ID"`) {
		t.Errorf("%s", body)
	}
}

func TestPasswordLoginHostsPrivate(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.PasswordLoginHosts = []string{"private"} })
	e.user("ana", "pw-pw-pw", false)
	for host, ok := range map[string]bool{
		"10.42.3.7:8080": true, "10.42.3.7": true, "192.168.1.2:8080": true, "172.16.0.1": true,
		"100.64.1.1:8080": true, "127.0.0.1:8080": true, "[::1]:8080": true, "[fd00::5]": true,
		"media.example.com": false, "8.8.8.8:8080": false, "172.32.0.1": false,
		"localhost": false, "10.0.0.1.nip.io": false, "[2001:db8::1]:8080": false,
	} {
		w := e.do(req{method: "POST", path: "/api/v1/auth/login", host: host, addr: "10.42.0.9",
			body: LoginRequest{Username: "ana", Password: "pw-pw-pw"}})
		if (w.Code == 200) != ok {
			t.Errorf("%s: %d %s", host, w.Code, w.Body)
		}
	}
	// A private Host from a client on the internet (a proxy that passes
	// Host through) doesn't count: the Host header is the client's.
	for _, addr := range []string{"8.8.8.8", "192.0.2.1"} {
		w := e.do(req{method: "POST", path: "/api/v1/auth/login", host: "10.42.3.7:8080", addr: addr,
			body: LoginRequest{Username: "ana", Password: "pw-pw-pw"}})
		expect(t, w, 403, "password_login_disabled")
	}
}

// A browser signed in before the rename from Klieg keeps its session: the old
// cookie names and CSRF header are read, and the next refresh moves it to
// the new names and expires the old ones.
func TestLegacyCookieNames(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw", false)
	w := e.do(req{method: "POST", path: "/api/v1/auth/login", header: map[string]string{CSRFHeader: "1"},
		body: LoginRequest{Username: "ana", Password: "pw-pw-pw", Cookie: true}})
	expect(t, w, 200, "")
	c := cookies(w)
	old := []*http.Cookie{
		{Name: "__Host-klieg_access", Value: c[accessCookie].Value},
		{Name: "__Host-klieg_refresh", Value: c[refreshCookie].Value},
	}
	oldCSRF := map[string]string{"X-Klieg-CSRF": "1"}
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", cookies: old}), 200, "")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/refresh", cookies: old}), 403, "csrf_required")
	w = e.do(req{method: "POST", path: "/api/v1/auth/refresh", cookies: old[1:], header: oldCSRF})
	expect(t, w, 200, "")
	c = cookies(w)
	if c[accessCookie] == nil || c[accessCookie].Value == "" || c[refreshCookie] == nil || c[refreshCookie].Value == "" {
		t.Fatalf("refresh set no new cookies: %v", c)
	}
	for _, name := range []string{"klieg_access", "klieg_refresh"} {
		if ck := c[name]; ck == nil || ck.MaxAge != -1 || ck.Name != "__Host-"+name {
			t.Errorf("old cookie %s not expired: %+v", name, ck)
		}
	}
	jar := []*http.Cookie{c[accessCookie], c[refreshCookie]}
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", cookies: jar}), 200, "")
}

// Model a revocation between the password check and the write transaction
// with a frozen read view and a current writer. No scheduling assumptions.
func TestLoginRecheckInTransaction(t *testing.T) {
	e := newEnv(t)
	id := e.user("ana", "password-test", false)
	var hash string
	if err := e.st.R.QueryRow("SELECT hash FROM passwords WHERE user_id=?", id).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	before := newEnv(t)
	before.exec("INSERT INTO users(id,username) VALUES(?,'ana')", id)
	before.exec("INSERT INTO passwords(user_id,hash,updated_at) VALUES(?,?,0)", id, hash)
	e.exec("UPDATE users SET oidc_revoked_at=1 WHERE id=?", id)
	saved := e.st.R
	defer func() { e.st.R = saved }()
	e.st.R = before.st.R
	w := e.do(req{method: "POST", path: "/api/v1/auth/login", body: LoginRequest{Username: "ana", Password: "password-test"}})
	if w.Code != 403 {
		t.Errorf("login status %d", w.Code)
	}
	var n int
	if err := saved.QueryRow("SELECT count(*) FROM sessions WHERE user_id=?", id).Scan(&n); err != nil || n != 0 {
		t.Errorf("sessions %d, err %v", n, err)
	}
}
