package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/playback"
)

// Limits across servers.
//
// Servers sharing a Postgres database count one another's plays toward
// REELTINEE_MAX_SESSIONS, REELTINEE_MAX_SESSIONS_PER_USER and a source's
// stream limit (its tuners). Each server keeps its rows in cluster_plays:
// a "ticket" row per play ticket (run: what it runs, counted once), a
// "start" row per play admitted and starting, a "tstart" row per live
// start holding a tuner, and a "tuner" row per source with its live
// sessions (n). Admissions on every server take turns on an advisory
// lock, so two servers can't both take the last slot. A server rewrites
// its rows every fleetEvery; rows not rewritten for fleetStale (a server
// that died) stop counting. A new play that puts its user over the limit
// marks their oldest ticket on another server ended; that server ends it
// at its next rewrite, and its player gets ticket_ended.
//
// A ticket row also carries the play as the admin's sessions list shows it
// (info), so an admin on any server lists every server's plays and stops
// one held elsewhere (marked ended, as above), and a new play refused as
// busy can end the same user's quiet tickets on the others (yieldRemote).
//
// REELTINEE_MAX_TRANSCODES stays per server: it bounds the GPU of the node
// a server runs on. On SQLite there is one server and none of this runs
// (s.fleet is nil).

const (
	// fleetLockKey is the advisory lock admissions take turns on ("ReelPlay").
	fleetLockKey = 0x5265656c506c6179
	// fleetEvery is how often a server rewrites its rows.
	fleetEvery = 5 * time.Second
	// fleetStale: rows older than this don't count.
	fleetStale = 30 * time.Second
	// fleetForget: the leading server deletes rows older than this.
	fleetForget = time.Hour
	// fleetTimeout bounds an admission's round trips; past it the server
	// admits on its own counts.
	fleetTimeout = 3 * time.Second
)

// fleet is this server's view of the others sharing the database.
type fleet struct {
	db       *sql.DB
	instance string
	log      *slog.Logger
	poke     chan struct{}
	now      func() time.Time
	// starts are this server's start and tstart rows whose play is still
	// starting: syncFleet keeps those and deletes any other (a release
	// whose delete failed).
	mu     sync.Mutex
	starts map[string]bool
}

func newFleet(db *sql.DB, instance string, log *slog.Logger) *fleet {
	return &fleet{db: db, instance: instance, log: log, poke: make(chan struct{}, 1), now: time.Now, starts: map[string]bool{}}
}

// starting marks a start row as in use (on) or done.
func (f *fleet) starting(rowID string, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if on {
		f.starts[rowID] = true
	} else {
		delete(f.starts, rowID)
	}
}

func (f *fleet) activeStarts() map[string]bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]bool, len(f.starts))
	for k := range f.starts {
		out[k] = true
	}
	return out
}

// changed asks for this server's rows to be rewritten now.
func (f *fleet) changed() {
	if f == nil {
		return
	}
	select {
	case f.poke <- struct{}{}:
	default:
	}
}

// fleetRow is another server's row.
type fleetRow struct {
	instance, id, kind, userID, run, grp string
	n                                    int
	started                              time.Time
	// info is a ticket row's fleetInfo (JSON), "" if none.
	info string
	// age is how long ago the row was last written, by the database's
	// clock.
	age time.Duration
}

// fleetInfo is what a ticket row says of its play (cluster_plays.info):
// the admin's view of it, and whether it plays direct with reads in
// flight, for the quiet-ticket yield.
type fleetInfo struct {
	Session AdminSession `json:"session"`
	Direct  bool         `json:"direct,omitempty"`
	Reads   int          `json:"reads,omitempty"`
	// IdleMs is how long the ticket had been idle when its server wrote
	// the row, by that server's clock, so no one compares clocks.
	IdleMs int64 `json:"idle_ms,omitempty"`
}

// fleetInfoOf is t's row info, as JSON.
func (s *Service) fleetInfoOf(t *ticket) string {
	fi := fleetInfo{Session: s.adminSession(t), Direct: t.session == nil}
	t.mu.Lock()
	fi.Reads = t.reads
	fi.IdleMs = max(time.Since(t.lastActive), 0).Milliseconds()
	t.mu.Unlock()
	b, err := json.Marshal(fi)
	if err != nil {
		return ""
	}
	return string(b)
}

