package api

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Warming a play up.
//
// POST /api/v1/playback/prepare takes the body of POST /api/v1/playback
// and does what a play does before it starts anything: it looks the item
// up, lists its versions, asks for its streamed copies and probes the
// version it would play. It starts no conversion and makes no ticket, so
// it counts against no play limit. A client sends it when a play is
// likely (a title page open for a moment, a Continue Watching card in
// focus); the play that follows takes the probe from mediaCache instead of
// running ffprobe again, and finds the streamed copies already looked
// for.

const (
	// mediaCacheTTL is how long a probe's answer stands in for another
	// probe of the same version.
	mediaCacheTTL = 5 * time.Minute
	// mediaCacheMax bounds the probes kept; the oldest go first.
	mediaCacheMax = 512
	// prepareBurst and prepareEvery bound each user's prepares: a person
	// browsing opens a title every few seconds at most.
	prepareBurst = 20
	prepareEvery = 3 * time.Second
	// maxPreparesPerUser bounds a user's prepares running at once. A
	// prepare over it is answered at once, having done nothing.
	maxPreparesPerUser = 2
)

// mediaCache remembers what probes found, by version (see mediaKey).
type mediaCache struct {
	mu      sync.Mutex
	entries map[string]mediaEntry
	// inflight is the probes running for a key: a play arriving while
	// its prepare still probes waits for that probe.
	inflight map[string]*mediaFlight
	// preparing counts each user's prepares running.
	preparing map[string]int
}

type mediaEntry struct {
	media playback.MediaInfo
	at    time.Time
}

type mediaFlight struct {
	done  chan struct{}
	media playback.MediaInfo
	err   error
}

// mediaKey names a version's media for mediaCache: its source, the item
// and the version ("" for an item with one). The stream's URL can't: a
// source may give a new one each time it is opened.
func mediaKey(sourceID string, ref source.Ref, version string) string {
	return sourceID + "\x00" + ref.String() + "\x00" + version
}

// preparingKey marks a prepare's request context: its probes are kept.
type preparingKey struct{}

func preparing(ctx context.Context) bool {
	v, _ := ctx.Value(preparingKey{}).(bool)
	return v
}

// probe is Prober.Probe for relayed, through the cache under key (none
// when key is ""). A prepare's probe (preparing) is kept; a play takes a
// kept answer younger than mediaCacheTTL once, dropping it, or waits for
// the prepare's probe of the same key still running. A play with nothing
// prepared probes as it always has, so a file changed since is seen at
// the next play.
func (c *mediaCache) probe(ctx context.Context, p *playback.Prober, key string, relayed source.Stream, token string) (playback.MediaInfo, error) {
	if key == "" {
		return p.Probe(ctx, relayed, token)
	}
	keep := preparing(ctx)
	now := time.Now()
	c.mu.Lock()
	if e, ok := c.entries[key]; ok && now.Sub(e.at) < mediaCacheTTL {
		if !keep {
			delete(c.entries, key)
		}
		c.mu.Unlock()
		return e.media, nil
	}
	if f, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		select {
		case <-f.done:
			if f.err == nil {
				if !keep {
					c.mu.Lock()
					delete(c.entries, key)
					c.mu.Unlock()
				}
				return f.media, nil
			}
			// The other probe failed (or its request went away): this
			// one tries for itself.
			return p.Probe(ctx, relayed, token)
		case <-ctx.Done():
			return playback.MediaInfo{}, ctx.Err()
		}
	}
	f := &mediaFlight{done: make(chan struct{})}
	if c.inflight == nil {
		c.inflight = map[string]*mediaFlight{}
	}
	c.inflight[key] = f
	c.mu.Unlock()

	f.media, f.err = p.Probe(ctx, relayed, token)

	c.mu.Lock()
	delete(c.inflight, key)
	if f.err == nil && keep {
		c.putLocked(key, f.media, time.Now())
	}
	c.mu.Unlock()
	close(f.done)
	return f.media, f.err
}

// putLocked keeps media under key, dropping expired entries and then the
// oldest past mediaCacheMax. Under c.mu.
func (c *mediaCache) putLocked(key string, media playback.MediaInfo, now time.Time) {
	if c.entries == nil {
		c.entries = map[string]mediaEntry{}
	}
	c.entries[key] = mediaEntry{media: media, at: now}
	if len(c.entries) <= mediaCacheMax {
		return
	}
	oldest, oldestAt := "", now
	for k, e := range c.entries {
		if now.Sub(e.at) >= mediaCacheTTL {
			delete(c.entries, k)
			continue
		}
		if e.at.Before(oldestAt) {
			oldest, oldestAt = k, e.at
		}
	}
	if len(c.entries) > mediaCacheMax && oldest != "" {
		delete(c.entries, oldest)
	}
}

// startPrepare counts a prepare of userID's, unless they have
// maxPreparesPerUser running.
func (c *mediaCache) startPrepare(userID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.preparing[userID] >= maxPreparesPerUser {
		return false
	}
	if c.preparing == nil {
		c.preparing = map[string]int{}
	}
	c.preparing[userID]++
	return true
}

func (c *mediaCache) endPrepare(userID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.preparing[userID]--; c.preparing[userID] <= 0 {
		delete(c.preparing, userID)
	}
}

// PrepareAnswer is POST /api/v1/playback/prepare's answer: whether the
// play was warmed, and how it would play (direct, remux or transcode)
// when it was. Clients need not read it.
type PrepareAnswer struct {
	Prepared bool   `json:"prepared"`
	Method   string `json:"method,omitempty"`
}

// prepare is POST /api/v1/playback/prepare.
func (s *Service) prepare(w http.ResponseWriter, r *http.Request) {
	if !s.playbackOn(w) {
		return
	}
	lim := s.pb.Limits()
	var req PlayRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if req.Catchup != nil || req.Trailer {
		// A past program or a trailer has nothing worth warming.
		httpapi.JSON(w, http.StatusOK, PrepareAnswer{})
		return
	}
	userID := currentUser(r).ID
	if !s.probes.startPrepare(userID) {
		httpapi.JSON(w, http.StatusOK, PrepareAnswer{})
		return
	}
	defer s.probes.endPrepare(userID)
	req.prepare = true
	s.playReq(w, r.WithContext(context.WithValue(r.Context(), preparingKey{}, true)), req, lim)
}

// abandonedConversion: a conversion of the user's own (not a live
// channel's) that nobody has fetched from or reported on for this long
// is ended when the same user starts another play. Every player reports
// progress every 10 s while it runs, playing or paused, so only a player
// that is gone (a tab closed without its stop arriving, an app killed)
// goes this quiet. Left alone it would keep converting for the session's
// idle timeout, taking the processor the new play's conversion needs.
const abandonedConversion = 30 * time.Second

// endAbandoned ends userID's conversions gone quiet for
// abandonedConversion, and says how many it ended.
func (s *Service) endAbandoned(ctx context.Context, userID string) int {
	now := time.Now()
	var quiet []*ticket
	for _, t := range s.plays.all() {
		if t.userID != userID || t.session == nil || t.live || t.programme != nil {
			continue
		}
		t.mu.Lock()
		if now.Sub(t.lastActive) > abandonedConversion {
			quiet = append(quiet, t)
		}
		t.mu.Unlock()
	}
	for _, t := range quiet {
		s.log.Info("playback: the user started another, ending their abandoned conversion", "ticket", t.id, "user", userID)
		s.endTicket(ctx, t, "the user started another")
	}
	return len(quiet)
}
