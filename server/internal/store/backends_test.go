package store_test

import (
	"context"
	"testing"

	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

// TestBackendDialect runs the SQLite spellings the queries use against
// whichever backend the tests run on.
func TestBackendDialect(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	v, err := st.Version(ctx)
	if err != nil || v < 19 {
		t.Fatalf("version %d, %v", v, err)
	}
	if _, err := st.W.ExecContext(ctx, `INSERT INTO users (id, username) VALUES (?, ?), (:id, :name)`, "u1", "Ana",
		sqlNamed("id", "u2"), sqlNamed("name", "Bea")); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := st.R.QueryRowContext(ctx, `SELECT id FROM users WHERE username = ? COLLATE NOCASE`, "ANA").Scan(&id); err != nil || id != "u1" {
		t.Fatalf("nocase: %q %v", id, err)
	}
	_, err = st.W.ExecContext(ctx, `INSERT INTO users (id, username) VALUES ('u3', 'ana')`)
	if !store.IsUnique(err, "users.username") {
		t.Fatalf("duplicate username: %v", err)
	}
	var n int
	if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE id IN (SELECT value FROM json_each(?1)) AND id LIKE ?2`, `["u1","u2"]`, "U1%").Scan(&n); err != nil || n != 1 {
		t.Fatalf("json_each/like: %d %v", n, err)
	}
	var a, b string
	var c int64
	if err := st.R.QueryRowContext(ctx, `SELECT j.value ->> 0, j.value ->> 1, CAST(j.value ->> 2 AS BIGINT) FROM json_each(?) j`, `[["x","y",7]]`).Scan(&a, &b, &c); err != nil || a != "x" || b != "y" || c != 7 {
		t.Fatalf("->>: %q %q %d %v", a, b, c, err)
	}
	for doc, want := range map[string]int{`null`: 1, `"x"`: 1, `[]`: 0, `[1,[2,3],{"a":true}]`: 3} {
		var rows int
		if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM json_each(?)`, doc).Scan(&rows); err != nil || rows != want {
			t.Errorf("json_each(%s): %d rows, want %d, %v", doc, rows, want, err)
		}
	}
	var none int
	if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM json_each(NULL)`).Scan(&none); err != nil || none != 0 {
		t.Errorf("json_each(NULL): %d rows, %v", none, err)
	}
	var ok bool
	var now int64
	if err := st.R.QueryRowContext(ctx, `SELECT 1 = 1, unixepoch()`).Scan(&ok, &now); err != nil || !ok || now < 1e9 {
		t.Fatalf("bool/unixepoch: %v %d %v", ok, now, err)
	}
	var on int
	if err := st.R.QueryRowContext(ctx, `SELECT u.id = 'u1' FROM users u CROSS JOIN users v ON v.id = u.id WHERE u.id = ?`, "u1").Scan(&on); err != nil || on != 1 {
		t.Fatalf("cross join on: %d %v", on, err)
	}
	if _, err := st.W.ExecContext(ctx, `UPDATE users SET disabled = ? WHERE id = ?`, true, "u2"); err != nil {
		t.Fatal(err)
	}
	var dis bool
	if err := st.R.QueryRowContext(ctx, `SELECT disabled FROM users WHERE id = 'u2'`).Scan(&dis); err != nil || !dis {
		t.Fatalf("bool arg: %v %v", dis, err)
	}
	var kl string
	if err := st.R.QueryRowContext(ctx, `SELECT kidslower(?)`, "NIÑOS").Scan(&kl); err != nil && !st.Postgres {
		t.Skip("kidslower is the catalog's on SQLite")
	} else if err != nil || kl != "niños" {
		t.Fatalf("kidslower: %q %v", kl, err)
	}
}
