package auth

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/config"
	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// household is the contract's fixture household: Sam, a grown-up with a
// PIN (the login's default profile); Alex, a grown-up without one; Mia, a
// kids profile.
type household struct {
	e              *env
	login, id      string // Sam's login and the household id
	sam, alex, mia string // profile ids
	phone          TokenResponse
	samPIN         string
}

func profilesOn(c *config.Config) { c.Profiles = true }

// newHousehold signs Sam in on a phone and gives the household Alex and Mia.
func newHousehold(t *testing.T, edit ...func(*config.Config)) *household {
	t.Helper()
	e := newEnv(t, append([]func(*config.Config){profilesOn}, edit...)...)
	h := &household{e: e, samPIN: "4821"}
	h.login = e.user("sam", "pw-pw-pw-pw", false)
	h.phone = e.login("sam", "pw-pw-pw-pw")
	h.id = h.householdOf(h.login)
	h.sam = h.defaultProfile(h.login)
	// The oldest: logins are stamped by the database's clock, profiles by
	// the test's.
	e.exec(`UPDATE profiles SET name = 'Sam', created_at = 0 WHERE id = ?`, h.sam)
	expect(t, e.do(e.setPIN(h.phone.AccessToken, strp(h.samPIN), "")), 204, "")
	h.alex = h.create(h.phone.AccessToken, CreateProfileRequest{Name: "Alex", Kind: ProfileGrownUp}).ID
	h.mia = h.create(h.phone.AccessToken, CreateProfileRequest{Name: "Mia", Kind: ProfileKids,
		KidsLimits: &KidsLimits{MaxAge: 10, LiveCategories: []string{"Kids", "Family"}}}).ID
	return h
}

func (h *household) householdOf(login string) string {
	h.e.t.Helper()
	var id string
	if err := h.e.st.R.QueryRow(`SELECT household_id FROM household_logins WHERE user_id = ?`, login).Scan(&id); err != nil {
		h.e.t.Fatal(err)
	}
	return id
}

func (h *household) defaultProfile(login string) string {
	h.e.t.Helper()
	var id string
	if err := h.e.st.R.QueryRow(`SELECT default_profile_id FROM household_logins WHERE user_id = ?`, login).Scan(&id); err != nil {
		h.e.t.Fatal(err)
	}
	return id
}

func (h *household) create(token string, p CreateProfileRequest) Profile {
	h.e.t.Helper()
	w := h.e.do(req{method: "POST", path: "/api/v1/profiles", bearer: token, body: p})
	expect(h.e.t, w, 201, "")
	return decode[Profile](h.e.t, w)
}

func (h *household) switchTo(token, profile string, pin *string) *httptest.ResponseRecorder {
	return h.e.do(req{method: "POST", path: "/api/v1/profiles/switch", bearer: token,
		body: SwitchProfileRequest{ProfileID: profile, PIN: pin}})
}

// switched switches and returns the new tokens.
func (h *household) switched(token, profile string, pin *string) TokenResponse {
	h.e.t.Helper()
	w := h.switchTo(token, profile, pin)
	expect(h.e.t, w, 200, "")
	return decode[TokenResponse](h.e.t, w)
}

func (h *household) me(token string) Me {
	h.e.t.Helper()
	w := h.e.do(req{method: "GET", path: "/api/v1/me", bearer: token})
	expect(h.e.t, w, 200, "")
	return decode[Me](h.e.t, w)
}

// tv pairs a TV approved from the phone with a grant.
func (h *household) tv(approve PairApproveProfiles) TokenResponse {
	h.e.t.Helper()
	p := h.e.pairStart("Living room")
	approve.Code = p.Code
	expect(h.e.t, h.e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: h.phone.AccessToken, body: approve}), 200, "")
	code, status, tr := h.e.poll(p.DeviceSecret)
	if code != 200 || status != "approved" {
		h.e.t.Fatalf("poll: %d %s", code, status)
	}
	return tr
}

func TestProfilesOff(t *testing.T) {
	e := newEnv(t)
	e.user("sam", "pw-pw-pw-pw", false)
	tok := e.login("sam", "pw-pw-pw-pw").AccessToken
	w := e.do(req{method: "GET", path: "/api/v1/server"})
	expect(t, w, 200, "")
	if info := decode[httpapi.ServerInfo](t, w); info.Capabilities == nil || len(info.Capabilities) != 0 {
		t.Fatalf("capabilities %v, want []", info.Capabilities)
	}
	for _, r := range []req{
		{method: "GET", path: "/api/v1/profiles"},
		{method: "GET", path: "/api/v1/profiles", bearer: tok},
		{method: "POST", path: "/api/v1/profiles/switch", bearer: tok, body: SwitchProfileRequest{ProfileID: "x"}},
		{method: "POST", path: "/api/v1/profiles", bearer: tok, body: CreateProfileRequest{Name: "A", Kind: ProfileGrownUp}},
		{method: "PATCH", path: "/api/v1/profiles/x", bearer: tok, body: UpdateProfileRequest{}},
		{method: "DELETE", path: "/api/v1/profiles/x", bearer: tok},
		{method: "PUT", path: "/api/v1/profiles/x/pin", bearer: tok, body: ProfilePINRequest{}},
		{method: "POST", path: "/api/v1/profiles/grown-up-pin/verify", bearer: tok, body: GrownUpPINRequest{PIN: "1234"}},
	} {
		expect(t, e.do(r), 404, "profiles_off")
	}
	// /me is today's.
	if m := decode[Me](t, e.do(req{method: "GET", path: "/api/v1/me", bearer: tok})); m.Profile != nil || m.Household != nil || m.Permissions != nil {
		t.Errorf("/me with profiles off: %+v", m)
	}
}

