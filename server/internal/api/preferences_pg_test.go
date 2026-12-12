package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

// Two servers sharing a Postgres database each change a different
// preference of the same person at once: neither change is lost.
func TestPreferencesOverlappingChangesAcrossServers(t *testing.T) {
	if !storetest.Postgres() {
		t.Skip("needs " + storetest.Env)
	}
	ctx := context.Background()
	target := storetest.Path(t)
	var ss []*Service
	for range 2 {
		st, err := store.Open(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		ss = append(ss, &Service{st: st, log: slog.New(slog.DiscardHandler)})
	}
	a, b := ss[0], ss[1]
	if _, err := a.st.W.ExecContext(ctx, `INSERT INTO users (id, username, is_admin) VALUES ('u1', 'ann', 0)`); err != nil {
		t.Fatal(err)
	}
	if err := store.AddLoginHousehold(ctx, a.st.W, "u1", "ann"); err != nil {
		t.Fatal(err)
	}

	// a is part way through a change (its first, so no row yet) when b's starts.
	tx, err := a.st.W.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := a.lockPreferences(ctx, tx, "u1"); err != nil {
		t.Fatal(err)
	}
	p, err := a.preferences(ctx, tx, "u1")
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := b.changePreferences(ctx, "u1", map[string]json.RawMessage{"start_page": json.RawMessage(`"guide"`)})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("b's change finished while a held the row: %v", err)
	case <-time.After(300 * time.Millisecond):
	}

	if err := p.set("clock", json.RawMessage(`"24"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_preferences (profile_id, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (profile_id) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		"u1", p.changed(), time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("b's change never finished")
	}

	got, err := a.preferences(ctx, a.st.R, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Clock != "24" || got.StartPage != "guide" {
		t.Errorf("clock %q, start page %q; want both changes kept (24, guide)", got.Clock, got.StartPage)
	}
}
