package playback

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/mediaenv"
)

// command builds an FFmpeg or ffprobe process in its own process group.
// Canceling ctx sends SIGTERM to the whole group, so FFmpeg can finish
// its playlist; if it is still running grace later, os/exec kills it, and
// wait kills whatever is left of the group. Windows has no process
// groups; there the process alone is killed.
func command(ctx context.Context, path string, args, env []string, dir string, grace time.Duration) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	cmd.Env = append(mediaenv.Child(os.Environ()), env...)
	setProcessGroup(cmd)
	cmd.Cancel = func() error { return terminateGroup(cmd.Process) }
	cmd.WaitDelay = grace
	return cmd
}

// wait waits for cmd and then kills anything left in its process group
// (a child FFmpeg started that outlived it).
func wait(cmd *exec.Cmd) error {
	err := cmd.Wait()
	killGroup(cmd.Process)
	return err
}

// ring keeps the last size bytes written to it: FFmpeg's stderr, for
// diagnostics. It is safe for concurrent use.
type ring struct {
	mu   sync.Mutex
	buf  []byte
	size int
}

func newRing(size int) *ring { return &ring{size: size} }

func (r *ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(p)
	if len(p) >= r.size {
		p = p[len(p)-r.size:]
		r.buf = append(r.buf[:0], p...)
		return n, nil
	}
	if over := len(r.buf) + len(p) - r.size; over > 0 {
		r.buf = append(r.buf[:0], r.buf[over:]...)
	}
	r.buf = append(r.buf, p...)
	return n, nil
}

// String returns what the ring holds, starting at a line boundary if the
// start was cut off.
func (r *ring) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := string(r.buf)
	if len(r.buf) == r.size {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		}
	}
	return s
}

// tail returns the last n lines of s.
func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// limitWriter keeps at most max bytes and drops the rest.
type limitWriter struct {
	buf []byte
	max int
}

func (w *limitWriter) Write(p []byte) (int, error) {
	if room := w.max - len(w.buf); room > 0 {
		w.buf = append(w.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}
