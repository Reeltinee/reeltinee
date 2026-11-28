package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "reeltinee.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func TestMigratesAndReopens(t *testing.T) {
	ctx := context.Background()
	s, path := open(t)
	all, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.Version(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := all[len(all)-1].version; v != want {
		t.Fatalf("version %d, want %d", v, want)
	}
	if len(s.Applied) != len(all) || s.Applied[0] != all[0].name {
		t.Errorf("applied %v, want all %d migrations", s.Applied, len(all))
	}
	if _, err := s.W.ExecContext(ctx, `INSERT INTO users (id, username) VALUES ('u1', 'ana')`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s2, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if len(s2.Applied) != 0 {
		t.Errorf("reopening applied %v", s2.Applied)
	}
	var name string
	if err := s2.R.QueryRowContext(ctx, `SELECT username FROM users WHERE id = 'u1'`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "ana" {
		t.Errorf("username %q", name)
	}
}

func TestPragmas(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	var mode string
	if err := s.R.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode %q", mode)
	}
	var fk int
	if err := s.W.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
		t.Fatal(err)
	}
	if fk != 1 {
		t.Error("foreign keys off")
	}
}

func TestReadPoolIsReadOnly(t *testing.T) {
	s, _ := open(t)
	if _, err := s.R.Exec(`INSERT INTO settings (key, value) VALUES ('a', '1')`); err == nil {
		t.Error("write through the read pool succeeded")
	}
}

func TestForeignKeysCascade(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	for _, q := range []string{
		`INSERT INTO users (id, username) VALUES ('u1', 'a')`,
		`INSERT INTO groups (id, name) VALUES ('g1', 'family')`,
		`INSERT INTO group_members (group_id, user_id) VALUES ('g1', 'u1')`,
		`DELETE FROM users WHERE id = 'u1'`,
	} {
		if _, err := s.W.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	var n int
	s.R.QueryRowContext(ctx, `SELECT count(*) FROM group_members`).Scan(&n)
	if n != 0 {
		t.Errorf("%d memberships left after the user was deleted", n)
	}
	if _, err := s.W.ExecContext(ctx, `INSERT INTO group_members VALUES ('nope', 'nope')`); err == nil {
		t.Error("membership of a missing group accepted")
	}
}

func TestTxRollsBack(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO settings (key, value) VALUES ('a', '1')`); err != nil {
			return err
		}
		return errBoom
	})
	if err != errBoom {
		t.Fatalf("err %v", err)
	}
	var n int
	s.R.QueryRowContext(ctx, `SELECT count(*) FROM settings`).Scan(&n)
	if n != 0 {
		t.Error("rolled-back insert is visible")
	}
}

var errBoom = errors.New("boom")
