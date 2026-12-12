package api

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/source"
)

// login signs in with a password and returns the response.
func (e *env) login(username, password string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.do("POST", "/api/v1/auth/login", "", map[string]any{"username": username, "password": password})
}

func (e *env) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.st.R.QueryRowContext(context.Background(), q, args...).Scan(&n); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	return n
}

// drainRecheck reports whether a playback recheck was asked for, and
// clears the request.
func (e *env) drainRecheck() bool {
	select {
	case <-e.svc.plays.recheck:
		return true
	default:
		return false
	}
}

func TestUsersAuthz(t *testing.T) {
	e := newEnv(t)
	_, user := e.user("ann", false)
	_, admin := e.user("root", true)
	for _, r := range []struct{ method, path string }{
		{"GET", "/api/v1/admin/users"},
		{"POST", "/api/v1/admin/users"},
		{"GET", "/api/v1/admin/users/x"},
		{"PATCH", "/api/v1/admin/users/x"},
		{"DELETE", "/api/v1/admin/users/x"},
	} {
		expect(t, e.do(r.method, r.path, "", "{}"), http.StatusUnauthorized, "")
		expect(t, e.do(r.method, r.path, user, "{}"), http.StatusForbidden, "forbidden")
	}

	// A cookie request that changes something needs the CSRF header.
	cookie := func(method, path string, csrf bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(`{"disabled": false}`))
		r.AddCookie(&http.Cookie{Name: "__Host-reeltinee_access", Value: admin})
		if csrf {
			r.Header.Set(auth.CSRFHeader, "1")
		}
		w := httptest.NewRecorder()
		e.api.ServeHTTP(w, r)
		return w
	}
	expect(t, cookie("GET", "/api/v1/admin/users", false), http.StatusOK, "")
	annID := decode[UserList](t, cookie("GET", "/api/v1/admin/users", false)).Users[0].ID
	expect(t, cookie("PATCH", "/api/v1/admin/users/"+annID, false), http.StatusForbidden, "csrf_required")
	expect(t, cookie("PATCH", "/api/v1/admin/users/"+annID, true), http.StatusOK, "")
}

