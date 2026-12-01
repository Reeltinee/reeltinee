package auth

import (
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func (e *env) pairStart(name string) PairStartResponse {
	e.t.Helper()
	w := e.do(req{method: "POST", path: "/api/v1/auth/pair/start", body: PairStartRequest{DeviceName: name, DeviceKind: "tv"}})
	expect(e.t, w, 200, "")
	return decode[PairStartResponse](e.t, w)
}

func (e *env) poll(secret string) (int, string, TokenResponse) {
	e.t.Helper()
	w := e.do(req{method: "POST", path: "/api/v1/auth/pair/poll", body: PairPollRequest{secret}})
	if w.Code != 200 {
		return w.Code, errCode(w), TokenResponse{}
	}
	tr := decode[TokenResponse](e.t, w)
	return w.Code, tr.Status, tr
}

func TestPairing(t *testing.T) {
	e := newEnv(t)
	uid := e.user("ana", "pw-pw-pw", false)
	phone := e.login("ana", "pw-pw-pw")

	p := e.pairStart("Living room")
	if !regexp.MustCompile(`^[A-HJ-NP-Z2-9]{4}-[A-HJ-NP-Z2-9]{4}$`).MatchString(p.Code) ||
		!strings.HasPrefix(p.DeviceSecret, "kd_") || p.ExpiresIn != 600 || p.Interval != 5 {
		t.Fatalf("%+v", p)
	}
	if n := e.count(`SELECT count(*) FROM pairings WHERE length(code_hash) = 32 AND length(secret_hash) = 32`); n != 1 {
		t.Error("pairing not stored as hashes")
	}

	if code, status, _ := e.poll(p.DeviceSecret); code != 200 || status != "pending" {
		t.Fatalf("poll before approval: %d %s", code, status)
	}

	// Approving needs a signed-in user.
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", body: PairCodeRequest{p.Code}}), 401, "unauthenticated")

	// The approving screen shows the TV's name first; codes are accepted as typed.
	typed := strings.ToLower(strings.ReplaceAll(p.Code, "-", " "))
	w := e.do(req{method: "POST", path: "/api/v1/auth/pair/lookup", bearer: phone.AccessToken, body: PairCodeRequest{typed}})
	expect(t, w, 200, "")
	if d := decode[PairDevice](t, w); d.DeviceName != "Living room" || d.DeviceKind != "tv" || d.ExpiresIn != 600 {
		t.Errorf("%+v", d)
	}
	e.clock.Advance(time.Minute)
	w = e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: phone.AccessToken, body: PairCodeRequest{typed}})
	expect(t, w, 200, "")
	if d := decode[PairDevice](t, w); d.DeviceName != "Living room" {
		t.Errorf("%+v", d)
	}
	// A code is approved once.
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: phone.AccessToken, body: PairCodeRequest{p.Code}}), 404, "pairing_not_found")

	// The TV receives its session exactly once, even when polls race.
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		results []string
		tokens  TokenResponse
	)
	for range 5 {
		wg.Go(func() {
			code, status, tr := e.poll(p.DeviceSecret)
			mu.Lock()
			defer mu.Unlock()
			results = append(results, status)
			if code == 200 {
				tokens = tr
			}
		})
	}
	wg.Wait()
	approved, used := 0, 0
	for _, r := range results {
		switch r {
		case "approved":
			approved++
		case "pairing_used":
			used++
		}
	}
	if approved != 1 || used != 4 {
		t.Fatalf("poll results %v", results)
	}
	if tokens.AccessToken == "" || tokens.RefreshToken == "" || tokens.User == nil || tokens.User.ID != uid {
		t.Fatalf("%+v", tokens)
	}
	w = e.do(req{method: "GET", path: "/api/v1/me/devices", bearer: tokens.AccessToken})
	var tv Device
	for _, d := range decode[DeviceList](t, w).Items {
		if d.Current {
			tv = d
		}
	}
	if tv.Name != "Living room" || tv.Kind != "tv" || tv.Method != MethodPairing {
		t.Errorf("tv session %+v", tv)
	}
	if code, status, _ := e.poll(p.DeviceSecret); code != 410 || status != "pairing_used" {
		t.Errorf("poll after release: %d %s", code, status)
	}
}

