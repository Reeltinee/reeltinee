package store_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

// blobSeed names a BLOB column the fixture seeds and the key that finds its
// row. Keep it in step with the schema: TestCopyFixtureCoversEveryTable
// below fails when a table is missing from the fixture, and its BLOB checks
// fail when a NOT NULL BLOB column is not filled.
var blobSeed = []struct {
	table string
	blob  string
	key   string
}{
	{"refresh_tokens", "hash", "hash"},
	{"access_tokens", "hash", "hash"},
	{"pairings", "code_hash", "id"},
	{"pairings", "secret_hash", "id"},
	{"agent_tokens", "hash", "id"},
	{"household_invitations", "token_hash", "id"},
	{"profile_switches", "token_hash", "expires_at"},
}

// loadCopyFixture fills a store from testdata/copy_fixture.sql. Its ?
// placeholders stand in for BLOB columns, which cannot be omitted because
// every one is NOT NULL; the statements are otherwise plain INSERTs. After
// loading it writes distinct non-empty byte slices into every BLOB column.
// It uses only ? placeholders and standard SQL, so it also runs on Postgres.
func loadCopyFixture(t testing.TB, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	body, err := os.ReadFile("testdata/copy_fixture.sql")
	if err != nil {
		t.Fatal(err)
	}
	var n int
	nextBlob := func() []byte {
		n++
		return []byte{0x00, 0xff, byte(n >> 8), byte(n)}
	}
	for _, stmt := range strings.Split(string(body), ";\n") {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		args := make([]any, strings.Count(stmt, "?"))
		for i := range args {
			args[i] = nextBlob()
		}
		if _, err := st.W.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("fixture statement: %v\n%s", err, stmt)
		}
	}
	for _, b := range blobSeed {
		rows, err := st.W.QueryContext(ctx, `SELECT `+quoteIdent(b.key)+` FROM `+quoteIdent(b.table))
		if err != nil {
			t.Fatalf("reading %s keys: %v", b.table, err)
		}
		var keys []any
		for rows.Next() {
			var k any
			if err := rows.Scan(&k); err != nil {
				rows.Close()
				t.Fatalf("scanning %s key: %v", b.table, err)
			}
			keys = append(keys, k)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			t.Fatalf("reading %s keys: %v", b.table, err)
		}
		for _, k := range keys {
			if _, err := st.W.ExecContext(ctx,
				`UPDATE `+quoteIdent(b.table)+` SET `+quoteIdent(b.blob)+` = ? WHERE `+quoteIdent(b.key)+` = ?`,
				nextBlob(), k); err != nil {
				t.Fatalf("filling %s.%s: %v", b.table, b.blob, err)
			}
		}
	}
}

func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// sqliteFixtureTables lists the tables the fixture must fill: everything but
// migrations and the rebuilt search index.
func sqliteFixtureTables(t testing.TB, st *store.Store) []string {
	t.Helper()
	rows, err := st.R.Query(`SELECT name FROM sqlite_schema
		WHERE type = 'table' AND name NOT LIKE 'sqlite_%'
		AND name NOT LIKE 'catalog_fts%' AND name NOT LIKE 'dialogue_fts%' AND name NOT IN ('schema_migrations', 'cluster_plays', 'rate_limits', 'cluster_lease')
		ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return names
}

type columnInfo struct {
	name    string
	typ     string
	notnull int
}

func fixtureColumns(t testing.TB, st *store.Store, table string) []columnInfo {
	t.Helper()
	rows, err := st.R.Query(`SELECT name, type, "notnull" FROM pragma_table_info(?)`, table)
	if err != nil {
		t.Fatalf("columns of %s: %v", table, err)
	}
	defer rows.Close()
	var cols []columnInfo
	for rows.Next() {
		var c columnInfo
		if err := rows.Scan(&c.name, &c.typ, &c.notnull); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return cols
}

func TestCopyFixtureCoversEveryTable(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	loadCopyFixture(t, st)

	tables := sqliteFixtureTables(t, st)
	if len(tables) == 0 {
		t.Fatal("no tables found")
	}
	for _, table := range tables {
		var n int
		if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM `+quoteIdent(table)).Scan(&n); err != nil {
			t.Fatalf("counting %s: %v", table, err)
		}
		if n < 2 {
			t.Errorf("table %s has %d rows, want at least 2", table, n)
		}
		for _, c := range fixtureColumns(t, st, table) {
			if !strings.EqualFold(strings.TrimSpace(c.typ), "BLOB") || c.notnull == 0 {
				continue
			}
			var bad int
			q := `SELECT count(*) FROM ` + quoteIdent(table) +
				` WHERE ` + quoteIdent(c.name) + ` IS NULL OR length(` + quoteIdent(c.name) + `) = 0`
			if err := st.R.QueryRowContext(ctx, q).Scan(&bad); err != nil {
				t.Fatalf("checking %s.%s: %v", table, c.name, err)
			}
			if bad != 0 {
				t.Errorf("%s.%s is NOT NULL BLOB but has %d NULL or empty values", table, c.name, bad)
			}
		}
	}
}

