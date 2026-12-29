package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/lineup"
	"github.com/reeltinee/reeltinee/internal/recorder"
	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
)

// The DVR: recording from the guide, through a source's recorder.
//
// Recording happens in the recorder (Dispatcharr's DVR, set up on an
// Xtream or M3U source with a dvr_api_key: see source/dispatcharr); Reeltinee
// drives it. A recorder is single-tenant, so Reeltinee keeps, per recording,
// who asked for it and whether it is shared (the recordings table), and
// applies the server's DVR settings (dvr_settings.go): who may record, who
// sees what, padding, quotas, overlap limits and retention.
//
// Reeltinee lists, plays and deletes only the recordings it scheduled, and
// those its series rules made; anything else in the recorder (made in
// Dispatcharr's own UI) is left alone, retention included. Reeltinee follows
// the recorder's state by syncing with it every minute (dvr_sync.go), and
// a list shortly after a change syncs first.
//
// A finished recording plays like any item: its ref is (its source,
// "rec:" + the recorder's ID), and POST /api/v1/playback with it goes
// through the usual probe, direct play or conversion, with resume points
// kept in Reeltinee's watch state.

// Recording is a recording as a client sees it.
type Recording struct {
	ID string `json:"id"`
	// Item is the ref to play, once the recording has finished with
	// something to play (POST /api/v1/playback, GET /api/v1/items/{ref}).
	Item         string      `json:"item,omitempty"`
	Channel      string      `json:"channel"`
	ChannelName  string      `json:"channel_name,omitempty"`
	ChannelImage string      `json:"channel_image,omitempty"`
	Source       SourceBrief `json:"source"`
	Title        string      `json:"title"`
	Subtitle     string      `json:"subtitle,omitempty"`
	Description  string      `json:"description,omitempty"`
	// ProgrammeStart and ProgrammeStop are the guide's airing; Start and
	// Stop what is recorded, padding included.
	ProgrammeStart time.Time `json:"programme_start"`
	ProgrammeStop  time.Time `json:"programme_stop"`
	Start          time.Time `json:"start"`
	Stop           time.Time `json:"stop"`
	// State is "scheduled", "recording", "completed", "stopped" (ended
	// early, kept), "interrupted" (the stream broke off, kept) or
	// "failed".
	State string `json:"state"`
	// Shared is whether everyone who can see the channel sees it (under
	// the server's visibility setting in force).
	Shared bool       `json:"shared"`
	Owner  *UserBrief `json:"owner"`
	Mine   bool       `json:"mine"`
	// CanDelete: the caller recorded it, or is an admin.
	CanDelete bool  `json:"can_delete"`
	Bytes     int64 `json:"bytes"`
	// FinishedAt is when it stopped being written; ExpiresAt when the
	// server's retention deletes it, null if it keeps it.
	FinishedAt *time.Time `json:"finished_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	// Series is the series rule that made it.
	Series string `json:"series,omitempty"`
	// Overlaps counts the other recordings on the same source that run
	// at the same time; Conflict is true when they and this one are more
	// than the source's limit, so one of them may not record.
	Overlaps int  `json:"overlaps"`
	Conflict bool `json:"conflict"`
	// The caller's place in it.
	PositionMs int64 `json:"position_ms,omitempty"`
	DurationMs int64 `json:"duration_ms,omitempty"`
	Played     bool  `json:"played,omitempty"`
}

// RecordingList is GET /api/v1/recordings, newest airing first for
// finished ones and soonest first for the rest.
type RecordingList struct {
	Recordings []Recording `json:"recordings"`
}

// RecordingSeries is a series rule as a client sees it.
type RecordingSeries struct {
	ID          string      `json:"id"`
	Channel     string      `json:"channel"`
	ChannelName string      `json:"channel_name,omitempty"`
	Source      SourceBrief `json:"source"`
	Title       string      `json:"title"`
	NewOnly     bool        `json:"new_only"`
	Shared      bool        `json:"shared"`
	Owner       *UserBrief  `json:"owner"`
	Mine        bool        `json:"mine"`
	CanDelete   bool        `json:"can_delete"`
	// KeepLast keeps only the newest finished episodes, instead of the
	// server's retention in days; 0 follows the server.
	KeepLast   int       `json:"keep_last"`
	Recordings int       `json:"recordings"`
	CreatedAt  time.Time `json:"created_at"`
	// Problem, when set, is why the rule records nothing new now:
	// "channel_gone" (the source no longer has its channel) or "no_guide"
	// (its channel has no guide). The rule is kept, and records again
	// once its channel is back with a guide.
	Problem string `json:"problem,omitempty"`
}

// RecordingSeriesList is GET /api/v1/recording-series.
type RecordingSeriesList struct {
	Series []RecordingSeries `json:"series"`
}

// ScheduleRequest is POST /api/v1/recordings: the airing of a guide
// program on a channel, by the channel's ref and the program's start
// as the guide gives it.
type ScheduleRequest struct {
	Channel string `json:"channel"`
	Start   string `json:"start"`
	// PaddingBeforeMin and PaddingAfterMin override the server's padding
	// for this recording.
	PaddingBeforeMin *int `json:"padding_before_min,omitempty"`
	PaddingAfterMin  *int `json:"padding_after_min,omitempty"`
	// Shared counts only when the server's visibility is per_recording;
	// true if absent.
	Shared *bool `json:"shared,omitempty"`
	// Series records every airing of the program on the channel ("all")
	// or only those the guide marks new ("new") instead of this one.
	Series string `json:"series,omitempty"`
	// KeepLast, with Series: keep only the newest this many finished
	// episodes, instead of the server's retention in days.
	KeepLast int `json:"keep_last,omitempty"`
}

// ScheduleResult is POST /api/v1/recordings' answer: the recording, or
// the series rule, and warnings (other recordings at the same time).
type ScheduleResult struct {
	Recording *Recording       `json:"recording,omitempty"`
	Series    *RecordingSeries `json:"series,omitempty"`
	Warnings  []DVRWarning     `json:"warnings"`
}

// DVRWarning is something the caller should know about a recording:
// Code "overlap" (other recordings run at the same time on the source,
// each holding one of its connections; Recordings names them).
type DVRWarning struct {
	Code       string   `json:"code"`
	Message    string   `json:"message"`
	Recordings []string `json:"recordings,omitempty"`
}

// DVRInfo is GET /api/v1/dvr: the settings in force as they concern the
// caller. Clients show Record only when CanRecord, and the series choice
// only when Series.
type DVRInfo struct {
	// Enabled: the DVR is on and some source can record.
	Enabled          bool   `json:"enabled"`
	CanRecord        bool   `json:"can_record"`
	Series           bool   `json:"series"`
	Visibility       string `json:"visibility"`
	ChooseVisibility bool   `json:"choose_visibility"`
	PaddingBeforeMin int    `json:"padding_before_min"`
	PaddingAfterMin  int    `json:"padding_after_min"`
	RetentionDays    int    `json:"retention_days"`
	// QuotaRecordings is the caller's cap on scheduled recordings, 0 for
	// none; Scheduled is how many they have.
	QuotaRecordings int `json:"quota_recordings"`
	Scheduled       int `json:"scheduled"`
	// Stop: POST /api/v1/recordings/{id}/stop is there, which ends a
	// recording in progress and keeps what was recorded. Clients without
	// it offer only DELETE, which deletes what was recorded too.
	Stop bool `json:"stop"`
}

// ProgrammeRecording marks a guide program the caller sees a recording
// of: ID and State are the recording's; a program a series rule will
// record, not yet scheduled by the recorder, has State "series" and no ID.
type ProgrammeRecording struct {
	ID     string `json:"id,omitempty"`
	State  string `json:"state"`
	Series string `json:"series,omitempty"`
}

// recRow is a recordings row, with the owner's username.
type recRow struct {
	ID, SourceID, UpstreamID, ChannelItem, UserID, SeriesID string
	Shared                                                  bool
	Title, Subtitle, Description, EPGID                     string
	ProgStart, ProgStop, Start, Stop                        time.Time
	State                                                   source.RecordingState
	Bytes                                                   int64
	FinishedAt, ComskipAt, CreatedAt                        time.Time
	Owner                                                   string
	// ProfileID is the profile that scheduled it (a series rule's, for
	// its airings), "" for a row from before profiles.
	ProfileID string
	// HouseholdID is the household it belongs to (profiles.go): it stays
	// the household's when the login that scheduled it is removed.
	HouseholdID string
}

const recCols = `r.id, r.source_id, r.upstream_id, r.channel_item, COALESCE(r.user_id, ''), r.shared,
	COALESCE(r.series_id, ''), r.title, r.subtitle, r.description, r.epg_id, r.programme_start, r.programme_stop,
	r.start, r.stop, r.state, r.bytes, COALESCE(r.finished_at, 0), COALESCE(r.comskip_at, 0), r.created_at,
	COALESCE(u.username, ''), COALESCE(r.profile_id, ''), COALESCE(r.household_id, '')`

const recFrom = ` FROM recordings r LEFT JOIN users u ON u.id = r.user_id`

func unixOrZero(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

func scanRec(sc interface{ Scan(...any) error }) (recRow, error) {
	var (
		x                                 recRow
		ps, pe, st, sp, fin, com, created int64
		state                             string
	)
	err := sc.Scan(&x.ID, &x.SourceID, &x.UpstreamID, &x.ChannelItem, &x.UserID, &x.Shared, &x.SeriesID, &x.Title,
		&x.Subtitle, &x.Description, &x.EPGID, &ps, &pe, &st, &sp, &state, &x.Bytes, &fin, &com, &created, &x.Owner, &x.ProfileID, &x.HouseholdID)
	x.ProgStart, x.ProgStop, x.Start, x.Stop = time.Unix(ps, 0), time.Unix(pe, 0), time.Unix(st, 0), time.Unix(sp, 0)
	x.State, x.FinishedAt, x.ComskipAt, x.CreatedAt = source.RecordingState(state), unixOrZero(fin), unixOrZero(com), time.Unix(created, 0)
	return x, err
}

func (s *Service) queryRecs(ctx context.Context, where string, args ...any) ([]recRow, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT `+recCols+recFrom+` `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []recRow
	for rows.Next() {
		x, err := scanRec(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// seriesRow is a recording_series row. EPGID is the channel's guide ID
// when the rule was made: Dispatcharr keys its own copy of the rule by it,
// so it is what RemoveSeries sends. Matching goes by ChannelItem (see
// seriesKey), never by EPGID.
type seriesRow struct {
	ID, SourceID, ChannelItem, EPGID, Title, UserID, Owner string
	// ProfileID is the profile that made the rule, HouseholdID the
	// household it belongs to.
	ProfileID, HouseholdID string
	NewOnly, Shared        bool
	KeepLast, Recordings   int
	CreatedAt              time.Time
}

func (s *Service) querySeries(ctx context.Context, where string, args ...any) ([]seriesRow, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT x.id, x.source_id, x.channel_item, x.epg_id, x.title, COALESCE(x.user_id, ''),
		COALESCE(u.username, ''), COALESCE(x.profile_id, ''), COALESCE(x.household_id, ''), x.new_only, x.shared, x.keep_last, x.created_at,
		(SELECT count(*) FROM recordings r WHERE r.series_id = x.id)
		FROM recording_series x LEFT JOIN users u ON u.id = x.user_id `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []seriesRow
	for rows.Next() {
		var x seriesRow
		var created int64
		if err := rows.Scan(&x.ID, &x.SourceID, &x.ChannelItem, &x.EPGID, &x.Title, &x.UserID, &x.Owner, &x.ProfileID, &x.HouseholdID, &x.NewOnly,
			&x.Shared, &x.KeepLast, &created, &x.Recordings); err != nil {
			return nil, err
		}
		x.CreatedAt = time.Unix(created, 0)
		out = append(out, x)
	}
	return out, rows.Err()
}

// recorders are the loaded sources that can record.
func (s *Service) recorders() []*loaded {
	var out []*loaded
	for _, l := range s.reg.snapshot() {
		if s.recorderOf(l) != nil {
			out = append(out, l)
		}
	}
	return out
}

// concurrentLimit is how many recordings may overlap on l; 0 for no limit.
func concurrentLimit(set DVRSettings, l *loaded) int {
	if set.MaxConcurrent > 0 {
		return set.MaxConcurrent
	}
	if l == nil {
		return 0
	}
	if sl, ok := l.src.(source.StreamLimiter); ok && sl.MaxStreams() > 0 {
		return max(sl.MaxStreams()-1, 1)
	}
	return 0
}

// dvrView is what one user may do with the DVR.
type dvrView struct {
	a   *access
	set DVRSettings
	// active: enabled, and some source can record.
	active bool
	record bool
	// recorderOf is Service.recorderOf.
	recorderOf func(*loaded) source.Recorder
	// channelOK, for a kids profile, says whether a channel is one they
	// may see; a recording or rule on any other is not theirs to see.
	// Nil for anyone else.
	channelOK func(sourceID, channel string) bool
}

func (s *Service) dvrViewFor(ctx context.Context, a *access) (*dvrView, error) {
	set, err := s.dvrSettings(ctx)
	if err != nil {
		return nil, err
	}
	d := &dvrView{a: a, set: set, active: set.Enabled && len(s.recorders()) > 0, recorderOf: s.recorderOf}
	if a.restricted() {
		seen := map[[2]string]bool{}
		d.channelOK = func(sourceID, channel string) bool {
			k := [2]string{sourceID, channel}
			ok, done := seen[k]
			if !done {
				ok = s.kidsChannelOK(ctx, a, sourceID, channel)
				seen[k] = ok
			}
			return ok
		}
	}
	if d.active {
		switch {
		case a.admin, set.Record == recordEveryone:
			d.record = true
		case set.Record == recordPerUser:
			err = s.st.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM dvr_recorders WHERE user_id = ?)`, a.userID).Scan(&d.record)
		}
	}
	return d, err
}