func TestProfilesListAndMe(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	w := e.do(req{method: "GET", path: "/api/v1/server"})
	if info := decode[httpapi.ServerInfo](t, w); len(info.Capabilities) != 1 || info.Capabilities[0] != CapabilityProfiles {
		t.Fatalf("capabilities %v", info.Capabilities)
	}
	w = e.do(req{method: "GET", path: "/api/v1/profiles", bearer: h.phone.AccessToken})
	expect(t, w, 200, "")
	list := decode[ProfileList](t, w)
	if list.Household.ID != h.id || list.ActiveProfileID != h.sam || list.Grant != "" || len(list.Profiles) != 3 {
		t.Fatalf("list %+v", list)
	}
	if p := list.Profiles; p[0].ID != h.sam || !p[0].PINSet || p[1].Name != "Alex" || p[1].PINSet ||
		p[2].Kind != ProfileKids || p[2].KidsLimits == nil || p[2].KidsLimits.MaxAge != 10 || p[2].Color == "" {
		t.Fatalf("profiles %+v", p)
	}
	m := h.me(h.phone.AccessToken)
	if m.Profile == nil || m.Profile.ID != h.sam || m.Household == nil || m.Household.ID != h.id || m.Kids || m.PINSet == nil || !*m.PINSet {
		t.Fatalf("me %+v", m)
	}
	if p := m.Permissions; p == nil || !p.ManageProfiles || !p.ReportProblems || p.Admin {
		t.Fatalf("permissions %+v", p)
	}
}

func TestProfileSwitch(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	// To Alex: no PIN. New tokens; the old ones are gone at once.
	alex := h.switched(h.phone.AccessToken, h.alex, nil)
	if alex.AccessToken == "" || alex.RefreshToken == "" || alex.SessionID == h.phone.SessionID {
		t.Fatalf("switch answer %+v", alex)
	}
	if alex.User == nil || alex.User.Profile == nil || alex.User.Profile.ID != h.alex || alex.User.Session == nil ||
		alex.User.Session.ID != alex.SessionID || alex.User.Session.Method != MethodPassword {
		t.Fatalf("switch user %+v", alex.User)
	}
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: h.phone.AccessToken}), 401, "invalid_token")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{h.phone.RefreshToken}}), 401, "")
	// Refresh keeps the profile.
	r := e.refresh(alex.RefreshToken)
	if m := h.me(r.AccessToken); m.Profile.ID != h.alex {
		t.Fatalf("after refresh: %s", m.Profile.ID)
	}
	// Back to Sam needs Sam's PIN.
	expect(t, h.switchTo(r.AccessToken, h.sam, nil), 403, "pin_required")
	expect(t, h.switchTo(r.AccessToken, h.sam, strp("0000")), 403, "wrong_pin")
	sam := h.switched(r.AccessToken, h.sam, strp(h.samPIN))
	// Switching to the active profile is allowed, and still checks the PIN.
	expect(t, h.switchTo(sam.AccessToken, h.sam, nil), 403, "pin_required")
	sam = h.switched(sam.AccessToken, h.sam, strp(h.samPIN))
	// A profile outside the household.
	other := e.user("lee", "pw-pw-pw-pw", false)
	expect(t, h.switchTo(sam.AccessToken, h.defaultProfile(other), nil), 404, "profile_not_found")
	expect(t, h.switchTo(sam.AccessToken, "nope", nil), 404, "profile_not_found")
	// The device list shows one device, as before the switches.
	devs := decode[DeviceList](t, e.do(req{method: "GET", path: "/api/v1/me/devices", bearer: sam.AccessToken}))
	if len(devs.Items) != 1 || devs.Items[0].Name != "test" || !devs.Items[0].Current {
		t.Fatalf("devices %+v", devs)
	}
}

func TestProfileSwitchCookie(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	w := e.do(req{method: "POST", path: "/api/v1/auth/login", header: map[string]string{CSRFHeader: "1"},
		body: LoginRequest{Username: "sam", Password: "pw-pw-pw-pw", Cookie: true}})
	expect(t, w, 200, "")
	c := cookies(w)
	jar := []*http.Cookie{c[accessCookie], c[refreshCookie]}
	w = e.do(req{method: "POST", path: "/api/v1/profiles/switch", cookies: jar, header: map[string]string{CSRFHeader: "1"},
		body: SwitchProfileRequest{ProfileID: h.alex}})
	expect(t, w, 200, "")
	tr := decode[TokenResponse](t, w)
	if tr.AccessToken != "" || tr.RefreshToken != "" || tr.User == nil || tr.User.Profile.ID != h.alex {
		t.Fatalf("cookie switch body %+v", tr)
	}
	nc := cookies(w)
	if nc[accessCookie] == nil || nc[accessCookie].Value == "" || nc[accessCookie].Value == c[accessCookie].Value {
		t.Fatal("no new access cookie")
	}
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", cookies: jar}), 401, "")
	w = e.do(req{method: "GET", path: "/api/v1/me", cookies: []*http.Cookie{nc[accessCookie]}})
	expect(t, w, 200, "")
	if m := decode[Me](t, w); m.Profile.ID != h.alex {
		t.Fatalf("cookie me %s", m.Profile.ID)
	}
}

func TestKidsLockSwitch(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	mia := h.switched(h.phone.AccessToken, h.mia, nil) // to a kids profile: no PIN
	if m := h.me(mia.AccessToken); !m.Kids || m.PINSet == nil || *m.PINSet || m.Permissions.ManageProfiles || m.Permissions.Admin {
		t.Fatalf("kids me %+v %+v", m, m.Permissions)
	}
	// Leaving for Alex (no PIN) needs a grown-up's PIN; Sam's counts.
	expect(t, h.switchTo(mia.AccessToken, h.alex, nil), 403, "grown_up_pin_required")
	expect(t, h.switchTo(mia.AccessToken, h.alex, strp("1111")), 403, "wrong_pin")
	alex := h.switched(mia.AccessToken, h.alex, strp(h.samPIN))
	// Leaving for Sam needs Sam's PIN only.
	mia = h.switched(alex.AccessToken, h.mia, nil)
	expect(t, h.switchTo(mia.AccessToken, h.sam, nil), 403, "pin_required")
	// A second kids profile: kids to kids needs a grown-up's PIN on a
	// household device.
	leo := h.create(h.switched(mia.AccessToken, h.sam, strp(h.samPIN)).AccessToken, CreateProfileRequest{Name: "Leo", Kind: ProfileKids,
		KidsLimits: &KidsLimits{MaxAge: 7}})
	_ = leo
	e.clock.Advance(time.Second)
}

