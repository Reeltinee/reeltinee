// Package recorder is Reeltinee's own DVR recorder. It
// records a channel the way a viewer watches it, through the source's
// stream (Dispatcharr's, one provider connection), and writes the
// recording to an S3 bucket as HLS while it records, with nothing on
// local disk:
//
//   - FFmpeg copies the channel's video and audio into MPEG-TS segments
//     (no conversion) and writes them, and its playlist, by HTTP PUT to a
//     receiver on a loopback port of this process (receiver.go).
//   - Each segment is uploaded to <prefix><recording>/ as soon as FFmpeg
//     finishes it, then listed in the recording's playlist: the database's
//     native_segments, mirrored to <prefix><recording>/index.m3u8. A
//     recording can be watched while it records.
//   - A stream that breaks off is opened again until the recording's stop
//     time; the next segment starts with a discontinuity.
//   - Devices play the segments straight from the bucket, through a
//     playlist whose URIs are presigned (Playlist), so playback skips the
//     server's uplink. The server reads them itself (to convert for a
//     device that can't play them as they are) through a client that
//     signs its requests (OpenRecording).
//
// Who asked for a recording, who sees it and how long it is kept are the
// API's (internal/api/dvr.go), as for any recorder; this package only
// records, lists, plays and deletes. A bucket lifecycle rule should expire
// the prefix too, as a backstop.
package recorder

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
)

// IDPrefix starts every recording ID this recorder makes, so a source
// that also has recordings in Dispatcharr (numeric IDs) can tell them
// apart (see IsNative).
const IDPrefix = "n-"

// IsNative reports whether id is one of this recorder's recordings.
func IsNative(id string) bool { return strings.HasPrefix(id, IDPrefix) && len(id) > len(IDPrefix) }

// Opener opens sourceID's channel for reading: a URL FFmpeg may read (the
// API's relay, never the source's own URL), and release, called once the
// read is over.
type Opener func(ctx context.Context, sourceID, channelID string) (url string, release func(), err error)

// Options configure a Recorder.
type Options struct {
	Store *store.Store
	// Storage is where recordings are written.
	Storage Storage
	// Prefix starts every key, e.g. "recordings/".
	Prefix string
	// FFmpeg is the ffmpeg binary.
	FFmpeg string
	Open   Opener
	Log    *slog.Logger
	// SegmentSeconds is each segment's target length; 6 if 0.
	SegmentSeconds int
	// Changed, if set, hears that the schedule changed here, for the
	// server running the recorder, when it is another one sharing the
	// database, to Poke its own.
	Changed func()
	// Term, if set, is the leading server's current term
	// (store.Cluster.Term). A recording's writes are fenced with the term
	// its Run began in: once another server has taken the lead, they are
	// refused and the recording stops here without writing more.
	Term func() store.Term
	// Settled, if set, hears that a recording's state was settled here
	// (finished, stopped or failed), so lists built from it refresh.
	Settled func()
}

// Recorder records for every source; For gives one source's
// source.Recorder.
type Recorder struct {
	st      *store.Store
	storage Storage
	prefix  string
	ffmpeg  string
	open    Opener
	log     *slog.Logger
	segLen  time.Duration
	recv    *receiver
	now     func() time.Time

	mu   sync.Mutex
	runs map[string]*recording
	// deleting are recordings being deleted, which nothing may start.
	deleting    map[string]bool
	wake        chan struct{}
	cleanupWake chan struct{}
	// retry is how long a broken stream waits before it is opened again
	// (a variable for tests).
	retry time.Duration
	// launched, if set, runs in launch once the recording is listed as
	// running and before it is marked started (for tests).
	launched func(id string)
	// stopGrace is how long past its stop FFmpeg may run before it is
	// killed; it stops by itself at the stop time.
	stopGrace time.Duration
	changed   func()
	term      func() store.Term
	settled   func()
}

