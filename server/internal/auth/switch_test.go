package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

const (
	switchPath  = "/api/v1/profiles/switch"
	confirmPath = switchPath + "/confirm"
	cancelPath  = switchPath + "/cancel"
)

var csrf = map[string]string{CSRFHeader: "1"}

func (h *household) prepare(token, profile string, pin *string) SwitchPrepared {
	h.e.t.Helper()
	w := h.e.do(req{method: "POST", path: switchPath, bearer: token, body: SwitchProfileRequest{ProfileID: profile, PIN: pin, Prepare: true}})
	expect(h.e.t, w, 200, "")
	return decode[SwitchPrepared](h.e.t, w)
}

// errorOf is a failed answer's error code. Never its body: one that worked
// has tokens in it.
func errorOf(w *httptest.ResponseRecorder) string {
	var b struct {
		Error struct{ Code string }
	}
	_ = json.Unmarshal(w.Body.Bytes(), &b)
	return b.Error.Code
}

func confirmReq(token string) req {
	return req{method: "POST", path: confirmPath, body: SwitchTokenRequest{token}}
}

func (h *household) confirm(token string) TokenResponse {
	h.e.t.Helper()
	w := h.e.do(confirmReq(token))
	expect(h.e.t, w, 200, "")
	return decode[TokenResponse](h.e.t, w)
}

func (h *household) cancel(token string) string {
	h.e.t.Helper()
	w := h.e.do(req{method: "POST", path: cancelPath, body: SwitchTokenRequest{token}})
	expect(h.e.t, w, 200, "")
	return decode[SwitchCancelResponse](h.e.t, w).Status
}

func refreshReq(token string) req {
	return req{method: "POST", path: "/api/v1/auth/refresh", body: RefreshRequest{token}}
}

func meReq(token string) req { return req{method: "GET", path: "/api/v1/me", bearer: token} }

// TestSwitchInTwoSteps: preparing changes nothing, whatever becomes of its
// answer; confirming replaces the session; and a confirm whose answer was
// lost gives the same session again, once per switch, not once per ask.
func TestSwitchInTwoSteps(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	var ended []string
	e.svc.OnSessionReplaced(func(sid string) { ended = append(ended, sid) })
	e.exec(`INSERT INTO push_devices (token, user_id, platform, created_at, seen_at, profile_id, session_id) VALUES ('tok', ?, 'ios', 0, 0, ?, ?)`,
		h.login, h.sam, h.phone.SessionID)

	p := h.prepare(h.phone.AccessToken, h.mia, nil)
	if p.Profile.ID != h.mia || p.ExpiresIn != 120 {
		t.Errorf("prepared %s for %d s", p.Profile.Name, p.ExpiresIn)
	}
	if m := h.me(h.phone.AccessToken); m.Profile.ID != h.sam || len(ended) != 0 {
		t.Fatalf("preparing switched to %s, ended %v", m.Profile.Name, ended)
	}

	first := h.confirm(p.SwitchToken) // its answer is lost
	again := h.confirm(p.SwitchToken)
	if again.SessionID != first.SessionID || again.RefreshToken != first.RefreshToken || again.AccessToken == first.AccessToken {
		t.Error("the repeat isn't the same sign-in with a new access token")
	}
	if again.User == nil || again.User.Profile.ID != h.mia || h.me(again.AccessToken).Profile.ID != h.mia {
		t.Errorf("repeat's user %+v", again.User)
	}
	if !slices.Equal(ended, []string{h.phone.SessionID}) {
		t.Errorf("ended %v, want the old session once", ended)
	}
	if n := e.count(`SELECT count(*) FROM push_devices WHERE session_id = ? AND profile_id = ?`, first.SessionID, h.mia); n != 1 {
		t.Error("the push registration didn't move")
	}
	if n := e.count(`SELECT count(*) FROM sessions`); n != 1 {
		t.Errorf("%d sessions, want 1", n)
	}
	expect(t, e.do(meReq(h.phone.AccessToken)), 401, "invalid_token")
	expect(t, e.do(refreshReq(h.phone.RefreshToken)), 401, "invalid_token")
	// The new session's tokens rotate as any others, and end on reuse.
	e.refresh(again.RefreshToken)
	expect(t, e.do(confirmReq(p.SwitchToken)), 409, "switch_committed")
	e.clock.Advance(RefreshGrace + time.Second)
	expect(t, e.do(refreshReq(again.RefreshToken)), 401, "token_reused")
	if n := e.count(`SELECT count(*) FROM sessions`); n != 0 {
		t.Errorf("%d sessions outlived a reused token", n)
	}
	expect(t, e.do(confirmReq(p.SwitchToken)), 404, "switch_not_found")
}

