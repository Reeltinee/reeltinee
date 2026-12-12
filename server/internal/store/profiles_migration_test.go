package store

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// emptyPostgres makes a new, empty database on the REELTINEE_TEST_POSTGRES
// server (storetest's come migrated) and returns its URL.
func emptyPostgres(t *testing.T) string {
	t.Helper()
	admin := os.Getenv("REELTINEE_TEST_POSTGRES")
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	name := "reeltinee_m27_" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "_"))
	conn.Exec(ctx, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
	if _, err := conn.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), admin)
		if err == nil {
			c.Exec(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
			c.Close(context.Background())
		}
	})
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

// TestMigrationProfiles: migration 27 makes every user its own household
// with one profile of the same id, moves the per-person tables to it with
// every row and key, carries PINs over, gives recordings their household,
// leaves orphans behind, and removing the user later removes it all.
func TestMigrationProfiles(t *testing.T) {
	for _, pg := range []bool{false, true} {
		name := "sqlite"
		if pg {
			name = "postgres"
		}
		t.Run(name, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "reeltinee.db")
			if pg {
				if os.Getenv("REELTINEE_TEST_POSTGRES") == "" {
					t.Skip("REELTINEE_TEST_POSTGRES is not set")
				}
				target = emptyPostgres(t)
			}
			testMigrationProfiles(t, target, pg)
		})
	}
}

