package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Live TV.
//
// A channel's ticket is an HLS session like a remux or transcode, fed by
// FFmpeg reading the channel through the relay, with a sliding playlist
// (the Manager's LiveWindow) and no server seek. Tuners and IPTV accounts
// allow few connections, so viewers of the same channel on the same
// source (as the same account, for a per-user source) share one session:
// the first viewer's request probes the channel and starts it, and later
// ones join it if their own decision for it is the session's and their
// device plays what it writes (joinable: a session that copies HEVC
// doesn't suit a browser without HEVC, nor a 144p one a viewer with no
// limit, who then get sessions of their own). Each viewer still gets their
// own ticket and signed URLs, and their own limits (see admit.go); the
// session stops when its last viewer's ticket ends, and a
// viewer that fetches and reports nothing for the Manager's idle timeout
// has their ticket ended (sweep) while the others play on. A session
// counts once toward REELTINEE_MAX_SESSIONS and REELTINEE_MAX_TRANSCODES, however
// many share it. A source that knows its stream limit
// (source.StreamLimiter: an HDHomeRun's tuner count) gets no more live
// sessions than that; a new channel beyond it is a 503 busy.

// liveLock serializes starting one channel, so two viewers arriving
// together share one session rather than probing and starting two.
type liveLock struct {
	ch chan struct{}
	n  int // holders and waiters, under plays.mu
}

// lockLive takes key's lock, or gives up when ctx ends.
func (p *plays) lockLive(ctx context.Context, key string) (unlock func(), ok bool) {
	p.mu.Lock()
	l := p.live[key]
	if l == nil {
		l = &liveLock{ch: make(chan struct{}, 1)}
		p.live[key] = l
	}
	l.n++
	p.mu.Unlock()
	done := func() {
		p.mu.Lock()
		if l.n--; l.n == 0 {
			delete(p.live, key)
		}
		p.mu.Unlock()
	}
	select {
	case l.ch <- struct{}{}:
		return func() { <-l.ch; done() }, true
	case <-ctx.Done():
		done()
		return nil, false
	}
}

// at runs the test hook, if any, at stage.
func (p *plays) at(stage string) {
	if p.hook != nil {
		p.hook(stage)
	}
}

// liveFailedFor is how long a channel's failed start is answered again
// to the viewers who arrive after it, rather than probed again.
const liveFailedFor = 10 * time.Second

// channelError is a channel start that failed: the answer, and whether
// it is the channel's (the source couldn't give or read it), to be given
// again to viewers who arrive within liveFailedFor, or this viewer's (it
// doesn't suit their device).
type channelError struct {
	status  int
	code    string
	msg     string
	retry   string // Retry-After, if any
	channel bool
}

func (e *channelError) Error() string { return e.msg }

// liveFailure is a channel's failed start, kept for liveFailedFor.
type liveFailure struct {
	err *channelError
	at  time.Time
}

// failedLive returns key's start that failed less than liveFailedFor ago.
func (p *plays) failedLive(key string) *channelError {
	p.mu.Lock()
	defer p.mu.Unlock()
	f, ok := p.liveFailed[key]
	if !ok || time.Since(f.at) >= liveFailedFor {
		return nil
	}
	return f.err
}

// failLive keeps key's failed start, and forgets those too old to reuse.
func (p *plays) failLive(key string, err *channelError) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	for k, f := range p.liveFailed {
		if now.Sub(f.at) >= liveFailedFor {
			delete(p.liveFailed, k)
		}
	}
	p.liveFailed[key] = liveFailure{err: err, at: now}
}

// liveProbedFor is how long a channel's probe answers for the next start
// of it: a channel's codecs and picture rarely change, and probing reads
// the channel for seconds before the session can open it.
const liveProbedFor = 30 * time.Minute

type liveProbe struct {
	media playback.MediaInfo
	at    time.Time
}

