package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/id"
)

func TestHouseholdInvitations(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	pw := id.Token(18)
	e.user("manager", pw, true)
	admin := e.login("manager", pw).AccessToken
	path := "/api/v1/admin/households/" + h.id + "/invitations"
	create := func() invitation {
		w := e.do(req{method: "POST", path: path, bearer: admin})
		if w.Code != 201 {
			t.Fatalf("issue returned %d", w.Code)
		}
		var v invitation
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.ID == "" || v.Token == "" {
			t.Fatal("no invitation")
		}
		if strings.Contains(e.logs.String(), v.Token) {
			t.Fatal("credential in log")
		}
		return v
	}
	accept := func(v invitation, name string) int {
		return e.do(req{method: "POST", path: "/api/v1/auth/invitations/accept", body: map[string]string{"username": name, "token": v.Token, "password": pw}}).Code
	}
	expect(t, e.do(req{method: "POST", path: path, bearer: h.phone.AccessToken}), 403, "forbidden")
	v := create()
	w := e.do(req{method: "GET", path: path, bearer: admin})
	if w.Code != 200 || strings.Contains(w.Body.String(), v.Token) || !strings.Contains(w.Body.String(), v.ID) {
		t.Fatal("unsafe list")
	}
	if accept(v, "sam") != 409 || accept(v, "taylor") != 204 || accept(v, "repeat") != 404 {
		t.Fatal("collision, redemption or replay")
	}
	m := h.me(e.login("taylor", pw).AccessToken)
	if m.IsAdmin || m.Kids || m.Household.ID != h.id || m.Profile.ID != m.ID {
		t.Fatal("wrong access or default")
	}
	v = create()
	expect(t, e.do(req{method: "DELETE", path: path + "/" + v.ID, bearer: admin}), 204, "")
	if accept(v, "revoked") != 404 {
		t.Fatal("revocation")
	}
	v = create()
	e.clock.Advance(7 * 24 * time.Hour)
	if accept(v, "expired") != 404 {
		t.Fatal("expiry")
	}
}

func TestInvitationLastSlot(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	pw := id.Token(18)
	e.user("manager", pw, true)
	admin := e.login("manager", pw).AccessToken
	w := e.do(req{method: "POST", path: "/api/v1/admin/households/" + h.id + "/invitations", bearer: admin})
	var v invitation
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.Token == "" {
		t.Fatal("no invitation")
	}
	for i := 3; i < MaxProfilesPerHousehold; i++ {
		e.exec(`INSERT INTO profiles (id,household_id,name) VALUES (?,?,'adult')`, id.New(), h.id)
	}
	accept := func(name string) int {
		return e.do(req{method: "POST", path: "/api/v1/auth/invitations/accept", body: map[string]string{"username": name, "token": v.Token, "password": pw}}).Code
	}
	if accept("full") != 409 {
		t.Fatal("capacity not rechecked")
	}
	e.exec(`DELETE FROM profiles WHERE id=?`, h.alex)
	results := make(chan int, 2)
	for _, name := range []string{"first", "second"} {
		go func() { results <- accept(name) }()
	}
	a, b := <-results, <-results
	if (a == 204) == (b == 204) {
		t.Fatalf("concurrent redemption %d %d", a, b)
	}
}

func TestInvitationsUnavailable(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	pw := id.Token(18)
	e.user("manager", pw, true)
	admin := e.login("manager", pw).AccessToken
	issue := req{method: "POST", path: "/api/v1/admin/households/" + h.id + "/invitations", bearer: admin}
	accept := req{method: "POST", path: "/api/v1/auth/invitations/accept"}
	e.svc.cfg.Profiles = false
	for _, r := range []req{issue, accept} {
		expect(t, e.do(r), 404, "profiles_off")
	}
	e.svc.cfg.Profiles = true
	e.svc.cfg.PasswordLoginOff = true
	for _, r := range []req{issue, accept} {
		expect(t, e.do(r), 403, "password_login_disabled")
	}
}

// Let a merge end the issuing admin's session between the middleware
// check and the household lock. The kept household still exists.
func TestInvitationCannotOutliveIssuingSessionDuringMerge(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	e.exec(`UPDATE users SET is_admin=1 WHERE id=?`, h.login)
	handler := e.svc.RequireAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.exec(`DELETE FROM sessions WHERE id=?`, SessionFrom(r.Context()).ID)
		e.svc.invite(w, r)
	}))
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.SetPathValue("household", h.id)
	r.Header.Set("Authorization", "Bearer "+h.phone.AccessToken)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "session_ended") {
		t.Fatalf("expected an ended session, got status %d", w.Code)
	}
	var n int
	if err := e.st.R.QueryRow(`SELECT count(*) FROM household_invitations`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("found %d links after revocation, err=%v", n, err)
	}
}

func TestInvitationRequiresCurrentAdmin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		group  bool
		change string
		want   int
	}{
		{"disabled", false, "UPDATE users SET disabled=1 WHERE id=?", 404},
		{"demoted", false, "UPDATE users SET is_admin=0 WHERE id=?", 404},
		{"provider revoked", false, "UPDATE users SET oidc_revoked_at=1 WHERE id=?", 404},
		{"group removed", true, "DELETE FROM group_members WHERE user_id=?", 404},
		{"group admin signed out", true, "DELETE FROM sessions WHERE user_id=?", 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHousehold(t)
			e := h.e
			pw := id.Token(18)
			uid := e.user("manager", pw, !tc.group)
			if tc.group {
				e.exec(`INSERT INTO groups (id, name, policy) VALUES ('ga', 'admins', '{"admin":true}')`)
				e.exec(`INSERT INTO group_members (group_id,user_id) VALUES ('ga',?)`, uid)
			}
			admin := e.login("manager", pw)
			w := e.do(req{method: "POST", path: "/api/v1/admin/households/" + h.id + "/invitations", bearer: admin.AccessToken})
			var v invitation
			if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Token == "" {
				t.Fatalf("could not issue invitation, got status %d", w.Code)
			}
			e.exec(tc.change, uid)
			w = e.do(req{method: "POST", path: "/api/v1/auth/invitations/accept", body: map[string]string{
				"token": v.Token, "username": "newmember", "password": pw,
			}})
			if w.Code != tc.want {
				t.Fatalf("accept returned %d, want %d", w.Code, tc.want)
			}
			if tc.want == 404 {
				if !strings.Contains(w.Body.String(), "invalid_invitation") {
					t.Fatal("expected the same response as an invalid link")
				}
				var n int
				if err := e.st.R.QueryRow(`SELECT count(*) FROM users WHERE username='newmember'`).Scan(&n); err != nil || n != 0 {
					t.Fatalf("unexpected new logins %d, err=%v", n, err)
				}
			}
		})
	}
}