// TestSwitchRepeatWindow: 30 seconds from the switch, however often it was
// asked in between.
func TestSwitchRepeatWindow(t *testing.T) {
	h := newHousehold(t)
	p := h.prepare(h.phone.AccessToken, h.alex, nil)
	h.e.clock.Advance(SwitchPrepareTTL - time.Second)
	first := h.confirm(p.SwitchToken)
	h.e.clock.Advance(RefreshGrace - time.Second)
	h.confirm(p.SwitchToken)
	h.e.clock.Advance(time.Second)
	if again := h.confirm(p.SwitchToken); again.RefreshToken != first.RefreshToken {
		t.Error("another refresh token at 30 seconds")
	}
	h.e.clock.Advance(time.Second)
	expect(t, h.e.do(confirmReq(p.SwitchToken)), 409, "switch_committed")
	if s := h.cancel(p.SwitchToken); s != SwitchCommitted {
		t.Errorf("cancel says %s", s)
	}
	// The session it made is untouched by all that.
	h.e.refresh(first.RefreshToken)
}

func TestSwitchPrepareExpires(t *testing.T) {
	h := newHousehold(t)
	p := h.prepare(h.phone.AccessToken, h.alex, nil)
	h.e.clock.Advance(SwitchPrepareTTL)
	expect(t, h.e.do(confirmReq(p.SwitchToken)), 410, "switch_expired")
	if s := h.cancel(p.SwitchToken); s != SwitchCanceled {
		t.Errorf("cancel says %s", s)
	}
	if m := h.me(h.phone.AccessToken); m.Profile.ID != h.sam {
		t.Errorf("on %s", m.Profile.Name)
	}
}

// TestSwitchCancel: a canceled switch can't happen, though its confirm
// arrives late; cancel touches its own attempt only.
func TestSwitchCancel(t *testing.T) {
	h := newHousehold(t)
	old := h.prepare(h.phone.AccessToken, h.mia, nil)
	p := h.prepare(h.phone.AccessToken, h.alex, nil)
	// A newer attempt replaces an older one.
	expect(t, h.e.do(confirmReq(old.SwitchToken)), 404, "switch_not_found")
	if s := h.cancel(old.SwitchToken); s != SwitchUnknown {
		t.Errorf("the replaced attempt: %s", s)
	}
	if s := h.cancel(p.SwitchToken); s != SwitchCanceled {
		t.Errorf("cancel: %s", s)
	}
	expect(t, h.e.do(confirmReq(p.SwitchToken)), 404, "switch_not_found")
	if s := h.cancel(p.SwitchToken); s != SwitchUnknown {
		t.Errorf("cancel again: %s", s)
	}
	if m := h.me(h.phone.AccessToken); m.Profile.ID != h.sam {
		t.Errorf("on %s", m.Profile.Name)
	}
}

// TestSwitchTokenIsItsOwnKind: no other token is a switch's, nor it theirs.
func TestSwitchTokenIsItsOwnKind(t *testing.T) {
	h := newHousehold(t)
	p := h.prepare(h.phone.AccessToken, h.alex, nil)
	for _, tok := range []string{"", h.phone.RefreshToken, h.phone.AccessToken, "ks_made-up"} {
		expect(t, h.e.do(confirmReq(tok)), 404, "switch_not_found")
	}
	expect(t, h.e.do(refreshReq(p.SwitchToken)), 401, "invalid_token")
	expect(t, h.e.do(meReq(p.SwitchToken)), 401, "invalid_token")
}