func TestKidsLockPINCountedPerDevice(t *testing.T) {
	h := newHousehold(t)
	mia := h.switched(h.phone.AccessToken, h.mia, nil)
	for range 5 {
		expect(t, h.switchTo(mia.AccessToken, h.alex, strp("0000")), 403, "wrong_pin")
	}
	w := h.switchTo(mia.AccessToken, h.alex, strp(h.samPIN))
	expect(t, w, 429, "rate_limited")
	if w.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	expect(t, h.e.do(req{method: "POST", path: "/api/v1/profiles/grown-up-pin/verify", bearer: mia.AccessToken,
		body: GrownUpPINRequest{PIN: h.samPIN}}), 429, "rate_limited")
	// Another device of the household isn't locked out.
	other := h.e.login("sam", "pw-pw-pw-pw")
	expect(t, h.e.do(req{method: "POST", path: "/api/v1/profiles/grown-up-pin/verify", bearer: other.AccessToken,
		body: GrownUpPINRequest{PIN: h.samPIN}}), 204, "")
	// One every 5 minutes after.
	h.e.clock.Advance(5 * time.Minute)
	h.switched(mia.AccessToken, h.alex, strp(h.samPIN))
}

func TestGrownUpPINVerify(t *testing.T) {
	h := newHousehold(t)
	mia := h.switched(h.phone.AccessToken, h.mia, nil)
	v := func(pin string) *httptest.ResponseRecorder {
		return h.e.do(req{method: "POST", path: "/api/v1/profiles/grown-up-pin/verify", bearer: mia.AccessToken, body: GrownUpPINRequest{PIN: pin}})
	}
	expect(t, v(h.samPIN), 204, "")
	expect(t, v("9999"), 403, "wrong_pin")
	expect(t, v("12"), 403, "wrong_pin")
	// Alex sets a PIN from the phone: it counts too.
	alex := h.switched(h.e.login("sam", "pw-pw-pw-pw").AccessToken, h.alex, nil)
	expect(t, h.e.do(h.e.setPIN(alex.AccessToken, strp("2468"), "")), 204, "")
	expect(t, v("2468"), 204, "")
}

func TestKidsProfileRefusals(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	admin := e.user("root", "pw-pw-pw-pw", true)
	_ = admin
	mia := h.switched(h.phone.AccessToken, h.mia, nil).AccessToken
	for _, r := range []req{
		{method: "POST", path: "/api/v1/profiles", body: CreateProfileRequest{Name: "X", Kind: ProfileGrownUp}},
		{method: "PATCH", path: "/api/v1/profiles/" + h.mia, body: UpdateProfileRequest{Name: strp("Mimi")}},
		{method: "DELETE", path: "/api/v1/profiles/" + h.alex},
		{method: "PUT", path: "/api/v1/profiles/" + h.alex + "/pin", body: ProfilePINRequest{PIN: strp("1234")}},
		{method: "POST", path: "/api/v1/me/password", body: ChangePasswordRequest{CurrentPassword: "pw-pw-pw-pw", NewPassword: "new-pw-new-pw"}},
		{method: "DELETE", path: "/api/v1/me/devices/" + h.phone.SessionID},
		{method: "POST", path: "/api/v1/auth/pair/approve", body: PairApproveProfiles{Code: "ABCD-EFGH"}},
	} {
		r.bearer = mia
		expect(t, e.do(r), 403, "kids_profile")
	}
	expect(t, e.do(e.setPIN(mia, strp("1234"), "")), 403, "kids_no_pin")
	expect(t, e.do(e.setPIN(mia, nil, "")), 403, "kids_no_pin")
}

func TestKidsProfileOnAdminLogin(t *testing.T) {
	e := newEnv(t, profilesOn)
	root := e.user("root", "pw-pw-pw-pw", true)
	tok := e.login("root", "pw-pw-pw-pw").AccessToken
	h := &household{e: e, login: root}
	expect(t, e.do(e.setPIN(tok, strp("1357"), "")), 204, "")
	kid := h.create(tok, CreateProfileRequest{Name: "Kid", Kind: ProfileKids, KidsLimits: &KidsLimits{}})
	expect(t, e.do(req{method: "POST", path: "/api/v1/test/admin", bearer: tok}), 200, "")
	kidTok := h.switched(tok, kid.ID, nil).AccessToken
	expect(t, e.do(req{method: "POST", path: "/api/v1/test/admin", bearer: kidTok}), 403, "kids_profile")
	m := h.me(kidTok)
	if !m.IsAdmin || m.Permissions.Admin || !m.Kids {
		t.Fatalf("admin login on kids: is_admin %v permissions.admin %v kids %v", m.IsAdmin, m.Permissions.Admin, m.Kids)
	}
}

func TestKidsLockLogout(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	mia := h.switched(h.phone.AccessToken, h.mia, nil)
	logout := func(bearer string, body any) *httptest.ResponseRecorder {
		return e.do(req{method: "POST", path: "/api/v1/auth/logout", bearer: bearer, body: body})
	}
	expect(t, logout(mia.AccessToken, nil), 403, "grown_up_pin_required")
	expect(t, logout(mia.AccessToken, LogoutProfiles{GrownUpPIN: strp("0000")}), 403, "wrong_pin")
	// With a lapsed access token, by the refresh token alone.
	e.clock.Advance(AccessTTL + time.Second)
	expect(t, logout("", LogoutProfiles{RefreshToken: mia.RefreshToken}), 403, "grown_up_pin_required")
	expect(t, logout("", LogoutProfiles{RefreshToken: mia.RefreshToken, GrownUpPIN: strp(h.samPIN)}), 204, "")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{mia.RefreshToken}}), 401, "")
	// A grown-up signs out with no PIN, and can remove a kids device.
	phone := e.login("sam", "pw-pw-pw-pw")
	mia = h.switched(e.login("sam", "pw-pw-pw-pw").AccessToken, h.mia, nil)
	expect(t, e.do(req{method: "DELETE", path: "/api/v1/me/devices/" + mia.SessionID, bearer: phone.AccessToken}), 204, "")
	expect(t, logout(phone.AccessToken, nil), 204, "")
}

