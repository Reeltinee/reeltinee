//go:build unix

package playback

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback/playbacktest"
)

// The test binary doubles as a fake FFmpeg and ffprobe (see playbacktest):
// when REELTINEE_FAKE is set, TestMain acts the part and exits instead of
// running tests.
func TestMain(m *testing.M) {
	playbacktest.Main()
	os.Exit(m.Run())
}

func argAfter(args []string, flag string) string { return playbacktest.ArgAfter(args, flag) }

// fakeEnv returns the environment that makes the test binary a fake.
func fakeEnv(t *testing.T, kind, mode string, extra ...string) ([]string, string) {
	dir := t.TempDir()
	return append([]string{"REELTINEE_FAKE=" + kind, "FAKE_MODE=" + mode, "FAKE_DIR=" + dir}, extra...), dir
}

// fakeLines reads a FAKE_DIR file.
func fakeLines(t *testing.T, dir, name string) []string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// fedPipes are the pipes ("video", "audio") the fake encoders running
// in dir, a session's directory, have had bytes on, waiting up to 3 s for
// all of want.
func fedPipes(t *testing.T, fake, dir string, want ...string) []string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var got []string
		for _, l := range fakeLines(t, fake, "pipes") {
			if name, wd, ok := strings.Cut(l, "\t"); ok && sameDir(wd, dir) && !slices.Contains(got, name) {
				got = append(got, name)
			}
		}
		if !slices.ContainsFunc(want, func(w string) bool { return !slices.Contains(got, w) }) || time.Now().After(deadline) {
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// sameDir reports whether a and b are the same directory, symlinks
// (macOS's /var) resolved.
func sameDir(a, b string) bool {
	if a == b {
		return true
	}
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

// fakeRuns returns the argument lists of every fake run so far.
func fakeRuns(t *testing.T, dir string) [][]string {
	var out [][]string
	for _, l := range fakeLines(t, dir, "args") {
		out = append(out, strings.Split(strings.ReplaceAll(l, "\x1e", "\n"), "\x1f"))
	}
	return out
}

// alive reports whether pid is a running (not zombie) process.
func alive(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true
	}
	// "pid (comm) S ...": the state follows the last ')'.
	s := string(b)
	if i := strings.LastIndexByte(s, ')'); i >= 0 && i+2 < len(s) {
		return s[i+2] != 'Z'
	}
	return true
}

// waitDead fails the test unless every PID in FAKE_DIR/name is gone soon.
func waitDead(t *testing.T, dir, name string) {
	t.Helper()
	for _, l := range fakeLines(t, dir, name) {
		pid, _ := strconv.Atoi(l)
		deadline := time.Now().Add(3 * time.Second)
		for alive(pid) {
			if time.Now().After(deadline) {
				syscall.Kill(pid, syscall.SIGKILL)
				t.Errorf("%s pid %d still running", name, pid)
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

// checkGoroutines fails the test if goroutines outlive it.
func checkGoroutines(t *testing.T) {
	t.Helper()
	before := runtime.NumGoroutine()
	t.Cleanup(func() {
		deadline := time.Now().Add(3 * time.Second)
		for runtime.NumGoroutine() > before {
			if time.Now().After(deadline) {
				buf := make([]byte, 1<<16)
				t.Errorf("goroutines: %d before, %d after\n%s", before, runtime.NumGoroutine(), buf[:runtime.Stack(buf, true)])
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}
