package catalog

import (
	"context"
	"slices"
	"strconv"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
)

func channel(id, title string, num float64, cat, epg string) source.Item {
	return source.Item{ID: id, Kind: source.KindChannel, Title: title, Number: num, Category: cat, EPGID: epg,
		Image: "http://logo/" + id + ".png"}
}

func lineupSource(id string) *fakeSource {
	x := xtream(id)
	x.set("", source.Catalog{
		Categories: []source.Category{{ID: "1", Kind: source.KindChannel, Name: "US| NEWS"}, {ID: "2", Kind: source.KindChannel, Name: "US| SPORTS"},
			{ID: "3", Kind: source.KindChannel, Name: "Empty"}},
		Items: []source.Item{
			channel("10", "US| NEWSLINE HD", 10, "1", "newsline.us"),
			channel("11", "US| FOX NEWS FHD", 11, "1", "fox.us"),
			channel("20", "US| ESPN HD", 20, "2", "espn.us"),
			channel("21", "US| ESPN 2 HD", 21, "2", "espn2.us"),
			movie("m1", "Heat", 1995),
		},
	})
	return x
}

func channelTitles(t *testing.T, c *Catalog, scopes []Scope) []string {
	t.Helper()
	var out []string
	for _, e := range listAll(t, c, source.KindChannel, ListOptions{Access: Access{Scopes: scopes}}) {
		out = append(out, e.Title)
	}
	// Sorted: the tests check which channels show, not the list's order.
	slices.Sort(out)
	return out
}

