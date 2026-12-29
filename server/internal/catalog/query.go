package catalog

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Which copy of a film is listed.
//
// Every query starts with two small tables built from the caller's Access:
// sc, the scopes with each one's preference (a lower number wins), and
// prog, the copies the person has progress in. A row is hidden when its
// group has a better copy in the caller's scopes, comparing
//
//	(no progress in it, preference of its scope, remote, source ID, view key)
//
// so the person's own copy in progress wins first, then the preferred
// source, then a local file over a stream the source relays from elsewhere
// (source.Item.Remote: a Gelato copy of a film the household owns, in the
// same Jellyfin or another of equal preference), and the IDs break ties so
// exactly one scope wins. Other copies in the same scope compare equal and
// are all listed (an IPTV source carrying a film in two languages keeps
// both). Only rows with dup = 1 are checked, by
// one index lookup on dedup_key, so a page remains an ordered index scan
// per scope that stops after limit+1 visible rows: dedup never breaks
// keyset pagination, because whether a row is hidden depends only on the
// data, not on the page.
const accessCTEs = `WITH sc (source_id, view_key, pref) AS MATERIALIZED (
	SELECT s.value ->> 0, s.value ->> 1,
		COALESCE((SELECT min(p.key) FROM json_each(:prefer) p WHERE p.value = v.source_kind),
			1000 + CASE WHEN v.per_user = 1 THEN 0 ELSE 1 END)
	FROM json_each(:scopes) s
	LEFT JOIN catalog_views v ON v.source_id = s.value ->> 0 AND v.view_key = s.value ->> 1
),
prog (source_id, item_id) AS MATERIALIZED (
	SELECT value ->> 0, value ->> 1 FROM json_each(:progress)
)`

// hiddenSQL is the condition that row i, whose scope's preference is the
// SQL expression ipref, has no better copy in the caller's scopes.
//
// With a kids profile only the copies the person may see count: a better
// copy they can't see doesn't hide the one they can.
func hiddenSQL(a Access, ipref string) string {
	return `NOT (i.dup = 1 AND EXISTS (
		SELECT 1 FROM catalog_items o JOIN sc osc ON osc.source_id = o.source_id AND osc.view_key = o.view_key
		WHERE o.dup = 1 AND o.dedup_key = i.dedup_key AND o.id <> i.id` + a.restrictAnd("o") + `
		AND (NOT EXISTS (SELECT 1 FROM prog p WHERE p.source_id = o.source_id AND p.item_id = o.item_id),
				osc.pref, o.remote, o.source_id, o.view_key)
			< (NOT EXISTS (SELECT 1 FROM prog p WHERE p.source_id = i.source_id AND p.item_id = i.item_id),
				` + ipref + `, i.remote, i.source_id, i.view_key)))`
}

// itemCols are the columns scanEntry reads, in order.
const itemCols = `i.id, i.source_id, i.view_key, i.item_id, i.kind, i.title, i.sort_title, i.year, i.category,
	i.number, i.image, i.rating, i.genres, i.added, i.parent_id, i.epg_id, i.tmdb, i.imdb, i.tvdb,
	i.indexed_at, i.dedup_key, i.dup, i.catchup_days, i.ratings, i.remote, i.content_rating`

// scanned is an entry with what the query side needs besides.
type scanned struct {
	Entry
	rowID     int64
	sortTitle string
	dedupKey  string
	dup       bool
}

func scanEntry(rows interface{ Scan(...any) error }, extra ...any) (scanned, error) {
	var e scanned
	var added, indexed int64
	var kind, genres, ratings string
	var ids [len(providers)]string
	dest := []any{&e.rowID, &e.Key.SourceID, &e.Key.ViewKey, &e.Key.ItemID, &kind, &e.Title, &e.sortTitle, &e.Year,
		&e.Category, &e.Number, &e.Image, &e.Rating, &genres, &added, &e.ParentID, &e.EPGID,
		&ids[0], &ids[1], &ids[2], &indexed, &e.dedupKey, &e.dup, &e.CatchupDays, &ratings, &e.Remote, &e.ContentRating}
	if err := rows.Scan(append(dest, extra...)...); err != nil {
		return e, err
	}
	e.ID = e.Key.ItemID
	e.Kind = source.ItemKind(kind)
	e.Added = fromUnix(added)
	e.IndexedAt = fromUnix(indexed)
	e.Ratings = parseRatings(ratings)
	if genres != "[]" {
		json.Unmarshal([]byte(genres), &e.Genres)
	}
	for p, v := range ids {
		if v != "" {
			if e.ProviderIDs == nil {
				e.ProviderIDs = source.ProviderIDs{}
			}
			e.ProviderIDs[providers[p]] = v
		}
	}
	return e, nil
}

