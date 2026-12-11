package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Catch-up.
//
// A channel whose source keeps an archive of it (source.Catchup, a
// source.CatchupPlayer, and the channel's CatchupDays) lists it as
// "catchup": {"days": N}, and its guide marks each program that has
// ended and started within the last N days "catchup": true. POST
// /api/v1/playback with the channel and "catchup": {"start": ...} (the
// program's start as the guide gives it; "stop" too, optionally) plays
// that program from its start, plus start_ms, as a finite, seekable
// session like a film's: the program must be in the guide, have ended
// and be in the archive. Its timeline is the program's, 0 at its start
// and DurationMs its length.
//
// The source is asked for the archive from the minute the position falls
// in (archives are addressed by the minute), and the session begins
// there: start_offset_ms, and a restarted seek's offset_ms, can be up to
// a minute before the position asked for, and the player seeks the rest
// within the playlist. A seek outside what has been written asks for the archive again
// from the minute sought (playback.StartRequest.Reopen) rather than
// reading the archive through, the relay's token pointed at the new URL.
// The session holds one of the source's connections like a live channel
// (a source.StreamLimiter's limit counts both), is never shared, counts
// toward the viewer's limits like a film, and writes no progress: a
// program has no place in the library to come back to.
//
// With "raw": true, for the Reeltinee engine, a program whose video and audio
// it plays from MPEG-TS (MPEG-2, H.264, HEVC; AAC, AC-3, E-AC-3, DTS,
// within raw_limit) is copied, never encoded: the ticket's session is a
// copy session (playback.StartRequest.Copy) whose raw_url (url too) is an
// EVENT playlist of MPEG-TS segments, time 0 at start_offset_ms, ending
// once the archive is read through, and probe_url answers about it as a
// channel's does. It takes no conversion. A seek beyond what it has
// written is a new ticket at the position; a player that can't play it
// asks for a new ticket without raw. Otherwise "raw" is ignored and the
// program plays as without it.
//
// Start over. The program on now, on a channel whose
// archive reaches its start, is "start_over": true in the guide (and in
// /channels/{ref}/now); clients offer it once it has aired
// startOverMinAired, and before that POST /playback refuses it with 409
// not_aired. POST /playback
// with "catchup": {"start": ..., "start_over": true} plays it from its
// start as a catch-up program whose end hasn't aired yet: the ticket's
// timeline is still the whole program's (duration_ms its length), and it
// adds "start_over": true and aired_ms, how much of it the archive holds
// at the answer (the time since its start, less startOverLag, as archives
// are written a little behind the channel). A player counts aired_ms on
// with its own clock and treats that as the end of the seek bar: a seek or
// a start_ms past it is 409 not_aired ("play the channel"), and reaching
// it is the player's cue to switch to the channel (live). The archive is
// asked for up to now (archiveUntil), so a run ends where the archive did;
// a player that reaches that end short of aired_ms seeks to where it is,
// and the run starts again from that minute with the archive written
// since. Without start_over, a program still on is 409 not_ended as
// before, so older players never get a program that grows.

// CatchupRequest is POST /playback's catchup: the program to play.
type CatchupRequest struct {
	Start time.Time  `json:"start"`
	Stop  *time.Time `json:"stop,omitempty"`
	// StartOver allows the program on now (see Start over above).
	StartOver bool `json:"start_over,omitempty"`
}

// startOverLag is how far behind the channel a program's archive is taken
// to be written: aired_ms is the time since the program's start less this.
const startOverLag = 90 * time.Second

// startOverMinAired is how long a program has to have aired before it is
// offered to start over: a minute's archive past startOverLag.
const startOverMinAired = startOverLag + time.Minute

// notAiredSlack is how far past aired_ms a start or a seek may ask before
// it is 409 not_aired: players count aired_ms on with their own clocks.
const notAiredSlack = 30 * time.Second

// Catchup is a channel's archive.
type Catchup struct {
	Days int `json:"days"`
}

