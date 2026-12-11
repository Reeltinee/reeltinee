package playback

import (
	"context"
	"os/exec"
	"sync"
	"time"
)

// Background conversions are FFmpeg runs that no viewer is waiting on: an
// offline download's copy (api/downloads.go). Each holds one of the
// MaxTranscodes slots while it runs, so the GPU is never asked for more
// than the admin allowed, but a play always comes first: a session that
// finds no free slot takes a background conversion's instead, and that
// conversion's context is canceled (its job waits its turn again). The
// play then waits, a bounded while (YieldWait), for that conversion's
// FFmpeg to exit before starting its own encoder, so the two never hold
// an encoder session at once: on a GPU whose session cap equals the
// transcode limit, the play's encoder would otherwise fail to open.

// YieldWait is how long a play waits for a background conversion it took
// the slot from to give it up (its FFmpeg gets StopGrace to exit on
// SIGTERM, then is killed). Past it the play starts anyway.
const YieldWait = 3 * time.Second

// Background is a conversion slot held by a background job.
type Background struct {
	m      *Manager
	cancel context.CancelCauseFunc
	// done is closed by Release: the job's FFmpeg has exited.
	done chan struct{}
	once sync.Once
}

// ErrYielded is the cause a background conversion's context is canceled
// with when a play took its slot.
var ErrYielded = errorString("a play needed the conversion slot")

type errorString string

func (e errorString) Error() string { return string(e) }

// StartBackground takes a conversion slot for a background job, if one is
// free, and returns a context derived from ctx that is canceled (cause
// ErrYielded) when a play takes the slot back. The caller must Release it.
// ok is false when every slot is in use, by plays or other background
// jobs, or the manager is closed.
func (m *Manager) StartBackground(ctx context.Context) (b *Background, bctx context.Context, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, nil, false
	}
	if m.maxTranscodes > 0 && m.transcodesLocked(nil)+len(m.background) >= m.maxTranscodes {
		return nil, nil, false
	}
	bctx, cancel := context.WithCancelCause(ctx)
	b = &Background{m: m, cancel: cancel, done: make(chan struct{})}
	if m.background == nil {
		m.background = map[*Background]struct{}{}
	}
	m.background[b] = struct{}{}
	return b, bctx, true
}

// Release gives the slot back; calling it again does nothing. The job
// calls it once its FFmpeg has exited: a play that took the slot waits
// for it.
func (b *Background) Release() {
	b.m.mu.Lock()
	delete(b.m.background, b)
	b.m.mu.Unlock()
	b.cancel(context.Canceled)
	b.once.Do(func() { close(b.done) })
}

// transcodesLocked counts the sessions converting video, other than skip.
// m.mu is held.
func (m *Manager) transcodesLocked(skip *Session) int {
	n := 0
	for _, o := range m.sessions {
		if o != skip && o.encoding && o.decision.encodesVideo() {
			n++
		}
	}
	return n
}

// yieldBackgroundLocked frees a slot for a play that found none, by
// stopping a background conversion: the conversion stopped, or nil. The
// caller passes it to waitYielded once m.mu is unlocked, before starting
// its encoder. m.mu is held.
func (m *Manager) yieldBackgroundLocked() *Background {
	for b := range m.background {
		delete(m.background, b)
		b.cancel(ErrYielded)
		m.log.Info("playback: a play took a background conversion's slot")
		return b
	}
	return nil
}

// waitYielded waits, up to the manager's yield wait, for a background
// conversion stopped by yieldBackgroundLocked to release its slot (its
// FFmpeg has exited). b may be nil. m.mu must not be held.
func (m *Manager) waitYielded(b *Background) {
	if b == nil {
		return
	}
	t := time.NewTimer(m.yieldWait)
	defer t.Stop()
	select {
	case <-b.done:
	case <-t.C:
		m.log.Warn("playback: a background conversion kept running after giving up its slot; starting the play anyway",
			"waited", m.yieldWait)
	}
}

// BackgroundCommand is an FFmpeg process for a background job, run in dir
// the way a session's is: its own process group, the server's secrets
// left out of its environment, SIGTERM when ctx is canceled.
func (m *Manager) BackgroundCommand(ctx context.Context, args []string, dir string) *exec.Cmd {
	return command(ctx, m.c.FFmpeg, args, m.c.Env, dir, m.c.StopGrace)
}

// WorkDir is the scratch directory sessions run in; a background job
// makes its own directory under it. Whatever is left there is deleted
// when the next server process starts.
func (m *Manager) WorkDir() string { return m.c.WorkDir }
