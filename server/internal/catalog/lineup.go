package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/reeltinee/reeltinee/internal/lineup"
	"github.com/reeltinee/reeltinee/internal/source"
)

// The lineup: channels as viewers see them.
//
// What a source sends for its channels goes into catalog_channel_src (and
// its groups into catalog_channel_groups), never edited. Inside the same
// transaction, applyLineup works out every channel's effective name,
// number, group, logo, guide key and visibility with package lineup, and
// writes catalog_items' channel rows and channel categories from that: a
// hidden channel has no catalog_items row at all, so every viewer path
// (lists, the guide, search, Home, playback lookups) leaves it out without
// knowing about the lineup. An admin's edit runs the same step with no
// source asked (ApplyLineup). With no edits, rules or guides configured,
// the result is exactly what the sources sent, so an upgrade rewrites
// nothing.

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// srcChannel is a catalog_channel_src row.
type srcChannel struct {
	view     string
	ch       lineup.Channel
	catchup  int
	remote   bool
	added    int64
	position int // the source group's position, for categories
	year     int
	rating   float64
	genres   string
	parentID string
	ids      [len(providers)]string
	ratings  string
}

// GuideSettings is the server-wide guide setting (settings key "guide").
type GuideSettings struct {
	// PlaceholderMin is the placeholder length for channels no guide
	// matches; 0 means none.
	PlaceholderMin int `json:"placeholder_min"`
	// Methods are the automatic matching methods in use, in order:
	// "guide_id", "name", "number".
	Methods []string `json:"methods"`
	// FuzzyAccept is the score at or above which a similar-name match
	// applies without an admin (0: never, the default).
	FuzzyAccept int `json:"fuzzy_accept"`
}

// DefaultMethods is the automatic matching order; "fuzzy" also suggests
// similar names (taken on their own at FuzzyAccept or more).
var DefaultMethods = []string{"guide_id", "name", "number", "fuzzy"}

// LoadGuideSettings reads the guide setting.
func LoadGuideSettings(ctx context.Context, q querier) (GuideSettings, error) {
	var raw string
	gs := GuideSettings{Methods: DefaultMethods}
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'guide'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return gs, nil
	}
	if err != nil {
		return gs, err
	}
	if err := json.Unmarshal([]byte(raw), &gs); err != nil {
		return GuideSettings{Methods: DefaultMethods}, nil
	}
	if gs.Methods == nil {
		gs.Methods = DefaultMethods
	}
	return gs, nil
}

