package auth

import (
	"context"
	"testing"
	"time"
)

func TestResetAdmin(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	uid := e.user("ana", "old-password", false)
	e.login("ana", "old-password")
	e.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, uid)

	// An existing user, no password: admin and enabled, sign-in untouched.
	if created, err := ResetAdmin(ctx, e.st, "Ana", "", time.Now()); err != nil || created {
		t.Fatalf("created %v, %v", created, err)
	}
	if n := e.count(`SELECT count(*) FROM users WHERE id = ? AND is_admin = 1 AND disabled = 0`, uid); n != 1 {
		t.Error("not an enabled admin")
	}
	if n := e.count(`SELECT count(*) FROM sessions WHERE user_id = ?`, uid); n == 0 {
		t.Error("sessions ended without a new password")
	}

	// A new password replaces the old one and ends the sessions.
	if _, err := ResetAdmin(ctx, e.st, "ana", "new-password", time.Now()); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM sessions WHERE user_id = ?`, uid); n != 0 {
		t.Error("sessions kept after a new password")
	}
	e.login("ana", "new-password")

	// A missing user needs a password, and then is created.
	if _, err := ResetAdmin(ctx, e.st, "bo", "", time.Now()); err == nil {
		t.Error("created a user with no way to sign in")
	}
	if created, err := ResetAdmin(ctx, e.st, "bo", "bo-password", time.Now()); err != nil || !created {
		t.Fatalf("created %v, %v", created, err)
	}
	e.login("bo", "bo-password")
	for _, bad := range [][2]string{{"no spaces", "long-enough"}, {"cy", "x"}} {
		if _, err := ResetAdmin(ctx, e.st, bad[0], bad[1], time.Now()); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
