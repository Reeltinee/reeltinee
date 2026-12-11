package store

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// Reeltinee's queries are written once, in the SQL SQLite and Postgres
// share. The few spellings that differ are translated here, on the way to
// Postgres, so the queries keep one text:
//
//   - placeholders: `?`, `?NNN`, `:name`, `@name` and `$name` become `$n`,
//     and named arguments (sql.Named) are bound by position;
//   - LIKE becomes ILIKE: SQLite's LIKE ignores case;
//   - `INDEXED BY index` (a SQLite planner hint) is dropped;
//   - `CROSS JOIN t ON …` becomes `JOIN t ON …`: SQLite reads CROSS JOIN as an
//     inner join it won't reorder, Postgres allows no ON after it.
//
// The rest of SQLite's dialect the queries use is given to Postgres by the
// baseline migration (migrations/postgres): unixepoch(), json_each(),
// text ->> key, kidslower() and the NOCASE collation.

// pgQuery is a query rewritten for Postgres.
type pgQuery struct {
	sql string
	// params[i] says which argument binds $i+1.
	params []paramRef
}

// paramRef names an argument: by position (1-based) or by name.
type paramRef struct {
	ordinal int
	name    string
}

var pgQueries sync.Map // string -> *pgQuery

// maxCachedQuery is the longest query text pgQueries keeps.
const maxCachedQuery = 8 << 10

