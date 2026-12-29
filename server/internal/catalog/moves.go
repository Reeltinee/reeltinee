package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/reeltinee/reeltinee/internal/source"
)

// movedColumn is a table column that holds a source's item IDs: the source
// column beside it, and the other columns of the key it is part of (a row
// already under the new ID with the same key keeps the old row from moving).
type movedColumn struct {
	table, source, item string
	keys                []string
}

// movedColumns is everything stored by a source's item ID that people
// chose or made, and must follow a channel to its new ID. The catalog's
// own copies of the listing (catalog_items, catalog_channel_src) are
// rewritten from the listing by the index that follows.
var movedColumns = []movedColumn{
	{"watch_state", "source_id", "item_id", []string{"profile_id"}},
	{"favorites", "source_id", "item_id", []string{"profile_id"}},
	{"live_views", "source_id", "item_id", []string{"profile_id"}},
	{"channel_list_items", "source_id", "item_id", []string{"list_id"}},
	{"channel_edits", "source_id", "item_id", nil},
	{"channel_review", "source_id", "item_id", nil},
	{"channel_guides", "source_id", "item_id", nil},
	{"guide_suggestions", "source_id", "item_id", nil},
	{"guide_suggestion_dismissals", "source_id", "item_id", []string{"guide_id", "channel_id"}},
	{"channel_backups", "source_id", "item_id", []string{"backup_source_id", "backup_item_id"}},
	{"channel_backups", "backup_source_id", "backup_item_id", []string{"source_id", "item_id"}},
	{"recording_series", "source_id", "channel_item", []string{"title"}},
	{"recordings", "source_id", "channel_item", nil},
	{"native_recordings", "source_id", "channel_item", nil},
	// Dialogue search's index of a film or episode (its lines hang off the
	// row, not the ID), and the series an episode's lines are found by.
	{"dialogue_items", "source_id", "item_id", nil},
	{"dialogue_items", "source_id", "catalog_item", nil},
}

// unkeyed are the columns (table.column) no unique key covers: every row
// moves.
var unkeyed = map[string]bool{"recordings.channel_item": true, "native_recordings.channel_item": true,
	"dialogue_items.catalog_item": true}

// moveItems moves what is stored under a source's old item IDs to the new
// ones, once per source and scheme (item_moves), when the source changed
// its IDs' scheme. It runs before the index writes the listing, so the
// lineup never sees the old IDs vanish (lost edits, channels held for
// review again). The caller holds c.write.
func (c *Catalog) moveItems(ctx context.Context, src source.Source, m source.ItemMover) error {
	scheme, moves, err := m.MovedItems(ctx)
	if err != nil || scheme == "" {
		return err
	}
	var done bool
	if err := c.st.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM item_moves WHERE source_id = ? AND scheme = ?)`,
		src.ID(), scheme).Scan(&done); err != nil || done {
		return err
	}
	pairs := make([][2]string, 0, len(moves))
	for old, id := range moves {
		if old != "" && id != "" && old != id {
			pairs = append(pairs, [2]string{old, id})
		}
	}
	slices.SortFunc(pairs, func(a, b [2]string) int { return strings.Compare(a[0], b[0]) })
	js := mustJSON(pairs)
	moved := map[string]int64{}
	err = c.st.Tx(ctx, func(tx *sql.Tx) error {
		if len(pairs) > 0 {
			for _, col := range movedColumns {
				n, err := moveColumn(ctx, tx, col, src.ID(), js)
				if err != nil {
					return fmt.Errorf("move %s.%s: %w", col.table, col.item, err)
				}
				moved[col.table] += n
			}
			n, err := moveHiddenChannels(ctx, tx, src.ID(), moves)
			if err != nil {
				return fmt.Errorf("move hidden channels: %w", err)
			}
			moved["user_preferences"] = n
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO item_moves (source_id, scheme, moved, moved_at) VALUES (?, ?, ?, ?)
			ON CONFLICT DO NOTHING`, src.ID(), scheme, len(pairs), unix(c.now()))
		return err
	})
	if err != nil {
		return err
	}
	args := []any{"source", src.ID(), "scheme", scheme, "ids", len(pairs)}
	for _, col := range movedColumns {
		if n := moved[col.table]; n > 0 {
			args = append(args, col.table, n)
			moved[col.table] = 0 // a table listed twice (channel_backups) logs once
		}
	}
	if n := moved["user_preferences"]; n > 0 {
		args = append(args, "user_preferences", n)
	}
	c.log.Info("catalog moved item IDs", args...)
	return nil
}

