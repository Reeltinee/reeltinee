package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Copy copies every row of from into to: SQLite to Postgres when a server
// moves to Postgres (reeltinee db copy), or back. Both must be at the same
// schema version and to must be empty. It writes in one transaction, so a
// failed copy leaves to empty, and checks every table's row count after.
// progress, if set, is called after each table.
func Copy(ctx context.Context, from, to *Store, progress func(table string, rows int64)) error {
	fv, err := from.Version(ctx)
	if err != nil {
		return fmt.Errorf("source version: %w", err)
	}
	tv, err := to.Version(ctx)
	if err != nil {
		return fmt.Errorf("destination version: %w", err)
	}
	if fv != tv {
		return fmt.Errorf("source is at schema %d, destination at %d: open both with this server first", fv, tv)
	}
	tables, err := to.copyTables(ctx)
	if err != nil {
		return err
	}
	srcTables, err := from.copyTables(ctx)
	if err != nil {
		return err
	}
	srcCols := map[string][]string{}
	for _, t := range srcTables {
		srcCols[t.name] = t.cols
	}
	if len(srcTables) != len(tables) {
		dst := map[string]bool{}
		for _, t := range tables {
			dst[t.name] = true
		}
		for _, t := range srcTables {
			if !dst[t.name] {
				return fmt.Errorf("table %s is missing from the destination", t.name)
			}
		}
	}
	for _, t := range tables {
		cols, ok := srcCols[t.name]
		if !ok {
			return fmt.Errorf("table %s is missing from the source", t.name)
		}
		for _, c := range t.cols {
			if !slices.Contains(cols, c) {
				return fmt.Errorf("column %s.%s is missing from the source", t.name, c)
			}
		}
		if len(cols) != len(t.cols) {
			return fmt.Errorf("table %s has %d columns in the source, %d in the destination", t.name, len(cols), len(t.cols))
		}
		var n int64
		if err := to.R.QueryRowContext(ctx, `SELECT count(*) FROM `+t.name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("destination is not empty: %s has %d rows", t.name, n)
		}
	}
	// Every read of the source is in one transaction, so the copy is of
	// one moment even if something writes to it meanwhile.
	opts := &sql.TxOptions{ReadOnly: true}
	if from.Postgres {
		opts.Isolation = sql.LevelRepeatableRead
	}
	src, err := from.R.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer src.Rollback()
	if to.Postgres {
		err = to.copyIntoPostgres(ctx, src, tables, progress)
	} else {
		err = to.copyIntoSQLite(ctx, src, tables, progress)
	}
	if err != nil {
		return err
	}
	for _, t := range tables {
		var a, b int64
		if err := src.QueryRowContext(ctx, `SELECT count(*) FROM `+t.name).Scan(&a); err != nil {
			return err
		}
		if err := to.R.QueryRowContext(ctx, `SELECT count(*) FROM `+t.name).Scan(&b); err != nil {
			return err
		}
		if a != b {
			return fmt.Errorf("%s: %d rows in the source, %d copied", t.name, a, b)
		}
	}
	return nil
}

type copyTable struct {
	name string
	cols []string
	// refs are the tables this one's foreign keys point at.
	refs []string
	// identity is the column a Postgres sequence numbers, if any.
	identity string
}

// copyTables lists the tables Copy moves, each after the tables it
// references: everything but the migrations table, the search indexes, which
// the destination rebuilds from catalog_items and dialogue_cues, and what running servers
// coordinate through (cluster_plays, rate_limits, cluster_lease), which no stopped server
// needs.
func (s *Store) copyTables(ctx context.Context) ([]copyTable, error) {
	var names []string
	var q string
	if s.Postgres {
		q = `SELECT table_name FROM information_schema.tables
			WHERE table_schema = current_schema() AND table_type = 'BASE TABLE' ORDER BY table_name`
	} else {
		q = `SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`
	}
	if err := collect(ctx, s.R, q, &names); err != nil {
		return nil, err
	}
	var tables []copyTable
	for _, n := range names {
		if n == "schema_migrations" || n == "cluster_plays" || n == "rate_limits" || n == "cluster_lease" || strings.HasPrefix(n, "catalog_fts") || strings.HasPrefix(n, "dialogue_fts") {
			continue
		}
		t := copyTable{name: n}
		if s.Postgres {
			if err := collect(ctx, s.R, `SELECT column_name FROM information_schema.columns
				WHERE table_schema = current_schema() AND table_name = ? ORDER BY ordinal_position`, &t.cols, n); err != nil {
				return nil, err
			}
			if err := collect(ctx, s.R, `SELECT DISTINCT cl.relname FROM pg_constraint c
				JOIN pg_class cl ON cl.oid = c.confrelid
				WHERE c.contype = 'f' AND c.conrelid = CAST(? AS regclass)`, &t.refs, n); err != nil {
				return nil, err
			}
			var ids []string
			if err := collect(ctx, s.R, `SELECT column_name FROM information_schema.columns
				WHERE table_schema = current_schema() AND table_name = ? AND is_identity = 'YES'`, &ids, n); err != nil {
				return nil, err
			}
			if len(ids) > 0 {
				t.identity = ids[0]
			}
		} else {
			if err := collect(ctx, s.R, `SELECT name FROM pragma_table_info(?) ORDER BY cid`, &t.cols, n); err != nil {
				return nil, err
			}
			if err := collect(ctx, s.R, `SELECT DISTINCT "table" FROM pragma_foreign_key_list(?)`, &t.refs, n); err != nil {
				return nil, err
			}
		}
		tables = append(tables, t)
	}
	return orderByRefs(tables)
}