func TestUserCreateAndList(t *testing.T) {
	e := newEnv(t)
	rootID, admin := e.user("root", true)
	const pw = "correct horse battery"

	for _, body := range []map[string]any{
		{"username": "", "password": pw},
		{"username": "has space", "password": pw},
		{"username": strings.Repeat("a", 65), "password": pw},
		{"username": "zoë", "password": pw},
		{"username": "ann", "password": "short"},
		{"username": "ann", "password": strings.Repeat("x", auth.MaxPasswordLen+1)},
		{"username": "ann", "password": pw, "bogus": true},
		{"username": "ann", "password": pw, "display_name": "a\x00b"},
	} {
		expect(t, e.do("POST", "/api/v1/admin/users", admin, body), http.StatusBadRequest, "bad_request")
	}

	w := e.do("POST", "/api/v1/admin/users", admin, map[string]any{"username": "Ann", "password": pw, "display_name": " Ann B "})
	expect(t, w, http.StatusCreated, "")
	if strings.Contains(w.Body.String(), pw) || strings.Contains(w.Body.String(), "argon2") {
		t.Fatalf("the response gives the password away: %s", w.Body.String())
	}
	ann := decode[AdminUser](t, w)
	if ann.Username != "ann" || ann.DisplayName != "Ann B" || ann.Admin || ann.AdminFlag || ann.Disabled ||
		!ann.SignIn.Password || ann.SignIn.OIDC || ann.SignIn.Devices != 0 || ann.LastSeenAt != nil || len(ann.Groups) != 0 {
		t.Fatalf("created %+v", ann)
	}
	if !strings.Contains(w.Body.String(), `"oidc":[]`) {
		t.Fatalf("no identities should be an empty list: %s", w.Body.String())
	}
	// Duplicates, whatever the case.
	expect(t, e.do("POST", "/api/v1/admin/users", admin, map[string]any{"username": "ANN", "password": pw}),
		http.StatusConflict, "username_taken")
	expect(t, e.do("POST", "/api/v1/admin/users", admin, map[string]any{"username": "root", "password": pw}),
		http.StatusConflict, "username_taken")

	// The new user signs in with the password, an admin one is an admin.
	expect(t, e.login("ann", pw), http.StatusOK, "")
	expect(t, e.login("ann", pw+"x"), http.StatusUnauthorized, "invalid_credentials")
	w = e.do("POST", "/api/v1/admin/users", admin, map[string]any{"username": "boss", "password": pw, "admin": true})
	expect(t, w, http.StatusCreated, "")
	if u := decode[AdminUser](t, w); !u.Admin || !u.AdminFlag {
		t.Fatalf("admin created as %+v", u)
	}
	tok := decode[auth.TokenResponse](t, e.login("boss", pw)).AccessToken
	expect(t, e.do("GET", "/api/v1/admin/users", tok, nil), http.StatusOK, "")

	// Admin by group, groups and devices in the list.
	g := decode[Group](t, e.do("POST", "/api/v1/admin/groups", admin, map[string]any{"name": "ops", "policy": map[string]any{"admin": true}}))
	expect(t, e.do("PUT", "/api/v1/admin/groups/"+g.ID+"/members/"+ann.ID, admin, nil), http.StatusOK, "")
	e.exec(`INSERT INTO identities (issuer, subject, user_id, created_at, last_login_at, checked_at) VALUES ('https://id', 's1', ?, 0, 0, ?)`,
		ann.ID, time.Now().Unix())
	list := decode[UserList](t, e.do("GET", "/api/v1/admin/users", admin, nil)).Users
	var names []string
	for _, u := range list {
		names = append(names, u.Username)
	}
	if !slices.Equal(names, []string{"ann", "boss", "root"}) {
		t.Fatalf("users %v", names)
	}
	got := list[0]
	if !got.Admin || got.AdminFlag || !got.SignIn.OIDC || got.SignIn.Devices != 1 || got.LastSeenAt == nil ||
		len(got.Groups) != 1 || got.Groups[0] != (UserGroup{ID: g.ID, Name: "ops", Admin: true}) {
		t.Fatalf("ann listed as %+v", got)
	}
	if len(got.OIDC) != 1 || got.OIDC[0] != (UserIdentity{Issuer: "https://id", Subject: "s1"}) || list[1].OIDC == nil || len(list[1].OIDC) != 0 {
		t.Fatalf("identities %+v, %+v", got.OIDC, list[1].OIDC)
	}
	if root := list[2]; root.ID != rootID || root.SignIn.Password || root.SignIn.Devices != 1 {
		t.Fatalf("root listed as %+v", root)
	}

	// One user.
	if u := decode[AdminUser](t, e.do("GET", "/api/v1/admin/users/"+ann.ID, admin, nil)); u.ID != ann.ID || len(u.Groups) != 1 || len(u.OIDC) != 1 {
		t.Fatalf("got %+v", u)
	}
	expect(t, e.do("GET", "/api/v1/admin/users/nope", admin, nil), http.StatusNotFound, "not_found")
	if strings.Contains(e.logs.String(), pw) {
		t.Fatal("a password was logged")
	}
}