// TestSwitchChecksAgain: what allowed a switch must still hold when it is
// confirmed.
func TestSwitchChecksAgain(t *testing.T) {
	pin := strp("4821")
	for name, c := range map[string]struct {
		from, to string // "sam", "alex", "mia"
		pin      *string
		change   func(h *household)
		code     int
		err      string
	}{
		"the target's PIN changes": {"alex", "sam", pin, func(h *household) { h.newPIN(h.sam, strp("1111")) }, 409, "switch_changed"},
		"the target gets a PIN":    {"sam", "alex", nil, func(h *household) { h.newPIN(h.alex, strp("1111")) }, 409, "switch_changed"},
		"the PIN that let a kid leave changes": {"mia", "alex", pin,
			func(h *household) { h.newPIN(h.sam, strp("1111")) }, 409, "switch_changed"},
		"the target is removed":     {"sam", "alex", nil, func(h *household) { h.remove(h.alex) }, 404, "switch_not_found"},
		"the target is renamed":     {"sam", "alex", nil, func(h *household) { h.e.exec(`UPDATE profiles SET name = 'Al' WHERE id = ?`, h.alex) }, 200, ""},
		"the account is disabled":   {"sam", "alex", nil, func(h *household) { h.e.exec(`UPDATE users SET disabled = 1`) }, 403, "account_disabled"},
		"the provider took it back": {"sam", "alex", nil, func(h *household) { h.e.exec(`UPDATE users SET oidc_revoked_at = 1`) }, 404, "switch_not_found"},
		"the session ends":          {"sam", "alex", nil, func(h *household) { h.e.exec(`DELETE FROM sessions WHERE id <> ?`, h.phone.SessionID) }, 404, "switch_not_found"},
		"the session expires": {"sam", "alex", nil,
			func(h *household) { h.e.exec(`UPDATE sessions SET expires_at = 1 WHERE id <> ?`, h.phone.SessionID) }, 404, "switch_not_found"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHousehold(t)
			ids := map[string]string{"sam": h.sam, "alex": h.alex, "mia": h.mia}
			tok := h.e.login("sam", "pw-pw-pw-pw").AccessToken
			if c.from != "sam" {
				tok = h.switched(tok, ids[c.from], nil).AccessToken
			}
			p := h.prepare(tok, ids[c.to], c.pin)
			c.change(h)
			expect(t, h.e.do(confirmReq(p.SwitchToken)), c.code, c.err)
		})
	}
}

// newPIN and remove act as Sam on the phone.
func (h *household) newPIN(profile string, pin *string) {
	h.e.t.Helper()
	expect(h.e.t, h.e.do(req{method: "PUT", path: "/api/v1/profiles/" + profile + "/pin", bearer: h.phone.AccessToken, body: ProfilePINRequest{PIN: pin}}), 204, "")
}

func (h *household) remove(profile string) {
	h.e.t.Helper()
	expect(h.e.t, h.e.do(req{method: "DELETE", path: "/api/v1/profiles/" + profile, bearer: h.phone.AccessToken}), 204, "")
}

// TestSwitchPrepareNeedsThePIN: the PIN rules and their counting are those
// of a switch in one step, and a refused one leaves nothing to confirm.
func TestSwitchPrepareNeedsThePIN(t *testing.T) {
	h := newHousehold(t)
	mia := h.switched(h.phone.AccessToken, h.mia, nil)
	ask := func(profile string, pin *string) *httptest.ResponseRecorder {
		return h.e.do(req{method: "POST", path: switchPath, bearer: mia.AccessToken, body: SwitchProfileRequest{ProfileID: profile, PIN: pin, Prepare: true}})
	}
	expect(t, ask(h.sam, nil), 403, "pin_required")
	expect(t, ask(h.alex, nil), 403, "grown_up_pin_required")
	expect(t, ask(h.alex, strp("0000")), 403, "wrong_pin")
	if n := h.e.count(`SELECT count(*) FROM profile_switches`); n != 0 {
		t.Errorf("%d switches prepared without a PIN", n)
	}
	for range 4 {
		ask(h.alex, strp("0000"))
	}
	expect(t, ask(h.alex, &h.samPIN), 429, "rate_limited")
}

// browser is a web session: its cookies, by name.
type browser struct {
	h   *household
	jar map[string]*http.Cookie
}

func (h *household) browser() *browser {
	h.e.t.Helper()
	b := &browser{h, map[string]*http.Cookie{}}
	w := h.e.do(req{method: "POST", path: "/api/v1/auth/login", header: csrf, body: LoginRequest{Username: "sam", Password: "pw-pw-pw-pw", Cookie: true}})
	expect(h.e.t, w, 200, "")
	b.take(w)
	return b
}