// probedLive returns what key's last probe found, if recent enough.
func (p *plays) probedLive(key string) (playback.MediaInfo, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f, ok := p.liveProbed[key]
	if !ok || time.Since(f.at) >= liveProbedFor {
		return playback.MediaInfo{}, false
	}
	// Each start gets its own: a session may keep and change what it is given.
	m := f.media
	if m.Video != nil {
		v := *m.Video
		m.Video = &v
	}
	m.Audio, m.Subtitles = slices.Clone(m.Audio), slices.Clone(m.Subtitles)
	return m, true
}

// keepProbe keeps what key's probe found, and forgets those too old to reuse.
func (p *plays) keepProbe(key string, media playback.MediaInfo) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	for k, f := range p.liveProbed {
		if now.Sub(f.at) >= liveProbedFor {
			delete(p.liveProbed, k)
		}
	}
	p.liveProbed[key] = liveProbe{media: media, at: now}
}

// forgetProbe drops key's probe: a start with it failed, and the channel may have changed.
func (p *plays) forgetProbe(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.liveProbed, key)
}

// forgetProbeItem drops every cached probe of ref's channel. A live
// probe's key (liveKey) adds the source build and account to the ref,
// which the session's item key doesn't carry.
func (p *plays) forgetProbeItem(ref source.Ref) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key := range p.liveProbed {
		parts := strings.SplitN(key, "\x00", 4)
		if len(parts) == 4 && parts[0] == ref.Source && parts[3] == ref.Item {
			delete(p.liveProbed, key)
		}
	}
}

// forgetLiveProbeByItem is the playback Manager's OnLiveAudioChanged hook:
// it drops the channel's cached probe (keyed by liveKey) from the
// session's item key (a source.Ref).
func (s *Service) forgetLiveProbeByItem(itemKey string) {
	ref, err := source.ParseRef(itemKey)
	if err != nil {
		s.plays.forgetProbe(itemKey)
		return
	}
	s.plays.forgetProbeItem(ref)
}

// liveKey names what a live session plays: the source as loaded (a
// reloaded source's sessions are never joined), the viewer's account on
// it, the channel. Viewers with the same key may share one.
func liveKey(v visible, ref source.Ref) string {
	return v.id + "\x00" + strconv.FormatUint(v.gen, 10) + "\x00" + v.account + "\x00" + ref.Item
}

// joinable reports whether a viewer with profile and opts may join a live
// session of m and d, the channel's or one of its rungs: their device
// plays it, at the size their own decision would write (on the ladder),
// with their audio track and burned-in subtitle, if any, and within their
// bitrate limit (playback.Shares). Closed captions don't count: they are
// in every session's video, for each player to show or not. With below,
// a shorter picture than theirs will do (playback.SharesBelow): no
// conversion is free for a rung of their own.
// With noPass, a passed-through stream isn't joined either: a new
// player's viewer (raw) needs a raw ingest, which it has none of, and with
// the server's passthrough setting off a viewer gets FFmpeg's session even
// while one started before the setting changed is still running.
func joinable(profile playback.DeviceProfile, opts playback.DecideOptions, below, noPass bool) func(playback.MediaInfo, playback.Decision) bool {
	shares := playback.Shares
	if below {
		shares = playback.SharesBelow
	}
	return func(m playback.MediaInfo, d playback.Decision) bool {
		if noPass && d.Pass {
			return false
		}
		mine, err := playback.Decide(m, false, profile, opts)
		return err == nil && shares(m, d, playback.LiveRung(m, mine), profile, opts)
	}
}