// catchupPlayer is v's CatchupPlayer, if it declares one.
func catchupPlayer(src source.Source) (source.CatchupPlayer, bool) {
	cp, ok := src.(source.CatchupPlayer)
	return cp, ok && source.Has(src, source.Catchup)
}

// catchupDays is how many days of it item's archive v keeps: 0 unless it
// is a channel of a source that can play it back.
func catchupDays(v visible, it source.Item) int {
	if it.Kind != source.KindChannel || it.CatchupDays <= 0 {
		return 0
	}
	if _, ok := catchupPlayer(v.src); !ok {
		return 0
	}
	return it.CatchupDays
}

// catchupOK reports whether p, on a channel whose archive reaches days
// back, can be played from it at now: it has ended and started within
// the archive (catchup.can_play).
func catchupOK(days int, p source.Programme, now time.Time) bool {
	return days > 0 && !p.Placeholder && !p.Stop.After(now) && p.Stop.After(p.Start) &&
		!p.Start.Before(now.AddDate(0, 0, -days)) && p.Start.Before(now)
}

// startOverOn reports whether p, on a channel whose archive reaches days
// back, hasn't ended at now and its start is (or will be) in the archive:
// the guide's start_over. Clients offer Start over while it is on, once it
// has aired startOverMinAired, by their own clock, so a guide fetched
// before it starts needn't be fetched again.
func startOverOn(days int, p source.Programme, now time.Time) bool {
	return days > 0 && !p.Placeholder && p.Stop.After(now) && p.Stop.After(p.Start) &&
		!p.Start.Before(now.AddDate(0, 0, -days))
}

// startOverOK reports whether p can start over at now: startOverOn, and it
// is on and has aired startOverMinAired.
func startOverOK(days int, p source.Programme, now time.Time) bool {
	return startOverOn(days, p, now) && !p.Start.After(now.Add(-startOverMinAired))
}

// airedOf is how much of prog, started over, the archive holds at now:
// 0 to its length.
func airedOf(prog source.Programme, now time.Time) time.Duration {
	return airedOfStart(prog.Start, prog.Stop.Sub(prog.Start), now)
}

// airedOfStart is airedOf for a program that began at start and lasts length.
func airedOfStart(start time.Time, length time.Duration, now time.Time) time.Duration {
	return min(max(now.Sub(start)-startOverLag, 0), length)
}

// programmeAt returns epgID's program starting at start.
func (g guideIndex) programmeAt(epgID string, start time.Time) (source.Programme, bool) {
	for _, p := range g[strings.ToLower(strings.TrimSpace(epgID))] {
		if p.Start.Equal(start) {
			return p, true
		}
		if p.Start.After(start) {
			break
		}
	}
	return source.Programme{}, false
}

// catchupProgramme finds the program req names on the channel ref; on
// failure it has answered.
// startOver reports a program still on, played with start_over.
func (s *Service) catchupProgramme(w http.ResponseWriter, r *http.Request, a *access, ref source.Ref, v visible,
	req CatchupRequest) (prog source.Programme, title string, startOver, ok bool) {
	if req.Start.IsZero() || (req.Stop != nil && !req.Stop.After(req.Start)) {
		badRequest(w, "catchup.start is required, and catchup.stop must be after it")
		return prog, "", false, false
	}
	if _, ok := catchupPlayer(v.src); !ok {
		httpapi.Error(w, http.StatusNotFound, "not_found", "this channel keeps no archive")
		return prog, "", false, false
	}
	e, err := s.cat.Get(r.Context(), a.catalog, catalogKey(v, ref))
	switch {
	case errors.Is(err, catalog.ErrNotFound):
		notFound(w)
		return prog, "", false, false
	case err != nil:
		s.internalError(w, r, err)
		return prog, "", false, false
	}
	days := catchupDays(v, e.Item)
	if days == 0 || e.EPGID == "" {
		httpapi.Error(w, http.StatusNotFound, "not_found", "this channel keeps no archive")
		return prog, "", false, false
	}
	idx, complete := s.guideFor(r.Context(), v, a.userID)
	if r.Context().Err() != nil {
		return prog, "", false, false
	}
	prog, found := idx.programmeAt(e.EPGID, req.Start)
	switch {
	case !found && !complete:
		w.Header().Set("Retry-After", "5")
		httpapi.Error(w, http.StatusServiceUnavailable, "guide_unavailable", "the guide is still loading; try again in a moment")
		return prog, "", false, false
	case !found || (req.Stop != nil && !prog.Stop.Equal(*req.Stop)):
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such program in the guide")
		return prog, "", false, false
	}
	now := time.Now()
	switch {
	case prog.Stop.After(now) && !prog.Start.After(now) && !req.StartOver:
		httpapi.Error(w, http.StatusConflict, "not_ended", "this program is still on; play the channel")
		return prog, "", false, false
	case prog.Stop.After(now) && !prog.Start.After(now):
		if !startOverOK(days, prog, now) {
			// Not in the archive, or only just started: nothing to go back to yet.
			httpapi.Error(w, http.StatusConflict, "not_aired", "this program can't start over yet; play the channel")
			return prog, "", false, false
		}
		startOver = true
	case !catchupOK(days, prog, now):
		httpapi.Error(w, http.StatusNotFound, "not_found", "this program isn't in the channel's archive")
		return prog, "", false, false
	}
	title = e.Title
	if prog.Title != "" {
		title += ": " + prog.Title
	}
	return prog, title, startOver, true
}

