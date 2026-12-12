package watch

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

// clock is a settable time source for tests.
type clock struct{ now time.Time }

func (c *clock) Now() time.Time          { return c.now }
func (c *clock) Advance(d time.Duration) { c.now = c.now.Add(d) }

// newStore opens a temporary database with a user and a source.
func newStore(t *testing.T) (*store.Store, *clock) {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	if _, err := st.W.ExecContext(ctx, `INSERT INTO users (id, username) VALUES ('user1', 'ana')`); err != nil {
		t.Fatal(err)
	}
	if err := store.AddLoginHousehold(ctx, st.W, "user1", "ana"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.ExecContext(ctx, `INSERT INTO sources (id, kind, name) VALUES ('src1', 'xtream', 'iptv')`); err != nil {
		t.Fatal(err)
	}
	return st, &clock{now: time.Unix(1000, 0)}
}

func TestPutGet(t *testing.T) {
	st, c := newStore(t)
	ctx := context.Background()
	w := New(st)
	w.now = c.Now
	ref := source.Ref{Source: "src1", Item: "movie:42.mkv"}
	if err := w.Put(ctx, "user1", ref, source.Position{At: 90 * time.Second, Duration: 2 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	got, err := w.Get(ctx, "user1", ref)
	if err != nil {
		t.Fatal(err)
	}
	if got.At != 90*time.Second || got.Duration != 2*time.Hour || got.Played {
		t.Fatalf("got %+v", got)
	}
	// Missing item is the zero position, not an error.
	got, err = w.Get(ctx, "user1", source.Ref{Source: "src1", Item: "movie:99.mkv"})
	if err != nil || got != (source.Position{}) {
		t.Fatalf("missing: %+v %v", got, err)
	}
}

func TestPutPlayedResetsPosition(t *testing.T) {
	st, c := newStore(t)
	ctx := context.Background()
	w := New(st)
	w.now = c.Now
	ref := source.Ref{Source: "src1", Item: "movie:1.mkv"}
	if err := w.Put(ctx, "user1", ref, source.Position{At: 30 * time.Second, Duration: time.Hour, Played: true}); err != nil {
		t.Fatal(err)
	}
	got, err := w.Get(ctx, "user1", ref)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Played || got.At != 0 || got.Duration != time.Hour {
		t.Fatalf("got %+v", got)
	}
}

func TestPutAtNinetyFivePercent(t *testing.T) {
	st, c := newStore(t)
	ctx := context.Background()
	w := New(st)
	w.now = c.Now
	for _, tc := range []struct {
		at, dur time.Duration
		played  bool
	}{
		{at: 949 * time.Millisecond, dur: time.Second, played: false}, // 94.9%
		{at: 950 * time.Millisecond, dur: time.Second, played: true},  // 95%
		{at: 960 * time.Millisecond, dur: time.Second, played: true},  // 96%
		{at: time.Second, dur: 0, played: false},                      // unknown duration
	} {
		ref := source.Ref{Source: "src1", Item: "movie:" + tc.at.String()}
		if err := w.Put(ctx, "user1", ref, source.Position{At: tc.at, Duration: tc.dur}); err != nil {
			t.Fatal(err)
		}
		got, err := w.Get(ctx, "user1", ref)
		if err != nil {
			t.Fatal(err)
		}
		if got.Played != tc.played || (tc.played && got.At != 0) {
			t.Errorf("%v/%v: got %+v, want played=%v", tc.at, tc.dur, got, tc.played)
		}
	}
}

func TestContinueWatching(t *testing.T) {
	st, c := newStore(t)
	ctx := context.Background()
	w := New(st)
	w.now = c.Now
	items := []source.Ref{
		{Source: "src1", Item: "movie:1.mkv"},
		{Source: "src1", Item: "movie:2.mkv"},
		{Source: "src1", Item: "movie:3.mkv"},
	}
	for _, ref := range items {
		c.Advance(time.Minute)
		if err := w.Put(ctx, "user1", ref, source.Position{At: time.Minute, Duration: time.Hour}); err != nil {
			t.Fatal(err)
		}
	}
	// A played entry and a zero-position entry must not appear.
	if err := w.Put(ctx, "user1", source.Ref{Source: "src1", Item: "movie:4.mkv"}, source.Position{At: time.Minute, Duration: time.Hour, Played: true}); err != nil {
		t.Fatal(err)
	}
	c.Advance(time.Minute)
	if err := w.Put(ctx, "user1", source.Ref{Source: "src1", Item: "movie:5.mkv"}, source.Position{At: 0, Duration: time.Hour}); err != nil {
		t.Fatal(err)
	}

	got, err := w.ContinueWatching(ctx, "user1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d entries, want 3", len(got))
	}
	// Newest first.
	if got[0].Ref.Item != "movie:3.mkv" || got[1].Ref.Item != "movie:2.mkv" || got[2].Ref.Item != "movie:1.mkv" {
		t.Fatalf("order %+v", got)
	}

	// Limit trims to the newest.
	got, err = w.ContinueWatching(ctx, "user1", 2)
	if err != nil || len(got) != 2 || got[0].Ref.Item != "movie:3.mkv" {
		t.Fatalf("limit: %+v %v", got, err)
	}

	// An idle write (a paused player's) keeps its item's place; a write
	// that moved brings it to the front.
	c.Advance(time.Minute)
	if err := w.Put(ctx, "user1", items[0], source.Position{At: time.Minute, Duration: time.Hour, Idle: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := w.ContinueWatching(ctx, "user1", 10); len(got) != 3 || got[0].Ref.Item != "movie:3.mkv" {
		t.Fatalf("idle write moved its item: %+v", got)
	}
	c.Advance(time.Minute)
	if err := w.Put(ctx, "user1", items[0], source.Position{At: 2 * time.Minute, Duration: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if got, _ := w.ContinueWatching(ctx, "user1", 10); len(got) != 3 || got[0].Ref.Item != "movie:1.mkv" || got[0].Position.At != 2*time.Minute {
		t.Fatalf("moving write: %+v", got)
	}
}

func TestFavorites(t *testing.T) {
	st, c := newStore(t)
	ctx := context.Background()
	w := New(st)
	w.now = c.Now
	a := source.Ref{Source: "src1", Item: "movie:1.mkv"}
	b := source.Ref{Source: "src1", Item: "series:7"}
	if err := w.SetFavorite(ctx, "user1", a, true); err != nil {
		t.Fatal(err)
	}
	c.Advance(time.Minute)
	if err := w.SetFavorite(ctx, "user1", b, true); err != nil {
		t.Fatal(err)
	}
	// Setting again is a no-op.
	if err := w.SetFavorite(ctx, "user1", a, true); err != nil {
		t.Fatal(err)
	}
	got, err := w.Favorites(ctx, "user1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != b || got[1] != a {
		t.Fatalf("got %+v", got)
	}
	if err := w.SetFavorite(ctx, "user1", a, false); err != nil {
		t.Fatal(err)
	}
	got, err = w.Favorites(ctx, "user1")
	if err != nil || len(got) != 1 || got[0] != b {
		t.Fatalf("after remove: %+v %v", got, err)
	}
}

func TestIsFavorite(t *testing.T) {
	st, c := newStore(t)
	ctx := context.Background()
	w := New(st)
	w.now = c.Now
	ref := source.Ref{Source: "src1", Item: "movie:1.mkv"}
	if got, err := w.IsFavorite(ctx, "user1", ref); err != nil || got {
		t.Fatalf("before setting: %v %v", got, err)
	}
	if err := w.SetFavorite(ctx, "user1", ref, true); err != nil {
		t.Fatal(err)
	}
	if got, err := w.IsFavorite(ctx, "user1", ref); err != nil || !got {
		t.Fatalf("after setting: %v %v", got, err)
	}
	// Another user's favorite is their own.
	if got, err := w.IsFavorite(ctx, "user2", ref); err != nil || got {
		t.Fatalf("another user: %v %v", got, err)
	}
	if err := w.SetFavorite(ctx, "user1", ref, false); err != nil {
		t.Fatal(err)
	}
	if got, err := w.IsFavorite(ctx, "user1", ref); err != nil || got {
		t.Fatalf("after removing: %v %v", got, err)
	}
}

func TestRecordLiveView(t *testing.T) {
	st, c := newStore(t)
	ctx := context.Background()
	w := New(st)
	w.now = c.Now
	ref := source.Ref{Source: "src1", Item: "live:9"}
	for i := 1; i <= 3; i++ {
		if err := w.RecordLiveView(ctx, "user1", ref); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := st.R.QueryRowContext(ctx, `SELECT count FROM live_views WHERE profile_id = 'user1' AND source_id = 'src1' AND item_id = 'live:9'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != i {
			t.Fatalf("count %d, want %d", n, i)
		}
	}
}

func TestLiveLists(t *testing.T) {
	st, c := newStore(t)
	ctx := context.Background()
	if _, err := st.W.ExecContext(ctx, `INSERT INTO users (id, username) VALUES ('user2', 'bo')`); err != nil {
		t.Fatal(err)
	}
	if err := store.AddLoginHousehold(ctx, st.W, "user2", "bo"); err != nil {
		t.Fatal(err)
	}
	w := New(st)
	w.now = c.Now
	ch := func(id string) source.Ref { return source.Ref{Source: "src1", Item: id} }
	view := func(user, id string, n int) {
		t.Helper()
		for range n {
			c.Advance(time.Second)
			if err := w.RecordLiveView(ctx, user, ch(id)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// user1: a three times, then b once, then c twice (c last).
	view("user1", "a", 3)
	view("user1", "b", 1)
	view("user1", "c", 2)
	// user2 makes b the most watched overall.
	view("user2", "b", 5)

	check := func(name string, got []source.Ref, err error, want ...string) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range got {
			ids = append(ids, r.Item)
		}
		if !slices.Equal(ids, want) {
			t.Errorf("%s %v, want %v", name, ids, want)
		}
	}
	got, err := w.RecentLive(ctx, "user1", 10)
	check("recent", got, err, "c", "b", "a")
	got, err = w.UsualLive(ctx, "user1", 10)
	check("usual", got, err, "a", "c", "b")
	got, err = w.PopularLive(ctx, 2)
	check("popular", got, err, "b", "a")
	got, err = w.RecentLive(ctx, "nobody", 10)
	check("nobody", got, err)
	if got, err := w.UsualLive(ctx, "user1", 0); err != nil || got != nil {
		t.Errorf("limit 0: %v %v", got, err)
	}
}

func TestCascadeOnUserDelete(t *testing.T) {
	st, c := newStore(t)
	ctx := context.Background()
	w := New(st)
	w.now = c.Now
	if err := w.Put(ctx, "user1", source.Ref{Source: "src1", Item: "movie:1.mkv"}, source.Position{At: time.Minute, Duration: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if err := w.SetFavorite(ctx, "user1", source.Ref{Source: "src1", Item: "movie:1.mkv"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.ExecContext(ctx, `DELETE FROM users WHERE id = 'user1'`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`SELECT count(*) FROM watch_state`, `SELECT count(*) FROM favorites`} {
		var n int
		if err := st.R.QueryRowContext(ctx, q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%s left %d rows", q, n)
		}
	}
}

func TestRecent(t *testing.T) {
	st, c := newStore(t)
	ctx := context.Background()
	w := New(st)
	w.now = c.Now
	put := func(item string, p source.Position) {
		t.Helper()
		c.Advance(time.Minute)
		if err := w.Put(ctx, "user1", source.Ref{Source: "src1", Item: item}, p); err != nil {
			t.Fatal(err)
		}
	}
	put("partway", source.Position{At: time.Minute, Duration: time.Hour})
	put("finished", source.Position{Played: true})
	put("unstarted", source.Position{Duration: time.Hour})
	got, err := w.Recent(ctx, "user1", 10)
	if err != nil {
		t.Fatal(err)
	}
	var items []string
	for _, e := range got {
		items = append(items, e.Ref.Item)
	}
	if !slices.Equal(items, []string{"finished", "partway"}) || !got[0].Position.Played || got[1].Position.Played {
		t.Errorf("recent %+v", got)
	}
	if got, _ := w.Recent(ctx, "user1", 1); len(got) != 1 {
		t.Errorf("limit 1: %+v", got)
	}
}
