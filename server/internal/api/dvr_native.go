package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/recorder"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Reeltinee's own recorder (internal/recorder).
//
// With REELTINEE_DVR_STORAGE set (s3 or filesystem), every IPTV source
// (Xtream, M3U, HDHomeRun) records with Reeltinee's recorder: it reads the
// channel as a viewer does, through the source's stream and the relay,
// and writes HLS segments to the storage as they finish. A source that
// also has a Dispatcharr recorder (dvr_api_key) keeps it for the
// recordings Dispatcharr already holds: they sync, play and expire as
// before, while new recordings go to Reeltinee's recorder (mixedRecorder
// routes by ID). Its series rules move: Reeltinee removes each from
// Dispatcharr once (recording_series.moved_at) and schedules the airings
// itself from the guide (scheduleNativeSeries).
//
// A native recording plays straight from its storage where the device
// plays it as it is: the ticket's playlist (served here) names presigned
// bucket URLs, so the media skips the server's uplink, or, for a
// directory, signed URLs of this server. It plays while it records, as an
// EVENT playlist that grows. A device that needs a conversion is served
// the usual way, once the recording has finished.

// nativeKinds are the source kinds Reeltinee's recorder records: those whose
// channels are one shared stream, read as any viewer reads them.
var nativeKinds = map[string]bool{"xtream": true, "m3u": true, "hdhr": true}

// seriesLookahead is how far ahead a series rule's airings are scheduled.
const seriesLookahead = 24 * time.Hour

// nativeFor is l's view of Reeltinee's recorder; nil when it doesn't record
// with it.
func (s *Service) nativeFor(l *loaded) *recorder.Source {
	if s.native == nil || l == nil || !nativeKinds[l.kind] || !source.Has(l.src, source.Live) {
		return nil
	}
	if _, ok := l.src.(source.Player); !ok {
		return nil
	}
	return s.native.For(l.id)
}

// recorderOf is l's recorder, nil if it can't record.
func (s *Service) recorderOf(l *loaded) source.Recorder {
	if l == nil {
		return nil
	}
	var legacy source.Recorder
	if source.Has(l.src, source.Record) {
		legacy, _ = l.src.(source.Recorder)
	}
	n := s.nativeFor(l)
	if n == nil {
		return legacy
	}
	return &mixedRecorder{native: n, legacy: legacy}
}

// mixedRecorder records with Reeltinee's recorder and keeps a source's
// Dispatcharr recorder, if any, for what it already holds.
type mixedRecorder struct {
	native *recorder.Source
	legacy source.Recorder
}

func (m *mixedRecorder) Schedule(ctx context.Context, r source.RecordRequest) (source.Recording, error) {
	return m.native.Schedule(ctx, r)
}

func (m *mixedRecorder) Recordings(ctx context.Context) ([]source.Recording, error) {
	list, err := m.native.Recordings(ctx)
	if err != nil || m.legacy == nil {
		return list, err
	}
	more, err := m.legacy.Recordings(ctx)
	if err != nil {
		// Reeltinee's own recordings still sync; Dispatcharr's are kept as
		// they are until it answers (see syncRecorder).
		return list, &legacyDown{err}
	}
	return append(list, more...), nil
}

// legacyDown is a mixedRecorder's list without Dispatcharr's recordings,
// which it couldn't list: the sync updates the native ones and forgets
// none of the others.
type legacyDown struct{ err error }

func (e *legacyDown) Error() string { return "Dispatcharr's recordings: " + e.err.Error() }
func (e *legacyDown) Unwrap() error { return e.err }

func (m *mixedRecorder) DeleteRecording(ctx context.Context, id string) error {
	if recorder.IsNative(id) {
		return m.native.DeleteRecording(ctx, id)
	}
	if m.legacy == nil {
		return source.ErrNotFound
	}
	return m.legacy.DeleteRecording(ctx, id)
}

func (m *mixedRecorder) StopRecording(ctx context.Context, id string) error {
	if recorder.IsNative(id) {
		return m.native.StopRecording(ctx, id)
	}
	if st, ok := m.legacy.(source.RecordingStopper); ok {
		return st.StopRecording(ctx, id)
	}
	return errNoStop
}