// New makes a Recorder and starts its receiver; Run records.
func New(o Options) (*Recorder, error) {
	if o.Store == nil || o.Storage == nil || o.Open == nil || o.FFmpeg == "" {
		return nil, errors.New("recorder: store, bucket, opener and ffmpeg are required")
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.SegmentSeconds <= 0 {
		o.SegmentSeconds = 6
	}
	r := &Recorder{st: o.Store, storage: o.Storage, prefix: o.Prefix, ffmpeg: o.FFmpeg, open: o.Open, log: o.Log,
		segLen: time.Duration(o.SegmentSeconds) * time.Second, now: time.Now, runs: map[string]*recording{}, deleting: map[string]bool{},
		wake: make(chan struct{}, 1), cleanupWake: make(chan struct{}, 1), retry: 5 * time.Second, stopGrace: 30 * time.Second, changed: o.Changed, term: o.Term, settled: o.Settled}
	recv, err := newReceiver(r.log)
	if err != nil {
		return nil, err
	}
	r.recv = recv
	return r, nil
}

// Close stops the receiver and the storage. Call it after Run has
// returned.
func (r *Recorder) Close() error {
	err := r.recv.close()
	if e := r.storage.Close(); err == nil {
		err = e
	}
	return err
}

// StorageKind is the storage's kind ("s3", "filesystem").
func (r *Recorder) StorageKind() string { return r.storage.Kind() }

// currentTerm is the leading server's term now; the zero Term (fencing
// nothing) without Options.Term.
func (r *Recorder) currentTerm() store.Term {
	if r.term == nil {
		return store.Term{}
	}
	return r.term()
}

// key is the bucket key of a recording's object name.
func (r *Recorder) key(id, name string) string { return r.prefix + id + "/" + name }

// newID is a new recording ID.
func newID() string {
	b := make([]byte, 10)
	rand.Read(b)
	return IDPrefix + hex.EncodeToString(b)
}

func (r *Recorder) poke() {
	r.Poke()
	if r.changed != nil {
		r.changed()
	}
}

// Poke has Run look at the schedule now: another server sharing the
// database changed it.
func (r *Recorder) Poke() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// For is sourceID's recorder.
func (r *Recorder) For(sourceID string) *Source { return &Source{r: r, sourceID: sourceID} }

// Source is one source's view of the Recorder: a source.Recorder.
type Source struct {
	r        *Recorder
	sourceID string
}

var _ source.Recorder = (*Source)(nil)

// row is a native_recordings row.
type row struct {
	ID, SourceID, ChannelItem  string
	Start, Stop, ProgStart     time.Time
	State                      source.RecordingState
	Title, Subtitle, Desc, EPG string
	Bytes                      int64
	Duration                   time.Duration
	Runs                       int
	Err                        string
}

const rowCols = `id, source_id, channel_item, start, stop, state, title, subtitle, description, epg_id, programme_start,
	bytes, duration_ms, runs, error`

func scanRow(sc interface{ Scan(...any) error }) (row, error) {
	var x row
	var start, stop, ps, dur int64
	var state string
	err := sc.Scan(&x.ID, &x.SourceID, &x.ChannelItem, &start, &stop, &state, &x.Title, &x.Subtitle, &x.Desc, &x.EPG,
		&ps, &x.Bytes, &dur, &x.Runs, &x.Err)
	x.Start, x.Stop, x.State, x.Duration = time.Unix(start, 0), time.Unix(stop, 0), source.RecordingState(state),
		time.Duration(dur)*time.Millisecond
	if ps != 0 {
		x.ProgStart = time.Unix(ps, 0)
	}
	return x, err
}

func (r *Recorder) rows(ctx context.Context, where string, args ...any) ([]row, error) {
	rs, err := r.st.R.QueryContext(ctx, `SELECT `+rowCols+` FROM native_recordings `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []row
	for rs.Next() {
		x, err := scanRow(rs)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rs.Err()
}

func (r *Recorder) get(ctx context.Context, sourceID, id string) (row, error) {
	if !IsNative(id) {
		return row{}, source.ErrNotFound
	}
	x, err := scanRow(r.st.R.QueryRowContext(ctx, `SELECT `+rowCols+` FROM native_recordings WHERE id = ? AND source_id = ?`,
		id, sourceID))
	if errors.Is(err, sql.ErrNoRows) {
		return row{}, source.ErrNotFound
	}
	return x, err
}

func (x row) recording() source.Recording {
	return source.Recording{ID: x.ID, ChannelID: x.ChannelItem, Start: x.Start, Stop: x.Stop, State: x.State,
		Title: x.Title, Subtitle: x.Subtitle, Description: x.Desc, EPGID: x.EPG, ProgrammeStart: x.ProgStart, Bytes: x.Bytes}
}

// Schedule implements source.Recorder. An airing already on records at
// once, from now.
func (s *Source) Schedule(ctx context.Context, req source.RecordRequest) (source.Recording, error) {
	return s.ScheduleWith(ctx, req, nil)
}

// ScheduleWith commits the job and its caller's DVR entry together. Only
// wake the recorder after both are visible, even for an airing on now.
func (s *Source) ScheduleWith(ctx context.Context, req source.RecordRequest, link func(*sql.Tx, source.Recording) error) (source.Recording, error) {
	now := s.r.now()
	if !req.Stop.After(now) {
		return source.Recording{}, fmt.Errorf("%w: it has ended", source.ErrRecordRefused)
	}
	if req.ChannelID == "" || !req.Stop.After(req.Start) {
		return source.Recording{}, fmt.Errorf("%w: no channel or times", source.ErrRecordRefused)
	}
	start := req.Start
	if start.Before(now) {
		start = now
	}
	p := req.Programme
	x := row{ID: newID(), SourceID: s.sourceID, ChannelItem: req.ChannelID, Start: start.Truncate(time.Second),
		Stop: req.Stop.Truncate(time.Second), State: source.RecordingScheduled, Title: p.Title, Subtitle: p.Subtitle,
		Desc: p.Description, EPG: p.EPGID, ProgStart: p.Start}
	var ps int64
	if !x.ProgStart.IsZero() {
		ps = x.ProgStart.Unix()
	}
	err := s.r.st.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO native_recordings (id, source_id, channel_item, start, stop, state,
		title, subtitle, description, epg_id, programme_start, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			x.ID, x.SourceID, x.ChannelItem, x.Start.Unix(), x.Stop.Unix(), string(x.State), x.Title, x.Subtitle, x.Desc,
			x.EPG, ps, now.Unix())
		if err != nil || link == nil {
			return err
		}
		return link(tx, x.recording())
	})
	if err != nil {
		return source.Recording{}, err
	}
	s.r.log.Info("recorder: scheduled", "recording", x.ID, "source", s.sourceID, "channel", x.ChannelItem,
		"start", x.Start.UTC(), "stop", x.Stop.UTC())
	s.r.poke()
	return x.recording(), nil
}

// Recordings implements source.Recorder.
func (s *Source) Recordings(ctx context.Context) ([]source.Recording, error) {
	where := `WHERE source_id = ?`
	if s.r.changed != nil {
		// Servers sharing a database: one being deleted is gone already,
		// whichever server finishes it (dropDeleted).
		where += ` AND NOT (state = 'failed' AND error = 'being deleted')`
	}
	rows, err := s.r.rows(ctx, where+` ORDER BY start, id`, s.sourceID)
	if err != nil {
		return nil, err
	}
	out := make([]source.Recording, len(rows))
	for i, x := range rows {
		out[i] = x.recording()
	}
	return out, nil
}

// DeleteRecording implements source.Recorder: it stops a running
// recording, deletes its objects, then forgets it. A delete that fails
// part way leaves the row, so the caller's next try finishes it.
func (s *Source) DeleteRecording(ctx context.Context, id string) error {
	x, err := s.r.get(ctx, s.sourceID, id)
	if err != nil {
		return err
	}
	// Nothing starts it again while its objects go, here or after a
	// restart: it is marked failed first (a delete cut short is finished by
	// retention, which deletes failed recordings), and held off launch.
	s.r.mu.Lock()
	s.r.deleting[id] = true
	s.r.mu.Unlock()
	defer func() {
		s.r.mu.Lock()
		delete(s.r.deleting, id)
		s.r.mu.Unlock()
	}()
	// Marked from what it is now, not when it was read: it may have
	// started on another server since (or ended).
	marked := false
	for _, from := range []source.RecordingState{source.RecordingActive, source.RecordingScheduled} {
		res, err := s.r.st.W.ExecContext(ctx, `UPDATE native_recordings SET state = 'failed', error = 'being deleted'
			WHERE id = ? AND state = ?`, id, string(from))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			x.State, marked = from, true
			break
		}
	}
	if s.r.changed != nil && marked && x.State == source.RecordingActive && !s.r.running(id) {
		// Another server sharing the database records it: it stops,
		// deletes the objects and then the row (dropDeleted), so nothing
		// it writes on the way out is left. The row, marked, stays until
		// then; if that server dies first, retention finishes the delete.
		s.r.poke()
		return nil
	}
	s.r.stop(id, source.RecordingStopped, true)
	n, err := s.r.storage.DeletePrefix(ctx, s.r.key(id, ""))
	if err != nil {
		return fmt.Errorf("%w: deleting the recording's objects: %v", source.ErrUnavailable, err)
	}
	if _, err := s.r.st.W.ExecContext(ctx, `DELETE FROM native_recordings WHERE id = ?`, id); err != nil {
		return err
	}
	s.r.log.Info("recorder: deleted", "recording", id, "title", x.Title, "objects", n)
	return nil
}