// orderByRefs puts each table after those it references.
func orderByRefs(tables []copyTable) ([]copyTable, error) {
	byName := map[string]copyTable{}
	for _, t := range tables {
		byName[t.name] = t
	}
	var out []copyTable
	state := map[string]int{} // 1 visiting, 2 done
	var visit func(string) error
	visit = func(n string) error {
		switch state[n] {
		case 1:
			return fmt.Errorf("foreign keys form a cycle at %s", n)
		case 2:
			return nil
		}
		state[n] = 1
		t := byName[n]
		for _, r := range t.refs {
			if _, ok := byName[r]; ok && r != n {
				if err := visit(r); err != nil {
					return err
				}
			}
		}
		state[n] = 2
		out = append(out, t)
		return nil
	}
	for _, t := range tables {
		if err := visit(t.name); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func collect(ctx context.Context, db *sql.DB, q string, out *[]string, args ...any) error {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return err
		}
		*out = append(*out, s)
	}
	return rows.Err()
}

// sourceRows reads a table's columns from the source, in a stable order.
func sourceRows(ctx context.Context, from *sql.Tx, t copyTable) (*sql.Rows, error) {
	cols := strings.Join(t.cols, ", ")
	return from.QueryContext(ctx, `SELECT `+cols+` FROM `+t.name)
}

// rowSource feeds pgx's COPY from database/sql rows.
type rowSource struct {
	rows *sql.Rows
	vals []any
	n    int64
	err  error
	// noNUL replaces NUL in text with U+001F: Postgres text can't hold NUL,
	// and catalog dedup keys from before 1.14 used it as a separator (the
	// catalog's keySep).
	noNUL bool
}

func (r *rowSource) Next() bool {
	if !r.rows.Next() {
		return false
	}
	ptrs := make([]any, len(r.vals))
	for i := range r.vals {
		ptrs[i] = &r.vals[i]
	}
	if r.err = r.rows.Scan(ptrs...); r.err != nil {
		return false
	}
	if r.noNUL {
		for i, v := range r.vals {
			if s, ok := v.(string); ok && strings.ContainsRune(s, 0) {
				r.vals[i] = strings.ReplaceAll(s, "\x00", "\x1f")
			}
		}
	}
	r.n++
	return true
}

func (r *rowSource) Values() ([]any, error) { return r.vals, nil }

func (r *rowSource) Err() error { return errors.Join(r.err, r.rows.Err()) }

func (s *Store) copyIntoPostgres(ctx context.Context, from *sql.Tx, tables []copyTable, progress func(string, int64)) error {
	conn, err := s.W.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Raw(func(dc any) error {
		pc, ok := dc.(*pgConn)
		if !ok {
			return fmt.Errorf("destination connection is %T", dc)
		}
		tx, err := pc.Conn.Conn().Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(context.WithoutCancel(ctx))
		for _, t := range tables {
			rows, err := sourceRows(ctx, from, t)
			if err != nil {
				return fmt.Errorf("reading %s: %w", t.name, err)
			}
			src := &rowSource{rows: rows, vals: make([]any, len(t.cols)), noNUL: true}
			_, err = tx.CopyFrom(ctx, pgx.Identifier{t.name}, t.cols, src)
			rows.Close()
			if err != nil {
				return fmt.Errorf("copying %s: %w", t.name, err)
			}
			if t.identity != "" {
				// The next generated ID follows the copied ones.
				if _, err := tx.Exec(ctx, fmt.Sprintf(`SELECT setval(pg_get_serial_sequence('%s', '%s'),
					COALESCE((SELECT max(%s) FROM %s), 0) + 1, false)`, t.name, t.identity, t.identity, t.name)); err != nil {
					return fmt.Errorf("sequence of %s: %w", t.name, err)
				}
			}
			if progress != nil {
				progress(t.name, src.n)
			}
		}
		return tx.Commit(ctx)
	})
}

func (s *Store) copyIntoSQLite(ctx context.Context, from *sql.Tx, tables []copyTable, progress func(string, int64)) error {
	return s.Tx(ctx, func(tx *sql.Tx) error {
		for _, t := range tables {
			rows, err := sourceRows(ctx, from, t)
			if err != nil {
				return fmt.Errorf("reading %s: %w", t.name, err)
			}
			ins, err := tx.PrepareContext(ctx, `INSERT INTO `+t.name+` (`+strings.Join(t.cols, ", ")+`) VALUES (`+
				strings.TrimSuffix(strings.Repeat("?, ", len(t.cols)), ", ")+`)`)
			if err != nil {
				rows.Close()
				return err
			}
			src := &rowSource{rows: rows, vals: make([]any, len(t.cols))}
			for src.Next() {
				if _, err := ins.ExecContext(ctx, src.vals...); err != nil {
					rows.Close()
					ins.Close()
					return fmt.Errorf("copying %s: %w", t.name, err)
				}
			}
			rows.Close()
			ins.Close()
			if err := src.Err(); err != nil {
				return fmt.Errorf("reading %s: %w", t.name, err)
			}
			if progress != nil {
				progress(t.name, src.n)
			}
		}
		return nil
	})
}