func (b *browser) take(w *httptest.ResponseRecorder) {
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.jar, c.Name)
		} else {
			b.jar[c.Name] = c
		}
	}
}

func (b *browser) cookies() (out []*http.Cookie) {
	for _, c := range b.jar {
		out = append(out, c)
	}
	return out
}

// do asks with the browser's cookies; the answer's are taken only by take.
func (b *browser) do(method, path string, body any) *httptest.ResponseRecorder {
	return b.h.e.do(req{method: method, path: path, cookies: b.cookies(), header: csrf, body: body})
}

func (b *browser) prepare(profile string) string {
	b.h.e.t.Helper()
	w := b.do("POST", switchPath, SwitchProfileRequest{ProfileID: profile, Prepare: true})
	expect(b.h.e.t, w, 200, "")
	if len(w.Result().Cookies()) != 0 {
		b.h.e.t.Error("preparing changed cookies")
	}
	return decode[SwitchPrepared](b.h.e.t, w).SwitchToken
}

func (b *browser) profile() string {
	b.h.e.t.Helper()
	w := b.do("GET", "/api/v1/me", nil)
	expect(b.h.e.t, w, 200, "")
	return decode[Me](b.h.e.t, w).Profile.ID
}

// TestSwitchCookies: a browser's switch stays in its cookies, needs the
// CSRF header and that browser, and can be asked again whether its lost
// answer brought cookies or not.
func TestSwitchCookies(t *testing.T) {
	for _, arrived := range []bool{false, true} {
		h := newHousehold(t)
		b, other := h.browser(), h.browser()
		token := b.prepare(h.mia)
		body := SwitchTokenRequest{token}
		expect(t, h.e.do(req{method: "POST", path: confirmPath, cookies: b.cookies(), body: body}), 403, "csrf_required")
		expect(t, h.e.do(req{method: "POST", path: cancelPath, cookies: b.cookies(), body: body}), 403, "csrf_required")
		// The token alone, from no browser or another one, isn't enough.
		expect(t, h.e.do(confirmReq(token)), 403, "switch_not_yours")
		expect(t, other.do("POST", confirmPath, body), 403, "switch_not_yours")

		lost := b.do("POST", confirmPath, body)
		expect(t, lost, 200, "")
		if arrived {
			b.take(lost)
			if b.profile() != h.mia {
				t.Error("the cookies that arrived aren't Mia's")
			}
		}
		expect(t, h.e.do(confirmReq(token)), 403, "switch_not_yours")
		expect(t, other.do("POST", confirmPath, body), 403, "switch_not_yours")
		w := b.do("POST", confirmPath, body)
		expect(t, w, 200, "")
		if tr := decode[TokenResponse](t, w); tr.AccessToken != "" || tr.RefreshToken != "" || tr.User.Profile.ID != h.mia {
			t.Errorf("arrived %v: the repeat gave a browser tokens, or is on %s", arrived, tr.User.Profile.Name)
		}
		b.take(w)
		if b.profile() != h.mia || other.profile() != h.sam {
			t.Error("the wrong browser switched")
		}
		// Refreshed since: the newer cookies stay.
		r := b.do("POST", "/api/v1/auth/refresh", nil)
		expect(t, r, 200, "")
		b.take(r)
		w = b.do("POST", confirmPath, body)
		expect(t, w, 409, "switch_committed")
		if len(w.Result().Cookies()) != 0 {
			t.Error("a refused repeat set cookies")
		}
		if b.profile() != h.mia {
			t.Error("the newer cookies stopped working")
		}
	}
}

// TestSwitchCookieAfterARefresh: a refresh between the two steps doesn't
// stop the switch or its repeat, nor does its lost answer.
func TestSwitchCookieAfterARefresh(t *testing.T) {
	for _, lost := range []bool{false, true} {
		h := newHousehold(t)
		b := h.browser()
		body := SwitchTokenRequest{b.prepare(h.mia)}
		r := b.do("POST", "/api/v1/auth/refresh", nil)
		expect(t, r, 200, "")
		if !lost {
			b.take(r)
		}
		expect(t, b.do("POST", confirmPath, body), 200, "")
		w := b.do("POST", confirmPath, body)
		expect(t, w, 200, "")
		b.take(w)
		if b.profile() != h.mia {
			t.Error("not on Mia")
		}
	}
	// An old cookie, long since replaced, proves nothing.
	h := newHousehold(t)
	b := h.browser()
	old := b.cookies()
	b.take(b.do("POST", "/api/v1/auth/refresh", nil))
	h.e.clock.Advance(RefreshGrace + time.Second)
	body := SwitchTokenRequest{b.prepare(h.mia)}
	expect(t, h.e.do(req{method: "POST", path: confirmPath, cookies: old, header: csrf, body: body}), 403, "switch_not_yours")
	expect(t, b.do("POST", confirmPath, body), 200, "")
}

