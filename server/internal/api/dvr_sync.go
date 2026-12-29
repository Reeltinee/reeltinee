package api

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/recorder"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Following the recorders, and retention.
//
// Reeltinee, not the recorder, deletes expired recordings: Dispatcharr has no
// retention of its own (its DVR settings are paths, offsets and comskip,
// nothing that deletes), and only Reeltinee knows the per-user, per-series and
// size rules of the DVR settings. The sweep runs in the server, every
// minute and after every settings change, so it does not depend on any
// client being open; it deletes in the recorder first and forgets the
// recording only once that worked (or the recorder no longer has it), so a
// recorder that is down is retried at the next sweep instead of leaving a
// file nobody can see. Retention counts from finished_at, when Reeltinee first
// saw the recording end (Dispatcharr's own ended_at is a local time with
// no zone, which can't be read reliably).
//
// While the DVR is off, Reeltinee leaves the recorders alone: nothing is
// synced and nothing expires.

// dvrSyncEvery is how often Reeltinee syncs with the recorders; a list asked
// for when the last sync is older than dvrStale syncs first.
const (
	dvrSyncEvery = time.Minute
	dvrStale     = 20 * time.Second
	// dvrFailedKeep is how long a failed recording is listed (it has
	// nothing to play), whatever the retention.
	dvrFailedKeep = 24 * time.Hour
)

// dvrState orders syncs and changes to the recordings.
type dvrState struct {
	// mu is held over a sync, and over scheduling one recording at the
	// recorder and recording it in Reeltinee, so a sync never sees one half
	// done.
	mu   sync.Mutex
	last time.Time
	wake chan struct{}
	// problems are the series rules Reeltinee's recorder couldn't follow
	// at the last sync, by ID: seriesChannel's problem, logged once.
	problems map[string]string
}

// poke has the DVR loop sync and sweep now.
func (d *dvrState) poke() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// RunDVR syncs with the recorders and applies retention until ctx ends.
func (s *Service) RunDVR(ctx context.Context) {
	tick := time.NewTicker(dvrSyncEvery)
	defer tick.Stop()
	for {
		s.syncDVRNow(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.dvr.wake:
		}
	}
}

// dvrLockKey is the advisory lock servers sharing a database hold over a
// DVR sync and over scheduling a recording ("ReelDVR!").
const dvrLockKey = 0x5265656c44565221

// lockDVR holds s.dvr.mu and, with servers sharing a Postgres database,
// the DVR's advisory lock, so the leader's sync never sees a recording
// another server is halfway through scheduling. It returns the unlock, or
// an error, holding nothing, when the shared lock can't be had: going ahead
// without it could let a sync forget a recording being scheduled.
func (s *Service) lockDVR(ctx context.Context) (func(), error) {
	s.dvr.mu.Lock()
	if !s.cluster.Shared() {
		return s.dvr.mu.Unlock, nil
	}
	conn, err := s.st.C.Conn(ctx)
	if err == nil {
		if _, err = conn.ExecContext(ctx, `SELECT pg_advisory_lock(?)`, int64(dvrLockKey)); err != nil {
			conn.Raw(func(any) error { return driver.ErrBadConn }) // in case the lock was taken
			conn.Close()
		}
	}
	if err != nil {
		s.dvr.mu.Unlock()
		return nil, fmt.Errorf("the DVR's shared lock: %w", err)
	}
	return func() {
		uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.ExecContext(uctx, `SELECT pg_advisory_unlock(?)`, int64(dvrLockKey)); err != nil {
			// Dropping the connection frees the lock.
			conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		conn.Close()
		s.dvr.mu.Unlock()
	}, nil
}

// pokeDVR has the leading server's DVR loop sync and sweep now.
func (s *Service) pokeDVR() {
	s.dvr.poke()
	s.cluster.Wake(wakeDVR, "")
}

// syncDVRHere syncs now when this server leads, and otherwise wakes the
// one that does.
func (s *Service) syncDVRHere(ctx context.Context) {
	if s.leads() {
		s.syncDVRNow(ctx)
	} else {
		s.pokeDVR()
	}
}

// syncDVRIfStale syncs when the last sync is older than dvrStale, for a
// list to show the recorder's latest. Only the leading server syncs; the
// others read what it wrote.
func (s *Service) syncDVRIfStale(ctx context.Context) {
	if !s.leads() {
		return
	}
	s.dvr.mu.Lock()
	stale := time.Since(s.dvr.last) > dvrStale
	s.dvr.mu.Unlock()
	if stale {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		s.syncDVRNow(ctx)
	}
}

// syncDVRNow syncs with every recorder and applies retention; failures are
// logged and retried at the next sync.
func (s *Service) syncDVRNow(ctx context.Context) {
	unlock, err := s.lockDVR(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("DVR sync skipped; retried at the next", "err", err)
		}
		return
	}
	defer unlock()
	if err := s.syncDVR(ctx); err != nil && ctx.Err() == nil {
		s.log.Warn("DVR sync failed", "err", redactText(err.Error()))
	}
}