// archiveFrom is the archive to ask for to play prog from its position
// at: from the minute at falls in, to the program's end or until if that
// is earlier (a program started over, archiveUntil), and how far past
// that minute at is.
func archiveFrom(prog source.Programme, at time.Duration, until time.Time) (from time.Time, length, skip time.Duration) {
	wall := prog.Start.Add(at)
	from = wall.Truncate(time.Minute)
	end := prog.Stop
	if !until.IsZero() && until.Before(end) {
		end = until
	}
	return wall, max(end.Sub(from), time.Minute), wall.Sub(from)
}

// archiveUntil is where an archive request for a program started over
// ends: now, rounded up to the minute (archives are asked for in whole
// minutes), so the source isn't asked for what hasn't aired.
func archiveUntil(now time.Time) time.Time {
	t := now.Truncate(time.Minute)
	if t.Before(now) {
		t = t.Add(time.Minute)
	}
	return t
}

// startOverAt is where a program that began at progStart, started over
// at start with aired of it in the archive, begins. A start near the edge
// begins a minute short of it, so there is something to play before the
// player switches to the channel; and every start begins at a whole
// minute of the channel's clock: the archive is asked for from the
// minute (archiveFrom), and the session's first run waits until it has
// read past the position, so everything between the two was read before
// the first picture (57 s of it, 7 s of a 23 s open, production
// 2026-12-09).
func startOverAt(progStart time.Time, start, aired time.Duration) time.Duration {
	start = max(min(start, aired-time.Minute), 0)
	return max(progStart.Add(start).Truncate(time.Minute).Sub(progStart), 0)
}

