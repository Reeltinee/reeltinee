package recorder

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/mediaenv"
	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
)

// tick is how often Run looks for recordings to start; a Schedule wakes
// it at once.
const tick = 5 * time.Second

// uploadQueue is how many finished segments a recording holds in memory
// waiting for upload; FFmpeg's next segment waits past it.
const uploadQueue = 8

// drainOnStop and drainMax bound the wait for a recording's queued
// uploads when it is stopped (or the server shuts down) and when it ends;
// what is left then is dropped.
const (
	drainOnStop = 20 * time.Second
	drainMax    = 15 * time.Minute
)

// uploadTries bounds a segment's upload attempts; a segment that can't be
// uploaded is skipped, and the next one starts with a discontinuity.
const uploadTries = 6

// ffmpegQuitGrace is how long FFmpeg has to flush its last segment and
// playlist after it is asked to quit before it is killed.
const ffmpegQuitGrace = 5 * time.Second

// recording is a recording being written: its FFmpeg runs one after the
// other and its uploader.
type recording struct {
	id     string
	cancel context.CancelFunc
	done   chan struct{}

	mu sync.Mutex
	// endState is what a stop asked for (stopped); empty for a recording
	// left running at shutdown, which stays "recording" and resumes.
	endState source.RecordingState
	// deleting: the recording is being deleted; nothing more is written.
	deleting bool
	// fenced: another server took the lead and records it now (see
	// Options.Term); nothing more is written here.
	fenced bool
	// term is the lead it records in: its writes are fenced with it.
	term store.Term
}

// lost stops rec without writing more if err says another server leads
// now, and reports whether it did.
func (r *Recorder) lost(rec *recording, err error) bool {
	if !errors.Is(err, store.ErrFenced) {
		return false
	}
	rec.mu.Lock()
	first := !rec.fenced
	rec.fenced = true
	rec.mu.Unlock()
	if first {
		r.log.Warn("recorder: another server leads now; stopping without writing more", "recording", rec.id)
	}
	rec.cancel()
	return true
}

// Run records until ctx ends: it starts each scheduled recording at its
// start, resumes recordings a restart cut short, and fails those whose
// time passed while the server was down. On return every recording it
// ran has stopped writing.
func (r *Recorder) Run(ctx context.Context) {
	// The lead this Run records in: what it starts keeps it.
	term := r.currentTerm()
	done := make(chan struct{})
	go func() {
		defer close(done)
		tickCleanup := time.NewTicker(tick)
		defer tickCleanup.Stop()
		for {
			r.cleanup(ctx, term)
			select {
			case <-ctx.Done():
				return
			case <-tickCleanup.C:
			case <-r.cleanupWake:
			}
		}
	}()
	defer func() { <-done }()
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		r.startDue(ctx, term)
		select {
		case <-ctx.Done():
			r.mu.Lock()
			var wait []*recording
			for _, x := range r.runs {
				wait = append(wait, x)
			}
			r.mu.Unlock()
			for _, x := range wait {
				<-x.done
			}
			return
		case <-t.C:
		case <-r.wake:
		}
	}
}

// running reports whether recording id runs here.
func (r *Recorder) running(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.runs[id]
	return ok
}

// dropDeleted finishes the deletes another server sharing the database
// asked for: DeleteRecording there marks the row being deleted and leaves
// a recording running here to this server, which stops it, deletes its
// objects, then its row. It also finishes a marked row whose delete was cut
// short and drains the IDs left by a source removal.
func (r *Recorder) dropDeleted(ctx context.Context, term store.Term) {
	r.scanDeleted(ctx, term, true)
}

