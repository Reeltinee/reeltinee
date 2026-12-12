package auth

import (
	"context"
	"strings"
	"testing"
	"time"
)

func strp(s string) *string { return &s }

func (e *env) setPIN(token string, pin *string, current string) req {
	return req{method: "PUT", path: "/api/v1/me/pin", bearer: token, body: PINRequest{PIN: pin, CurrentPIN: current}}
}

func (e *env) verifyPIN(token, pin string) req {
	return req{method: "POST", path: "/api/v1/me/pin/verify", bearer: token, body: PINVerifyRequest{PIN: pin}}
}

func (e *env) pinSet(token string) bool {
	e.t.Helper()
	w := e.do(req{method: "GET", path: "/api/v1/me", bearer: token})
	expect(e.t, w, 200, "")
	m := decode[Me](e.t, w)
	if m.PINSet == nil {
		e.t.Fatal("GET /me has no pin_set")
	}
	return *m.PINSet
}

// pairedTV pairs a TV to the user signed in as phone and returns its tokens.
func (e *env) pairedTV(phone string) TokenResponse {
	e.t.Helper()
	p := e.pairStart("Living room")
	expect(e.t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: phone, body: PairCodeRequest{p.Code}}), 200, "")
	code, status, tr := e.poll(p.DeviceSecret)
	if code != 200 || status != "approved" {
		e.t.Fatalf("poll: %d %s", code, status)
	}
	return tr
}

func TestPIN(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw-pw", false)
	phone := e.login("ana", "pw-pw-pw-pw")
	tv := e.pairedTV(phone.AccessToken)

	// No PIN: verify passes whatever is typed, and GET /me says so.
	if e.pinSet(tv.AccessToken) {
		t.Fatal("pin_set before one was set")
	}
	expect(t, e.do(e.verifyPIN(tv.AccessToken, "")), 204, "")
	expect(t, e.do(e.verifyPIN(tv.AccessToken, "1234")), 204, "")
	expect(t, e.do(req{method: "POST", path: "/api/v1/me/pin/verify", body: PINVerifyRequest{PIN: "1234"}}), 401, "unauthenticated")

	for _, bad := range []string{"", "123", "12345", "12a4", "١٢٣٤"} {
		expect(t, e.do(e.setPIN(tv.AccessToken, strp(bad), "")), 400, "bad_request")
	}
	// The first PIN needs no current one, even from the TV.
	expect(t, e.do(e.setPIN(tv.AccessToken, strp("2468"), "")), 204, "")
	if !e.pinSet(phone.AccessToken) || !e.pinSet(tv.AccessToken) {
		t.Fatal("pin_set false after setting one")
	}
	if n := e.count(`SELECT count(*) FROM profiles WHERE pin_hash LIKE '$argon2id$%'`); n != 1 {
		t.Errorf("%d hashed PINs, want 1", n)
	}
	expect(t, e.do(e.verifyPIN(tv.AccessToken, "2468")), 204, "")
	expect(t, e.do(e.verifyPIN(tv.AccessToken, "1357")), 403, "wrong_pin")
	expect(t, e.do(e.verifyPIN(tv.AccessToken, "")), 403, "wrong_pin")

	// From the TV, changing or turning it off asks for the current PIN.
	expect(t, e.do(e.setPIN(tv.AccessToken, strp("1111"), "")), 403, "wrong_pin")
	expect(t, e.do(e.setPIN(tv.AccessToken, strp("1111"), "0000")), 403, "wrong_pin")
	expect(t, e.do(e.setPIN(tv.AccessToken, nil, "")), 403, "wrong_pin")
	expect(t, e.do(e.verifyPIN(tv.AccessToken, "2468")), 204, "")
	expect(t, e.do(e.setPIN(tv.AccessToken, strp("1111"), "2468")), 204, "")
	expect(t, e.do(e.verifyPIN(tv.AccessToken, "2468")), 403, "wrong_pin")
	expect(t, e.do(e.verifyPIN(tv.AccessToken, "1111")), 204, "")

	// Signed in as themselves (not a paired TV), a person who forgot it
	// resets or turns it off without it.
	expect(t, e.do(e.setPIN(phone.AccessToken, strp("9999"), "")), 204, "")
	expect(t, e.do(e.verifyPIN(tv.AccessToken, "9999")), 204, "")
	expect(t, e.do(e.setPIN(phone.AccessToken, nil, "")), 204, "")
	if e.pinSet(tv.AccessToken) {
		t.Error("pin_set after turning it off")
	}
	expect(t, e.do(e.verifyPIN(tv.AccessToken, "0000")), 204, "")

	for _, secret := range []string{"2468", "1111", "9999"} {
		if strings.Contains(e.logs.String(), `"`+secret+`"`) {
			t.Errorf("the log has PIN %s", secret)
		}
	}
}

func TestPINRateLimit(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw-pw", false)
	e.user("sam", "pw-pw-pw-pw", false)
	ana := e.login("ana", "pw-pw-pw-pw")
	sam := e.login("sam", "pw-pw-pw-pw")
	expect(t, e.do(e.setPIN(ana.AccessToken, strp("2468"), "")), 204, "")
	expect(t, e.do(e.setPIN(sam.AccessToken, strp("2468"), "")), 204, "")

	// Right PINs cost nothing.
	for i := 0; i < 10; i++ {
		expect(t, e.do(e.verifyPIN(ana.AccessToken, "2468")), 204, "")
	}
	for i := 0; i < 5; i++ {
		expect(t, e.do(e.verifyPIN(ana.AccessToken, "0000")), 403, "wrong_pin")
	}
	// Out of tries, even the right PIN waits; others are unaffected.
	expect(t, e.do(e.verifyPIN(ana.AccessToken, "2468")), 429, "rate_limited")
	expect(t, e.do(e.verifyPIN(sam.AccessToken, "2468")), 204, "")
	e.clock.Advance(5 * time.Minute)
	expect(t, e.do(e.verifyPIN(ana.AccessToken, "2468")), 204, "")
}

func TestPINKids(t *testing.T) {
	e := newEnv(t)
	kid := e.user("june", "pw-pw-pw-pw", false)
	e.svc.OnRestricted(func(_ context.Context, userID string, _ bool) bool { return userID == kid })
	tok := e.login("june", "pw-pw-pw-pw")
	expect(t, e.do(e.setPIN(tok.AccessToken, strp("1234"), "")), 403, "kids_no_pin")
	if e.pinSet(tok.AccessToken) {
		t.Error("a kids profile has a PIN")
	}
	expect(t, e.do(e.verifyPIN(tok.AccessToken, "")), 204, "")
	// Turning off a PIN is allowed: one set before the kids profile goes.
	expect(t, e.do(e.setPIN(tok.AccessToken, nil, "")), 204, "")
}