// LoadLineup reads the stored lineup configuration.
func LoadLineup(ctx context.Context, q querier) (lineup.Config, error) {
	cfg := lineup.Config{Defaults: map[string]lineup.Default{}, Edits: map[lineup.Key]lineup.Edit{},
		Matches: map[lineup.Key]lineup.GuideMatch{}, Waiting: map[lineup.Key]bool{}, Icons: map[[2]string]string{}}
	each := func(query string, scan func(*sql.Rows) error) error {
		rows, err := q.QueryContext(ctx, query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if err := scan(rows); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	err := errors.Join(
		each(`SELECT source_id, unmatched, hold_new, logos FROM channel_source_defaults`, func(r *sql.Rows) error {
			var id string
			var d lineup.Default
			if err := r.Scan(&id, &d.Unmatched, &d.HoldNew, &d.Logos); err != nil {
				return err
			}
			cfg.Defaults[id] = d
			return nil
		}),
		each(`SELECT id, enabled, match, action FROM channel_rules ORDER BY position, id`, func(r *sql.Rows) error {
			var rl lineup.Rule
			var m, a string
			if err := r.Scan(&rl.ID, &rl.Enabled, &m, &a); err != nil {
				return err
			}
			if json.Unmarshal([]byte(m), &rl.Match) != nil || json.Unmarshal([]byte(a), &rl.Action) != nil {
				return nil
			}
			cfg.Rules = append(cfg.Rules, rl)
			return nil
		}),
		each(`SELECT id, kind, name, position, number_from FROM channel_groups ORDER BY position, id`, func(r *sql.Rows) error {
			var g lineup.Group
			var from sql.NullFloat64
			if err := r.Scan(&g.ID, &g.Kind, &g.Name, &g.Position, &from); err != nil {
				return err
			}
			if from.Valid {
				g.NumberFrom = &from.Float64
			}
			cfg.Groups = append(cfg.Groups, g)
			return nil
		}),
		each(`SELECT COALESCE(source_id, ''), text, place FROM channel_name_strip WHERE enabled = 1 ORDER BY position, id`, func(r *sql.Rows) error {
			var s lineup.Strip
			if err := r.Scan(&s.SourceID, &s.Text, &s.Place); err != nil {
				return err
			}
			cfg.Strips = append(cfg.Strips, s)
			return nil
		}),
		each(`SELECT source_id, item_id, name, number, group_id, image, hidden, guide_mode, guide_id, guide_channel,
				offset_min, placeholder FROM channel_edits`, func(r *sql.Rows) error {
			var k lineup.Key
			var name, group, image, mode, gid, gch sql.NullString
			var num sql.NullFloat64
			var hidden sql.NullBool
			var off, ph sql.NullInt64
			if err := r.Scan(&k.SourceID, &k.ItemID, &name, &num, &group, &image, &hidden, &mode, &gid, &gch, &off, &ph); err != nil {
				return err
			}
			cfg.Edits[k] = lineup.Edit{Name: nstr(name), Number: nfloat(num), Group: nstr(group), Image: nstr(image),
				Hidden: nbool(hidden), GuideMode: nstr(mode), GuideID: nstr(gid), GuideChan: nstr(gch),
				OffsetMin: nint(off), Placeholder: nint(ph)}
			return nil
		}),
		each(`SELECT cg.source_id, cg.item_id, cg.guide_id, cg.channel_id, cg.method, COALESCE(gc.icon, '')
				FROM channel_guides cg LEFT JOIN guide_channels gc ON gc.guide_id = cg.guide_id AND gc.channel_id = cg.channel_id
				WHERE cg.guide_id IS NOT NULL`, func(r *sql.Rows) error {
			var k lineup.Key
			var m lineup.GuideMatch
			if err := r.Scan(&k.SourceID, &k.ItemID, &m.GuideID, &m.ChannelID, &m.Method, &m.Icon); err != nil {
				return err
			}
			cfg.Matches[k] = m
			return nil
		}),
		each(`SELECT gc.guide_id, gc.channel_id, gc.icon FROM channel_edits e
				JOIN guide_channels gc ON gc.guide_id = e.guide_id AND gc.channel_id = e.guide_channel
				WHERE e.guide_mode = 'manual' AND gc.icon <> ''`, func(r *sql.Rows) error {
			var g, c, icon string
			if err := r.Scan(&g, &c, &icon); err != nil {
				return err
			}
			cfg.Icons[[2]string{g, c}] = icon
			return nil
		}),
		each(`SELECT id, COALESCE(source_id, ''), offset_min, enabled FROM guide_sources ORDER BY position, id`, func(r *sql.Rows) error {
			var g lineup.Guide
			if err := r.Scan(&g.ID, &g.SourceID, &g.OffsetMin, &g.Enabled); err != nil {
				return err
			}
			cfg.Guides = append(cfg.Guides, g)
			return nil
		}),
		each(`SELECT source_id, item_id FROM channel_review WHERE reviewed_at IS NULL`, func(r *sql.Rows) error {
			var k lineup.Key
			if err := r.Scan(&k.SourceID, &k.ItemID); err != nil {
				return err
			}
			cfg.Waiting[k] = true
			return nil
		}),
	)
	if err != nil {
		return cfg, err
	}
	gs, err := LoadGuideSettings(ctx, q)
	if err != nil {
		return cfg, err
	}
	cfg.PlaceholderMin = gs.PlaceholderMin
	return cfg, nil
}

func nstr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	return &v.String
}

func nfloat(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	return &v.Float64
}

func nbool(v sql.NullBool) *bool {
	if !v.Valid {
		return nil
	}
	return &v.Bool
}

func nint(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int64)
	return &n
}