func (r *Recorder) scanDeleted(ctx context.Context, term store.Term, remove bool) {
	q := `SELECT id FROM recording_cleanup`
	if r.changed != nil {
		q += ` UNION ALL SELECT id FROM native_recordings WHERE state = 'failed' AND error = 'being deleted'`
	}
	rows, err := r.st.R.QueryContext(ctx, q)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		r.mu.Lock()
		mine := r.deleting[id] // DeleteRecording here is on it
		r.mu.Unlock()
		if mine {
			continue
		}
		if r.running(id) {
			// Signal it and let its uploads drain without holding up the
			// schedule; the next look deletes its objects and row once it
			// has stopped writing.
			r.log.Info("recorder: deleted on another server; stopping", "recording", id)
			r.stopSignal(id, source.RecordingStopped, true)
			continue
		}
		if remove {
			dctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			r.dropDeletedFinish(dctx, term, id)
			cancel()
		}
	}
}

// dropDeletedFinish removes a deleted recording's objects, then its row.
func (r *Recorder) dropDeletedFinish(ctx context.Context, term store.Term, id string) {
	if _, err := r.storage.DeletePrefix(ctx, r.key(id, "")); err != nil {
		r.log.Warn("recorder: deleting a deleted recording's objects; retried", "recording", id, "err", err)
		return
	}
	n, err := r.execN(ctx, term, `DELETE FROM native_recordings WHERE id = ? AND state = 'failed' AND error = 'being deleted'`, id)
	if err != nil {
		r.log.Warn("recorder: forgetting a deleted recording; retried", "recording", id, "err", err)
		return
	}
	if n == 0 {
		n, err = r.execN(ctx, term, `DELETE FROM recording_cleanup WHERE id = ?`, id)
		if err != nil {
			r.log.Warn("recorder: forgetting a cleanup job; retried", "recording", id, "err", err)
			return
		}
	}
	if n > 0 {
		r.log.Info("recorder: deleted", "recording", id)
	}
}

// startDue starts what is due and settles what was missed.
func (r *Recorder) startDue(ctx context.Context, term store.Term) {
	r.scanDeleted(ctx, term, false)
	now := r.now()
	rows, err := r.rows(ctx, `WHERE state IN ('scheduled', 'recording') AND start <= ? ORDER BY start`, now.Unix())
	if err != nil {
		if ctx.Err() == nil {
			r.log.Warn("recorder: listing due recordings", "err", err)
		}
		return
	}
	for _, x := range rows {
		r.mu.Lock()
		_, running := r.runs[x.ID]
		r.mu.Unlock()
		if x.Err == stopRequested {
			// A stop asked for on a server that doesn't run it.
			if running {
				if r.stopping(x.ID) {
					continue // a stop is draining it
				}
				r.log.Info("recorder: stopping on another server's request", "recording", x.ID)
				go r.stop(x.ID, source.RecordingStopped, false) // its uploads drain without holding the loop
			} else {
				r.finishStopped(ctx, term, x)
			}
			continue
		}
		if running {
			continue
		}
		if !x.Stop.After(now) {
			// Its time passed while nothing ran it (the server was
			// down): what was written is kept.
			state := source.RecordingFailed
			if x.Bytes > 0 {
				state = source.RecordingInterrupted
			}
			r.finish(ctx, term, x.ID, state, "the server wasn't running at the recording's time")
			continue
		}
		r.launch(ctx, x, term)
	}
}

