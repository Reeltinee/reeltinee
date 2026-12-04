package recorder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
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
}

// Run records until ctx ends: it starts each scheduled recording at its
// start, resumes recordings a restart cut short, and fails those whose
// time passed while the server was down. On return every recording it
// ran has stopped writing.
func (r *Recorder) Run(ctx context.Context) {
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		r.startDue(ctx)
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

// startDue starts what is due and settles what was missed.
func (r *Recorder) startDue(ctx context.Context) {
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
			r.finish(ctx, x.ID, state, "the server wasn't running at the recording's time")
			continue
		}
		r.launch(ctx, x)
	}
}

func (r *Recorder) launch(ctx context.Context, x row) {
	rctx, cancel := context.WithCancel(ctx)
	rec := &recording{id: x.ID, cancel: cancel, done: make(chan struct{})}
	r.mu.Lock()
	if r.deleting[x.ID] {
		r.mu.Unlock()
		cancel()
		return
	}
	r.runs[x.ID] = rec
	r.mu.Unlock()
	if x.State != source.RecordingActive {
		if _, err := r.st.W.ExecContext(ctx, `UPDATE native_recordings SET state = 'recording' WHERE id = ?`, x.ID); err != nil {
			r.log.Warn("recorder: marking a recording started", "recording", x.ID, "err", err)
		}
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

// stop ends a running recording with state (deleting: nothing more is
// written, not even its playlist) and waits until it has.
func (r *Recorder) stop(id string, state source.RecordingState, deleting bool) {
	r.mu.Lock()
	rec := r.runs[id]
	r.mu.Unlock()
	if rec == nil {
		return
	}
	rec.mu.Lock()
	rec.endState, rec.deleting = state, deleting
	rec.mu.Unlock()
	rec.cancel()
	<-rec.done
}

// finish settles a recording's state.
func (r *Recorder) finish(ctx context.Context, id string, state source.RecordingState, why string) {
	if _, err := r.st.W.ExecContext(ctx, `UPDATE native_recordings SET state = ?, error = ? WHERE id = ?`,
		string(state), why, id); err != nil {
		r.log.Warn("recorder: settling a recording", "recording", id, "err", err)
		return
	}
	r.log.Info("recorder: finished", "recording", id, "state", state, "why", why)
}

// record writes x until its stop time, opening the stream again after
// each break, then settles its state and writes its final playlist.
func (r *Recorder) record(ctx context.Context, rec *recording, x row) {
	up := newUploader(r, x)
	runs := x.Runs
	var lastErr string
	for ctx.Err() == nil {
		remaining := x.Stop.Sub(r.now())
		if remaining < time.Second {
			break
		}
		runs++
		if _, err := r.st.W.ExecContext(context.WithoutCancel(ctx), `UPDATE native_recordings SET runs = ? WHERE id = ?`,
			runs, x.ID); err != nil {
			r.log.Warn("recorder: counting a run", "recording", x.ID, "err", err)
		}
		// A run after the first follows a break (or a restart): its first
		// segment starts with a discontinuity (the uploader sees the run
		// in the segment's name).
		err := r.ffmpegRun(ctx, x, runs, remaining, up)
		if ctx.Err() != nil {
			break
		}
		if x.Stop.Sub(r.now()) < 2*time.Second {
			break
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
	rec.mu.Lock()
	endState, deleting := rec.endState, rec.deleting
	rec.mu.Unlock()
	bg := context.WithoutCancel(ctx)
	if deleting {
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
	if endState == "" && ctx.Err() != nil {
		// Shutting down: it stays "recording", and resumes at the next
		// start if its time hasn't passed.
		up.writePlaylist(bg, false)
		return
	}
	state := source.RecordingCompleted
	why := ""
	switch {
	case up.bytes() == 0:
		state, why = source.RecordingFailed, cmpStr(lastErr, "nothing was recorded")
	case endState != "":
		state = endState
	case up.gaps() > 0:
		state, why = source.RecordingInterrupted, fmt.Sprintf("the stream broke off %d times", up.gaps())
	}
	up.writePlaylist(bg, true)
	r.finish(bg, x.ID, state, why)
}

func cmpStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// ffmpegArgs is the command for one run: copy the channel's first video
// and every audio track into MPEG-TS HLS segments, PUT to base, for at
// most d.
func (r *Recorder) ffmpegArgs(input, base string, run, startNumber int, d time.Duration) []string {
	secs := strconv.FormatFloat(d.Seconds(), 'f', 3, 64)
	return []string{
		"-hide_banner", "-nostdin", "-loglevel", "error",
		// A stream that stalls ends the run (microseconds).
		"-rw_timeout", "20000000",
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
	cmd.WaitDelay = 5 * time.Second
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