// passable says whether a channel probed as m, which a viewer with profile
// and opts would play with decision d, is passed through (playback's
// pass.go) rather than read by FFmpeg: the source sends HLS, d copies
// everything, the viewer asked for no track of their own (the player
// chooses among the stream's), nothing holds their picture's height or
// bitrate (a master's variants aren't each checked), and they aren't the
// new player (which reads a raw ingest a passed-through stream has none
// of), and their audio isn't AAC the ingest converts to AAC-LC
// (playback.LiveIngestMedia). Closed captions are in the video, for the player to show. The
// server's passthrough setting (REELTINEE_PASSTHROUGH) is checked by the
// caller: off, nothing is passed through.
func passable(stream source.Stream, m playback.MediaInfo, d playback.Decision, profile playback.DeviceProfile,
	opts playback.DecideOptions, raw bool) bool {
	return !raw && !m.IngestConverts() && (stream.Container == "hls" || m.Container == "hls") && d.Method == playback.Remux &&
		(opts.Audio == nil || *opts.Audio == m.DefaultAudio()) && profile.MaxHeight == 0 && profile.MaxBitrate == 0 &&
		!(opts.MaxHeightAll && opts.MaxHeight > 0)
}

// playLive answers POST /playback for a channel: it joins the channel's
// running session if the viewer's device and request suit it, or probes
// the channel and starts one. The channel's lock is held only while
// finding or starting its session: viewers arriving meanwhile wait, then
// join it, or are given its failure.
func (s *Service) playLive(w http.ResponseWriter, r *http.Request, a *access, ref source.Ref, v visible,
	stream *source.Stream, profile playback.DeviceProfile, req PlayRequest, lim PlaybackLimits) {
	began := time.Now()
	key := liveKey(v, ref)
	opts := lim.decideOptions()
	opts.Audio, opts.Subtitle, opts.Live, opts.Convert = req.Audio, req.Subtitle, true, req.Convert
	asked := ref // the channel asked for, even when a backup plays
	var sess *playback.Session
	var res *reservation
	var joined bool
	var err error
	if stream == nil {
		// The source gave no stream at all: straight to the backups.
		err = &channelError{status: http.StatusBadGateway, code: "source_unavailable",
			msg: "the source gave no usable stream", channel: true}
	} else {
		unlock, ok := s.plays.lockLive(r.Context(), key)
		if !ok {
			return
		}
		sess, res, joined, err = s.claimLive(r, a, ref, v, key, *stream, profile, opts, req.Raw, req.liveRaw(), lim)
		unlock()
	}
	if err != nil && failsOver(err) && r.Context().Err() == nil {
		// Fall over to the channel's backups, in order.
		for _, b := range s.liveBackups(r.Context(), a, ref) {
			player, ok := b.v.src.(source.Player)
			if !ok {
				continue
			}
			ctx, cancel := sourceCtx(r)
			bs, oerr := player.Open(ctx, b.v.viewer(a.userID), b.ref.Item)
			cancel()
			if oerr != nil || !bs.Live {
				continue
			}
			bkey := liveKey(b.v, b.ref)
			unlock, ok := s.plays.lockLive(r.Context(), bkey)
			if !ok {
				return
			}
			s2, r2, j2, e2 := s.claimLive(r, a, b.ref, b.v, bkey, bs, profile, opts, req.Raw, req.liveRaw(), lim)
			unlock()
			if e2 == nil {
				s.log.Info("playback: live failover", "source", v.id, "backup_source", b.v.id, "why", redactText(err.Error()))
				sess, res, joined, err = s2, r2, j2, nil
				ref, v = b.ref, b.v
				break
			}
			if r.Context().Err() != nil {
				break
			}
		}
	}
	if err != nil {
		var ce *channelError
		switch {
		case r.Context().Err() != nil:
		case errors.As(err, &ce):
			if ce.retry != "" {
				w.Header().Set("Retry-After", ce.retry)
			}
			httpapi.Error(w, ce.status, ce.code, ce.msg)
		default:
			s.startError(w, r, err)
		}
		return
	}
	media, decision := sess.Media(), sess.Decision()
	// The tracks as this viewer chose them: a session joined carries their
	// audio track and burned-in subtitle, but its decision marks its first
	// viewer's choice (a caption track shown, say).
	if mine, err := playback.Decide(media, false, profile, opts); err == nil &&
		mine.Video.Burn == decision.Video.Burn && mine.Video.BurnIndex == decision.Video.BurnIndex {
		decision.Subtitles = mine.Subtitles
	}
	t := &ticket{
		id: id.New(), userID: a.userID, profileID: a.profileID, sessionID: sessionOf(r), ref: ref, src: v, title: s.titleOf(r.Context(), a, v, ref),
		method: decision.Method, reasons: decision.Reasons, started: time.Now(), session: sess, live: true,
	}
	// The raw ingest, for a player that decodes the channel in the
	// browser: the session writes it from now on, for whoever asks. If it
	// can't, the ticket plays as any other.
	// A channel the engine can't play (playback.NewPlayerUnplayable, read
	// as MPEG-TS: HE-AAC audio, say) gets no raw ingest, so the page plays
	// it in the browser's player at once instead of waiting for the engine
	// to fail; a session started raw-only gets its encoder now.
	if req.Raw {
		if why := liveRawUnplayable(media, req.Audio, req.liveRaw()); why != "" {
			s.log.Info("playback: live not raw", "session", sess.ID(), "why", why)
			go sess.EnableHLS(context.Background()) //nolint:errcheck // the playlist's request reports a failure
		} else if err := sess.EnableRaw(); err != nil {
			s.log.Warn("playback: raw ingest unavailable", "session", sess.ID(), "err", redactText(err.Error()))
		} else {
			t.raw = true
		}
	}
	if t.reasons == nil {
		t.reasons = []string{}
	}
	t.ctx, t.cancel = context.WithCancel(context.Background())
	t.lastActive = t.started
	// Only now that the channel plays do the viewer's oldest tickets
	// beyond their limit end (replaying the same channel joins its
	// session first, so it isn't restarted).
	s.endEvicted(r.Context(), res.commit(t, lim.MaxPerUser))
	// Python's live view counts, which order a person's usual channels.
	if err := s.watch.RecordLiveView(r.Context(), a.profileID, asked); err != nil {
		s.log.Warn("playback: recording a live view failed", "err", redactText(err.Error()))
	}
	// took is the channel's start as this viewer waited for it: joining,
	// or probing and starting the session.
	s.log.Info("playback: live ticket", append([]any{"ticket", t.id, "user", t.userID, "source", v.id, "session", sess.ID(),
		"joined", joined, "method", t.method, "raw", req.Raw, "reasons", strings.Join(t.reasons, "; "),
		"took", time.Since(began).Round(time.Millisecond).String()}, s.countPlay(req, true)...)...)
	s.warmLive(a, asked, req.NextChannels)
	httpapi.JSON(w, http.StatusCreated, s.ticketJSON(t, media, decision))
}

