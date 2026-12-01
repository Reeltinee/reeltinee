package auth

import "testing"

// Review: a TV pairing approved before a password
// change could still be collected after it, for a fresh 30-day session.
func TestPasswordChangeDropsApprovedPairings(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "old-password", false)
	phone := e.login("ana", "old-password")
	p := e.pairStart("TV")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: phone.AccessToken, body: PairCodeRequest{p.Code}}), 200, "")
	expect(t, e.do(e.changePassword(phone.AccessToken, "old-password", "new-password")), 204, "")
	if code, status, _ := e.poll(p.DeviceSecret); code != 404 || status != "pairing_not_found" {
		t.Errorf("poll after the change: %d %s, want 404 pairing_not_found", code, status)
	}
	// A pairing started after the change still works.
	p2 := e.pairStart("TV")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: phone.AccessToken, body: PairCodeRequest{p2.Code}}), 200, "")
	if code, status, _ := e.poll(p2.DeviceSecret); code != 200 || status != "approved" {
		t.Errorf("new pairing: %d %s", code, status)
	}
}

// Review: another site's form POST (no Lax cookie, no
// CSRF header) to logout or refresh must not clear the browser's cookies.
func TestCrossSitePostClearsNoCookies(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/api/v1/auth/logout", "/api/v1/auth/refresh"} {
		w := e.do(req{method: "POST", path: path})
		if got := w.Result().Cookies(); len(got) != 0 {
			t.Errorf("%s with no cookie set %d cookies", path, len(got))
		}
		w = e.do(req{method: "POST", path: path, header: map[string]string{CSRFHeader: "1"}})
		if got := w.Result().Cookies(); len(got) == 0 {
			t.Errorf("%s from the app (CSRF header) cleared nothing", path)
		}
	}
}

// Unknown and pending polls are answered without the write connection;
// they answer as before.
func TestPairPollReadFirst(t *testing.T) {
	e := newEnv(t)
	if code, status, _ := e.poll("kd_nope"); code != 404 || status != "pairing_not_found" {
		t.Errorf("unknown: %d %s", code, status)
	}
	p := e.pairStart("TV")
	w := e.do(req{method: "POST", path: "/api/v1/auth/pair/poll", body: PairPollRequest{p.DeviceSecret}})
	expect(t, w, 200, "")
	if got := decode[PairPending](t, w); got.Status != "pending" || got.Interval != 5 {
		t.Errorf("pending: %+v", got)
	}
}

// Codex on the fix: a cross-site form can carry a refresh token of its own
// in the body; that ends its own session but must not clear the browser's
// cookies.
func TestLogoutByBodyTokenClearsNoCookies(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw", false)
	tr := e.login("ana", "pw-pw-pw")
	w := e.do(req{method: "POST", path: "/api/v1/auth/logout", body: RefreshRequest{tr.RefreshToken}})
	expect(t, w, 204, "")
	if got := w.Result().Cookies(); len(got) != 0 {
		t.Errorf("logout by body token set %d cookies", len(got))
	}
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{tr.RefreshToken}}), 401, "invalid_token")
}

// Codex on the fix: an approval whose session ended while it was in
// flight approves nothing.
func TestPairApproveNeedsALiveSession(t *testing.T) {
	e := newEnv(t)
	uid := e.user("ana", "pw-pw-pw", false)
	phone := e.login("ana", "pw-pw-pw")
	p := e.pairStart("TV")
	// The session row goes, as a racing password change takes it. (Here the
	// request's own authentication already fails; the update's EXISTS guard
	// covers the window between authentication and the update.)
	e.exec(`DELETE FROM sessions WHERE user_id = ?`, uid)
	w := e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: phone.AccessToken, body: PairCodeRequest{p.Code}})
	if w.Code == 200 {
		t.Fatal("approved by an ended session")
	}
	if n := e.count(`SELECT count(*) FROM pairings WHERE status = 'approved'`); n != 0 {
		t.Errorf("%d approved pairings", n)
	}
}
