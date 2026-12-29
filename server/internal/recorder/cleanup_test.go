package recorder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/store"
)

type cleanupProbe struct {
	Storage
	deleted, puts int
	body          string
}

func (p *cleanupProbe) DeletePrefix(context.Context, string) (int, error) { p.deleted++; return 1, nil }
func (p *cleanupProbe) Put(_ context.Context, _ string, b []byte, _ string) error {
	p.puts++
	if p.puts == 1 {
		return errors.New("storage unavailable")
	}
	p.body = string(b)
	return nil
}

func TestScheduleDefersStorage(t *testing.T) {
	e := newEnv(t, "", true, shared)
	e.shutdown()
	a, b := laterRow(t, e), laterRow(t, e)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.st.W.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE native_recordings SET state='failed', error='being deleted' WHERE id=?", a.ID)
	exec("UPDATE native_recordings SET state='recording', bytes=3 WHERE id=?", b.ID)
	exec("INSERT INTO native_segments(recording_id,seq,name,duration_ms,bytes) VALUES (?,0,'r1-000000.ts',6000,3)", b.ID)
	p := &cleanupProbe{Storage: e.rec.storage}
	e.rec.storage = p
	e.rec.now = func() time.Time { return b.Stop }
	e.rec.startDue(t.Context(), store.Term{})
	if p.deleted != 0 || p.puts != 0 {
		t.Fatalf("scheduler called storage: %+v", p)
	}
	for range 3 {
		e.rec.cleanup(t.Context(), store.Term{})
	}
	if p.deleted != 1 || p.puts != 2 || !strings.Contains(p.body, "#EXT-X-ENDLIST") {
		t.Fatalf("cleanup: %+v", p)
	}
}

func TestCleanupWaitsForRemovedSource(t *testing.T) {
	e := newEnv(t, "", true)
	e.shutdown()
	if _, err := e.st.W.Exec("INSERT INTO recording_cleanup (id) VALUES ('n-old')"); err != nil {
		t.Fatal(err)
	}
	p := &cleanupProbe{Storage: e.rec.storage}
	e.rec.storage = p
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.rec.runs["n-old"] = &recording{cancel: cancel}
	e.rec.cleanup(t.Context(), store.Term{})
	if ctx.Err() == nil || p.deleted != 0 {
		t.Fatal("writer must stop before deletion")
	}
	delete(e.rec.runs, "n-old")
	for range 2 {
		e.rec.cleanup(t.Context(), store.Term{})
	}
	if p.deleted != 1 {
		t.Fatalf("deleted %d times", p.deleted)
	}
}

// Files of a source removed before the cleanup list existed stay: the
// upgrade queues nothing, and cleanup only touches what is queued.
func TestCleanupLeavesUnknownFiles(t *testing.T) {
	e := newEnv(t, "", true, shared)
	e.shutdown()
	var n int
	if err := e.st.R.QueryRow("SELECT count(*) FROM recording_cleanup").Scan(&n); err != nil || n != 0 {
		t.Fatalf("a new list holds %d, %v", n, err)
	}
	key := e.rec.key("n-orphan", "r1-000000.ts")
	if err := e.rec.storage.Put(t.Context(), key, []byte("old"), "video/mp2t"); err != nil {
		t.Fatal(err)
	}
	p := &cleanupProbe{Storage: e.rec.storage}
	e.rec.storage = p
	e.rec.startDue(t.Context(), store.Term{})
	for range 3 {
		e.rec.cleanup(t.Context(), store.Term{})
	}
	if p.deleted != 0 {
		t.Fatalf("cleanup deleted %d times", p.deleted)
	}
	if _, err := os.Stat(filepath.Join(e.dir, filepath.FromSlash(key))); err != nil {
		t.Fatal(err)
	}
}