// loadSrcChannels reads every indexed channel as its source sent it.
func loadSrcChannels(ctx context.Context, q querier) ([]srcChannel, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.source_id, s.view_key, s.item_id, s.title, s.number, s.category,
			COALESCE(g.name, ''), COALESCE(g.position, 1 << 30), s.image, s.epg_id, s.catchup_days, s.remote, s.added,
			s.year, s.rating, s.genres, s.parent_id, s.tmdb, s.imdb, s.tvdb, s.ratings
		FROM catalog_channel_src s
		LEFT JOIN catalog_channel_groups g ON g.source_id = s.source_id AND g.view_key = s.view_key AND g.category_id = s.category
		ORDER BY s.source_id, s.view_key, s.item_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []srcChannel
	for rows.Next() {
		var s srcChannel
		if err := rows.Scan(&s.ch.SourceID, &s.view, &s.ch.ItemID, &s.ch.Title, &s.ch.Number, &s.ch.Category,
			&s.ch.GroupName, &s.position, &s.ch.Image, &s.ch.EPGID, &s.catchup, &s.remote, &s.added,
			&s.year, &s.rating, &s.genres, &s.parentID, &s.ids[0], &s.ids[1], &s.ids[2], &s.ratings); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// writeSrc replaces a slice's source channels and groups.
func writeSrc(ctx context.Context, tx *sql.Tx, sc Scope, chans []*row, groups []catRow) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_channel_src WHERE source_id = ? AND view_key = ?`, sc.SourceID, sc.ViewKey); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_channel_groups WHERE source_id = ? AND view_key = ?`, sc.SourceID, sc.ViewKey); err != nil {
		return err
	}
	for i := 0; i < len(chans); i += writeChunk {
		batch := chans[i:min(i+writeChunk, len(chans))]
		vals := make([][]any, len(batch))
		for j, r := range batch {
			vals[j] = []any{r.key.ItemID, r.title, r.number, r.category, r.image, r.epgID, r.catchup, b2i(r.remote), r.added,
				r.year, r.rating, r.genres, r.parentID, r.ids[0], r.ids[1], r.ids[2], r.ratings}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_channel_src (source_id, view_key, item_id, title, number,
				category, image, epg_id, catchup_days, remote, added, year, rating, genres, parent_id, tmdb, imdb, tvdb, ratings)
			SELECT ?, ?, j.value ->> 0, j.value ->> 1, CAST(j.value ->> 2 AS DOUBLE PRECISION), j.value ->> 3, j.value ->> 4, j.value ->> 5,
				CAST(j.value ->> 6 AS BIGINT), CAST(j.value ->> 7 AS BIGINT), CAST(j.value ->> 8 AS BIGINT), CAST(j.value ->> 9 AS BIGINT), CAST(j.value ->> 10 AS DOUBLE PRECISION), j.value ->> 11, j.value ->> 12,
				j.value ->> 13, j.value ->> 14, j.value ->> 15, j.value ->> 16 FROM json_each(?) j`, sc.SourceID, sc.ViewKey, mustJSON(vals)); err != nil {
			return err
		}
	}
	if len(groups) > 0 {
		vals := make([][]any, len(groups))
		for i, g := range groups {
			vals[i] = []any{g.id, g.name, g.position}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_channel_groups (source_id, view_key, category_id, name, position)
			SELECT ?, ?, j.value ->> 0, j.value ->> 1, CAST(j.value ->> 2 AS BIGINT) FROM json_each(?) j`, sc.SourceID, sc.ViewKey, mustJSON(vals)); err != nil {
			return err
		}
	}
	return nil
}

