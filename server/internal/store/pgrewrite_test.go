package store

import (
	"reflect"
	"testing"
)

func TestRewriteForPostgres(t *testing.T) {
	for _, tc := range []struct {
		in, out string
		params  []paramRef
	}{
		{`SELECT ? , ?`, `SELECT $1 , $2`, []paramRef{{ordinal: 1}, {ordinal: 2}}},
		{`DELETE FROM t WHERE a <= ?2 AND b = ?2`, `DELETE FROM t WHERE a <= $1 AND b = $1`, []paramRef{{ordinal: 2}}},
		{`SELECT :a, @b, :a, ?`, `SELECT $1, $2, $1, $3`, []paramRef{{name: "a"}, {name: "b"}, {ordinal: 1}}},
		{`SELECT '?', ':x', "a?b", x::text -- ? :y
			/* ?1 */ FROM t`, `SELECT '?', ':x', "a?b", x::text -- ? :y
			/* ?1 */ FROM t`, nil},
		{`SELECT 'it''s ?' WHERE a LIKE ? AND b not like 'x'`, `SELECT 'it''s ?' WHERE a ILIKE $1 AND b not ILIKE 'x'`, []paramRef{{ordinal: 1}}},
		{`SELECT * FROM t INDEXED BY t_number WHERE t.like = 1`, `SELECT * FROM t  WHERE t.like = 1`, nil},
		{`FROM a CROSS JOIN b ON b.x = a.x CROSS JOIN c WHERE (SELECT 1 FROM d CROSS JOIN e ON e.y = d.y)`,
			`FROM a JOIN b ON b.x = a.x CROSS JOIN c WHERE (SELECT 1 FROM d JOIN e ON e.y = d.y)`, nil},
		{`SELECT x FROM a CROSS JOIN (SELECT 1 AS y ON CONFLICT) z, b`, `SELECT x FROM a CROSS JOIN (SELECT 1 AS y ON CONFLICT) z, b`, nil},
		{`SELECT 1e5, x1, value ->> 0`, `SELECT 1e5, x1, value ->> 0`, nil},
		{`FROM a CROSS JOIN b /* (, */ ON b.x = ')'`, `FROM a JOIN b /* (, */ ON b.x = ')'`, nil},
	} {
		p, err := rewrite(tc.in)
		if err != nil {
			t.Fatalf("%s: %v", tc.in, err)
		}
		if p.sql != tc.out || !reflect.DeepEqual(p.params, tc.params) {
			t.Errorf("%s\n got  %q %v\n want %q %v", tc.in, p.sql, p.params, tc.out, tc.params)
		}
	}
	if _, err := rewrite(`SELECT 'open`); err == nil {
		t.Error("an unterminated string was accepted")
	}
}
