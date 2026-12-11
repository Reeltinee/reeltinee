package store_test

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

// TestClusterSQLiteLeads: on SQLite the one server leads at once, its
// Lead work runs until the server stops, and a wake goes nowhere.
func TestClusterSQLiteLeads(t *testing.T) {
	if storetest.Postgres() {
		t.Skip("SQLite only")
	}
	st := storetest.Open(t)
	c := store.NewCluster(st, slog.New(slog.DiscardHandler))
	if c.Shared() {
		t.Fatal("SQLite is not shared")
	}
	if !c.Leading() {
		t.Fatal("not leading before Run: work started before the lease loop would skip its writes")
	}
	started, stopped := make(chan struct{}), make(chan struct{})
	c.Lead(func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		close(stopped)
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	<-started
	if !c.Leading() {
		t.Fatal("not leading")
	}
	c.Wake("anything", "x") // a no-op
	cancel()
	<-done
	select {
	case <-stopped:
	default:
		t.Fatal("Run returned before its work stopped")
	}
	if !c.Leading() {
		t.Fatal("one server on SQLite always leads")
	}
	var nilCluster *store.Cluster
	if !nilCluster.Leading() || nilCluster.Shared() {
		t.Fatal("a nil Cluster leads alone")
	}
	// Terms fence nothing with one server.
	if err := c.Term().Exec(context.Background(), st, `INSERT INTO settings (key, value) VALUES ('t', '1')`); err != nil {
		t.Fatalf("a write fenced on SQLite: %v", err)
	}
	if err := nilCluster.Term().Exec(context.Background(), st, `UPDATE settings SET value = '2' WHERE key = 't'`); err != nil {
		t.Fatalf("a write fenced with a nil Cluster: %v", err)
	}
}

// TestClusterPostgresLease: of two servers on one Postgres database
// exactly one leads; when it stops, the other takes over, and a wake from
// one reaches the other's handler, never its own.
func TestClusterPostgresLease(t *testing.T) {
	if !storetest.Postgres() {
		t.Skip("needs " + storetest.Env)
	}
	target := storetest.Path(t)
	open := func() *store.Store {
		st, err := store.Open(context.Background(), target)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		return st
	}
	type server struct {
		c       *store.Cluster
		running atomic.Int32
		woken   chan string
		cancel  context.CancelFunc
		done    chan struct{}
	}
	start := func(name string) *server {
		s := &server{woken: make(chan string, 4), done: make(chan struct{})}
		s.c = store.NewCluster(open(), slog.New(slog.DiscardHandler))
		s.c.Instance = name
		s.c.Heartbeat = 200 * time.Millisecond
		s.c.Lead(func(ctx context.Context) {
			s.running.Add(1)
			<-ctx.Done()
			s.running.Add(-1)
		})
		s.c.Handle("poke", func(arg string) { s.woken <- arg })
		var ctx context.Context
		ctx, s.cancel = context.WithCancel(context.Background())
		go func() { s.c.Run(ctx); close(s.done) }()
		t.Cleanup(func() { s.cancel(); <-s.done })
		return s
	}
	a := start("a")
	waitFor(t, "a to lead", func() bool { return a.c.Leading() && a.running.Load() == 1 })
	b := start("b")
	// b listens once it has connected; give it a few heartbeats.
	time.Sleep(time.Second)
	if b.c.Leading() || b.running.Load() != 0 {
		t.Fatal("two servers lead")
	}

	b.c.Wake("poke", "from b")
	select {
	case got := <-a.woken:
		if got != "from b" {
			t.Fatalf("a got %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a never got b's wake")
	}
	select {
	case got := <-b.woken:
		t.Fatalf("b got its own wake %q", got)
	case <-time.After(300 * time.Millisecond):
	}

	a.cancel()
	<-a.done
	if a.running.Load() != 0 || a.c.Leading() {
		t.Fatal("a's work still runs after it stopped")
	}
	waitFor(t, "b to take over", func() bool { return b.c.Leading() && b.running.Load() == 1 })
}

// TestClusterPostgresTermFences: a leader's term stops its writes once
// another server has taken over, and a takeover waits for a write
// already checked to commit, so no write of the old term lands after the
// new term begins.
func TestClusterPostgresTermFences(t *testing.T) {
	if !storetest.Postgres() {
		t.Skip("needs " + storetest.Env)
	}
	target := storetest.Path(t)
	ctx := context.Background()
	open := func() *store.Store {
		st, err := store.Open(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		return st
	}
	type server struct {
		c      *store.Cluster
		st     *store.Store
		cancel context.CancelFunc
		done   chan struct{}
	}
	start := func(name string) *server {
		s := &server{st: open(), done: make(chan struct{})}
		s.c = store.NewCluster(s.st, slog.New(slog.DiscardHandler))
		s.c.Instance = name
		s.c.Heartbeat = 200 * time.Millisecond
		var runCtx context.Context
		runCtx, s.cancel = context.WithCancel(ctx)
		go func() { s.c.Run(runCtx); close(s.done) }()
		t.Cleanup(func() { s.cancel(); <-s.done })
		return s
	}
	write := func(s *server, term store.Term, v string) error {
		return term.Exec(ctx, s.st, `INSERT INTO settings (key, value) VALUES ('fence', ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, `"`+v+`"`)
	}
	a := start("a")
	waitFor(t, "a to lead", a.c.Leading)
	aTerm := a.c.Term()
	if err := write(a, aTerm, "a1"); err != nil {
		t.Fatalf("a's write in its own term: %v", err)
	}
	b := start("b")
	time.Sleep(time.Second)
	if b.c.Leading() {
		t.Fatal("two servers lead")
	}

	// A write of a's checked and not yet committed holds the takeover.
	tx, err := a.st.W.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := aTerm.Check(ctx, tx); err != nil {
		t.Fatalf("check in a's term: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE settings SET value = '"a2"' WHERE key = 'fence'`); err != nil {
		t.Fatal(err)
	}
	a.cancel()
	<-a.done
	time.Sleep(time.Second)
	if b.c.Leading() {
		t.Fatal("b led while a write of a's term was still open")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "b to take over", b.c.Leading)

	// From then on a's term is refused; b's isn't.
	if err := write(a, aTerm, "a3"); !errors.Is(err, store.ErrFenced) {
		t.Fatalf("a's write after b took over: %v, want ErrFenced", err)
	}
	if err := write(b, b.c.Term(), "b1"); err != nil {
		t.Fatalf("b's write in its own term: %v", err)
	}
	var v string
	if err := b.st.R.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'fence'`).Scan(&v); err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if v != `"b1"` {
		t.Fatalf("value %q, want \"b1\"", v)
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