// accessArgs are the named arguments accessCTEs needs, and the kids
// profile's when there is one (every query that takes them filters by it:
// Access.restrictAnd).
func accessArgs(a Access) []any {
	scopes := make([][2]string, 0, len(a.Scopes))
	for _, s := range uniqueScopes(a.Scopes) {
		scopes = append(scopes, [2]string{s.SourceID, s.ViewKey})
	}
	prog := make([][2]string, 0, len(a.Progress))
	for _, r := range a.Progress {
		prog = append(prog, [2]string{r.Source, r.Item})
	}
	prefer := a.Prefer
	if prefer == nil {
		prefer = []string{}
	}
	return append([]any{
		sql.Named("scopes", mustJSON(scopes)),
		sql.Named("prefer", mustJSON(prefer)),
		sql.Named("progress", mustJSON(prog)),
	}, a.kidsArgs()...)
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func uniqueScopes(in []Scope) []Scope {
	seen := map[Scope]bool{}
	out := make([]Scope, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// Sort is a list order.
type Sort string

const (
	SortTitle  Sort = "title"  // A to Z, ignoring a leading article; the default
	SortAdded  Sort = "added"  // newest first
	SortYear   Sort = "year"   // newest first
	SortRating Sort = "rating" // highest first
	SortNumber Sort = "number" // channel number; the default for channels
)

type sortSpec struct {
	col string
	asc bool
	str bool // the sort value is text
}

var sorts = map[Sort]sortSpec{
	SortTitle:  {"sort_title", true, true},
	SortAdded:  {"added", false, false},
	SortYear:   {"year", false, false},
	SortRating: {"rating", false, false},
	SortNumber: {"number", true, false},
}

// CategoryRef names a category: categories belong to one source. An
// empty SourceID names the category in every scope: a lineup group,
// which spans sources.
type CategoryRef struct {
	SourceID string
	ID       string
}

// ListOptions are a list query's filters and paging.
type ListOptions struct {
	Access
	// Category, if set, lists only that category, from that source's
	// scopes. Within a category nothing is hidden as a duplicate (the
	// person is browsing that source); AlsoIn still names other copies.
	Category CategoryRef
	// Genre, if set, lists only items with that genre (exact name).
	Genre string
	// Genres, if set, lists only items with every one of these genres too.
	Genres []string
	// YearFrom and YearTo, if set, list only items whose year is known and
	// within them (inclusive): a decade, say.
	YearFrom, YearTo int
	// MinRating, if set, lists only items rated at least that.
	MinRating float64
	// Remote, if set, lists only items whose Remote is *Remote: true for
	// the streams a media library relays from elsewhere (STRM files),
	// false for its own files and everything else.
	Remote *bool
	// Exclude leaves out these copies and, for a film or series, every
	// other copy of the same title in the caller's scopes: what the person
	// has watched, say.
	Exclude []source.Ref
	// Only, if set, lists only these copies (a collection's items, say),
	// each still hidden behind a better copy of its title and subject to
	// everything else here.
	Only []source.Ref
	Sort Sort
	// Cursor is Page.Next from the previous page, or empty for the first.
	Cursor string
	// Limit is the page size: default 50, at most 500.
	Limit int
}

// Page is one page of a list.
type Page struct {
	Items []Entry
	// Next is the cursor for the following page; empty on the last.
	Next string
}

// Movies lists films; see List.
func (c *Catalog) Movies(ctx context.Context, o ListOptions) (Page, error) {
	return c.List(ctx, source.KindMovie, o)
}

// Series lists series; see List.
func (c *Catalog) Series(ctx context.Context, o ListOptions) (Page, error) {
	return c.List(ctx, source.KindSeries, o)
}

// Channels lists channels; see List. Channels are never merged.
func (c *Catalog) Channels(ctx context.Context, o ListOptions) (Page, error) {
	if o.Sort == "" {
		o.Sort = SortNumber
	}
	return c.List(ctx, source.KindChannel, o)
}

// List returns a page of one kind of item from the caller's scopes. Films
// and series in several scopes are listed once (see Access.Prefer and
// Access.Progress), with the other copies in AlsoIn. Pages are ordered by
// the sort, then source, view and item ID, so paging is stable with ties.
func (c *Catalog) List(ctx context.Context, kind source.ItemKind, o ListOptions) (Page, error) {
	if o.Sort == "" {
		o.Sort = SortTitle
	}
	spec, ok := sorts[o.Sort]
	if !ok {
		return Page{}, fmt.Errorf("catalog: unknown sort %q", o.Sort)
	}
	limit := o.Limit
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 500)
	var cur *cursor
	if o.Cursor != "" {
		cr, err := decodeCursor(o.Cursor, o.Sort, spec)
		if err != nil {
			return Page{}, err
		}
		cur = &cr
	}
	scopes := uniqueScopes(o.Scopes)
	if o.Category != (CategoryRef{}) && o.Category.SourceID != "" {
		var in []Scope
		for _, s := range scopes {
			if s.SourceID == o.Category.SourceID {
				in = append(in, s)
			}
		}
		scopes = in
	}
	if len(scopes) == 0 {
		return Page{}, nil
	}
	q, args := listSQL(kind, o, spec, scopes, cur, limit)
	rows, err := c.st.R.QueryContext(ctx, q, args...)
	if err != nil {
		return Page{}, err
	}
	var got []scanned
	for rows.Next() {
		e, err := scanEntry(rows, new(any))
		if err != nil {
			rows.Close()
			return Page{}, err
		}
		got = append(got, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Page{}, err
	}
	var p Page
	if len(got) > limit {
		got = got[:limit]
		p.Next = encodeCursor(o.Sort, spec, got[limit-1])
	}
	if err := c.fillAlsoIn(ctx, o.Access, got); err != nil {
		return Page{}, err
	}
	p.Items = entries(got)
	return p, nil
}

// listSQL builds a list query: one ordered, limited index scan per scope,
// merged and cut to limit+1 rows.
func listSQL(kind source.ItemKind, o ListOptions, spec sortSpec, scopes []Scope, cur *cursor, limit int) (string, []any) {
	dir, after := "DESC", "<"
	if spec.asc {
		dir, after = "ASC", ">"
	}
	args := append(accessArgs(o.Access), sql.Named("kind", string(kind)), sql.Named("lim", limit+1))
	if cur != nil {
		args = append(args, sql.Named("cv", cur.V), sql.Named("cid", cur.ID))
	}
	dedup := deduped(kind) && o.Category == (CategoryRef{})
	if o.Category != (CategoryRef{}) {
		args = append(args, sql.Named("cat", o.Category.ID))
	}
	if o.Genre != "" {
		args = append(args, sql.Named("genre", o.Genre))
	}
	if len(o.Genres) > 0 {
		args = append(args, sql.Named("genres", mustJSON(o.Genres)), sql.Named("ngenres", len(o.Genres)))
	}
	if o.YearFrom > 0 || o.YearTo > 0 {
		args = append(args, sql.Named("yfrom", max(o.YearFrom, 1)), sql.Named("yto", yearTo(o.YearTo)))
	}
	if o.MinRating > 0 {
		args = append(args, sql.Named("minrating", o.MinRating))
	}
	if o.Remote != nil {
		args = append(args, sql.Named("remote", *o.Remote))
	}
	if len(o.Only) > 0 {
		args = append(args, sql.Named("only", refsJSON(o.Only)))
	}
	var b strings.Builder
	b.WriteString(accessCTEs)
	if len(o.Exclude) > 0 {
		b.WriteString(",\n" + excludeCTE)
		args = append(args, sql.Named("exclude", refsJSON(o.Exclude)))
	}
	b.WriteString("\nSELECT * FROM (")
	for n, s := range scopes {
		if n > 0 {
			b.WriteString("\nUNION ALL ")
		}
		src, view := fmt.Sprintf("s%d", n), fmt.Sprintf("v%d", n)
		args = append(args, sql.Named(src, s.SourceID), sql.Named(view, s.ViewKey))
		// A category is a small part of a slice: read it whole and sort,
		// rather than walk the sort's index past everything else.
		hint := ""
		if o.Category != (CategoryRef{}) {
			hint = " INDEXED BY catalog_items_category"
		}
		fmt.Fprintf(&b, "SELECT * FROM (SELECT %s, i.%s AS sv FROM catalog_items i%s\n\tWHERE i.source_id = :%s AND i.view_key = :%s AND i.kind = :kind",
			itemCols, spec.col, hint, src, view)
		if o.Category != (CategoryRef{}) {
			b.WriteString(" AND i.category = :cat")
		}
		if o.Genre != "" {
			b.WriteString(" AND EXISTS (SELECT 1 FROM json_each(i.genres) g WHERE g.value = :genre)")
		}
		if len(o.Genres) > 0 {
			b.WriteString(" AND (SELECT count(DISTINCT g.value) FROM json_each(i.genres) g WHERE g.value IN (SELECT value FROM json_each(:genres))) = :ngenres")
		}
		if o.YearFrom > 0 || o.YearTo > 0 {
			b.WriteString(" AND i.year BETWEEN :yfrom AND :yto")
		}
		if o.MinRating > 0 {
			b.WriteString(" AND i.rating >= :minrating")
		}
		if o.Remote != nil {
			b.WriteString(" AND i.remote = :remote")
		}
		if len(o.Only) > 0 {
			fmt.Fprintf(&b, " AND i.item_id IN (SELECT o.value ->> 1 FROM json_each(:only) o WHERE o.value ->> 0 = :%s)", src)
		}
		b.WriteString(o.restrictAnd("i"))
		if len(o.Exclude) > 0 {
			b.WriteString(" AND " + notExcludedSQL)
		}
		if cur != nil {
			// Rows after the cursor in (sort value, source, view, item)
			// order; within this arm source and view are fixed.
			cmp := compareScope(s, Scope{cur.Src, cur.View})
			armAfter := (cmp > 0) == spec.asc
			switch {
			case cmp == 0:
				fmt.Fprintf(&b, " AND (i.%s, i.item_id) %s (:cv, :cid)", spec.col, after)
			case armAfter:
				fmt.Fprintf(&b, " AND i.%s %s= :cv", spec.col, after)
			default:
				fmt.Fprintf(&b, " AND i.%s %s :cv", spec.col, after)
			}
		}
		if dedup {
			b.WriteString("\n\tAND " + hiddenSQL(o.Access, fmt.Sprintf("(SELECT pref FROM sc WHERE source_id = :%s AND view_key = :%s)", src, view)))
		}
		fmt.Fprintf(&b, "\n\tORDER BY i.%s %s, i.item_id %s LIMIT :lim)", spec.col, dir, dir)
	}
	fmt.Fprintf(&b, ")\nORDER BY sv %[1]s, source_id %[1]s, view_key %[1]s, item_id %[1]s LIMIT :lim", dir)
	return b.String(), args
}

// excludeCTE is ex, the indexed copies ListOptions.Exclude names in the
// caller's scopes, with their dedup groups.
const excludeCTE = `ex (id, dedup_key, dup) AS MATERIALIZED (
	SELECT x.id, x.dedup_key, x.dup FROM json_each(:exclude) e
	CROSS JOIN sc ON sc.source_id = e.value ->> 0
	CROSS JOIN catalog_items x ON x.source_id = sc.source_id AND x.view_key = sc.view_key AND x.item_id = e.value ->> 1
)`

// notExcludedSQL is the condition that row i is neither a copy in ex nor
// another copy of one of its titles.
const notExcludedSQL = `NOT (i.id IN (SELECT id FROM ex) OR (i.dup = 1 AND i.dedup_key IN (SELECT dedup_key FROM ex WHERE dup = 1)))`

func refsJSON(refs []source.Ref) string {
	out := make([][2]string, len(refs))
	for i, r := range refs {
		out[i] = [2]string{r.Source, r.Item}
	}
	return mustJSON(out)
}

// yearTo is an inclusive upper year bound, unbounded when 0.
func yearTo(y int) int {
	if y <= 0 {
		return 1 << 30
	}
	return y
}

func compareScope(a, b Scope) int {
	switch {
	case a == b:
		return 0
	case a.SourceID < b.SourceID, a.SourceID == b.SourceID && a.ViewKey < b.ViewKey:
		return -1
	}
	return 1
}

// fillAlsoIn sets AlsoIn on the entries that have other copies.
func (c *Catalog) fillAlsoIn(ctx context.Context, a Access, es []scanned) error {
	var keys []string
	seen := map[string]bool{}
	for _, e := range es {
		if e.dup && !seen[e.dedupKey] {
			seen[e.dedupKey] = true
			keys = append(keys, e.dedupKey)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	args := append(accessArgs(a), sql.Named("keys", mustJSON(keys)))
	rows, err := c.st.R.QueryContext(ctx, accessCTEs+`
		SELECT o.dedup_key, o.source_id, o.view_key, o.item_id
		FROM json_each(:keys) k
		CROSS JOIN catalog_items o ON o.dedup_key = k.value AND o.dup = 1
		CROSS JOIN sc ON sc.source_id = o.source_id AND sc.view_key = o.view_key
		WHERE true`+a.restrictAnd("o")+`
		ORDER BY o.dedup_key,
			NOT EXISTS (SELECT 1 FROM prog p WHERE p.source_id = o.source_id AND p.item_id = o.item_id),
			sc.pref, o.remote, o.source_id, o.view_key, o.item_id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	copies := map[string][]ItemKey{}
	for rows.Next() {
		var key string
		var k ItemKey
		if err := rows.Scan(&key, &k.SourceID, &k.ViewKey, &k.ItemID); err != nil {
			return err
		}
		copies[key] = append(copies[key], k)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range es {
		if !es[i].dup {
			continue
		}
		for _, k := range copies[es[i].dedupKey] {
			if k != es[i].Key {
				es[i].AlsoIn = append(es[i].AlsoIn, k)
			}
		}
	}
	return nil
}

func entries(ss []scanned) []Entry {
	out := make([]Entry, len(ss))
	for i, s := range ss {
		out[i] = s.Entry
	}
	return out
}

// Get returns one indexed item, with the other copies in the caller's
// scopes. It returns ErrNotFound if the item isn't indexed or its scope
// isn't among a.Scopes.
func (c *Catalog) Get(ctx context.Context, a Access, key ItemKey) (Entry, error) {
	allowed := false
	for _, s := range a.Scopes {
		allowed = allowed || s == key.Scope()
	}
	if !allowed {
		return Entry{}, ErrNotFound
	}
	// A forbidden item is as good as missing.
	row := c.st.R.QueryRowContext(ctx, `SELECT `+itemCols+` FROM catalog_items i
		WHERE i.source_id = :src AND i.view_key = :view AND i.item_id = :item`+a.restrictAnd("i"),
		append(a.kidsArgs(), sql.Named("src", key.SourceID), sql.Named("view", key.ViewKey), sql.Named("item", key.ItemID))...)
	e, err := scanEntry(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, ErrNotFound
	}
	if err != nil {
		return Entry{}, err
	}
	es := []scanned{e}
	if err := c.fillAlsoIn(ctx, a, es); err != nil {
		return Entry{}, err
	}
	return es[0].Entry, nil
}

// HasCopy reports whether the caller's scopes hold a film or series of
// kind with the same provider IDs as ids, matched as dedup groups are (see
// group.go): on the first of TMDB, IMDb and TVDB that both have an ID for.
// Without provider IDs nothing matches.
func (c *Catalog) HasCopy(ctx context.Context, a Access, kind source.ItemKind, ids source.ProviderIDs) (bool, error) {
	args, ok := copyArgs(a, kind, ids)
	if !ok {
		return false, nil
	}
	var n int
	err := c.st.R.QueryRowContext(ctx, accessCTEs+`
		SELECT EXISTS (SELECT 1 FROM catalog_items i JOIN sc ON sc.source_id = i.source_id AND sc.view_key = i.view_key
		WHERE i.kind = :kind AND `+copyCond+a.restrictAnd("i")+`)`, args...).Scan(&n)
	return n == 1, err
}

// HasTitle reports whether the caller's scopes hold a film or series of
// kind with the same title and year as title and year, compared as the
// dedup groups' title fallback compares them (TitleKey). A year is
// required on both sides: with no year (the item's, or one in its title)
// nothing matches, on either side. It is one lookup on the index's
// per-view year index; the rows of that year are compared here.
func (c *Catalog) HasTitle(ctx context.Context, a Access, kind source.ItemKind, title string, year int) (bool, error) {
	want, ok := titleKey(title, year)
	if !ok || !deduped(kind) {
		return false, nil
	}
	_, ys, _ := strings.Cut(want, "|")
	y, _ := strconv.Atoi(ys)
	rows, err := c.st.R.QueryContext(ctx, hasTitleSQL+a.restrictAnd("i"), append(accessArgs(a), sql.Named("kind", string(kind)),
		sql.Named("year", y), sql.Named("inTitle", "%("+ys+")%"))...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		var yr int
		if err := rows.Scan(&t, &yr); err != nil {
			return false, err
		}
		if k, ok := titleKey(t, yr); ok && k == want {
			return true, nil
		}
	}
	return false, rows.Err()
}

// hasTitleSQL lists the caller's films or series of :kind from :year, and
// those with no year of their own that may have it in their title.
const hasTitleSQL = accessCTEs + `
	SELECT i.title, i.year FROM catalog_items i JOIN sc ON sc.source_id = i.source_id AND sc.view_key = i.view_key
	WHERE i.kind = :kind AND i.year IN (:year, 0) AND (i.year = :year OR i.title LIKE :inTitle)`

// TitleKey is a film's or series' title and year as dedup groups compare
// them when a copy has no provider IDs: case, punctuation, an "XX - "
// country prefix and a trailing "(YYYY)" ignored. The year is year, else
// the one in the title; with neither, ok is false and nothing matches it.
func TitleKey(title string, year int) (key string, ok bool) { return titleKey(title, year) }

// Copy returns the film or series HasCopy would find, as the caller's
// listings show it: the copy dedup lists, with its other copies. It
// returns ErrNotFound when there is none.
func (c *Catalog) Copy(ctx context.Context, a Access, kind source.ItemKind, ids source.ProviderIDs) (Entry, error) {
	args, ok := copyArgs(a, kind, ids)
	if !ok {
		return Entry{}, ErrNotFound
	}
	// The copy that matches may be hidden behind a better one of its
	// group, whose own IDs need not match: the group's visible copy is
	// the answer.
	got, err := c.queryEntries(ctx, accessCTEs+`,
		m (id, dedup_key, dup) AS MATERIALIZED (
			SELECT i.id, i.dedup_key, i.dup FROM catalog_items i JOIN sc ON sc.source_id = i.source_id AND sc.view_key = i.view_key
			WHERE i.kind = :kind AND `+copyCond+a.restrictAnd("i")+`
		)
		SELECT `+itemCols+` FROM catalog_items i JOIN sc isc ON isc.source_id = i.source_id AND isc.view_key = i.view_key
		WHERE i.kind = :kind AND (i.id IN (SELECT id FROM m) OR (i.dup = 1 AND i.dedup_key IN (SELECT dedup_key FROM m WHERE dup = 1)))
			AND `+hiddenSQL(a, "isc.pref")+a.restrictAnd("i")+`
		ORDER BY isc.pref, i.remote, i.source_id, i.view_key, i.item_id LIMIT 1`, args)
	if err != nil {
		return Entry{}, err
	}
	if len(got) == 0 {
		return Entry{}, ErrNotFound
	}
	if err := c.fillAlsoIn(ctx, a, got); err != nil {
		return Entry{}, err
	}
	return got[0].Entry, nil
}

// copyCond matches row i's provider IDs against copyArgs' as dedup groups
// do.
const copyCond = `(
	(:tmdb <> '' AND i.tmdb = :tmdb)
	OR (:imdb <> '' AND i.imdb = :imdb AND (:tmdb = '' OR i.tmdb = ''))
	OR (:tvdb <> '' AND i.tvdb = :tvdb AND (:tmdb = '' OR i.tmdb = '') AND (:imdb = '' OR i.imdb = '')))`

// copyArgs are the named arguments of a query for copies of kind with
// ids; ok is false when nothing could match.
func copyArgs(a Access, kind source.ItemKind, ids source.ProviderIDs) (args []any, ok bool) {
	var v [len(providers)]string
	for p, name := range providers {
		v[p] = normalizeID(name, ids[name])
	}
	if v == [len(providers)]string{} || !deduped(kind) {
		return nil, false
	}
	return append(accessArgs(a), sql.Named("kind", string(kind)),
		sql.Named("tmdb", v[0]), sql.Named("imdb", v[1]), sql.Named("tvdb", v[2])), true
}

// Category is one category in a scope.
type Category struct {
	SourceID string
	ViewKey  string
	ID       string
	Kind     source.ItemKind
	Name     string
	// Items is how many items of the view are in it.
	Items int
}

// Categories lists the categories of kind (all kinds if empty) in the
// given scopes, in the order of scopes and then the source's own order.
func (c *Catalog) Categories(ctx context.Context, scopes []Scope, kind source.ItemKind) ([]Category, error) {
	scopes = uniqueScopes(scopes)
	if len(scopes) == 0 {
		return nil, nil
	}
	pairs := make([][2]string, len(scopes))
	for i, s := range scopes {
		pairs[i] = [2]string{s.SourceID, s.ViewKey}
	}
	rows, err := c.st.R.QueryContext(ctx, `SELECT c.source_id, c.view_key, c.category_id, c.kind, c.name, c.items
		FROM json_each(?) s JOIN catalog_categories c ON c.source_id = s.value ->> 0 AND c.view_key = s.value ->> 1
		WHERE ? = '' OR c.kind = ?
		ORDER BY s.key, c.kind, c.position`, mustJSON(pairs), string(kind), string(kind))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Category
	for rows.Next() {
		var ct Category
		var k string
		if err := rows.Scan(&ct.SourceID, &ct.ViewKey, &ct.ID, &k, &ct.Name, &ct.Items); err != nil {
			return nil, err
		}
		ct.Kind = source.ItemKind(k)
		out = append(out, ct)
	}
	return out, rows.Err()
}

// Genre is a genre and how many items of a kind carry it.
type Genre struct {
	Name  string
	Items int
}

// Genres counts the genres of one kind (a film or series) in the caller's
// scopes, most common first, at most limit of them. A film in several
// scopes counts once, as List would list it.
func (c *Catalog) Genres(ctx context.Context, a Access, kind source.ItemKind, limit int) ([]Genre, error) {
	return c.GenresOf(ctx, a, kind, limit, nil)
}

// GenresOf is Genres counting only items whose Remote is *remote, when
// remote isn't nil (see ListOptions.Remote).
func (c *Catalog) GenresOf(ctx context.Context, a Access, kind source.ItemKind, limit int, remote *bool) ([]Genre, error) {
	scopes := uniqueScopes(a.Scopes)
	if len(scopes) == 0 {
		return nil, nil
	}
	args := append(accessArgs(a), sql.Named("kind", string(kind)), sql.Named("lim", limit))
	var b strings.Builder
	b.WriteString(accessCTEs)
	b.WriteString("\nSELECT g.value, count(*) AS n FROM catalog_items i JOIN sc ON sc.source_id = i.source_id AND sc.view_key = i.view_key,\n\tjson_each(i.genres) g\n\tWHERE i.kind = :kind")
	if remote != nil {
		args = append(args, sql.Named("remote", *remote))
		b.WriteString(" AND i.remote = :remote")
	}
	if deduped(kind) {
		b.WriteString(" AND " + hiddenSQL(a, "sc.pref"))
	}
	b.WriteString(a.restrictAnd("i"))
	b.WriteString("\n\tGROUP BY g.value ORDER BY n DESC, g.value LIMIT :lim")
	rows, err := c.st.R.QueryContext(ctx, b.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Genre
	for rows.Next() {
		var g Genre
		if err := rows.Scan(&g.Name, &g.Items); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// cursor is a position in a list: the last row's sort value and key.
type cursor struct {
	S    Sort   `json:"s"`
	V    any    `json:"v"`
	Src  string `json:"src"`
	View string `json:"view"`
	ID   string `json:"id"`
}

func encodeCursor(s Sort, spec sortSpec, e scanned) string {
	c := cursor{S: s, Src: e.Key.SourceID, View: e.Key.ViewKey, ID: e.Key.ItemID}
	switch spec.col {
	case "sort_title":
		c.V = e.sortTitle
	case "added":
		c.V = unix(e.Added)
	case "year":
		c.V = e.Year
	case "rating":
		c.V = e.Rating
	case "number":
		c.V = e.Number
	}
	return base64.RawURLEncoding.EncodeToString([]byte(mustJSON(c)))
}

func decodeCursor(s string, sort Sort, spec sortSpec) (cursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return cursor{}, ErrBadCursor
	}
	var c cursor
	if err := json.Unmarshal(b, &c); err != nil || c.S != sort || c.Src == "" || c.ID == "" {
		return cursor{}, ErrBadCursor
	}
	switch c.V.(type) {
	case string:
		if !spec.str {
			return cursor{}, ErrBadCursor
		}
	case float64:
		if spec.str {
			return cursor{}, ErrBadCursor
		}
	default:
		return cursor{}, ErrBadCursor
	}
	return c, nil
}

// Titled is one indexed film or series with a poster, as Titles lists it.
type Titled struct {
	Key    ItemKey
	Kind   source.ItemKind
	Title  string
	Year   int
	Image  string
	Remote bool
}

// Titles lists every indexed film and series that has a poster, in every
// scope, at most limit of them, for matching titles from elsewhere (the
// guide's artwork): the caller checks each one's scope against who asks.
func (c *Catalog) Titles(ctx context.Context, limit int) ([]Titled, error) {
	rows, err := c.st.R.QueryContext(ctx, `SELECT source_id, view_key, item_id, kind, title, year, image, remote
		FROM catalog_items WHERE kind IN (?, ?) AND image <> '' LIMIT ?`,
		string(source.KindMovie), string(source.KindSeries), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Titled
	for rows.Next() {
		var t Titled
		var kind string
		if err := rows.Scan(&t.Key.SourceID, &t.Key.ViewKey, &t.Key.ItemID, &kind, &t.Title, &t.Year, &t.Image, &t.Remote); err != nil {
			return nil, err
		}
		t.Kind = source.ItemKind(kind)
		out = append(out, t)
	}
	return out, rows.Err()
}

// ChannelLabels returns channel titles and images for a recording list.
// The caller's scopes and content restrictions apply as they do in Get.
func (c *Catalog) ChannelLabels(ctx context.Context, a Access, keys map[ItemKey]bool) (map[ItemKey]source.Item, error) {
	allowed := map[Scope]bool{}
	for _, sc := range a.Scopes {
		allowed[sc] = true
	}
	var pairs [][3]string
	for k := range keys {
		if allowed[k.Scope()] {
			pairs = append(pairs, [3]string{k.SourceID, k.ViewKey, k.ItemID})
		}
	}
	if len(pairs) == 0 {
		return nil, nil
	}
	rows, err := c.st.R.QueryContext(ctx, `SELECT i.source_id,i.view_key,i.item_id,i.title,i.image
 FROM json_each(:pairs) k JOIN catalog_items i ON i.source_id=k.value ->> 0
 AND i.view_key=k.value ->> 1 AND i.item_id=k.value ->> 2
 WHERE i.kind='channel'`+a.restrictAnd("i"), append(a.kidsArgs(), sql.Named("pairs", mustJSON(pairs)))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[ItemKey]source.Item, len(pairs))
	for rows.Next() {
		var k ItemKey
		var it source.Item
		if err := rows.Scan(&k.SourceID, &k.ViewKey, &k.ItemID, &it.Title, &it.Image); err != nil {
			return nil, err
		}
		out[k] = it
	}
	return out, rows.Err()
}
