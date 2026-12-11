package api

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback"
)

// Admitting plays.
//
// A play is admitted (reserve) before it starts and counts as starting
// until its ticket is registered (commit) or it fails (release), so plays
// starting together can't each pass a limit that counted only the tickets
// already registered. REELTINEE_MAX_SESSIONS_PER_USER counts a user's tickets,
// and starting plays: at most that many of theirs start at once, and their
// oldest tickets beyond it end once the new one has started, not before.
// REELTINEE_MAX_SESSIONS counts what runs: each direct play and each HLS
// session once, however many viewers share a live session, and each play
// starting one of its own; a viewer joining a running live session adds
// nothing to it.

// errStarting: the user has as many plays starting as they may have.
var errStarting = errors.New("too many plays starting")

// reservation is a play admitted and starting.
type reservation struct {
	p      *plays
	userID string
	// own: the play runs something of its own (a direct play, a new
	// session), rather than joining a live session.
	own  bool
	done bool // committed or released, under p.mu
	// s and rowID, when set, are the service whose other servers counted
	// the play (fleet.go), and its start row.
	s     *Service
	rowID string
}

// reserve admits a play of userID's: errStarting if they have
// MaxPerUser plays starting, playback.ErrBusy if one of its own would
// take more than MaxSessions, both as lim has them (the request's view of
// the limits). The caller commits or releases it.
func (s *Service) reserve(userID string, own bool, lim PlaybackLimits) (*reservation, error) {
	if s.fleet != nil && (lim.MaxPerUser > 0 || (own && lim.MaxSessions > 0)) {
		if res, err, ok := s.reserveShared(userID, own, lim); ok {
			return res, err
		}
	}
	p := &s.plays
	p.mu.Lock()
	defer p.mu.Unlock()
	if n := lim.MaxPerUser; n > 0 && p.startingUser[userID] >= n {
		return nil, errStarting
	}
	// What the play will replace of the user's own doesn't count.
	if n := lim.MaxSessions; own && n > 0 && p.running(p.replaced(userID, lim.MaxPerUser))+p.startingOwn >= n {
		return nil, playback.ErrBusy
	}
	p.startingUser[userID]++
	if own {
		p.startingOwn++
	}
	return &reservation{p: p, userID: userID, own: own}, nil
}

// running counts what the tickets but except run: each direct play, and
// each session once. Under p.mu.
func (p *plays) running(except []*ticket) int {
	seen := map[any]struct{}{}
	for _, t := range p.tickets {
		switch {
		case slices.Contains(except, t):
		case t.session != nil:
			seen[t.session] = struct{}{}
		default:
			seen[t] = struct{}{}
		}
	}
	return len(seen)
}

// replaced is userID's oldest tickets that a new one of theirs puts beyond
// maxPerUser (and commit will end). Under p.mu.
func (p *plays) replaced(userID string, maxPerUser int) []*ticket {
	if maxPerUser <= 0 {
		return nil
	}
	var mine []*ticket
	for _, t := range p.tickets {
		if t.userID == userID {
			mine = append(mine, t)
		}
	}
	if len(mine) < maxPerUser {
		return nil
	}
	slices.SortFunc(mine, func(a, b *ticket) int { return a.started.Compare(b.started) })
	return mine[:len(mine)-maxPerUser+1]
}

// unreserve ends r's count as starting. Under p.mu.
func (r *reservation) unreserve() bool {
	if r.done {
		return false
	}
	r.done = true
	if r.p.startingUser[r.userID]--; r.p.startingUser[r.userID] <= 0 {
		delete(r.p.startingUser, r.userID)
	}
	if r.own {
		r.p.startingOwn--
	}
	return true
}

// release gives up r: the play failed. Releasing a committed or released
// reservation does nothing.
func (r *reservation) release() {
	r.p.mu.Lock()
	released := r.unreserve()
	r.p.mu.Unlock()
	if released && r.s != nil {
		f := r.s.fleet
		f.starting(r.rowID, false)
		f.exec("releasing a start", `DELETE FROM cluster_plays WHERE instance = ? AND id = ?`, f.instance, r.rowID)
	}
}

// commit registers the play's ticket t and returns the user's oldest
// tickets beyond maxPerUser (never t), for the caller to end.
func (r *reservation) commit(t *ticket, maxPerUser int) []*ticket {
	p := r.p
	p.mu.Lock()
	r.unreserve()
	evict := p.replaced(r.userID, maxPerUser)
	p.tickets[t.id] = t
	p.mu.Unlock()
	if r.s != nil {
		evict = r.s.commitShared(r, t, maxPerUser, evict)
	}
	return evict
}

