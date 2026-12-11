package catalog

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// keepRuns is how many runs per slice catalog_runs keeps.
const keepRuns = 20

// listKinds maps the capabilities a source declares to the kinds the index
// asks its Lister for. A source with no Lister (AIOStreams, whose catalogs
// are unbounded) lists nothing: its items are found by search and on Home.
func listKinds(s source.Source) []source.ItemKind {
	if _, ok := s.(source.Lister); !ok {
		return nil
	}
	var kinds []source.ItemKind
	for _, c := range []struct {
		cap  source.Capability
		kind source.ItemKind
	}{
		{source.Live, source.KindChannel},
		{source.Movies, source.KindMovie},
		{source.Series, source.KindSeries},
	} {
		if source.Has(s, c.cap) {
			kinds = append(kinds, c.kind)
		}
	}
	return kinds
}

// deduped reports whether copies of this kind are merged across sources.
func deduped(k source.ItemKind) bool { return k == source.KindMovie || k == source.KindSeries }

// Index re-indexes src for each view and drops the source's other views.
// Each view is listed from the source first, then written in one
// transaction that changes only what differs from the stored index (a large
// first index of an empty view goes in batches instead; see bulkRows). When
// listing or writing a view fails, that view keeps its previous index and
// the run records the error; the other views still go ahead. A shared
// source with no views is indexed as view ""; a per-user source with no
// views loses its index.
func (c *Catalog) Index(ctx context.Context, src source.Source, views []View) error {
	if src.Identity() == source.Shared {
		if len(views) == 0 {
			views = []View{{}}
		}
		for _, v := range views {
			if v.Key != "" {
				return fmt.Errorf("catalog: shared source %s has a view %q; shared sources have only view \"\"", src.ID(), v.Key)
			}
		}
	}
	var errs []error
	keep := map[string]bool{}
	for _, v := range views {
		if keep[v.Key] {
			continue
		}
		keep[v.Key] = true
		if err := c.indexView(ctx, src, v); err != nil {
			errs = append(errs, fmt.Errorf("source %s view %q: %w", src.ID(), v.Key, err))
		}
	}
	if err := c.dropViews(ctx, src.ID(), keep); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Drop removes a source's whole index, for a source that was disabled.
// (Deleting the source from the sources table drops it too.)
func (c *Catalog) Drop(ctx context.Context, sourceID string) error {
	return c.dropViews(ctx, sourceID, nil)
}

func (c *Catalog) dropViews(ctx context.Context, sourceID string, keep map[string]bool) error {
	rows, err := c.st.R.QueryContext(ctx, `SELECT view_key FROM catalog_views WHERE source_id = ?`, sourceID)
	if err != nil {
		return err
	}
	var drop []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return err
		}
		if !keep[k] {
			drop = append(drop, k)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(drop) == 0 {
		return err
	}
	c.write.Lock()
	defer c.write.Unlock()
	return c.st.Tx(ctx, func(tx *sql.Tx) error {
		for _, k := range drop {
			if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_views WHERE source_id = ? AND view_key = ?`, sourceID, k); err != nil {
				return err
			}
		}
		// Copies that were grouped with the dropped ones keep a dup flag
		// until the next index run regroups them; a stale flag only costs
		// a lookup.
		return nil
	})
}

// indexView lists one view and writes it, recording the run.
func (c *Catalog) indexView(ctx context.Context, src source.Source, v View) error {
	started := c.now()
	n, changed, err := c.refresh(ctx, src, v)
	if err != nil {
		c.log.Warn("catalog index failed", "source", src.ID(), "view", v.Key, "error", Redact(err.Error()))
	} else {
		c.log.Info("catalog indexed", "source", src.ID(), "view", v.Key, "items", n, "changed", changed,
			"duration_ms", c.now().Sub(started).Milliseconds())
	}
	if rerr := c.recordRun(context.WithoutCancel(ctx), src.ID(), v.Key, started, n, changed, err); rerr != nil {
		return errors.Join(err, rerr)
	}
	return err
}

func (c *Catalog) refresh(ctx context.Context, src source.Source, v View) (items, changed int, err error) {
	kinds := listKinds(src)
	var cat source.Catalog
	if len(kinds) > 0 {
		l, ok := src.(source.Lister)
		if !ok {
			return 0, 0, fmt.Errorf("source declares %v but has no Lister", kinds)
		}
		if cat, err = l.List(ctx, v.Viewer, kinds); err != nil {
			return 0, 0, err
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	now := c.now()
	s := slice{src: src, view: v.Key, at: unix(now)}
	rows := buildRows(Scope{src.ID(), v.Key}, cat.Items, kinds, s.at)
	cats := buildCategories(cat.Categories, rows)
	// Channels go through the lineup (lineup.go): kept as the source sent
	// them, and written to catalog_items as viewers should see them.
	for _, r := range rows {
		if r.kind == source.KindChannel {
			s.chans = append(s.chans, r)
		} else {
			s.rows = append(s.rows, r)
		}
	}
	for _, ct := range cats {
		if ct.kind == source.KindChannel {
			s.chanCats = append(s.chanCats, ct)
		} else {
			s.cats = append(s.cats, ct)
		}
	}

	c.write.Lock()
	defer c.write.Unlock()
	if m, ok := src.(source.ItemMover); ok && len(s.chans) > 0 {
		if err := c.moveItems(ctx, src, m); err != nil {
			return 0, 0, err
		}
	}
	if changed, err = c.write1(ctx, &s); err != nil {
		return 0, 0, err
	}
	return len(s.rows) + len(s.chans), changed, nil
}

// row is one catalog_items row to write.
type row struct {
	key       ItemKey
	kind      source.ItemKind
	title     string
	sortTitle string
	year      int
	category  string
	number    float64
	image     string
	rating    float64
	genres    string
	added     int64
	parentID  string
	epgID     string
	catchup   int // days
	remote    bool
	ratings   string // ratingsJSON
	// contentRating is the source's age rating; the row also stores its
	// ContentAge.
	contentRating string
	ids           [len(providers)]string
	hash          int64
	// Set by grouping.
	dedupKey string
	dup      bool
}

// buildRows turns a source's items into rows, keeping only the kinds asked
// for and the first of any repeated ID.
func buildRows(sc Scope, items []source.Item, kinds []source.ItemKind, at int64) []*row {
	want := map[source.ItemKind]bool{}
	for _, k := range kinds {
		want[k] = true
	}
	seen := make(map[string]bool, len(items))
	rows := make([]*row, 0, len(items))
	rated := ratedParents(items)
	for _, it := range items {
		if it.ID == "" || !want[it.Kind] || seen[it.ID] {
			continue
		}
		seen[it.ID] = true
		r := &row{
			key:       ItemKey{sc.SourceID, sc.ViewKey, it.ID},
			kind:      it.Kind,
			title:     it.Title,
			sortTitle: sortTitle(it.Title),
			year:      it.Year,
			category:  it.Category,
			number:    finite(it.Number),
			image:     it.Image,
			rating:    finite(it.Rating),
			genres:    genresJSON(it.Genres),
			added:     unix(it.Added),
			parentID:  it.ParentID,
			epgID:     it.EPGID,
			catchup:   max(it.CatchupDays, 0),
			remote:    it.Remote,
			ratings:   ratingsJSON(it.Ratings),

			contentRating: inheritedRating(it, rated),
		}
		if r.year == 0 {
			_, r.year = titleYear(it.Title)
		}
		for p, name := range providers {
			r.ids[p] = normalizeID(name, it.ProviderIDs[name])
		}
		r.hash = r.contentHash()
		rows = append(rows, r)
	}
	return rows
}

// ratedParents maps the ID of each series and season that has an age rating
// to it.
func ratedParents(items []source.Item) map[string]string {
	var out map[string]string
	for _, it := range items {
		if r := strings.TrimSpace(it.ContentRating); r != "" && it.ID != "" && (it.Kind == source.KindSeries || it.Kind == source.KindSeason) {
			if out == nil {
				out = map[string]string{}
			}
			out[it.ID] = r
		}
	}
	return out
}

// inheritedRating is it's age rating: its own, else for a season its
// series', and for an episode its season's or series'. A show is rated as
// a whole, and a source need not repeat the rating on every episode.
func inheritedRating(it source.Item, rated map[string]string) string {
	if r := strings.TrimSpace(it.ContentRating); r != "" {
		return r
	}
	switch it.Kind {
	case source.KindSeason:
		return rated[it.ParentID]
	case source.KindEpisode:
		if r := rated[it.ParentID]; r != "" {
			return r
		}
		return rated[it.SeriesID]
	}
	return ""
}

func finite(f float64) float64 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

// storedRatings is catalog_items.ratings: the scores the source gave.
type storedRatings struct {
	IMDb       float64 `json:"imdb,omitempty"`
	RTCritic   int     `json:"rt_critic,omitempty"`
	RTAudience int     `json:"rt_audience,omitempty"`
	TMDb       float64 `json:"tmdb,omitempty"`
}

// ratingsJSON is the ratings column: "" when the source gave none.
func ratingsJSON(r source.Ratings) string {
	r = source.Ratings{IMDb: finite(r.IMDb), RTCritic: r.RTCritic, RTAudience: r.RTAudience, TMDb: finite(r.TMDb)}
	if r.IsZero() {
		return ""
	}
	b, _ := json.Marshal(storedRatings{r.IMDb, r.RTCritic, r.RTAudience, r.TMDb})
	return string(b)
}

// parseRatings reads the ratings column.
func parseRatings(s string) source.Ratings {
	if s == "" {
		return source.Ratings{}
	}
	var r storedRatings
	if json.Unmarshal([]byte(s), &r) != nil {
		return source.Ratings{}
	}
	return source.Ratings{IMDb: r.IMDb, RTCritic: r.RTCritic, RTAudience: r.RTAudience, TMDb: r.TMDb}
}

func genresJSON(g []string) string {
	if len(g) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(g)
	return string(b)
}

// contentHash hashes every column the source decides, so an unchanged item
// is not rewritten.
func (r *row) contentHash() int64 {
	h := fnv.New64a()
	var num [8]byte
	str := func(s string) {
		binary.LittleEndian.PutUint64(num[:], uint64(len(s)))
		h.Write(num[:])
		h.Write([]byte(s))
	}
	u64 := func(v uint64) {
		binary.LittleEndian.PutUint64(num[:], v)
		h.Write(num[:])
	}
	str(string(r.kind))
	str(r.title)
	u64(uint64(r.year))
	str(r.category)
	u64(math.Float64bits(r.number))
	str(r.image)
	u64(math.Float64bits(r.rating))
	str(r.genres)
	u64(uint64(r.added))
	str(r.parentID)
	str(r.epgID)
	for _, v := range r.ids {
		str(v)
	}
	if r.catchup > 0 {
		// Only when set, so rows indexed before the column keep their hash.
		u64(uint64(r.catchup))
	}
	if r.remote {
		// Likewise.
		u64(1)
	}
	if r.ratings != "" {
		// Likewise.
		str(r.ratings)
	}
	if r.contentRating != "" {
		// Likewise, and so a rating a source starts to give is written.
		str(r.contentRating)
	}
	return int64(h.Sum64())
}

func (r *row) member() *member {
	m := &member{key: r.key, kind: r.kind, ids: r.ids}
	m.title, _ = titleKey(r.title, r.year)
	return m
}

// catRow is one catalog_categories row.
type catRow struct {
	kind     source.ItemKind
	id, name string
	position int
	items    int
}

func buildCategories(cats []source.Category, rows []*row) []catRow {
	count := map[[2]string]int{}
	for _, r := range rows {
		if r.category != "" {
			count[[2]string{string(r.kind), r.category}]++
		}
	}
	seen := map[[2]string]bool{}
	var out []catRow
	for i, ct := range cats {
		k := [2]string{string(ct.Kind), ct.ID}
		if ct.ID == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, catRow{kind: ct.Kind, id: ct.ID, name: ct.Name, position: i, items: count[k]})
	}
	return out
}

// slice is one (source, view) being written.
type slice struct {
	src  source.Source
	view string
	at   int64
	rows []*row
	cats []catRow
	// The source's channels and channel groups, as it sent them.
	chans    []*row
	chanCats []catRow
}

// stored is what the index holds for a row before the write.
type stored struct {
	id       int64
	hash     int64
	dedupKey string
	dup      bool
}

// bulkRows is the batch a first index commits at a time. A slice that was
// empty has nothing to keep consistent, so its rows go in several short
// transactions and other writers (sign-ins, progress) get in between.
const bulkRows = 2000

// write1 writes a slice: it reads the stored state, regroups films and
// series, and applies the difference in one transaction, so readers see
// the old slice or the new one, never a mix. The caller holds c.write.
func (c *Catalog) write1(ctx context.Context, s *slice) (changed int, err error) {
	sc := Scope{s.src.ID(), s.view}
	old, err := c.storedSlice(ctx, sc)
	if err != nil {
		return 0, err
	}
	others, err := c.regroup(ctx, sc, s.rows, old)
	if err != nil {
		return 0, err
	}
	if err := c.tuneWriter(ctx); err != nil {
		return 0, err
	}
	if len(old) == 0 && len(s.rows) > bulkRows {
		return c.writeFirst(ctx, s, others)
	}
	err = c.st.Tx(ctx, func(tx *sql.Tx) error {
		if err := upsertView(ctx, tx, s, true); err != nil {
			return err
		}
		n, err := applyRows(ctx, tx, s, old)
		if err != nil {
			return err
		}
		m, err := applyGroups(ctx, tx, others)
		if err != nil {
			return err
		}
		if err := replaceCategories(ctx, tx, sc, s.cats); err != nil {
			return err
		}
		k, err := writeLineup(ctx, tx, s)
		changed = n + m + k
		return err
	})
	return changed, err
}

// writeFirst writes a large slice into an empty one in batches. The view's
// indexed_at stays 0 until the last batch, and a failure part way leaves
// the rows written so far, which the next run diffs against.
func (c *Catalog) writeFirst(ctx context.Context, s *slice, others []regrouped) (int, error) {
	for i := 0; i < len(s.rows); i += bulkRows {
		batch := s.rows[i:min(i+bulkRows, len(s.rows))]
		err := c.st.Tx(ctx, func(tx *sql.Tx) error {
			if i == 0 {
				if err := upsertView(ctx, tx, s, false); err != nil {
					return err
				}
			}
			return insertRows(ctx, tx, rowValues(batch, s.at))
		})
		if err != nil {
			return i, err
		}
	}
	err := c.st.Tx(ctx, func(tx *sql.Tx) error {
		if err := upsertView(ctx, tx, s, true); err != nil {
			return err
		}
		if _, err := applyGroups(ctx, tx, others); err != nil {
			return err
		}
		if err := replaceCategories(ctx, tx, Scope{s.src.ID(), s.view}, s.cats); err != nil {
			return err
		}
		_, err := writeLineup(ctx, tx, s)
		return err
	})
	return len(s.rows) + len(s.chans) + len(others), err
}

// storedSlice reads the slice's current rows by item ID.
func (c *Catalog) storedSlice(ctx context.Context, sc Scope) (map[string]stored, error) {
	rows, err := c.st.R.QueryContext(ctx, `SELECT item_id, id, row_hash, dedup_key, dup FROM catalog_items
		WHERE source_id = ? AND view_key = ? AND kind <> 'channel'`, sc.SourceID, sc.ViewKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]stored{}
	for rows.Next() {
		var item string
		var s stored
		if err := rows.Scan(&item, &s.id, &s.hash, &s.dedupKey, &s.dup); err != nil {
			return nil, err
		}
		out[item] = s
	}
	return out, rows.Err()
}

// regrouped is a stored row of another slice whose group changed.
type regrouped struct {
	id int64
	assignment
}

// regroup computes dedup keys for the slice's new rows together with every
// other film and series in the index. It sets each new row's key and
// returns the other slices' rows whose key or dup flag must change.
func (c *Catalog) regroup(ctx context.Context, sc Scope, rows []*row, old map[string]stored) ([]regrouped, error) {
	var ms []*member
	touched := false
	for _, r := range rows {
		if deduped(r.kind) {
			ms = append(ms, r.member())
			touched = true
		} else {
			r.dedupKey = string(r.kind) + ":item:" + r.key.SourceID + keySep + r.key.ViewKey + keySep + r.key.ItemID
		}
	}
	for _, o := range old {
		if o.dup {
			touched = true // a group this slice left may now be a single copy
		}
	}
	if !touched {
		return nil, nil
	}
	type otherRow struct {
		stored
		m *member
	}
	q, err := c.st.R.QueryContext(ctx, `SELECT id, source_id, view_key, item_id, kind, tmdb, imdb, tvdb, title, year, dedup_key, dup
		FROM catalog_items WHERE kind IN ('movie', 'series') AND NOT (source_id = ? AND view_key = ?)`, sc.SourceID, sc.ViewKey)
	if err != nil {
		return nil, err
	}
	var others []otherRow
	for q.Next() {
		var o otherRow
		var title string
		var year int
		o.m = &member{}
		if err := q.Scan(&o.id, &o.m.key.SourceID, &o.m.key.ViewKey, &o.m.key.ItemID, &o.m.kind,
			&o.m.ids[0], &o.m.ids[1], &o.m.ids[2], &title, &year, &o.dedupKey, &o.dup); err != nil {
			q.Close()
			return nil, err
		}
		o.m.title, _ = titleKey(title, year)
		others = append(others, o)
		ms = append(ms, o.m)
	}
	q.Close()
	if err := q.Err(); err != nil {
		return nil, err
	}
	got := group(ms)
	for _, r := range rows {
		if deduped(r.kind) {
			a := got[r.key]
			r.dedupKey, r.dup = a.key, a.dup
		}
	}
	var out []regrouped
	for _, o := range others {
		if a := got[o.m.key]; a.key != o.dedupKey || a.dup != o.dup {
			out = append(out, regrouped{o.id, a})
		}
	}
	return out, nil
}

// ErrSourceGone is a write for a source that was disabled or deleted while
// it was being indexed; nothing of it is written.
var ErrSourceGone = errors.New("the source was disabled or deleted while it was indexed")

// upsertView records the slice's view; done says whether the slice is now
// complete (else indexed_at is 0). Every write transaction starts here, so
// it is also where a run notices its source is gone: a source disabled or
// deleted part way through a run (and dropped) must not get rows back.
func upsertView(ctx context.Context, tx *sql.Tx, s *slice, done bool) error {
	var enabled bool
	err := tx.QueryRowContext(ctx, `SELECT enabled FROM sources WHERE id = ?`, s.src.ID()).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !enabled {
		return ErrSourceGone
	}
	if err != nil {
		return err
	}
	at, items := s.at, len(s.rows)
	if !done {
		at, items = 0, 0
	}
	// per_user ranks the slice as a library's (source.IsLibrary): a
	// per-user source, or a shared one such as Plex.
	_, err = tx.ExecContext(ctx, `INSERT INTO catalog_views (source_id, view_key, source_kind, per_user, indexed_at, items)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (source_id, view_key) DO UPDATE SET source_kind = excluded.source_kind,
			per_user = excluded.per_user, indexed_at = excluded.indexed_at, items = excluded.items`,
		s.src.ID(), s.view, s.src.Kind(), source.IsLibrary(s.src), at, items)
	return err
}

// tuneWriter sets the write connection up for bulk writes: statement
// journals in memory (on disk every row costs write system calls) and a
// page cache big enough that a large index run doesn't spill to the WAL
// part way. Both must be set outside a transaction; the write pool is one
// connection, so they stick.
func (c *Catalog) tuneWriter(ctx context.Context) error {
	if c.st.Postgres {
		return nil
	}
	_, err := c.st.W.ExecContext(ctx, `PRAGMA temp_store = MEMORY; PRAGMA cache_size = -65536`)
	return err
}

// writeChunk is how many rows one INSERT statement carries (insertCols
// parameters each, under SQLite's limit of 32766). Each statement flushes the search
// index once, so rows go in batches, not one by one.
const writeChunk = 1000

// insertCols is the number of columns insertSQL writes per row.
const insertCols = 27

// insertSQL inserts n rows.
func insertSQL(n int) string {
	var b strings.Builder
	b.WriteString(`INSERT INTO catalog_items (source_id, view_key, item_id, kind, title, sort_title, year,
	category, number, image, rating, genres, added, parent_id, epg_id, tmdb, imdb, tvdb,
	dedup_key, dup, row_hash, indexed_at, catchup_days, remote, ratings, content_rating, content_age) VALUES `)
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString("(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)")
	}
	return b.String()
}

// applyRows deletes the slice's vanished and changed rows, inserts new and
// changed ones and updates the group of the rest, returning how many rows
// it touched. Each step is a few set-based statements.
func applyRows(ctx context.Context, tx *sql.Tx, s *slice, old map[string]stored) (int, error) {
	present := make(map[string]bool, len(s.rows))
	for _, r := range s.rows {
		present[r.key.ItemID] = true
	}
	var del []int64
	for item, o := range old {
		if !present[item] {
			del = append(del, o.id)
		}
	}
	var ins []*row
	var upd []regrouped
	fresh := 0
	for _, r := range s.rows {
		o, had := old[r.key.ItemID]
		switch {
		case had && o.hash == r.hash:
			if o.dedupKey != r.dedupKey || o.dup != r.dup {
				upd = append(upd, regrouped{o.id, assignment{r.dedupKey, r.dup}})
			}
			continue
		case had:
			del = append(del, o.id)
		default:
			fresh++
		}
		ins = append(ins, r)
	}
	if len(del) > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_items WHERE id IN (SELECT CAST(value AS BIGINT) FROM json_each(?))`,
			mustJSON(del)); err != nil {
			return 0, err
		}
	}
	if err := insertRows(ctx, tx, rowValues(ins, s.at)); err != nil {
		return 0, err
	}
	if _, err := applyGroups(ctx, tx, upd); err != nil {
		return 0, err
	}
	// del holds the vanished and the rewritten rows, so a rewritten row
	// counts once.
	return len(del) + fresh + len(upd), nil
}

// rowValues flattens rows into insertSQL's parameters.
func rowValues(rows []*row, at int64) []any {
	vals := make([]any, 0, len(rows)*insertCols)
	for _, r := range rows {
		vals = append(vals, r.key.SourceID, r.key.ViewKey, r.key.ItemID, string(r.kind),
			r.title, r.sortTitle, r.year, r.category, r.number, r.image, r.rating, r.genres, r.added,
			r.parentID, r.epgID, r.ids[0], r.ids[1], r.ids[2], r.dedupKey, r.dup, r.hash, at, r.catchup, r.remote, r.ratings,
			r.contentRating, ContentAge(r.contentRating))
	}
	return vals
}

// insertRows inserts rows given as consecutive groups of insertCols values,
// in statements of up to writeChunk rows.
func insertRows(ctx context.Context, tx *sql.Tx, vals []any) error {
	var full *sql.Stmt
	for len(vals) > 0 {
		n := min(len(vals)/insertCols, writeChunk)
		chunk := vals[:n*insertCols]
		vals = vals[n*insertCols:]
		if n < writeChunk {
			if _, err := tx.ExecContext(ctx, insertSQL(n), chunk...); err != nil {
				return err
			}
			continue
		}
		if full == nil {
			var err error
			if full, err = tx.PrepareContext(ctx, insertSQL(writeChunk)); err != nil {
				return err
			}
			defer full.Close()
		}
		if _, err := full.ExecContext(ctx, chunk...); err != nil {
			return err
		}
	}
	return nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// applyGroups sets new dedup keys and flags by row ID.
func applyGroups(ctx context.Context, tx *sql.Tx, rs []regrouped) (int, error) {
	if len(rs) == 0 {
		return 0, nil
	}
	vals := make([][]any, len(rs))
	for i, r := range rs {
		vals[i] = []any{r.id, r.key, b2i(r.dup)}
	}
	_, err := tx.ExecContext(ctx, `UPDATE catalog_items SET dedup_key = j.value ->> 1, dup = CAST(j.value ->> 2 AS BIGINT)
		FROM json_each(?) j WHERE catalog_items.id = CAST(j.value ->> 0 AS BIGINT)`, mustJSON(vals))
	return len(rs), err
}

func replaceCategories(ctx context.Context, tx *sql.Tx, sc Scope, cats []catRow) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_categories WHERE source_id = ? AND view_key = ? AND kind <> 'channel'`,
		sc.SourceID, sc.ViewKey); err != nil {
		return err
	}
	if len(cats) == 0 {
		return nil
	}
	ins, err := tx.PrepareContext(ctx, `INSERT INTO catalog_categories
		(source_id, view_key, kind, category_id, name, position, items) VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer ins.Close()
	for _, ct := range cats {
		if _, err := ins.ExecContext(ctx, sc.SourceID, sc.ViewKey, string(ct.kind), ct.id, ct.name, ct.position, ct.items); err != nil {
			return err
		}
	}
	return nil
}

func (c *Catalog) recordRun(ctx context.Context, sourceID, view string, started time.Time, items, changed int, runErr error) error {
	msg := ""
	if runErr != nil {
		msg = Redact(runErr.Error())
	}
	return c.st.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_runs (source_id, view_key, started, finished, error, items, changed)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, sourceID, view, unix(started), unix(c.now()), msg, items, changed); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM catalog_runs WHERE source_id = ? AND view_key = ? AND id NOT IN
			(SELECT id FROM catalog_runs WHERE source_id = ? AND view_key = ? ORDER BY id DESC LIMIT ?)`,
			sourceID, view, sourceID, view, keepRuns)
		return err
	})
}

var (
	textURL      = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>]+`)
	textUserinfo = regexp.MustCompile(`^([^:]+://)[^/@]+@`)
	opaqueToken  = regexp.MustCompile(`^[A-Za-z0-9_-]{20,}$`)
)