// playCatchup answers POST /playback for a past program on a channel.
func (s *Service) playCatchup(w http.ResponseWriter, r *http.Request, a *access, ref source.Ref, v visible,
	profile playback.DeviceProfile, req PlayRequest, lim PlaybackLimits) {
	prog, title, startOver, ok := s.catchupProgramme(w, r, a, ref, v, *req.Catchup)
	if !ok {
		return
	}
	cp, _ := catchupPlayer(v.src)
	length := prog.Stop.Sub(prog.Start)
	start := min(time.Duration(req.StartMs)*time.Millisecond, max(length-time.Minute, 0))
	if startOver {
		aired := airedOf(prog, time.Now())
		if start > aired+notAiredSlack {
			httpapi.Error(w, http.StatusConflict, "not_aired", "that part of the program hasn't aired yet; play the channel")
			return
		}
		start = startOverAt(prog.Start, start, aired)
	}
	viewer := v.viewer(a.userID)
	// open asks the source for the archive from the minute at falls in,
	// or the minute before that if earlier (see checkArchive). until is
	// where a program started over is asked up to (archiveUntil).
	open := func(ctx context.Context, at time.Duration, until time.Time, earlier bool) (source.Stream, time.Duration, error) {
		wall, n, skip := archiveFrom(prog, at, until)
		if earlier {
			wall, n, skip = wall.Add(-time.Minute), n+time.Minute, skip+time.Minute
		}
		st, err := cp.OpenCatchup(ctx, viewer, ref.Item, wall, n)
		if err == nil && st.Live {
			err = errors.New("catch-up: the source gave a live stream")
		}
		// The probe and FFmpeg read it once from its start (the relay's
		// held read): Dispatcharr answers with Content-Length and
		// Accept-Ranges, and a probe that seeks reopens it 3 to 8 times.
		st.Sequential = true
		return st, skip, err
	}
	untilNow := func() time.Time {
		if startOver {
			return archiveUntil(time.Now())
		}
		return time.Time{}
	}
	// Archive minutes that began with no parameter sets (checkArchive):
	// every open of one asks for the minute before instead.
	var badMu sync.Mutex
	bad := map[time.Time]bool{}
	minuteOf := func(at time.Duration) time.Time { return prog.Start.Add(at).Truncate(time.Minute) }
	isBad := func(at time.Duration) bool {
		badMu.Lock()
		defer badMu.Unlock()
		return bad[minuteOf(at)]
	}

	pb := s.pb
	limit := 0
	if l, ok := v.src.(source.StreamLimiter); ok {
		limit = l.MaxStreams()
	}
	// Probing reads the archive too: it takes one of the source's
	// connections, like a channel starting.
	releaseTuner, ok := s.reserveTuner(v.id, limit)
	if !ok {
		s.startError(w, r, playback.ErrSourceBusy)
		return
	}
	defer releaseTuner()
	if !s.plays.startProbe(a.userID) {
		w.Header().Set("Retry-After", "5")
		httpapi.Error(w, http.StatusTooManyRequests, "busy", "another of your videos is starting; try again in a moment")
		return
	}
	probing := true
	defer func() {
		if probing {
			s.plays.endProbe(a.userID)
		}
	}()
	ctx, cancel := sourceCtx(r)
	firstUntil := untilNow()
	stream, _, err := open(ctx, start, firstUntil, false)
	cancel()
	if err != nil {
		s.sourceError(w, r, v, err)
		return
	}
	relayed, token, revoke, err := pb.Relay.add(v.id, v.net.streams(), stream)
	if err != nil {
		s.log.Warn("playback: stream URL refused", "source", v.id, "err", redactText(err.Error()))
		httpapi.Error(w, http.StatusBadGateway, "source_unavailable", "the source gave no usable stream")
		return
	}
	keep := false
	defer func() {
		if !keep {
			revoke()
		}
	}()
	// checkArchive checks the start of what token reads, the archive for
	// at (relay_hold.go's checkStart: the read is held, so the probe or
	// FFmpeg reads it next from its start, on the same connection). An
	// archive minute that shows no parameter sets is asked for again from
	// the minute before, once: every later open in it does the same.
	checkArchive := func(ctx context.Context, at time.Duration, until time.Time, skip time.Duration) (time.Duration, startCheck, error) {
		ctx, cancel := context.WithTimeout(ctx, archiveCheckFor)
		defer cancel()
		c := pb.Relay.checkStart(ctx, token)
		s.logArchiveOpen(v.id, ref, at, c, false)
		if c.start != startNoParams || isBad(at) {
			return skip, c, nil
		}
		st, skip2, err := open(ctx, at, until, true)
		if err != nil {
			return skip, c, nil // the minute before isn't there: read this one as it is
		}
		badMu.Lock()
		bad[minuteOf(at)] = true
		badMu.Unlock()
		if err := pb.Relay.retarget(token, st); err != nil {
			return 0, c, err
		}
		c = pb.Relay.checkStart(ctx, token)
		s.logArchiveOpen(v.id, ref, at, c, true)
		return skip2, c, nil
	}
	if _, c, _ := checkArchive(r.Context(), start, firstUntil, 0); c.status == http.StatusServiceUnavailable ||
		c.status == http.StatusTooManyRequests {
		// The provider (or Dispatcharr) has no free connection for it.
		s.startError(w, r, playback.ErrSourceBusy)
		return
	}
	media, err := pb.Prober.Probe(r.Context(), relayed, token)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		if errors.Is(err, playback.ErrNoVideo) {
			httpapi.Error(w, http.StatusUnsupportedMediaType, "unplayable", "this program has no video")
			return
		}
		s.log.Warn("playback: probe failed", "source", v.id, "err", redactText(strings.ReplaceAll(err.Error(), token, "[token]")))
		httpapi.Error(w, http.StatusBadGateway, "source_unavailable", "the archive couldn't be read; try again later")
		return
	}
	s.plays.endProbe(a.userID)
	probing = false
	// The session's timeline is the program's, whatever the probe of
	// one archive request made of it; and it is never played directly,
	// which would have no way to seek past what one request holds.
	media.Duration = length
	opts := lim.decideOptions()
	opts.Audio, opts.Subtitle, opts.Cut = req.Audio, req.Subtitle, true
	copied := false
	var decision playback.Decision
	if req.Raw {
		var why string
		if decision, why = catchupCopy(media, req, lim); why == "" {
			copied = true
		} else {
			s.log.Debug("playback: catch-up not copied for the new player", "source", v.id, "item", ref.String(), "why", why)
		}
	}
	if !copied {
		decision, err = playback.Decide(media, false, profile, opts)
	}
	if err != nil {
		if errors.Is(err, playback.ErrUnplayable) || errors.Is(err, playback.ErrNoVideo) {
			httpapi.Error(w, http.StatusUnsupportedMediaType, "unplayable", "this device can't play this program, even converted")
			return
		}
		s.internalError(w, r, err)
		return
	}
	res, err := s.reserveYielding(r.Context(), a.userID, true, lim)
	if err != nil {
		s.startError(w, r, err)
		return
	}
	defer res.release()
	s.plays.at("start")
	var reopened atomic.Bool
	reopen := func(ctx context.Context, at time.Duration) (time.Duration, error) {
		until := untilNow()
		probed := !reopened.Swap(true) && at == start
		if probed {
			// The first run reads what was probed: the same request, even
			// when a minute has turned since (a program started over), so
			// the held read is FFmpeg's and the archive opens once.
			until = firstUntil
		}
		st, skip, err := open(ctx, at, until, isBad(at))
		if err != nil {
			return 0, err
		}
		if err := pb.Relay.retarget(token, st); err != nil || probed {
			return skip, err // what was probed has been checked
		}
		skip, _, err = checkArchive(ctx, at, until, skip)
		return skip, err
	}
	sr := playback.StartRequest{
		UserID: a.userID, ItemKey: ref.String(), Stream: relayed, Media: media, Decision: decision,
		StartAt: start, Redact: []string{token}, Group: v.id, MaxInGroup: limit, Reopen: reopen, Source: v.id,
		Copy: copied,
	}
	sess, err := pb.Manager.Start(r.Context(), sr)
	if errors.Is(err, playback.ErrCapacity) && s.yieldLive(r.Context(), a.userID) {
		sess, err = pb.Manager.Start(r.Context(), sr)
	}
	if err != nil {
		s.startError(w, r, err)
		return
	}
	keep = true
	pj := s.programmeJSON(a, v, prog)
	pj.Catchup = true
	pj.StartOver = startOver
	t := &ticket{
		id: sess.ID(), userID: a.userID, sessionID: sessionOf(r), ref: ref, src: v, title: title,
		method: decision.Method, reasons: decision.Reasons, duration: length, start: sess.Info().Offset,
		started: time.Now(), session: sess, revoke: revoke, programme: &pj, raw: copied, copied: copied,
		startOver: startOver, progStart: prog.Start,
	}
	if t.reasons == nil {
		t.reasons = []string{}
	}
	t.ctx, t.cancel = context.WithCancel(context.Background())
	t.lastActive = t.started
	s.endEvicted(r.Context(), res.commit(t, lim.MaxPerUser))
	s.log.Info("playback: catch-up ticket", "ticket", t.id, "user", t.userID, "source", v.id,
		"programme_start", prog.Start.UTC(), "start_over", startOver, "method", t.method, "copied", copied, "reasons", strings.Join(t.reasons, "; "))
	httpapi.JSON(w, http.StatusCreated, s.ticketJSON(t, media, decision))
}