// writeLineup stores a slice's channels as its source sent them and, when
// the slice has or had channels, applies the lineup.
func writeLineup(ctx context.Context, tx *sql.Tx, s *slice) (int, error) {
	sc := Scope{s.src.ID(), s.view}
	var had bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM catalog_channel_src WHERE source_id = ? AND view_key = ?)
		OR EXISTS (SELECT 1 FROM catalog_items WHERE source_id = ? AND view_key = ? AND kind = 'channel')`,
		sc.SourceID, sc.ViewKey, sc.SourceID, sc.ViewKey).Scan(&had); err != nil {
		return 0, err
	}
	if !had && len(s.chans) == 0 {
		return 0, nil
	}
	if err := writeSrc(ctx, tx, sc, s.chans, s.chanCats); err != nil {
		return 0, err
	}
	return applyLineup(ctx, tx, s.at)
}

// channelRow is the catalog row an effective channel becomes.
func channelRow(s srcChannel, r lineup.Result) *row {
	out := &row{
		key:       ItemKey{s.ch.SourceID, s.view, s.ch.ItemID},
		kind:      source.KindChannel,
		title:     r.Title,
		sortTitle: sortTitle(r.Title),
		category:  r.Category,
		number:    finite(r.Number),
		image:     r.Image,
		year:      s.year,
		rating:    s.rating,
		genres:    s.genres,
		added:     s.added,
		parentID:  s.parentID,
		epgID:     r.EPGID,
		catchup:   s.catchup,
		remote:    s.remote,
		ids:       s.ids,
		ratings:   s.ratings,
	}
	out.dedupKey = string(out.kind) + ":item:" + out.key.SourceID + keySep + out.key.ViewKey + keySep + out.key.ItemID
	out.hash = out.contentHash()
	return out
}

// ApplyLineup rewrites every channel from its source's values and the
// stored lineup, after an admin changed the lineup. It returns how many
// catalog rows changed.
func (c *Catalog) ApplyLineup(ctx context.Context) (int, error) {
	c.write.Lock()
	defer c.write.Unlock()
	if err := c.tuneWriter(ctx); err != nil {
		return 0, err
	}
	var n int
	err := c.st.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		n, err = applyLineup(ctx, tx, unix(c.now()))
		return err
	})
	return n, err
}

// applyLineup works out every channel and writes what changed: channel
// rows of catalog_items, channel categories, new channels' review state and
// edits whose channel vanished.
func applyLineup(ctx context.Context, tx *sql.Tx, at int64) (int, error) {
	src, err := loadSrcChannels(ctx, tx)
	if err != nil {
		return 0, err
	}
	// New channels: waiting for review where their source holds new
	// channels, else reviewed on arrival.
	if _, err := tx.ExecContext(ctx, `INSERT INTO channel_review (source_id, item_id, first_seen, reviewed_at)
		SELECT DISTINCT s.source_id, s.item_id, CAST(?1 AS BIGINT),
			CASE WHEN COALESCE(d.hold_new, 0) = 1 THEN NULL ELSE CAST(?1 AS BIGINT) END
		FROM catalog_channel_src s LEFT JOIN channel_source_defaults d ON d.source_id = s.source_id
		WHERE true ON CONFLICT DO NOTHING`, at); err != nil {
		return 0, err
	}
	cfg, err := LoadLineup(ctx, tx)
	if err != nil {
		return 0, err
	}
	l, err := lineup.Compile(cfg)
	if err != nil {
		return 0, err
	}
	chans := make([]lineup.Channel, len(src))
	for i, s := range src {
		chans[i] = s.ch
	}
	res := l.Apply(chans)

	// Edits whose channel is gone from an indexed, enabled source.
	if _, err := tx.ExecContext(ctx, `UPDATE channel_edits SET lost_at = ?
		WHERE lost_at IS NULL
		AND source_id IN (SELECT v.source_id FROM catalog_views v JOIN sources s ON s.id = v.source_id WHERE s.enabled = 1 AND v.indexed_at > 0)
		AND NOT EXISTS (SELECT 1 FROM catalog_channel_src s WHERE s.source_id = channel_edits.source_id AND s.item_id = channel_edits.item_id)`, at); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE channel_edits SET lost_at = NULL
		WHERE lost_at IS NOT NULL
		AND EXISTS (SELECT 1 FROM catalog_channel_src s WHERE s.source_id = channel_edits.source_id AND s.item_id = channel_edits.item_id)`); err != nil {
		return 0, err
	}

	// The rows viewers should see.
	want := make(map[ItemKey]*row, len(src))
	for i, s := range src {
		if res[i].Hidden {
			continue
		}
		r := channelRow(s, res[i])
		want[r.key] = r
	}
	type have struct {
		id   int64
		hash int64
	}
	cur := map[ItemKey]have{}
	rows, err := tx.QueryContext(ctx, `SELECT id, source_id, view_key, item_id, row_hash FROM catalog_items WHERE kind = 'channel'`)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var k ItemKey
		var h have
		if err := rows.Scan(&h.id, &k.SourceID, &k.ViewKey, &k.ItemID, &h.hash); err != nil {
			rows.Close()
			return 0, err
		}
		cur[k] = h
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	// A slice's channels are only written once its view row exists (the
	// first index of a large slice writes it part way through).
	views := map[Scope]bool{}
	vrows, err := tx.QueryContext(ctx, `SELECT source_id, view_key FROM catalog_views`)
	if err != nil {
		return 0, err
	}
	for vrows.Next() {
		var s Scope
		if err := vrows.Scan(&s.SourceID, &s.ViewKey); err != nil {
			vrows.Close()
			return 0, err
		}
		views[s] = true
	}
	vrows.Close()
	var del []int64
	for k, h := range cur {
		if w, ok := want[k]; !ok || w.hash != h.hash {
			del = append(del, h.id)
		}
	}
	var ins []*row
	for k, w := range want {
		if h, ok := cur[k]; (!ok || h.hash != w.hash) && views[k.Scope()] {
			ins = append(ins, w)
		}
	}
	sort.Slice(ins, func(i, j int) bool {
		a, b := ins[i].key, ins[j].key
		if a.SourceID != b.SourceID {
			return a.SourceID < b.SourceID
		}
		if a.ViewKey != b.ViewKey {
			return a.ViewKey < b.ViewKey
		}
		return a.ItemID < b.ItemID
	})
	if len(del) > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_items WHERE id IN (SELECT CAST(value AS BIGINT) FROM json_each(?))`, mustJSON(del)); err != nil {
			return 0, err
		}
	}
	if err := insertRows(ctx, tx, rowValues(ins, at)); err != nil {
		return 0, err
	}
	if err := writeChannelCategories(ctx, tx, src, res, cfg.Groups); err != nil {
		return 0, err
	}
	return len(del) + len(ins) - min(len(del), len(ins)), nil
}

// writeChannelCategories rewrites every slice's channel categories: custom
// groups first, in their order, then the source's groups in the source's
// order. A source group the lineup emptied is left out; one the source
// sent empty stays, as before.
func writeChannelCategories(ctx context.Context, tx *sql.Tx, src []srcChannel, res []lineup.Result, groups []lineup.Group) error {
	type catKey struct {
		sc Scope
		id string
	}
	shown := map[catKey]int{}
	sent := map[catKey]int{}
	for i, s := range src {
		sc := Scope{s.ch.SourceID, s.view}
		sent[catKey{sc, s.ch.Category}]++
		if !res[i].Hidden && res[i].Category != "" {
			shown[catKey{sc, res[i].Category}]++
		}
	}
	type cat struct {
		sc       Scope
		id, name string
		position int
		items    int
	}
	var out []cat
	rows, err := tx.QueryContext(ctx, `SELECT g.source_id, g.view_key, g.category_id, g.name, g.position
		FROM catalog_channel_groups g JOIN catalog_views v ON v.source_id = g.source_id AND v.view_key = g.view_key`)
	if err != nil {
		return err
	}
	scopes := map[Scope]bool{}
	for rows.Next() {
		var c cat
		if err := rows.Scan(&c.sc.SourceID, &c.sc.ViewKey, &c.id, &c.name, &c.position); err != nil {
			rows.Close()
			return err
		}
		scopes[c.sc] = true
		k := catKey{c.sc, c.id}
		c.items = shown[k]
		if c.items == 0 && sent[k] > 0 {
			continue
		}
		out = append(out, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for i, s := range src {
		scopes[Scope{s.ch.SourceID, s.view}] = true
		_ = i
	}
	for sc := range scopes {
		for _, g := range groups {
			if g.Kind == "list" {
				continue
			}
			id := lineup.GroupCategory(g.ID)
			if n := shown[catKey{sc, id}]; n > 0 {
				out = append(out, cat{sc: sc, id: id, name: g.Name, position: g.Position - (1 << 20), items: n})
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_categories WHERE kind = 'channel'`); err != nil {
		return err
	}
	for i := 0; i < len(out); i += writeChunk {
		batch := out[i:min(i+writeChunk, len(out))]
		vals := make([][]any, len(batch))
		for j, c := range batch {
			vals[j] = []any{c.sc.SourceID, c.sc.ViewKey, c.id, c.name, c.position, c.items}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_categories (source_id, view_key, kind, category_id, name, position, items)
			SELECT j.value ->> 0, j.value ->> 1, 'channel', j.value ->> 2, j.value ->> 3, CAST(j.value ->> 4 AS BIGINT), CAST(j.value ->> 5 AS BIGINT)
			FROM json_each(?) j WHERE EXISTS (SELECT 1 FROM catalog_views v WHERE v.source_id = j.value ->> 0 AND v.view_key = j.value ->> 1)`,
			mustJSON(vals)); err != nil {
			return fmt.Errorf("channel categories: %w", err)
		}
	}
	return nil
}

// LineupChannel is one channel as the admin's channels page shows it.
type LineupChannel struct {
	View      string
	Source    lineup.Channel
	Result    lineup.Result
	Edited    bool
	CatchupOK bool
}

// LineupState is every channel with the configuration it was worked out
// from, computed without writing anything.
type LineupState struct {
	Config   lineup.Config
	Lineup   *lineup.Lineup
	Channels []LineupChannel
}

// Lineup works out every channel as ApplyLineup would, from the stored
// configuration, for the admin pages. One row per channel: a per-user
// source indexed in several views gives its first view's copy.
func (c *Catalog) Lineup(ctx context.Context) (*LineupState, error) {
	return c.LineupWith(ctx, nil)
}

// LineupWith is Lineup with the configuration changed by edit first, for a
// preview.
func (c *Catalog) LineupWith(ctx context.Context, edit func(*lineup.Config)) (*LineupState, error) {
	src, err := loadSrcChannels(ctx, c.st.R)
	if err != nil {
		return nil, err
	}
	cfg, err := LoadLineup(ctx, c.st.R)
	if err != nil {
		return nil, err
	}
	if edit != nil {
		edit(&cfg)
	}
	l, err := lineup.Compile(cfg)
	if err != nil {
		return nil, err
	}
	seen := map[lineup.Key]bool{}
	var chans []lineup.Channel
	var keep []srcChannel
	for _, s := range src {
		if seen[s.ch.Key] {
			continue
		}
		seen[s.ch.Key] = true
		chans = append(chans, s.ch)
		keep = append(keep, s)
	}
	res := l.Apply(chans)
	st := &LineupState{Config: cfg, Lineup: l, Channels: make([]LineupChannel, len(chans))}
	for i := range chans {
		_, edited := cfg.Edits[chans[i].Key]
		st.Channels[i] = LineupChannel{View: keep[i].view, Source: chans[i], Result: res[i], Edited: edited,
			CatchupOK: keep[i].catchup > 0}
	}
	return st, nil
}
