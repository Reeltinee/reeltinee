// Package store is Reeltinee's database: SQLite by default, or Postgres.
//
// One database holds accounts, sessions, sources, the catalog index and
// watch state. SQLite (one file, the default) runs in WAL mode with one
// writer at a time; readers never wait for it. Postgres (Open given a
// postgres:// URL) is for running more than one server. The queries are
// written once, in the SQL both share; pgrewrite.go translates the rest.
// Each backend's schema is a sequence of numbered migrations embedded in
// the binary (migrations/sqlite, migrations/postgres), applied in order at
// startup; both reach the same version.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

//go:embed migrations/sqlite/*.sql migrations/postgres/*.sql
var migrations embed.FS

// Migrations is both backends' migrations (migrations/sqlite/*.sql,
// migrations/postgres/*.sql), for tests and tools.
var Migrations fs.FS = migrations

// Store is the database, with separate pools for reading and writing.
type Store struct {
	// R reads; any number at once.
	R *sql.DB
	// W writes; a single connection, so writers queue here rather than in
	// SQLite's busy handler.
	W *sql.DB
	// Applied names the migrations Open applied, oldest first; empty when
	// the database was already current.
	Applied []string
	// NewerAdditive lists the migration versions the database holds beyond
	// the newest this server knows, when every one is marked additive
	// (`-- reeltinee: additive`). The server starts anyway; callers log it.
	NewerAdditive []int
	// Postgres is set when the database is Postgres rather than SQLite.
	Postgres bool
	// C coordinates with the other servers sharing a Postgres database
	// (shared play counts, rate limits, wakes): a small pool of its own, so
	// a long write never holds it up. Nil on SQLite.
	C *sql.DB

	// pgConfig is the Postgres connection's, for the lease (cluster.go).
	pgConfig *pgx.ConnConfig
}

// IsURL reports whether target names a Postgres database rather than a
// SQLite file.
func IsURL(target string) bool {
	return strings.HasPrefix(target, "postgres://") || strings.HasPrefix(target, "postgresql://")
}

// Open opens the database and applies any migrations it hasn't seen.
// target is a postgres:// URL, or else the path of a SQLite file, created
// if needed.
func Open(ctx context.Context, target string) (*Store, error) {
	if IsURL(target) {
		return openPostgres(ctx, target)
	}
	return openSQLite(ctx, target)
}