// archiveCheckFor bounds the wait for an archive's start to show whether
// it can be decoded from there (checkArchive); past it the probe or
// FFmpeg reads it as it is.
const archiveCheckFor = 15 * time.Second

// logArchiveOpen logs how an archive request's open went, from the
// request: answered (the headers), first_byte, decided (whether its
// start can be decoded from known, after read bytes). retry: the open
// of the minute before, for a minute with no parameter sets.
func (s *Service) logArchiveOpen(sourceID string, ref source.Ref, at time.Duration, c startCheck, retry bool) {
	if c.status == 0 && c.start == startPending {
		return // never held: the upstream failed, or the token went
	}
	start := map[int]string{startPending: "unknown", startDecodable: "decodable", startNoParams: "no parameter sets",
		startUnknown: "unknown"}[c.start]
	s.log.Info("playback: catch-up archive opened", "source", sourceID, "item", ref.String(),
		"at_ms", at.Milliseconds(), "status", c.status, "answered", c.answered.Round(time.Millisecond).String(),
		"first_byte", c.firstByte.Round(time.Millisecond).String(), "decided", c.decided.Round(time.Millisecond).String(),
		"read", c.read, "start", start, "minute_before", retry)
}

// catchupCopied is a copy session's reason, for the ticket and the logs.
const catchupCopied = "copied for the Reeltinee engine"

