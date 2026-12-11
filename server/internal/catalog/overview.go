package catalog

import (
	"context"
	"database/sql"

	"github.com/reeltinee/reeltinee/internal/source"
)

// OlderBefore is the first year of the first decade Overview counts on
// its own; titles from before it are counted together as Decade 0.
const OlderBefore = 1970

// GenreArt is a genre, how many titles carry it, and the title whose
// artwork stands for it.
type GenreArt struct {
	Name  string
	Items int
	// Key and Image are the chosen title's copy and its image as the
	// source gives it; empty when no title of the genre has one.
	Key   ItemKey
	Image string
}

// DecadeCount is how many titles came out in a decade: Decade is its first
// year, or 0 for every title before OlderBefore.
type DecadeCount struct {
	Decade int
	Items  int
}

// genreArtChoices is how many of a genre's best titles Overview looks
// through for artwork no commoner genre shows.
const genreArtChoices = 8

// Overview is what a library's landing page shows of one kind.
type Overview struct {
	// Genres are every genre, most common first.
	Genres []GenreArt
	// Decades are newest first, Decade 0 last. Titles of unknown year
	// are in none.
	Decades []DecadeCount
}

// Overview counts the films or series in the caller's scopes by genre and
// by decade, each title once as List lists it, and picks each genre's
// artwork: the best-rated of its titles with an image, else the most
// recently added, preferring a copy from one of the owned sources (the
// person's media libraries rather than IPTV). A title already standing for
// a commoner genre is passed over for the genre's next best, among its
// first few, so tiles side by side don't repeat a poster.
func (c *Catalog) Overview(ctx context.Context, a Access, kind source.ItemKind, owned []string) (Overview, error) {
	var out Overview
	if !deduped(kind) || len(a.Scopes) == 0 {
		return out, nil
	}
	if owned == nil {
		owned = []string{}
	}
	args := append(accessArgs(a), sql.Named("kind", string(kind)), sql.Named("owned", mustJSON(owned)),
		sql.Named("older", OlderBefore))
	visible := accessCTEs + `,
v AS MATERIALIZED (
	SELECT i.source_id, i.view_key, i.item_id, i.year, i.rating, i.added, i.image, i.genres,
		i.source_id IN (SELECT value FROM json_each(:owned)) AS owned
	FROM catalog_items i JOIN sc ON sc.source_id = i.source_id AND sc.view_key = i.view_key
	WHERE i.kind = :kind AND ` + hiddenSQL(a, "sc.pref") + a.restrictAnd("i") + `
)`
	rows, err := c.st.R.QueryContext(ctx, visible+`
SELECT name, n, source_id, view_key, item_id, image FROM (
	SELECT g.value AS name, count(*) OVER (PARTITION BY g.value) AS n, v.source_id, v.view_key, v.item_id, v.image,
		row_number() OVER (PARTITION BY g.value
			ORDER BY v.image <> '' DESC, v.owned DESC, v.rating DESC, v.added DESC, v.source_id, v.view_key, v.item_id) AS rn
	FROM v, json_each(v.genres) g
) WHERE rn <= :choices ORDER BY n DESC, name, rn`, append(args, sql.Named("choices", genreArtChoices))...)
	if err != nil {
		return out, err
	}
	// Rows come a genre at a time, its candidates best first. used holds
	// the images already taken; taken whether this genre has one yet.
	used := map[string]bool{}
	taken := false
	for rows.Next() {
		var g GenreArt
		if err := rows.Scan(&g.Name, &g.Items, &g.Key.SourceID, &g.Key.ViewKey, &g.Key.ItemID, &g.Image); err != nil {
			rows.Close()
			return out, err
		}
		if g.Image == "" {
			g.Key = ItemKey{}
		}
		last := len(out.Genres) - 1
		switch {
		case last < 0 || out.Genres[last].Name != g.Name:
			// The genre's best: kept unless a commoner genre has its image
			// and a later candidate is free.
			out.Genres = append(out.Genres, g)
			taken = g.Image == "" || !used[g.Image]
		case !taken && g.Image != "" && !used[g.Image]:
			out.Genres[last].Key, out.Genres[last].Image = g.Key, g.Image
			taken = true
		default:
			continue
		}
		if taken && g.Image != "" {
			used[out.Genres[len(out.Genres)-1].Image] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows, err = c.st.R.QueryContext(ctx, visible+`
SELECT d, n FROM (SELECT CASE WHEN year < :older THEN 0 ELSE year / 10 * 10 END AS d, count(*) AS n FROM v
WHERE year > 0 GROUP BY 1) AS decades ORDER BY d = 0, d DESC`, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var d DecadeCount
		if err := rows.Scan(&d.Decade, &d.Items); err != nil {
			return out, err
		}
		out.Decades = append(out.Decades, d)
	}
	return out, rows.Err()
}
