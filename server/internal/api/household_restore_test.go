//go:build unix

package api

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

func TestHouseholdMergeSQLiteRestore(t *testing.T) {
	if storetest.Postgres() {
		t.Skip("SQLite snapshot")
	}
	e := newMergeEnv(t)
	e.on()
	e.pin(e.adultID)
	e.exec(`INSERT INTO settings (key, value) VALUES ('dvr', '{"visibility":"per_recording"}') ON CONFLICT (key) DO UPDATE SET value = excluded.value`)
	e.recording("film", e.partnerID, false, "recorded")
	path := filepath.Join(t.TempDir(), "before.sqlite")
	e.exec("VACUUM INTO ?", path)
	plan := e.preview(e.family())
	if len(plan.Recordings.Items) != 1 || !plan.Recordings.Items[0].NewlyVisible || !plan.Recordings.Items[0].Private {
		t.Fatal("preview must identify the private recording that will become visible")
	}
	expect(t, e.merge(e.family(), plan.Digest), 200, "")
	restored, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	var check, owner string
	if err := restored.R.QueryRow("PRAGMA integrity_check").Scan(&check); err != nil || check != "ok" {
		t.Fatal(check, err)
	}
	if err := restored.R.QueryRow(`SELECT household_id FROM recordings WHERE id='film'`).Scan(&owner); err != nil || owner != e.partnerID {
		t.Fatal("missing recording", err)
	}
	for _, uid := range []string{e.adultID, e.partnerID, e.kidID} {
		var hh, pid string
		if err := restored.R.QueryRow("SELECT household_id, default_profile_id FROM household_logins WHERE user_id=?", uid).Scan(&hh, &pid); err != nil || hh != uid || pid != uid {
			t.Fatal("missing login or profile", err)
		}
	}
}

func TestHouseholdMergeInvitations(t *testing.T) {
	e := newMergeEnv(t)
	e.on()
	e.pin(e.adultID)
	for _, uid := range []string{e.adultID, e.partnerID, e.rootID} {
		e.exec(`INSERT INTO household_invitations (id, household_id, issued_by, token_hash, expires_at) VALUES (?, ?, ?, ?, 9999999999)`, uid, uid, e.rootID, []byte(uid))
	}
	plan := e.preview(e.family())
	if plan.Ends.Invitations != 2 {
		t.Fatalf("got %d outstanding invitations, want 2", plan.Ends.Invitations)
	}
	expect(t, e.merge(e.family(), "stale"), 409, "preview_changed")
	if e.count("SELECT count(*) FROM household_invitations") != 3 {
		t.Fatal("preview or rejected merge consumed a link")
	}
	expect(t, e.merge(e.family(), plan.Digest), 200, "")
	if e.count("SELECT count(*) FROM household_invitations") != 1 || e.count("SELECT count(*) FROM household_invitations WHERE household_id=?", e.rootID) != 1 {
		t.Fatal("only the unrelated household should keep its link")
	}
}
