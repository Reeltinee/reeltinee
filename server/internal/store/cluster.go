package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
)

// Servers sharing a database.
//
// On Postgres any number of servers may share the database. One of them
// leads: it runs the work that must run once (the recorder, DVR sync, guide
// fetches' writes, catalog indexing, ratings, sweeps), for as long as it
// holds a Postgres advisory lock on a connection of its own. That
// connection also listens for wakes (LISTEN/NOTIFY), which is how a server
// that took a request ("index this source now", "a recording was
// scheduled") gets the leader to act on it.
//
// On SQLite there is one server: it always leads, and wakes go nowhere.

// leaderLockKey is the advisory lock the leading server holds ("ReelLead").
const leaderLockKey = 0x5265656c4c656164

// wakeChannel is the NOTIFY channel servers wake one another on.
const wakeChannel = "reeltinee"

// leaseIdleTimeout ends the lease connection's session on the Postgres side
// once nothing arrives on it for this long (idle_session_timeout), which
// frees the lock when the leader vanished without closing it (a network
// partition, a frozen node). The leader's heartbeat (Heartbeat) keeps it
// busy. A leader whose check fails (within two heartbeats) stops its work,
// which can take over a minute (a recording writes its last segments and
// playlist), all before Postgres lets another take over. A leader that
// stops or crashes outright frees the lock at once.
const leaseIdleTimeout = 2 * time.Minute

// Cluster coordinates the servers sharing the database. Register work with
// Lead and Handle before Run.
type Cluster struct {
	st  *Store
	log *slog.Logger
	// Instance names this server among those sharing the database: its
	// host name and a random suffix, new at each start.
	Instance string
	// Heartbeat is how often the lease connection is checked (default 5s);
	// a check that takes as long fails it. Tests shorten it.
	Heartbeat time.Duration

	leading atomic.Bool
	// term is the lease generation this server took when it last began
	// leading (cluster_lease); see Term.
	term      atomic.Int64
	mu        sync.Mutex
	jobs      []func(context.Context)
	handlers  map[string]func(arg string)
	reconnect []func()
	started   bool
	listened  bool
}

// NewCluster is st's cluster, for this server.
func NewCluster(st *Store, log *slog.Logger) *Cluster {
	host, _ := os.Hostname()
	if host == "" {
		host = "reeltinee"
	}
	b := make([]byte, 3)
	rand.Read(b)
	return &Cluster{st: st, log: log, Instance: host + "-" + hex.EncodeToString(b), handlers: map[string]func(string){}}
}

// Shared reports whether other servers may share the database (Postgres).
func (c *Cluster) Shared() bool { return c != nil && c.st.Postgres }

// Leading reports whether this server leads now. On SQLite, or with a nil
// Cluster (tests), there is one server, which always leads, from before
// Run starts.
func (c *Cluster) Leading() bool { return !c.Shared() || c.leading.Load() }

// Lead runs fn whenever this server leads, with a context that ends when it
// stops leading (or the server stops); fn returns once it has stopped
// working. fn may run again after a later takeover.
func (c *Cluster) Lead(fn func(ctx context.Context)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started {
		panic("store: Cluster.Lead after Run")
	}
	c.jobs = append(c.jobs, fn)
}

// Handle runs fn with the argument of each wake on topic another server
// sends (Wake). fn should be quick: it runs on the lease connection's loop.
func (c *Cluster) Handle(topic string, fn func(arg string)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.handlers[topic] = fn
}

// OnReconnect runs fn each time the lease connection listens again after a
// failure: wakes sent meanwhile were lost, so fn reloads what they would
// have told. fn runs on the lease loop; start anything slow in a goroutine.
func (c *Cluster) OnReconnect(fn func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reconnect = append(c.reconnect, fn)
}

// maxWakeArg bounds a wake's argument: NOTIFY payloads stop at 8000 bytes.
const maxWakeArg = 7000