func openSQLite(ctx context.Context, path string) (*Store, error) {
	pragmas := url.Values{}
	for _, p := range []string{
		"journal_mode(WAL)",
		"synchronous(NORMAL)",
		"foreign_keys(ON)",
		"busy_timeout(5000)",
	} {
		pragmas.Add("_pragma", p)
	}
	dsn := "file:" + path + "?" + pragmas.Encode()
	w, err := sql.Open("sqlite", dsn+"&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	r, err := sql.Open("sqlite", dsn+"&mode=ro")
	if err != nil {
		w.Close()
		return nil, err
	}
	s := &Store{R: r, W: w}
	if err := s.migrate(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the pools.
func (s *Store) Close() error {
	err := errors.Join(s.R.Close(), s.W.Close())
	if s.C != nil {
		err = errors.Join(err, s.C.Close())
	}
	return err
}

// Tx runs fn in a write transaction, committing if it returns nil.
func (s *Store) Tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.W.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// upToKey, in a context given to Open, stops the migrations after that
// version: tests build the database an older server left.
type upToKey struct{}

func upTo(ctx context.Context, all []migration) []migration {
	v, _ := ctx.Value(upToKey{}).(int)
	if v == 0 {
		return all
	}
	var out []migration
	for _, m := range all {
		if m.version <= v {
			out = append(out, m)
		}
	}
	return out
}

type migration struct {
	version int
	name    string
	sql     string
	// additive is set by a `-- reeltinee: additive` header line: the
	// migration only adds things an older server ignores.
	additive bool
}

func loadMigrations() ([]migration, error) { return loadMigrationsFor(false) }

// loadMigrationsFor reads one backend's migrations, oldest first.
func loadMigrationsFor(postgres bool) ([]migration, error) {
	dir := "migrations/sqlite"
	if postgres {
		dir = "migrations/postgres"
	}
	entries, err := fs.ReadDir(migrations, dir)
	if err != nil {
		return nil, err
	}
	var out []migration
	seen := map[int]string{}
	for _, e := range entries {
		name := e.Name()
		num, _, ok := strings.Cut(name, "_")
		v, err := strconv.Atoi(num)
		if !ok || err != nil || v <= 0 {
			return nil, fmt.Errorf("migration %s: name must be NNNN_description.sql", name)
		}
		if prev, dup := seen[v]; dup {
			return nil, fmt.Errorf("migrations %s and %s share version %d", prev, name, v)
		}
		seen[v] = name
		body, err := migrations.ReadFile(dir + "/" + name)
		if err != nil {
			return nil, err
		}
		out = append(out, migration{v, name, string(body), isAdditive(string(body))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

// isAdditive reports whether a migration's leading comment block carries the
// header line `-- reeltinee: additive`.
func isAdditive(body string) bool {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "--") {
			return false
		}
		if strings.TrimSpace(strings.TrimPrefix(line, "--")) == "reeltinee: additive" {
			return true
		}
	}
	return false
}

// Version is the highest migration applied.
func (s *Store) Version(ctx context.Context) (int, error) {
	var v int
	err := s.R.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	return v, err
}

func (s *Store) migrate(ctx context.Context) error {
	if s.Postgres {
		return s.migratePostgres(ctx)
	}
	all, err := loadMigrations()
	all = upTo(ctx, all)
	if err != nil {
		return err
	}
	if _, err := s.W.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    INTEGER PRIMARY KEY,
		name       TEXT NOT NULL,
		applied_at INTEGER NOT NULL DEFAULT (unixepoch())
	) STRICT`); err != nil {
		return err
	}
	// Databases from before migration 18 have no additive column.
	var hasAdditive int
	if err := s.W.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('schema_migrations') WHERE name = 'additive'`).Scan(&hasAdditive); err != nil {
		return err
	}
	query := `SELECT version, 0 FROM schema_migrations`
	if hasAdditive > 0 {
		query = `SELECT version, additive FROM schema_migrations`
	}
	applied := map[int]bool{}
	additive := map[int]bool{}
	rows, err := s.W.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	for rows.Next() {
		var v, add int
		if err := rows.Scan(&v, &add); err != nil {
			rows.Close()
			return err
		}
		applied[v] = true
		additive[v] = add == 1
	}
	rows.Close()
	if err := s.checkNewer(all, applied, additive); err != nil {
		return err
	}
	for _, m := range all {
		if applied[m.version] {
			continue
		}
		err := s.Tx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, m.sql); err != nil {
				return err
			}
			// The column arrives with migration 18, so look after running it.
			var has int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('schema_migrations') WHERE name = 'additive'`).Scan(&has); err != nil {
				return err
			}
			if has == 0 {
				_, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, name) VALUES (?, ?)`, m.version, m.name)
				return err
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, name, additive) VALUES (?, ?, ?)`, m.version, m.name, m.additive)
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %s: %w", m.name, err)
		}
		s.Applied = append(s.Applied, m.name)
	}
	return nil
}

// checkNewer sets NewerAdditive to the applied versions past the newest
// this server knows, or fails if any of them isn't additive.
func (s *Store) checkNewer(all []migration, applied, additive map[int]bool) error {
	latest := all[len(all)-1].version
	for v := range applied {
		if v > latest {
			s.NewerAdditive = append(s.NewerAdditive, v)
		}
	}
	sort.Ints(s.NewerAdditive)
	for _, v := range s.NewerAdditive {
		if !additive[v] {
			s.NewerAdditive = nil
			return fmt.Errorf("database is at migration %d, newer than this server (%d); run a newer Reeltinee", v, latest)
		}
	}
	return nil
}
