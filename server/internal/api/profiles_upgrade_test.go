package api

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"testing"

	"github.com/reeltinee/reeltinee/internal/auth"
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
	// While the capability is off, every start copies again: a group edit
	// in between counts.
	e.exec(`UPDATE profiles SET kind = 'grown_up', kids_limits = NULL WHERE id = ?`, e.kidID)
	if n, err := e.svc.CopyKidsLimits(ctx); err != nil || n != 3 {
		t.Errorf("second run with profiles off: %d, %v", n, err)
	}
	if k, _ := limits(e.kidID); k != "kids" {
		t.Error("the second run with profiles off didn't copy again")
	}
	// Servers before 1.19.3 marked the copy done while the capability was
	// off: switching it on copies again all the same, once.
	e.exec(`UPDATE settings SET value = '"done"' WHERE key = ?`, profilesKidsCopied)
	e.exec(`UPDATE profiles SET kind = 'grown_up', kids_limits = NULL WHERE id = ?`, e.kidID)
	e.svc.profiles = true
	if n, err := e.svc.CopyKidsLimits(ctx); err != nil || n != 3 {
		t.Errorf("first run with profiles on: %d, %v", n, err)
	}
	if k, _ := limits(e.kidID); k != "kids" {
		t.Error("switching profiles on didn't copy again")
	}
	// From then on a profile's limits are its own.
	e.exec(`UPDATE profiles SET kind = 'grown_up', kids_limits = NULL WHERE id = ?`, e.kidID)
	if n, err := e.svc.CopyKidsLimits(ctx); err != nil || n != 0 {
		t.Errorf("run after profiles on: %d, %v", n, err)
	}
	if k, _ := limits(e.kidID); k != "grown_up" {
		t.Error("a run with profiles on copied again")
	}
}

// TestCopyKidsLimitsFollowsGroupEdits: a login whose kids limits went
// while profiles were off gets a grown-up profile again at the next start.
func TestCopyKidsLimitsFollowsGroupEdits(t *testing.T) {
	e := newKidsEnv(t)
	ctx := context.Background()
	if _, err := e.svc.CopyKidsLimits(ctx); err != nil {
		t.Fatal(err)
	}
	// The kid's limits move away (their login made an admin, whose
	// profile stays unlimited).
	e.exec(`UPDATE users SET is_admin = 1 WHERE id = ?`, e.kidID)
	if _, err := e.svc.CopyKidsLimits(ctx); err != nil {
		t.Fatal(err)
	}
	var kind string
	if err := e.st.R.QueryRow(`SELECT kind FROM profiles WHERE id = ?`, e.kidID).Scan(&kind); err != nil || kind != "grown_up" {
		t.Errorf("kind %q %v", kind, err)
	}
}

// householdSources is the stored narrowing of login uid's household, "" for
// every source.
func (e *env) householdSources(uid string) string {
	e.t.Helper()
	var v string
	if err := e.st.R.QueryRow(`SELECT COALESCE(h.sources, '') FROM households h JOIN household_logins hl ON hl.household_id = h.id
		WHERE hl.user_id = ?`, uid).Scan(&v); err != nil {
		e.t.Fatal(err)
	}
	return v
}

// TestCopySourceLimits: switching profiles on keeps each login's group
// source limits, as its household's, so no one sees more than before.
func TestCopySourceLimits(t *testing.T) {
	e := newKidsEnv(t)
	ctx := context.Background()
	other := e.playSource(e.root, "fakeplay", "kidslib")
	outside, _ := e.user("outside", false)
	e.group("one source", map[string]any{"sources": []string{other}}, outside)
	none, _ := e.user("none", false)
	e.group("no source", map[string]any{"sources": []string{}}, none)
	see := func(uid string, admin bool) map[string]bool {
		t.Helper()
		a, err := e.svc.accessFor(ctx, uid, admin)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for id := range a.sources {
			out[id] = true
		}
		return out
	}
	who := map[string]bool{outside: false, none: false, e.adultID: false, e.rootID: true}
	before := map[string]map[string]bool{}
	for uid, admin := range who {
		before[uid] = see(uid, admin)
	}
	if len(before[outside]) != 1 || len(before[none]) != 0 || len(before[e.adultID]) != 2 {
		t.Fatalf("before: %v", before)
	}
	e.svc.profiles = true
	if _, err := e.svc.CopyKidsLimits(ctx); err != nil {
		t.Fatal(err)
	}
	for uid, admin := range who {
		if after := see(uid, admin); !maps.Equal(before[uid], after) {
			t.Errorf("%s sees %v with profiles on, %v before", uid, after, before[uid])
		}
	}
	// Every source stays every source, one added later too.
	if v := e.householdSources(e.adultID); v != "" {
		t.Errorf("an unlimited login's household is narrowed: %s", v)
	}
	// From then on the household's own setting counts.
	e.exec(`UPDATE households SET sources = NULL WHERE id = ?`, outside)
	if _, err := e.svc.CopyKidsLimits(ctx); err != nil || e.householdSources(outside) != "" {
		t.Errorf("a later start narrowed it again: %v", err)
	}
}