func exec(t *testing.T, st *store.Store, q string, args ...any) {
	t.Helper()
	if _, err := st.W.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func TestLineupUntouchedIsTheSource(t *testing.T) {
	ctx := context.Background()
	x := lineupSource("x")
	c, st := setup(t, x)
	mustIndex(t, c, x)
	got := listAll(t, c, source.KindChannel, ListOptions{Access: Access{Scopes: shared("x")}})
	i := slices.IndexFunc(got, func(e Entry) bool { return e.Key.ItemID == "10" })
	if len(got) != 4 || i < 0 || got[i].Title != "US| NEWSLINE HD" || got[i].EPGID != "newsline.us" || got[i].Number != 10 || got[i].Category != "1" {
		t.Fatalf("channels %+v", got)
	}
	// The catalog row is exactly what the index wrote before the lineup.
	rows := buildRows(Scope{SourceID: "x"}, []source.Item{channel("10", "US| NEWSLINE HD", 10, "1", "newsline.us")}, []source.ItemKind{source.KindChannel}, 0)
	var hash int64
	st.R.QueryRow(`SELECT row_hash FROM catalog_items WHERE item_id = '10'`).Scan(&hash)
	if hash != rows[0].hash {
		t.Errorf("row hash %d, want the source's %d", hash, rows[0].hash)
	}
	cats, _ := c.Categories(ctx, shared("x"), source.KindChannel)
	var names []string
	for _, ct := range cats {
		names = append(names, ct.Name)
	}
	if !slices.Equal(names, []string{"US| NEWS", "US| SPORTS", "Empty"}) {
		t.Errorf("categories %v", names)
	}
	// Re-indexing the same lineup rewrites nothing; ApplyLineup with no
	// configuration changes nothing.
	mustIndex(t, c, x)
	runs, _ := c.Runs(ctx, "x", 1)
	if runs[0].Changed != 0 {
		t.Errorf("re-index changed %d", runs[0].Changed)
	}
	if n, err := c.ApplyLineup(ctx); err != nil || n != 0 {
		t.Errorf("apply changed %d, %v", n, err)
	}
}

func TestLineupEditsSurviveReindex(t *testing.T) {
	ctx := context.Background()
	x := lineupSource("x")
	c, st := setup(t, x)
	mustIndex(t, c, x)
	exec(t, st, `INSERT INTO channel_edits (source_id, item_id, name, number, updated_at) VALUES ('x', '10', 'NEWSLINE', 1, 0)`)
	exec(t, st, `INSERT INTO channel_edits (source_id, item_id, hidden, updated_at) VALUES ('x', '11', 1, 0)`)
	if _, err := c.ApplyLineup(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{"NEWSLINE", "US| ESPN 2 HD", "US| ESPN HD"}
	if got := channelTitles(t, c, shared("x")); !slices.Equal(got, want) {
		t.Fatalf("after edits %v, want %v", got, want)
	}
	// Hidden means gone: search and Get don't find it either.
	if got, _ := c.Search(ctx, "fox", Access{Scopes: shared("x")}, nil, 0); len(got) != 0 {
		t.Errorf("search found a hidden channel: %v", got)
	}
	if hits, _ := c.Search(ctx, "newsline", Access{Scopes: shared("x")}, nil, 0); len(hits) != 1 {
		t.Errorf("search for the new name: %v", hits)
	}
	mustIndex(t, c, x)
	if got := channelTitles(t, c, shared("x")); !slices.Equal(got, want) {
		t.Errorf("after re-index %v, want %v", got, want)
	}
	// Undoing an edit gives the source's values back.
	exec(t, st, `DELETE FROM channel_edits`)
	c.ApplyLineup(ctx)
	if got := channelTitles(t, c, shared("x")); len(got) != 4 || got[3] != "US| NEWSLINE HD" {
		t.Errorf("after undo %v", got)
	}
}

func TestLineupRulesDefaultsAndGroups(t *testing.T) {
	ctx := context.Background()
	x, y := lineupSource("x"), lineupSource("y")
	c, st := setup(t, x, y)
	mustIndex(t, c, x)
	mustIndex(t, c, y)
	// y starts hidden; a rule shows its sports; x's news are hidden.
	exec(t, st, `INSERT INTO channel_source_defaults (source_id, unmatched) VALUES ('y', 'hidden')`)
	exec(t, st, `INSERT INTO channel_groups (id, name, position, number_from, created_at) VALUES ('g1', 'Sports', 0, 100, 0)`)
	exec(t, st, `INSERT INTO channel_rules (id, position, match, action, updated_at) VALUES
		('r1', 0, '{"all":[{"field":"source","op":"is","values":["y"]},{"field":"group","op":"matches","values":["sports"]}]}', '{"do":"show"}', 0),
		('r2', 1, '{"all":[{"field":"source","op":"is","values":["x"]},{"field":"group","op":"is","values":["US| NEWS"]}]}', '{"do":"hide"}', 0),
		('r3', 2, '{"all":[{"field":"group","op":"matches","values":["sports"]}]}', '{"do":"group","group":"g1"}', 0),
		('r4', 3, '{"all":[{"field":"name","op":"matches","values":["espn"]}]}', '{"do":"rename","find":" HD$","replace":""}', 0)`)
	exec(t, st, `INSERT INTO channel_name_strip (id, position, text, place) VALUES ('s1', 0, 'US|', 'prefix')`)
	if _, err := c.ApplyLineup(ctx); err != nil {
		t.Fatal(err)
	}
	got := listAll(t, c, source.KindChannel, ListOptions{Access: Access{Scopes: shared("x", "y")}})
	var desc []string
	for _, e := range got {
		desc = append(desc, e.Key.SourceID+":"+e.Title+":"+ftoa(e.Number)+":"+e.Category)
	}
	want := []string{"x:ESPN 2:102:lineup:g1", "x:ESPN:100:lineup:g1", "y:ESPN 2:103:lineup:g1", "y:ESPN:101:lineup:g1"}
	slices.Sort(desc)
	if !slices.Equal(desc, want) {
		t.Fatalf("lineup %v\nwant %v", desc, want)
	}
	cats, _ := c.Categories(ctx, shared("x"), source.KindChannel)
	var names []string
	for _, ct := range cats {
		names = append(names, ct.ID+"="+ct.Name)
	}
	// The custom group comes first; groups the lineup emptied are gone,
	// the one the source sent empty stays.
	if !slices.Equal(names, []string{"lineup:g1=Sports", "3=Empty"}) {
		t.Errorf("categories %v", names)
	}
	// An edit's number is skipped by the range.
	exec(t, st, `INSERT INTO channel_edits (source_id, item_id, number, updated_at) VALUES ('y', '10', 101, 0)`)
	exec(t, st, `UPDATE channel_edits SET hidden = 0`)
	c.ApplyLineup(ctx)
	got = listAll(t, c, source.KindChannel, ListOptions{Access: Access{Scopes: shared("y")}})
	desc = nil
	for _, e := range got {
		desc = append(desc, e.Title+":"+ftoa(e.Number))
	}
	// x's ESPN takes 100, y's ESPN would be 101 but NEWSLINE's edit pins it.
	slices.Sort(desc)
	if !slices.Equal(desc, []string{"ESPN 2:104", "ESPN:102", "NEWSLINE HD:101"}) {
		t.Errorf("y %v", desc)
	}
}

func TestLineupHoldNewAndLostEdits(t *testing.T) {
	ctx := context.Background()
	x := lineupSource("x")
	c, st := setup(t, x)
	exec(t, st, `INSERT INTO channel_source_defaults (source_id, hold_new) VALUES ('x', 1)`)
	mustIndex(t, c, x)
	if got := channelTitles(t, c, shared("x")); len(got) != 0 {
		t.Fatalf("held channels shown: %v", got)
	}
	exec(t, st, `UPDATE channel_review SET reviewed_at = 1 WHERE item_id IN ('10', '11')`)
	exec(t, st, `INSERT INTO channel_edits (source_id, item_id, name, updated_at) VALUES ('x', '20', 'ESPN', 0)`)
	c.ApplyLineup(ctx)
	if got := channelTitles(t, c, shared("x")); len(got) != 2 {
		t.Fatalf("reviewed %v", got)
	}
	// ESPN leaves the source: its edit is kept, and marked lost.
	x.set("", source.Catalog{Items: []source.Item{channel("10", "US| NEWSLINE HD", 10, "1", "newsline.us")}})
	mustIndex(t, c, x)
	var lost int
	st.R.QueryRow(`SELECT COUNT(*) FROM channel_edits WHERE lost_at IS NOT NULL`).Scan(&lost)
	if lost != 1 {
		t.Errorf("lost edits %d", lost)
	}
	x.set("", source.Catalog{Items: []source.Item{channel("20", "US| ESPN HD", 20, "2", "espn.us")}})
	mustIndex(t, c, x)
	st.R.QueryRow(`SELECT COUNT(*) FROM channel_edits WHERE lost_at IS NOT NULL`).Scan(&lost)
	if lost != 0 {
		t.Errorf("an edit whose channel came back is still lost")
	}
}

func TestLineupGuideKeys(t *testing.T) {
	ctx := context.Background()
	x := lineupSource("x")
	c, st := setup(t, x)
	mustIndex(t, c, x)
	exec(t, st, `INSERT INTO guide_sources (id, name, position, url, created_at, updated_at) VALUES ('g', 'Extra', 1, 'http://guide/x.xml', 0, 0)`)
	exec(t, st, `INSERT INTO guide_sources (id, name, position, source_id, offset_min, created_at, updated_at) VALUES ('own', 'X', 0, 'x', 60, 0, 0)`)
	exec(t, st, `INSERT INTO channel_guides (source_id, item_id, guide_id, channel_id, method) VALUES ('x', '20', 'g', 'ESPN.us', 'name')`)
	exec(t, st, `INSERT INTO guide_channels (guide_id, channel_id, icon) VALUES ('g', 'ESPN.us', 'http://guide/espn.png')`)
	exec(t, st, `INSERT INTO channel_source_defaults (source_id, logos) VALUES ('x', 'guide')`)
	c.ApplyLineup(ctx)
	got := map[string]Entry{}
	for _, e := range listAll(t, c, source.KindChannel, ListOptions{Access: Access{Scopes: shared("x")}}) {
		got[e.ID] = e
	}
	if e := got["10"]; e.EPGID != "rt:c=newsline.us&o=60" {
		t.Errorf("own guide with an offset: %q", e.EPGID)
	}
	if e := got["20"]; e.EPGID != "rt:c=ESPN.us&g=g" || e.Image != "http://guide/espn.png" {
		t.Errorf("matched to another guide: %q %q", e.EPGID, e.Image)
	}
	lu, err := c.Lineup(ctx)
	if err != nil || len(lu.Channels) != 4 {
		t.Fatalf("lineup %v %v", lu, err)
	}
}

func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