// claimLive, under key's lock, joins a session of the channel that serves
// the viewer, adds a rung to the channel's session for them, or starts
// the channel's session, and admits the viewer's play (to be committed):
// the channel is read once whoever watches it, each rung converted once
// (playback's ladder.go). A session started for the new player (raw)
// runs no encoder until someone asks for its HLS.
func (s *Service) claimLive(r *http.Request, a *access, ref source.Ref, v visible, key string, stream source.Stream,
	profile playback.DeviceProfile, opts playback.DecideOptions, raw bool, ro liveRawOpts, lim PlaybackLimits,
) (sess *playback.Session, res *reservation, joined bool, err error) {
	if sess, res, err = s.joinLive(a, key, profile, opts, false, raw, lim); sess != nil || err != nil {
		return sess, res, err == nil, err
	}
	if ce := s.plays.failedLive(key); ce != nil {
		return nil, nil, false, ce
	}
	if sess, res, ok, err := s.addRung(r, a, key, profile, opts, raw, lim); ok {
		return sess, res, false, err
	}
	if res, err = s.reserveYielding(r.Context(), a.userID, true, lim); err != nil {
		return nil, nil, false, err
	}
	sess, err = s.startLive(r, a, ref, v, key, stream, profile, opts, raw, ro, lim.Passthrough)
	if err != nil {
		res.release()
		if ce := (*channelError)(nil); errors.As(err, &ce) && ce.channel && r.Context().Err() == nil {
			s.plays.failLive(key, ce)
		}
		return nil, nil, false, err
	}
	return sess, res, false, nil
}