// TestSwitchRefusesACookieTwoBack: a cookie refreshed twice since proves
// nothing even within the grace, as a refresh with it wouldn't; the switch
// stays for the browser that has the current one.
func TestSwitchRefusesACookieTwoBack(t *testing.T) {
	h := newHousehold(t)
	b := h.browser()
	body := SwitchTokenRequest{b.prepare(h.mia)}
	old := b.cookies()
	for range 2 {
		w := b.do("POST", "/api/v1/auth/refresh", nil)
		expect(t, w, 200, "")
		b.take(w)
	}
	expect(t, h.e.do(req{method: "POST", path: confirmPath, cookies: old, header: csrf, body: body}), 403, "switch_not_yours")
	w := b.do("POST", confirmPath, body)
	expect(t, w, 200, "")
	b.take(w)
	if b.profile() != h.mia {
		t.Error("not on Mia")
	}
}

// TestRotateReadsTheClockAfterWaiting: a refresh that waited for the writer
// is judged by the time it got it, not by when it asked.
func TestRotateReadsTheClockAfterWaiting(t *testing.T) {
	for name, c := range map[string]struct {
		again bool // with a token refreshed once already
		until time.Duration
		want  error
	}{
		"expired": {false, RefreshTTL, errInvalidToken},
		"reused":  {true, RefreshGrace, errTokenReused},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHousehold(t)
			e := h.e
			if c.again {
				if _, err := e.svc.rotate(t.Context(), h.phone.RefreshToken); err != nil {
					t.Fatal(err)
				}
			}
			e.clock.Advance(c.until - time.Second)
			tx, err := e.st.W.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			waiting := e.st.W.Stats().WaitCount
			done := make(chan error, 1)
			go func() { _, err := e.svc.rotate(t.Context(), h.phone.RefreshToken); done <- err }()
			for deadline := time.Now().Add(5 * time.Second); e.st.W.Stats().WaitCount == waiting; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("it never waited")
				}
			}
			e.clock.Advance(2 * time.Second)
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
		})
	}
}

// TestSwitchLateRefresh: a refresh with the cookie the switch replaced, from
// a tab that slept through it, leaves the browser its new cookies.
func TestSwitchLateRefresh(t *testing.T) {
	h := newHousehold(t)
	b := h.browser()
	old := b.cookies()
	w := b.do("POST", confirmPath, SwitchTokenRequest{b.prepare(h.mia)})
	expect(t, w, 200, "")
	b.take(w)
	late := req{method: "POST", path: "/api/v1/auth/refresh", cookies: old, header: csrf}
	w = h.e.do(late)
	expect(t, w, 401, "session_switched")
	if len(w.Result().Cookies()) != 0 {
		t.Error("it touched the cookies")
	}
	if b.profile() != h.mia {
		t.Error("the switch was undone")
	}
	// Once the new session is over there is nothing left to protect.
	expect(t, b.do("POST", "/api/v1/auth/logout", map[string]string{"grown_up_pin": h.samPIN}), 204, "")
	w = h.e.do(late)
	expect(t, w, 401, "invalid_token")
	if len(w.Result().Cookies()) == 0 {
		t.Error("dead cookies were left")
	}
}

// TestSwitchLateRefreshAfterTwo: the first cookie of a browser that has
// switched twice since is still known for what it is.
func TestSwitchLateRefreshAfterTwo(t *testing.T) {
	h := newHousehold(t)
	b := h.browser()
	old := b.cookies()
	for _, profile := range []string{h.alex, h.mia} {
		w := b.do("POST", confirmPath, SwitchTokenRequest{b.prepare(profile)})
		expect(t, w, 200, "")
		b.take(w)
	}
	w := h.e.do(req{method: "POST", path: "/api/v1/auth/refresh", cookies: old, header: csrf})
	expect(t, w, 401, "session_switched")
	if len(w.Result().Cookies()) != 0 {
		t.Error("it touched the cookies")
	}
	if b.profile() != h.mia {
		t.Error("not on Mia")
	}
}

