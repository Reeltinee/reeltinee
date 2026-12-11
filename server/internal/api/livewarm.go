package api

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

// The next channel, kept warm.
//
// Starting a channel nobody watches is mostly its probe (live.go's
// startLive); a channel probed in the last liveProbedFor starts without
// one. So a player that plays a channel names the channels a channel
// change goes to, the ones before and after it in its lineup
// (PlayRequest.NextChannels), and the server probes those ahead of the
// change, one at a time, and keeps what it found as a start's probe would.
//
// A probe reads the channel, which takes a tuner or one of the provider
// account's connections for a second or two (and a proxy such as
// Dispatcharr may hold the provider's connection a while after). So a
// channel is warmed only with a connection to spare: on a source that
// knows its stream limit, when two are free (the probe takes one and
// leaves one for a viewer), and on a source that doesn't, only with
// REELTINEE_LIVE_WARM=on. One warm runs at a time on the whole server, a
// channel already running or probed isn't warmed, and a viewer's own start
// of the same channel waits for its warm probe (lockLive) and then starts
// from what it found.

// maxNextChannels bounds PlayRequest.NextChannels.
const maxNextChannels = 2

// liveWarmFor bounds one channel's warm, its probe included.
const liveWarmFor = 15 * time.Second

// liveWarmBusy is set while a warm runs.
var liveWarmBusy atomic.Bool

// warmLive warms the channels in next for a viewer who now plays asked,
// in the background, if the server's LiveWarm setting allows and no warm
// is running.
func (s *Service) warmLive(a *access, asked source.Ref, next []string) {
	mode := s.pb.LiveWarm
	if mode == "off" || len(next) == 0 || !liveWarmBusy.CompareAndSwap(false, true) {
		return
	}
	next = next[:min(len(next), maxNextChannels)]
	go func() {
		defer liveWarmBusy.Store(false)
		for _, raw := range next {
			if raw != asked.String() {
				s.warmChannel(a, raw, mode == "on")
			}
		}
	}()
}

// warmChannel probes the channel raw names for the viewer, unless it is
// running, probed lately, failed lately, or would take a connection there
// is none to spare of (anySource: a source that doesn't know its limit
// may be warmed).
func (s *Service) warmChannel(a *access, raw string, anySource bool) {
	ctx, cancel := context.WithTimeout(context.Background(), liveWarmFor)
	defer cancel()
	ref, err := source.ParseRef(raw)
	if err != nil || len(ref.Item) > 1024 {
		return
	}
	v, ok := a.sources[ref.Source]
	if !ok || !source.Has(v.src, source.Live) || s.channelHidden(v, ref.Item) || !s.kidsAllows(ctx, a, v, ref) {
		return
	}
	player, ok := v.src.(source.Player)
	if !ok {
		return
	}
	limit := 0
	if l, ok := v.src.(source.StreamLimiter); ok {
		limit = l.MaxStreams()
	}
	if limit == 1 || (limit <= 0 && !anySource) {
		return
	}
	key := liveKey(v, ref)
	if s.liveWarm(key) {
		return
	}
	unlock, ok := s.plays.lockLive(ctx, key)
	if !ok {
		return
	}
	defer unlock()
	if s.liveWarm(key) { // a viewer's start probed it meanwhile
		return
	}
	if limit > 0 {
		// One fewer than the limit: whatever the warm takes, one stays free.
		release, ok := s.reserveTuner(v.id, limit-1)
		if !ok {
			return
		}
		defer release()
	}
	stream, err := player.Open(ctx, v.viewer(a.userID), ref.Item)
	if err != nil || !stream.Live {
		return
	}
	relayed, token, revoke, err := s.pb.Relay.add(v.id, v.net.streams(), stream)
	if err != nil {
		return
	}
	defer revoke()
	began := time.Now()
	media, err := s.pb.Prober.Probe(ctx, relayed, token)
	if err != nil {
		s.log.Info("playback: warming a channel failed", "source", v.id, "err", redactText(err.Error()))
		return
	}
	s.plays.keepProbe(key, media)
	s.log.Info("playback: channel warmed", "user", a.userID, "source", v.id,
		"took", time.Since(began).Round(time.Millisecond).String())
}

// liveWarm reports whether the channel with key needs no warming: it
// runs (a change to it joins), was probed lately, or failed lately.
func (s *Service) liveWarm(key string) bool {
	if _, ok := s.plays.probedLive(key); ok || s.plays.failedLive(key) != nil {
		return true
	}
	running := false
	s.pb.Manager.JoinLive(key, func(playback.MediaInfo, playback.Decision) bool {
		running = true
		return false // only looking
	})
	return running
}