// joinLive joins a session of the channel with key that serves the viewer
// (joinable, with below), and admits their play; nil if none does.
func (s *Service) joinLive(a *access, key string, profile playback.DeviceProfile, opts playback.DecideOptions, below, raw bool,
	lim PlaybackLimits) (*playback.Session, *reservation, error) {
	sess, ok := s.pb.Manager.JoinLive(key, joinable(profile, opts, below, raw || !lim.Passthrough))
	if !ok {
		return nil, nil, nil
	}
	res, err := s.reserve(a.userID, false, lim)
	if err != nil {
		sess.Release()
		return nil, nil, err
	}
	return sess, res, nil
}

// addRung adds a rung for the viewer to the channel's running session
// (playback.Manager.AddRung), and admits their play. ok is false when the
// channel has no session: start one. With no conversion free for the
// rung, the viewer watches a session of the channel with a shorter
// picture than theirs if one serves them, or else gets ErrCapacity once
// their own quiet live plays have given way and there is still none.
func (s *Service) addRung(r *http.Request, a *access, key string, profile playback.DeviceProfile, opts playback.DecideOptions,
	raw bool, lim PlaybackLimits) (sess *playback.Session, res *reservation, ok bool, err error) {
	decide := func(m playback.MediaInfo) (playback.Decision, error) {
		m.Duration = 0
		return playback.Decide(m, false, profile, opts)
	}
	if res, err = s.reserveYielding(r.Context(), a.userID, true, lim); err != nil {
		return nil, nil, true, err
	}
	sess, ok, err = s.pb.Manager.AddRung(r.Context(), key, a.userID, decide, raw)
	if !ok {
		res.release()
		return nil, nil, false, nil
	}
	if errors.Is(err, playback.ErrCapacity) {
		res.release()
		if sess, res, err := s.joinLive(a, key, profile, opts, true, raw, lim); sess != nil || err != nil {
			return sess, res, true, err
		}
		if !s.yieldLive(r.Context(), a.userID) {
			return nil, nil, true, playback.ErrCapacity
		}
		if res, err = s.reserve(a.userID, true, lim); err != nil {
			return nil, nil, true, err
		}
		sess, ok, err = s.pb.Manager.AddRung(r.Context(), key, a.userID, decide, raw)
		if !ok {
			// Its last viewer was the play that gave way.
			res.release()
			return nil, nil, false, nil
		}
	}
	if err != nil {
		res.release()
		switch {
		case errors.Is(err, playback.ErrUnplayable):
			return nil, nil, true, &channelError{status: http.StatusUnsupportedMediaType, code: "unplayable",
				msg: "this device can't play this channel, even converted"}
		case r.Context().Err() != nil, errors.Is(err, playback.ErrCapacity), errors.Is(err, playback.ErrBusy),
			errors.Is(err, playback.ErrClosed):
			return nil, nil, true, err
		case errors.Is(err, playback.ErrNotFound):
			// The channel stopped meanwhile: start it again.
			return nil, nil, false, nil
		}
		s.log.Warn("playback: rung start failed", "user", a.userID, "err", redactText(err.Error()))
		return nil, nil, true, &channelError{status: http.StatusBadGateway, code: "playback_failed",
			msg: "the channel couldn't be started; try again later"}
	}
	return sess, res, true, nil
}

