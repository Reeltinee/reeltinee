package catalog

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"unicode"

	"github.com/reeltinee/reeltinee/internal/source"
)

// MaxSearch is the most results Search and the channel searches return:
// the API's 100 and one more, so a search can tell a kind with exactly 100
// results from one with more.
const MaxSearch = 101

// maxSearchTerms bounds how many words of a query are matched.
const maxSearchTerms = 8

// rankedHits is the most matches Search ranks by relevance. Ranking costs a
// few microseconds a match, so a broader query (a letter or two typed) is
// answered from the title index instead. A variable for tests.
var rankedHits = 2000

// matchQuery turns what a person typed into an FTS5 query: every word must
// appear, each as a word prefix, so results narrow as they type. It returns
// "" when there is nothing to search for.
func matchQuery(q string, postgres bool) string {
	words := strings.FieldsFunc(q, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	if len(words) > maxSearchTerms {
		words = words[:maxSearchTerms]
	}
	terms := make([]string, len(words))
	for i, w := range words {
		if postgres {
			// reeltinee_tsquery quotes each word itself.
			terms[i] = w
		} else {
			terms[i] = `"` + w + `"*`
		}
	}
	return strings.Join(terms, " ")
}

// ftsHits selects the IDs (id) of the items whose titles match the query
// bound as param (matchQuery's, or on Postgres the tsquery made of it), and with ranked their relevance (rank, best lowest):
// SQLite's FTS5 table, or Postgres' tsvector one (migrations/postgres).
func (c *Catalog) ftsHits(param string, ranked bool) string {
	if c.st.Postgres {
		// param is a tsquery already (Search makes it), so the planner
		// sees a constant it can look up in the index.
		q := `CAST(` + param + ` AS tsquery)`
		if ranked {
			return `SELECT id, -ts_rank(tsv, ` + q + `) AS rank FROM catalog_fts WHERE tsv @@ ` + q
		}
		return `SELECT id FROM catalog_fts WHERE tsv @@ ` + q
	}
	if ranked {
		return `SELECT rowid AS id, rank FROM catalog_fts WHERE catalog_fts MATCH ` + param
	}
	return `SELECT rowid AS id FROM catalog_fts WHERE catalog_fts MATCH ` + param
}

// Search finds items of the given kinds (all indexed kinds if none) whose
// titles contain every word of query as a word or word prefix. Copies are
// merged as in List. limit defaults to 20, at most MaxSearch: the API's
// 100, and one more by which a caller tells whether there are more.
//
// Up to rankedHits matches are ordered best first (BM25). A broader query
// lists titles that start with the query, A to Z, then other matches.
func (c *Catalog) Search(ctx context.Context, query string, a Access, kinds []source.ItemKind, limit int) ([]Entry, error) {
	match := matchQuery(query, c.st.Postgres)
	if match == "" || len(a.Scopes) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, MaxSearch)
	if len(kinds) == 0 {
		kinds = []source.ItemKind{source.KindChannel, source.KindMovie, source.KindSeries}
	}
	if c.st.Postgres {
		// Words to a tsquery: every word, without accents, as a prefix.
		if err := c.st.R.QueryRowContext(ctx, `SELECT CAST(reeltinee_tsquery(?) AS text)`, match).Scan(&match); err != nil {
			return nil, err
		}
		if match == "" {
			return nil, nil
		}
	}
	// Only matches the caller may see count: another scope's matches (a big
	// IPTV catalog they don't have) would otherwise make their query broad,
	// and broadSearch's cap fill with rows they can't see. The whole index's
	// count comes first, as it is cheap: a query narrow there is narrow for
	// the caller too, and is ranked as before. Otherwise the caller's own
	// matches are listed once (at most 4*rankedHits, by row) and both
	// branches work from that list.
	var n int
	if err := c.st.R.QueryRowContext(ctx, `SELECT count(*) FROM
		(`+c.ftsHits("?", false)+` LIMIT ?) AS m`, match, rankedHits+1).Scan(&n); err != nil {
		return nil, err
	}
	var got []scanned
	var err error
	if n <= rankedHits {
		q, args := c.rankedSearchSQL(a, kinds, match, limit, nil)
		got, err = c.queryEntries(ctx, q, args)
	} else {
		var ids []int64
		if ids, err = c.scopedHitIDs(ctx, a, kinds, match); err != nil {
			return nil, err
		}
		if len(ids) <= rankedHits {
			q, args := c.rankedSearchSQL(a, kinds, match, limit, ids)
			got, err = c.queryEntries(ctx, q, args)
		} else {
			got, err = c.broadSearch(ctx, query, ids, a, kinds, limit)
		}
	}
	if err != nil {
		return nil, err
	}
	if err := c.fillAlsoIn(ctx, a, got); err != nil {
		return nil, err
	}
	return entries(got), nil
}