// stopRequested marks a recording's row (its error, while its state is
// still "recording") when a server that doesn't run it is asked to stop it:
// the one that runs it stops it at its next look (startDue).
const stopRequested = "stop requested"

// StopRecording implements source.RecordingStopper: it ends a recording
// being written now and keeps what was written, as a recording stopped
// early (failed when nothing was). Run here, it waits until the recording
// has stopped writing; run on another server sharing the database, it
// marks the row and wakes that server, which stops it within moments.
func (s *Source) StopRecording(ctx context.Context, id string) error {
	x, err := s.r.get(ctx, s.sourceID, id)
	if err != nil {
		return err
	}
	if x.State != source.RecordingActive {
		return source.ErrNotRecording
	}
	if s.r.running(id) {
		return s.r.stopWithin(ctx, id, source.RecordingStopped, false)
	}
	// Not running here: the row is marked, and the recorder loop (here or on
	// the server that runs it) ends it at its next look, stopping the run
	// or settling it with what it has. Settling it here instead could race
	// a launch of the same row.
	res, err := s.r.st.W.ExecContext(ctx, `UPDATE native_recordings SET error = ? WHERE id = ? AND state = 'recording'`,
		stopRequested, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// It ended between the read and the mark: there is nothing to stop.
		return source.ErrNotFound
	}
	s.r.poke()
	return nil
}

// OpenRecording implements source.Recorder: the recording's playlist in
// its storage, read through the storage's client (a bucket's signs every
// request). While it records, the playlist grows and has no end.
func (s *Source) OpenRecording(ctx context.Context, id string) (source.Stream, error) {
	x, err := s.r.get(ctx, s.sourceID, id)
	if err != nil {
		return source.Stream{}, err
	}
	if x.Bytes == 0 {
		return source.Stream{}, source.ErrNotFound
	}
	return source.Stream{URL: s.r.storage.ReadURL(s.r.key(id, playlistName)), Container: "hls", Duration: x.Duration,
		Client: s.r.storage.ReadClient()}, nil
}

// Recording is one recording's playback facts: whether it is still being
// written, and how long it is so far.
func (s *Source) Recording(ctx context.Context, id string) (source.Recording, time.Duration, error) {
	x, err := s.r.get(ctx, s.sourceID, id)
	return x.recording(), x.Duration, err
}