// Redact hides the credentials in the URLs an error message quotes (user
// information, query strings and credential-like path segments, see
// RedactPath) before it is logged or stored, as adapters' errors may quote
// a request URL carrying credentials.
func Redact(s string) string {
	return textURL.ReplaceAllStringFunc(s, func(u string) string {
		u = textUserinfo.ReplaceAllString(u, "${1}…@")
		rest := ""
		if i := strings.IndexAny(u, "?#"); i >= 0 {
			u, rest = u[:i], "?…"
		}
		scheme, after, _ := strings.Cut(u, "://")
		if host, path, ok := strings.Cut(after, "/"); ok {
			return scheme + "://" + host + RedactPath("/"+path, "…") + rest
		}
		return u + rest
	})
}

// RedactPath replaces the segments of an escaped URL path that look like
// credentials with with: the two after Xtream's get, live, movie, series and
// timeshift (/live/USER/PASS/1.ts, /timeshift/USER/PASS/120/<start>/1.ts),
// and long opaque tokens (a segment, less any
// extension, of 20 or more of A-Z a-z 0-9 _ -).
func RedactPath(p, with string) string {
	segs := strings.Split(p, "/")
	changed := false
	for i := 0; i < len(segs); i++ {
		switch strings.ToLower(segs[i]) {
		case "get", "live", "movie", "series", "timeshift":
			// USER and PASS, then at least a trailing slash or a file.
			if i+3 < len(segs) && segs[i+1] != "" && segs[i+2] != "" {
				segs[i+1], segs[i+2] = with, with
				changed = true
				i += 2
				continue
			}
		}
		base, _, _ := strings.Cut(segs[i], ".")
		if opaqueToken.MatchString(base) {
			segs[i] = with
			changed = true
		}
	}
	if !changed {
		return p
	}
	return strings.Join(segs, "/")
}

