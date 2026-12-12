package watch

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

// TestWatchedPerUserUsesIndex: one user's Watched list (the home rows'
// watched filter) reads only that user's rows, so it stays fast however
// many other users have history. With 20 users of 5000 rows each it took
// 119 ms as a full scan and takes 3 ms through the index.
func TestWatchedPerUserUsesIndex(t *testing.T) {
	st, _ := newStore(t)
	ctx := context.Background()
	const users, per = 20, 5000
	tx, err := st.W.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for u := range users {
		uid := fmt.Sprintf("u%d", u)
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, username) VALUES (?, ?)`, uid, uid); err != nil {
			t.Fatal(err)
		}
		if err := store.AddLoginHousehold(ctx, tx, uid, uid); err != nil {
			t.Fatal(err)
		}
		for i := range per {
			if _, err := tx.ExecContext(ctx, `INSERT INTO watch_state (profile_id, source_id, item_id, position_ms, duration_ms, played, updated_at)
				VALUES (?, 'src1', ?, ?, 7200000, ?, ?)`, uid, fmt.Sprintf("movie:%d.mkv", i), i%7*1000, i%3 == 0, 1000+i); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	w := New(st)
	var got int
	d := timeMedian(5, func() {
		refs, err := w.Watched(ctx, "u3", true, 500)
		if err != nil {
			t.Fatal(err)
		}
		got = len(refs)
	})
	t.Logf("Watched(one user of %d, %d rows each): %d refs, median %v", users, per, got, d)
	if got != 500 {
		t.Fatalf("got %d refs, want 500", got)
	}
	if storetest.Postgres() {
		return
	}
	var plan string
	rows, err := st.R.QueryContext(ctx, `EXPLAIN QUERY PLAN `+watchedQuery(true, "played = 1"), "u3", 10)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + "\n"
	}
	if strings.Contains(plan, "SCAN watch_state") {
		t.Fatalf("one user's list scans every user's watch state:\n%s", plan)
	}
}

func timeMedian(n int, f func()) time.Duration {
	ds := make([]time.Duration, n)
	for i := range ds {
		s := time.Now()
		f()
		ds[i] = time.Since(s)
	}
	for i := range ds {
		for j := i + 1; j < len(ds); j++ {
			if ds[j] < ds[i] {
				ds[i], ds[j] = ds[j], ds[i]
			}
		}
	}
	return ds[n/2]
}

// TestWatched: one user's list holds only their items, newest first; with
// started, partway items too; everyone's lists each item once.
func TestWatched(t *testing.T) {
	st, _ := newStore(t)
	ctx := context.Background()
	if _, err := st.W.ExecContext(ctx, `INSERT INTO users (id, username) VALUES ('user2', 'bo')`); err != nil {
		t.Fatal(err)
	}
	if err := store.AddLoginHousehold(ctx, st.W, "user2", "bo"); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		user, item string
		pos        int
		played     bool
		updated    int
	}{
		{"user1", "a", 0, true, 10},
		{"user1", "b", 5000, false, 30},
		{"user1", "c", 0, true, 20},
		{"user1", "d", 0, false, 40}, // neither played nor started
		{"user2", "a", 0, true, 50},
		{"user2", "e", 0, true, 5},
	} {
		if _, err := st.W.ExecContext(ctx, `INSERT INTO watch_state (profile_id, source_id, item_id, position_ms, duration_ms, played, updated_at)
			VALUES (?, 'src1', ?, ?, 7200000, ?, ?)`, r.user, r.item, r.pos, r.played, r.updated); err != nil {
			t.Fatal(err)
		}
	}
	w := New(st)
	items := func(user string, started bool, limit int) string {
		t.Helper()
		refs, err := w.Watched(ctx, user, started, limit)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range refs {
			out = append(out, r.Item)
		}
		return strings.Join(out, ",")
	}
	for _, c := range []struct {
		user    string
		started bool
		limit   int
		want    string
	}{
		{"user1", false, 10, "c,a"},
		{"user1", true, 10, "b,c,a"},
		{"user1", true, 2, "b,c"},
		{"user2", false, 10, "a,e"},
		{"", false, 10, "a,c,e"},
		{"", true, 10, "a,b,c,e"},
	} {
		if got := items(c.user, c.started, c.limit); got != c.want {
			t.Errorf("Watched(%q, %v, %d) = %s, want %s", c.user, c.started, c.limit, got, c.want)
		}
	}
}
