package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// migrateLockKey is the advisory lock servers hold while migrating a
// Postgres database, so two starting at once apply each migration once.
const migrateLockKey = 0x5265656c74696e65 // "Reeltine"

// openPostgres opens the Postgres database at url (postgres://…).
//
// Like SQLite's, the write pool has one connection, so writes in one server
// queue as they do with SQLite; the read pool's transactions are read-only.
// A server opens at most 22 connections: 1 writing, 16 reading, 4
// coordinating and the lease (cluster.go).
func openPostgres(ctx context.Context, url string) (*Store, error) {
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("database URL: %w", err)
	}
	wcfg := cfg.Copy()
	rcfg := cfg.Copy()
	if rcfg.RuntimeParams == nil {
		rcfg.RuntimeParams = map[string]string{}
	}
	rcfg.RuntimeParams["default_transaction_read_only"] = "on"
	w := sql.OpenDB(pgConnector{stdlib.GetConnector(*wcfg)})
	w.SetMaxOpenConns(1)
	r := sql.OpenDB(pgConnector{stdlib.GetConnector(*rcfg)})
	r.SetMaxOpenConns(16)
	r.SetMaxIdleConns(4)
	// Coordinating with other servers (cluster.go, the API's shared play
	// counts, sign-in rate limits) has its own small pool, so a long write
	// transaction never holds up a play's admission.
	c := sql.OpenDB(pgConnector{stdlib.GetConnector(*cfg.Copy())})
	c.SetMaxOpenConns(4)
	c.SetMaxIdleConns(2)
	s := &Store{R: r, W: w, C: c, Postgres: true, pgConfig: cfg}
	if err := w.PingContext(ctx); err != nil {
		s.Close()
		return nil, err
	}
	if err := s.migrate(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migratePostgres(ctx context.Context) error {
	all, err := loadMigrationsFor(true)
	if err != nil {
		return err
	}
	all = upTo(ctx, all)
	// One connection for the whole run, holding the lock.
	conn, err := s.W.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(?)`, int64(migrateLockKey)); err != nil {
		return err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(?)`, int64(migrateLockKey))
	if _, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    BIGINT PRIMARY KEY,
		name       TEXT NOT NULL,
		applied_at BIGINT NOT NULL DEFAULT CAST(floor(EXTRACT(EPOCH FROM now())) AS bigint),
		additive   BIGINT NOT NULL DEFAULT 0
	)`); err != nil {
		return err
	}
	applied := map[int]bool{}
	additive := map[int]bool{}
	rows, err := conn.QueryContext(ctx, `SELECT version, additive FROM schema_migrations`)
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
	if err := rows.Err(); err != nil {
		return err
	}
	if err := s.checkNewer(all, applied, additive); err != nil {
		return err
	}
	for _, m := range all {
		if applied[m.version] {
			continue
		}
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		// No arguments: the simple protocol, which runs a file of statements.
		if _, err := tx.ExecContext(ctx, rawSQL+m.sql); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", m.name, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, name, additive) VALUES (?, ?, ?)`,
			m.version, m.name, m.additive); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", m.name, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("migration %s: %w", m.name, err)
		}
		s.Applied = append(s.Applied, m.name)
	}
	return nil
}