func TestUserDisable(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	const pw = "correct horse battery"
	ann := decode[AdminUser](t, f.do("POST", "/api/v1/admin/users", admin, map[string]any{"username": "ann", "password": pw}))
	tok := decode[auth.TokenResponse](t, f.login("ann", pw)).AccessToken
	_, other := f.user("bob", false) // another session, a TV's say
	f.exec(`UPDATE sessions SET user_id = ? WHERE id IN (SELECT session_id FROM access_tokens WHERE hash = ?)`, ann.ID, hashOf(other))
	f.exec(`INSERT INTO pairings (id, code_hash, secret_hash, status, user_id, approved_at, created_at, expires_at)
		VALUES ('p1', ?, ?, 'approved', ?, 0, 0, ?)`, []byte{1}, []byte{2}, ann.ID, time.Now().Add(time.Hour).Unix())
	src := f.playSource(admin, "fakeplay", "films")
	tk := f.play(tok, source.Ref{Source: src, Item: "m1"}, "chrome")
	f.drainRecheck()

	w := f.do("PATCH", "/api/v1/admin/users/"+ann.ID, admin, map[string]any{"disabled": true})
	expect(t, w, http.StatusOK, "")
	if u := decode[AdminUser](t, w); !u.Disabled || u.SignIn.Devices != 0 {
		t.Fatalf("disabled user %+v", u)
	}
	if n := f.count(`SELECT count(*) FROM sessions WHERE user_id = ?`, ann.ID); n != 0 {
		t.Errorf("%d sessions left", n)
	}
	if n := f.count(`SELECT count(*) FROM pairings WHERE user_id = ?`, ann.ID); n != 0 {
		t.Errorf("%d pairings left", n)
	}
	expect(t, f.do("GET", "/api/v1/home", tok, nil), http.StatusUnauthorized, "")
	expect(t, f.do("GET", "/api/v1/home", other, nil), http.StatusUnauthorized, "")
	if !f.drainRecheck() {
		t.Error("disabling asked for no playback recheck")
	}
	f.svc.recheck(context.Background(), true)
	if f.svc.plays.get(tk.ID) != nil {
		t.Error("the disabled user's ticket kept")
	}
	expect(t, f.login("ann", pw), http.StatusUnauthorized, "invalid_credentials")

	// Enabled again, they can sign in.
	w = f.do("PATCH", "/api/v1/admin/users/"+ann.ID, admin, map[string]any{"disabled": false})
	expect(t, w, http.StatusOK, "")
	if decode[AdminUser](t, w).Disabled {
		t.Fatal("still disabled")
	}
	expect(t, f.login("ann", pw), http.StatusOK, "")

	expect(t, f.do("PATCH", "/api/v1/admin/users/nope", admin, map[string]any{"disabled": true}), http.StatusNotFound, "not_found")
	expect(t, f.do("PATCH", "/api/v1/admin/users/"+ann.ID, admin, map[string]any{"disabled": "yes"}), http.StatusBadRequest, "bad_request")
}

func hashOf(tok string) []byte {
	h := sha256.Sum256([]byte(tok))
	return h[:]
}

func TestUserAdminRules(t *testing.T) {
	e := newEnv(t)
	rootID, root := e.user("root", true)
	bobID, _ := e.user("bob", false)

	// Not themselves.
	expect(t, e.do("PATCH", "/api/v1/admin/users/"+rootID, root, map[string]any{"disabled": true}), http.StatusConflict, "own_account")
	expect(t, e.do("DELETE", "/api/v1/admin/users/"+rootID, root, nil), http.StatusConflict, "own_account")
	// Not the last enabled admin.
	expect(t, e.do("PATCH", "/api/v1/admin/users/"+rootID, root, map[string]any{"admin": false}), http.StatusConflict, "last_admin")
	if e.count(`SELECT is_admin FROM users WHERE id = ?`, rootID) != 1 {
		t.Fatal("the refused change was kept")
	}
	// A disabled admin doesn't count.
	expect(t, e.do("PATCH", "/api/v1/admin/users/"+bobID, root, map[string]any{"admin": true, "disabled": true}), http.StatusOK, "")
	expect(t, e.do("PATCH", "/api/v1/admin/users/"+rootID, root, map[string]any{"admin": false}), http.StatusConflict, "last_admin")
	// An admin by group keeps being one when their own flag is cleared.
	g := decode[Group](t, e.do("POST", "/api/v1/admin/groups", root, map[string]any{"name": "ops", "policy": map[string]any{"admin": true}}))
	expect(t, e.do("PUT", "/api/v1/admin/groups/"+g.ID+"/members/"+rootID, root, nil), http.StatusOK, "")
	w := e.do("PATCH", "/api/v1/admin/users/"+rootID, root, map[string]any{"admin": false})
	expect(t, w, http.StatusOK, "")
	if u := decode[AdminUser](t, w); !u.Admin || u.AdminFlag {
		t.Fatalf("root %+v", u)
	}
	// With another enabled admin, an admin can be demoted and deleted.
	expect(t, e.do("PATCH", "/api/v1/admin/users/"+bobID, root, map[string]any{"disabled": false}), http.StatusOK, "")
	expect(t, e.do("PATCH", "/api/v1/admin/users/"+bobID, root, map[string]any{"admin": false}), http.StatusOK, "")
	expect(t, e.do("PATCH", "/api/v1/admin/users/"+bobID, root, map[string]any{"admin": true}), http.StatusOK, "")
	expect(t, e.do("DELETE", "/api/v1/admin/users/"+bobID, root, nil), http.StatusNoContent, "")
}