func tableRows(t testing.TB, st *store.Store, table string) [][]any {
	t.Helper()
	cols := fixtureColumns(t, st, table)
	order := make([]string, len(cols))
	for i, c := range cols {
		order[i] = quoteIdent(c.name)
	}
	rows, err := st.R.Query(`SELECT * FROM ` + quoteIdent(table) + ` ORDER BY ` + strings.Join(order, ", "))
	if err != nil {
		t.Fatalf("reading %s: %v", table, err)
	}
	defer rows.Close()
	var out [][]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scanning %s: %v", table, err)
		}
		out = append(out, vals)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("reading %s: %v", table, err)
	}
	return out
}

func TestCopySQLiteToSQLite(t *testing.T) {
	ctx := context.Background()
	a, err := store.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	b, err := store.Open(ctx, filepath.Join(t.TempDir(), "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	loadCopyFixture(t, a)

	if err := store.Copy(ctx, a, b, nil); err != nil {
		t.Fatalf("copy: %v", err)
	}
	for _, table := range sqliteFixtureTables(t, a) {
		src, dst := tableRows(t, a, table), tableRows(t, b, table)
		if reflect.DeepEqual(src, dst) {
			continue
		}
		if len(src) != len(dst) {
			t.Errorf("table %s: source has %d rows, destination %d", table, len(src), len(dst))
			continue
		}
		for i := range src {
			if !reflect.DeepEqual(src[i], dst[i]) {
				t.Errorf("table %s row %d differs:\n source: %#v\n destination: %#v", table, i, src[i], dst[i])
				break
			}
		}
	}
	if err := store.Copy(ctx, a, b, nil); err == nil {
		t.Fatal("copying into a non-empty destination succeeded")
	} else if !strings.Contains(err.Error(), "destination is not empty") {
		t.Fatalf("second copy failed for another reason: %v", err)
	}
}

// compareTables fails t for any fixture table whose rows differ between a
// and b (both SQLite, read the same way).
func compareTables(t *testing.T, a, b *store.Store) {
	t.Helper()
	for _, table := range sqliteFixtureTables(t, a) {
		src, dst := tableRows(t, a, table), tableRows(t, b, table)
		if len(src) != len(dst) {
			t.Errorf("table %s: %d rows, then %d", table, len(src), len(dst))
			continue
		}
		for i := range src {
			if !reflect.DeepEqual(src[i], dst[i]) {
				t.Errorf("table %s row %d differs:\n before: %#v\n after:  %#v", table, i, src[i], dst[i])
				break
			}
		}
	}
}

// TestCopyRoundTripThroughPostgres copies the fixture SQLite -> Postgres ->
// SQLite and finds every row unchanged; the Postgres copy answers a title
// search and numbers new catalog rows after the copied ones. It runs where
// REELTINEE_TEST_POSTGRES names a server.
func TestCopyRoundTripThroughPostgres(t *testing.T) {
	if !storetest.Postgres() {
		t.Skip("needs " + storetest.Env)
	}
	ctx := context.Background()
	open := func(target string) *store.Store {
		st, err := store.Open(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		return st
	}
	a := open(filepath.Join(t.TempDir(), "a.db"))
	loadCopyFixture(t, a)
	pg := open(storetest.Path(t))
	if !pg.Postgres {
		t.Fatal("storetest gave SQLite")
	}
	var copied []string
	if err := store.Copy(ctx, a, pg, func(table string, rows int64) { copied = append(copied, table) }); err != nil {
		t.Fatalf("copy to Postgres: %v", err)
	}
	if len(copied) != len(sqliteFixtureTables(t, a)) {
		t.Errorf("copied %d tables, the fixture has %d", len(copied), len(sqliteFixtureTables(t, a)))
	}
	var items, indexed int
	if err := pg.R.QueryRow(`SELECT count(*) FROM catalog_items`).Scan(&items); err != nil {
		t.Fatal(err)
	}
	if err := pg.R.QueryRow(`SELECT count(*) FROM catalog_fts`).Scan(&indexed); err != nil {
		t.Fatal(err)
	}
	if items == 0 || indexed != items {
		t.Errorf("%d catalog items, %d in the search index", items, indexed)
	}
	var cues, lines int
	if err := pg.R.QueryRow(`SELECT count(*) FROM dialogue_cues`).Scan(&cues); err != nil {
		t.Fatal(err)
	}
	if err := pg.R.QueryRow(`SELECT count(*) FROM dialogue_fts`).Scan(&lines); err != nil {
		t.Fatal(err)
	}
	if cues == 0 || lines != cues {
		t.Errorf("%d dialogue cues, %d in the dialogue index", cues, lines)
	}
	var next, top int64
	if err := pg.R.QueryRow(`SELECT max(id) FROM catalog_items`).Scan(&top); err != nil {
		t.Fatal(err)
	}
	if err := pg.W.QueryRow(`INSERT INTO catalog_items (source_id, view_key, item_id, kind, title, sort_title, dedup_key, row_hash, indexed_at)
		SELECT source_id, view_key, 'new-after-copy', 'movie', 'New', 'new', 'k', 0, 0 FROM catalog_views LIMIT 1 RETURNING id`).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if next <= top {
		t.Errorf("new catalog row numbered %d, after copied rows up to %d", next, top)
	}
	if _, err := pg.W.Exec(`DELETE FROM catalog_items WHERE item_id = 'new-after-copy'`); err != nil {
		t.Fatal(err)
	}

	b := open(filepath.Join(t.TempDir(), "b.db"))
	if err := store.Copy(ctx, pg, b, nil); err != nil {
		t.Fatalf("copy back to SQLite: %v", err)
	}
	compareTables(t, a, b)
}

// TestCopyNULInText: catalog dedup keys from before 1.14 hold NUL, which
// Postgres text can't; the copy turns it into U+001F, the separator the
// catalog uses now.
func TestCopyNULInText(t *testing.T) {
	if !storetest.Postgres() {
		t.Skip("needs " + storetest.Env)
	}
	ctx := context.Background()
	a, err := store.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.W.Exec(`INSERT INTO settings (key, value) VALUES (?, '{}')`, "a\x00b"); err != nil {
		t.Fatal(err)
	}
	pg, err := store.Open(ctx, storetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	if err := store.Copy(ctx, a, pg, nil); err != nil {
		t.Fatal(err)
	}
	var key string
	if err := pg.R.QueryRow(`SELECT key FROM settings`).Scan(&key); err != nil || key != "a\x1fb" {
		t.Fatalf("key %q, %v", key, err)
	}
}