// TestSwitchChangedIsFinal: a confirm refused because a PIN changed can't
// succeed later, when the PIN is as it was.
func TestSwitchChangedIsFinal(t *testing.T) {
	h := newHousehold(t)
	p := h.prepare(h.phone.AccessToken, h.alex, nil)
	h.newPIN(h.alex, strp(h.samPIN))
	expect(t, h.e.do(confirmReq(p.SwitchToken)), 409, "switch_changed")
	h.newPIN(h.alex, nil)
	expect(t, h.e.do(confirmReq(p.SwitchToken)), 404, "switch_not_found")
	if m := h.me(h.phone.AccessToken); m.Profile.ID != h.sam {
		t.Errorf("on %s", m.Profile.Name)
	}
}

func TestSwitchRecordsAreCleanedUp(t *testing.T) {
	h := newHousehold(t)
	h.prepare(h.phone.AccessToken, h.alex, nil)
	h.e.clock.Advance(time.Hour)
	if err := h.e.svc.cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := h.e.count(`SELECT count(*) FROM profile_switches`); n != 1 {
		t.Errorf("%d records after an hour, want 1", n)
	}
	h.e.clock.Advance(switchKept)
	if err := h.e.svc.cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := h.e.count(`SELECT count(*) FROM profile_switches`); n != 0 {
		t.Errorf("%d records after a day", n)
	}
}