// dvrViewOf is the signed-in user's dvrView; on failure it has answered.
func (s *Service) dvrViewOf(w http.ResponseWriter, r *http.Request) (*dvrView, bool) {
	a, ok := s.access(w, r)
	if !ok {
		return nil, false
	}
	d, err := s.dvrViewFor(r.Context(), a)
	if err != nil {
		s.internalError(w, r, err)
		return nil, false
	}
	return d, true
}

// shared is whether x is shared under the visibility in force.
func (d *dvrView) shared(stored bool) bool {
	switch d.set.Visibility {
	case visibilityShared:
		return true
	case visibilityPrivate:
		return false
	}
	return stored
}

// sees reports whether the user sees x: its source is one they see (and,
// for a kids profile, its channel is one of theirs), and they recorded it,
// or it is shared, or they are an admin.
func (d *dvrView) sees(sourceID, channel, owner, household string, stored bool) bool {
	if _, ok := d.a.sources[sourceID]; !ok {
		return false
	}
	if d.channelOK != nil && !d.channelOK(sourceID, channel) {
		return false
	}
	return d.a.admin || d.ours(owner, household) || d.shared(stored)
}

// ours reports whether something recorded by login owner for household is
// the viewer's: they recorded it or, with profiles on, it is their
// household's, whoever in it recorded it and whether or not that login is
// still there (profiles.go).
func (d *dvrView) ours(owner, household string) bool {
	return owner != "" && owner == d.a.userID || household != "" && household == d.a.householdID
}

func (d *dvrView) mayDelete(owner, household string) bool {
	return d.a.admin || d.ours(owner, household)
}

// recordable is whether the user may record the channels of v.
func (d *dvrView) recordable(v visible) bool {
	return d != nil && d.active && d.set.Enabled && d.record && d.recorderOf(v.loaded) != nil
}