// rewriteForPostgres returns q in Postgres' dialect, cached by text.
func rewriteForPostgres(q string) (*pgQuery, error) {
	if v, ok := pgQueries.Load(q); ok {
		return v.(*pgQuery), nil
	}
	p, err := rewrite(q)
	if err != nil {
		return nil, err
	}
	// Batch inserts (a thousand rows' placeholders) vary in length and are
	// cheap to lex once each: only ordinary queries are kept.
	if len(q) <= maxCachedQuery {
		pgQueries.Store(q, p)
	}
	return p, nil
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdent(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// token is one lexical unit of a query, as far as the rewriter cares.
type token struct {
	kind byte // 'w' word, 'p' placeholder, 'q' quoted text or comment, 's' anything else
	text string
}

// lex splits q into words, placeholders and the text between them.
// Strings, quoted identifiers and comments are kept whole in 'q' tokens.
func lex(q string) ([]token, error) {
	var out []token
	var other strings.Builder
	flush := func() {
		if other.Len() > 0 {
			out = append(out, token{'s', other.String()})
			other.Reset()
		}
	}
	for i := 0; i < len(q); {
		c := q[i]
		switch {
		case c == '\'' || c == '"' || c == '`':
			j := i + 1
			for {
				if j >= len(q) {
					return nil, fmt.Errorf("unterminated quote in query")
				}
				if q[j] == c {
					if j+1 < len(q) && q[j+1] == c {
						j += 2
						continue
					}
					break
				}
				j++
			}
			flush()
			out = append(out, token{'q', q[i : j+1]})
			i = j + 1
		case c == '-' && i+1 < len(q) && q[i+1] == '-':
			j := strings.IndexByte(q[i:], '\n')
			if j < 0 {
				j = len(q) - i
			}
			flush()
			out = append(out, token{'q', q[i : i+j]})
			i += j
		case c == '/' && i+1 < len(q) && q[i+1] == '*':
			j := strings.Index(q[i+2:], "*/")
			if j < 0 {
				return nil, fmt.Errorf("unterminated comment in query")
			}
			flush()
			out = append(out, token{'q', q[i : i+2+j+2]})
			i += 2 + j + 2
		case c == ':' && i+1 < len(q) && q[i+1] == ':':
			other.WriteString("::")
			i += 2
		case c == '?':
			j := i + 1
			for j < len(q) && isDigit(q[j]) {
				j++
			}
			flush()
			out = append(out, token{'p', q[i:j]})
			i = j
		case (c == ':' || c == '@' || c == '$') && i+1 < len(q) && isIdentStart(q[i+1]):
			j := i + 1
			for j < len(q) && isIdent(q[j]) {
				j++
			}
			flush()
			out = append(out, token{'p', q[i:j]})
			i = j
		case isIdentStart(c):
			j := i + 1
			for j < len(q) && (isIdent(q[j]) || q[j] == '$') {
				j++
			}
			// A word after a dot is a column or table name, never a keyword.
			if i > 0 && q[i-1] == '.' {
				other.WriteString(q[i:j])
			} else {
				flush()
				out = append(out, token{'w', q[i:j]})
			}
			i = j
		case isDigit(c):
			// Numbers whole, so 1e5 or 0x1F never look like words.
			j := i + 1
			for j < len(q) && isIdent(q[j]) {
				j++
			}
			other.WriteString(q[i:j])
			i = j
		default:
			other.WriteByte(c)
			i++
		}
	}
	flush()
	return out, nil
}

// next returns the index of the next word or placeholder after i, skipping
// whitespace-only text; -1 when something else comes first.
func nextWord(toks []token, i int) int {
	for j := i + 1; j < len(toks); j++ {
		if toks[j].kind == 's' && strings.TrimSpace(toks[j].text) == "" {
			continue
		}
		if toks[j].kind == 'w' {
			return j
		}
		return -1
	}
	return -1
}

// crossJoinHasOn reports whether the CROSS JOIN whose JOIN is toks[i] has
// an ON clause: an ON at the same depth before the next clause.
func crossJoinHasOn(toks []token, i int) bool {
	depth := 0
	for j := i + 1; j < len(toks); j++ {
		t := toks[j]
		switch t.kind {
		case 's':
			for _, c := range t.text {
				switch c {
				case '(':
					depth++
				case ')':
					depth--
					if depth < 0 {
						return false
					}
				case ',', ';':
					if depth == 0 {
						return false
					}
				}
			}
		case 'w':
			if depth != 0 {
				continue
			}
			switch strings.ToUpper(t.text) {
			case "ON":
				return true
			case "JOIN", "WHERE", "GROUP", "ORDER", "LIMIT", "UNION", "EXCEPT", "INTERSECT", "HAVING", "WINDOW", "USING":
				return false
			}
		}
	}
	return false
}

func rewrite(q string) (*pgQuery, error) {
	toks, err := lex(q)
	if err != nil {
		return nil, err
	}
	// First pass: placeholders. SQLite numbers a bare ? one past the
	// largest number used so far.
	type ph struct {
		tok     int
		ordinal int
		name    string
	}
	var phs []ph
	maxOrd := 0
	for i, t := range toks {
		if t.kind != 'p' {
			continue
		}
		switch t.text[0] {
		case '?':
			n := maxOrd + 1
			if len(t.text) > 1 {
				n, _ = strconv.Atoi(t.text[1:])
				if n <= 0 || n > 65535 {
					return nil, fmt.Errorf("bad placeholder %s", t.text)
				}
			}
			maxOrd = max(maxOrd, n)
			phs = append(phs, ph{i, n, ""})
		default:
			phs = append(phs, ph{i, 0, t.text[1:]})
		}
	}
	// Each argument gets the next $n where it is first used, so every $n is
	// used (Postgres must infer each one's type) and ?1 may come twice.
	p := &pgQuery{}
	seen := map[paramRef]int{}
	for _, x := range phs {
		ref := paramRef{ordinal: x.ordinal, name: x.name}
		n, ok := seen[ref]
		if !ok {
			p.params = append(p.params, ref)
			n = len(p.params)
			seen[ref] = n
		}
		toks[x.tok].text = "$" + strconv.Itoa(n)
	}
	// Second pass: words.
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.kind != 'w' {
			continue
		}
		switch strings.ToUpper(t.text) {
		case "LIKE":
			toks[i].text = "ILIKE"
		case "INDEXED":
			if by := nextWord(toks, i); by >= 0 && strings.EqualFold(toks[by].text, "BY") {
				if name := nextWord(toks, by); name >= 0 {
					for j := i; j <= name; j++ {
						toks[j].text = ""
					}
					i = name
				}
			}
		case "CROSS":
			if join := nextWord(toks, i); join >= 0 && strings.EqualFold(toks[join].text, "JOIN") && crossJoinHasOn(toks, join) {
				toks[i].text = ""
				// Drop the space after CROSS too.
				for j := i + 1; j < join; j++ {
					toks[j].text = ""
				}
				i = join
			}
		}
	}
	var b strings.Builder
	for _, t := range toks {
		b.WriteString(t.text)
	}
	p.sql = b.String()
	return p, nil
}
