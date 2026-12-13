// Package storetest gives tests a fresh database: a SQLite file by
// default, or a Postgres database when REELTINEE_TEST_POSTGRES names a
// server, so the same tests run against both backends (server-ci runs
// them twice).
//
// REELTINEE_TEST_POSTGRES is a postgres:// URL with the right to create
// databases (the postgres database of a throwaway server, say). Each test
// gets a database cloned from a migrated template, dropped when it ends.
package storetest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/reeltinee/reeltinee/internal/store"
)

// Env names the Postgres server tests use instead of SQLite.
const Env = "REELTINEE_TEST_POSTGRES"

// Postgres reports whether tests run against Postgres.
func Postgres() bool { return os.Getenv(Env) != "" }

// Path returns a new database for t, for store.Open, already migrated
// and otherwise empty: a file in t.TempDir(), or a postgres:// URL.
func Path(t testing.TB) string {
	t.Helper()
	admin := os.Getenv(Env)
	if admin == "" {
		p := filepath.Join(t.TempDir(), "reeltinee.db")
		b, err := sqliteTemplate()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	u, err := newDatabase(t, admin)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

var (
	sqliteOnce sync.Once
	sqliteTpl  []byte
	sqliteErr  error
)

// sqliteTemplate is a migrated SQLite database, built once per test
// binary: running every migration for each test cost most of a second
// under -race.
func sqliteTemplate() ([]byte, error) {
	sqliteOnce.Do(func() {
		dir, err := os.MkdirTemp("", "reeltinee-tpl-")
		if err != nil {
			sqliteErr = err
			return
		}
		defer os.RemoveAll(dir)
		ctx := context.Background()
		st, err := store.Open(ctx, filepath.Join(dir, "migrate.db"))
		if err != nil {
			sqliteErr = fmt.Errorf("migrating the test template: %w", err)
			return
		}
		// VACUUM INTO writes one self-contained file, with no WAL beside it.
		out := filepath.Join(dir, "template.db")
		_, err = st.W.ExecContext(ctx, `VACUUM INTO ?`, out)
		st.Close()
		if err != nil {
			sqliteErr = err
			return
		}
		sqliteTpl, sqliteErr = os.ReadFile(out)
	})
	return sqliteTpl, sqliteErr
}

// Open opens a new, empty database for t, closed when it ends.
func Open(t testing.TB) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

var (
	poolOnce sync.Once
	pool     *pgxpool.Pool
	poolErr  error

	tplMu   sync.Mutex
	tplName string
)

func withDB(admin, name string) (string, error) {
	u, err := url.Parse(admin)
	if err != nil {
		return "", err
	}
	u.Path = "/" + name
	return u.String(), nil
}

// templateName is unique to this binary's Postgres migrations.
func templateName() (string, error) {
	h := sha256.New()
	err := fs.WalkDir(store.Migrations, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(store.Migrations, p)
		h.Write([]byte(p))
		h.Write(b)
		return err
	})
	if err != nil {
		return "", err
	}
	return "reeltinee_tpl_" + hex.EncodeToString(h.Sum(nil))[:12], nil
}

// template makes (once per server, whatever the process) a migrated
// database to clone.
func template(ctx context.Context, admin string) (string, error) {
	tplMu.Lock()
	defer tplMu.Unlock()
	if tplName != "" {
		return tplName, nil
	}
	name, err := templateName()
	if err != nil {
		return "", err
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Release()
	// Test binaries run in parallel: one builds, the others wait.
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(74657374)`); err != nil {
		return "", err
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(74657374)`)
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_database WHERE datname = $1`, name).Scan(&n); err != nil {
		return "", err
	}
	if n == 0 {
		building := name + "_new"
		if _, err := conn.Exec(ctx, `DROP DATABASE IF EXISTS `+building+` WITH (FORCE)`); err != nil {
			return "", err
		}
		if _, err := conn.Exec(ctx, `CREATE DATABASE `+building+` TEMPLATE template0 ENCODING 'UTF8'`); err != nil {
			return "", err
		}
		u, err := withDB(admin, building)
		if err != nil {
			return "", err
		}
		st, err := store.Open(ctx, u)
		if err != nil {
			return "", fmt.Errorf("migrating the test template: %w", err)
		}
		st.Close()
		if _, err := conn.Exec(ctx, `ALTER DATABASE `+building+` RENAME TO `+name); err != nil {
			return "", err
		}
	}
	tplName = name
	return name, nil
}

func newDatabase(t testing.TB, admin string) (string, error) {
	ctx := context.Background()
	poolOnce.Do(func() { pool, poolErr = pgxpool.New(ctx, admin) })
	if poolErr != nil {
		return "", poolErr
	}
	tpl, err := template(ctx, admin)
	if err != nil {
		return "", err
	}
	b := make([]byte, 6)
	rand.Read(b)
	name := "reeltinee_t_" + hex.EncodeToString(b)
	if _, err := pool.Exec(ctx, `CREATE DATABASE `+name+` TEMPLATE `+tpl); err != nil {
		return "", err
	}
	t.Cleanup(func() {
		pool.Exec(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
	})
	return withDB(admin, name)
}

// ErrorLogs, when t fails, logs the level=ERROR lines of a text slog
// handler's output: a handler's 500 says only "internal error".
func ErrorLogs(t testing.TB, logs fmt.Stringer) {
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		for _, line := range strings.Split(logs.String(), "\n") {
			if strings.Contains(line, "level=ERROR") {
				t.Log(line)
			}
		}
	})
}
