package catalog

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
)

// moverSource is a fake source whose channels changed ID scheme.
type moverSource struct {
	*fakeSource
	scheme string
	moves  map[string]string
	calls  int
}

func (m *moverSource) MovedItems(context.Context) (string, map[string]string, error) {
	m.calls++
	return m.scheme, m.moves, nil
}

func movesCatalog(ids ...string) source.Catalog {
	cat := source.Catalog{Categories: []source.Category{{ID: "1", Kind: source.KindChannel, Name: "News"}}}
	for i, id := range ids {
		cat.Items = append(cat.Items, channel(id, "Channel "+id, float64(i+1), "1", "epg."+id))
	}
	return cat
}

func count(t *testing.T, c *Catalog, q string, args ...any) int {
	t.Helper()
	var n int
	if err := c.st.R.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

// Channels that change ID scheme keep what people stored under the old IDs:
// favorites, views, resume points, lists, lineup edits, review state,
// guide matches, backups, recordings, series rules and hidden channels.
// The move runs once; the IDs hold through a later token rotation.
func TestMoveItemsOnce(t *testing.T) {
	ctx := context.Background()
	f := xtream("m")
	f.kind = "m3u"
	f.caps = []source.Capability{source.Live, source.Play}
	f.set("", movesCatalog("news.us", "abc123", "keep"))
	c, st := setup(t, f)
	mustIndex(t, c, f)

	exec(t, st, `INSERT INTO users (id, username) VALUES ('u1', 'alice'), ('u2', 'bob')`)
	for _, u := range []string{"u1", "u2"} {
		if err := store.AddLoginHousehold(context.Background(), st.W, u, u); err != nil {
			t.Fatal(err)
		}
	}
	exec(t, st, `INSERT INTO channel_source_defaults (source_id, hold_new) VALUES ('m', 1)`)
	exec(t, st, `INSERT INTO favorites (profile_id, source_id, item_id, created_at) VALUES ('u1', 'm', 'news.us', 1), ('u1', 'm', 'abc123', 2),
		('u2', 'm', 'abc123', 3), ('u2', 'm', 'stream-b', 4)`)
	exec(t, st, `INSERT INTO live_views (profile_id, source_id, item_id, count, last_at) VALUES ('u1', 'm', 'news.us', 7, 1)`)
	exec(t, st, `INSERT INTO watch_state (profile_id, source_id, item_id, position_ms, duration_ms, played, updated_at) VALUES ('u1', 'm', 'abc123', 5, 10, 0, 1)`)
	exec(t, st, `INSERT INTO channel_groups (id, kind, name, position, created_at) VALUES ('l1', 'list', 'Mine', 0, 0)`)
	exec(t, st, `INSERT INTO channel_list_items (list_id, source_id, item_id, position) VALUES ('l1', 'm', 'news.us', 0)`)
	exec(t, st, `INSERT INTO channel_edits (source_id, item_id, name, updated_at) VALUES ('m', 'news.us', 'My News', 1)`)
	exec(t, st, `INSERT INTO channel_guides (source_id, item_id, channel_id, method) VALUES ('m', 'abc123', 'x', 'manual')`)
	exec(t, st, `INSERT INTO channel_backups (source_id, item_id, position, backup_source_id, backup_item_id) VALUES ('m', 'news.us', 0, 'm', 'abc123')`)
	exec(t, st, `INSERT INTO recording_series (id, source_id, channel_item, epg_id, title, created_at) VALUES ('rs1', 'm', 'news.us', 'epg', 'Evening News', 1)`)
	exec(t, st, `INSERT INTO recordings (id, source_id, upstream_id, channel_item, series_id, programme_start, programme_stop, start, stop, state, created_at)
		VALUES ('r1', 'm', 'up1', 'news.us', 'rs1', 1, 2, 1, 2, 'done', 1)`)
	exec(t, st, `INSERT INTO native_recordings (id, source_id, channel_item, start, stop, state, created_at) VALUES ('n-1', 'm', 'abc123', 1, 2, 'scheduled', 1)`)
	hidden := []string{source.Ref{Source: "m", Item: "abc123"}.String(), source.Ref{Source: "other", Item: "abc123"}.String()}
	prefs, _ := json.Marshal(map[string]any{"hidden_channels": hidden, "subtitles": "en"})
	exec(t, st, `INSERT INTO user_preferences (profile_id, value) VALUES ('u1', ?)`, string(prefs))

	// The new scheme: news.us and abc123 get stream IDs; keep keeps its own.
	// u2 already favorited stream-b under the new ID: their old favorite stays.
	moves := map[string]string{"news.us": "stream-a", "abc123": "stream-b"}
	m := &moverSource{fakeSource: f, scheme: "m3u-stream-id", moves: moves}
	f.set("", movesCatalog("stream-a", "stream-b", "keep"))
	mustIndex(t, c, m)

	for _, chk := range []struct {
		q    string
		want int
	}{
		{`SELECT COUNT(*) FROM favorites WHERE profile_id = 'u1' AND item_id IN ('stream-a', 'stream-b')`, 2},
		{`SELECT COUNT(*) FROM favorites WHERE profile_id = 'u2' AND item_id = 'stream-b'`, 1},
		{`SELECT COUNT(*) FROM favorites WHERE profile_id = 'u2' AND item_id = 'abc123'`, 1},
		{`SELECT COUNT(*) FROM live_views WHERE item_id = 'stream-a' AND count = 7`, 1},
		{`SELECT COUNT(*) FROM watch_state WHERE item_id = 'stream-b' AND position_ms = 5`, 1},
		{`SELECT COUNT(*) FROM channel_list_items WHERE item_id = 'stream-a'`, 1},
		{`SELECT COUNT(*) FROM channel_edits WHERE item_id = 'stream-a' AND name = 'My News' AND lost_at IS NULL`, 1},
		{`SELECT COUNT(*) FROM channel_guides WHERE item_id = 'stream-b'`, 1},
		{`SELECT COUNT(*) FROM channel_backups WHERE item_id = 'stream-a' AND backup_item_id = 'stream-b'`, 1},
		{`SELECT COUNT(*) FROM recording_series WHERE id = 'rs1' AND channel_item = 'stream-a'`, 1},
		{`SELECT COUNT(*) FROM recordings WHERE id = 'r1' AND channel_item = 'stream-a' AND series_id = 'rs1'`, 1},
		{`SELECT COUNT(*) FROM native_recordings WHERE channel_item = 'stream-b'`, 1},
		// Moved channels were reviewed before, so hold_new doesn't hold them.
		{`SELECT COUNT(*) FROM channel_review WHERE source_id = 'm' AND reviewed_at IS NULL`, 0},
		{`SELECT COUNT(*) FROM channel_review WHERE source_id = 'm' AND item_id IN ('stream-a', 'stream-b', 'keep')`, 3},
		{`SELECT COUNT(*) FROM item_moves WHERE source_id = 'm' AND scheme = 'm3u-stream-id' AND moved = 2`, 1},
	} {
		if got := count(t, c, chk.q); got != chk.want {
			t.Errorf("%s = %d, want %d", chk.q, got, chk.want)
		}
	}
	var raw string
	st.R.QueryRow(`SELECT value FROM user_preferences WHERE profile_id = 'u1'`).Scan(&raw)
	var got struct {
		Hidden    []string `json:"hidden_channels"`
		Subtitles string   `json:"subtitles"`
	}
	json.Unmarshal([]byte(raw), &got)
	if want := []string{source.Ref{Source: "m", Item: "stream-b"}.String(), hidden[1]}; !slices.Equal(got.Hidden, want) || got.Subtitles != "en" {
		t.Errorf("preferences %s", raw)
	}
	titles := channelTitles(t, c, shared("m"))
	if !slices.Equal(titles, []string{"Channel keep", "Channel stream-b", "My News"}) {
		t.Errorf("channels %v", titles)
	}

	// A token rotation later: the IDs stay and the source still reports
	// the move (from new old-scheme IDs); nothing moves twice.
	m.moves = map[string]string{"rotated-hash": "stream-b"}
	exec(t, st, `INSERT INTO favorites (profile_id, source_id, item_id, created_at) VALUES ('u2', 'm', 'rotated-hash', 5)`)
	mustIndex(t, c, m)
	if n := count(t, c, `SELECT COUNT(*) FROM favorites WHERE item_id = 'rotated-hash'`); n != 1 {
		t.Errorf("moved a second time")
	}
	if n := count(t, c, `SELECT COUNT(*) FROM channel_edits WHERE item_id = 'stream-a' AND lost_at IS NULL`); n != 1 {
		t.Errorf("edit lost after the rotation")
	}
	_ = ctx
}

// A source added on the new scheme records the scheme with nothing to
// move, and an empty listing (a failed playlist) records nothing.
func TestMoveItemsNewSource(t *testing.T) {
	f := xtream("n")
	f.kind = "m3u"
	f.caps = []source.Capability{source.Live, source.Play}
	m := &moverSource{fakeSource: f, scheme: "m3u-stream-id", moves: map[string]string{}}
	c, _ := setup(t, f)
	f.set("", source.Catalog{})
	mustIndex(t, c, m)
	if n := count(t, c, `SELECT COUNT(*) FROM item_moves`); n != 0 || m.calls != 0 {
		t.Fatalf("empty listing: %d rows, %d calls", n, m.calls)
	}
	f.set("", movesCatalog("stream-a"))
	mustIndex(t, c, m)
	if n := count(t, c, `SELECT COUNT(*) FROM item_moves WHERE source_id = 'n' AND moved = 0`); n != 1 {
		t.Fatalf("item_moves rows %d", n)
	}
}