func (r *Recorder) launch(ctx context.Context, x row, term store.Term) {
	rctx, cancel := context.WithCancel(ctx)
	rec := &recording{id: x.ID, cancel: cancel, done: make(chan struct{}), term: term}
	r.mu.Lock()
	if r.deleting[x.ID] {
		r.mu.Unlock()
		cancel()
		return
	}
	r.runs[x.ID] = rec
	r.mu.Unlock()
	if r.launched != nil {
		r.launched(x.ID)
	}
	// Started only if it is still what was read: a delete or a stop from
	// another server since then wins, as does another server's lead.
	q := `UPDATE native_recordings SET state = 'recording' WHERE id = ? AND state = 'scheduled'`
	if x.State == source.RecordingActive {
		q = `UPDATE native_recordings SET state = 'recording' WHERE id = ? AND state = 'recording' AND COALESCE(error, '') <> 'stop requested'`
	}
	n, err := r.execN(ctx, term, q, x.ID)
	if err != nil {
		r.log.Warn("recorder: marking a recording started", "recording", x.ID, "err", err)
	}
	if n == 0 {
		r.mu.Lock()
		delete(r.runs, x.ID)
		r.mu.Unlock()
		cancel()
		// A stop or a delete that found it listed meanwhile waits on done.
		close(rec.done)
		if err == nil {
			r.Poke() // it looks again: a stop or a delete is settled there
		}
		return
	}
	r.log.Info("recorder: recording", "recording", x.ID, "source", x.SourceID, "channel", x.ChannelItem,
		"title", x.Title, "stop", x.Stop.UTC(), "resumed", x.Runs > 0)
	go func() {
		defer close(rec.done)
		defer func() {
			r.mu.Lock()
			delete(r.runs, x.ID)
			r.mu.Unlock()
		}()
		r.record(rctx, rec, x)
	}()
}

// stopSignal asks a running recording to stop with state (deleting: nothing
// more is written, not even its playlist) and returns its done channel, or
// nil if it isn't running here. It doesn't wait.
func (r *Recorder) stopSignal(id string, state source.RecordingState, deleting bool) <-chan struct{} {
	r.mu.Lock()
	rec := r.runs[id]
	r.mu.Unlock()
	if rec == nil {
		return nil
	}
	rec.mu.Lock()
	rec.endState = state
	// A delete is never undone by a later stop.
	rec.deleting = rec.deleting || deleting
	rec.mu.Unlock()
	rec.cancel()
	return rec.done
}

// stop ends a running recording with state (deleting: nothing more is
// written, not even its playlist) and waits until it has.
func (r *Recorder) stop(id string, state source.RecordingState, deleting bool) {
	if done := r.stopSignal(id, state, deleting); done != nil {
		<-done
	}
}

