package api

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

// fleetServers are servers sharing a Postgres database, as
// far as admitting plays goes.
func fleetServers(t *testing.T, names ...string) []*Service {
	t.Helper()
	if !storetest.Postgres() {
		t.Skip("needs " + storetest.Env)
	}
	target := storetest.Path(t)
	var out []*Service
	for _, name := range names {
		st, err := store.Open(context.Background(), target)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		log := slog.New(slog.DiscardHandler)
		m, err := playback.NewManager(playback.Config{FFmpeg: "ffmpeg", FFprobe: "ffprobe", WorkDir: t.TempDir(), Log: log})
		if err != nil {
			t.Fatal(err)
		}
		s := &Service{st: st, log: log, pb: &Playback{Manager: m},
			plays: plays{tickets: map[string]*ticket{}, startingUser: map[string]int{}, startingLive: map[string]int{}}}
		s.fleet = newFleet(st.C, name, log)
		out = append(out, s)
	}
	return out
}

// play admits and registers a direct play of userID's on s, as POST
// /playback does, and returns the ticket and the tickets it put over the
// user's limit here.
func play(t *testing.T, s *Service, ticketID, userID string, lim PlaybackLimits) (*ticket, []*ticket, error) {
	t.Helper()
	res, err := s.reserve(userID, true, lim)
	if err != nil {
		return nil, nil, err
	}
	tk := &ticket{id: ticketID, userID: userID, started: s.fleet.now().Add(-time.Minute)} // past quietEnd's window
	tk.ctx, tk.cancel = context.WithCancel(context.Background())
	return tk, res.commit(tk, lim.MaxPerUser), nil
}