func TestPairingExpiry(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw", false)
	p := e.pairStart("TV")
	e.clock.Advance(PairingTTL)
	phone := e.login("ana", "pw-pw-pw")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/lookup", bearer: phone.AccessToken, body: PairCodeRequest{p.Code}}), 410, "pairing_expired")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: phone.AccessToken, body: PairCodeRequest{p.Code}}), 410, "pairing_expired")
	if code, status, _ := e.poll(p.DeviceSecret); code != 410 || status != "pairing_expired" {
		t.Errorf("poll: %d %s", code, status)
	}
	// Approved in time but collected too late is expired too.
	p = e.pairStart("TV")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: phone.AccessToken, body: PairCodeRequest{p.Code}}), 200, "")
	e.clock.Advance(PairingTTL)
	if code, status, _ := e.poll(p.DeviceSecret); code != 410 || status != "pairing_expired" {
		t.Errorf("late poll: %d %s", code, status)
	}
	if code, status, _ := e.poll("kd_unknown"); code != 404 || status != "pairing_not_found" {
		t.Errorf("unknown secret: %d %s", code, status)
	}
}

func TestPairingRateLimits(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw", false)
	phone := e.login("ana", "pw-pw-pw")
	p := e.pairStart("TV")
	for i := range 5 {
		w := e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: phone.AccessToken,
			addr: "198.51.100." + string(rune('1'+i)), body: PairCodeRequest{"ZZZZ-ZZZZ"}})
		expect(t, w, 404, "pairing_not_found")
	}
	// Out of guesses, even with the right code.
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: phone.AccessToken, body: PairCodeRequest{p.Code}}), 429, "rate_limited")
	e.clock.Advance(time.Minute)
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: phone.AccessToken, body: PairCodeRequest{p.Code}}), 200, "")

	// Starting pairings is limited per address.
	e2 := newEnv(t)
	for range 10 {
		e2.pairStart("TV")
	}
	expect(t, e2.do(req{method: "POST", path: "/api/v1/auth/pair/start", body: PairStartRequest{}}), 429, "rate_limited")
	expect(t, e2.do(req{method: "POST", path: "/api/v1/auth/pair/start", addr: "198.51.100.7", body: PairStartRequest{}}), 200, "")
}

func TestPairingDisabledUser(t *testing.T) {
	e := newEnv(t)
	uid := e.user("ana", "pw-pw-pw", false)
	phone := e.login("ana", "pw-pw-pw")
	p := e.pairStart("TV")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: phone.AccessToken, body: PairCodeRequest{p.Code}}), 200, "")
	e.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, uid)
	if code, status, _ := e.poll(p.DeviceSecret); code != 403 || status != "account_disabled" {
		t.Errorf("poll: %d %s", code, status)
	}
}

// Review: a paired device's sign-in counted from the approval, so an admin
// whose own sign-in was stale could mint a fresh admin session.
func TestPairingInheritsApproverSignIn(t *testing.T) {
	e := newEnv(t)
	e.user("admin", "pw-pw-pw", true)
	admin := e.login("admin", "pw-pw-pw")
	signedIn := e.clock.Now()
	e.clock.Advance(AdminReauth - 10*time.Minute)
	admin = e.refresh(admin.RefreshToken)
	p := e.pairStart("TV")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: admin.AccessToken, body: PairCodeRequest{p.Code}}), 200, "")
	_, _, tv := e.poll(p.DeviceSecret)
	w := e.do(req{method: "GET", path: "/api/v1/me", bearer: tv.AccessToken})
	expect(t, w, 200, "")
	if at := decode[Me](t, w).Session.SignedInAt; !at.Equal(signedIn) {
		t.Errorf("TV signed in at %v, want the approver's %v", at, signedIn)
	}
	// Admin calls are refused outright now: a paired TV is never an admin
	// (TestPairedTVIsNeverAdmin, owner).
	expect(t, e.do(req{method: "POST", path: "/api/v1/test/admin", bearer: tv.AccessToken}), 403, "forbidden")
}