// Wake tells the other servers sharing the database about topic, in the
// background; their handlers (Handle) act on it. The caller acts on it
// here itself. On SQLite, or a nil Cluster, it does nothing.
func (c *Cluster) Wake(topic, arg string) {
	if !c.Shared() {
		return
	}
	if len(arg) > maxWakeArg {
		c.log.Warn("cluster: wake argument too long; not sent", "topic", topic, "bytes", len(arg))
		return
	}
	payload := c.Instance + "\x1f" + topic + "\x1f" + arg
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := c.st.C.ExecContext(ctx, `SELECT pg_notify(?, ?)`, wakeChannel, payload); err != nil {
			c.log.Warn("cluster: waking the other servers failed", "topic", topic, "err", err)
		}
	}()
}

func (c *Cluster) dispatch(payload string) {
	from, rest, ok := strings.Cut(payload, "\x1f")
	if !ok || from == c.Instance {
		return
	}
	topic, arg, _ := strings.Cut(rest, "\x1f")
	c.mu.Lock()
	h := c.handlers[topic]
	c.mu.Unlock()
	if h != nil {
		h(arg)
	}
}

// Run keeps the lease until ctx ends: on SQLite it leads at once; on
// Postgres it leads while it holds the lock, retrying the connection when
// it fails, and listens for wakes. It returns once the leader's work has
// stopped and the lock is free.
func (c *Cluster) Run(ctx context.Context) {
	c.mu.Lock()
	c.started = true
	c.mu.Unlock()
	if !c.Shared() {
		stop := c.startJobs(ctx)
		<-ctx.Done()
		stop()
		return
	}
	backoff := time.Second
	for ctx.Err() == nil {
		began := time.Now()
		err := c.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(began) > time.Minute {
			backoff = time.Second
		}
		c.log.Warn("cluster: lease connection lost; reconnecting", "err", err, "in", backoff)
		t := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		backoff = min(2*backoff, 30*time.Second)
	}
}

func (c *Cluster) heartbeat() time.Duration {
	if c.Heartbeat > 0 {
		return c.Heartbeat
	}
	return 5 * time.Second
}

// session is one lease connection's life: it listens, takes the lock when
// it is free, and checks the connection every heartbeat. When the
// connection fails or ctx ends, the leader's work stops before the
// connection (and with it the lock) is let go.
func (c *Cluster) session(ctx context.Context) error {
	cfg := c.st.pgConfig.Copy()
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = map[string]string{}
	}
	cfg.RuntimeParams["application_name"] = "reeltinee-lease"
	cfg.RuntimeParams["idle_session_timeout"] = strconv.FormatInt(leaseIdleTimeout.Milliseconds(), 10) // ms
	beat := c.heartbeat()
	cctx, cancel := context.WithTimeout(ctx, 2*beat)
	conn, err := pgx.ConnectConfig(cctx, cfg)
	cancel()
	if err != nil {
		return err
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn.Close(cctx)
	}()
	var stop func()
	defer func() {
		if stop != nil {
			stop()
			c.log.Info("cluster: stopped leading background work", "instance", c.Instance)
		}
	}()
	check := func(sql string, args ...any) (pgx.Row, context.CancelFunc) {
		qctx, cancel := context.WithTimeout(ctx, beat)
		return conn.QueryRow(qctx, sql, args...), cancel
	}
	lctx, lcancel := context.WithTimeout(ctx, beat)
	_, err = conn.Exec(lctx, `LISTEN `+wakeChannel)
	lcancel()
	if err != nil {
		return err
	}
	c.mu.Lock()
	again := c.listened
	c.listened = true
	fns := append([]func(){}, c.reconnect...)
	c.mu.Unlock()
	if again {
		for _, fn := range fns {
			fn()
		}
	}
	var one int
	lastBeat := time.Now()
	for {
		if stop == nil {
			var got bool
			row, done := check(`SELECT pg_try_advisory_lock($1)`, int64(leaderLockKey))
			err := row.Scan(&got)
			done()
			if err != nil {
				return err
			}
			if got {
				// A new term before any work: from its commit, writes
				// fenced with an older one are refused (Term.Check).
				row, done := check(`INSERT INTO cluster_lease (id, generation, instance, taken_at) VALUES (1, 1, $1, $2)
					ON CONFLICT (id) DO UPDATE SET generation = cluster_lease.generation + 1,
					instance = excluded.instance, taken_at = excluded.taken_at RETURNING generation`,
					c.Instance, time.Now().Unix())
				var term int64
				err := row.Scan(&term)
				done()
				if err != nil {
					// Closing the connection frees the lock.
					return err
				}
				c.term.Store(term)
				c.log.Info("cluster: leading background work", "instance", c.Instance, "term", term)
				stop = c.startJobs(ctx)
			}
			lastBeat = time.Now()
		}
		wctx, cancel := context.WithTimeout(ctx, max(beat-time.Since(lastBeat), time.Millisecond))
		n, err := conn.WaitForNotification(wctx)
		cancel()
		switch {
		case ctx.Err() != nil:
			return nil
		case err == nil:
			c.dispatch(n.Payload)
			if time.Since(lastBeat) < beat {
				continue
			}
		case !errors.Is(err, context.DeadlineExceeded) && !pgconnTimeout(err):
			return err
		}
		row, done := check(`SELECT 1`)
		err = row.Scan(&one)
		done()
		if err != nil {
			return err
		}
		lastBeat = time.Now()
	}
}