// parse is r's info, if it has one that reads.
func (r fleetRow) parse() (fleetInfo, bool) {
	var fi fleetInfo
	if r.info == "" || json.Unmarshal([]byte(r.info), &fi) != nil {
		return fleetInfo{}, false
	}
	return fi, true
}

// others is what the other servers run now.
type others []fleetRow

func (f *fleet) others(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) (others, error) {
	rows, err := q.QueryContext(ctx, `SELECT instance, id, kind, user_id, run, grp, n, started_at, info, unixepoch() - seen_at FROM cluster_plays
		WHERE instance <> ? AND seen_at >= unixepoch() - ? AND ended = ''`, f.instance, int64(fleetStale/time.Second))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out others
	for rows.Next() {
		var r fleetRow
		var started, age int64
		if err := rows.Scan(&r.instance, &r.id, &r.kind, &r.userID, &r.run, &r.grp, &r.n, &started, &r.info, &age); err != nil {
			return nil, err
		}
		r.started = time.UnixMilli(started)
		r.age = time.Duration(max(age, 0)) * time.Second
		out = append(out, r)
	}
	return out, rows.Err()
}

// runs counts what the others run, each ticket's run once, except the
// tickets in skip, plus their plays starting with a run of their own.
func (o others) runs(skip []fleetRow) int {
	seen := map[[2]string]struct{}{}
	for _, r := range o {
		if (r.kind != "ticket" && r.kind != "start") || r.run == "" {
			continue
		}
		if slices.ContainsFunc(skip, func(x fleetRow) bool { return x.instance == r.instance && x.id == r.id }) {
			continue
		}
		seen[[2]string{r.instance, r.run}] = struct{}{}
	}
	return len(seen)
}

// tickets is userID's tickets on the others.
func (o others) tickets(userID string) []fleetRow {
	var out []fleetRow
	for _, r := range o {
		if r.kind == "ticket" && r.userID == userID {
			out = append(out, r)
		}
	}
	return out
}

// starting counts userID's plays starting on the others.
func (o others) starting(userID string) int {
	n := 0
	for _, r := range o {
		if r.kind == "start" && r.userID == userID {
			n++
		}
	}
	return n
}

// tuners counts group's live sessions and live starts on the others.
func (o others) tuners(group string) int {
	n := 0
	for _, r := range o {
		switch {
		case r.grp != group:
		case r.kind == "tuner":
			n += r.n
		case r.kind == "tstart":
			n++
		}
	}
	return n
}

// admit runs fn in a transaction holding the admissions lock, with the
// others' rows; fn decides under p.mu and may add a row of this server's
// through the transaction.
func (f *fleet) admit(fn func(ctx context.Context, tx *sql.Tx, o others) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), fleetTimeout)
	defer cancel()
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(?)`, int64(fleetLockKey)); err != nil {
		return err
	}
	o, err := f.others(ctx, tx)
	if err != nil {
		return err
	}
	if err := fn(ctx, tx, o); err != nil {
		return err
	}
	return tx.Commit()
}

// insertRow adds a row of this server's; a start or tstart row counts as
// in use until starting(rowID, false). A ticket's row may be there already
// (syncFleet wrote it first); it is left as it is, ended mark included.
// started_at is in milliseconds, this server's clock (it orders a user's
// tickets); seen_at is in seconds, the database's clock, so servers' clocks
// needn't agree for rows to count as fresh.
func (f *fleet) insertRow(ctx context.Context, tx *sql.Tx, kind, rowID, userID, run, grp string, started time.Time, info string) error {
	if kind == "start" || kind == "tstart" {
		f.starting(rowID, true)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO cluster_plays (instance, id, kind, user_id, run, grp, started_at, seen_at, info)
		VALUES (?, ?, ?, ?, ?, ?, ?, unixepoch(), ?) ON CONFLICT (instance, id) DO NOTHING`,
		f.instance, rowID, kind, userID, run, grp, started.UnixMilli(), info)
	return err
}

