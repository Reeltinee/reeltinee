package catalog

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/dialogue"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Dialogue search's index (migrations 0029): the lines of films and
// episodes, from one text subtitle of each, which api/dialogue.go fills
// from the media servers and SearchDialogue searches. A line is found only
// by someone who may see its film, or its episode's series, in the
// catalog, exactly as Search decides.

// Dialogue statuses of an item.
const (
	DialogueIndexed = "indexed"
	DialogueNone    = "none"
	DialogueFailed  = "failed"
)

// DialogueTitle is a film or series of one source as the dialogue indexer
// walks them: the catalog's row, and the views that hold it.
type DialogueTitle struct {
	ItemID   string
	Kind     source.ItemKind
	Title    string
	Image    string
	Added    time.Time
	Remote   bool
	ViewKeys []string
}

// DialogueTitles lists a source's films and series, newest first, each
// once (a per-user source holds a title in every account's view that may
// see it), with the views that hold it in order.
func (c *Catalog) DialogueTitles(ctx context.Context, sourceID string) ([]DialogueTitle, error) {
	rows, err := c.st.R.QueryContext(ctx, `SELECT item_id, kind, title, image, added, remote, view_key FROM catalog_items
		WHERE source_id = ? AND kind IN ('movie', 'series')
		ORDER BY item_id, view_key`, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DialogueTitle
	for rows.Next() {
		var t DialogueTitle
		var kind, view string
		var added int64
		if err := rows.Scan(&t.ItemID, &kind, &t.Title, &t.Image, &added, &t.Remote, &view); err != nil {
			return nil, err
		}
		if n := len(out); n > 0 && out[n-1].ItemID == t.ItemID {
			out[n-1].ViewKeys = append(out[n-1].ViewKeys, view)
			continue
		}
		t.Kind, t.Added, t.ViewKeys = source.ItemKind(kind), fromUnix(added), []string{view}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sortNewest(out)
	return out, nil
}

// sortNewest orders titles newest first, then by ID, so a pass is the
// same order every time.
func sortNewest(ts []DialogueTitle) {
	slices.SortFunc(ts, func(a, b DialogueTitle) int {
		if c := b.Added.Compare(a.Added); c != 0 {
			return c
		}
		return strings.Compare(a.ItemID, b.ItemID)
	})
}

// DialogueItem is a film or episode as the dialogue index keeps it.
type DialogueItem struct {
	ContentRating string
	SourceID      string
	ItemID        string
	// Kind is source.KindMovie or source.KindEpisode.
	Kind source.ItemKind
	// CatalogItem is the catalog row whose access decides who finds its
	// lines: the film itself, or the episode's series.
	CatalogItem string
	Title       string
	SeriesTitle string
	Season      int
	Episode     int
	Image       string
	Added       time.Time
	// Stamp is what the catalog said of the item when it was indexed (see
	// api/dialogue.go); another one has it indexed again.
	Stamp string
}

// DialogueResult is what indexing one item found.
type DialogueResult struct {
	// Status is DialogueIndexed, DialogueNone or DialogueFailed.
	Status    string
	VersionID string
	Language  string
	// Index is the subtitle read, -1 for none.
	Index int
	Cues  []dialogue.Cue
	// RetryAt is when a failed item is tried again.
	RetryAt time.Time
}

// DialogueState is how an item stands in the index.
type DialogueState struct {
	// CatalogItem is the film's own ID, or the episode's series'.
	CatalogItem string
	Stamp       string
	Status      string
	RetryAt     time.Time
}

// DialogueStates are a source's indexed items by item ID.
func (c *Catalog) DialogueStates(ctx context.Context, sourceID string) (map[string]DialogueState, error) {
	rows, err := c.st.R.QueryContext(ctx, `SELECT item_id, catalog_item, stamp, status, COALESCE(retry_at, 0) FROM dialogue_items WHERE source_id = ?`, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]DialogueState{}
	for rows.Next() {
		var id string
		var s DialogueState
		var retry int64
		if err := rows.Scan(&id, &s.CatalogItem, &s.Stamp, &s.Status, &retry); err != nil {
			return nil, err
		}
		s.RetryAt = fromUnix(retry)
		out[id] = s
	}
	return out, rows.Err()
}

// dialogueBatch is how many cues one INSERT writes.
const dialogueBatch = 200

// SaveDialogue writes what indexing an item found, replacing its lines.
func (c *Catalog) SaveDialogue(ctx context.Context, it DialogueItem, res DialogueResult) error {
	var index any
	if res.Index >= 0 && res.Status == DialogueIndexed {
		index = res.Index
	}
	var retry any
	if res.Status == DialogueFailed {
		retry = unix(res.RetryAt)
	}
	cues := res.Cues
	if res.Status != DialogueIndexed {
		cues = nil
	}
	return c.st.Tx(ctx, func(tx *sql.Tx) error {
		var id int64
		age := 0 // An episode with no rating inherits the series restriction.
		if strings.TrimSpace(it.ContentRating) != "" {
			age = ContentAge(it.ContentRating)
		}
		err := tx.QueryRowContext(ctx, `INSERT INTO dialogue_items (source_id, item_id, kind, catalog_item, title, series_title,
			season, episode, image, added, stamp, version_id, language, subtitle_index, status, cues, indexed_at, retry_at,content_age)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (source_id, item_id) DO UPDATE SET kind = excluded.kind, catalog_item = excluded.catalog_item,
				title = excluded.title, series_title = excluded.series_title, season = excluded.season,
				episode = excluded.episode, image = excluded.image, added = excluded.added, stamp = excluded.stamp,
				version_id = excluded.version_id, language = excluded.language, subtitle_index = excluded.subtitle_index,
				status = excluded.status, cues = excluded.cues, indexed_at = excluded.indexed_at, retry_at = excluded.retry_at,content_age=excluded.content_age
			RETURNING id`,
			it.SourceID, it.ItemID, string(it.Kind), it.CatalogItem, it.Title, it.SeriesTitle, it.Season, it.Episode, it.Image,
			unix(it.Added), it.Stamp, res.VersionID, res.Language, index, res.Status, len(cues), unix(c.now()), retry, age).Scan(&id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM dialogue_cues WHERE item = ?`, id); err != nil {
			return err
		}
		// In start order, so a line's neighbors are the rows numbered
		// either side of it (SearchDialogue's context).
		for len(cues) > 0 {
			n := min(len(cues), dialogueBatch)
			var b strings.Builder
			b.WriteString(`INSERT INTO dialogue_cues (item, start_ms, end_ms, text) VALUES `)
			args := make([]any, 0, n*4)
			for i, cu := range cues[:n] {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString("(?, ?, ?, ?)")
				args = append(args, id, cu.StartMS, cu.EndMS, cu.Text)
			}
			if _, err := tx.ExecContext(ctx, b.String(), args...); err != nil {
				return err
			}
			cues = cues[n:]
		}
		return nil
	})
}

// ForgetDialogue deletes a source's items whose IDs keep doesn't hold
// (gone from the catalog), with their lines, and returns how many.
func (c *Catalog) ForgetDialogue(ctx context.Context, sourceID string, keep map[string]bool) (int, error) {
	rows, err := c.st.R.QueryContext(ctx, `SELECT id, item_id FROM dialogue_items WHERE source_id = ?`, sourceID)
	if err != nil {
		return 0, err
	}
	var gone []int64
	for rows.Next() {
		var id int64
		var item string
		if err := rows.Scan(&id, &item); err != nil {
			rows.Close()
			return 0, err
		}
		if !keep[item] {
			gone = append(gone, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	forgotten := len(gone)
	for len(gone) > 0 {
		n := min(len(gone), 500)
		if _, err := c.st.W.ExecContext(ctx, `DELETE FROM dialogue_items WHERE id IN (SELECT CAST(value AS BIGINT) FROM json_each(?))`,
			mustJSON(gone[:n])); err != nil {
			return 0, err
		}
		gone = gone[n:]
	}
	return forgotten, nil
}

// DialogueCounts are how many films and episodes have lines indexed, how
// many lines they hold, and how many items were looked at in all.
func (c *Catalog) DialogueCounts(ctx context.Context) (titles, lines, seen int64, err error) {
	err = c.st.R.QueryRowContext(ctx, `SELECT COALESCE(SUM(CASE WHEN status = 'indexed' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(cues), 0), count(*) FROM dialogue_items`).Scan(&titles, &lines, &seen)
	return titles, lines, seen, err
}

// DialogueHit is one line found.
type DialogueHit struct {
	SourceID string
	ItemID   string
	Kind     source.ItemKind
	// SeriesID is an episode's series (its catalog row).
	SeriesID       string
	Title          string
	SeriesTitle    string
	Season         int
	Episode        int
	Image          string
	StartMS, EndMS int64
	Text           string
	// Before and After are the lines either side of it, "" at either end.
	Before, After string
	// Phrase is set when the line holds the words as typed, in order.
	Phrase bool

	cue, item int64
}

// MaxDialogueHits is the most lines SearchDialogue returns.
const MaxDialogueHits = 20

// dialogueCandidates bounds the matches one search reads from the full
// text index before it keeps those the caller may see and ranks them: a
// word as common as "you" matches a good share of every line, and ranking
// them all would take seconds. The matches are read in index order, which
// is the order lines were indexed: newest titles first. A variable for
// tests.
var dialogueCandidates = 5000

// SearchDialogue finds up to limit (at most MaxDialogueHits) lines holding
// every word of query, those holding them as one phrase first, each best
// first by the index's rank. Only titles a's scopes hold and its kids
// restriction allows count: a film's own catalog row, an episode's series'.
// The same line of the same title in two sources is listed once.
func (c *Catalog) SearchDialogue(ctx context.Context, query string, a Access, limit int) ([]DialogueHit, error) {
	words := dialogue.Words(query)
	scopes := uniqueScopes(a.Scopes)
	if len(words) == 0 || len(scopes) == 0 {
		return nil, nil
	}
	if limit <= 0 || limit > MaxDialogueHits {
		limit = MaxDialogueHits
	}
	phrase, all, err := c.dialogueQueries(ctx, words)
	if err != nil || phrase == "" {
		return nil, err
	}
	seen := map[int64]bool{}
	keys := map[string]bool{}
	var out []DialogueHit
	branches := []string{phrase}
	if len(words) > 1 {
		branches = append(branches, all)
	}
	for bi, q := range branches {
		if len(out) >= limit {
			break
		}
		// Read a few more than are missing: some may be the same line in
		// another source, or already found as a phrase.
		got, err := c.dialogueHits(ctx, q, a, scopes, limit-len(out)+len(seen)+5)
		if err != nil {
			return nil, err
		}
		for _, h := range got {
			if seen[h.cue] {
				continue
			}
			seen[h.cue] = true
			key := strings.Join([]string{string(h.Kind), strings.ToLower(h.Title), strings.ToLower(h.SeriesTitle),
				fmt.Sprint(h.Season, h.Episode), strings.ToLower(h.Text)}, "\x1f")
			if keys[key] {
				continue
			}
			keys[key] = true
			h.Phrase = bi == 0
			out = append(out, h)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, c.dialogueContext(ctx, out)
}

// dialogueQueries are the full text queries for words: as a phrase, and
// every word anywhere in the line. Postgres' are tsqueries as text, made
// by the same reeltinee_words that tokenizes the lines.
func (c *Catalog) dialogueQueries(ctx context.Context, words []string) (phrase, all string, err error) {
	joined := strings.Join(words, " ")
	if c.st.Postgres {
		err = c.st.R.QueryRowContext(ctx, `SELECT CAST(phraseto_tsquery('simple', reeltinee_words(?)) AS text),
			CAST(plainto_tsquery('simple', reeltinee_words(?)) AS text)`, joined, joined).Scan(&phrase, &all)
		return phrase, all, err
	}
	// Words are letters and digits only (dialogue.Words), so none needs
	// escaping inside FTS5's quotes.
	terms := make([]string, len(words))
	for i, w := range words {
		terms[i] = `"` + w + `"`
	}
	return `"` + joined + `"`, strings.Join(terms, " "), nil
}

// dialogueFTS selects the IDs (id) and rank (best lowest) of at most
// :cap lines matching the full text query bound as :q.
func (c *Catalog) dialogueFTS() string {
	if c.st.Postgres {
		q := `CAST(:q AS tsquery)`
		return `SELECT f.id, -ts_rank(f.tsv, ` + q + `) AS rank FROM dialogue_fts f WHERE f.tsv @@ ` + q + ` LIMIT :cap`
	}
	return `SELECT rowid AS id, rank FROM dialogue_fts WHERE dialogue_fts MATCH :q LIMIT :cap`
}

// dialogueHits runs one full text query, keeping lines whose title a may
// see. Each scope is its own index lookup on catalog_items' unique key
// (spelled out rather than joined from a CTE, which Postgres' planner
// can't see the size of).
func (c *Catalog) dialogueHits(ctx context.Context, q string, a Access, scopes []Scope, limit int) ([]DialogueHit, error) {
	query, args := c.dialogueHitsSQL(q, a, scopes, limit)
	rows, err := c.st.R.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DialogueHit
	for rows.Next() {
		var h DialogueHit
		var kind, catalogItem string
		if err := rows.Scan(&h.cue, &h.item, &h.StartMS, &h.EndMS, &h.Text, &h.SourceID, &h.ItemID, &kind, &catalogItem,
			&h.Title, &h.SeriesTitle, &h.Season, &h.Episode, &h.Image); err != nil {
			return nil, err
		}
		h.Kind = source.ItemKind(kind)
		if h.Kind == source.KindEpisode {
			h.SeriesID = catalogItem
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// dialogueHitsSQL is dialogueHits' query and its arguments.
func (c *Catalog) dialogueHitsSQL(q string, a Access, scopes []Scope, limit int) (string, []any) {
	args := append(a.kidsArgs(), sql.Named("q", q), sql.Named("cap", dialogueCandidates), sql.Named("lim", limit))
	var conds []string
	for i, sc := range scopes {
		src, view := fmt.Sprintf("ds%d", i), fmt.Sprintf("dv%d", i)
		args = append(args, sql.Named(src, sc.SourceID), sql.Named(view, sc.ViewKey))
		conds = append(conds, fmt.Sprintf(`(d.source_id = :%[1]s AND EXISTS (SELECT 1 FROM catalog_items i
			WHERE i.source_id = :%[1]s AND i.view_key = :%[2]s AND i.item_id = d.catalog_item
			AND i.kind IN ('movie', 'series')%[3]s))`, src, view, a.restrictAnd("i")))
	}
	episode := ""
	if a.Kids != nil {
		// Old episodes stay out of restricted searches until indexed again.
		episode = ` AND (d.kind <> 'episode' OR d.content_age BETWEEN 0 AND :kmax OR (:kunr=1 AND d.content_age=-1))`
	}
	return `WITH hits (id, rank) AS MATERIALIZED (
	` + c.dialogueFTS() + `
)
SELECT c.id, c.item, c.start_ms, c.end_ms, c.text, d.source_id, d.item_id, d.kind, d.catalog_item,
	d.title, d.series_title, d.season, d.episode, d.image
FROM hits h
CROSS JOIN dialogue_cues c ON c.id = h.id
CROSS JOIN dialogue_items d ON d.id = c.item
WHERE d.status = 'indexed'` + episode + ` AND (` + strings.Join(conds, " OR ") + `)
ORDER BY h.rank, c.id
LIMIT :lim`, args
}

// dialogueContext fills each hit's lines before and after: an item's
// lines are written in start order in one go, so they are the rows
// numbered either side of it, when they belong to the same item.
func (c *Catalog) dialogueContext(ctx context.Context, hits []DialogueHit) error {
	if len(hits) == 0 {
		return nil
	}
	ids := make([]int64, 0, 2*len(hits))
	for _, h := range hits {
		ids = append(ids, h.cue-1, h.cue+1)
	}
	rows, err := c.st.R.QueryContext(ctx, `SELECT id, item, text FROM dialogue_cues
		WHERE id IN (SELECT CAST(value AS BIGINT) FROM json_each(?))`, mustJSON(ids))
	if err != nil {
		return err
	}
	defer rows.Close()
	type line struct {
		item int64
		text string
	}
	got := map[int64]line{}
	for rows.Next() {
		var id int64
		var l line
		if err := rows.Scan(&id, &l.item, &l.text); err != nil {
			return err
		}
		got[id] = l
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range hits {
		h := &hits[i]
		if l, ok := got[h.cue-1]; ok && l.item == h.item {
			h.Before = l.text
		}
		if l, ok := got[h.cue+1]; ok && l.item == h.item {
			h.After = l.text
		}
	}
	return nil
}