func TestFleetSessionLimitAcrossServers(t *testing.T) {
	ss := fleetServers(t, "a", "b")
	a, b := ss[0], ss[1]
	lim := PlaybackLimits{MaxSessions: 2}
	if _, _, err := play(t, a, "t1", "u1", lim); err != nil {
		t.Fatal(err)
	}
	if _, _, err := play(t, b, "t2", "u2", lim); err != nil {
		t.Fatal(err)
	}
	if _, _, err := play(t, b, "t3", "u3", lim); !errors.Is(err, playback.ErrBusy) {
		t.Fatalf("third play with a limit of 2 across servers: %v", err)
	}
	if _, _, err := play(t, a, "t3", "u3", lim); !errors.Is(err, playback.ErrBusy) {
		t.Fatalf("third play on the other server: %v", err)
	}
	// a's play ends: its row goes at the next rewrite.
	a.endTicket(context.Background(), a.plays.get("t1"), "stopped")
	if err := a.syncFleet(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := play(t, b, "t3", "u3", lim); err != nil {
		t.Fatalf("a slot freed on the other server: %v", err)
	}
}

func TestFleetCountsStartsAndForgetsStaleRows(t *testing.T) {
	ss := fleetServers(t, "a", "b")
	a, b := ss[0], ss[1]
	lim := PlaybackLimits{MaxSessions: 1}
	res, err := a.reserve("u1", true, lim)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.reserve("u2", true, lim); !errors.Is(err, playback.ErrBusy) {
		t.Fatalf("a play starting on the other server didn't count: %v", err)
	}
	res.release()
	r2, err := b.reserve("u2", true, lim)
	if err != nil {
		t.Fatalf("a released start still counted: %v", err)
	}
	r2.release()

	// A server that stopped rewriting its rows (it died) stops counting.
	if _, _, err := play(t, a, "t1", "u1", lim); err != nil {
		t.Fatal(err)
	}
	if _, err := b.reserve("u2", true, lim); !errors.Is(err, playback.ErrBusy) {
		t.Fatalf("want busy: %v", err)
	}
	if _, err := a.st.W.Exec(`UPDATE cluster_plays SET seen_at = seen_at - 60 WHERE instance = 'a'`); err != nil {
		t.Fatal(err)
	}
	if _, err := b.reserve("u2", true, lim); err != nil {
		t.Fatalf("a dead server's rows counted: %v", err)
	}
	// RunFleet's rewrite keeps them fresh.
	if err := a.syncFleet(context.Background()); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := a.st.R.QueryRow(`SELECT count(*) FROM cluster_plays WHERE instance = 'a' AND seen_at >= ?`,
		time.Now().Add(-fleetStale).Unix()).Scan(&n); err != nil || n != 1 {
		t.Fatalf("fresh rows of a after its rewrite: %d, %v", n, err)
	}
}

func TestFleetPerUserLimitEndsTheOldestElsewhere(t *testing.T) {
	ss := fleetServers(t, "a", "b")
	a, b := ss[0], ss[1]
	lim := PlaybackLimits{MaxPerUser: 1}
	now := time.Now()
	a.fleet.now = func() time.Time { return now.Add(-time.Second) }
	b.fleet.now = func() time.Time { return now }
	if _, _, err := play(t, a, "old", "u1", lim); err != nil {
		t.Fatal(err)
	}
	_, evict, err := play(t, b, "new", "u1", lim)
	if err != nil {
		t.Fatal(err)
	}
	if len(evict) != 0 {
		t.Fatalf("ended %d of b's own", len(evict))
	}
	// a ends it at its next rewrite, and its player is told why.
	if err := a.syncFleet(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a.plays.get("old") != nil {
		t.Fatal("the oldest play on the other server still runs")
	}
	e, ok := a.plays.endedFor("old", time.Now())
	if !ok || e.message != endedMessages["the user started another"] {
		t.Fatalf("ended = %+v, %v", e, ok)
	}
	if b.plays.get("new") == nil {
		t.Fatal("the new play was ended")
	}
	var rows int
	// Ticket teardown runs alongside the rewrite. Its snapshot can
	// still include the old ticket, but it must no longer count.
	if err := a.st.R.QueryRow(`SELECT count(*) FROM cluster_plays WHERE instance = 'a' AND ended = ''`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("a has %d active rows after ending the ticket: %v", rows, err)
	}
	// Teardown wakes RunFleet before returning. Its next snapshot must
	// remove the row without waiting for the periodic refresh.
	select {
	case <-a.fleet.poke:
	default:
		t.Fatal("ending the ticket did not wake RunFleet")
	}
	if err := a.syncFleet(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := a.st.R.QueryRow(`SELECT count(*) FROM cluster_plays WHERE instance = 'a'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("a keeps %d rows for an ended ticket", rows)
	}
}

func TestFleetTunersAcrossServers(t *testing.T) {
	ss := fleetServers(t, "a", "b")
	a, b := ss[0], ss[1]
	release, ok := a.reserveTuner("src", 1)
	if !ok {
		t.Fatal("first tuner refused")
	}
	if _, ok := b.reserveTuner("src", 1); ok {
		t.Fatal("a live start on the other server didn't hold the tuner")
	}
	if r, ok := b.reserveTuner("other", 1); !ok {
		t.Fatal("another source's tuner refused")
	} else {
		r()
	}
	// The start failed (no session): the tuner is free again.
	release()
	r2, ok := b.reserveTuner("src", 1)
	if !ok {
		t.Fatal("a released tuner still counted")
	}
	r2()
	// A running live session on a counts (its rewritten tuner row).
	if _, err := a.st.C.Exec(`INSERT INTO cluster_plays (instance, id, kind, grp, n, seen_at) VALUES ('a', 'tuner:src', 'tuner', 'src', 1, ?)`,
		time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.reserveTuner("src", 1); ok {
		t.Fatal("a live session on the other server didn't hold the tuner")
	}
	if _, ok := b.reserveTuner("src", 2); !ok {
		t.Fatal("the second of two tuners refused")
	}
	// a has no session on src: its rewrite drops the row.
	if err := a.syncFleet(context.Background()); err != nil {
		t.Fatal(err)
	}
	var n int
	a.st.R.QueryRow(`SELECT count(*) FROM cluster_plays WHERE instance = 'a' AND kind = 'tuner'`).Scan(&n)
	if n != 0 {
		t.Fatalf("a keeps %d tuner rows with no session", n)
	}
}

// TestFleetOnlyOnPostgres: on SQLite a service has no fleet, so admission
// is this server's alone, as before.
func TestFleetOnlyOnPostgres(t *testing.T) {
	var c *store.Cluster
	e := newEnvWith(t, func(o *Options) {})
	c = store.NewCluster(e.st, slog.New(slog.DiscardHandler))
	svc, err := New(e.st, slog.New(slog.DiscardHandler), Options{Catalog: e.cat, Scheduler: e.svc.sched, Cluster: c, Key: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	if (svc.fleet != nil) != storetest.Postgres() {
		t.Fatalf("fleet %v on postgres=%v", svc.fleet != nil, storetest.Postgres())
	}
}

// TestFleetDropsLeakedStarts: a start row whose release failed to delete it
// goes at the next rewrite, rather than holding a slot.
func TestFleetDropsLeakedStarts(t *testing.T) {
	ss := fleetServers(t, "a", "b")
	a, b := ss[0], ss[1]
	lim := PlaybackLimits{MaxSessions: 1}
	res, err := a.reserve("u1", true, lim)
	if err != nil {
		t.Fatal(err)
	}
	// Still starting: the rewrite keeps it.
	if err := a.syncFleet(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := b.reserve("u2", true, lim); !errors.Is(err, playback.ErrBusy) {
		t.Fatalf("a start in progress stopped counting: %v", err)
	}
	// Released, but its delete is lost.
	a.fleet.starting(res.rowID, false)
	res.s = nil
	res.release()
	if err := a.syncFleet(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r, err := b.reserve("u2", true, lim); err != nil {
		t.Fatalf("a leaked start still counted: %v", err)
	} else {
		r.release()
	}
}

// TestFleetAdminSessionsAcrossServers: an admin on any server lists every
// server's plays and stops one held by another, which ends it at its next
// rewrite (or wake) and tells its player why.
func TestFleetAdminSessionsAcrossServers(t *testing.T) {
	ss := fleetServers(t, "a", "b")
	a, b := ss[0], ss[1]
	ctx := context.Background()
	tk, _, err := play(t, a, "t1", "u1", PlaybackLimits{})
	if err != nil {
		t.Fatal(err)
	}
	tk.mu.Lock()
	tk.position, tk.reported, tk.lastActive = 42*time.Second, true, time.Now()
	tk.mu.Unlock()
	if err := a.syncFleet(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := b.fleet.remoteSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "t1" || got[0].User.ID != "u1" || got[0].Server != "a" || got[0].PositionMs != 42000 {
		t.Fatalf("b lists %+v", got)
	}
	if own, _ := a.fleet.remoteSessions(ctx); len(own) != 0 {
		t.Fatalf("a lists its own plays as another server's: %+v", own)
	}
	if inst, err := b.fleet.endRemote(ctx, "nope", "stopped by an admin"); err != nil || inst != "" {
		t.Fatalf("stopping a play no server holds: %q, %v", inst, err)
	}
	if inst, err := a.fleet.endRemote(ctx, "t1", "stopped by an admin"); err != nil || inst != "" {
		t.Fatalf("a's own play stopped as another server's: %q, %v", inst, err)
	}
	inst, err := b.fleet.endRemote(ctx, "t1", "stopped by an admin")
	if err != nil || inst != "a" {
		t.Fatalf("stopping a's play from b: %q, %v", inst, err)
	}
	if got, _ := b.fleet.remoteSessions(ctx); len(got) != 0 {
		t.Fatalf("a stopped play still listed: %+v", got)
	}
	if err := a.syncFleet(ctx); err != nil {
		t.Fatal(err)
	}
	if a.plays.get("t1") != nil {
		t.Fatal("the stopped play still runs on a")
	}
	e, ok := a.plays.endedFor("t1", time.Now())
	if !ok || e.message != endedMessages["stopped by an admin"] {
		t.Fatalf("ended = %+v, %v", e, ok)
	}
}

// TestFleetYieldsQuietTicketsElsewhere: a play refused as busy across
// servers ends the same user's silent direct ticket on another server,
// not one still in use, and is admitted.
func TestFleetYieldsQuietTicketsElsewhere(t *testing.T) {
	ss := fleetServers(t, "a", "b")
	a, b := ss[0], ss[1]
	ctx := context.Background()
	lim := PlaybackLimits{MaxSessions: 1}
	tk, _, err := play(t, a, "t1", "u1", lim)
	if err != nil {
		t.Fatal(err)
	}
	// In use: it stays, and the new play is refused.
	tk.mu.Lock()
	tk.lastActive = time.Now()
	tk.mu.Unlock()
	if err := a.syncFleet(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := b.reserveYielding(ctx, "u1", true, lim); !errors.Is(err, playback.ErrBusy) {
		t.Fatalf("a play in use elsewhere gave way: %v", err)
	}
	// Silent past directYield (and a rewrite's age): it gives way.
	tk.mu.Lock()
	tk.lastActive = time.Now().Add(-directYield - fleetEvery - time.Second)
	tk.mu.Unlock()
	if err := a.syncFleet(ctx); err != nil {
		t.Fatal(err)
	}
	res, err := b.reserveYielding(ctx, "u1", true, lim)
	if err != nil {
		t.Fatalf("the silent play elsewhere didn't give way: %v", err)
	}
	res.release()
	if err := a.syncFleet(ctx); err != nil {
		t.Fatal(err)
	}
	if a.plays.get("t1") != nil {
		t.Fatal("the silent play still runs on a")
	}
	// Another user's silent play never gives way to u2's.
	if _, _, err := play(t, a, "t2", "u1", lim); err != nil {
		t.Fatal(err)
	}
	if err := a.syncFleet(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := b.reserveYielding(ctx, "u2", true, lim); !errors.Is(err, playback.ErrBusy) {
		t.Fatalf("another user's play gave way: %v", err)
	}
}