// expires is when retention deletes x; zero if it keeps it.
func expires(set DVRSettings, x recRow, keepLast int) time.Time {
	if x.FinishedAt.IsZero() || set.RetentionDays == 0 || keepLast > 0 {
		return time.Time{}
	}
	return x.FinishedAt.Add(time.Duration(set.RetentionDays) * 24 * time.Hour)
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

// recJSON describes x for the user; overlaps are the other recordings at
// the same time on its source, and keepLast its series' keep_last.
func (s *Service) recJSON(ctx context.Context, d *dvrView, x recRow, overlaps []recRow, keepLast int) Recording {
	info := s.recordingInfo(ctx, d.a, []recRow{x})
	limit := concurrentLimit(d.set, d.a.sources[x.SourceID].loaded)
	return s.describeRecording(d, x, len(overlaps), !x.State.Ended() && limit > 0 && peakOverlap(overlaps, x) >= limit, keepLast, info)
}

func (s *Service) describeRecording(d *dvrView, x recRow, overlaps int, conflict bool, keepLast int, info recordingInfo) Recording {
	v := d.a.sources[x.SourceID]
	chRef := source.Ref{Source: x.SourceID, Item: x.ChannelItem}
	out := Recording{
		ID: x.ID, Channel: chRef.String(), Source: brief(v), Title: x.Title, Subtitle: x.Subtitle,
		Description: x.Description, ProgrammeStart: x.ProgStart.UTC(), ProgrammeStop: x.ProgStop.UTC(),
		Start: x.Start.UTC(), Stop: x.Stop.UTC(), State: string(x.State), Shared: d.shared(x.Shared),
		Mine: x.UserID != "" && x.UserID == d.a.userID, CanDelete: d.mayDelete(x.UserID, x.HouseholdID), Bytes: x.Bytes,
		FinishedAt: timePtr(x.FinishedAt), ExpiresAt: timePtr(expires(d.set, x, keepLast)), Series: x.SeriesID,
		Overlaps: overlaps, Conflict: conflict,
	}
	if x.UserID != "" {
		out.Owner = &UserBrief{ID: x.UserID, Username: x.Owner}
	}
	if e, ok := info.channels[x.channelKey(d.a)]; ok {
		out.ChannelName, out.ChannelImage = e.Title, s.img.path(v.id, e.Image)
	}
	if watchable(x) {
		ref := x.recordingRef()
		out.Item = ref.String()
		p := info.positions[ref]
		out.PositionMs, out.DurationMs, out.Played = p.At.Milliseconds(), p.Duration.Milliseconds(), p.Played
	}
	return out
}

// watchable says x can be played: it has finished with something to
// play, or it is one of Reeltinee's own recordings, which play while they
// record once something is written (dvr_native.go).
func watchable(x recRow) bool {
	return x.State.Finished() || (x.State == source.RecordingActive && recorder.IsNative(x.UpstreamID) && x.Bytes > 0)
}

// overlapping are the rows in all, other than x, that are not over and
// run at the same time as x on its source.
func overlapping(all []recRow, x recRow) []recRow {
	if x.State.Ended() {
		return nil
	}
	var out []recRow
	for _, o := range all {
		if o.ID == x.ID || o.SourceID != x.SourceID || o.State.Ended() {
			continue
		}
		if o.Start.Before(x.Stop) && o.Stop.After(x.Start) {
			out = append(out, o)
		}
	}
	return out
}

// peakOverlap counts simultaneous recordings, excluding x. Clip to x
// and process ends before starts so adjacent programs share a slot.
func peakOverlap(over []recRow, x recRow) int {
	type event struct {
		at    time.Time
		delta int
	}
	events := make([]event, 0, 2*len(over))
	for _, o := range over {
		start, stop := o.Start, o.Stop
		if start.Before(x.Start) {
			start = x.Start
		}
		if stop.After(x.Stop) {
			stop = x.Stop
		}
		if start.Before(stop) {
			events = append(events, event{start, 1}, event{stop, -1})
		}
	}
	slices.SortFunc(events, func(a, b event) int {
		if c := a.at.Compare(b.at); c != 0 {
			return c
		}
		return a.delta - b.delta
	})
	n, peak := 0, 0
	for _, e := range events {
		n += e.delta
		peak = max(peak, n)
	}
	return peak
}

// keepLasts are the series' keep_last, by series ID.
func (s *Service) keepLasts(ctx context.Context) (map[string]int, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT id, keep_last FROM recording_series WHERE keep_last > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// visibleRecs are the recordings the user sees, described, in all (for
// overlaps) order: soonest first for those not over, newest first for
// the rest.
func (s *Service) visibleRecs(ctx context.Context, d *dvrView, keep func(recRow) bool) ([]Recording, error) {
	all, err := s.queryRecs(ctx, `ORDER BY r.programme_start, r.id`)
	if err != nil {
		return nil, err
	}
	keeps, err := s.keepLasts(ctx)
	if err != nil {
		return nil, err
	}
	info := s.recordingChannels(ctx, d.a, all)
	// The batch already applies the same catalog restrictions as kidsChannelOK.
	// Missing channels remain unavailable to restricted viewers.
	view := *d
	if d.a.restricted() {
		view.channelOK = func(id, channel string) bool {
			_, ok := info.channels[catalog.ItemKey{SourceID: id, ViewKey: d.a.sources[id].scope.ViewKey, ItemID: channel}]
			return ok
		}
	}
	times := map[string]*recordingTimes{}
	var pending, done []recRow
	for _, x := range all {
		if !x.State.Ended() && x.Start.Before(x.Stop) {
			t := times[x.SourceID]
			if t == nil {
				t = &recordingTimes{}
				times[x.SourceID] = t
			}
			t.starts = append(t.starts, x.Start)
			t.stops = append(t.stops, x.Stop)
		}
		if !view.sees(x.SourceID, x.ChannelItem, x.UserID, x.HouseholdID, x.Shared) || (keep != nil && !keep(x)) {
			continue
		}
		if x.State.Ended() {
			done = append(done, x)
		} else {
			pending = append(pending, x)
		}
	}
	for id, t := range times {
		if v, ok := d.a.sources[id]; ok {
			t.prepare(concurrentLimit(d.set, v.loaded))
		}
	}
	slices.Reverse(done)
	list := append(pending, done...)
	info.loadPositions(ctx, s, d.a, list)
	var out []Recording
	for _, x := range list {
		var overlaps int
		var conflict bool
		if !x.State.Ended() && x.Start.Before(x.Stop) {
			t := times[x.SourceID]
			overlaps = countDuring(t.starts, t.stops, x) - 1
			conflict = countDuring(t.busyStarts, t.busyStops, x) > 0
		}
		out = append(out, s.describeRecording(d, x, overlaps, conflict, keeps[x.SeriesID], info))
	}
	return out, nil
}

func (s *Service) dvrInfo(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dvrViewOf(w, r)
	if !ok {
		return
	}
	out := DVRInfo{Enabled: d.active, CanRecord: d.active && d.record, Series: d.set.Series, Visibility: d.set.Visibility,
		ChooseVisibility: d.set.Visibility == visibilityPerRecording, PaddingBeforeMin: d.set.PaddingBeforeMin,
		PaddingAfterMin: d.set.PaddingAfterMin, RetentionDays: d.set.RetentionDays, Stop: true}
	if !d.a.admin {
		out.QuotaRecordings = d.set.QuotaRecordings
	}
	if err := s.st.R.QueryRowContext(r.Context(), `SELECT count(*) FROM recordings WHERE user_id = ? AND state IN ('scheduled', 'recording')`,
		d.a.userID).Scan(&out.Scheduled); err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// listRecordings is GET /api/v1/recordings; ?state=scheduled lists those
// not over yet (scheduled and recording), ?state=finished those with
// something to play. A stale list syncs with the recorders first, unless
// ?stored=1 asks for what is stored now (a player's quick look for a
// recording under way, which mustn't hold up the start).
func (s *Service) listRecordings(w http.ResponseWriter, r *http.Request) {
	var keep func(recRow) bool
	switch r.URL.Query().Get("state") {
	case "", "all":
	case "scheduled":
		keep = func(x recRow) bool { return !x.State.Ended() }
	case "finished":
		keep = func(x recRow) bool { return x.State.Finished() }
	default:
		badRequest(w, "state must be scheduled, finished or all")
		return
	}
	d, ok := s.dvrViewOf(w, r)
	if !ok {
		return
	}
	if r.URL.Query().Get("stored") != "1" {
		s.syncDVRIfStale(r.Context())
	}
	list, err := s.visibleRecs(r.Context(), d, keep)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if list == nil {
		list = []Recording{}
	}
	httpapi.JSON(w, http.StatusOK, RecordingList{Recordings: list})
}

// recFor reads the {id} recording the user sees; on failure it has
// answered (404 for one they don't see).
func (s *Service) recFor(w http.ResponseWriter, r *http.Request, d *dvrView) (recRow, bool) {
	list, err := s.queryRecs(r.Context(), `WHERE r.id = ?`, r.PathValue("id"))
	if err != nil {
		s.internalError(w, r, err)
		return recRow{}, false
	}
	if len(list) == 0 || !d.sees(list[0].SourceID, list[0].ChannelItem, list[0].UserID, list[0].HouseholdID, list[0].Shared) {
		notFound(w)
		return recRow{}, false
	}
	return list[0], true
}

func (s *Service) getRecording(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dvrViewOf(w, r)
	if !ok {
		return
	}
	x, ok := s.recFor(w, r, d)
	if !ok {
		return
	}
	all, err := s.queryRecs(r.Context(), `WHERE r.source_id = ?`, x.SourceID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	keeps, err := s.keepLasts(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, s.recJSON(r.Context(), d, x, overlapping(all, x), keeps[x.SeriesID]))
}

// recorderError answers a recorder's error.
func (s *Service) recorderError(w http.ResponseWriter, r *http.Request, sourceID string, err error) {
	switch {
	case r.Context().Err() != nil:
	case errors.Is(err, source.ErrRecordRefused):
		msg := strings.TrimPrefix(err.Error(), source.ErrRecordRefused.Error()+": ")
		httpapi.Error(w, http.StatusConflict, "recorder_refused", "the recorder refused: "+msg)
	case errors.Is(err, source.ErrNotFound):
		httpapi.Error(w, http.StatusConflict, "not_recordable", "the recorder doesn't have this channel")
	default:
		s.log.Warn("recorder request failed", "source", sourceID, "path", r.URL.Path, "err", redactText(err.Error()))
		httpapi.Error(w, http.StatusBadGateway, "source_unavailable", "the recorder couldn't be reached; try again later")
	}
}

// createRecording is POST /api/v1/recordings.
func (s *Service) createRecording(w http.ResponseWriter, r *http.Request) {
	var req ScheduleRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	d, ok := s.dvrViewOf(w, r)
	if !ok {
		return
	}
	switch {
	case !d.active:
		httpapi.Error(w, http.StatusConflict, "dvr_disabled", "the DVR is off")
		return
	case !d.record:
		httpapi.Error(w, http.StatusForbidden, "record_forbidden", "you may not record on this server")
		return
	}
	for _, p := range []*int{req.PaddingBeforeMin, req.PaddingAfterMin} {
		if p != nil && (*p < 0 || *p > maxPadding) {
			badRequest(w, "padding is 0 to %d minutes", maxPadding)
			return
		}
	}
	if req.KeepLast < 0 || req.KeepLast > maxQuotaCount {
		badRequest(w, "keep_last is 0 to %d", maxQuotaCount)
		return
	}
	start, err := time.Parse(time.RFC3339, req.Start)
	if err != nil {
		badRequest(w, "start must be the program's start, RFC 3339")
		return
	}
	ref, v, ok := s.refIn(r.Context(), w, d.a, req.Channel)
	if !ok {
		return
	}
	rec := s.recorderOf(v.loaded)
	if rec == nil {
		httpapi.Error(w, http.StatusConflict, "not_recordable", "this channel's source can't record")
		return
	}
	e, err := s.cat.Get(r.Context(), d.a.catalog, catalogKey(v, ref))
	if errors.Is(err, catalog.ErrNotFound) || (err == nil && e.Kind != source.KindChannel) {
		notFound(w)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if e.EPGID == "" {
		httpapi.Error(w, http.StatusNotFound, "programme_not_found", "this channel has no guide")
		return
	}
	idx, _ := s.guideFor(r.Context(), v, d.a.userID)
	var prog *source.Programme
	for _, p := range idx.window(e.EPGID, start, start.Add(time.Second)) {
		if p.Start.Equal(start) {
			prog = &p
			break
		}
	}
	if prog == nil {
		httpapi.Error(w, http.StatusNotFound, "programme_not_found", "the guide has no program at that time on this channel")
		return
	}
	if prog.Placeholder {
		httpapi.Error(w, http.StatusConflict, "not_recordable", "this channel has no guide here, only placeholders, which can't be recorded")
		return
	}
	// A recorder (Dispatcharr's) knows the channel by its source's own
	// guide ID, not by where the lineup takes its programs from.
	srcEPG := s.sourceEPGID(r.Context(), v, ref.Item, e.EPGID)
	now := time.Now()
	if !prog.Stop.After(now) {
		httpapi.Error(w, http.StatusConflict, "programme_ended", "this program has ended")
		return
	}
	shared := d.set.Visibility != visibilityPrivate
	if d.set.Visibility == visibilityPerRecording && req.Shared != nil {
		shared = *req.Shared
	}
	if req.Series != "" {
		s.createSeries(w, r, d, v, ref, e, *prog, req, shared)
		return
	}
	// A sync must not see the recording before Reeltinee has it, and two
	// requests (on any server) mustn't both pass the checks below before
	// either schedules.
	unlock, err := s.lockDVR(r.Context())
	if err != nil {
		w.Header().Set("Retry-After", "5")
		httpapi.Error(w, http.StatusServiceUnavailable, "busy", "the DVR is busy; try again in a moment")
		s.log.Warn("DVR: scheduling refused", "err", err)
		return
	}
	defer unlock()
	// The same airing asked for twice is the one recording.
	if same, err := s.queryRecs(r.Context(), `WHERE r.source_id = ? AND r.channel_item = ? AND r.programme_start = ?
		AND r.state IN ('scheduled', 'recording')`, v.id, ref.Item, prog.Start.Unix()); err != nil {
		s.internalError(w, r, err)
		return
	} else if len(same) > 0 && d.sees(same[0].SourceID, same[0].ChannelItem, same[0].UserID, same[0].HouseholdID, same[0].Shared) {
		all, err := s.queryRecs(r.Context(), `WHERE r.source_id = ?`, v.id)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		j := s.recJSON(r.Context(), d, same[0], overlapping(all, same[0]), 0)
		httpapi.JSON(w, http.StatusOK, ScheduleResult{Recording: &j, Warnings: []DVRWarning{}})
		return
	}
	if ok := s.checkQuota(w, r, d); !ok {
		return
	}
	before, after := d.set.PaddingBeforeMin, d.set.PaddingAfterMin
	if req.PaddingBeforeMin != nil {
		before = *req.PaddingBeforeMin
	}
	if req.PaddingAfterMin != nil {
		after = *req.PaddingAfterMin
	}
	want := recRow{SourceID: v.id, Start: prog.Start.Add(-time.Duration(before) * time.Minute),
		Stop: prog.Stop.Add(time.Duration(after) * time.Minute), State: source.RecordingScheduled}
	all, err := s.queryRecs(r.Context(), `WHERE r.source_id = ?`, v.id)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	over := overlapping(all, want)
	if limit := concurrentLimit(d.set, v.loaded); limit > 0 && peakOverlap(over, want) >= limit {
		httpapi.Error(w, http.StatusConflict, "recording_conflict", fmt.Sprintf(
			"%d other recordings run at that time on this source (%s); it records at most %d at once",
			len(over), d.titlesOf(over), limit))
		return
	}
	ctx, cancel := sourceCtx(r)
	x := recRow{ID: newRecordingID(), SourceID: v.id, ChannelItem: ref.Item, UserID: d.a.userID,
		Shared: shared, Title: prog.Title, Subtitle: prog.Subtitle, Description: prog.Description, EPGID: srcEPG,
		ProgStart: prog.Start, ProgStop: prog.Stop, Start: want.Start, Stop: want.Stop, State: source.RecordingScheduled, CreatedAt: now,
		Owner: currentUser(r).Username, ProfileID: d.a.profileID}
	if err := s.scheduleRec(ctx, rec, &x, *prog); err != nil {
		cancel()
		s.recorderError(w, r, v.id, err)
		return
	}
	cancel()
	u := currentUser(r)
	s.log.Info("recording scheduled", "recording", x.ID, "upstream", x.UpstreamID, "source", v.id, "user", u.Username,
		"title", x.Title, "start", x.Start.UTC(), "stop", x.Stop.UTC(), "shared", shared)
	j := s.recJSON(r.Context(), d, x, over, 0)
	httpapi.JSON(w, http.StatusCreated, ScheduleResult{Recording: &j, Warnings: d.overlapWarnings(over)})
}

// titlesOf names the recordings in list the user sees; the rest, other
// users' private recordings, are only counted.
func (d *dvrView) titlesOf(list []recRow) string {
	var t []string
	hidden := 0
	for _, x := range list {
		if d.sees(x.SourceID, x.ChannelItem, x.UserID, x.HouseholdID, x.Shared) {
			t = append(t, x.Title)
		} else {
			hidden++
		}
	}
	switch {
	case hidden == 1:
		t = append(t, "1 private recording")
	case hidden > 1:
		t = append(t, fmt.Sprintf("%d private recordings", hidden))
	}
	return strings.Join(t, ", ")
}

// overlapWarnings warns of recordings at the same time, listing the IDs
// of those the user sees.
func (d *dvrView) overlapWarnings(over []recRow) []DVRWarning {
	if len(over) == 0 {
		return []DVRWarning{}
	}
	ids := []string{}
	for _, x := range over {
		if d.sees(x.SourceID, x.ChannelItem, x.UserID, x.HouseholdID, x.Shared) {
			ids = append(ids, x.ID)
		}
	}
	return []DVRWarning{{Code: "overlap", Recordings: ids, Message: fmt.Sprintf(
		"%d other recordings run at the same time (%s); each holds one of the provider's connections, which live TV may need",
		len(over), d.titlesOf(over))}}
}

// checkQuota answers 409 quota_exceeded when the user has used their
// quota; admins have none.
func (s *Service) checkQuota(w http.ResponseWriter, r *http.Request, d *dvrView) bool {
	if d.a.admin {
		return true
	}
	msg, err := s.overQuota(r.Context(), d.set, d.a.userID)
	if err != nil {
		s.internalError(w, r, err)
		return false
	}
	if msg != "" {
		httpapi.Error(w, http.StatusConflict, "quota_exceeded", msg)
		return false
	}
	return true
}

// overQuota says why user userID, not an admin, may schedule no more
// recordings under set's quotas, "" if they may.
func (s *Service) overQuota(ctx context.Context, set DVRSettings, userID string) (string, error) {
	if set.QuotaRecordings == 0 && set.QuotaGB == 0 {
		return "", nil
	}
	var n int
	var bytes int64
	if err := s.st.R.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM recordings WHERE user_id = ? AND state IN ('scheduled', 'recording')),
		(SELECT COALESCE(SUM(bytes), 0) FROM recordings WHERE user_id = ?)`, userID, userID).Scan(&n, &bytes); err != nil {
		return "", err
	}
	if q := set.QuotaRecordings; q > 0 && n >= q {
		return fmt.Sprintf("you have %d recordings scheduled, your limit", n), nil
	}
	if q := set.QuotaGB; q > 0 && bytes >= int64(q)*1e9 {
		return fmt.Sprintf("your recordings take %d GB or more, your limit", q), nil
	}
	return "", nil
}

func (s *Service) insertRec(ctx context.Context, x recRow) error {
	return insertRecWith(ctx, s.st.W, x)
}

func insertRecWith(ctx context.Context, db store.Execer, x recRow) error {
	var user, series, profile, household any
	if x.HouseholdID != "" {
		household = x.HouseholdID
	}
	if x.UserID != "" {
		user = x.UserID
	}
	if x.ProfileID != "" {
		profile = x.ProfileID
	}
	if x.SeriesID != "" {
		series = x.SeriesID
	}
	var fin any
	if !x.FinishedAt.IsZero() {
		fin = x.FinishedAt.Unix()
	}
	_, err := db.ExecContext(ctx, `INSERT INTO recordings (id, source_id, upstream_id, channel_item, user_id, household_id, profile_id, shared,
		series_id, title, subtitle, description, epg_id, programme_start, programme_stop, start, stop, state, bytes,
		finished_at, created_at) VALUES (?, ?, ?, ?, ?,
		COALESCE(?, (SELECT household_id FROM household_logins WHERE user_id = ?)),
		COALESCE(?, (SELECT default_profile_id FROM household_logins WHERE user_id = ?)),
		?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		x.ID, x.SourceID, x.UpstreamID, x.ChannelItem, user, household, user, profile, user, x.Shared, series, x.Title, x.Subtitle, x.Description,
		x.EPGID, x.ProgStart.Unix(), x.ProgStop.Unix(), x.Start.Unix(), x.Stop.Unix(), string(x.State), x.Bytes, fin,
		x.CreatedAt.Unix())
	return err
}

// createSeries makes a series rule for the program prog on channel e.
func (s *Service) createSeries(w http.ResponseWriter, r *http.Request, d *dvrView, v visible, ref source.Ref,
	e catalog.Entry, prog source.Programme, req ScheduleRequest, shared bool) {
	if req.Series != "all" && req.Series != "new" {
		badRequest(w, `series must be "all" or "new"`)
		return
	}
	if !d.set.Series {
		httpapi.Error(w, http.StatusForbidden, "series_forbidden", "this server records single airings only")
		return
	}
	sr, ok := s.recorderOf(v.loaded).(source.SeriesRecorder)
	if !ok || prog.Title == "" {
		httpapi.Error(w, http.StatusConflict, "not_recordable", "this source can't record series")
		return
	}
	srcEPG := s.sourceEPGID(r.Context(), v, ref.Item, e.EPGID)
	// A sync must not see the rule half made, and two requests for the same
	// series mustn't both add it at the recorder.
	unlock, err := s.lockDVR(r.Context())
	if err != nil {
		w.Header().Set("Retry-After", "5")
		httpapi.Error(w, http.StatusServiceUnavailable, "busy", "the DVR is busy; try again in a moment")
		s.log.Warn("DVR: creating a series rule refused", "err", err)
		return
	}
	release := unlock
	defer func() {
		if release != nil {
			release()
		}
	}()
	existing, err := s.querySeries(r.Context(), `WHERE x.source_id = ? AND x.channel_item = ? AND x.title = ?`,
		v.id, ref.Item, prog.Title)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if len(existing) > 0 {
		if x := existing[0]; !d.sees(x.SourceID, x.ChannelItem, x.UserID, x.HouseholdID, x.Shared) {
			// Another user's private rule: the recorder keeps one rule
			// per series, so it records already, but whose it is stays
			// theirs.
			httpapi.Error(w, http.StatusConflict, "series_exists", "this series is already being recorded for someone else")
			return
		}
		j := s.seriesJSON(r.Context(), d, existing[0])
		httpapi.JSON(w, http.StatusOK, ScheduleResult{Series: &j, Warnings: []DVRWarning{}})
		return
	}
	if ok := s.checkQuota(w, r, d); !ok {
		return
	}
	x := seriesRow{ID: newRecordingID(), SourceID: v.id, ChannelItem: ref.Item, EPGID: srcEPG, Title: prog.Title,
		NewOnly: req.Series == "new", Shared: shared, KeepLast: req.KeepLast, UserID: d.a.userID,
		Owner: currentUser(r).Username, CreatedAt: time.Now()}
	if _, err := s.st.W.ExecContext(r.Context(), `INSERT INTO recording_series (id, source_id, channel_item, epg_id, title,
		new_only, user_id, household_id, profile_id, shared, keep_last, created_at) VALUES (?, ?, ?, ?, ?, ?, ?,
		(SELECT household_id FROM household_logins WHERE user_id = ?), ?, ?, ?, ?)`,
		x.ID, x.SourceID, x.ChannelItem, x.EPGID, x.Title, x.NewOnly, x.UserID, x.UserID, d.a.profileID, x.Shared, x.KeepLast, x.CreatedAt.Unix()); err != nil {
		s.internalError(w, r, err)
		return
	}
	ctx, cancel := sourceCtx(r)
	err = sr.AddSeries(ctx, source.SeriesRule{ChannelID: ref.Item, EPGID: srcEPG, Title: prog.Title, NewOnly: x.NewOnly})
	cancel()
	if err != nil {
		_, _ = s.st.W.ExecContext(context.Background(), `DELETE FROM recording_series WHERE id = ?`, x.ID)
		s.recorderError(w, r, v.id, err)
		return
	}
	s.log.Info("series rule added", "series", x.ID, "source", v.id, "user", x.Owner, "title", x.Title, "new_only", x.NewOnly)
	// The sync takes the lock itself; the rule is complete now.
	release()
	release = nil
	// Adopt the airings the recorder scheduled for it.
	s.syncDVRHere(r.Context())
	j := s.seriesJSON(r.Context(), d, x)
	if list, err := s.querySeries(r.Context(), `WHERE x.id = ?`, x.ID); err == nil && len(list) > 0 {
		j = s.seriesJSON(r.Context(), d, list[0])
	}
	httpapi.JSON(w, http.StatusCreated, ScheduleResult{Series: &j, Warnings: []DVRWarning{}})
}

func (s *Service) seriesJSON(ctx context.Context, d *dvrView, x seriesRow) RecordingSeries {
	v := d.a.sources[x.SourceID]
	out := RecordingSeries{ID: x.ID, Channel: source.Ref{Source: x.SourceID, Item: x.ChannelItem}.String(), Source: brief(v),
		Title: x.Title, NewOnly: x.NewOnly, Shared: d.shared(x.Shared), Mine: x.UserID != "" && x.UserID == d.a.userID,
		CanDelete: d.mayDelete(x.UserID, x.HouseholdID), KeepLast: x.KeepLast, Recordings: x.Recordings, CreatedAt: x.CreatedAt.UTC()}
	if x.UserID != "" {
		out.Owner = &UserBrief{ID: x.UserID, Username: x.Owner}
	}
	if e, err := s.cat.Get(ctx, d.a.catalog, catalog.ItemKey{SourceID: v.id, ViewKey: v.scope.ViewKey, ItemID: x.ChannelItem}); err == nil {
		out.ChannelName = e.Title
	}
	if _, problem, err := s.seriesChannel(ctx, x); err == nil {
		out.Problem = problem
	}
	return out
}

func (s *Service) listSeries(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dvrViewOf(w, r)
	if !ok {
		return
	}
	list, err := s.querySeries(r.Context(), `ORDER BY x.title, x.id`)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := RecordingSeriesList{Series: []RecordingSeries{}}
	for _, x := range list {
		if d.sees(x.SourceID, x.ChannelItem, x.UserID, x.HouseholdID, x.Shared) {
			out.Series = append(out.Series, s.seriesJSON(r.Context(), d, x))
		}
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// deleteSeries is DELETE /api/v1/recording-series/{id}: the rule goes, and
// the recorder drops its upcoming airings; finished ones stay.
func (s *Service) deleteSeries(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dvrViewOf(w, r)
	if !ok {
		return
	}
	unlock, err := s.lockDVR(r.Context())
	if err != nil {
		httpapi.Error(w, http.StatusServiceUnavailable, "busy", "the DVR is busy; try again in a moment")
		return
	}
	defer unlock()
	list, err := s.querySeries(r.Context(), `WHERE x.id = ?`, r.PathValue("id"))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if len(list) == 0 || !d.sees(list[0].SourceID, list[0].ChannelItem, list[0].UserID, list[0].HouseholdID, list[0].Shared) {
		notFound(w)
		return
	}
	x := list[0]
	if !d.mayDelete(x.UserID, x.HouseholdID) {
		httpapi.Error(w, http.StatusForbidden, "forbidden", "only whoever made this series rule, or an admin, can remove it")
		return
	}
	if l := s.reg.get(x.SourceID); l != nil {
		if sr, ok := s.recorderOf(l).(source.SeriesRecorder); ok {
			ctx, cancel := sourceCtx(r)
			err := sr.RemoveSeries(ctx, source.SeriesRule{ChannelID: x.ChannelItem, EPGID: x.EPGID, Title: x.Title, NewOnly: x.NewOnly})
			cancel()
			if err != nil {
				s.recorderError(w, r, x.SourceID, err)
				return
			}
		}
	}
	if err := s.cancelSeries(r.Context(), x.ID); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.log.Info("series rule removed", "series", x.ID, "by", currentUser(r).Username, "title", x.Title)
	s.pokeDVR()
	w.WriteHeader(http.StatusNoContent)
}

// deleteRecording is DELETE /api/v1/recordings/{id}: it cancels a
// scheduled recording, stops a running one, or deletes a finished one and
// its file.
func (s *Service) deleteRecording(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dvrViewOf(w, r)
	if !ok {
		return
	}
	x, ok := s.prepareDeletion(w, r, d)
	if !ok {
		return
	}
	if err := s.removeRec(r.Context(), x); err != nil {
		s.recorderError(w, r, x.SourceID, err)
		return
	}
	s.log.Info("recording deleted", "recording", x.ID, "by", currentUser(r).Username, "title", x.Title, "state", x.State)
	w.WriteHeader(http.StatusNoContent)
}

// Commit the cancellation under the scheduling lock, then let other
// requests proceed while we stop the recorder and delete its files.
func (s *Service) prepareDeletion(w http.ResponseWriter, r *http.Request, d *dvrView) (recRow, bool) {
	unlock, err := s.lockDVR(r.Context())
	if err != nil {
		httpapi.Error(w, http.StatusServiceUnavailable, "busy", "the DVR is busy; try again in a moment")
		return recRow{}, false
	}
	defer unlock()
	x, ok := s.recFor(w, r, d)
	if !ok {
		return recRow{}, false
	}
	if !d.mayDelete(x.UserID, x.HouseholdID) {
		httpapi.Error(w, http.StatusForbidden, "forbidden", "only whoever recorded this, or an admin, can delete it")
		return recRow{}, false
	}
	// ?only=scheduled (the agent API's cancel): only an airing that hasn't
	// started, as the recorder itself says now, never something recorded.
	if r.URL.Query().Get("only") == "scheduled" {
		if err := s.stillScheduled(r.Context(), x); err != nil {
			if errors.Is(err, errStarted) {
				httpapi.Error(w, http.StatusConflict, "recording_started", err.Error())
			} else {
				s.recorderError(w, r, x.SourceID, err)
			}
			return recRow{}, false
		}
	}
	// Retention also calls removeRec. Only a member's cancellation is
	// an exception to the rule. Persist it before the recorder forgets the job.
	if x.SeriesID != "" && recorder.IsNative(x.UpstreamID) && x.ProgStop.After(time.Now()) {
		if _, err := s.st.W.ExecContext(r.Context(), `INSERT INTO series_skips (series_id,programme_start,programme_stop)
			VALUES (?, ?, ?) ON CONFLICT (series_id, programme_start) DO NOTHING`, x.SeriesID, x.ProgStart.Unix(), x.ProgStop.Unix()); err != nil {
			s.internalError(w, r, err)
			return recRow{}, false
		}
	}
	return x, true
}

// stopRecording is POST /api/v1/recordings/{id}/stop: it ends a recording
// in progress now and keeps what was recorded, which then plays like any
// finished recording ("stopped"). Who may delete a recording may stop it.
func (s *Service) stopRecording(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dvrViewOf(w, r)
	if !ok {
		return
	}
	x, ok := s.recFor(w, r, d)
	if !ok {
		return
	}
	if !d.mayDelete(x.UserID, x.HouseholdID) {
		httpapi.Error(w, http.StatusForbidden, "forbidden", "only whoever recorded this, or an admin, can stop it")
		return
	}
	if x.State != source.RecordingActive {
		httpapi.Error(w, http.StatusConflict, "not_recording", "the recording isn't in progress")
		return
	}
	rec := s.recorderOf(s.reg.get(x.SourceID))
	if rec == nil {
		s.recorderError(w, r, x.SourceID, errNoRecorder)
		return
	}
	st, ok := rec.(source.RecordingStopper)
	if !ok {
		st = noStopper{}
	}
	rctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	err := st.StopRecording(rctx, x.UpstreamID)
	cancel()
	switch {
	case errors.Is(err, source.ErrNotRecording):
		httpapi.Error(w, http.StatusConflict, "not_recording", "the recording isn't in progress")
		return
	case errors.Is(err, source.ErrNotFound):
		s.pokeDVR() // the recorder lost it: the next sync settles the row
		httpapi.Error(w, http.StatusNotFound, "not_found", "recording not found")
		return
	case errors.Is(err, errNoStop):
		httpapi.Error(w, http.StatusConflict, "stop_unsupported", "this recorder can't stop a recording early; delete it instead")
		return
	case err != nil:
		s.recorderError(w, r, x.SourceID, err)
		return
	}
	s.log.Info("recording stopped", "recording", x.ID, "by", currentUser(r).Username, "title", x.Title)
	s.syncDVRHere(r.Context())
	list, err := s.queryRecs(r.Context(), `WHERE r.id = ?`, x.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if len(list) > 0 {
		x = list[0]
	}
	keeps, err := s.keepLasts(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, s.recJSON(r.Context(), d, x, nil, keeps[x.SeriesID]))
}

// errNoStop: the recording's recorder can't stop one early.
var errNoStop = errors.New("the recorder can't stop a recording early")

// noStopper stands in for a recorder without StopRecording.
type noStopper struct{}

func (noStopper) StopRecording(context.Context, string) error { return errNoStop }

// errStarted: a cancel that may only touch scheduled recordings found one
// that has started, or is about to.
var errStarted = errors.New("the recording has started or is about to; only one that hasn't can be canceled this way")

// cancelMargin is how far ahead a recording must start to be canceled
// with ?only=scheduled, so nothing begins between the check and the delete.
const cancelMargin = 2 * time.Minute

// stillScheduled asks x's recorder whether x is still scheduled and starts
// more than cancelMargin from now: errStarted if not, and our row's state
// can lag the recorder's, so it is never trusted alone.
func (s *Service) stillScheduled(ctx context.Context, x recRow) error {
	if x.State != source.RecordingScheduled || !x.Start.After(time.Now().Add(cancelMargin)) {
		return errStarted
	}
	rec := s.recorderOf(s.reg.get(x.SourceID))
	if rec == nil {
		return errNoRecorder
	}
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	list, err := rec.Recordings(rctx)
	if err != nil {
		return err
	}
	for _, u := range list {
		if u.ID == x.UpstreamID {
			if u.State != source.RecordingScheduled || !u.Start.After(time.Now().Add(cancelMargin)) {
				return errStarted
			}
			return nil
		}
	}
	return errStarted // the recorder no longer has it as scheduled
}

// errNoRecorder: a recording's source can't record any more (removed,
// disabled, its key taken away), so it can't be deleted there.
var errNoRecorder = fmt.Errorf("the recording's source can't record now: %w", source.ErrUnavailable)

// removeRec deletes x at its recorder (gone already is fine), then in
// Reeltinee, with the watch state of it.
func (s *Service) removeRec(ctx context.Context, x recRow) error {
	rec := s.recorderOf(s.reg.get(x.SourceID))
	if rec == nil {
		return errNoRecorder
	}
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err := rec.DeleteRecording(rctx, x.UpstreamID)
	cancel()
	if err != nil && !errors.Is(err, source.ErrNotFound) {
		return err
	}
	return s.forgetRec(ctx, x)
}

// forgetRec deletes x's row and watch state.
func (s *Service) forgetRec(ctx context.Context, x recRow) error {
	if _, err := s.st.W.ExecContext(ctx, `DELETE FROM recordings WHERE id = ?`, x.ID); err != nil {
		return err
	}
	_, err := s.st.W.ExecContext(ctx, `DELETE FROM watch_state WHERE source_id = ? AND item_id = ?`,
		x.SourceID, source.RecordingItem(x.UpstreamID))
	// Its plays end.
	s.Recheck()
	return err
}

// recordingByItem is the row a recording ref names, if the user sees it.
func (s *Service) recordingByItem(ctx context.Context, d *dvrView, ref source.Ref) (recRow, bool, error) {
	up, ok := source.RecordingID(ref.Item)
	if !ok {
		return recRow{}, false, nil
	}
	list, err := s.queryRecs(ctx, `WHERE r.source_id = ? AND r.upstream_id = ?`, ref.Source, up)
	if err != nil || len(list) == 0 {
		return recRow{}, false, err
	}
	x := list[0]
	return x, d.sees(x.SourceID, x.ChannelItem, x.UserID, x.HouseholdID, x.Shared), nil
}

// recordingStillSeen reports, for the recheck of a playing ticket,
// whether a recording ref is still there and seen by the user whose
// access a is (DVR visibility may have changed, or the recording been
// deleted); any other ref, and a store error, count as seen.
func (s *Service) recordingStillSeen(ctx context.Context, a *access, ref source.Ref) bool {
	if _, isRec := source.RecordingID(ref.Item); !isRec {
		return true
	}
	d, err := s.dvrViewFor(ctx, a)
	if err != nil {
		return true
	}
	up, _ := source.RecordingID(ref.Item)
	list, err := s.queryRecs(ctx, `WHERE r.source_id = ? AND r.upstream_id = ?`, ref.Source, up)
	if err != nil {
		return true
	}
	return len(list) > 0 && d.sees(list[0].SourceID, list[0].ChannelItem, list[0].UserID, list[0].HouseholdID, list[0].Shared)
}

// recordingStream opens the recording a play request names. isRec is
// false for any other item; ok false when it has answered (404 for a
// recording the user doesn't see or that has nothing to play).
func (s *Service) recordingStream(w http.ResponseWriter, r *http.Request, a *access, ref source.Ref, v visible) (stream source.Stream, isRec, ok bool) {
	if _, isRec = source.RecordingID(ref.Item); !isRec {
		return stream, false, true
	}
	d, err := s.dvrViewFor(r.Context(), a)
	if err != nil {
		s.internalError(w, r, err)
		return stream, true, false
	}
	x, sees, err := s.recordingByItem(r.Context(), d, ref)
	if err != nil {
		s.internalError(w, r, err)
		return stream, true, false
	}
	rec := s.recorderOf(v.loaded)
	if !sees || !watchable(x) || rec == nil {
		notFound(w)
		return stream, true, false
	}
	ctx, cancel := sourceCtx(r)
	defer cancel()
	if stream, err = rec.OpenRecording(ctx, x.UpstreamID); err != nil {
		s.sourceError(w, r, v, err)
		return stream, true, false
	}
	return stream, true, true
}

// recordingItem describes a recording ref as an item (kind "recording"),
// for GET /api/v1/items/{ref} and home rows; ok is false if the user
// doesn't see it.
func (s *Service) recordingItem(ctx context.Context, a *access, ref source.Ref) (Detail, bool, error) {
	d, err := s.dvrViewFor(ctx, a)
	if err != nil {
		return Detail{}, false, err
	}
	x, sees, err := s.recordingByItem(ctx, d, ref)
	if err != nil || !sees || !watchable(x) {
		return Detail{}, false, err
	}
	v := a.sources[x.SourceID]
	title := x.Title
	if title == "" {
		title = "Recording"
	}
	out := Detail{Item: Item{Ref: ref.String(), Kind: "recording", Title: title, Source: brief(v)},
		Overview: x.Description, RuntimeSeconds: int64(x.Stop.Sub(x.Start) / time.Second)}
	if x.Subtitle != "" {
		out.Overview = strings.TrimSpace(x.Subtitle + "\n\n" + x.Description)
	}
	added := x.ProgStart.UTC()
	out.Added = &added
	if e, err := s.cat.Get(ctx, a.catalog, catalog.ItemKey{SourceID: v.id, ViewKey: v.scope.ViewKey, ItemID: x.ChannelItem}); err == nil {
		out.Image = s.img.path(v.id, e.Image)
		out.Parent = source.Ref{Source: v.id, Item: x.ChannelItem}.String()
	}
	if p, err := s.watch.Get(ctx, a.profileID, ref); err == nil {
		out.ResumeSeconds, out.Played = int64(p.At/time.Second), p.Played
	}
	return out, true, nil
}

// recordingDetail is GET /api/v1/items/{ref} for a recording ref.
func (s *Service) recordingDetail(w http.ResponseWriter, r *http.Request, a *access, ref source.Ref) {
	out, ok, err := s.recordingItem(r.Context(), a, ref)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !ok {
		notFound(w)
		return
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// recordingsRow is the home row of finished recordings the user sees,
// newest first; empty while the DVR is off.
func (s *Service) recordingsRow(ctx context.Context, a *access) ([]HomeItem, error) {
	d, err := s.dvrViewFor(ctx, a)
	if err != nil || !d.active {
		return []HomeItem{}, err
	}
	list, err := s.homeRecordings(ctx, d)
	if err != nil {
		return nil, err
	}
	info := s.recordingInfo(ctx, a, list)
	out := []HomeItem{}
	for _, x := range list {
		ref := x.recordingRef()
		title := x.Title
		if title == "" {
			title = "Recording"
		}
		added := x.ProgStart.UTC()
		item := Item{Ref: ref.String(), Kind: "recording", Title: title, Source: brief(a.sources[x.SourceID]), Added: &added}
		if e, ok := info.channels[x.channelKey(a)]; ok {
			item.Image = s.img.path(x.SourceID, e.Image)
			item.Parent = source.Ref{Source: x.SourceID, Item: x.ChannelItem}.String()
		}
		p := info.positions[ref]
		out = append(out, HomeItem{Item: item, PositionMs: p.At.Milliseconds(), DurationMs: p.Duration.Milliseconds()})
	}
	return out, nil
}

// recAiring names a program on a channel.
type recAiring struct {
	source, channel string
	start           int64
}

// seriesKey is what a series rule matches: its channel, by the source's
// own item ID, and the program's exact title. Never the channel's guide
// ID, which a source can change under the same channel: Dispatcharr's
// Xtream output sends the channel's number as epg_channel_id, so a
// renumber there gives the channel a new guide ID.
type seriesKey struct{ source, channel, title string }

// guideMarks are the recordings and series rules the user sees, to mark
// the guide's programs with; nil when the DVR is off.
type guideMarks struct {
	recs   map[recAiring]ProgrammeRecording
	series map[seriesKey]string
	skips  map[seriesAiring]bool
	view   *dvrView
}

func (s *Service) guideMarksFor(ctx context.Context, a *access, from, to time.Time) (*guideMarks, error) {
	return s.guideMarksWhere(ctx, a, from, to, "", "")
}

// channelMarksFor is guideMarksFor for one channel, item of source sourceID:
// only its recordings and series rules are read.
func (s *Service) channelMarksFor(ctx context.Context, a *access, from, to time.Time, sourceID, item string) (*guideMarks, error) {
	return s.guideMarksWhere(ctx, a, from, to, sourceID, item)
}

func (s *Service) guideMarksWhere(ctx context.Context, a *access, from, to time.Time, sourceID, item string) (*guideMarks, error) {
	d, err := s.dvrViewFor(ctx, a)
	if err != nil || !d.active {
		return nil, err
	}
	g := &guideMarks{recs: map[recAiring]ProgrammeRecording{}, series: map[seriesKey]string{}, view: d}
	recWhere, recArgs := `WHERE r.programme_start < ? AND r.programme_stop > ? AND r.state != 'failed'`, []any{to.Unix(), from.Unix()}
	seriesWhere, seriesArgs := ``, []any(nil)
	if sourceID != "" {
		recWhere += ` AND r.source_id = ? AND r.channel_item = ?`
		recArgs = append(recArgs, sourceID, item)
		seriesWhere, seriesArgs = `WHERE x.source_id = ? AND x.channel_item = ?`, []any{sourceID, item}
	}
	list, err := s.queryRecs(ctx, recWhere, recArgs...)
	if err != nil {
		return nil, err
	}
	for _, x := range list {
		if d.sees(x.SourceID, x.ChannelItem, x.UserID, x.HouseholdID, x.Shared) {
			g.recs[recAiring{x.SourceID, x.ChannelItem, x.ProgStart.Unix()}] = ProgrammeRecording{ID: x.ID, State: string(x.State), Series: x.SeriesID}
		}
	}
	series, err := s.querySeries(ctx, seriesWhere, seriesArgs...)
	if err != nil {
		return nil, err
	}
	for _, x := range series {
		if d.sees(x.SourceID, x.ChannelItem, x.UserID, x.HouseholdID, x.Shared) {
			g.series[seriesKey{x.SourceID, x.ChannelItem, x.Title}] = x.ID
		}
	}
	if len(g.series) > 0 {
		g.skips, err = s.seriesSkips(ctx, from, to)
		if err != nil {
			return nil, err
		}
	}
	return g, nil
}

// mark is the recording of program p on channel item of source v.
func (g *guideMarks) mark(v visible, item string, p source.Programme, now time.Time) *ProgrammeRecording {
	if g == nil {
		return nil
	}
	if m, ok := g.recs[recAiring{v.id, item, p.Start.Unix()}]; ok {
		return &m
	}
	if id, ok := g.series[seriesKey{v.id, item, p.Title}]; ok && p.Stop.After(now) && !g.skips[seriesAiring{id, p.Start.Unix()}] {
		return &ProgrammeRecording{State: "series", Series: id}
	}
	return nil
}

// recordable is whether the user may record v's channels.
func (g *guideMarks) recordable(v visible) bool { return g != nil && g.view.recordable(v) }

// sourceEPGID is the channel's guide ID as its source sends it, which a
// recorder at the source (Dispatcharr) matches rules by, rather than the
// lineup's effective one (lineup.GuideKey), which may name another guide.
func (s *Service) sourceEPGID(ctx context.Context, v visible, item, effective string) string {
	var epg string
	err := s.st.R.QueryRowContext(ctx, `SELECT epg_id FROM catalog_channel_src WHERE source_id = ? AND view_key = ? AND item_id = ?`,
		v.id, v.scope.ViewKey, item).Scan(&epg)
	if err != nil {
		return lineup.SourceEPGID(effective)
	}
	return epg
}

// scheduleRec links a native capture in its own transaction. Only a
// separate recorder needs compensation if the local insert fails.
func (s *Service) scheduleRec(ctx context.Context, rec source.Recorder, x *recRow, prog source.Programme) error {
	req := source.RecordRequest{ChannelID: x.ChannelItem, Start: x.Start, Stop: x.Stop, Programme: prog}
	if m, ok := rec.(*mixedRecorder); ok {
		_, err := m.native.ScheduleWith(ctx, req, func(tx *sql.Tx, got source.Recording) error {
			x.UpstreamID, x.Start, x.Stop, x.State = got.ID, got.Start, got.Stop, got.State
			return insertRecWith(ctx, tx, *x)
		})
		return err
	}
	got, err := rec.Schedule(ctx, req)
	if err != nil {
		return err
	}
	x.UpstreamID, x.State = got.ID, got.State
	// The recorder's times win: it starts a recording of a program on
	// now at once.
	if !got.Start.IsZero() && !got.Stop.IsZero() {
		x.Start, x.Stop = got.Start, got.Stop
	}
	if x.State == "" {
		x.State = source.RecordingScheduled
	}
	if err := s.insertRec(ctx, *x); err != nil {
		dctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = rec.DeleteRecording(dctx, got.ID)
		return err
	}
	return nil
}

// cancelSeries races with the recorder claiming a job. Delete only jobs
// still scheduled at the point of removal. They have no files or progress.
func (s *Service) cancelSeries(ctx context.Context, id string) error {
	return s.st.Tx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `DELETE FROM native_recordings WHERE state='scheduled' AND id IN
			(SELECT upstream_id FROM recordings WHERE series_id = ?) RETURNING id`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		var canceled []string
		for rows.Next() {
			var up string
			if err := rows.Scan(&up); err != nil {
				return err
			}
			canceled = append(canceled, up)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, up := range canceled {
			if _, err := tx.ExecContext(ctx, `DELETE FROM recordings WHERE series_id = ? AND upstream_id = ?`, id, up); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM recording_series WHERE id = ?`, id)
		return err
	})
}

type seriesAiring struct {
	series string
	start  int64
}

func (s *Service) seriesSkips(ctx context.Context, from, to time.Time) (map[seriesAiring]bool, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT series_id, programme_start FROM series_skips
		WHERE programme_stop > ? AND programme_start < ?`, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[seriesAiring]bool{}
	for rows.Next() {
		var k seriesAiring
		if err := rows.Scan(&k.series, &k.start); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}