func testMigrationProfiles(t *testing.T, target string, pg bool) {
	ctx := context.Background()
	old, err := Open(context.WithValue(ctx, upToKey{}, 26), target)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(st *Store, q string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, q := range []string{
		`INSERT INTO sources (id, kind, name, config) VALUES ('s', 'xtream', 'D', '{}')`,
		`INSERT INTO users (id, username, display_name, created_at) VALUES ('u1', 'ana', 'Ana R.', 100)`,
		`INSERT INTO users (id, username, disabled, created_at) VALUES ('u2', 'bo', 1, 200)`,
		`INSERT INTO users (id, username) VALUES ('u3', 'cy')`,
		`INSERT INTO user_pins (user_id, hash, updated_at) VALUES ('u1', '$argon2id$pin', 150)`,
		`INSERT INTO watch_state (user_id, source_id, item_id, position_ms, duration_ms, played, updated_at) VALUES
			('u1', 's', 'm1', 5, 10, 0, 1), ('u1', 's', 'm2', 0, 0, 1, 2), ('u2', 's', 'm1', 3, 10, 0, 3)`,
		`INSERT INTO favorites (user_id, source_id, item_id, created_at) VALUES ('u1', 's', 'm1', 1), ('u2', 's', 'm2', 2)`,
		`INSERT INTO live_views (user_id, source_id, item_id, count, last_at) VALUES ('u1', 's', 'c1', 4, 1)`,
		`INSERT INTO user_preferences (user_id, value, updated_at) VALUES ('u1', '{"clock":"24"}', 1), ('u2', '{}', 2)`,
		`INSERT INTO downloads (id, user_id, item_ref, source_id, kind, height, state, created_at, updated_at, expires_at)
			VALUES ('d1', 'u1', 'r1', 's', 'movie', 720, 'ready', 1, 1, 9)`,
		`INSERT INTO notifications (id, user_id, kind, dedup, title, created_at) VALUES ('n1', 'u1', 'recording', 'k1', 'T', 1)`,
		`INSERT INTO keep_requests (user_id, kind, tmdb, requested_at) VALUES ('u2', 'movie', 7, 1)`,
		`INSERT INTO notify_follows (user_id, series_ref, newest_at, checked_at) VALUES ('u1', 'ser', 1, 1)`,
		`INSERT INTO recording_series (id, source_id, channel_item, epg_id, title, user_id, created_at) VALUES
			('rs1', 's', 'live:1', 'e', 'News', 'u1', 1), ('rs2', 's', 'live:2', 'e', 'Other', NULL, 1)`,
		`INSERT INTO recordings (id, source_id, upstream_id, channel_item, user_id, series_id, programme_start, programme_stop,
			start, stop, state, created_at) VALUES ('r1', 's', 'up1', 'live:1', 'u1', 'rs1', 1, 2, 1, 2, 'finished', 1),
			('r2', 's', 'up2', 'live:2', NULL, NULL, 1, 2, 1, 2, 'finished', 1)`,
		`INSERT INTO sessions (id, user_id, method, created_at, last_seen_at, expires_at, last_auth_at)
			VALUES ('sess', 'u1', 'password', 1, 1, 9999999999, 1)`,
	} {
		exec(old, q)
	}
	// An orphan a database without foreign keys could hold.
	if !pg {
		exec(old, `PRAGMA foreign_keys = OFF`)
		exec(old, `INSERT INTO favorites (user_id, source_id, item_id, created_at) VALUES ('ghost', 's', 'm9', 1)`)
		exec(old, `PRAGMA foreign_keys = ON`)
	}
	old.Close()

	st, err := Open(ctx, target)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer st.Close()
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := st.R.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	for q, want := range map[string]int{
		`SELECT count(*) FROM households`:                                                                                           3,
		`SELECT count(*) FROM profiles WHERE household_id = id AND kind = 'grown_up'`:                                               3,
		`SELECT count(*) FROM household_logins WHERE user_id = household_id AND default_profile_id = user_id`:                       3,
		`SELECT count(*) FROM watch_state WHERE profile_id = 'u1'`:                                                                  2,
		`SELECT count(*) FROM watch_state WHERE profile_id = 'u2' AND position_ms = 3`:                                              1,
		`SELECT count(*) FROM favorites`:                                                                                            2,
		`SELECT count(*) FROM live_views WHERE profile_id = 'u1' AND count = 4`:                                                     1,
		`SELECT count(*) FROM user_preferences WHERE profile_id = 'u1' AND value = '{"clock":"24"}'`:                                1,
		`SELECT count(*) FROM downloads WHERE profile_id = 'u1' AND user_id = 'u1'`:                                                 1,
		`SELECT count(*) FROM notifications WHERE profile_id = 'u1'`:                                                                1,
		`SELECT count(*) FROM keep_requests WHERE profile_id = 'u2' AND user_id = 'u2'`:                                             1,
		`SELECT count(*) FROM notify_follows WHERE profile_id = 'u1'`:                                                               1,
		`SELECT count(*) FROM recordings WHERE id = 'r1' AND household_id = 'u1' AND profile_id = 'u1' AND user_id = 'u1'`:          1,
		`SELECT count(*) FROM recordings WHERE id = 'r2' AND household_id IS NULL AND profile_id IS NULL`:                           1,
		`SELECT count(*) FROM recording_series WHERE household_id = 'u1' AND profile_id = 'u1'`:                                     1,
		`SELECT count(*) FROM sessions WHERE active_profile_id IS NULL`:                                                             1,
		`SELECT count(*) FROM profiles WHERE id = 'u1' AND name = 'Ana R.' AND pin_hash = '$argon2id$pin' AND pin_updated_at = 150`: 1,
		`SELECT count(*) FROM profiles WHERE id = 'u3' AND name = 'cy' AND pin_hash IS NULL`:                                        1,
		`SELECT count(*) FROM households WHERE id = 'u2' AND created_at = 200`:                                                      1,
	} {
		if n := count(q); n != want {
			t.Errorf("%s = %d, want %d", q, n, want)
		}
	}
	var gone int
	if pg {
		gone = count(`SELECT count(*) FROM information_schema.tables WHERE table_name = 'user_pins'`)
	} else {
		gone = count(`SELECT count(*) FROM sqlite_schema WHERE name = 'user_pins'`)
		if n := count(`SELECT count(*) FROM pragma_foreign_key_check`); n != 0 {
			t.Errorf("%d foreign key violations after the upgrade", n)
		}
	}
	if gone != 0 {
		t.Error("user_pins is still there")
	}

	// A per-person row needs a profile, not a user.
	if _, err := st.W.ExecContext(ctx, `INSERT INTO favorites (profile_id, source_id, item_id, created_at) VALUES ('nobody', 's', 'm1', 1)`); err == nil {
		t.Error("a favorite for no profile was stored")
	}
	// A new login's household, and its removal with the login.
	if err := st.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, username) VALUES ('u4', 'di')`); err != nil {
			return err
		}
		return AddLoginHousehold(ctx, tx, "u4", "di")
	}); err != nil {
		t.Fatal(err)
	}
	exec(st, `DELETE FROM users WHERE id = 'u1'`)
	for q, want := range map[string]int{
		`SELECT count(*) FROM households WHERE id IN ('u1', 'u2', 'u3', 'u4')`:  3,
		`SELECT count(*) FROM profiles WHERE id = 'u1'`:                         0,
		`SELECT count(*) FROM watch_state`:                                      1,
		`SELECT count(*) FROM downloads`:                                        0,
		`SELECT count(*) FROM recordings WHERE household_id IS NULL`:            2,
		`SELECT count(*) FROM profiles WHERE id = 'u4' AND household_id = 'u4'`: 1,
	} {
		if n := count(q); n != want {
			t.Errorf("after removing u1: %s = %d, want %d", q, n, want)
		}
	}
}

// TestMigrationProfilesTwoReplicas: two servers starting at once on a
// Postgres database an older release left both come up, the upgrade runs
// once, and an older server then refuses the database instead of running
// on it (the short-restart cutover; server/docs/profiles.md).
func TestMigrationProfilesTwoReplicas(t *testing.T) {
	if os.Getenv("REELTINEE_TEST_POSTGRES") == "" {
		t.Skip("REELTINEE_TEST_POSTGRES is not set")
	}
	ctx := context.Background()
	target := emptyPostgres(t)
	old, err := Open(context.WithValue(ctx, upToKey{}, 26), target)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO sources (id, kind, name, config) VALUES ('s', 'xtream', 'D', '{}')`,
		`INSERT INTO users (id, username) VALUES ('u1', 'ana'), ('u2', 'bo')`,
		`INSERT INTO watch_state (user_id, source_id, item_id, position_ms, duration_ms, played, updated_at) VALUES
			('u1', 's', 'm1', 5, 10, 0, 1), ('u2', 's', 'm1', 3, 10, 0, 3)`,
	} {
		if _, err := old.W.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	old.Close()

	type opened struct {
		st  *Store
		err error
	}
	results := make(chan opened, 2)
	for range 2 {
		go func() {
			st, err := Open(ctx, target)
			results <- opened{st, err}
		}()
	}
	applied := 0
	for range 2 {
		r := <-results
		if r.err != nil {
			t.Fatalf("a replica failed to start: %v", r.err)
		}
		defer r.st.Close()
		for _, name := range r.st.Applied {
			if strings.HasPrefix(name, "0027") {
				applied++
			}
		}
	}
	if applied != 1 {
		t.Errorf("migration 27 ran %d times", applied)
	}
	st, err := Open(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var n int
	if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM watch_state w JOIN profiles p ON p.id = w.profile_id`).Scan(&n); err != nil || n != 2 {
		t.Errorf("watch state after the upgrade: %d, %v", n, err)
	}
	if _, err := Open(context.WithValue(ctx, upToKey{}, 26), target); err == nil || !strings.Contains(err.Error(), "newer than this server") {
		t.Errorf("an older server opened the upgraded database: %v", err)
	}
}

// TestMigrationProfilesRefusedByOlderServer: on SQLite too, a server from
// before households refuses the upgraded file.
func TestMigrationProfilesRefusedByOlderServer(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "reeltinee.db")
	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if _, err := Open(context.WithValue(ctx, upToKey{}, 26), path); err == nil || !strings.Contains(err.Error(), "newer than this server") {
		t.Errorf("an older server opened the upgraded database: %v", err)
	}
}