// TestNewLoginKeepsPolicyLimits: a login an admin makes once profiles are
// on starts with the default policy's limits, not with none.
func TestNewLoginKeepsPolicyLimits(t *testing.T) {
	e := newKidsEnv(t)
	e.exec(`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, defaultPolicyKey,
		`{"sources":["`+e.src+`"],"kids":{"max_age":7,"allow_unrated":false,"live_categories":[]}}`)
	add := func(name string, admin bool) (id, kind string) {
		t.Helper()
		w := e.do("POST", "/api/v1/admin/users", e.root, map[string]any{"username": name, "password": "correct horse battery", "admin": admin})
		expect(t, w, http.StatusCreated, "")
		id = decode[AdminUser](t, w).ID
		if err := e.st.R.QueryRow(`SELECT kind FROM profiles WHERE id = ?`, id).Scan(&kind); err != nil {
			t.Fatal(err)
		}
		return id, kind
	}
	if _, kind := add("early", false); kind != "grown_up" {
		t.Errorf("profiles off: %s, want today's rows", kind)
	}
	e.svc.profiles = true
	if id, kind := add("late", false); kind != "kids" || e.householdSources(id) != `["`+e.src+`"]` {
		t.Errorf("profiles on: %s, sources %s", kind, e.householdSources(id))
	}
	if id, kind := add("boss", true); kind != "grown_up" || e.householdSources(id) != "" {
		t.Errorf("a new admin is limited: %s %s", kind, e.householdSources(id))
	}
}

// TestProfilesOffAgain: a server whose households changed while profiles
// were on doesn't start without them; an unchanged one does.
func TestProfilesOffAgain(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		change func(e *kidsEnv)
		want   error
	}{
		"unchanged": {func(*kidsEnv) {}, nil},
		"a kids profile added": {func(e *kidsEnv) {
			_, hh := e.profileOf(e.adultID)
			e.kidsProfile(hh, "Mia", auth.KidsLimits{MaxAge: 7})
		}, ErrProfilesInUse},
		"a login joined": {func(e *kidsEnv) {
			p, hh := e.profileOf(e.adultID)
			e.exec(`UPDATE household_logins SET household_id = ?, default_profile_id = ? WHERE user_id = ?`, hh, p, e.rootID)
		}, ErrProfilesInUse},
		"kids limits edited": {func(e *kidsEnv) {
			e.exec(`UPDATE profiles SET kids_limits = '{"max_age":0,"allow_unrated":false,"live_categories":[]}' WHERE id = ?`, e.kidID)
		}, ErrProfilesInUse},
		"a household narrowed": {func(e *kidsEnv) {
			e.exec(`UPDATE households SET sources = '[]' WHERE id = ?`, e.adultID)
		}, ErrProfilesInUse},
	} {
		t.Run(name, func(t *testing.T) {
			e := newKidsEnv(t)
			e.svc.profiles = true
			if _, err := e.svc.CopyKidsLimits(ctx); err != nil {
				t.Fatal(err)
			}
			tc.change(e)
			e.svc.profiles = false
			if _, err := e.svc.CopyKidsLimits(ctx); !errors.Is(err, tc.want) {
				t.Errorf("got %v, want %v", err, tc.want)
			}
		})
	}
}