// syncDVR does syncDVRNow's work; s.dvr.mu is held.
func (s *Service) syncDVR(ctx context.Context) error {
	set, err := s.dvrSettings(ctx)
	if err != nil || !set.Enabled {
		return err
	}
	now := time.Now()
	if _, err := s.st.W.ExecContext(ctx, `DELETE FROM series_skips WHERE programme_stop <= ?`, now.Unix()); err != nil {
		return err
	}
	synced := map[string]bool{}
	for _, l := range s.recorders() {
		if err := s.syncRecorder(ctx, set, l, now); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.log.Warn("DVR sync: recorder unavailable", "source", l.id, "err", redactText(err.Error()))
			continue
		}
		synced[l.id] = true
	}
	s.dvr.last = now
	return s.applyRetention(ctx, set, synced, now)
}

// syncRecorder brings the recordings of l's recorder up to date.
func (s *Service) syncRecorder(ctx context.Context, set DVRSettings, l *loaded, now time.Time) error {
	rec := s.recorderOf(l)
	if m, ok := rec.(*mixedRecorder); ok {
		if err := s.scheduleNativeSeries(ctx, set, l, m, now); err != nil {
			return err
		}
	}
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	ups, err := rec.Recordings(rctx)
	cancel()
	var down *legacyDown
	partial := errors.As(err, &down)
	if partial {
		s.log.Warn("DVR sync: Dispatcharr unavailable; syncing Reeltinee's recordings only", "source", l.id,
			"err", redactText(err.Error()))
	} else if err != nil {
		return err
	}
	rows, err := s.queryRecs(ctx, `WHERE r.source_id = ?`, l.id)
	if err != nil {
		return err
	}
	byUp := make(map[string]recRow, len(rows))
	for _, x := range rows {
		byUp[x.UpstreamID] = x
	}
	series, err := s.querySeries(ctx, `WHERE x.source_id = ?`, l.id)
	if err != nil {
		return err
	}
	bySeries := map[seriesKey]seriesRow{}
	for _, x := range series {
		bySeries[seriesKey{l.id, x.ChannelItem, x.Title}] = x
	}
	seen := map[string]bool{}
	for _, u := range ups {
		seen[u.ID] = true
		x, ok := byUp[u.ID]
		if !ok {
			// By channel, not by the airing's guide ID: Dispatcharr's
			// guide ID for it needn't be the source's (see seriesKey).
			sr, ok := bySeries[seriesKey{l.id, u.ChannelID, u.Title}]
			if !ok || u.ChannelID == "" || u.Title == "" {
				// Not Reeltinee's: made in the recorder's own UI.
				continue
			}
			if err := s.adoptRec(ctx, l, sr, u, now); err != nil {
				return err
			}
			continue
		}
		if err := s.updateRec(ctx, x, u, now); err != nil {
			return err
		}
		if x.ComskipAt.IsZero() && u.State == source.RecordingCompleted && set.CommercialSkip == commercialSkipRecorder {
			s.skipCommercials(ctx, l, x, now)
		}
	}
	// Deleted in the recorder: forget them here.
	for _, x := range rows {
		native := recorder.IsNative(x.UpstreamID)
		if !seen[x.UpstreamID] && !(partial && !native) && !(native && s.native == nil) {
			// (With Reeltinee's recorder off, its recordings are kept: only
			// it could delete their objects, once it is back.)
			s.log.Info("recording gone from the recorder", "recording", x.ID, "source", l.id, "title", x.Title)
			if err := s.forgetRec(ctx, x); err != nil {
				return err
			}
		}
	}
	return nil
}

// adoptRec records in Reeltinee a recording series rule sr made.
func (s *Service) adoptRec(ctx context.Context, l *loaded, sr seriesRow, u source.Recording, now time.Time) error {
	x := recRow{ID: newRecordingID(), SourceID: l.id, UpstreamID: u.ID, ChannelItem: u.ChannelID, UserID: sr.UserID,
		ProfileID: sr.ProfileID, HouseholdID: sr.HouseholdID, Shared: sr.Shared, SeriesID: sr.ID, Title: u.Title, Subtitle: u.Subtitle, Description: u.Description,
		EPGID: u.EPGID, ProgStart: u.ProgrammeStart, ProgStop: u.Stop, Start: u.Start, Stop: u.Stop, State: u.State,
		Bytes: u.Bytes, CreatedAt: now}
	if x.ProgStart.IsZero() {
		x.ProgStart = u.Start
	}
	if x.State == "" {
		x.State = source.RecordingScheduled
	}
	if x.State.Ended() {
		x.FinishedAt = minTime(now, u.Stop)
	}
	s.log.Info("series recording adopted", "recording", x.ID, "upstream", u.ID, "series", sr.ID, "title", x.Title,
		"start", x.Start.UTC())
	return s.insertRec(ctx, x)
}