// moveColumn moves one column's old IDs (js: [[old, new], ...]) and returns
// how many rows moved. A row whose key is already taken under the new ID
// stays where it is.
func moveColumn(ctx context.Context, tx *sql.Tx, col movedColumn, sourceID, js string) (int64, error) {
	t, s, it := col.table, col.source, col.item
	q := `UPDATE ` + t + ` SET ` + it + ` = (SELECT j.value ->> 1 FROM json_each(?) j WHERE j.value ->> 0 = ` + t + `.` + it + `)
		WHERE ` + s + ` = ? AND ` + it + ` IN (SELECT j.value ->> 0 FROM json_each(?) j)`
	args := []any{js, sourceID, js}
	if !unkeyed[t+"."+it] {
		var same strings.Builder
		for _, k := range col.keys {
			same.WriteString(` AND x.` + k + ` = ` + t + `.` + k)
		}
		q += ` AND NOT EXISTS (SELECT 1 FROM ` + t + ` x JOIN json_each(?) j ON j.value ->> 0 = ` + t + `.` + it + `
			WHERE x.` + s + ` = ` + t + `.` + s + ` AND x.` + it + ` = j.value ->> 1` + same.String() + `)`
		args = append(args, js)
	}
	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// moveHiddenChannels rewrites the refs of moved channels in people's
// hidden_channels preference and returns how many people's changed.
func moveHiddenChannels(ctx context.Context, tx *sql.Tx, sourceID string, moves map[string]string) (int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT profile_id, value FROM user_preferences`)
	if err != nil {
		return 0, err
	}
	type pref struct{ user, old, value string }
	var changed []pref
	for rows.Next() {
		var p pref
		if err := rows.Scan(&p.user, &p.old); err != nil {
			rows.Close()
			return 0, err
		}
		if v, ok := movedHidden(p.old, sourceID, moves); ok {
			p.value = v
			changed = append(changed, p)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, p := range changed {
		// Compared with what was read: a change made since wins.
		if _, err := tx.ExecContext(ctx, `UPDATE user_preferences SET value = ? WHERE profile_id = ? AND value = ?`,
			p.value, p.user, p.old); err != nil {
			return 0, err
		}
	}
	return int64(len(changed)), nil
}

// movedHidden is a preferences object with its hidden_channels refs moved,
// and whether any moved. Every other preference is kept as it was.
func movedHidden(value, sourceID string, moves map[string]string) (string, bool) {
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(value), &obj) != nil {
		return "", false
	}
	raw, ok := obj["hidden_channels"]
	if !ok {
		return "", false
	}
	var refs []string
	if json.Unmarshal(raw, &refs) != nil {
		return "", false
	}
	hit := false
	out := make([]string, 0, len(refs))
	seen := make(map[string]bool, len(refs))
	for _, s := range refs {
		if r, err := source.ParseRef(s); err == nil && r.Source == sourceID {
			if id, ok := moves[r.Item]; ok {
				s, hit = source.Ref{Source: sourceID, Item: id}.String(), true
			}
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if !hit {
		return "", false
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", false
	}
	obj["hidden_channels"] = b
	v, err := json.Marshal(obj)
	if err != nil {
		return "", false
	}
	return string(v), true
}
