package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewerAdditiveMigrationStarts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.W.Exec(`INSERT INTO schema_migrations (version, name, additive) VALUES (9000, 'future', 1)`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(context.Background(), path)
	if err != nil {
		t.Fatalf("open with newer additive row: %v", err)
	}
	defer s.Close()
	if len(s.NewerAdditive) != 1 || s.NewerAdditive[0] != 9000 {
		t.Fatalf("NewerAdditive = %v", s.NewerAdditive)
	}
}

func TestNewerNonAdditiveMigrationRefuses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.W.Exec(`INSERT INTO schema_migrations (version, name, additive) VALUES (9000, 'a', 1), (9001, 'b', 0)`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	_, err = Open(context.Background(), path)
	if err == nil || !strings.Contains(err.Error(), "newer than this server") {
		t.Fatalf("err = %v", err)
	}
}

func TestOldDatabaseGetsAdditiveColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.db")
	openAt(t, path, 18).Close()
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var n, add int
	if err := s.R.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('schema_migrations') WHERE name = 'additive'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("additive column: n=%d err=%v", n, err)
	}
	// 17 ran without the column; the new migration backfills it.
	if err := s.R.QueryRow(`SELECT additive FROM schema_migrations WHERE version = 17`).Scan(&add); err != nil || add != 1 {
		t.Fatalf("0017 additive = %d, err=%v", add, err)
	}
	if err := s.R.QueryRow(`SELECT additive FROM schema_migrations WHERE version = 18`).Scan(&add); err != nil || add != 1 {
		t.Fatalf("0018 additive = %d, err=%v", add, err)
	}
}

func TestFreshDatabaseRecords0017Additive(t *testing.T) {
	s, _ := open(t)
	var add int
	if err := s.R.QueryRow(`SELECT additive FROM schema_migrations WHERE version = 17`).Scan(&add); err != nil || add != 1 {
		t.Fatalf("0017 additive = %d, err=%v", add, err)
	}
	var other int
	if err := s.R.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE additive = 1 AND version NOT IN (17, 18) AND version <= 18`).Scan(&other); err != nil || other != 0 {
		t.Fatalf("other additive rows = %d, err=%v", other, err)
	}
}