func minTime(a, b time.Time) time.Time {
	if b.IsZero() || a.Before(b) {
		return a
	}
	return b
}

// updateRec brings x up to date with u.
func (s *Service) updateRec(ctx context.Context, x recRow, u source.Recording, now time.Time) error {
	state, start, stop, bytes, fin := u.State, x.Start, x.Stop, x.Bytes, x.FinishedAt
	if state == "" {
		state = x.State
	}
	if !u.Start.IsZero() && !u.Stop.IsZero() {
		start, stop = u.Start, u.Stop
	}
	if u.Bytes > 0 {
		bytes = u.Bytes
	}
	if fin.IsZero() && state.Ended() {
		fin = minTime(now, stop)
	}
	if state == x.State && start.Equal(x.Start) && stop.Equal(x.Stop) && bytes == x.Bytes && fin.Equal(x.FinishedAt) {
		return nil
	}
	if state != x.State {
		s.log.Info("recording state", "recording", x.ID, "title", x.Title, "from", x.State, "to", state)
	}
	var finAt any
	if !fin.IsZero() {
		finAt = fin.Unix()
	}
	_, err := s.st.W.ExecContext(ctx, `UPDATE recordings SET state = ?, start = ?, stop = ?, bytes = ?, finished_at = ?
		WHERE id = ?`, string(state), start.Unix(), stop.Unix(), bytes, finAt, x.ID)
	if err == nil && x.FinishedAt.IsZero() && !fin.IsZero() {
		s.notifyRecording(ctx, x, state)
	}
	return err
}

// skipCommercials asks l's recorder to find the commercials in x, once.
func (s *Service) skipCommercials(ctx context.Context, l *loaded, x recRow, now time.Time) {
	cs, ok := s.recorderOf(l).(source.CommercialSkipper)
	if !ok {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err := cs.SkipCommercials(rctx, x.UpstreamID)
	cancel()
	if err != nil && !errors.Is(err, source.ErrNotFound) {
		s.log.Warn("commercial skip request failed; retrying at the next sync", "recording", x.ID, "err", redactText(err.Error()))
		return
	}
	if _, err := s.st.W.ExecContext(ctx, `UPDATE recordings SET comskip_at = ? WHERE id = ?`, now.Unix(), x.ID); err != nil {
		s.log.Warn("recording comskip_at", "recording", x.ID, "err", err)
	}
}

// applyRetention deletes what the settings no longer keep, on the
// recorders synced: failed recordings a day after they ended; a series'
// finished episodes beyond its keep_last; other finished recordings
// retention_days after they finished; then, while the finished ones take
// more than retention_gb, the oldest airings first.
func (s *Service) applyRetention(ctx context.Context, set DVRSettings, synced map[string]bool, now time.Time) error {
	rows, err := s.queryRecs(ctx, `WHERE r.finished_at IS NOT NULL ORDER BY r.programme_start, r.id`)
	if err != nil {
		return err
	}
	keeps, err := s.keepLasts(ctx)
	if err != nil {
		return err
	}
	// Newest first within each series with a keep_last.
	kept := map[string]int{}
	expired := map[string]string{}
	for i := len(rows) - 1; i >= 0; i-- {
		x := rows[i]
		switch {
		case x.State == source.RecordingFailed:
			if now.Sub(x.FinishedAt) > dvrFailedKeep {
				expired[x.ID] = "failed"
			}
		case keeps[x.SeriesID] > 0:
			if kept[x.SeriesID]++; kept[x.SeriesID] > keeps[x.SeriesID] {
				expired[x.ID] = "series keep_last"
			}
		default:
			if e := expires(set, x, 0); !e.IsZero() && now.After(e) {
				expired[x.ID] = "retention days"
			}
		}
	}
	if set.RetentionGB > 0 {
		var total int64
		for _, x := range rows {
			if expired[x.ID] == "" {
				total += x.Bytes
			}
		}
		for _, x := range rows {
			if total <= int64(set.RetentionGB)*1e9 {
				break
			}
			if expired[x.ID] == "" && x.State.Finished() {
				expired[x.ID] = "retention size"
				total -= x.Bytes
			}
		}
	}
	for _, x := range rows {
		why := expired[x.ID]
		if why == "" || !synced[x.SourceID] {
			continue
		}
		if err := s.removeRec(ctx, x); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.log.Warn("expired recording not deleted; retrying at the next sync", "recording", x.ID, "err", redactText(err.Error()))
			continue
		}
		s.log.Info("recording expired", "recording", x.ID, "title", x.Title, "why", why, "finished_at", x.FinishedAt.UTC())
	}
	return nil
}