// remoteSessions is the other servers' plays as their rows last said,
// for the admin's sessions list.
func (f *fleet) remoteSessions(parent context.Context) ([]AdminSession, error) {
	ctx, cancel := context.WithTimeout(parent, fleetTimeout)
	defer cancel()
	o, err := f.others(ctx, f.db)
	if err != nil {
		return nil, err
	}
	var out []AdminSession
	for _, r := range o {
		if r.kind != "ticket" {
			continue
		}
		fi, ok := r.parse()
		if !ok {
			// A server too old to write it, or a row just made: listed
			// by what the row knows.
			fi.Session = AdminSession{ID: r.id, User: UserBrief{ID: r.userID}, StartedAt: r.started.UTC(), Reasons: []string{}}
		}
		fi.Session.ID, fi.Session.User.ID, fi.Session.Server = r.id, r.userID, r.instance
		out = append(out, fi.Session)
	}
	return out, nil
}

// endRemote marks ticket id ended for the other server holding it, with
// why, and returns that server ("" when no other server holds it).
func (f *fleet) endRemote(parent context.Context, id, why string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, fleetTimeout)
	defer cancel()
	var inst string
	err := f.db.QueryRowContext(ctx, `UPDATE cluster_plays SET ended = ? WHERE kind = 'ticket' AND id = ? AND instance <> ?
		AND ended = '' AND seen_at >= unixepoch() - ? RETURNING instance`, why, id, f.instance, int64(fleetStale/time.Second)).Scan(&inst)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return inst, err
}

// yieldRemote is yieldQuiet for userID's tickets on the other servers:
// their direct tickets silent for directYield and live ones quiet for
// liveYield, by what their rows last said (the idle time their server
// measured plus the row's age by the database's clock, less a second for
// its rounding), are marked ended for their servers to end, and no longer
// count toward the limits. It says whether it marked any.
func (s *Service) yieldRemote(ctx context.Context, userID string) bool {
	f := s.fleet
	if f == nil {
		return false
	}
	qctx, cancel := context.WithTimeout(ctx, fleetTimeout)
	defer cancel()
	o, err := f.others(qctx, f.db)
	if err != nil {
		f.log.Warn("playback: shared play counts: the user's plays on other servers", "err", err)
		return false
	}
	ended := false
	for _, r := range o.tickets(userID) {
		fi, ok := r.parse()
		if !ok {
			continue
		}
		idle := time.Duration(fi.IdleMs)*time.Millisecond + r.age - time.Second
		quiet := (fi.Session.Live && idle > liveYield) ||
			(fi.Direct && !fi.Session.Live && fi.Reads == 0 && idle > directYield)
		if !quiet {
			continue
		}
		inst, err := f.endRemote(ctx, r.id, "the user started another")
		if err != nil {
			f.log.Warn("playback: shared play counts: ending a quiet play on another server", "err", err)
			continue
		}
		if inst == "" {
			continue
		}
		s.log.Info("playback: no slot, ending the user's quiet ticket on another server", "ticket", r.id, "server", inst, "user", userID)
		s.cluster.Wake(wakeFleet, inst)
		ended = true
	}
	return ended
}

// exec runs one statement outside an admission, bounded by fleetTimeout,
// logging a failure.
func (f *fleet) exec(what, q string, args ...any) {
	ctx, cancel := context.WithTimeout(context.Background(), fleetTimeout)
	defer cancel()
	if _, err := f.db.ExecContext(ctx, q, args...); err != nil {
		f.log.Warn("playback: shared play counts: "+what, "err", err)
	}
}

// fleetUnavailable logs an admission made on this server's counts alone.
func (f *fleet) fleetUnavailable(err error) {
	f.log.Warn("playback: shared play counts unavailable; admitting on this server's counts", "err", err)
}

