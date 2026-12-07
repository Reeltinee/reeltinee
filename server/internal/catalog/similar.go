package catalog

import (
	"context"
	"database/sql"

	"github.com/reeltinee/reeltinee/internal/source"
)

// maxSimilarGenres bounds the genres a Similar query matches on.
const maxSimilarGenres = 20

// Similar lists films or series of kind, in the caller's scopes, that
// share a genre with genres: the most genres shared first, then the
// nearest year to year (if both are known), the best rated and the title.
// It is the index's own "more like this", for sources that suggest
// nothing themselves. Copies hidden by the dedup are left out, as List
// leaves them out, and so is every copy of each item in exclude (the
// film the list is for, say), at most limit (at most 100) in all.
func (c *Catalog) Similar(ctx context.Context, a Access, kind source.ItemKind, genres []string, year int, exclude []ItemKey, limit int) ([]Entry, error) {
	if !deduped(kind) || len(genres) == 0 || limit <= 0 || len(a.Scopes) == 0 {
		return nil, nil
	}
	genres = genres[:min(len(genres), maxSimilarGenres)]
	ex := make([][3]string, 0, len(exclude))
	for _, k := range exclude {
		ex = append(ex, [3]string{k.SourceID, k.ViewKey, k.ItemID})
	}
	args := append(accessArgs(a), sql.Named("kind", string(kind)), sql.Named("genres", mustJSON(genres)),
		sql.Named("year", year), sql.Named("exclude", mustJSON(ex)), sql.Named("lim", min(limit, 100)))
	got, err := c.queryEntries(ctx, accessCTEs+`,
ex (source_id, view_key, item_id) AS MATERIALIZED (
	SELECT value ->> 0, value ->> 1, value ->> 2 FROM json_each(:exclude)
),
exd (dedup_key) AS MATERIALIZED (
	SELECT i.dedup_key FROM ex
	JOIN catalog_items i ON i.source_id = ex.source_id AND i.view_key = ex.view_key AND i.item_id = ex.item_id
	WHERE i.dup = 1
),
hits (id, shared) AS MATERIALIZED (
	SELECT i.id, count(DISTINCT g.value)
	FROM sc CROSS JOIN catalog_items i ON i.source_id = sc.source_id AND i.view_key = sc.view_key AND i.kind = :kind,
		json_each(i.genres) g
	WHERE g.value IN (SELECT value FROM json_each(:genres))`+a.restrictAnd("i")+`
	GROUP BY i.id
)
SELECT `+itemCols+`
FROM hits h
CROSS JOIN catalog_items i ON i.id = h.id
CROSS JOIN sc isc ON isc.source_id = i.source_id AND isc.view_key = i.view_key
WHERE NOT EXISTS (SELECT 1 FROM ex WHERE ex.source_id = i.source_id AND ex.view_key = i.view_key AND ex.item_id = i.item_id)
	AND NOT (i.dup = 1 AND i.dedup_key IN (SELECT dedup_key FROM exd))
	AND `+hiddenSQL(a, "isc.pref")+`
ORDER BY h.shared DESC,
	CASE WHEN :year > 0 AND i.year > 0 THEN abs(i.year - :year) ELSE 1000 END,
	i.rating DESC, i.sort_title, i.source_id, i.view_key, i.item_id
LIMIT :lim`, args)
	if err != nil {
		return nil, err
	}
	if err := c.fillAlsoIn(ctx, a, got); err != nil {
		return nil, err
	}
	return entries(got), nil
}
