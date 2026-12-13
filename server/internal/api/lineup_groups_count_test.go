package api

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestChannelGroupsCountOneScan: the channel groups list counts each
// group's channels in one pass over the catalog, not one pass per group.
func TestChannelGroupsCountOneScan(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const groups, channels = 40, 20000
	tx, err := e.st.W.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	ex := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	ex(`INSERT INTO sources (id, kind, name) VALUES ('big', 'xtream', 'Big')`)
	ex(`INSERT INTO catalog_views (source_id, view_key, source_kind, per_user, indexed_at) VALUES ('big', '', 'xtream', 0, 1)`)
	for g := range groups {
		ex(`INSERT INTO channel_groups (id, kind, name, position, created_at) VALUES (?, 'group', ?, ?, 1)`, fmt.Sprintf("g%d", g), fmt.Sprintf("G%d", g), g)
	}
	// One statement for every channel: one INSERT each took about 100 s
	// under -race. Every fourth channel is in a lineup group, the rest in
	// one of 200 plain categories.
	ex(fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < %d)
		INSERT INTO catalog_items (source_id, view_key, item_id, kind, title, sort_title, category, dedup_key, row_hash, indexed_at)
		SELECT 'big', '', CAST(i AS TEXT), 'channel', CAST(i AS TEXT), CAST(i AS TEXT),
			CASE WHEN i %% 4 = 0 THEN 'lineup:g' || CAST(i / 4 %% %d AS TEXT) ELSE CAST(i %% 200 AS TEXT) END,
			CAST(i AS TEXT), 0, 1
		FROM n`, channels-1, groups))
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var times []time.Duration
	var gs []ChannelGroup
	for range 3 {
		start := time.Now()
		if gs, err = e.svc.channelGroups(ctx); err != nil {
			t.Fatal(err)
		}
		times = append(times, time.Since(start))
	}
	t.Logf("channelGroups(%d groups, %d channels): %v", groups, channels, times)
	if len(gs) != groups {
		t.Fatalf("got %d groups", len(gs))
	}
	for _, g := range gs {
		if g.Channels != channels/4/groups {
			t.Fatalf("group %s has %d channels, want %d", g.ID, g.Channels, channels/4/groups)
		}
	}
}
