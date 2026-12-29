//go:build unix

package api

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/recorder"
)

// slowStorage is storage whose segment uploads take delay, as an S3
// bucket's do from a home uplink, while the GPU converts in seconds. It
// notes the most finished segments seen waiting in scratch space.
type slowStorage struct {
	recorder.Storage
	delay time.Duration
	// scratch is the copy's scratch directory, once known.
	mu         sync.Mutex
	scratch    string
	maxWaiting int
	puts       int
}

func (s *slowStorage) Put(ctx context.Context, key string, body []byte, ct string) error {
	if strings.HasSuffix(key, ".m4s") {
		s.mu.Lock()
		if s.scratch != "" {
			waiting, _ := filepath.Glob(filepath.Join(s.scratch, "*.m4s"))
			s.maxWaiting = max(s.maxWaiting, len(waiting))
		}
		s.puts++
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.delay):
		}
	}
	return s.Storage.Put(ctx, key, body, ct)
}

// newSlowDLFixture is newDLFixture with uploads taking delay each.
func newSlowDLFixture(t *testing.T, delay time.Duration, env ...string) (*dlFixture, *slowStorage) {
	t.Helper()
	dir := t.TempDir()
	st, err := recorder.NewDirStorage(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	slow := &slowStorage{Storage: st, delay: delay}
	f := newFixtureWith(t, 0, mp4Probe, func(o *Options) { o.DownloadStorage = slow }, env...)
	return &dlFixture{jfFixture: newJFFixture(t, f), dir: dir}, slow
}

// setFor sets *p to v for the test.
func setFor[T any](t *testing.T, p *T, v T) {
	old := *p
	*p = v
	t.Cleanup(func() { *p = old })
}

// startCopy queues Heat at 720p for Ann and makes it in the background.
func (x *dlFixture) startCopy(slow *slowStorage) (Download, <-chan error) {
	x.t.Helper()
	ctx := context.Background()
	w := x.do("POST", "/api/v1/downloads", x.ann, map[string]any{"item": x.heat.String(), "height": 720})
	expect(x.t, w, http.StatusCreated, "")
	dl := decode[Download](x.t, w)
	if slow != nil {
		slow.mu.Lock()
		slow.scratch = filepath.Join(x.mgr.WorkDir(), "download-"+dl.ID)
		slow.mu.Unlock()
	}
	rows, err := x.svc.downloadRows(ctx, `WHERE d.id = ?`, dl.ID)
	if err != nil || len(rows) != 1 {
		x.t.Fatal(rows, err)
	}
	set, _ := x.svc.downloadSettings(ctx)
	done := make(chan error, 1)
	go func() { done <- x.svc.makeDownload(ctx, &rows[0], set) }()
	return dl, done
}

// The conversion finishes long before its uploads do (a GPU against a
// home uplink): the copy's progress still moves with every few segments
// uploaded, and doesn't sit where it was when FFmpeg exited until the
// last segment is up.
func TestDownloadProgressWhileUploading(t *testing.T) {
	setFor(t, &downloadPoll, 50*time.Millisecond)
	x, _ := newSlowDLFixture(t, 40*time.Millisecond, "FAKE_MODE=ok", "FAKE_SEGMENTS=25", "FAKE_DELAY=1ms")
	dl, done := x.startCopy(nil)
	seen := map[float64]bool{}
	deadline := time.After(20 * time.Second)
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("copy: %v", err)
			}
			got := x.list(x.ann).Downloads[0]
			if got.ID != dl.ID || got.State != downloadReady || got.DurationMs != 100000 {
				t.Fatalf("finished %+v", got)
			}
			// 25 uploads of 40 ms with a write every 50 ms.
			if len(seen) < 5 {
				t.Fatalf("progress written only %d times while uploading: %v", len(seen), seen)
			}
			return
		case <-deadline:
			t.Fatal("copy never finished")
		case <-time.After(10 * time.Millisecond):
		}
		if d := x.list(x.ann).Downloads[0]; d.State == downloadPreparing && d.Progress > 0 {
			seen[d.Progress] = true
		}
	}
}