// Owner rule 1: "The code lasts while it is on
// screen, if you navigate away it is expired and a new one is needed."
func TestPairingCodeEndsWhenTheTVLeavesTheScreen(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw", false)
	phone := e.login("ana", "pw-pw-pw")
	p := e.pairStart("TV")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/cancel", body: PairPollRequest{p.DeviceSecret}}), 204, "")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: phone.AccessToken, body: PairCodeRequest{p.Code}}), 410, "pairing_expired")
	if code, status, _ := e.poll(p.DeviceSecret); code != 410 || status != "pairing_expired" {
		t.Errorf("poll after cancel: %d %s", code, status)
	}
	// Coming back makes a new code, which works.
	q := e.pairStart("TV")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: phone.AccessToken, body: PairCodeRequest{q.Code}}), 200, "")
	// Canceling is quiet about secrets it doesn't know, and can't undo an approval.
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/cancel", body: PairPollRequest{"kd_unknown"}}), 204, "")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/cancel", body: PairPollRequest{q.DeviceSecret}}), 204, "")
	if code, status, _ := e.poll(q.DeviceSecret); code != 200 || status != "approved" {
		t.Errorf("approved poll after a late cancel: %d %s", code, status)
	}
}

// Owner rule 4: a paired TV is never an admin, even when an admin
// approves it; it still watches (GET /me works) but admin calls are refused.
func TestPairedTVIsNeverAdmin(t *testing.T) {
	e := newEnv(t)
	e.user("root", "pw-pw-pw", true)
	admin := e.login("root", "pw-pw-pw")
	expect(t, e.do(req{method: "POST", path: "/api/v1/test/admin", bearer: admin.AccessToken}), 200, "")
	p := e.pairStart("TV")
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: admin.AccessToken, body: PairCodeRequest{p.Code}}), 200, "")
	code, _, tv := e.poll(p.DeviceSecret)
	if code != 200 || tv.User == nil || tv.User.IsAdmin {
		t.Fatalf("pairing answer: %d %+v", code, tv.User)
	}
	expect(t, e.do(req{method: "POST", path: "/api/v1/test/admin", bearer: tv.AccessToken}), 403, "forbidden")
	w := e.do(req{method: "GET", path: "/api/v1/me", bearer: tv.AccessToken})
	expect(t, w, 200, "")
	if me := decode[Me](t, w); me.IsAdmin {
		t.Error("/me says the paired TV is an admin")
	}
}

// Owner rule 5: "expired codes display exactly that, they're
// expired you need a refresh and the steps to do it"; a wrong code stays
// "not found".
func TestExpiredCodeSaysItExpiredWithSteps(t *testing.T) {
	e := newEnv(t)
	e.user("ana", "pw-pw-pw", false)
	phone := e.login("ana", "pw-pw-pw")
	p := e.pairStart("TV")
	e.clock.Advance(PairingTTL + time.Minute)
	w := e.do(req{method: "POST", path: "/api/v1/auth/pair/lookup", bearer: phone.AccessToken, body: PairCodeRequest{p.Code}})
	expect(t, w, 410, "pairing_expired")
	if !strings.Contains(w.Body.String(), "go back and open sign-in again") {
		t.Errorf("no steps in %s", w.Body.String())
	}
	expect(t, e.do(req{method: "POST", path: "/api/v1/auth/pair/lookup", bearer: phone.AccessToken, body: PairCodeRequest{"ZZZZ-ZZZZ"}}), 404, "pairing_not_found")
}