// TestSwitchRaces: a confirm at the same moment as whatever else ends or
// changes its session. Whoever comes first, nothing errs, no session is
// left that the other should have ended, and one switch makes one session.
func TestSwitchRaces(t *testing.T) {
	type race struct {
		with func(h *household, p SwitchPrepared, tok TokenResponse) req
		// check gets how the confirm and the other answered.
		check func(t *testing.T, h *household, confirm, other *httptest.ResponseRecorder)
	}
	// The password change's rounds go back and forth between two.
	const pwA, pwB = "pw-pw-pw-pw", "another-password"
	password := pwA
	next := func() string {
		if password == pwA {
			return pwB
		}
		return pwA
	}
	sessions := func(h *household) int {
		return h.e.count(`SELECT count(*) FROM sessions WHERE id <> ?`, h.phone.SessionID)
	}
	want := func(t *testing.T, h *household, n int, confirm, other *httptest.ResponseRecorder) {
		t.Helper()
		if got := sessions(h); got != n {
			t.Errorf("%d sessions, want %d (confirm %d, other %d)", got, n, confirm.Code, other.Code)
		}
	}
	for name, r := range map[string]race{
		"confirm": {
			func(_ *household, p SwitchPrepared, _ TokenResponse) req { return confirmReq(p.SwitchToken) },
			func(t *testing.T, h *household, c, o *httptest.ResponseRecorder) {
				expect(t, c, 200, "")
				expect(t, o, 200, "")
				if a, b := decode[TokenResponse](t, c), decode[TokenResponse](t, o); a.RefreshToken != b.RefreshToken {
					t.Error("two confirms made two sign-ins")
				}
				want(t, h, 1, c, o)
			}},
		"a switch in one step": {
			func(h *household, _ SwitchPrepared, tok TokenResponse) req {
				return req{method: "POST", path: switchPath, bearer: tok.AccessToken, body: SwitchProfileRequest{ProfileID: h.mia}}
			},
			func(t *testing.T, h *household, c, o *httptest.ResponseRecorder) { want(t, h, 1, c, o) }},
		"another prepare": {
			func(h *household, _ SwitchPrepared, tok TokenResponse) req {
				return req{method: "POST", path: switchPath, bearer: tok.AccessToken, body: SwitchProfileRequest{ProfileID: h.mia, Prepare: true}}
			},
			func(t *testing.T, h *household, c, o *httptest.ResponseRecorder) { want(t, h, 1, c, o) }},
		"cancel": {
			func(_ *household, p SwitchPrepared, _ TokenResponse) req {
				return req{method: "POST", path: cancelPath, body: SwitchTokenRequest{p.SwitchToken}}
			},
			func(t *testing.T, h *household, c, o *httptest.ResponseRecorder) {
				expect(t, o, 200, "")
				status := decode[SwitchCancelResponse](t, o).Status
				if ok := c.Code == 200; ok != (status == SwitchCommitted) {
					t.Errorf("confirm %d, cancel says %s", c.Code, status)
				}
				want(t, h, 1, c, o)
			}},
		"refresh": {
			func(_ *household, _ SwitchPrepared, tok TokenResponse) req { return refreshReq(tok.RefreshToken) },
			func(t *testing.T, h *household, c, o *httptest.ResponseRecorder) {
				expect(t, c, 200, "")
				want(t, h, 1, c, o)
			}},
		"sign-out": {
			func(_ *household, _ SwitchPrepared, tok TokenResponse) req {
				return req{method: "POST", path: "/api/v1/auth/logout", bearer: tok.AccessToken}
			},
			func(t *testing.T, h *household, c, o *httptest.ResponseRecorder) {
				if c.Code != 200 {
					want(t, h, 0, c, o)
				}
			}},
		"password change": {
			func(h *household, _ SwitchPrepared, _ TokenResponse) req {
				return h.e.changePassword(h.phone.AccessToken, password, next())
			},
			func(t *testing.T, h *household, c, o *httptest.ResponseRecorder) {
				expect(t, o, 204, "")
				password = next()
				want(t, h, 0, c, o)
			}},
		"the target removed": {
			func(h *household, _ SwitchPrepared, _ TokenResponse) req {
				return req{method: "DELETE", path: "/api/v1/profiles/" + h.alex, bearer: h.phone.AccessToken}
			},
			func(t *testing.T, h *household, c, o *httptest.ResponseRecorder) {
				expect(t, o, 204, "")
				// The session goes with the profile if the switch was first,
				// and stays on Sam if not; either way none is on Alex.
				if n := h.e.count(`SELECT count(*) FROM sessions WHERE active_profile_id IS NOT NULL`); n != 0 {
					t.Errorf("%d sessions on a removed profile", n)
				}
			}},
		"a new PIN": {
			func(h *household, _ SwitchPrepared, _ TokenResponse) req {
				return req{method: "PUT", path: "/api/v1/profiles/" + h.alex + "/pin", bearer: h.phone.AccessToken, body: ProfilePINRequest{PIN: strp("1111")}}
			},
			func(t *testing.T, h *household, c, o *httptest.ResponseRecorder) {
				expect(t, o, 204, "")
				want(t, h, 1, c, o)
			}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHousehold(t)
			elsewhere := h.e.replica()
			password = pwA
			rounds := 6
			if storetest.Postgres() {
				rounds = 12
			}
			for i := range rounds {
				if h.e.count(`SELECT count(*) FROM profiles WHERE id = ?`, h.alex) == 0 {
					h.alex = h.create(h.phone.AccessToken, CreateProfileRequest{Name: "Alex", Kind: ProfileGrownUp}).ID
				}
				h.e.exec(`UPDATE profiles SET pin_hash = NULL WHERE id = ?`, h.alex)
				h.e.exec(`DELETE FROM sessions WHERE id <> ?`, h.phone.SessionID)
				tok := h.e.login("sam", password)
				p := h.prepare(tok.AccessToken, h.alex, nil)
				other := r.with(h, p, tok)
				var c, o *httptest.ResponseRecorder
				var wg sync.WaitGroup
				start := make(chan struct{})
				wg.Go(func() {
					<-start
					time.Sleep(time.Duration(i%3) * time.Millisecond)
					c = elsewhere.do(confirmReq(p.SwitchToken))
				})
				wg.Go(func() { <-start; time.Sleep(time.Duration(i%4) * time.Millisecond); o = h.e.do(other) })
				close(start)
				wg.Wait()
				if c.Code >= 500 || o.Code >= 500 {
					t.Fatalf("confirm %d %s, other %d %s", c.Code, errorOf(c), o.Code, errorOf(o))
				}
				r.check(t, h, c, o)
			}
		})
	}
}