func TestUserPasswordReset(t *testing.T) {
	e := newEnv(t)
	rootID, root := e.user("root", true)
	const pw, pw2 = "correct horse battery", "staple-staple-staple"
	ann := decode[AdminUser](t, e.do("POST", "/api/v1/admin/users", root, map[string]any{"username": "ann", "password": pw}))
	tok := decode[auth.TokenResponse](t, e.login("ann", pw)).AccessToken

	expect(t, e.do("PATCH", "/api/v1/admin/users/"+ann.ID, root, map[string]any{"password": "short"}), http.StatusBadRequest, "bad_request")
	w := e.do("PATCH", "/api/v1/admin/users/"+ann.ID, root, map[string]any{"password": pw2})
	expect(t, w, http.StatusOK, "")
	if strings.Contains(w.Body.String(), pw2) {
		t.Fatal("the response gives the password away")
	}
	expect(t, e.do("GET", "/api/v1/home", tok, nil), http.StatusUnauthorized, "")
	expect(t, e.login("ann", pw), http.StatusUnauthorized, "invalid_credentials")
	expect(t, e.login("ann", pw2), http.StatusOK, "")

	// A user with no password (OIDC only) can be given one.
	bobID, _ := e.user("bob", false)
	w = e.do("PATCH", "/api/v1/admin/users/"+bobID, root, map[string]any{"password": pw})
	expect(t, w, http.StatusOK, "")
	if !decode[AdminUser](t, w).SignIn.Password {
		t.Fatal("no password after setting one")
	}
	expect(t, e.login("bob", pw), http.StatusOK, "")

	// Their own: the admin's other sessions end, this one stays.
	e.exec(`INSERT INTO passwords (user_id, hash, updated_at) VALUES (?, ?, 0)`, rootID, mustHash(t, pw))
	second := decode[auth.TokenResponse](t, e.login("root", pw)).AccessToken
	expect(t, e.do("PATCH", "/api/v1/admin/users/"+rootID, root, map[string]any{"password": pw2}), http.StatusOK, "")
	expect(t, e.do("GET", "/api/v1/admin/users", root, nil), http.StatusOK, "")
	expect(t, e.do("GET", "/api/v1/home", second, nil), http.StatusUnauthorized, "")

	if logs := e.logs.String(); strings.Contains(logs, pw) || strings.Contains(logs, pw2) {
		t.Fatal("a password was logged")
	}
}