// startLive probes a channel through the relay and starts its session.
// The relay token lives as long as the session, which may outlive this
// viewer's ticket. pass is the server's passthrough setting: off, the
// channel is read by FFmpeg even where passable.
func (s *Service) startLive(r *http.Request, a *access, ref source.Ref, v visible, key string,
	stream source.Stream, profile playback.DeviceProfile, opts playback.DecideOptions, raw bool, ro liveRawOpts,
	pass bool) (*playback.Session, error) {
	pb := s.pb
	limit := 0
	if l, ok := v.src.(source.StreamLimiter); ok {
		limit = l.MaxStreams()
	}
	// Probing reads the channel too: don't take a tuner that isn't free,
	// counting the other channels starting on it.
	releaseTuner, ok := s.reserveTuner(v.id, limit)
	if !ok {
		return nil, playback.ErrSourceBusy
	}
	defer releaseTuner()
	media, probed := s.plays.probedLive(key)
	if !probed && !s.plays.startProbe(a.userID) {
		return nil, &channelError{status: http.StatusTooManyRequests, code: "busy", retry: "5",
			msg: "another of your videos is starting; try again in a moment"}
	}
	s.plays.at("probe")
	relayed, token, revoke, err := pb.Relay.add(v.id, v.net.streams(), stream)
	if err != nil {
		if !probed {
			s.plays.endProbe(a.userID)
		}
		s.log.Warn("playback: stream URL refused", "source", v.id, "err", redactText(err.Error()))
		return nil, &channelError{status: http.StatusBadGateway, code: "source_unavailable",
			msg: "the source gave no usable stream", channel: true}
	}
	// An upstream that refuses the channel as busy ends the wait for the
	// probe or the first run at once: FFmpeg would keep asking again. A
	// failed start's session revokes the token as it stops, so the
	// refusal is kept here.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	var refused atomic.Bool
	stopBusy := pb.Relay.whenBusy(token, func() {
		refused.Store(true)
		cancel()
	})
	defer stopBusy()
	if !probed {
		pb.Relay.share(token) // the ingest carries on with the probe's read
		media, err = pb.Prober.Probe(ctx, relayed, token)
		s.plays.endProbe(a.userID)
		if err != nil {
			busy := refused.Load()
			revoke()
			switch {
			case r.Context().Err() != nil:
				return nil, err
			case busy:
				return nil, channelBusy()
			case errors.Is(err, playback.ErrNoVideo):
				return nil, &channelError{status: http.StatusUnsupportedMediaType, code: "unplayable",
					msg: "this channel has no video", channel: true}
			default:
				s.log.Warn("playback: probe failed", "source", v.id, "err", redactText(strings.ReplaceAll(err.Error(), token, "[token]")))
				return nil, &channelError{status: http.StatusBadGateway, code: "source_unavailable",
					msg: "the channel couldn't be read; try again later", channel: true}
			}
		}
		s.plays.keepProbe(key, media)
	}
	media.Duration = 0
	// What the ingest writes: AAC that isn't LC becomes AAC-LC, so the
	// decision, the raw ingest and the ticket describe that.
	media = playback.LiveIngestMedia(media)
	decision, err := playback.Decide(media, false, profile, opts)
	decision = playback.LiveRung(media, decision)
	if err != nil {
		revoke()
		if errors.Is(err, playback.ErrUnplayable) || errors.Is(err, playback.ErrNoVideo) {
			return nil, &channelError{status: http.StatusUnsupportedMediaType, code: "unplayable",
				msg: "this device can't play this channel, even converted"}
		}
		return nil, err
	}
	sr := playback.StartRequest{
		UserID: a.userID, ItemKey: ref.String(), Stream: relayed, Media: media, Decision: decision,
		Redact: []string{token}, Source: v.id,
	}
	// A channel the engine can't play gets no raw ingest (playLive): it
	// starts as for the browser's player, with its encoder.
	if raw && liveRawUnplayable(media, opts.Audio, ro) != "" {
		raw = false
	}
	lo := playback.LiveOptions{Key: key, Group: v.id, MaxInGroup: limit, OnStop: revoke, RawOnly: raw}
	if pass && passable(stream, media, decision, profile, opts, raw) {
		// The stream relayed as it is, no FFmpeg; if it can't be, it is
		// read by FFmpeg as any other, through the same relay token: a
		// pass session that failed to start mustn't revoke it.
		var mu sync.Mutex
		started, stopped := false, false
		plo := lo
		plo.OnStop = func() {
			mu.Lock()
			stopped = true
			ok := started
			mu.Unlock()
			if ok {
				revoke()
			}
		}
		sess, err := pb.Manager.StartPass(r.Context(), sr, plo)
		switch {
		case err == nil:
			mu.Lock()
			started = true
			gone := stopped
			mu.Unlock()
			if gone {
				revoke()
			}
			return sess, nil
		case r.Context().Err() != nil, errors.Is(err, playback.ErrBusy), errors.Is(err, playback.ErrSourceBusy),
			errors.Is(err, playback.ErrClosed):
			revoke()
			s.plays.forgetProbe(key)
			return nil, err
		}
		s.log.Warn("playback: passing the channel through failed, converting it", "source", v.id,
			"err", redactText(strings.ReplaceAll(err.Error(), token, "[token]")))
	}
	sess, err := pb.Manager.StartLive(ctx, sr, lo)
	if errors.Is(err, playback.ErrCapacity) && s.yieldLive(r.Context(), a.userID) {
		sess, err = pb.Manager.StartLive(ctx, sr, lo)
	}
	if err != nil {
		busy := refused.Load()
		revoke()
		s.plays.forgetProbe(key)
		switch {
		case r.Context().Err() != nil:
			return nil, err
		case busy:
			return nil, channelBusy()
		case errors.Is(err, playback.ErrCapacity), errors.Is(err, playback.ErrBusy),
			errors.Is(err, playback.ErrSourceBusy), errors.Is(err, playback.ErrClosed):
			return nil, err
		}
		s.log.Warn("playback: live start failed", "source", v.id, "err", redactText(err.Error()))
		return nil, &channelError{status: http.StatusBadGateway, code: "playback_failed",
			msg: "the channel couldn't be started; try again later", channel: true}
	}
	return sess, nil
}

