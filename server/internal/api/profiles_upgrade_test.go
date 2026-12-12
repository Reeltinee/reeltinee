package api

import (
	"context"
	"testing"
)

// TestCopyKidsLimits: once after the upgrade, a login with a kids policy
// gets a kids profile with its effective limits (the strictest of its
// groups'); a grown-up and an admin keep grown-up profiles; a second run
// changes nothing.
func TestCopyKidsLimits(t *testing.T) {
	e := newKidsEnv(t)
	ctx := context.Background()
	var bothID string
	if err := e.st.R.QueryRow(`SELECT id FROM users WHERE username = 'both'`).Scan(&bothID); err != nil {
		t.Fatal(err)
	}
	n, err := e.svc.CopyKidsLimits(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 { // kid, tiny, both
		t.Errorf("copied %d profiles, want 3", n)
	}
	limits := func(id string) (kind, value string) {
		t.Helper()
		var v *string
		if err := e.st.R.QueryRow(`SELECT kind, kids_limits FROM profiles WHERE id = ?`, id).Scan(&kind, &v); err != nil {
			t.Fatal(err)
		}
		if v != nil {
			value = *v
		}
		return kind, value
	}
	if k, v := limits(e.kidID); k != "kids" || v != `{"max_age":10,"allow_unrated":false,"live_categories":["Kids TV"]}` {
		t.Errorf("kid: %s %s", k, v)
	}
	// In both groups: the lowest age, unrated only if both allow it, the
	// categories both list.
	if k, v := limits(bothID); k != "kids" || v != `{"max_age":0,"allow_unrated":false,"live_categories":["Kids TV"]}` {
		t.Errorf("both: %s %s", k, v)
	}
	for _, id := range []string{e.adultID, e.rootID} {
		if k, v := limits(id); k != "grown_up" || v != "" {
			t.Errorf("%s: %s %s", id, k, v)
		}
	}
	e.exec(`UPDATE profiles SET kind = 'grown_up', kids_limits = NULL WHERE id = ?`, e.kidID)
	if n, err := e.svc.CopyKidsLimits(ctx); err != nil || n != 0 {
		t.Errorf("second run: %d, %v", n, err)
	}
	if k, _ := limits(e.kidID); k != "grown_up" {
		t.Error("the second run copied again")
	}
}