func TestUserProfileEdit(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	ann := decode[AdminUser](t, e.do("POST", "/api/v1/admin/users", root, map[string]any{"username": "ann", "password": "correct horse battery"}))
	url := "/api/v1/admin/users/" + ann.ID

	w := e.do("PATCH", url, root, map[string]any{"display_name": "  Ann Lee ", "email": " ann@example.com "})
	expect(t, w, http.StatusOK, "")
	if u := decode[AdminUser](t, w); u.DisplayName != "Ann Lee" || u.Email != "ann@example.com" {
		t.Fatalf("patched %+v", u)
	}
	if u := decode[AdminUser](t, e.do("GET", url, root, nil)); u.DisplayName != "Ann Lee" || u.Email != "ann@example.com" {
		t.Fatalf("got %+v", u)
	}
	// Absent fields stay; an empty email clears.
	w = e.do("PATCH", url, root, map[string]any{"email": ""})
	expect(t, w, http.StatusOK, "")
	if u := decode[AdminUser](t, w); u.DisplayName != "Ann Lee" || u.Email != "" {
		t.Fatalf("cleared %+v", u)
	}

	for _, bad := range []string{"ann", "@example.com", "ann@", "a@b@c", "a b@example.com", strings.Repeat("a", 250) + "@b.co"} {
		expect(t, e.do("PATCH", url, root, map[string]any{"email": bad}), http.StatusBadRequest, "bad_request")
	}
	expect(t, e.do("PATCH", url, root, map[string]any{"display_name": strings.Repeat("é", 129)}), http.StatusBadRequest, "bad_request")
	expect(t, e.do("PATCH", url, root, map[string]any{"display_name": strings.Repeat("é", 128)}), http.StatusOK, "")

	// An OIDC-linked user's name and email come from the provider.
	e.exec(`INSERT INTO identities (issuer, subject, user_id, created_at, last_login_at, checked_at) VALUES ('https://idp', 's1', ?, 0, 0, 0)`, ann.ID)
	expect(t, e.do("PATCH", url, root, map[string]any{"display_name": "Other"}), http.StatusConflict, "managed_by_oidc")
	expect(t, e.do("PATCH", url, root, map[string]any{"email": "x@example.com"}), http.StatusConflict, "managed_by_oidc")
	cur := decode[AdminUser](t, e.do("GET", url, root, nil))
	if cur.Email != "" || cur.DisplayName != strings.Repeat("é", 128) {
		t.Fatalf("changed despite refusal: %+v", cur)
	}
	expect(t, e.do("PATCH", url, root, map[string]any{"display_name": cur.DisplayName, "email": cur.Email}), http.StatusOK, "")
}