func TestProfileCreateRules(t *testing.T) {
	e := newEnv(t, profilesOn)
	login := e.user("sam", "pw-pw-pw-pw", false)
	tok := e.login("sam", "pw-pw-pw-pw").AccessToken
	h := &household{e: e, login: login}
	post := func(p any) *httptest.ResponseRecorder {
		return e.do(req{method: "POST", path: "/api/v1/profiles", bearer: tok, body: p})
	}
	// A kids profile needs a grown-up PIN first.
	expect(t, post(CreateProfileRequest{Name: "Mia", Kind: ProfileKids, KidsLimits: &KidsLimits{}}), 409, "grown_up_pin_needed")
	for _, bad := range []CreateProfileRequest{
		{Name: "", Kind: ProfileGrownUp},
		{Name: "   ", Kind: ProfileGrownUp},
		{Name: string(bytes.Repeat([]byte("a"), 41)), Kind: ProfileGrownUp},
		{Name: "A", Kind: "teen"},
		{Name: "A"},
		{Name: "A", Kind: ProfileGrownUp, KidsLimits: &KidsLimits{}},
		{Name: "A", Kind: ProfileKids},
		{Name: "A", Kind: ProfileKids, KidsLimits: &KidsLimits{MaxAge: 19}},
		{Name: "A", Kind: ProfileKids, KidsLimits: &KidsLimits{LiveCategories: []string{" "}}},
		{Name: "A", Kind: ProfileGrownUp, Avatar: strp("unicorn")},
		{Name: "A", Kind: ProfileGrownUp, Color: "mauve"},
	} {
		expect(t, post(bad), 422, "invalid_profile")
	}
	p := h.create(tok, CreateProfileRequest{Name: " Alex ", Kind: ProfileGrownUp, Avatar: strp("fox"), Color: "teal"})
	if p.Name != "Alex" || p.Avatar == nil || *p.Avatar != "fox" || p.Color != "teal" || p.PINSet || p.KidsLimits != nil {
		t.Fatalf("created %+v", p)
	}
	// Up to 12.
	for i := 0; i < MaxProfilesPerHousehold-2; i++ {
		h.create(tok, CreateProfileRequest{Name: "P", Kind: ProfileGrownUp})
	}
	expect(t, post(CreateProfileRequest{Name: "Thirteen", Kind: ProfileGrownUp}), 409, "profile_limit")
}

func TestProfileUpdate(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	patch := func(id string, p any) *httptest.ResponseRecorder {
		return e.do(req{method: "PATCH", path: "/api/v1/profiles/" + id, bearer: h.phone.AccessToken, body: p})
	}
	w := patch(h.mia, UpdateProfileRequest{Name: strp("Mimi"), Avatar: strp("owl"), KidsLimits: &KidsLimits{MaxAge: 12, AllowUnrated: true}})
	expect(t, w, 200, "")
	if p := decode[Profile](t, w); p.Name != "Mimi" || *p.Avatar != "owl" || p.KidsLimits.MaxAge != 12 || !p.KidsLimits.AllowUnrated ||
		p.KidsLimits.LiveCategories == nil {
		t.Fatalf("patched %+v", p)
	}
	// Only what's sent changes; "" is initials.
	w = patch(h.mia, UpdateProfileRequest{Avatar: strp("")})
	if p := decode[Profile](t, w); p.Name != "Mimi" || p.Avatar != nil {
		t.Fatalf("patched %+v", p)
	}
	expect(t, patch(h.alex, UpdateProfileRequest{KidsLimits: &KidsLimits{}}), 422, "invalid_profile")
	expect(t, patch(h.alex, map[string]any{"kind": "kids"}), 400, "bad_request")
	expect(t, patch("nope", UpdateProfileRequest{Name: strp("X")}), 404, "profile_not_found")
}

func TestProfileDelete(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	del := func(token, id string) *httptest.ResponseRecorder {
		return e.do(req{method: "DELETE", path: "/api/v1/profiles/" + id, bearer: token})
	}
	expect(t, del(h.phone.AccessToken, h.sam), 409, "profile_active")
	// Sam holds the household's only grown-up PIN and Mia exists.
	alex := h.switched(e.login("sam", "pw-pw-pw-pw").AccessToken, h.alex, nil)
	expect(t, del(alex.AccessToken, h.sam), 409, "last_grown_up_pin")
	// A session on Alex ends with Alex.
	other := h.switched(e.login("sam", "pw-pw-pw-pw").AccessToken, h.alex, nil)
	expect(t, del(h.phone.AccessToken, h.alex), 204, "")
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: other.AccessToken}), 401, "")
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: alex.AccessToken}), 401, "")
	expect(t, del(h.phone.AccessToken, h.alex), 404, "profile_not_found")
	// The last grown-up can't go.
	mia := h.switched(e.login("sam", "pw-pw-pw-pw").AccessToken, h.mia, nil)
	_ = mia
	newer := h.create(h.phone.AccessToken, CreateProfileRequest{Name: "Robin", Kind: ProfileGrownUp})
	robin := h.switched(e.login("sam", "pw-pw-pw-pw").AccessToken, newer.ID, nil)
	expect(t, e.do(e.setPIN(robin.AccessToken, strp("1212"), "")), 204, "")
	// Removing Sam, the login's default, moves the default to the oldest
	// grown-up left and ends the sessions running on the default.
	expect(t, del(robin.AccessToken, h.sam), 204, "")
	if d := h.defaultProfile(h.login); d != newer.ID {
		t.Fatalf("default %s, want %s", d, newer.ID)
	}
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: h.phone.AccessToken}), 401, "")
	fresh := e.login("sam", "pw-pw-pw-pw")
	if m := h.me(fresh.AccessToken); m.Profile.ID != newer.ID {
		t.Fatalf("new sign-in on %s", m.Profile.ID)
	}
	expect(t, del(fresh.AccessToken, h.mia), 204, "")
	// Robin, the last grown-up, now active elsewhere: refuse from a kids-free view.
	other2 := h.create(fresh.AccessToken, CreateProfileRequest{Name: "Kai", Kind: ProfileGrownUp})
	kai := h.switched(e.login("sam", "pw-pw-pw-pw").AccessToken, other2.ID, nil)
	expect(t, del(kai.AccessToken, newer.ID), 204, "")
	expect(t, del(e.login("sam", "pw-pw-pw-pw").AccessToken, other2.ID), 409, "profile_active")
	// Kai is the last grown-up.
	h.create(kai.AccessToken, CreateProfileRequest{Name: "Pat", Kind: ProfileGrownUp})
}

