package store

import (
	"regexp"
	"strings"
	"testing"
)

// lastUnmarked is the newest migration from before the expand/contract rule.
// Every later one must keep the previous release
// able to run on the migrated database, so two versions can share it during
// a rolling upgrade and a pin back works.
const lastUnmarked = 18

// destructive matches statements an older server can trip over: dropping or
// renaming a table, column or index.
var destructive = regexp.MustCompile(`(?i)\b(DROP|RENAME)\b`)

// TestMigrationsExpandOrContract enforces "expand, then contract": a new
// migration is marked
// `-- reeltinee: additive` and only adds, or is marked
// `-- reeltinee: contract` and removes what no released server reads any
// more.
func TestMigrationsExpandOrContract(t *testing.T) {
	for _, postgres := range []bool{false, true} {
		ms, err := loadMigrationsFor(postgres)
		if err != nil {
			t.Fatal(err)
		}
		checkExpandContract(t, ms)
	}
}

// TestBackendsReachSameVersion: SQLite's and Postgres' migrations end at
// the same version, and every version after the Postgres baseline (18) has
// a file in both, marked alike, so either database serves the same server.
func TestBackendsReachSameVersion(t *testing.T) {
	lite, err := loadMigrationsFor(false)
	if err != nil {
		t.Fatal(err)
	}
	pg, err := loadMigrationsFor(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(pg) == 0 || pg[0].version != lastUnmarked {
		t.Fatalf("the first Postgres migration must be the baseline at version %d", lastUnmarked)
	}
	if a, b := lite[len(lite)-1].version, pg[len(pg)-1].version; a != b {
		t.Fatalf("SQLite's migrations end at %d, Postgres' at %d: add the missing one", a, b)
	}
	byVersion := map[int]migration{}
	for _, m := range pg {
		byVersion[m.version] = m
	}
	for _, m := range lite {
		if m.version <= lastUnmarked {
			continue
		}
		p, ok := byVersion[m.version]
		switch {
		case !ok:
			t.Errorf("%s has no Postgres counterpart (migrations/postgres)", m.name)
		case p.additive != m.additive || hasHeader(p.sql, "reeltinee: contract") != hasHeader(m.sql, "reeltinee: contract"):
			t.Errorf("%s and %s are marked differently", m.name, p.name)
		}
		delete(byVersion, m.version)
	}
	for v, p := range byVersion {
		if v > lastUnmarked {
			t.Errorf("%s has no SQLite counterpart (migrations/sqlite)", p.name)
		}
	}
}

func checkExpandContract(t *testing.T, ms []migration) {
	t.Helper()
	for _, m := range ms {
		if m.version <= lastUnmarked {
			continue
		}
		contract := hasHeader(m.sql, "reeltinee: contract")
		switch {
		case m.additive && contract:
			t.Errorf("%s: marked both additive and contract", m.name)
		case m.additive:
			if loc := destructive.FindStringIndex(stripComments(m.sql)); loc != nil {
				t.Errorf("%s: marked additive but drops or renames; split it into an additive migration now and a `-- reeltinee: contract` one in a later release", m.name)
			}
		case contract:
		default:
			t.Errorf("%s: mark it `-- reeltinee: additive` (adds only) or `-- reeltinee: contract` (removes what no released server reads any more); a drop or rename goes in a contract migration a release after the code stopped using it", m.name)
		}
	}
}

func TestExpandContractChecks(t *testing.T) {
	if !hasHeader("-- reeltinee: contract\n-- why\nALTER TABLE x DROP COLUMN y;", "reeltinee: contract") {
		t.Error("contract header not found")
	}
	if hasHeader("CREATE TABLE x (y);\n-- reeltinee: contract", "reeltinee: contract") {
		t.Error("a header after the first statement counted")
	}
	if destructive.MatchString(stripComments("-- drop the old way later\nCREATE TABLE x (y);")) {
		t.Error("a comment counted as destructive")
	}
	if !destructive.MatchString(stripComments("ALTER TABLE a RENAME TO b;")) {
		t.Error("RENAME not caught")
	}
}

// hasHeader reports whether the migration's leading comment block has the
// line `-- <header>`, as isAdditive does for the additive marker.
func hasHeader(body, header string) bool {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "--") {
			return false
		}
		if strings.TrimSpace(strings.TrimPrefix(line, "--")) == header {
			return true
		}
	}
	return false
}

func stripComments(sql string) string {
	var b strings.Builder
	for _, line := range strings.Split(sql, "\n") {
		if i := strings.Index(line, "--"); i >= 0 {
			line = line[:i]
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}
