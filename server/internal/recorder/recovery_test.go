package recorder

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// The job survived a restart. Run 2's segment committed even though
// the recording's run counter still says 1.
func resumeCapture(t *testing.T) (*env, row) {
	t.Helper()
	e := newEnv(t, "", true)
	e.shutdown()
	got := laterRow(t, e)
	if _, err := e.st.W.Exec(`UPDATE native_recordings SET state='recording', runs=1, bytes=3, duration_ms=6000 WHERE id=?`, got.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.W.Exec(`INSERT INTO native_segments(recording_id,seq,name,duration_ms,bytes,discontinuity)
 VALUES (?,0,'r2-000000.ts',6000,3,0)`, got.ID); err != nil {
		t.Fatal(err)
	}
	x, err := e.rec.get(t.Context(), "iptv", got.ID)
	if err != nil {
		t.Fatal(err)
	}
	return e, x
}

func TestResumeCaptureTail(t *testing.T) {
	for gap, want := range map[time.Duration]source.RecordingState{4 * time.Second: source.RecordingCompleted, 10 * time.Minute: source.RecordingInterrupted} {
		t.Run(gap.String(), func(t *testing.T) {
			e, x := resumeCapture(t)
			now := x.Stop.Add(-gap)
			e.rec.retry = 0
			e.rec.now = func() time.Time { return now }
			calls := 0
			e.rec.open = func(context.Context, string, string) (string, func(), error) {
				calls++
				if calls == 2 {
					now = x.Stop
				}
				return "", nil, errors.New("channel down")
			}
			e.rec.record(t.Context(), &recording{id: x.ID}, x)
			got, err := e.rec.get(t.Context(), "iptv", x.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Runs != 4 {
				t.Errorf("run counter %d, want 4 after two attempts", got.Runs)
			}
			if got.State != want {
				t.Errorf("ended %s, want %s", got.State, want)
			}
		})
	}
}

func TestResumeCaptureReadError(t *testing.T) {
	e, x := resumeCapture(t)
	if _, err := e.st.W.Exec("ALTER TABLE native_segments RENAME TO unavailable_segments"); err != nil {
		t.Fatal(err)
	}
	now := x.Start
	e.rec.now = func() time.Time { return now }
	e.rec.open = func(context.Context, string, string) (string, func(), error) {
		t.Error("opened a capture without its segment history")
		now = x.Stop
		return "", nil, errors.New("channel down")
	}
	e.rec.record(t.Context(), &recording{id: x.ID}, x)
	if _, err := e.st.W.Exec("ALTER TABLE unavailable_segments RENAME TO native_segments"); err != nil {
		t.Fatal(err)
	}
	got, err := e.rec.get(t.Context(), "iptv", x.ID)
	if err != nil || got.State != source.RecordingActive || got.Runs != 1 {
		t.Fatalf("wanted untouched retryable job: %+v %v", got, err)
	}
}

// The worker still has sequence 0 while the database has committed it.
// Reconcile both the same segment and a later one arriving after a read failure.
func TestResumeCaptureCommit(t *testing.T) {
	for _, first := range []string{"r2-000000.ts", "r3-000000.ts"} {
		t.Run(first, func(t *testing.T) {
			e, x := resumeCapture(t)
			u := &uploader{r: e.rec, rec: &recording{id: x.ID}, id: x.ID}
			list := func(name string) {
				t.Helper()
				if err := u.list(t.Context(), segment{name: name, body: []byte("abc")}, 6*time.Second); err != nil {
					t.Fatal(err)
				}
			}
			list(first)
			if first == "r2-000000.ts" {
				list("r3-000000.ts")
			}
			list("r3-000001.ts")
			got, err := e.rec.get(t.Context(), "iptv", x.ID)
			if err != nil || got.Bytes != 9 || got.Duration != 18*time.Second || u.total != 9 || u.seq != 3 || u.breaks != 1 {
				t.Fatalf("after reconciliation: %+v, seq %d bytes %d breaks %d: %v", got, u.seq, u.total, u.breaks, err)
			}
			segs, err := e.rec.segments(t.Context(), x.ID)
			if err != nil || len(segs) != 3 || !segs[1].disc || segs[2].disc || segs[2].name != "r3-000001.ts" {
				t.Fatalf("segments %+v: %v", segs, err)
			}
		})
	}
}

func TestResumeCaptureLostSegment(t *testing.T) {
	e, x := resumeCapture(t)
	u, err := newUploader(t.Context(), e.rec, x, &recording{id: x.ID})
	if err != nil {
		t.Fatal(err)
	}
	// The upload succeeds but listing it fails. No later segment arrives.
	if _, err := e.st.W.Exec("ALTER TABLE native_segments RENAME TO unavailable_segments"); err != nil {
		u.abandon()
		t.Fatal(err)
	}
	name := "r2-000001.ts"
	u.lengths(map[string]time.Duration{name: 6 * time.Second})
	u.segment(name, []byte("def"))
	u.drain(t.Context())
	if _, err := e.st.W.Exec("ALTER TABLE unavailable_segments RENAME TO native_segments"); err != nil {
		t.Fatal(err)
	}
	if state, _ := u.outcome("", 0, ""); state != source.RecordingInterrupted || !u.skipped {
		t.Fatalf("lost final segment: %s, skipped %v", state, u.skipped)
	}
	if state, _ := u.outcome(source.RecordingStopped, 0, ""); state != source.RecordingStopped {
		t.Fatalf("explicit stop: %s", state)
	}
}