// pgconnTimeout reports whether err is a wait that ran out of time.
func pgconnTimeout(err error) bool {
	var t interface{ Timeout() bool }
	return errors.As(err, &t) && t.Timeout()
}

// startJobs marks this server as leading and runs every Lead function; the
// function it returns marks it as not leading, ends their context and waits
// for them.
func (c *Cluster) startJobs(ctx context.Context) func() {
	c.mu.Lock()
	jobs := append([]func(context.Context){}, c.jobs...)
	c.mu.Unlock()
	lctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	c.leading.Store(true)
	for _, j := range jobs {
		wg.Go(func() { j(lctx) })
	}
	return func() {
		c.leading.Store(false)
		cancel()
		wg.Wait()
	}
}

// ErrFenced is a leader's write refused because another server has taken
// the lead since its term began (Term.Check).
var ErrFenced = errors.New("store: another server leads now")

// Term is a leading server's term: the lease generation it took when it
// began leading. A server that lost the lease without noticing yet (its
// connection was cut on the Postgres side) keeps its old term, so its
// writes are refused once another server has taken over. The zero Term,
// on SQLite or with a nil Cluster, fences nothing.
type Term struct {
	c   *Cluster
	gen int64
}

// Term is this server's current term. Call it from a Lead function, and
// keep it for the work started there.
func (c *Cluster) Term() Term {
	if !c.Shared() {
		return Term{}
	}
	return Term{c: c, gen: c.term.Load()}
}

// Fences reports whether t fences anything: false for the zero Term.
func (t Term) Fences() bool { return t.c != nil }

// Check refuses tx (ErrFenced) when another server has taken the lead
// since t began. It holds the lease row shared until tx ends, so a server
// taking over waits for tx to commit before its term starts: a write
// either lands before the takeover or not at all.
func (t Term) Check(ctx context.Context, tx *sql.Tx) error {
	if t.c == nil {
		return nil
	}
	var gen int64
	err := tx.QueryRowContext(ctx, `SELECT generation FROM cluster_lease WHERE id = 1 FOR SHARE`).Scan(&gen)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrFenced
	case err != nil:
		return err
	case gen != t.gen:
		return ErrFenced
	}
	return nil
}

// Exec runs one statement on st's writer in a transaction fenced by t.
func (t Term) Exec(ctx context.Context, st *Store, query string, args ...any) error {
	return st.Tx(ctx, func(tx *sql.Tx) error {
		if err := t.Check(ctx, tx); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, query, args...)
		return err
	})
}