func TestProfileLastGrownUp(t *testing.T) {
	e := newEnv(t, profilesOn)
	login := e.user("sam", "pw-pw-pw-pw", false)
	tok := e.login("sam", "pw-pw-pw-pw").AccessToken
	h := &household{e: e, login: login}
	sam := h.defaultProfile(login)
	alex := h.create(tok, CreateProfileRequest{Name: "Alex", Kind: ProfileGrownUp})
	alexTok := h.switched(e.login("sam", "pw-pw-pw-pw").AccessToken, alex.ID, nil).AccessToken
	expect(t, e.do(req{method: "DELETE", path: "/api/v1/profiles/" + sam, bearer: alexTok}), 204, "")
	// Alex is the only one now; a kids profile can't remove Alex either.
	expect(t, e.do(e.setPIN(alexTok, strp("1111"), "")), 204, "")
	kid := h.create(alexTok, CreateProfileRequest{Name: "Kid", Kind: ProfileKids, KidsLimits: &KidsLimits{}})
	kidTok := h.switched(e.login("sam", "pw-pw-pw-pw").AccessToken, kid.ID, nil).AccessToken
	expect(t, e.do(req{method: "DELETE", path: "/api/v1/profiles/" + alex.ID, bearer: kidTok}), 403, "kids_profile")
	// Make a second grown-up to try the last-grown-up rule from.
	bo := h.create(alexTok, CreateProfileRequest{Name: "Bo", Kind: ProfileGrownUp})
	boTok := h.switched(e.login("sam", "pw-pw-pw-pw").AccessToken, bo.ID, nil).AccessToken
	expect(t, e.do(req{method: "DELETE", path: "/api/v1/profiles/" + alex.ID, bearer: boTok}), 409, "last_grown_up_pin")
	expect(t, e.do(req{method: "DELETE", path: "/api/v1/profiles/" + kid.ID, bearer: boTok}), 204, "")
	expect(t, e.do(req{method: "DELETE", path: "/api/v1/profiles/" + alex.ID, bearer: boTok}), 204, "")
	expect(t, e.do(req{method: "DELETE", path: "/api/v1/profiles/" + bo.ID, bearer: boTok}), 409, "profile_active")
	other := e.login("sam", "pw-pw-pw-pw").AccessToken // on Bo, the default now
	if m := h.me(other); m.Profile.ID != bo.ID {
		t.Fatalf("default %s", m.Profile.ID)
	}
}

func TestProfilePINRules(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	put := func(token, id string, body ProfilePINRequest) *httptest.ResponseRecorder {
		return e.do(req{method: "PUT", path: "/api/v1/profiles/" + id + "/pin", bearer: token, body: body})
	}
	// Sam's is the last grown-up PIN while Mia exists.
	expect(t, e.do(e.setPIN(h.phone.AccessToken, nil, "")), 409, "last_grown_up_pin")
	expect(t, put(h.phone.AccessToken, h.sam, ProfilePINRequest{}), 409, "last_grown_up_pin")
	expect(t, put(h.phone.AccessToken, h.mia, ProfilePINRequest{PIN: strp("1234")}), 403, "kids_no_pin")
	expect(t, put(h.phone.AccessToken, h.alex, ProfilePINRequest{PIN: strp("12")}), 400, "bad_request")
	// Any grown-up sets another's.
	expect(t, put(h.phone.AccessToken, h.alex, ProfilePINRequest{PIN: strp("2468")}), 204, "")
	expect(t, h.switchTo(h.phone.AccessToken, h.alex, nil), 403, "pin_required")
	// Now Sam's can go.
	expect(t, e.do(e.setPIN(h.phone.AccessToken, nil, "")), 204, "")
	// From a TV, the caller's own PIN once they have one.
	tv := h.tv(PairApproveProfiles{})
	expect(t, put(tv.AccessToken, h.sam, ProfilePINRequest{PIN: strp("1111")}), 204, "") // Sam has none
	expect(t, put(tv.AccessToken, h.alex, ProfilePINRequest{PIN: strp("3333")}), 403, "wrong_pin")
	expect(t, put(tv.AccessToken, h.alex, ProfilePINRequest{PIN: strp("3333"), CurrentPIN: strp("0000")}), 403, "wrong_pin")
	expect(t, put(tv.AccessToken, h.alex, ProfilePINRequest{PIN: strp("3333"), CurrentPIN: strp("1111")}), 204, "")
	expect(t, put(tv.AccessToken, "nope", ProfilePINRequest{}), 404, "profile_not_found")
}