// TestSwitchWaitsForWhatHoldsItsSession: on Postgres, a confirm that comes
// second waits, and then goes by what the first left. Deterministic, where
// TestSwitchRaces tries its luck.
func TestSwitchWaitsForWhatHoldsItsSession(t *testing.T) {
	if !storetest.Postgres() {
		t.Skip("needs " + storetest.Env)
	}
	for name, c := range map[string]struct {
		do   []string // each with the session's id
		code int
		err  string
	}{
		"ended":    {[]string{`DELETE FROM sessions WHERE id = ?`}, 404, "switch_not_found"},
		"expired":  {[]string{`UPDATE sessions SET expires_at = 1 WHERE id = ?`}, 404, "switch_not_found"},
		"canceled": {[]string{`SELECT id FROM sessions WHERE id = ? FOR UPDATE`, `DELETE FROM profile_switches WHERE parent_id = ?`}, 404, "switch_not_found"},
		"disabled": {[]string{`UPDATE users SET disabled = 1 WHERE id = (SELECT user_id FROM sessions WHERE id = ?)`}, 403, "account_disabled"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHousehold(t)
			p := h.prepare(h.phone.AccessToken, h.alex, nil)
			tx, err := h.e.replica().st.W.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			for _, q := range c.do {
				if _, err := tx.Exec(q, h.phone.SessionID); err != nil {
					t.Fatal(err)
				}
			}
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- h.e.do(confirmReq(p.SwitchToken)) }()
			select {
			case w := <-done:
				t.Fatalf("it didn't wait: %d %s", w.Code, errorOf(w))
			case <-time.After(200 * time.Millisecond):
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			expect(t, <-done, c.code, c.err)
		})
	}
}

// TestWaitsForAHeldSession: a refresh and a switch in one step wait for a
// switch that is replacing their session, holding nothing it needs (a
// refresh that took its token first would deadlock with it), and then find
// the session gone.
func TestWaitsForAHeldSession(t *testing.T) {
	if !storetest.Postgres() {
		t.Skip("needs " + storetest.Env)
	}
	for name, ask := range map[string]func(h *household) req{
		"refresh": func(h *household) req { return refreshReq(h.phone.RefreshToken) },
		"switch": func(h *household) req {
			return req{method: "POST", path: switchPath, bearer: h.phone.AccessToken, body: SwitchProfileRequest{ProfileID: h.alex}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHousehold(t)
			tx, err := h.e.replica().st.W.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.Exec(`SELECT id FROM sessions WHERE id = ? FOR UPDATE`, h.phone.SessionID); err != nil {
				t.Fatal(err)
			}
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- h.e.do(ask(h)) }()
			select {
			case w := <-done:
				t.Fatalf("it didn't wait: %d %s", w.Code, errorOf(w))
			case <-time.After(200 * time.Millisecond):
			}
			if _, err := tx.Exec(`DELETE FROM sessions WHERE id = ?`, h.phone.SessionID); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if w := <-done; w.Code != 401 {
				t.Errorf("got %d %s", w.Code, errorOf(w))
			}
			if n := h.e.count(`SELECT count(*) FROM sessions`); n != 0 {
				t.Errorf("%d sessions left", n)
			}
		})
	}
}

// TestPasswordChangeWaitsForASwitch: a new password signs out a session that
// a switch was still making.
func TestPasswordChangeWaitsForASwitch(t *testing.T) {
	if !storetest.Postgres() {
		t.Skip("needs " + storetest.Env)
	}
	h := newHousehold(t)
	tv := h.e.login("sam", "pw-pw-pw-pw")
	tx, err := h.e.replica().st.W.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := h.e.svc.holdLogin(t.Context(), tx, h.login); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.e.svc.succeed(t.Context(), tx, &Session{ID: tv.SessionID, UserID: h.login}, profileRow{Profile: Profile{ID: h.alex}}, "", nil); err != nil {
		t.Fatal(err)
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- h.e.do(h.e.changePassword(h.phone.AccessToken, "pw-pw-pw-pw", "another-password")) }()
	select {
	case w := <-done:
		t.Fatalf("it didn't wait: %d %s", w.Code, errorOf(w))
	case <-time.After(400 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	expect(t, <-done, 204, "")
	if n := h.e.count(`SELECT count(*) FROM sessions WHERE id <> ?`, h.phone.SessionID); n != 0 {
		t.Errorf("%d other sessions outlived the password change", n)
	}
}
