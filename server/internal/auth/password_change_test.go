package auth

import (
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/config"
)

// changePassword asks to change the password as the session with token.
func (e *env) changePassword(token, current, next string) req {
	return req{method: "POST", path: "/api/v1/me/password", bearer: token,
		body: ChangePasswordRequest{CurrentPassword: current, NewPassword: next}}
}

func TestChangePassword(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "old-password", false)
	e.user("sam", "sams-password", false)
	phone := e.login("ana", "old-password")
	tv := e.login("ana", "old-password")
	sam := e.login("sam", "sams-password")

	expect(t, e.do(req{method: "POST", path: "/api/v1/me/password",
		body: ChangePasswordRequest{CurrentPassword: "old-password", NewPassword: "new-password"}}), 401, "unauthenticated")
	// 403, not 401: the session is fine, the password isn't.
	expect(t, e.do(e.changePassword(phone.AccessToken, "not-the-password", "new-password")), 403, "invalid_credentials")
	for _, c := range []struct{ current, next string }{
		{"old-password", ""},
		{"", "new-password"},
		{"old-password", "short"},
		{"old-password", strings.Repeat("x", MaxPasswordLen+1)},
		{"old-password", "old-password"},
	} {
		expect(t, e.do(e.changePassword(phone.AccessToken, c.current, c.next)), 400, "bad_request")
	}
	expect(t, e.do(req{method: "POST", path: "/api/v1/me/password", bearer: phone.AccessToken,
		body: `{"current_password": "old-password", "new_password": "new-password", "extra": 1}`}), 400, "bad_request")
	// Nothing so far changed anything.
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: tv.AccessToken}), 200, "")

	expect(t, e.do(e.changePassword(phone.AccessToken, "old-password", "new-password")), 204, "")
	// The session that asked stays; the user's others end, no one else's.
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: phone.AccessToken}), 200, "")
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: tv.AccessToken}), 401, "invalid_token")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{tv.RefreshToken}}), 401, "invalid_token")
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: sam.AccessToken}), 200, "")
	if n := e.count(`SELECT count(*) FROM sessions s JOIN users u ON u.id = s.user_id WHERE u.username = 'ana'`); n != 1 {
		t.Errorf("%d sessions of ana's, want the one that asked", n)
	}
	// The new password signs in; the old one doesn't.
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/login", body: LoginRequest{Username: "ana", Password: "old-password"}}), 401, "invalid_credentials")
	e.login("ana", "new-password")
	e.login("sam", "sams-password")
	for _, secret := range []string{"old-password", "new-password", "not-the-password"} {
		if strings.Contains(e.logs.String(), secret) {
			t.Errorf("the log has %q", secret)
		}
	}
	if !strings.Contains(e.logs.String(), "password changed") {
		t.Error("the change wasn't logged")
	}
}

// An account without a password (it signs in with OIDC, or was paired)
// has none to change.
func TestChangePasswordWithoutOne(t *testing.T) {
	e := newEnv(t)
	uid := e.user("ana", "old-password", false)
	tr := e.login("ana", "old-password")
	w := e.do(req{method: "GET", path: "/api/v1/me", bearer: tr.AccessToken})
	if me := decode[Me](t, w); me.HasPassword == nil || !*me.HasPassword {
		t.Errorf("has_password %v, want true", me.HasPassword)
	}
	e.exec(`DELETE FROM passwords WHERE user_id = ?`, uid)
	w = e.do(req{method: "GET", path: "/api/v1/me", bearer: tr.AccessToken})
	expect(t, w, 200, "")
	if me := decode[Me](t, w); me.HasPassword == nil || *me.HasPassword {
		t.Errorf("has_password %v, want false", me.HasPassword)
	}
	if !strings.Contains(w.Body.String(), `"has_password":false`) {
		t.Errorf("GET /me leaves has_password out: %s", w.Body)
	}
	expect(t, e.do(e.changePassword(tr.AccessToken, "old-password", "new-password")), 400, "no_password")
	if n := e.count(`SELECT count(*) FROM passwords`); n != 0 {
		t.Errorf("%d passwords, want none made", n)
	}
}

// Where password sign-in isn't offered, neither is changing one.
func TestChangePasswordHosts(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.PasswordLoginHosts = []string{"localhost"} })
	e.user("ana", "old-password", false)
	w := e.do(req{method: "POST", path: "/api/v1/auth/login", host: "localhost",
		body: LoginRequest{Username: "ana", Password: "old-password"}})
	expect(t, w, 200, "")
	tr := decode[TokenResponse](t, w)
	change := e.changePassword(tr.AccessToken, "old-password", "new-password")
	change.host = "tv.example.com"
	expect(t, e.do(change), 403, "password_login_disabled")
	change.host = "localhost"
	expect(t, e.do(change), 204, "")
}

// Wrong current passwords count against the sign-in limits; right ones
// don't.
func TestChangePasswordRateLimit(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "old-password", false)
	tr := e.login("ana", "old-password")
	for range 5 {
		expect(t, e.do(e.changePassword(tr.AccessToken, "a-wrong-guess", "new-password")), 403, "invalid_credentials")
	}
	w := e.do(e.changePassword(tr.AccessToken, "old-password", "new-password"))
	expect(t, w, 429, "rate_limited")
	if w.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	// From another address the same account still can.
	change := e.changePassword(tr.AccessToken, "old-password", "new-password")
	change.addr = "198.51.100.9"
	expect(t, e.do(change), 204, "")
	// And changing it took nothing from that address's allowance.
	for i := range 6 {
		next := "new-password"
		change := e.changePassword(tr.AccessToken, next+strings.Repeat("!", i), next+strings.Repeat("!", i+1))
		change.addr = "198.51.100.9"
		expect(t, e.do(change), 204, "")
	}
}