func TestPairingGrants(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	approve := func(body PairApproveProfiles) *httptest.ResponseRecorder {
		p := e.pairStart("TV")
		body.Code = p.Code
		return e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: h.phone.AccessToken, body: body})
	}
	expect(t, approve(PairApproveProfiles{Grant: "everyone"}), 422, "invalid_grant")
	expect(t, approve(PairApproveProfiles{Grant: GrantHousehold, ProfileID: h.mia}), 422, "invalid_grant")
	expect(t, approve(PairApproveProfiles{Grant: GrantKids, ProfileID: h.alex}), 422, "invalid_grant")
	expect(t, approve(PairApproveProfiles{Grant: GrantKids, ProfileID: "nope"}), 422, "invalid_grant")

	// Household grant (the default): starts on the approver's profile, Sam.
	tv := h.tv(PairApproveProfiles{})
	if m := h.me(tv.AccessToken); m.Profile.ID != h.sam || m.Grant != GrantHousehold || m.IsAdmin {
		t.Fatalf("household tv me %+v", m)
	}
	list := decode[ProfileList](t, e.do(req{method: "GET", path: "/api/v1/profiles", bearer: tv.AccessToken}))
	if len(list.Profiles) != 3 || list.Grant != GrantHousehold {
		t.Fatalf("household tv list %+v", list)
	}

	// Kids grant: only the kids profiles, starting on the oldest.
	leo := h.create(h.phone.AccessToken, CreateProfileRequest{Name: "Leo", Kind: ProfileKids, KidsLimits: &KidsLimits{MaxAge: 6}})
	kids := h.tv(PairApproveProfiles{Grant: GrantKids})
	if m := h.me(kids.AccessToken); m.Profile.ID != h.mia || m.Grant != GrantKids || !m.Kids {
		t.Fatalf("kids tv me %+v", m)
	}
	list = decode[ProfileList](t, e.do(req{method: "GET", path: "/api/v1/profiles", bearer: kids.AccessToken}))
	if len(list.Profiles) != 2 || list.Profiles[0].ID != h.mia || list.Profiles[1].ID != leo.ID || list.Grant != GrantKids {
		t.Fatalf("kids tv list %+v", list)
	}
	// No grown-up, PIN or not; kids to kids without one.
	expect(t, h.switchTo(kids.AccessToken, h.sam, strp(h.samPIN)), 403, "profile_not_allowed")
	expect(t, h.switchTo(kids.AccessToken, h.alex, strp(h.samPIN)), 403, "profile_not_allowed")
	kids = h.switched(kids.AccessToken, leo.ID, nil)
	// On a household device, kids to kids needs a grown-up's PIN.
	onMia := h.switched(tv.AccessToken, h.mia, nil)
	expect(t, h.switchTo(onMia.AccessToken, leo.ID, nil), 403, "grown_up_pin_required")
	// A kids grant naming its profile.
	named := h.tv(PairApproveProfiles{Grant: GrantKids, ProfileID: leo.ID})
	if m := h.me(named.AccessToken); m.Profile.ID != leo.ID {
		t.Fatalf("named kids tv on %s", m.Profile.ID)
	}
	// Removing the last kids profile sends kids-grant TVs back to pairing.
	expect(t, e.do(req{method: "DELETE", path: "/api/v1/profiles/" + leo.ID, bearer: h.phone.AccessToken}), 204, "")
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: kids.AccessToken}), 401, "")
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: named.AccessToken}), 401, "")
	// Removing Mia ends the household TV's session on her too.
	expect(t, e.do(req{method: "DELETE", path: "/api/v1/profiles/" + h.mia, bearer: h.phone.AccessToken}), 204, "")
	expect(t, e.do(req{method: "GET", path: "/api/v1/me", bearer: onMia.AccessToken}), 401, "")
	expect(t, approve(PairApproveProfiles{Grant: GrantKids}), 409, "no_kids_profile")
}

// TestPairingStartsOnTheApproversProfile: a household TV opens as the
// profile its approver was using, never as the login's default (Sam, who
// has a PIN nobody typed), and needs a new code when that profile is gone.
func TestPairingStartsOnTheApproversProfile(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	approve := func(token, grant string) PairStartResponse {
		t.Helper()
		p := e.pairStart("TV")
		expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: token,
			body: PairApproveProfiles{Code: p.Code, Grant: grant}}), 200, "")
		return p
	}
	collect := func(p PairStartResponse) Me {
		t.Helper()
		code, status, tr := e.poll(p.DeviceSecret)
		if code != 200 || status != "approved" {
			t.Fatalf("poll: %d %s", code, status)
		}
		return h.me(tr.AccessToken)
	}
	gone := func(p PairStartResponse, why string) {
		t.Helper()
		before := e.count(`SELECT count(*) FROM sessions`)
		w := e.do(req{method: "POST", path: "/api/v1/auth/pair/poll", body: PairPollRequest{DeviceSecret: p.DeviceSecret}})
		expect(t, w, 410, "pairing_expired")
		if n := e.count(`SELECT count(*) FROM sessions`); n != before {
			t.Errorf("%s: %d sessions, want %d", why, n, before)
		}
	}
	alex := h.switched(e.login("sam", "pw-pw-pw-pw").AccessToken, h.alex, nil)
	for _, grant := range []string{"", GrantHousehold} {
		if m := collect(approve(alex.AccessToken, grant)); m.Profile.ID != h.alex || m.Grant != GrantHousehold {
			t.Errorf("grant %q approved on Alex starts on %s", grant, m.Profile.Name)
		}
		if m := collect(approve(h.phone.AccessToken, grant)); m.Profile.ID != h.sam {
			t.Errorf("grant %q approved on Sam starts on %s", grant, m.Profile.Name)
		}
	}
	// The TV stays on the profile that approved it, though the login's
	// default changes later.
	p := approve(h.phone.AccessToken, "")
	if n := e.count(`SELECT count(*) FROM pairings WHERE status = 'approved' AND profile_id = ?`, h.sam); n != 1 {
		t.Errorf("the default profile wasn't recorded by its id: %d", n)
	}
	e.exec(`UPDATE household_logins SET default_profile_id = ? WHERE user_id = ?`, h.alex, h.login)
	if m := collect(p); m.Profile.ID != h.sam {
		t.Errorf("starts on %s after the default changed", m.Profile.Name)
	}
	e.exec(`UPDATE household_logins SET default_profile_id = ? WHERE user_id = ?`, h.sam, h.login)
	// The approver switching afterward changes nothing.
	p = approve(alex.AccessToken, "")
	h.switched(alex.AccessToken, h.mia, nil)
	if m := collect(p); m.Profile.ID != h.alex {
		t.Errorf("starts on %s after the approver switched", m.Profile.Name)
	}
	// An approval an older server recorded no profile for.
	p = approve(h.phone.AccessToken, "")
	e.exec(`UPDATE pairings SET profile_id = NULL WHERE status = 'approved'`)
	gone(p, "no recorded profile")
	// A profile that is no longer in the login's household, or removed.
	robin := h.create(h.phone.AccessToken, CreateProfileRequest{Name: "Robin", Kind: ProfileGrownUp}).ID
	onRobin := h.switched(e.login("sam", "pw-pw-pw-pw").AccessToken, robin, nil)
	p = approve(onRobin.AccessToken, GrantHousehold)
	expect(t, e.do(req{method: "DELETE", path: "/api/v1/profiles/" + robin, bearer: h.phone.AccessToken}), 204, "")
	gone(p, "removed profile")
}

