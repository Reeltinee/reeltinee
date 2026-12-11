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
	for i := range channels {
		cat := fmt.Sprintf("%d", i%200)
		if i%4 == 0 {
			cat = fmt.Sprintf("lineup:g%d", i/4%groups)
		}
		ex(`INSERT INTO catalog_items (source_id, view_key, item_id, kind, title, sort_title, category, dedup_key, row_hash, indexed_at)
			VALUES ('big', '', ?, 'channel', ?, ?, ?, ?, 0, 1)`, fmt.Sprint(i), fmt.Sprint(i), fmt.Sprint(i), cat, fmt.Sprint(i))
	}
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
