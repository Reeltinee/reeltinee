package catalog

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"slices"
	"strings"

	"modernc.org/sqlite"

	"github.com/reeltinee/reeltinee/internal/source"
)

// SQLite's own lower() folds ASCII only, so a category named "NIÑOS" would
// never match "niños". kidslower is strings.ToLower, which is what the
// names a restriction lists are folded with.
func init() {
	sqlite.MustRegisterDeterministicScalarFunction("kidslower", 1,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			switch v := args[0].(type) {
			case string:
				return strings.ToLower(v), nil
			case []byte:
				return strings.ToLower(string(v)), nil
			}
			return args[0], nil
		})
}

// Restriction is a kids profile: what a restricted person may read, on top
// of their scopes. Every query built from an Access with one leaves out
// what it forbids, so no listing, search, detail or row can show it.
type Restriction struct {
	// MaxAge is the highest age rating allowed: a film or series is
	// listed when ContentAge says it is meant for MaxAge or younger.
	// 0 allows only titles for all ages.
	MaxAge int
	// AllowUnrated lists films and series with no rating, or one
	// ContentAge doesn't understand.
	AllowUnrated bool
	// LiveCategories are the names of the channel categories (groups)
	// whose channels are allowed, compared without regard to case. Nil
	// or empty allows no channel.
	LiveCategories []string
}

// AllowsAge reports whether a title of ContentAge age may be listed.
func (r *Restriction) AllowsAge(age int) bool {
	if r == nil {
		return true
	}
	if age == Unrated {
		return r.AllowUnrated
	}
	return age >= 0 && age <= r.MaxAge
}

// AllowsRating is AllowsAge for a rating as a source writes it.
func (r *Restriction) AllowsRating(rating string) bool { return r.AllowsAge(ContentAge(rating)) }

// restrictCond is the condition that row alias meets a's restriction: a
// channel is in an allowed category, anything else has an allowed age. The
// named arguments are kidsArgs'. It is "" without a restriction.
func (a Access) restrictCond(alias string) string {
	if a.Kids == nil {
		return ""
	}
	return fmt.Sprintf(`(CASE WHEN %[1]s.kind = 'channel' THEN EXISTS (
			SELECT 1 FROM catalog_categories kc WHERE kc.source_id = %[1]s.source_id AND kc.view_key = %[1]s.view_key
			AND kc.kind = 'channel' AND kc.category_id = %[1]s.category
			AND kidslower(kc.name) IN (SELECT value FROM json_each(:klive)))
		ELSE (%[1]s.content_age BETWEEN 0 AND :kmax OR (:kunr = 1 AND %[1]s.content_age = -1)) END)`, alias)
}

// restrictAnd is restrictCond as a clause to add to a WHERE: " AND (...)",
// or "".
func (a Access) restrictAnd(alias string) string {
	if c := a.restrictCond(alias); c != "" {
		return " AND " + c
	}
	return ""
}

// kidsArgs are the named arguments of restrictCond; none without a
// restriction.
func (a Access) kidsArgs() []any {
	if a.Kids == nil {
		return nil
	}
	live := make([]string, 0, len(a.Kids.LiveCategories))
	for _, n := range a.Kids.LiveCategories {
		live = append(live, strings.ToLower(n))
	}
	slices.Sort(live)
	return []any{sql.Named("klive", mustJSON(live)), sql.Named("kmax", a.Kids.MaxAge),
		sql.Named("kunr", a.Kids.AllowUnrated)}
}

// Allowed reports whether the item is indexed in one of a's scopes (known)
// and, if so, whether a's restriction lets the person see it. Without a
// restriction an indexed item in scope is allowed. An item that isn't
// indexed (an episode or season, which sources list themselves) is not
// known: the caller decides from its series.
func (c *Catalog) Allowed(ctx context.Context, a Access, key ItemKey) (known, allowed bool, err error) {
	if !slices.Contains(a.Scopes, key.Scope()) {
		return false, false, nil
	}
	cond := a.restrictCond("i")
	if cond == "" {
		cond = "1"
	}
	args := append(a.kidsArgs(), sql.Named("src", key.SourceID), sql.Named("view", key.ViewKey), sql.Named("item", key.ItemID))
	err = c.st.R.QueryRowContext(ctx, `SELECT `+cond+` FROM catalog_items i
		WHERE i.source_id = :src AND i.view_key = :view AND i.item_id = :item`, args...).Scan(&allowed)
	if err == sql.ErrNoRows {
		return false, false, nil
	}
	return err == nil, allowed, err
}

// CopyAges are the ContentAge of every copy of the film or series with ids
// that a's scopes hold (and of the copies dedup groups with them), whether
// or not a's restriction would list it: a title is as old as its oldest
// rating. Nothing matching is no ages.
func (c *Catalog) CopyAges(ctx context.Context, a Access, kind source.ItemKind, ids source.ProviderIDs) ([]int, error) {
	args, ok := copyArgs(a, kind, ids)
	if !ok {
		return nil, nil
	}
	rows, err := c.st.R.QueryContext(ctx, accessCTEs+`,
		m (id, dedup_key, dup) AS MATERIALIZED (
			SELECT i.id, i.dedup_key, i.dup FROM catalog_items i JOIN sc ON sc.source_id = i.source_id AND sc.view_key = i.view_key
			WHERE i.kind = :kind AND `+copyCond+`
		)
		SELECT i.content_age FROM catalog_items i JOIN sc isc ON isc.source_id = i.source_id AND isc.view_key = i.view_key
		WHERE i.kind = :kind AND (i.id IN (SELECT id FROM m) OR (i.dup = 1 AND i.dedup_key IN (SELECT dedup_key FROM m WHERE dup = 1)))`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var age int
		if err := rows.Scan(&age); err != nil {
			return nil, err
		}
		out = append(out, age)
	}
	return out, rows.Err()
}

// CategoriesFor is Categories in a's scopes. With a restriction, a
// category counts only what a's restriction lists and is left out with
// nothing to show.
func (c *Catalog) CategoriesFor(ctx context.Context, a Access, kind source.ItemKind) ([]Category, error) {
	cs, err := c.Categories(ctx, a.Scopes, kind)
	if err != nil || a.Kids == nil || len(cs) == 0 {
		return cs, err
	}
	pairs := make([][2]string, 0, len(a.Scopes))
	for _, s := range uniqueScopes(a.Scopes) {
		pairs = append(pairs, [2]string{s.SourceID, s.ViewKey})
	}
	rows, err := c.st.R.QueryContext(ctx, `SELECT i.source_id, i.view_key, i.kind, i.category, COUNT(*)
		FROM json_each(:pairs) s JOIN catalog_items i ON i.source_id = s.value ->> 0 AND i.view_key = s.value ->> 1
		WHERE i.category <> ''`+a.restrictAnd("i")+` GROUP BY i.source_id, i.view_key, i.kind, i.category`,
		append(a.kidsArgs(), sql.Named("pairs", mustJSON(pairs)))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type key struct{ src, view, kind, id string }
	count := map[key]int{}
	for rows.Next() {
		var k key
		var n int
		if err := rows.Scan(&k.src, &k.view, &k.kind, &k.id, &n); err != nil {
			return nil, err
		}
		count[key{k.src, k.view, k.kind, k.id}] = n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := cs[:0]
	for _, ct := range cs {
		if n := count[key{ct.SourceID, ct.ViewKey, string(ct.Kind), ct.ID}]; n > 0 {
			ct.Items = n
			out = append(out, ct)
		}
	}
	return out, nil
}