// scopedHitIDs lists the row IDs of match's first 4*rankedHits matches (by
// row) in the caller's scopes, of kinds, that a kids profile may see. The
// scopes are spelled out rather than joined from the sc CTE so Postgres'
// planner sees how few rows they hold (joining sc, it scanned all of
// catalog_items).
func (c *Catalog) scopedHitIDs(ctx context.Context, a Access, kinds []source.ItemKind, match string) ([]int64, error) {
	args := append(a.kidsArgs(), sql.Named("q", match), sql.Named("hits", 4*rankedHits))
	in, args := kindArgs(kinds, args)
	var conds []string
	for i, sc := range uniqueScopes(a.Scopes) {
		src, view := fmt.Sprintf("hs%d", i), fmt.Sprintf("hv%d", i)
		args = append(args, sql.Named(src, sc.SourceID), sql.Named(view, sc.ViewKey))
		conds = append(conds, fmt.Sprintf("(i.source_id = :%s AND i.view_key = :%s)", src, view))
	}
	rows, err := c.st.R.QueryContext(ctx, `SELECT f.id FROM (`+c.ftsHits(":q", false)+`) AS f
	CROSS JOIN catalog_items i ON i.id = f.id
	WHERE (`+strings.Join(conds, " OR ")+`) AND i.kind IN (`+in+`)`+a.restrictAnd("i")+`
	ORDER BY f.id LIMIT :hits`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// kindArgs binds kinds as :k0, :k1, ... and returns the placeholder list.
func kindArgs(kinds []source.ItemKind, args []any) (string, []any) {
	marks := make([]string, len(kinds))
	for i, k := range kinds {
		name := fmt.Sprintf("k%d", i)
		marks[i] = ":" + name
		args = append(args, sql.Named(name, string(k)))
	}
	return strings.Join(marks, ", "), args
}

// rankedSearchSQL ranks every match, or with ids only those rows.
func (c *Catalog) rankedSearchSQL(a Access, kinds []source.ItemKind, match string, limit int, ids []int64) (string, []any) {
	args := append(accessArgs(a), sql.Named("q", match), sql.Named("lim", limit))
	in, args := kindArgs(kinds, args)
	only := ""
	if ids != nil {
		col := "rowid"
		if c.st.Postgres {
			col = "id"
		}
		only = ` AND ` + col + ` IN (SELECT CAST(value AS BIGINT) FROM json_each(:ids))`
		args = append(args, sql.Named("ids", mustJSON(ids)))
	}
	return accessCTEs + `,
hits (id, rank) AS MATERIALIZED (
	` + c.ftsHits(":q", true) + only + `
)
SELECT ` + itemCols + `
FROM hits h
CROSS JOIN catalog_items i ON i.id = h.id
CROSS JOIN sc isc ON isc.source_id = i.source_id AND isc.view_key = i.view_key
WHERE i.kind IN (` + in + `)
	AND ` + hiddenSQL(a, "isc.pref") + a.restrictAnd("i") + `
ORDER BY h.rank, i.sort_title, i.source_id, i.view_key, i.item_id
LIMIT :lim`, args
}

// broadSearch answers a query with too many matches to rank: titles that
// start with it first (an ordered index range per scope and kind), then
// other matches among ids (the first 4*rankedHits the caller may see,
// scopedHitIDs; unranked, so cheap), A to Z.
func (c *Catalog) broadSearch(ctx context.Context, query string, ids []int64, a Access, kinds []source.ItemKind, limit int) ([]scanned, error) {
	var got []scanned
	if prefix := strings.TrimSpace(sortTitle(query)); prefix != "" {
		q, args := prefixSearchSQL(a, kinds, prefix, limit)
		var err error
		if got, err = c.queryEntries(ctx, q, args); err != nil {
			return nil, err
		}
	}
	if len(got) >= limit {
		return got, nil
	}
	seen := make([]int64, 0, len(got))
	for _, e := range got {
		seen = append(seen, e.rowID)
	}
	args := append(accessArgs(a), sql.Named("lim", limit-len(got)),
		sql.Named("ids", mustJSON(ids)), sql.Named("seen", mustJSON(seen)))
	in, args := kindArgs(kinds, args)
	more, err := c.queryEntries(ctx, accessCTEs+`,
hits (id) AS MATERIALIZED (
	SELECT CAST(value AS BIGINT) FROM json_each(:ids)
)
SELECT `+itemCols+`
FROM hits h
CROSS JOIN catalog_items i ON i.id = h.id
CROSS JOIN sc isc ON isc.source_id = i.source_id AND isc.view_key = i.view_key
WHERE i.kind IN (`+in+`)
	AND i.id NOT IN (SELECT CAST(value AS BIGINT) FROM json_each(:seen))
	AND `+hiddenSQL(a, "isc.pref")+a.restrictAnd("i")+`
ORDER BY i.sort_title, i.source_id, i.view_key, i.item_id
LIMIT :lim`, args)
	return append(got, more...), err
}

// prefixSearchSQL lists titles starting with prefix (as sortTitle has it):
// one ordered index range per scope and kind, merged.
func prefixSearchSQL(a Access, kinds []source.ItemKind, prefix string, limit int) (string, []any) {
	args := append(accessArgs(a), sql.Named("lim", limit), sql.Named("lo", prefix),
		sql.Named("hi", prefix+"\U0010FFFF"))
	var b strings.Builder
	b.WriteString(accessCTEs)
	b.WriteString("\nSELECT * FROM (")
	n := 0
	for si, s := range uniqueScopes(a.Scopes) {
		src, view := fmt.Sprintf("s%d", si), fmt.Sprintf("v%d", si)
		args = append(args, sql.Named(src, s.SourceID), sql.Named(view, s.ViewKey))
		for ki, k := range kinds {
			kind := fmt.Sprintf("k%d_%d", si, ki)
			args = append(args, sql.Named(kind, string(k)))
			if n > 0 {
				b.WriteString("\nUNION ALL ")
			}
			n++
			fmt.Fprintf(&b, `SELECT * FROM (SELECT %s FROM catalog_items i
	WHERE i.source_id = :%[2]s AND i.view_key = :%[3]s AND i.kind = :%[4]s AND i.sort_title >= :lo AND i.sort_title < :hi`,
				itemCols, src, view, kind)
			b.WriteString(a.restrictAnd("i"))
			if deduped(k) {
				b.WriteString("\n\tAND " + hiddenSQL(a, fmt.Sprintf("(SELECT pref FROM sc WHERE source_id = :%s AND view_key = :%s)", src, view)))
			}
			b.WriteString("\n\tORDER BY i.sort_title, i.item_id LIMIT :lim)")
		}
	}
	b.WriteString(")\nORDER BY sort_title, source_id, view_key, item_id LIMIT :lim")
	return b.String(), args
}

// queryEntries runs a query selecting itemCols.
func (c *Catalog) queryEntries(ctx context.Context, q string, args []any) ([]scanned, error) {
	rows, err := c.st.R.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []scanned
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ChannelsNumbered lists the caller's channels numbered n, in number
// order, at most limit (at most MaxSearch): a search for "101" finds channel 101
// whatever its name. Channels are never merged, so every copy is listed.
func (c *Catalog) ChannelsNumbered(ctx context.Context, a Access, n float64, limit int) ([]Entry, error) {
	if n <= 0 {
		return nil, nil
	}
	return c.channelsWhere(ctx, a, uniqueScopes(a.Scopes), limit, func(int) (string, []any) {
		return "i.number = :num", []any{sql.Named("num", n)}
	})
}

// ChannelsByEPG lists the caller's channels whose EPG ID, trimmed and
// lower-cased, is among epgIDs[scope] for their scope (the guide matches
// channels to programs so), in number order, at most limit (at most
// MaxSearch). Scopes the caller can't read are ignored.
func (c *Catalog) ChannelsByEPG(ctx context.Context, a Access, epgIDs map[Scope][]string, limit int) ([]Entry, error) {
	var scopes []Scope
	for _, s := range uniqueScopes(a.Scopes) {
		if len(epgIDs[s]) > 0 {
			scopes = append(scopes, s)
		}
	}
	return c.channelsWhere(ctx, a, scopes, limit, func(si int) (string, []any) {
		name := fmt.Sprintf("e%d", si)
		return "lower(trim(i.epg_id)) IN (SELECT value FROM json_each(:" + name + "))",
			[]any{sql.Named(name, mustJSON(epgIDs[scopes[si]]))}
	})
}

// MaxSportsChannels bounds ChannelsByEPGForSports: the channels showing
// games over the sports view's window can far outnumber a search's.
const MaxSportsChannels = 3000

// ChannelsByEPGForSports is ChannelsByEPG for the sports view, which lists
// every channel showing a game: at most limit, up to MaxSportsChannels.
func (c *Catalog) ChannelsByEPGForSports(ctx context.Context, a Access, epgIDs map[Scope][]string, limit int) ([]Entry, error) {
	var scopes []Scope
	for _, s := range uniqueScopes(a.Scopes) {
		if len(epgIDs[s]) > 0 {
			scopes = append(scopes, s)
		}
	}
	return c.channelsWhereUpTo(ctx, a, scopes, limit, MaxSportsChannels, func(si int) (string, []any) {
		name := fmt.Sprintf("e%d", si)
		return "lower(trim(i.epg_id)) IN (SELECT value FROM json_each(:" + name + "))",
			[]any{sql.Named(name, mustJSON(epgIDs[scopes[si]]))}
	})
}

// channelsWhere lists the channels in scopes that meet cond, a condition
// on row i for the si'th scope with its arguments: one scan of the
// scope's channels by number each, merged.
func (c *Catalog) channelsWhere(ctx context.Context, a Access, scopes []Scope, limit int, cond func(si int) (string, []any)) ([]Entry, error) {
	return c.channelsWhereUpTo(ctx, a, scopes, limit, MaxSearch, cond)
}

// channelsWhereUpTo is channelsWhere with limit capped at most.
func (c *Catalog) channelsWhereUpTo(ctx context.Context, a Access, scopes []Scope, limit, most int, cond func(si int) (string, []any)) ([]Entry, error) {
	if len(scopes) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, most)
	args := append(a.kidsArgs(), sql.Named("lim", limit), sql.Named("kind", string(source.KindChannel)))
	var b strings.Builder
	b.WriteString("SELECT * FROM (")
	for si, s := range scopes {
		src, view := fmt.Sprintf("s%d", si), fmt.Sprintf("v%d", si)
		args = append(args, sql.Named(src, s.SourceID), sql.Named(view, s.ViewKey))
		where, more := cond(si)
		args = append(args, more...)
		if si > 0 {
			b.WriteString("\nUNION ALL ")
		}
		fmt.Fprintf(&b, `SELECT * FROM (SELECT %s FROM catalog_items i INDEXED BY catalog_items_number
	WHERE i.source_id = :%s AND i.view_key = :%s AND i.kind = :kind AND %s%s
	ORDER BY i.number, i.item_id LIMIT :lim)`, itemCols, src, view, where, a.restrictAnd("i"))
	}
	b.WriteString(")\nORDER BY number, source_id, view_key, item_id LIMIT :lim")
	got, err := c.queryEntries(ctx, b.String(), args)
	if err != nil {
		return nil, err
	}
	return entries(got), nil
}