// reserveShared is reserve with the other servers' plays counted. It
// returns ok false when the database failed, for reserve to admit on this
// server's counts.
func (s *Service) reserveShared(userID string, own bool, lim PlaybackLimits) (res *reservation, err error, ok bool) {
	f := s.fleet
	p := &s.plays
	rowID := id.New()
	err = f.admit(func(ctx context.Context, tx *sql.Tx, o others) error {
		// Decided and counted here under p.mu, which every request takes,
		// so the row's round trip comes after; the admissions lock keeps
		// the decision and the row together for the other servers.
		p.mu.Lock()
		if n := lim.MaxPerUser; n > 0 && p.startingUser[userID]+o.starting(userID) >= n {
			p.mu.Unlock()
			return errStarting
		}
		// What the play will replace of the user's own, here and on the
		// others, doesn't count.
		local, remote := p.replacedShared(userID, lim.MaxPerUser, o.tickets(userID), nil)
		if n := lim.MaxSessions; own && n > 0 && p.running(local)+p.startingOwn+o.runs(remote) >= n {
			p.mu.Unlock()
			return playback.ErrBusy
		}
		p.startingUser[userID]++
		if own {
			p.startingOwn++
		}
		res = &reservation{p: p, userID: userID, own: own, s: s, rowID: rowID}
		p.mu.Unlock()
		run := ""
		if own {
			run = rowID
		}
		return f.insertRow(ctx, tx, "start", rowID, userID, run, "", f.now(), "")
	})
	switch {
	case errors.Is(err, errStarting), errors.Is(err, playback.ErrBusy):
		return nil, err, true
	case err != nil && res != nil:
		// Counted here, but the row didn't commit: a reservation of this
		// server's alone.
		f.starting(rowID, false)
		res.s, res.rowID = nil, ""
		f.fleetUnavailable(err)
		return res, nil, true
	case err != nil:
		f.fleetUnavailable(err)
		return nil, nil, false
	}
	return res, nil, true
}