// channelBusy is a channel's start refused by its source because every
// connection it may open for the channel is in use (Relay's upstreamBusy).
// It counts as the channel's failure, so its backups are tried.
func channelBusy() *channelError {
	return &channelError{status: http.StatusServiceUnavailable, code: "channel_busy", retry: "5",
		msg: "all connections for this channel are in use; try again in a moment", channel: true}
}

// liveRawOpts is what a channel's play asks of the Reeltinee engine: what
// the browser's page says it decodes, and the viewer's quality pick (0
// for Auto).
type liveRawOpts struct {
	caps      playback.NewPlayerCaps
	maxHeight int
}

// liveRaw is req's liveRawOpts.
//
// The Apple apps never send raw_audio, but their engine plays a channel's
// HE-AAC from the raw ingest (NewPlayerCaps.HEAACNoMain). Without this, an
// HE-AAC channel got the converted ticket, fMP4 HLS, which the tvOS app
// 1.0.1 up to build 261211.2147 refused at once.
func (req PlayRequest) liveRaw() liveRawOpts {
	caps := req.newPlayerCaps()
	if appleClient(req.Client) {
		caps.HEAACNoMain = true
	}
	return liveRawOpts{caps: caps, maxHeight: req.MaxHeight}
}

// appleClient says whether client names one of the Apple apps.
func appleClient(client string) bool {
	return client == "tvos" || client == "ios"
}

// liveRawUnplayable says why the Reeltinee engine can't play a channel
// probed as m from its raw ingest (MPEG-TS) with audio track audio (nil:
// the default), in a browser whose page says it decodes o.caps, or "". A
// picture taller than the viewer's quality pick isn't played raw: the
// raw ingest is the channel as it is, so it is converted down to the pick
// instead.
func liveRawUnplayable(m playback.MediaInfo, audio *int, o liveRawOpts) string {
	if why := rawOverCap(m, &RawLimit{MaxHeight: o.maxHeight}); why != "" {
		return why
	}
	track := m.DefaultAudio()
	if audio != nil {
		if _, ok := m.AudioByIndex(*audio); ok {
			track = *audio
		}
	}
	out := m
	out.Container = "ts"
	return playback.NewPlayerUnplayable(out, track, nil, o.caps)
}