func mustHash(t *testing.T, pw string) string {
	t.Helper()
	h, err := auth.HashPassword(context.Background(), pw)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestUserDelete(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	annID, ann := e.user("ann", false)
	bobID, _ := e.user("bob", false)
	src := e.source(root, "fake", "films", map[string]any{"url": "http://192.0.2.1/"})
	per := e.source(root, "fakeuser", "jelly", map[string]any{"url": "http://192.0.2.2/"})
	g := decode[Group](t, e.do("POST", "/api/v1/admin/groups", root, map[string]any{"name": "kids"}))
	now := time.Now().Unix()
	for _, uid := range []string{annID, bobID} {
		expect(t, e.do("PUT", "/api/v1/admin/groups/"+g.ID+"/members/"+uid, root, nil), http.StatusOK, "")
		expect(t, e.do("PUT", "/api/v1/admin/sources/"+per+"/accounts/"+uid, root, map[string]any{"account_id": "acct-" + uid}), http.StatusOK, "")
		e.exec(`INSERT INTO passwords (user_id, hash, updated_at) VALUES (?, 'x', 0)`, uid)
		e.exec(`INSERT INTO identities (issuer, subject, user_id, created_at, last_login_at, checked_at) VALUES ('https://id', ?, ?, 0, 0, ?)`, uid, uid, now)
		e.exec(`INSERT INTO pairings (id, code_hash, secret_hash, status, user_id, approved_at, created_at, expires_at)
			VALUES (?, ?, ?, 'approved', ?, 0, 0, ?)`, id.New(), []byte("c"+uid), []byte("s"+uid), uid, now+60)
		e.exec(`INSERT INTO watch_state (profile_id, source_id, item_id, position_ms, duration_ms, updated_at) VALUES (?, ?, 'm1', 1, 2, 0)`, uid, src)
		e.exec(`INSERT INTO favorites (profile_id, source_id, item_id, created_at) VALUES (?, ?, 'm1', 0)`, uid, src)
		e.exec(`INSERT INTO live_views (profile_id, source_id, item_id, count, last_at) VALUES (?, ?, 'c1', 1, 0)`, uid, src)
	}
	tables := []string{"sessions", "passwords", "identities", "pairings", "group_members", "source_accounts", "watch_state", "favorites", "live_views"}
	e.drainRecheck()

	expect(t, e.do("DELETE", "/api/v1/admin/users/"+annID, root, nil), http.StatusNoContent, "")
	if !e.drainRecheck() {
		t.Error("deleting asked for no playback recheck")
	}
	// The per-person tables are the profile's: a login's own profile has
	// its id and goes with its household when the login does.
	tables = append(tables, "households", "profiles", "household_logins")
	for _, table := range tables {
		col := "user_id"
		switch table {
		case "watch_state", "favorites", "live_views":
			col = "profile_id"
		case "households", "profiles":
			col = "id"
		}
		if n := e.count(`SELECT count(*) FROM `+table+` WHERE `+col+` = ?`, annID); n != 0 {
			t.Errorf("%d rows of %s left", n, table)
		}
		if n := e.count(`SELECT count(*) FROM `+table+` WHERE `+col+` = ?`, bobID); n == 0 {
			t.Errorf("bob's %s went too", table)
		}
	}
	expect(t, e.do("GET", "/api/v1/home", ann, nil), http.StatusUnauthorized, "")
	expect(t, e.do("GET", "/api/v1/admin/users/"+annID, root, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("DELETE", "/api/v1/admin/users/"+annID, root, nil), http.StatusNotFound, "not_found")
	if gs := decode[Group](t, e.do("GET", "/api/v1/admin/groups/"+g.ID, root, nil)); len(gs.Members) != 1 || gs.Members[0].UserID != bobID {
		t.Fatalf("members %+v", gs.Members)
	}
}

func TestGroupChangesKeepAnAdmin(t *testing.T) {
	e := newEnv(t)
	rootID, root := e.user("root", true)
	g := decode[Group](t, e.do("POST", "/api/v1/admin/groups", root, map[string]any{"name": "ops", "policy": map[string]any{"admin": true}}))
	expect(t, e.do("PUT", "/api/v1/admin/groups/"+g.ID+"/members/"+rootID, root, nil), http.StatusOK, "")
	// root is now an admin only by the group.
	expect(t, e.do("PATCH", "/api/v1/admin/users/"+rootID, root, map[string]any{"admin": false}), http.StatusOK, "")

	expect(t, e.do("DELETE", "/api/v1/admin/groups/"+g.ID+"/members/"+rootID, root, nil), http.StatusConflict, "last_admin")
	expect(t, e.do("DELETE", "/api/v1/admin/groups/"+g.ID, root, nil), http.StatusConflict, "last_admin")
	expect(t, e.do("PATCH", "/api/v1/admin/groups/"+g.ID, root, map[string]any{"policy": map[string]any{"admin": false}}), http.StatusConflict, "last_admin")
	if e.count(`SELECT count(*) FROM group_members WHERE group_id = ?`, g.ID) != 1 ||
		e.count(`SELECT count(*) FROM groups WHERE id = ? AND CAST(json_extract(policy, '$.admin') AS INTEGER) = 1`, g.ID) != 1 {
		t.Fatal("a refused change was kept")
	}
	// Renaming the group is fine, and so are missing groups and members.
	expect(t, e.do("PATCH", "/api/v1/admin/groups/"+g.ID, root, map[string]any{"name": "admins"}), http.StatusOK, "")
	expect(t, e.do("DELETE", "/api/v1/admin/groups/nope", root, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("DELETE", "/api/v1/admin/groups/"+g.ID+"/members/nope", root, nil), http.StatusNotFound, "not_found")

	// With another enabled admin, all three go through.
	bobID, bob := e.user("bob", true)
	expect(t, e.do("PATCH", "/api/v1/admin/groups/"+g.ID, root, map[string]any{"policy": map[string]any{"admin": false}}), http.StatusOK, "")
	// root is no longer an admin; bob is.
	expect(t, e.do("PATCH", "/api/v1/admin/groups/"+g.ID, root, map[string]any{"policy": map[string]any{"admin": true}}), http.StatusForbidden, "forbidden")
	expect(t, e.do("PATCH", "/api/v1/admin/groups/"+g.ID, bob, map[string]any{"policy": map[string]any{"admin": true}}), http.StatusOK, "")
	expect(t, e.do("DELETE", "/api/v1/admin/groups/"+g.ID+"/members/"+rootID, bob, nil), http.StatusNoContent, "")
	expect(t, e.do("PUT", "/api/v1/admin/groups/"+g.ID+"/members/"+bobID, bob, nil), http.StatusOK, "")
	expect(t, e.do("DELETE", "/api/v1/admin/groups/"+g.ID, bob, nil), http.StatusNoContent, "")
}