// replacedShared is replaced across servers: of userID's tickets here
// (but except) and remote (theirs on the others), the oldest that a new one
// of theirs puts beyond maxPerUser, split into this server's and the
// others'. Under p.mu.
func (p *plays) replacedShared(userID string, maxPerUser int, remote []fleetRow, except *ticket) ([]*ticket, []fleetRow) {
	if maxPerUser <= 0 {
		return nil, nil
	}
	type one struct {
		t       *ticket
		r       fleetRow
		id      string
		started time.Time
	}
	var all []one
	for _, t := range p.tickets {
		if t.userID == userID && t != except {
			all = append(all, one{t: t, id: t.id, started: t.started.Truncate(time.Millisecond)})
		}
	}
	for _, r := range remote {
		all = append(all, one{r: r, id: r.id, started: r.started})
	}
	if len(all) < maxPerUser {
		return nil, nil
	}
	// By start to the millisecond, as rows keep it, then by ticket ID, so
	// every server orders them alike.
	slices.SortFunc(all, func(a, b one) int {
		if c := a.started.Compare(b.started); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
	var local []*ticket
	var others []fleetRow
	for _, x := range all[:len(all)-maxPerUser+1] {
		if x.t != nil {
			local = append(local, x.t)
		} else {
			others = append(others, x.r)
		}
	}
	return local, others
}

// commitShared registers t across servers: its start row becomes its
// ticket row, and the user's tickets on the others that it puts beyond
// maxPerUser are marked ended for their servers to end. It returns the
// tickets here to end instead of local, which counted only this server's.
func (s *Service) commitShared(r *reservation, t *ticket, maxPerUser int, local []*ticket) []*ticket {
	f := s.fleet
	evict := local
	var woken []string
	// Done starting whatever happens below; a row left behind goes at the
	// next rewrite.
	f.starting(r.rowID, false)
	err := f.admit(func(ctx context.Context, tx *sql.Tx, o others) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM cluster_plays WHERE instance = ? AND id = ?`, f.instance, r.rowID); err != nil {
			return err
		}
		if err := f.insertRow(ctx, tx, "ticket", t.id, t.userID, ticketRun(t), "", t.started, s.fleetInfoOf(t)); err != nil {
			return err
		}
		p := &s.plays
		p.mu.Lock()
		here, remote := p.replacedShared(r.userID, maxPerUser, o.tickets(r.userID), t)
		p.mu.Unlock()
		for _, x := range remote {
			if _, err := tx.ExecContext(ctx, `UPDATE cluster_plays SET ended = ? WHERE instance = ? AND id = ?`,
				"the user started another", x.instance, x.id); err != nil {
				return err
			}
			woken = append(woken, x.instance)
			s.log.Info("playback: user at session limit, ending their oldest on another server", "ticket", x.id,
				"server", x.instance, "user", x.userID)
		}
		evict = here
		return nil
	})
	for _, inst := range woken {
		// Its server ends the ticket now rather than at its next rewrite.
		s.cluster.Wake(wakeFleet, inst)
	}
	if err != nil {
		f.log.Warn("playback: shared play counts: registering a ticket", "err", err)
		f.exec("releasing a start", `DELETE FROM cluster_plays WHERE instance = ? AND id = ?`, f.instance, r.rowID)
		f.changed()
		return local
	}
	return evict
}

// ticketRun is what t runs, counted once toward REELTINEE_MAX_SESSIONS:
// its session (which live viewers share), or itself.
func ticketRun(t *ticket) string {
	if t.session != nil {
		return t.session.ID()
	}
	return t.id
}

// reserveTunerShared is reserveTuner with the other servers' live sessions
// and starts on group counted. ok is false when the database failed.
func (s *Service) reserveTunerShared(group string, limit int) (release func(), admitted, ok bool) {
	f := s.fleet
	p := &s.plays
	rowID := id.New()
	err := f.admit(func(ctx context.Context, tx *sql.Tx, o others) error {
		p.mu.Lock()
		if s.pb.Manager.GroupSessions(group)+p.startingLive[group]+o.tuners(group) >= limit {
			p.mu.Unlock()
			return playback.ErrSourceBusy
		}
		p.startingLive[group]++
		admitted = true
		p.mu.Unlock()
		return f.insertRow(ctx, tx, "tstart", rowID, "", "", group, f.now(), "")
	})
	switch {
	case errors.Is(err, playback.ErrSourceBusy):
		return nil, false, true
	case err != nil && !admitted:
		f.fleetUnavailable(err)
		return nil, false, false
	}
	committed := err == nil
	if err != nil {
		f.starting(rowID, false)
		f.fleetUnavailable(err)
	}
	return func() {
		p.mu.Lock()
		if p.startingLive[group]--; p.startingLive[group] <= 0 {
			delete(p.startingLive, group)
		}
		p.mu.Unlock()
		if !committed {
			return
		}
		// The session started (or didn't): its count replaces the start's
		// in one step, so the others never see neither. The count is read
		// under the admissions lock, so two of these can't write theirs out
		// of order.
		f.starting(rowID, false)
		err := f.admit(func(ctx context.Context, tx *sql.Tx, _ others) error {
			if _, err := tx.ExecContext(ctx, `DELETE FROM cluster_plays WHERE instance = ? AND id = ?`, f.instance, rowID); err != nil {
				return err
			}
			return f.upsertTuner(ctx, tx, group, s.pb.Manager.GroupSessions(group))
		})
		if err != nil {
			f.log.Warn("playback: shared play counts: a live start", "err", err)
		}
	}, true, true
}

// upsertTuner sets this server's tuner row for group to n sessions.
func (f *fleet) upsertTuner(ctx context.Context, tx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, group string, n int) error {
	if n <= 0 {
		_, err := tx.ExecContext(ctx, `DELETE FROM cluster_plays WHERE instance = ? AND id = ?`, f.instance, "tuner:"+group)
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO cluster_plays (instance, id, kind, grp, n, started_at, seen_at) VALUES (?, ?, 'tuner', ?, ?, ?, unixepoch())
		ON CONFLICT (instance, id) DO UPDATE SET n = excluded.n, seen_at = excluded.seen_at`,
		f.instance, "tuner:"+group, group, n, f.now().UnixMilli())
	return err
}

// RunFleet keeps this server's rows in cluster_plays current until ctx
// ends, then deletes them: every fleetEvery, and soon after a ticket ends.
// It ends the tickets another server marked ended. The leading server also
// deletes rows a server left behind. Without a shared database it returns
// at once.
func (s *Service) RunFleet(ctx context.Context) {
	f := s.fleet
	if f == nil {
		return
	}
	defer f.exec("deleting this server's rows", `DELETE FROM cluster_plays WHERE instance = ?`, f.instance)
	t := time.NewTicker(fleetEvery)
	defer t.Stop()
	for {
		if err := s.syncFleet(ctx); err != nil && ctx.Err() == nil {
			f.log.Warn("playback: shared play counts: writing this server's plays", "err", err)
		}
		if s.leads() {
			f.exec("deleting rows servers left", `DELETE FROM cluster_plays WHERE seen_at < unixepoch() - ?`, int64(fleetForget/time.Second))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-f.poke:
		}
	}
}

// syncFleet ends what the others marked ended, then rewrites this server's
// ticket and tuner rows from its tickets and sessions.
func (s *Service) syncFleet(parent context.Context) error {
	f := s.fleet
	ctx, cancel := context.WithTimeout(parent, fleetTimeout)
	defer cancel()
	rows, err := f.db.QueryContext(ctx, `SELECT id, ended FROM cluster_plays WHERE instance = ? AND kind = 'ticket' AND ended <> ''`, f.instance)
	if err != nil {
		return err
	}
	ended := map[string]string{}
	for rows.Next() {
		var tid, why string
		if err := rows.Scan(&tid, &why); err != nil {
			rows.Close()
			return err
		}
		ended[tid] = why
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// The ends run beside the rewrite and are waited for after it: a last
	// position waiting on a slow source doesn't hold this server's rows
	// past fleetStale.
	var ending sync.WaitGroup
	defer ending.Wait()
	for tid, why := range ended {
		if t := s.plays.get(tid); t != nil {
			s.log.Info("playback: another server ended a ticket here", "ticket", t.id, "user", t.userID, "why", why)
			// Not the rewrite's deadline: the last position is written
			// within endTicket's own. The rewrite below leaves its row,
			// marked ended, to the next one.
			ending.Go(func() { s.endTicket(context.WithoutCancel(parent), t, why) })
		}
	}

	ctx, cancel2 := context.WithTimeout(parent, fleetTimeout)
	defer cancel2()
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Under the admissions lock, so a ticket or live session registered
	// while this runs is in the snapshot below, not deleted as unknown.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(?)`, int64(fleetLockKey)); err != nil {
		return err
	}
	want := map[string]fleetRow{}
	for _, t := range s.plays.all() {
		want[t.id] = fleetRow{id: t.id, kind: "ticket", userID: t.userID, run: ticketRun(t), started: t.started, info: s.fleetInfoOf(t)}
	}
	tuners := map[string]int{}
	if s.pb != nil && s.pb.Manager != nil {
		tuners = s.pb.Manager.GroupCounts()
	}
	starts := f.activeStarts()
	if _, err := tx.ExecContext(ctx, `UPDATE cluster_plays SET seen_at = unixepoch() WHERE instance = ?`, f.instance); err != nil {
		return err
	}
	var have []string
	hr, err := tx.QueryContext(ctx, `SELECT id FROM cluster_plays WHERE instance = ?`, f.instance)
	if err != nil {
		return err
	}
	for hr.Next() {
		var x string
		if err := hr.Scan(&x); err != nil {
			hr.Close()
			return err
		}
		have = append(have, x)
	}
	hr.Close()
	if err := hr.Err(); err != nil {
		return err
	}
	for _, x := range have {
		_, isTicket := want[x]
		g, isTuner := strings.CutPrefix(x, "tuner:")
		if isTicket || (isTuner && tuners[g] > 0) || starts[x] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cluster_plays WHERE instance = ? AND id = ?`, f.instance, x); err != nil {
			return err
		}
	}
	for _, r := range want {
		if ended[r.id] != "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cluster_plays (instance, id, kind, user_id, run, started_at, seen_at, info)
			VALUES (?, ?, 'ticket', ?, ?, ?, unixepoch(), ?) ON CONFLICT (instance, id) DO UPDATE SET run = excluded.run,
			seen_at = excluded.seen_at, info = excluded.info`,
			f.instance, r.id, r.userID, r.run, r.started.UnixMilli(), r.info); err != nil {
			return err
		}
	}
	for g, n := range tuners {
		if err := f.upsertTuner(ctx, tx, g, n); err != nil {
			return err
		}
	}
	return tx.Commit()
}