func (m *mixedRecorder) OpenRecording(ctx context.Context, id string) (source.Stream, error) {
	if recorder.IsNative(id) {
		return m.native.OpenRecording(ctx, id)
	}
	if m.legacy == nil {
		return source.Stream{}, source.ErrNotFound
	}
	return m.legacy.OpenRecording(ctx, id)
}

// AddSeries keeps nothing: the rule is Reeltinee's row, and the sync
// schedules its airings (scheduleNativeSeries).
func (m *mixedRecorder) AddSeries(context.Context, source.SeriesRule) error { return nil }

// RemoveSeries removes a rule Dispatcharr may still hold from before.
func (m *mixedRecorder) RemoveSeries(ctx context.Context, r source.SeriesRule) error {
	if sr, ok := m.legacy.(source.SeriesRecorder); ok {
		if err := sr.RemoveSeries(ctx, r); err != nil && !errors.Is(err, source.ErrNotFound) {
			return err
		}
	}
	return nil
}

// SkipCommercials asks Dispatcharr, for its own recordings only; Reeltinee's
// recorder finds no commercials.
func (m *mixedRecorder) SkipCommercials(ctx context.Context, id string) error {
	if cs, ok := m.legacy.(source.CommercialSkipper); ok && !recorder.IsNative(id) {
		return cs.SkipCommercials(ctx, id)
	}
	return nil
}

// openForRecording opens a channel for the recorder: the source's stream,
// added to the relay, as a live play reads it.
func (s *Service) openForRecording(ctx context.Context, sourceID, channelID string) (string, func(), error) {
	l := s.reg.get(sourceID)
	if l == nil {
		return "", nil, fmt.Errorf("the source is gone: %w", source.ErrUnavailable)
	}
	player, ok := l.src.(source.Player)
	if !ok {
		return "", nil, errors.New("the source can't play channels")
	}
	stream, err := player.Open(ctx, source.Viewer{}, channelID)
	if err != nil {
		return "", nil, err
	}
	relayed, _, revoke, err := s.pb.Relay.add(l.id, l.net.streams(), stream)
	if err != nil {
		return "", nil, err
	}
	return relayed.URL, revoke, nil
}

// RunRecorder runs Reeltinee's recorder until ctx ends, if there is one.
// Only the leading server runs it (see cluster.go), and it may run again on
// a server that leads again; CloseRecorder closes it at shutdown.
func (s *Service) RunRecorder(ctx context.Context) {
	if s.native == nil {
		return
	}
	s.log.Info("DVR: Reeltinee's recorder", "storage", s.native.StorageKind())
	s.native.Run(ctx)
}

// CloseRecorder closes Reeltinee's recorder, once RunRecorder has returned
// for good.
func (s *Service) CloseRecorder() {
	if s.native != nil {
		s.native.Close()
	}
}

// Problems a series rule can have, in RecordingSeries.Problem.
const (
	// seriesChannelGone: the source no longer has the rule's channel.
	seriesChannelGone = "channel_gone"
	// seriesNoGuide: the rule's channel has no guide now.
	seriesNoGuide = "no_guide"
)

// seriesChannel is the guide ID that rule x's channel has now, in the
// catalog's last index of its source, or a problem (seriesChannelGone,
// seriesNoGuide) and "". A rule follows its channel by the source's item
// ID, and reads the channel's guide ID afresh each time: it can change
// under the same channel (see seriesKey).
func (s *Service) seriesChannel(ctx context.Context, x seriesRow) (epgID, problem string, err error) {
	k := catalog.ItemKey{SourceID: x.SourceID, ItemID: x.ChannelItem}
	e, err := s.cat.Get(ctx, catalog.Access{Scopes: []catalog.Scope{k.Scope()}}, k)
	switch {
	case errors.Is(err, catalog.ErrNotFound) || (err == nil && e.Kind != source.KindChannel):
		return "", seriesChannelGone, nil
	case err != nil:
		return "", "", err
	case e.EPGID == "":
		return "", seriesNoGuide, nil
	}
	return e.EPGID, "", nil
}