// catchupCopy is how a catch-up program probed as m is copied for the
// Reeltinee engine (req.Raw): its video and chosen audio track (req.Audio,
// else its default) copied into MPEG-TS. why says why it can't be, or is
// "": the engine can't play what it holds from MPEG-TS, or a burned-in
// subtitle it can't show, or the video is past req's raw_limit (low data
// mode's cap and the viewer's quality pick included), or the server's
// height limit holds every play. The video's closed captions, which the
// engine reads from it, are the copy's caption track, as a channel's are.
func catchupCopy(m playback.MediaInfo, req PlayRequest, limits PlaybackLimits) (d playback.Decision, why string) {
	lim := req.rawLimit()
	if why := rawOverLimit(m.Video, lim); why != "" {
		return d, why
	}
	if why := rawOverCap(m, lim); why != "" {
		return d, why
	}
	if o := limits.decideOptions(); o.MaxHeightAll && o.MaxHeight > 0 && m.Video != nil && m.Video.Height > o.MaxHeight {
		return d, fmt.Sprintf("%dp exceeds the server's %dp limit", m.Video.Height, o.MaxHeight)
	}
	audio := m.DefaultAudio()
	if req.Audio != nil {
		if _, ok := m.AudioByIndex(*req.Audio); ok {
			audio = *req.Audio
		}
	}
	out := m
	out.Container = "ts" // what the copy session writes
	if why := playback.NewPlayerUnplayable(out, audio, req.Subtitle, req.newPlayerCaps()); why != "" {
		return d, why
	}
	d = playback.Decision{Method: playback.Remux, Video: playback.VideoPlan{Action: playback.Copy, Codec: m.Video.Codec},
		Audio: playback.AudioPlan{Index: -1}, Reasons: []string{catchupCopied}}
	if a, ok := m.AudioByIndex(audio); ok {
		d.Audio = playback.AudioPlan{Index: audio, Action: playback.Copy, Codec: a.Codec}
	}
	if m.Video.ClosedCaptions {
		d.Subtitles = []playback.SubtitlePlan{{Index: m.Video.Index, Action: playback.Captions, Label: playback.CaptionsLabel,
			Selected: req.Subtitle != nil && *req.Subtitle == m.Video.Index}}
	}
	return d, ""
}