// A copy deleted while its segments upload stops at once, not after the
// rest of the film is up.
func TestDownloadDeletedWhileUploading(t *testing.T) {
	setFor(t, &downloadPoll, 50*time.Millisecond)
	x, slow := newSlowDLFixture(t, 100*time.Millisecond, "FAKE_MODE=ok", "FAKE_SEGMENTS=25", "FAKE_DELAY=1ms")
	dl, done := x.startCopy(nil)
	deadline := time.Now().Add(10 * time.Second)
	for x.list(x.ann).Downloads[0].Progress == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no progress")
		}
		time.Sleep(10 * time.Millisecond)
	}
	expect(t, x.do("DELETE", "/api/v1/downloads/"+dl.ID, x.ann, nil), http.StatusNoContent, "")
	deleted := time.Now()
	select {
	case err := <-done:
		if !errors.Is(err, errSuperseded) {
			t.Fatalf("copy ended with %v", err)
		}
		if took := time.Since(deleted); took > time.Second {
			t.Errorf("stopped %v after the delete", took)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("deleted copy kept uploading")
	}
	slow.mu.Lock()
	defer slow.mu.Unlock()
	if slow.puts >= 25 {
		t.Errorf("every segment uploaded (%d) after the delete", slow.puts)
	}
}

// FFmpeg waits while too many finished segments wait for upload, so the
// scratch disk holds a few segments, not the whole copy.
func TestDownloadPausesFFmpegForUploads(t *testing.T) {
	setFor(t, &downloadPoll, 20*time.Millisecond)
	setFor(t, &downloadBacklog, 4)
	x, slow := newSlowDLFixture(t, 40*time.Millisecond, "FAKE_MODE=ok", "FAKE_SEGMENTS=25", "FAKE_DELAY=15ms")
	_, done := x.startCopy(slow)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("copy: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("copy never finished")
	}
	if got := x.list(x.ann).Downloads[0]; got.State != downloadReady || got.DurationMs != 100000 {
		t.Fatalf("finished %+v", got)
	}
	slow.mu.Lock()
	defer slow.mu.Unlock()
	// The backlog, the one uploading, and what FFmpeg writes before the
	// pause lands.
	if slow.maxWaiting > downloadBacklog+3 {
		t.Errorf("%d segments waited in scratch space (backlog %d)", slow.maxWaiting, downloadBacklog)
	}
}

// FFmpeg that stops writing segments without exiting (a hung source read
// or GPU) fails the attempt instead of leaving the copy preparing for
// ever; once every attempt has, the member sees the copy failed, with a
// reason.
func TestDownloadStalledFails(t *testing.T) {
	setFor(t, &downloadPoll, 20*time.Millisecond)
	setFor(t, &downloadStall, 300*time.Millisecond)
	x := newDLFixture(t, 0, mp4Probe, "FAKE_MODE=stall", "FAKE_SEGMENTS=2")
	ctx := context.Background()
	dl, done := x.startCopy(nil)
	select {
	case err := <-done:
		var je *jobError
		if !errors.As(err, &je) || !strings.Contains(je.msg, "stalled") || je.permanent {
			t.Fatalf("stalled copy ended with %v", err)
		}
		rows, readErr := x.svc.downloadRows(ctx, "WHERE d.id=?", dl.ID)
		if readErr != nil || len(rows) != 1 {
			t.Fatalf("read stalled job: %v", readErr)
		}
		x.svc.requeueDownload(ctx, rows[0], true, false, err.Error()) // as the worker does
	case <-time.After(10 * time.Second):
		t.Fatal("stalled copy never ended")
	}
	if got := x.list(x.ann).Downloads[0]; got.State != downloadQueued || got.Error == "" {
		t.Fatalf("after one stalled attempt: %+v", got)
	}
	// Through the worker: each attempt left fails the same way.
	for range maxDownloadAttempts - 1 {
		finished := make(chan struct{})
		go func() { x.svc.nextDownload(ctx); close(finished) }()
		select {
		case <-finished:
		case <-time.After(10 * time.Second):
			t.Fatal("stalled copy never ended")
		}
	}
	got := x.list(x.ann).Downloads[0]
	if got.State != downloadFailed || got.Error == "" {
		t.Fatalf("after every attempt stalled: %+v", got)
	}
}