// scheduleNativeSeries moves l's series rules off Dispatcharr (once each)
// and schedules each rule's airings in the next seriesLookahead from the
// guide: the rule's channel (by item ID, at its guide ID now; see
// seriesChannel), the exact title, and with "new" only, an
// episode (by subtitle) the rule hasn't recorded. The guide marks no
// airing as new, so an airing with no subtitle is recorded.
func (s *Service) scheduleNativeSeries(ctx context.Context, set DVRSettings, l *loaded, m *mixedRecorder, now time.Time) error {
	rules, err := s.querySeries(ctx, `WHERE x.source_id = ?`, l.id)
	if err != nil || len(rules) == 0 {
		return err
	}
	for _, x := range rules {
		var moved bool
		if err := s.st.R.QueryRowContext(ctx, `SELECT moved_at IS NOT NULL FROM recording_series WHERE id = ?`, x.ID).Scan(&moved); err != nil {
			return err
		}
		if moved {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := m.RemoveSeries(rctx, source.SeriesRule{ChannelID: x.ChannelItem, EPGID: x.EPGID, Title: x.Title, NewOnly: x.NewOnly})
		cancel()
		if err != nil {
			s.log.Warn("DVR: couldn't remove a series rule from Dispatcharr; retrying at the next sync", "series", x.ID,
				"err", redactText(err.Error()))
			continue
		}
		if _, err := s.st.W.ExecContext(ctx, `UPDATE recording_series SET moved_at = ? WHERE id = ?`, now.Unix(), x.ID); err != nil {
			return err
		}
		s.log.Info("DVR: series rule moved to Reeltinee's recorder", "series", x.ID, "title", x.Title)
	}
	if !set.Series {
		return nil
	}
	idx, _ := s.guideWithin(ctx, visible{loaded: l, scope: catalog.Scope{SourceID: l.id}}, "", 0)
	if idx == nil {
		return nil
	}
	// Read recordings before skips. A cancellation commits its skip before
	// deleting the recording outside the lock, so we see at least one.
	recs, err := s.queryRecs(ctx, `WHERE r.source_id = ?`, l.id)
	if err != nil {
		return err
	}
	skips, err := s.seriesSkips(ctx, now, now.Add(seriesLookahead))
	if err != nil {
		return err
	}
	type airing struct {
		channel string
		start   int64
	}
	have := map[airing]bool{}
	episodes := map[string]bool{} // series ID + subtitle
	for _, r := range recs {
		have[airing{r.ChannelItem, r.ProgStart.Unix()}] = true
		if r.SeriesID != "" && r.Subtitle != "" && r.State != source.RecordingFailed {
			episodes[r.SeriesID+"\x00"+r.Subtitle] = true
		}
	}
	limit := concurrentLimit(set, l)
	// admins are the rules' owners who are admins, whom no quota limits.
	admins := map[string]bool{}
	if set.QuotaRecordings > 0 || set.QuotaGB > 0 {
		for _, x := range rules {
			if x.UserID == "" {
				continue
			}
			var admin bool
			if err := s.st.R.QueryRowContext(ctx, `SELECT `+auth.IsAdminSQL+` FROM users u WHERE u.id = ?`, x.UserID).
				Scan(&admin); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			admins[x.UserID] = admin
		}
	}
	if s.dvr.problems == nil {
		s.dvr.problems = map[string]string{}
	}
	for _, x := range rules {
		epgID, problem, err := s.seriesChannel(ctx, x)
		if err != nil {
			return err
		}
		if problem != s.dvr.problems[x.ID] {
			if problem != "" {
				s.log.Warn("DVR: series rule can't be followed; nothing new is scheduled for it", "series", x.ID,
					"title", x.Title, "channel", x.ChannelItem, "problem", problem)
			} else {
				s.log.Info("DVR: series rule followed again", "series", x.ID, "title", x.Title)
			}
			s.dvr.problems[x.ID] = problem
		}
		if problem != "" {
			continue
		}
		for _, p := range idx.window(epgID, now, now.Add(seriesLookahead)) {
			if p.Title != x.Title || !p.Stop.After(now) || have[airing{x.ChannelItem, p.Start.Unix()}] {
				continue
			}
			if skips[seriesAiring{x.ID, p.Start.Unix()}] {
				continue
			}
			if x.NewOnly && p.Subtitle != "" && episodes[x.ID+"\x00"+p.Subtitle] {
				continue
			}
			want := recRow{SourceID: l.id, ChannelItem: x.ChannelItem, SeriesID: x.ID, UserID: x.UserID, ProfileID: x.ProfileID, HouseholdID: x.HouseholdID,
				Shared: x.Shared, Title: p.Title, Subtitle: p.Subtitle, Description: p.Description, EPGID: epgID, ProgStart: p.Start,
				ProgStop: p.Stop, Start: p.Start.Add(-time.Duration(set.PaddingBeforeMin) * time.Minute),
				Stop: p.Stop.Add(time.Duration(set.PaddingAfterMin) * time.Minute), State: source.RecordingScheduled,
				CreatedAt: now}
			if over := overlapping(recs, want); limit > 0 && peakOverlap(over, want) >= limit {
				s.log.Info("DVR: series airing not scheduled: too many recordings at that time", "series", x.ID,
					"title", p.Title, "start", p.Start.UTC(), "limit", limit)
				have[airing{x.ChannelItem, p.Start.Unix()}] = true
				continue
			}
			// The rule's owner's quota counts each airing, as it did the
			// rule (createSeries) and counts a single recording.
			if x.UserID != "" && !admins[x.UserID] {
				msg, err := s.overQuota(ctx, set, x.UserID)
				if err != nil {
					return err
				}
				if msg != "" {
					s.log.Info("DVR: series airing not scheduled: the rule's owner is at their quota", "series", x.ID,
						"title", p.Title, "start", p.Start.UTC())
					have[airing{x.ChannelItem, p.Start.Unix()}] = true
					continue
				}
			}
			rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			want.ID = newRecordingID()
			err := s.scheduleRec(rctx, m, &want, p)
			cancel()
			if err != nil {
				return err
			}
			s.log.Info("DVR: series airing scheduled", "recording", want.ID, "upstream", want.UpstreamID, "series", x.ID,
				"title", p.Title, "start", want.Start.UTC())
			recs = append(recs, want)
			have[airing{x.ChannelItem, p.Start.Unix()}] = true
			if p.Subtitle != "" {
				episodes[x.ID+"\x00"+p.Subtitle] = true
			}
		}
	}
	return nil
}

// nativeTicket is a ticket playing a native recording straight from its
// storage.
type nativeTicket struct {
	src *recorder.Source
	id  string
	// recording: it was still being written when the ticket was made.
	recording bool
}

// copiesAll says a play needs no conversion: the device plays the
// recording's video and its first audio track as they are, at any size.
func copiesAll(pl playPlan, req PlayRequest, lim PlaybackLimits) bool {
	d := pl.decision
	if d.Method != playback.Remux && d.Method != playback.Direct {
		return false
	}
	if d.Video.Action == playback.Encode || d.Video.Burn || (d.Audio.Index >= 0 && d.Audio.Action == playback.Encode) {
		return false
	}
	if d.Audio.Index >= 0 && d.Audio.Index != pl.media.DefaultAudio() {
		// The segments carry every track, but players play the first.
		return false
	}
	return !req.Convert && pl.profile.MaxHeight == 0 && pl.profile.MaxBitrate == 0 &&
		!(lim.MaxHeightAppliesTo == maxHeightAll && lim.MaxHeight > 0)
}

// playNative answers POST /playback for a native recording a device plays
// as it is, straight from its storage. It returns false, having answered
// nothing, when the device needs a conversion: the usual path converts
// it (once it has finished; while it records, it answers 409
// recording_in_progress).
func (s *Service) playNative(w http.ResponseWriter, r *http.Request, a *access, ref source.Ref, v visible, upID string,
	stream source.Stream, profile playback.DeviceProfile, req PlayRequest, lim PlaybackLimits) bool {
	n := s.nativeFor(v.loaded)
	if n == nil {
		return false
	}
	rec, dur, err := n.Recording(r.Context(), upID)
	if err != nil {
		s.sourceError(w, r, v, err)
		return true
	}
	live := !rec.State.Ended()
	if !s.plays.startProbe(a.userID) {
		w.Header().Set("Retry-After", "5")
		httpapi.Error(w, http.StatusTooManyRequests, "busy", "another of your videos is starting; try again in a moment")
		return true
	}
	pr, fail := s.probeStream(r, v, ref, stream)
	s.plays.endProbe(a.userID)
	if fail != nil {
		fail.write(w, r)
		return true
	}
	// The device reads the storage itself; the relay token isn't needed.
	pr.revoke()
	plan, err := s.planPlay(v, ref, pr, profile, req, lim, req.audioLanguages)
	if err != nil {
		if errors.Is(err, playback.ErrUnplayable) || errors.Is(err, playback.ErrNoVideo) {
			httpapi.Error(w, http.StatusUnsupportedMediaType, "unplayable", "this device can't play this item, even converted")
			return true
		}
		s.internalError(w, r, err)
		return true
	}
	if !copiesAll(plan, req, lim) {
		if live {
			httpapi.Error(w, http.StatusConflict, "recording_in_progress",
				"this device needs the recording converted, which can start once it has finished recording")
			return true
		}
		return false
	}
	res, err := s.reserveYielding(r.Context(), a.userID, true, lim)
	if err != nil {
		s.startError(w, r, err)
		return true
	}
	defer res.release()
	start := time.Duration(req.StartMs) * time.Millisecond
	now := time.Now()
	t := &ticket{
		id: id.New(), userID: a.userID, profileID: a.profileID, sessionID: sessionOf(r), ref: ref, src: v, title: s.titleOf(r.Context(), a, v, ref),
		method: playback.Remux, reasons: []string{"the recording plays from its storage as it is"}, duration: dur,
		startAt: start, started: now, lastActive: now, native: &nativeTicket{src: n, id: upID, recording: live},
	}
	t.ctx, t.cancel = context.WithCancel(context.Background())
	s.endEvicted(r.Context(), res.commit(t, lim.MaxPerUser))
	s.log.Info("playback: ticket", append([]any{"ticket", t.id, "user", t.userID, "source", v.id, "method", "storage",
		"recording", upID, "recording_now", live, "storage", s.native.StorageKind(),
		"media", mediaSummary(plan.media, plan.decision), "profile", profileSummary(plan.profile)}, s.countPlay(req, false)...)...)
	httpapi.JSON(w, http.StatusCreated, s.ticketJSON(t, plan.media, plan.decision))
	return true
}

// serveNative serves a native ticket's playlist, and its segments when
// the storage is a directory.
func (s *Service) serveNative(w http.ResponseWriter, r *http.Request, t *ticket, name string) {
	switch {
	case name == playback.MasterPlaylist:
		exp := t.urlExp()
		body, live, err := t.native.src.Playlist(r.Context(), t.native.id, time.Until(exp), func(n string) string {
			return n + "?" + s.media.query(t.id, t.userID, n, exp)
		})
		if err != nil {
			httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
			return
		}
		h := w.Header()
		h.Set("Content-Type", "application/vnd.apple.mpegurl")
		if live {
			h.Set("Cache-Control", "no-store")
		} else {
			h.Set("Cache-Control", "private, max-age=60")
		}
		w.Write([]byte(body))
		t.delivered.Add(1)
	case strings.HasSuffix(name, ".ts"):
		sw := &statusWriter{ResponseWriter: w}
		t.native.src.ServeSegment(sw, r, t.native.id, name)
		if sw.status/100 == 2 && r.Method == http.MethodGet {
			t.delivered.Add(1)
		}
	default:
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
	}
}
