package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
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

// CatchupRequest is POST /playback's catchup: the program to play.
type CatchupRequest struct {
	Start time.Time  `json:"start"`
	Stop  *time.Time `json:"stop,omitempty"`
}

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
func (s *Service) catchupProgramme(w http.ResponseWriter, r *http.Request, a *access, ref source.Ref, v visible,
	req CatchupRequest) (prog source.Programme, title string, ok bool) {
	if req.Start.IsZero() || (req.Stop != nil && !req.Stop.After(req.Start)) {
		badRequest(w, "catchup.start is required, and catchup.stop must be after it")
		return prog, "", false
	}
	if _, ok := catchupPlayer(v.src); !ok {
		httpapi.Error(w, http.StatusNotFound, "not_found", "this channel keeps no archive")
		return prog, "", false
	}
	e, err := s.cat.Get(r.Context(), a.catalog, catalogKey(v, ref))
	switch {
	case errors.Is(err, catalog.ErrNotFound):
		notFound(w)
		return prog, "", false
	case err != nil:
		s.internalError(w, r, err)
		return prog, "", false
	}
	days := catchupDays(v, e.Item)
	if days == 0 || e.EPGID == "" {
		httpapi.Error(w, http.StatusNotFound, "not_found", "this channel keeps no archive")
		return prog, "", false
	}
	idx, complete := s.guideFor(r.Context(), v, a.userID)
	if r.Context().Err() != nil {
		return prog, "", false
	}
	prog, found := idx.programmeAt(e.EPGID, req.Start)
	switch {
	case !found && !complete:
		w.Header().Set("Retry-After", "5")
		httpapi.Error(w, http.StatusServiceUnavailable, "guide_unavailable", "the guide is still loading; try again in a moment")
		return prog, "", false
	case !found || (req.Stop != nil && !prog.Stop.Equal(*req.Stop)):
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such program in the guide")
		return prog, "", false
	}
	now := time.Now()
	if prog.Stop.After(now) && prog.Start.Before(now) {
		httpapi.Error(w, http.StatusConflict, "not_ended", "this program is still on; play the channel")
		return prog, "", false
	}
	if !catchupOK(days, prog, now) {
		httpapi.Error(w, http.StatusNotFound, "not_found", "this program isn't in the channel's archive")
		return prog, "", false
	}
	title = e.Title
	if prog.Title != "" {
		title += ": " + prog.Title
	}
	return prog, title, true
}

// archiveFrom is the archive to ask for to play prog from its position
// at: from the minute at falls in, to the program's end, and how far
// past that minute at is.
func archiveFrom(prog source.Programme, at time.Duration) (from time.Time, length, skip time.Duration) {
	wall := prog.Start.Add(at)
	from = wall.Truncate(time.Minute)
	return wall, prog.Stop.Sub(from), wall.Sub(from)
}

// playCatchup answers POST /playback for a past program on a channel.
func (s *Service) playCatchup(w http.ResponseWriter, r *http.Request, a *access, ref source.Ref, v visible,
	profile playback.DeviceProfile, req PlayRequest, lim PlaybackLimits) {
	prog, title, ok := s.catchupProgramme(w, r, a, ref, v, *req.Catchup)
	if !ok {
		return
	}
	cp, _ := catchupPlayer(v.src)
	length := prog.Stop.Sub(prog.Start)
	start := min(time.Duration(req.StartMs)*time.Millisecond, max(length-time.Minute, 0))
	viewer := v.viewer(a.userID)
	open := func(ctx context.Context, at time.Duration) (source.Stream, time.Duration, error) {
		wall, n, skip := archiveFrom(prog, at)
		st, err := cp.OpenCatchup(ctx, viewer, ref.Item, wall, n)
		if err == nil && st.Live {
			err = errors.New("catch-up: the source gave a live stream")
		}
		return st, skip, err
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
	stream, _, err := open(ctx, start)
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
	reopen := func(ctx context.Context, at time.Duration) (time.Duration, error) {
		st, skip, err := open(ctx, at)
		if err != nil {
			return 0, err
		}
		return skip, pb.Relay.retarget(token, st)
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
	t := &ticket{
		id: sess.ID(), userID: a.userID, sessionID: sessionOf(r), ref: ref, src: v, title: title,
		method: decision.Method, reasons: decision.Reasons, duration: length, start: sess.Info().Offset,
		started: time.Now(), session: sess, revoke: revoke, programme: &pj, raw: copied, copied: copied,
	}
	if t.reasons == nil {
		t.reasons = []string{}
	}
	t.ctx, t.cancel = context.WithCancel(context.Background())
	t.lastActive = t.started
	s.endEvicted(r.Context(), res.commit(t, lim.MaxPerUser))
	s.log.Info("playback: catch-up ticket", "ticket", t.id, "user", t.userID, "source", v.id,
		"programme_start", prog.Start.UTC(), "method", t.method, "copied", copied, "reasons", strings.Join(t.reasons, "; "))
	httpapi.JSON(w, http.StatusCreated, s.ticketJSON(t, media, decision))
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
