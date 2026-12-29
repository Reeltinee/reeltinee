package auth

import (
	"context"
	"testing"
)

func TestKidsDefaultNeverBecomesGrownUp(t *testing.T) {
	h := newHousehold(t)
	e := h.e
	kid := e.user("child", "pw-pw-pw-pw", false)
	e.exec(`UPDATE profiles SET kind='kids' WHERE id=?`, kid)
	tok := e.login("child", "pw-pw-pw-pw").AccessToken
	list := func() ProfileList {
		return decode[ProfileList](t, e.do(req{method: "GET", path: "/api/v1/profiles", bearer: tok}))
	}
	if !h.me(tok).KidsPINExempt || !list().KidsPINExempt {
		t.Fatal("no exemption for an unmerged child")
	}
	e.exec(`UPDATE household_logins SET household_id=?, default_profile_id=? WHERE user_id=?`, h.id, h.mia, kid)
	e.exec(`UPDATE sessions SET device_grant='kids' WHERE user_id=?`, kid)
	if h.me(tok).KidsPINExempt || list().KidsPINExempt {
		t.Fatal("filtered list exempted a kids grant")
	}
	expect(t, e.do(req{method: "DELETE", path: "/api/v1/profiles/" + h.mia, bearer: h.phone.AccessToken}), 409, "kids_login_default")
	if !h.me(tok).Kids || h.defaultProfile(kid) != h.mia {
		t.Fatal("child login changed")
	}
	e.exec(`UPDATE profiles SET pin_hash=NULL WHERE household_id=?`, h.id)
	if hashes, _, err := e.svc.kidsLockPIN(context.Background(), h.me(tok).Session.ID); err != nil || hashes == nil {
		t.Fatal("damaged household must stay locked", err)
	}
}

func TestConcurrentProfilePINClear(t *testing.T) {
	h := newHousehold(t)
	pin := "1234"
	svc := h.e.svc
	ctx := context.Background()
	if err := svc.writeProfilePIN(ctx, h.id, h.alex, &pin); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, pid := range []string{h.sam, h.alex} {
		go func() { <-start; results <- svc.writeProfilePIN(ctx, h.id, pid, nil) }()
	}
	close(start)
	a, b := <-results, <-results
	if !(a == nil && b == errLastPIN || a == errLastPIN && b == nil) {
		t.Fatalf("concurrent clears: %v and %v", a, b)
	}
}