// Run is one index run of a (source, view).
type Run struct {
	SourceID, ViewKey string
	Started, Finished time.Time
	// Error is empty on success.
	Error   string
	Items   int
	Changed int
}

// Runs returns a source's recent index runs, newest first.
func (c *Catalog) Runs(ctx context.Context, sourceID string, limit int) ([]Run, error) {
	if limit <= 0 {
		limit = keepRuns
	}
	rows, err := c.st.R.QueryContext(ctx, `SELECT source_id, view_key, started, finished, error, items, changed
		FROM catalog_runs WHERE source_id = ? ORDER BY id DESC LIMIT ?`, sourceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		var r Run
		var started, finished int64
		if err := rows.Scan(&r.SourceID, &r.ViewKey, &started, &finished, &r.Error, &r.Items, &r.Changed); err != nil {
			return nil, err
		}
		r.Started, r.Finished = fromUnix(started), fromUnix(finished)
		out = append(out, r)
	}
	return out, rows.Err()
}

// lastRuns returns when each source last finished a run, successful or not.
func (c *Catalog) lastRuns(ctx context.Context) (map[string]time.Time, error) {
	rows, err := c.st.R.QueryContext(ctx, `SELECT source_id, MAX(finished) FROM catalog_runs GROUP BY source_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = fromUnix(at)
	}
	return out, rows.Err()
}