// stopWithin is stop, giving up its wait when ctx ends; the stop itself
// stays requested.
func (r *Recorder) stopWithin(ctx context.Context, id string, state source.RecordingState, deleting bool) error {
	done := r.stopSignal(id, state, deleting)
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// stopping reports whether a stop is ending recording id here.
func (r *Recorder) stopping(id string) bool {
	r.mu.Lock()
	rec := r.runs[id]
	r.mu.Unlock()
	if rec == nil {
		return false
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return rec.endState != ""
}

// finishStopped settles a recording asked to stop that nothing is writing:
// stopped, with what it has, or failed if it has nothing. Its stored
// playlist gets its end, so the folder plays on its own.
func (r *Recorder) finishStopped(ctx context.Context, term store.Term, x row) {
	if x.Bytes == 0 {
		r.finish(ctx, term, x.ID, source.RecordingFailed, "stopped before anything was recorded")
		return
	}
	r.finish(ctx, term, x.ID, source.RecordingStopped, "")
}

// Storage work has its own worker. Pending rows survive shutdown or a
// failed PUT, and another pass retries them after leadership changes.
func (r *Recorder) cleanup(ctx context.Context, term store.Term) {
	pending, err := r.rows(ctx, `WHERE final_pending = 1 AND state IN ('completed','interrupted','stopped')`)
	if err == nil {
		for _, x := range pending {
			if ctx.Err() != nil {
				return
			}
			if !r.running(x.ID) {
				r.writeFinalPlaylist(ctx, term, x.ID)
			}
		}
	}
	r.dropDeleted(ctx, term)
}

func (r *Recorder) writeFinalPlaylist(ctx context.Context, term store.Term, id string) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if term.Fences() {
		if err := r.st.Tx(ctx, func(tx *sql.Tx) error { return term.Check(ctx, tx) }); err != nil {
			return
		}
	}
	segs, err := r.segments(ctx, id)
	if err != nil || len(segs) == 0 {
		return
	}
	body := buildPlaylist(segs, true, func(name string) string { return name })
	if err := r.storage.Put(ctx, r.key(id, playlistName), []byte(body), "application/vnd.apple.mpegurl"); err != nil {
		r.log.Warn("recorder: writing the final playlist; retrying", "recording", id, "err", err)
		return
	}
	n, err := r.execN(ctx, term, `UPDATE native_recordings SET final_pending = 0 WHERE id = ?`, id)
	if err == nil && n == 0 {
		// A delete completed during the PUT.
		_, _ = r.storage.DeletePrefix(ctx, r.key(id, ""))
	}
}

// execN runs one statement on the writer in a transaction fenced by term,
// and says how many rows it changed.
func (r *Recorder) execN(ctx context.Context, term store.Term, query string, args ...any) (int64, error) {
	var n int64
	err := r.st.Tx(ctx, func(tx *sql.Tx) error {
		if err := term.Check(ctx, tx); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		return nil
	})
	return n, err
}

// errNotSettled: finish found no recording still to come or being written
// (marked for deletion, or settled already).
var errNotSettled = errors.New("recorder: nothing to settle")

// finish settles a recording's state, in term. Only one still to come or
// being written is settled: a row marked for deletion (failed, being
// deleted) stays as it is, for the delete (errNotSettled).
func (r *Recorder) finish(ctx context.Context, term store.Term, id string, state source.RecordingState, why string) error {
	n, err := r.execN(ctx, term, `UPDATE native_recordings SET state = ?, error = ?, final_pending = CASE WHEN bytes > 0 THEN 1 ELSE 0 END WHERE id = ? AND state IN ('scheduled', 'recording')`,
		string(state), why, id)
	if err != nil {
		r.log.Warn("recorder: settling a recording", "recording", id, "err", err)
		return err
	}
	if n == 0 {
		return errNotSettled
	}
	select {
	case r.cleanupWake <- struct{}{}:
	default:
	}
	if r.settled != nil {
		r.settled()
	}
	r.log.Info("recorder: finished", "recording", id, "state", state, "why", why)
	return nil
}

// record writes x until its stop time, opening the stream again after
// each break, then settles its state and writes its final playlist.
func (r *Recorder) record(ctx context.Context, rec *recording, x row) {
	up, err := newUploader(ctx, r, x, rec)
	if err != nil {
		// Keep the active row for the next scheduler pass. Never guess seq 0.
		rec.mu.Lock()
		stopped := rec.endState != "" && !rec.deleting && !rec.fenced
		rec.mu.Unlock()
		if stopped {
			r.finishStopped(context.WithoutCancel(ctx), rec.term, x)
		} else if ctx.Err() == nil {
			r.log.Warn("recorder: reading segment history; retrying", "recording", x.ID, "err", err)
		}
		return
	}
	// A previous run may have listed segments after its counter write failed.
	runs := max(x.Runs, up.lastRun)
	lastEarlyRun := 0
	var lastErr string
	for ctx.Err() == nil {
		remaining := x.Stop.Sub(r.now())
		if remaining < time.Second {
			break
		}
		runs++
		if err := rec.term.Exec(context.WithoutCancel(ctx), r.st, `UPDATE native_recordings SET runs = ? WHERE id = ?`,
			runs, x.ID); err != nil {
			if r.lost(rec, err) {
				break
			}
			r.log.Warn("recorder: counting a run", "recording", x.ID, "err", err)
		}
		// A run after the first follows a break (or a restart): its first
		// segment starts with a discontinuity (the uploader sees the run
		// in the segment's name).
		err := r.ffmpegRun(ctx, x, runs, remaining, up)
		if ctx.Err() != nil {
			break
		}
		gap := x.Stop.Sub(r.now())
		if gap < 2*time.Second {
			break
		}
		// Buffered media can finish a few seconds early. Keep retrying,
		// but only remember a substantial gap. Empty retries near the
		// end must not hide an earlier outage.
		if gap > 15*time.Second {
			lastEarlyRun = runs
		}
		lastErr = "the stream broke off"
		if err != nil {
			lastErr = err.Error()
		}
		if _, gerr := r.get(context.WithoutCancel(ctx), x.SourceID, x.ID); errors.Is(gerr, source.ErrNotFound) {
			// Its source was removed, and the row with it.
			r.log.Warn("recorder: recording gone; stopping", "recording", x.ID)
			break
		}
		r.log.Warn("recorder: stream ended early; opening it again", "recording", x.ID, "err", lastErr)
		select {
		case <-ctx.Done():
		case <-time.After(r.retry):
		}
	}
	// ended: it ran to its stop time (or its source went), not cut short.
	ended := ctx.Err() == nil
	rec.mu.Lock()
	endState, deleting, fenced := rec.endState, rec.deleting, rec.fenced
	rec.mu.Unlock()
	bg := context.WithoutCancel(ctx)
	if deleting || fenced {
		up.abandon()
		return
	}
	if ctx.Err() != nil {
		// Shutting down (or stopped): what is queued gets a short while,
		// so a store that is down doesn't hold the server's exit.
		dctx, cancel := context.WithTimeout(bg, drainOnStop)
		up.drain(dctx)
		cancel()
	} else {
		dctx, cancel := context.WithTimeout(bg, drainMax)
		up.drain(dctx)
		cancel()
	}
	// A delete, a stop or another server's lead may have come in during
	// the drain: a delete or a lost lead writes nothing more; a stop
	// settles it as stopped.
	rec.mu.Lock()
	endState, deleting, fenced = rec.endState, rec.deleting, rec.fenced
	rec.mu.Unlock()
	if fenced || deleting {
		// Another server took the lead, or it is being deleted.
		return
	}
	if endState == "" && !ended {
		// Shutting down: it stays "recording", and resumes at the next
		// start if its time hasn't passed.
		up.writePlaylist(bg, false)
		return
	}
	state, why := up.outcome(endState, lastEarlyRun, lastErr)
	// Settled first: a server that lost the lead meanwhile is refused
	// there and leaves the playlist unended to the one recording now.
	if err := r.finish(bg, rec.term, x.ID, state, why); errors.Is(err, store.ErrFenced) {
		r.lost(rec, err)
		return
	} else if errors.Is(err, errNotSettled) {
		// Marked for deletion meanwhile: the delete has it.
		return
	}
	r.writeFinalPlaylist(bg, rec.term, x.ID)
}

// outcome is called after the worker drains. A break followed by no
// more media never gets a playlist discontinuity of its own.
func (up *uploader) outcome(endState source.RecordingState, lastEarlyRun int, lastErr string) (source.RecordingState, string) {
	switch {
	case up.total == 0:
		return source.RecordingFailed, cmpStr(lastErr, "nothing was recorded")
	case endState != "":
		return endState, ""
	case up.dropped:
		return source.RecordingInterrupted, "some segments could not be saved"
	case lastEarlyRun > 0 && up.lastRun <= lastEarlyRun:
		return source.RecordingInterrupted, "the stream broke off before the end"
	case up.breaks > 0:
		return source.RecordingInterrupted, fmt.Sprintf("the stream broke off %d times", up.breaks)
	default:
		return source.RecordingCompleted, ""
	}
}

func cmpStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// formatWhitelist is the demuxers FFmpeg may use on a channel: playback's
// (internal/playback), without DASH, concat or images.
const formatWhitelist = "hls,mpegts,mov,matroska,avi,flv,live_flv,mpeg,asf,ogg,aac,mp3,ac3,eac3,webvtt"

// ffmpegArgs is the command for one run: copy the channel's first video
// and every audio track into MPEG-TS HLS segments, PUT to base, for at
// most d.
func (r *Recorder) ffmpegArgs(input, base string, run, startNumber int, d time.Duration) []string {
	secs := strconv.FormatFloat(d.Seconds(), 'f', 3, 64)
	return []string{
		"-hide_banner", "-loglevel", "error",
		// A stream that stalls ends the run (microseconds).
		"-rw_timeout", "20000000",
		// The input is the relay's http URL: nothing an upstream body names
		// (a file:, a DASH manifest's own URLs, which would skip the relay
		// and its address guard) may open another protocol or demuxer.
		// The same lists as playback's (internal/playback inputArgs).
		"-protocol_whitelist", "http,tcp,crypto", "-format_whitelist", formatWhitelist,
		// The relay is the input's HTTP proxy as well, so a URL on any other
		// host goes to it and is refused (api.Relay.Env). An option, not the
		// environment: the output below is PUT to the recorder itself.
		"-http_proxy", origin(input),
		"-i", input,
		"-map", "0:v:0?", "-map", "0:a?", "-sn", "-dn", "-c", "copy",
		"-t", secs,
		"-f", "hls", "-hls_time", strconv.Itoa(int(r.segLen / time.Second)), "-hls_list_size", "0",
		"-hls_playlist_type", "event", "-hls_segment_type", "mpegts",
		"-start_number", strconv.Itoa(startNumber),
		"-method", "PUT",
		"-hls_segment_filename", base + "r" + strconv.Itoa(run) + "-%06d.ts",
		base + "ffmpeg.m3u8",
	}
}

// origin is the scheme, host and port of a URL.
func origin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// ffmpegRun opens the stream and runs FFmpeg on it until it ends, the
// recording's time is up or ctx ends.
func (r *Recorder) ffmpegRun(ctx context.Context, x row, run int, d time.Duration, up *uploader) error {
	octx, ocancel := context.WithTimeout(ctx, 30*time.Second)
	input, release, err := r.open(octx, x.SourceID, x.ChannelItem)
	ocancel()
	if err != nil {
		return fmt.Errorf("opening the channel: %w", err)
	}
	defer release()
	base, forget := r.recv.add(up)
	defer forget()
	// FFmpeg stops by itself at -t; past the grace it is killed.
	fctx, fcancel := context.WithTimeout(ctx, d+r.stopGrace)
	defer fcancel()
	cmd := exec.CommandContext(fctx, r.ffmpeg, r.ffmpegArgs(input, base, run, 0, d)...)
	// The server's own proxy settings apply to neither the relay nor the
	// receiver, and no_proxy would switch off the input's -http_proxy.
	cmd.Env = append(mediaenv.Child(os.Environ()), "http_proxy=", "no_proxy=")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("opening ffmpeg's input: %w", err)
	}
	// Canceling asks FFmpeg to quit, so it flushes the segment it is
	// writing and its playlist; past the grace it is killed.
	cmd.Cancel = func() error {
		if _, err := io.WriteString(stdin, "q\n"); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = ffmpegQuitGrace
	var stderr bytes.Buffer
	cmd.Stderr = &limitedBuffer{b: &stderr, n: 8 << 10}
	err = cmd.Run()
	if err != nil && ctx.Err() == nil {
		msg := strings.TrimSpace(stderr.String())
		if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
			msg = msg[i+1:]
		}
		// The relay URL holds a token; it is the only URL FFmpeg saw.
		msg = strings.ReplaceAll(msg, input, "[stream]")
		if msg == "" {
			msg = err.Error()
		}
		return errors.New("ffmpeg: " + msg)
	}
	return nil
}

type limitedBuffer struct {
	b *bytes.Buffer
	n int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.n - l.b.Len(); room > 0 {
		if len(p) > room {
			l.b.Write(p[:room])
		} else {
			l.b.Write(p)
		}
	}
	return len(p), nil
}