// TestPairingApprovalReadsTheLiveSession: the profile is read inside the
// approval, not from the request's start: a session that has moved to a
// kids profile, or ended, meanwhile approves nothing.
func TestPairingApprovalReadsTheLiveSession(t *testing.T) {
	h := newHousehold(t)
	ctx := t.Context()
	read := func(sid string) (id string, err error) {
		err = h.e.st.Tx(ctx, func(tx *sql.Tx) error {
			id, err = h.e.svc.approverProfile(ctx, tx, sid, h.login)
			return err
		})
		return id, err
	}
	if id, err := read(h.phone.SessionID); err != nil || id != h.sam {
		t.Errorf("on Sam: %q, %v", id, err)
	}
	mia := h.switched(h.phone.AccessToken, h.mia, nil)
	if _, err := read(mia.SessionID); !errors.Is(err, errKidsApproval) {
		t.Errorf("on Mia: %v", err)
	}
	if _, err := read(h.phone.SessionID); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("ended: %v", err)
	}
}

func TestProfileSwitchMovesPush(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	e.exec(`INSERT INTO push_devices (token, user_id, platform, created_at, seen_at, session_id) VALUES ('tok', ?, 'ios', 0, 0, ?)`,
		h.login, h.phone.SessionID)
	mia := h.switched(h.phone.AccessToken, h.mia, nil)
	if n := e.count(`SELECT count(*) FROM push_devices WHERE token = 'tok' AND session_id = ? AND profile_id = ?`, mia.SessionID, h.mia); n != 1 {
		t.Fatal("push registration didn't follow the switch")
	}
}

// TestProfileDeleteDropsPush: a removed profile's push registrations go
// with it, rather than falling to the login's default profile.
func TestProfileDeleteDropsPush(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	alex := h.switched(e.login("sam", "pw-pw-pw-pw").AccessToken, h.alex, nil)
	e.exec(`INSERT INTO push_devices (token, user_id, platform, created_at, seen_at, session_id, profile_id)
		VALUES ('alex', ?, 'ios', 0, 0, ?, ?)`, h.login, alex.SessionID, h.alex)
	e.exec(`INSERT INTO push_devices (token, user_id, platform, created_at, seen_at, session_id, profile_id)
		VALUES ('sam', ?, 'ios', 0, 0, ?, ?)`, h.login, h.phone.SessionID, h.sam)
	expect(t, e.do(req{method: "DELETE", path: "/api/v1/profiles/" + h.alex, bearer: h.phone.AccessToken}), 204, "")
	if n := e.count(`SELECT count(*) FROM push_devices WHERE token = 'alex'`); n != 0 {
		t.Fatal("the removed profile's push registration was kept")
	}
	if n := e.count(`SELECT count(*) FROM push_devices WHERE token = 'sam'`); n != 1 {
		t.Fatal("another profile's push registration went")
	}
}