// endEvicted ends tickets a new play put over the user's limit.
func (s *Service) endEvicted(ctx context.Context, evict []*ticket) {
	for _, old := range evict {
		s.log.Info("playback: user at session limit, ending their oldest", "ticket", old.id, "user", old.userID)
		s.endTicket(ctx, old, "the user started another")
	}
}

// reserveYielding is reserve, except that a play refused as busy (the
// server at REELTINEE_MAX_SESSIONS) first ends the same user's silent tickets
// (yieldQuiet) and is admitted again if any ended.
func (s *Service) reserveYielding(ctx context.Context, userID string, own bool, lim PlaybackLimits) (*reservation, error) {
	res, err := s.reserve(userID, own, lim)
	if errors.Is(err, playback.ErrBusy) && s.yieldQuiet(ctx, userID) {
		res, err = s.reserve(userID, own, lim)
	}
	return res, err
}

// yieldQuiet ends userID's silent direct tickets and quiet live ones (see
// yieldDirect and yieldLive), here and on the other servers sharing the
// database (yieldRemote), and says whether it ended any.
func (s *Service) yieldQuiet(ctx context.Context, userID string) bool {
	direct := s.yieldDirect(ctx, userID)
	live := s.yieldLive(ctx, userID)
	// Sharing a database, the server is busy counting the others' plays
	// too: the user's quiet ones there give way as well (fleet.go).
	remote := s.yieldRemote(ctx, userID)
	return direct || live || remote
}

// directYield: a direct ticket with no read in flight, and no file
// request or progress report for this long, gives way to the same user's
// new play when the server has no slot for it (see yieldDirect). Every
// player reports progress every 10 s while it runs, playing or paused.
const directYield = 30 * time.Second

// yieldDirect ends userID's direct tickets silent for directYield, and
// says whether it ended any. An app killed mid-play, or a phone that died,
// leaves its direct ticket holding a slot until directIdle; a player that
// is only suspended in the background (a paused iPhone app or Safari tab)
// is told the ticket ended when it wakes, as by any other new play of the
// same user.
func (s *Service) yieldDirect(ctx context.Context, userID string) bool {
	now := time.Now()
	var silent []*ticket
	for _, t := range s.plays.all() {
		if t.session != nil || t.userID != userID {
			continue
		}
		t.mu.Lock()
		if t.reads == 0 && now.Sub(t.lastActive) > directYield {
			silent = append(silent, t)
		}
		t.mu.Unlock()
	}
	for _, t := range silent {
		s.log.Info("playback: no slot, ending the user's silent direct ticket", "ticket", t.id, "user", userID)
		s.endTicket(ctx, t, "the user started another")
	}
	return len(silent) > 0
}

// liveYield: a live ticket whose viewer has fetched and reported nothing
// for this long gives way to the same user's new play (see yieldLive). A
// player showing the channel fetches its playlist every few seconds.
const liveYield = 10 * time.Second

// yieldLive ends userID's live tickets that have gone quiet for liveYield,
// and says whether it ended any. A player that left a channel without
// ending its ticket (the page closed, a retry made a second ticket)
// otherwise keeps the channel's session, and its conversion slot, until
// the idle timeout, and the same person's next play is refused as busy.
func (s *Service) yieldLive(ctx context.Context, userID string) bool {
	now := time.Now()
	var quiet []*ticket
	for _, t := range s.plays.all() {
		if !t.live || t.userID != userID {
			continue
		}
		t.mu.Lock()
		if now.Sub(t.lastActive) > liveYield {
			quiet = append(quiet, t)
		}
		t.mu.Unlock()
	}
	for _, t := range quiet {
		s.log.Info("playback: no conversion slot, ending the user's quiet live ticket", "ticket", t.id, "user", userID)
		s.endTicket(ctx, t, "the user started another")
	}
	return len(quiet) > 0
}

// reserveTuner counts a live start on source group, if the group's live
// sessions and the starts already counted leave one of its limit streams
// free (0: no limit). release ends the count; call it once the session
// has started (the Manager counts it from then) or failed.
func (s *Service) reserveTuner(group string, limit int) (release func(), ok bool) {
	if limit <= 0 {
		return func() {}, true
	}
	if s.fleet != nil {
		if release, admitted, ok := s.reserveTunerShared(group, limit); ok {
			return release, admitted
		}
	}
	p := &s.plays
	p.mu.Lock()
	defer p.mu.Unlock()
	if s.pb.Manager.GroupSessions(group)+p.startingLive[group] >= limit {
		return nil, false
	}
	p.startingLive[group]++
	return func() {
		p.mu.Lock()
		if p.startingLive[group]--; p.startingLive[group] <= 0 {
			delete(p.startingLive, group)
		}
		p.mu.Unlock()
	}, true
}
