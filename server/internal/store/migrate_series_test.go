package store

import (
	"context"
	"database/sql"
	"net/url"
	"path/filepath"
	"testing"
)

// openAt makes a database at path with the migrations before version
// applied, as an older server left it.
func openAt(t *testing.T, path string, version int) *sql.DB {
	t.Helper()
	all, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	q := url.Values{"_pragma": {"foreign_keys(ON)"}}
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL,
		applied_at INTEGER NOT NULL DEFAULT (unixepoch())) STRICT`); err != nil {
		t.Fatal(err)
	}
	for _, m := range all {
		if m.version >= version {
			break
		}
		if _, err := db.Exec(m.sql); err != nil {
			t.Fatalf("%s: %v", m.name, err)
		}
		if _, err := db.Exec(`INSERT INTO schema_migrations (version, name) VALUES (?, ?)`, m.version, m.name); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

// Migration 0015 keys series rules by channel: rules kept, with
// their recordings; two rules on one channel and title (the second made
// after a renumber hid the first) become the oldest, which takes the
// other's recordings; and the channel, not the guide ID, is unique.
func TestMigrationSeriesByChannel(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "reeltinee.db")
	db := openAt(t, path, 15)
	for _, q := range []string{
		`INSERT INTO sources (id, kind, name, config) VALUES ('s', 'xtream', 'D', '{}')`,
		`INSERT INTO users (id, username) VALUES ('u', 'ana')`,
		`INSERT INTO recording_series (id, source_id, channel_item, epg_id, title, user_id, keep_last, created_at, moved_at)
			VALUES ('old', 's', 'live:7', '1', 'Evening', 'u', 3, 100, 150)`,
		`INSERT INTO recording_series (id, source_id, channel_item, epg_id, title, user_id, created_at)
			VALUES ('again', 's', 'live:7', '5', 'Evening', 'u', 200)`,
		`INSERT INTO recording_series (id, source_id, channel_item, epg_id, title, created_at)
			VALUES ('other', 's', 'live:9', '3', 'Bulletin', 300)`,
		`INSERT INTO recordings (id, source_id, upstream_id, channel_item, series_id, programme_start, programme_stop,
			start, stop, state, created_at) VALUES
			('r1', 's', 'n-1', 'live:7', 'old', 1, 2, 1, 2, 'completed', 1),
			('r2', 's', 'n-2', 'live:7', 'again', 3, 4, 3, 4, 'scheduled', 1),
			('r3', 's', 'n-3', 'live:9', 'other', 5, 6, 5, 6, 'scheduled', 1),
			('r4', 's', 'n-4', 'live:9', NULL, 7, 8, 7, 8, 'completed', 1)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if len(s.Applied) == 0 || s.Applied[0] != "0015_series_by_channel.sql" {
		t.Fatalf("applied %v", s.Applied)
	}
	type rule struct {
		id, epg      string
		keep         int
		moved, owner sql.NullString
	}
	rows, err := s.R.QueryContext(ctx, `SELECT id, epg_id, keep_last, moved_at, user_id FROM recording_series ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var got []rule
	for rows.Next() {
		var r rule
		if err := rows.Scan(&r.id, &r.epg, &r.keep, &r.moved, &r.owner); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	rows.Close()
	if len(got) != 2 || got[0].id != "old" || got[0].epg != "1" || got[0].keep != 3 || got[0].moved.String != "150" ||
		got[0].owner.String != "u" || got[1].id != "other" {
		t.Fatalf("rules %+v", got)
	}
	for rec, want := range map[string]string{"r1": "old", "r2": "old", "r3": "other", "r4": ""} {
		var sid sql.NullString
		if err := s.R.QueryRowContext(ctx, `SELECT series_id FROM recordings WHERE id = ?`, rec).Scan(&sid); err != nil {
			t.Fatal(err)
		}
		if sid.String != want {
			t.Errorf("%s's series %q, want %q", rec, sid.String, want)
		}
	}
	// The channel is unique, the guide ID no longer.
	if _, err := s.W.ExecContext(ctx, `INSERT INTO recording_series (id, source_id, channel_item, epg_id, title, created_at)
		VALUES ('dup', 's', 'live:7', '9', 'Evening', 400)`); err == nil {
		t.Error("a second rule on the channel and title was accepted")
	}
	if _, err := s.W.ExecContext(ctx, `INSERT INTO recording_series (id, source_id, channel_item, epg_id, title, created_at)
		VALUES ('new', 's', 'live:11', '1', 'Evening', 400)`); err != nil {
		t.Errorf("another channel now on the old guide ID: %v", err)
	}
	// Recordings still point at recording_series: deleting a rule unlinks.
	if _, err := s.W.ExecContext(ctx, `DELETE FROM recording_series WHERE id = 'other'`); err != nil {
		t.Fatal(err)
	}
	var sid sql.NullString
	if err := s.R.QueryRowContext(ctx, `SELECT series_id FROM recordings WHERE id = 'r3'`).Scan(&sid); err != nil || sid.Valid {
		t.Errorf("r3 after its rule went: %v %v", sid, err)
	}
	var fk int
	if err := s.R.QueryRowContext(ctx, `SELECT count(*) FROM pragma_foreign_key_check`).Scan(&fk); err != nil || fk != 0 {
		t.Errorf("foreign key check: %d %v", fk, err)
	}
}