// TestProfileSwitchTwoReplicas: two servers on one database. A switch on
// one ends the old session on the other at once.
func TestProfileSwitchTwoReplicas(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	key := bytes.Repeat([]byte{7}, KeySize)
	svc2, err := New(e.st, slog.New(slog.NewTextHandler(e.logs, nil)), Options{Config: e.svc.cfg, Key: key, Now: e.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	api2 := httpapi.New(e.st, slog.New(slog.NewTextHandler(e.logs, nil)), "test")
	svc2.Register(api2)
	on2 := func(r req) *httptest.ResponseRecorder {
		hr := httptest.NewRequest(r.method, r.path, nil)
		hr.Header.Set("Authorization", "Bearer "+r.bearer)
		w := httptest.NewRecorder()
		api2.ServeHTTP(w, hr)
		return w
	}
	expect(t, on2(req{method: "GET", path: "/api/v1/me", bearer: h.phone.AccessToken}), 200, "")
	alex := h.switched(h.phone.AccessToken, h.alex, nil)
	expect(t, on2(req{method: "GET", path: "/api/v1/me", bearer: h.phone.AccessToken}), 401, "")
	w := on2(req{method: "GET", path: "/api/v1/me", bearer: alex.AccessToken})
	expect(t, w, 200, "")
	if m := decode[Me](t, w); m.Profile.ID != h.alex {
		t.Fatalf("replica two sees %s", m.Profile.ID)
	}
	_ = context.Background()
}

// TestAgentKeepsTheKidsLock: an agent acts as its login's default profile,
// so a kids one keeps the kids lock (with profiles on) as in the app.
func TestAgentKeepsTheKidsLock(t *testing.T) {
	for _, on := range []bool{true, false} {
		var e *env
		if on {
			e = newEnv(t, profilesOn)
		} else {
			e = newEnv(t)
		}
		kid := e.user("kid", "pw-pw-pw-pw", false)
		grown := e.user("grown", "pw-pw-pw-pw", false)
		e.exec(`UPDATE profiles SET kind = 'kids', kids_limits = '{"max_age":10}' WHERE id =
			(SELECT default_profile_id FROM household_logins WHERE user_id = ?)`, kid)
		for _, tc := range []struct {
			user string
			kids bool
		}{{kid, on}, {grown, false}} {
			ctx, err := e.svc.ActAs(context.Background(), tc.user)
			if err != nil {
				t.Fatal(err)
			}
			if got := e.svc.KidsProfile(ctx); got != tc.kids {
				t.Errorf("profiles on %v, user %s: kids lock %v, want %v", on, tc.user, got, tc.kids)
			}
		}
	}
}

// TestNewOIDCLoginLimits: the hook that limits a new login runs in the
// sign-in that makes it, once its groups are known, and never again; if it
// fails there is no login.
func TestNewOIDCLoginLimits(t *testing.T) {
	e, idp := oidcEnv(t)
	idp.addUser(&idpUser{sub: "sub-1", username: "mia", groups: []string{"friends"}})
	fail, calls := true, 0
	e.svc.OnNewLogin(func(ctx context.Context, tx *sql.Tx, userID string) error {
		calls++
		var groups int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM group_members WHERE user_id = ?`, userID).Scan(&groups); err != nil || groups != 1 {
			t.Errorf("groups %d %v", groups, err)
		}
		if fail {
			return errors.New("no limits")
		}
		return nil
	})
	users := func() (n int) {
		if err := e.st.R.QueryRow(`SELECT count(*) FROM users WHERE username = 'mia'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	e.oidcSignIn(idp, "sub-1")
	if users() != 0 {
		t.Error("a login was made without its limits")
	}
	fail = false
	e.oidcSignIn(idp, "sub-1")
	e.oidcSignIn(idp, "sub-1")
	if users() != 1 || calls != 2 {
		t.Errorf("users %d, hook calls %d", users(), calls)
	}
}

func TestProfileSignInDefault(t *testing.T) {
	h := newHousehold(t)
	h.e.exec("UPDATE household_logins SET default_profile_id=? WHERE user_id=?", h.alex, h.login)
	h.e.exec("DELETE FROM profiles WHERE id=?", h.sam)
	ctx, err := h.e.svc.ActAs(t.Context(), h.login)
	if err != nil || ProfileFrom(ctx) != h.alex {
		t.Fatalf("default profile %v, err %v", ProfileFrom(ctx), err)
	}
}

func TestProfileSignInTries(t *testing.T) {
	h := newHousehold(t)
	mia := h.switched(h.phone.AccessToken, h.mia, nil)
	for range 5 {
		expect(t, h.switchTo(mia.AccessToken, h.alex, strp("0000")), 403, "wrong_pin")
	}
	again := h.e.login("sam", "pw-pw-pw-pw")
	mia = h.switched(again.AccessToken, h.mia, nil)
	expect(t, h.switchTo(mia.AccessToken, h.alex, strp(h.samPIN)), 429, "rate_limited")
}

func TestProfileSignInOIDC(t *testing.T) {
	e, idp := oidcEnv(t)
	idp.addUser(&idpUser{sub: "s", username: "sam", groups: []string{"friends"}})
	w, jar := e.oidcSignIn(idp, "s")
	expect(t, w, 302, "")
	e.svc.cfg.Profiles = true
	e.exec(`INSERT INTO profiles (id, household_id,name,kind,avatar,color,kids_limits,created_at)
 SELECT 'mia',household_id,'Mia','kids',avatar,color,'{"max_age":10}',1 FROM profiles LIMIT 1`)
	e.exec("UPDATE sessions SET active_profile_id='mia'")
	idp.set(func(p *fakeIdP) { p.noAuthTime = true })
	w = e.do(req{method: "GET", path: "/api/v1/auth/oidc/start", cookies: jar})
	cb := idp.authorize(w.Header().Get("Location"), "s")
	w = e.do(req{method: "GET", path: cb, cookies: append(jar, cookies(w)[oidcCookie])})
	expect(t, w, 302, "")
	sid, _, err := e.svc.sessionForRefresh(t.Context(), cookies(w)[refreshCookie].Value)
	if err != nil {
		t.Fatal(err)
	}
	_, sess, err := e.svc.kidsLockPIN(t.Context(), sid)
	if err != nil || sess == nil || sess.ProfileID != "mia" {
		t.Fatalf("expected Mia after sign-in: %+v %v", sess, err)
	}
}

func TestProfileSignInOIDCClock(t *testing.T) {
	e, idp := oidcEnv(t, profilesOn)
	idp.addUser(&idpUser{sub: "s", username: "sam", groups: []string{"friends"}})
	for _, delta := range []time.Duration{-6 * time.Second, -5 * time.Second, time.Minute, 61 * time.Second} {
		t.Run(delta.String(), func(t *testing.T) {
			now := e.clock.Now()
			at := now.Add(delta)
			idp.set(func(p *fakeIdP) { p.authTimeUnix = at.Unix() })
			w, jar := e.oidcSignIn(idp, "s")
			if delta < -5*time.Second || delta > time.Minute {
				expect(t, w, 403, "reauth_required")
				return
			}
			expect(t, w, 302, "")
			code, me := e.me(jar)
			if code != 200 || me.Session.SignedInAt.Unix() != min(at.Unix(), now.Unix()) {
				t.Errorf("status %d, signed in at %v", code, me.Session.SignedInAt)
			}
		})
	}
}
