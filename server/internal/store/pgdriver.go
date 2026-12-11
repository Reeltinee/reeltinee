package store

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

// pgConnector wraps pgx's database/sql connector so every query is
// rewritten for Postgres (pgrewrite.go) and values cross as SQLite's would:
// booleans as integers both ways, NUMERIC results (sum, avg) as numbers.
type pgConnector struct {
	base driver.Connector
}

func (c pgConnector) Connect(ctx context.Context) (driver.Conn, error) {
	cn, err := c.base.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &pgConn{cn.(*stdlib.Conn)}, nil
}

func (c pgConnector) Driver() driver.Driver { return c.base.Driver() }

type pgConn struct {
	*stdlib.Conn
}

// bindArgs orders args for q's $n placeholders.
func bindArgs(q *pgQuery, args []driver.NamedValue) ([]driver.NamedValue, error) {
	out := make([]driver.NamedValue, len(q.params))
	for i, p := range q.params {
		var v driver.Value
		found := false
		if p.name != "" {
			for _, a := range args {
				if a.Name == p.name {
					v, found = a.Value, true
					break
				}
			}
		} else if p.ordinal <= len(args) {
			v, found = args[p.ordinal-1].Value, true
		}
		if !found {
			if p.name != "" {
				return nil, fmt.Errorf("store: no argument named %q", p.name)
			}
			return nil, fmt.Errorf("store: no argument %d (%d given)", p.ordinal, len(args))
		}
		if vr, ok := v.(driver.Valuer); ok {
			var err error
			if v, err = vr.Value(); err != nil {
				return nil, err
			}
		}
		if b, ok := v.(bool); ok {
			v = boolInt(b)
		}
		out[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}
	return out, nil
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// rawSQL starts a statement passed to Postgres as is: a migration, in
// Postgres' own dialect.
const rawSQL = "/* reeltinee:raw */ "

func (c *pgConn) prepare(query string, args []driver.NamedValue) (string, []driver.NamedValue, error) {
	if strings.HasPrefix(query, rawSQL) {
		return query, args, nil
	}
	q, err := rewriteForPostgres(query)
	if err != nil {
		return "", nil, err
	}
	bound, err := bindArgs(q, args)
	return q.sql, bound, err
}

func (c *pgConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	q, bound, err := c.prepare(query, args)
	if err != nil {
		return nil, err
	}
	return c.Conn.ExecContext(ctx, q, bound)
}

func (c *pgConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	q, bound, err := c.prepare(query, args)
	if err != nil {
		return nil, err
	}
	rows, err := c.Conn.QueryContext(ctx, q, bound)
	if err != nil {
		return nil, err
	}
	return newPGRows(rows), nil
}

func (c *pgConn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *pgConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	q, err := rewriteForPostgres(query)
	if err != nil {
		return nil, err
	}
	st, err := c.Conn.PrepareContext(ctx, q.sql)
	if err != nil {
		return nil, err
	}
	return &pgStmt{st.(*stdlib.Stmt), q}, nil
}

type pgStmt struct {
	*stdlib.Stmt
	q *pgQuery
}

func (s *pgStmt) NumInput() int { return -1 }

func (s *pgStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	bound, err := bindArgs(s.q, args)
	if err != nil {
		return nil, err
	}
	return s.Stmt.ExecContext(ctx, bound)
}

func (s *pgStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	bound, err := bindArgs(s.q, args)
	if err != nil {
		return nil, err
	}
	rows, err := s.Stmt.QueryContext(ctx, bound)
	if err != nil {
		return nil, err
	}
	return newPGRows(rows), nil
}

func (s *pgStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), named(args))
}

func (s *pgStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), named(args))
}

func named(args []driver.Value) []driver.NamedValue {
	out := make([]driver.NamedValue, len(args))
	for i, a := range args {
		out[i] = driver.NamedValue{Ordinal: i + 1, Value: a}
	}
	return out
}

// pgRows hands back booleans as 0 or 1 and NUMERIC as int64 or float64,
// as SQLite would.
type pgRows struct {
	driver.Rows
	numeric []bool
}

func newPGRows(r driver.Rows) *pgRows {
	out := &pgRows{Rows: r}
	if tn, ok := r.(driver.RowsColumnTypeDatabaseTypeName); ok {
		cols := r.Columns()
		out.numeric = make([]bool, len(cols))
		for i := range cols {
			out.numeric[i] = tn.ColumnTypeDatabaseTypeName(i) == "NUMERIC"
		}
	}
	return out
}

func (r *pgRows) Next(dest []driver.Value) error {
	if err := r.Rows.Next(dest); err != nil {
		return err
	}
	for i, v := range dest {
		switch x := v.(type) {
		case bool:
			dest[i] = boolInt(x)
		case string:
			if i < len(r.numeric) && r.numeric[i] {
				if n, err := strconv.ParseInt(x, 10, 64); err == nil {
					dest[i] = n
				} else if f, err := strconv.ParseFloat(x, 64); err == nil {
					dest[i] = f
				}
			}
		}
	}
	return nil
}

func (r *pgRows) ColumnTypeDatabaseTypeName(i int) string {
	if tn, ok := r.Rows.(driver.RowsColumnTypeDatabaseTypeName); ok {
		return tn.ColumnTypeDatabaseTypeName(i)
	}
	return ""
}

// IsUnique reports whether err is a unique constraint violation. With
// column ("users.username") it must be on that column: SQLite names it in
// the message, Postgres in the constraint (users_username_key).
func IsUnique(err error, column string) bool {
	if err == nil {
		return false
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		if pg.Code != "23505" {
			return false
		}
		if column == "" {
			return true
		}
		table, col, _ := strings.Cut(column, ".")
		return pg.TableName == table && pg.ConstraintName == table+"_"+col+"_key"
	}
	msg := err.Error()
	if column == "" {
		return strings.Contains(msg, "UNIQUE constraint failed")
	}
	return strings.Contains(msg, "UNIQUE constraint failed: "+column)
}
