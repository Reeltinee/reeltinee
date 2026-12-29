//go:build unix

package playback

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A source whose clock jumps before the first segment restarts the
// pipeline while the channel is still starting. The start waits for the
// new run instead of taking the old one's end for a failure, and answers
// only once the new one plays.
func TestLiveStartOutlivesEarlyJump(t *testing.T) {
	for name, raw := range map[string]bool{"raw": true, "encoder": false} {
		t.Run(name, func(t *testing.T) {
			checkGoroutines(t)
			tm := rawManager(t, "FAKE_PTS_JUMP=2", "FAKE_PTS_JUMP_SECONDS=46", "FAKE_HOLD=1")
			var s *Session
			done := make(chan error, 1)
			go func() {
				var err error
				s, err = tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k", RawOnly: raw})
				done <- err
			}()
			answersOncePlayable(t, tm, startingSession(t, tm), 2, done)
			defer s.Stop()
			if _, ok := tm.Get(s.ID()); !ok {
				t.Fatal("the session ended")
			}
			if logs := tm.logs.String(); strings.Contains(logs, "exited before the first segments") {
				t.Errorf("a replaced run logged as failed:\n%s", logs)
			}
		})
	}
}

// The encoder a raw-only channel starts later (EnableHLS) outlives an
// early jump too.
func TestEnableHLSOutlivesEarlyJump(t *testing.T) {
	checkGoroutines(t)
	tm := rawManager(t, "FAKE_HOLD=1")
	letGo(t, tm)
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k", RawOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if err := os.Remove(filepath.Join(tm.fake, "go")); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.EnableHLS(context.Background()) }()
	waitRun(t, tm, s, 2)
	// The jump, as the encoder's run is starting.
	if !s.sourceJumped(s.current(), 46*time.Second, clockSeam{}) {
		t.Fatal("no restart")
	}
	answersOncePlayable(t, tm, s, 3, done)
	if _, ok := tm.Get(s.ID()); !ok {
		t.Error("the session ended")
	}
}

// The jump led to a provider with other stream numbers: the run in the
// first one's place finds its streams gone. Its waiter starts the next, but
// is held here until the start has seen the failure first: the start then
// begins the next run itself.
func TestLiveStartOutlivesJumpToMovedStreams(t *testing.T) {
	for name, raw := range map[string]bool{"raw": true, "encoder": false} {
		t.Run(name, func(t *testing.T) {
			checkGoroutines(t)
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			h := &pauseHandler{pause: "playback: ffmpeg failed", entered: make(chan struct{}), release: make(chan struct{})}
			h.on.Store(true)
			tm := newManager(t, "forever", func(c *Config) {
				c.FFprobe = exe
				h.Handler = c.Log.Handler()
				c.Log = slog.New(h)
			}, "FAKE_PTS_JUMP=2", "FAKE_PTS_JUMP_SECONDS=46", "FAKE_STREAMS_MOVED=1", "FAKE_HOLD=1")
			defer h.resume()
			var s *Session
			done := make(chan error, 1)
			go func() {
				var err error
				s, err = tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k", RawOnly: raw})
				done <- err
			}()
			starting := startingSession(t, tm)
			h.waitEntered(t)
			waitRun(t, tm, starting, 3)
			h.resume()
			answersOncePlayable(t, tm, starting, 3, done)
			s.Stop()
		})
	}
}

// answersOncePlayable fails the test unless the start that done reports
// waits while run n of s has no segments, and succeeds once it plays.
func answersOncePlayable(t *testing.T, tm testManager, s *Session, n int, done <-chan error) {
	t.Helper()
	waitRun(t, tm, s, n)
	select {
	case err := <-done:
		t.Fatalf("answered before run %d had segments: %v; logs:\n%s", n, err, tm.logs.String())
	case <-time.After(200 * time.Millisecond):
	}
	letGo(t, tm)
	if err := <-done; err != nil {
		t.Fatalf("start: %v; logs:\n%s", err, tm.logs.String())
	}
	// Ready at the first look: a wait that is already over.
	over, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.waitReady(over, s.current(), time.Minute); err != nil || s.current().n != n {
		t.Errorf("answered with run %d, playable: %v; want run %d", s.current().n, err, n)
	}
}

// A source that jumps again in the new run doesn't loop: the restart
// budget refuses the second restart and the start ends with that run.
func TestLiveStartSecondJumpDoesNotLoop(t *testing.T) {
	checkGoroutines(t)
	tm := rawManager(t, "FAKE_PTS_JUMP=2", "FAKE_PTS_JUMP_SECONDS=46", "FAKE_PTS_JUMP_AGAIN=1")
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k", RawOnly: true})
	if err != nil {
		t.Fatalf("start: %v; logs:\n%s", err, tm.logs.String())
	}
	defer s.Stop()
	waitLog(t, tm, "restart budget is spent")
	if n := len(ingestRuns(t, tm.fake)); n != 2 || s.current().n != 2 {
		t.Errorf("%d ingests, run %d, want 2 and 2", n, s.current().n)
	}
}

// Every run a start waits for shares one time limit, however often the
// run is replaced.
func TestLiveStartReplacedKeepsTimeLimit(t *testing.T) {
	checkGoroutines(t)
	const limit = time.Second
	tm := newManager(t, "silent", func(c *Config) { c.StartTimeout = limit })
	replaced := make(chan struct{})
	go func() {
		defer close(replaced)
		s := startingSession(t, tm)
		time.Sleep(limit / 2)
		s.restartLive(s.current(), "test")
	}()
	began := time.Now()
	_, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k"})
	took := time.Since(began)
	<-replaced
	if !errors.Is(err, ErrFailed) {
		t.Fatalf("err = %v", err)
	}
	if n := strings.Count(tm.logs.String(), "live pipeline restarted"); n != 1 {
		t.Fatalf("%d restarts, want 1", n)
	}
	// A limit of its own for the new run would end at 1.5 times the limit;
	// stopping takes up to StopGrace on top.
	if took < limit || took >= limit+limit/2 {
		t.Errorf("took %s, want about %s", took, limit)
	}
}

// An FFmpeg that fails on its own still fails the start at once.
func TestLiveStartFailureIsImmediate(t *testing.T) {
	for name, raw := range map[string]bool{"raw": true, "encoder": false} {
		t.Run(name, func(t *testing.T) {
			checkGoroutines(t)
			tm := newManager(t, "fail", func(c *Config) { c.StartTimeout = 30 * time.Second })
			began := time.Now()
			_, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k", RawOnly: raw})
			if !errors.Is(err, ErrFailed) {
				t.Fatalf("err = %v", err)
			}
			if took := time.Since(began); took > 5*time.Second {
				t.Errorf("took %s", took)
			}
			if n := len(ingestRuns(t, tm.fake)); n > 1 {
				t.Errorf("%d ingests, want 1 at most", n)
			}
			if !strings.Contains(tm.logs.String(), "exited before the first segments") {
				t.Error("the failure wasn't logged")
			}
		})
	}
}

// A viewer who leaves while the start waits for the new run frees the
// source at once: the run's processes are gone when StartLive returns.
func TestLiveStartLeftDuringReplacement(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "silent", func(c *Config) { c.StartTimeout = 30 * time.Second })
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	left := make(chan time.Time, 1)
	go func() {
		s := startingSession(t, tm)
		s.restartLive(s.current(), "test")
		time.Sleep(50 * time.Millisecond) // the start waits for run 2 now
		left <- time.Now()
		leave()
	}()
	_, err := tm.StartLive(ctx, liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if took := time.Since(<-left); took > 3*time.Second {
		t.Errorf("leaving took %s", took)
	}
	if n := strings.Count(tm.logs.String(), "live pipeline restarted"); n != 1 {
		t.Errorf("%d restarts, want 1", n)
	}
	waitDead(t, tm.fake, "pids")
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if len(tm.sessions) != 0 {
		t.Errorf("%d sessions left", len(tm.sessions))
	}
}

// The handover from one run to the next hides neither the viewer leaving
// nor the time limit, wherever the restart is: about to start the new run,
// or with it in place and playable.
func TestLiveStartEndsDuringHandover(t *testing.T) {
	for _, at := range []string{"playback: starting ingest", "playback: live pipeline restarted"} {
		for _, leaves := range []bool{true, false} {
			t.Run(strings.TrimPrefix(at, "playback: ")+map[bool]string{true: "/leaves", false: "/limit"}[leaves], func(t *testing.T) {
				checkGoroutines(t)
				limit := 30 * time.Second
				if !leaves {
					limit = 700 * time.Millisecond
				}
				// The encoder needs a second for its two segments.
				h := &pauseHandler{pause: at, entered: make(chan struct{}), release: make(chan struct{})}
				tm := newManager(t, "forever", func(c *Config) {
					c.StartTimeout = limit
					h.Handler = c.Log.Handler()
					c.Log = slog.New(h)
				}, "FAKE_DELAY=500ms")
				ctx, leave := context.WithCancel(context.Background())
				defer leave()
				done := make(chan error, 1)
				began := time.Now()
				go func() {
					_, err := tm.StartLive(ctx, liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k"})
					done <- err
				}()
				s := startingSession(t, tm)
				restarted := make(chan struct{})
				h.on.Store(true)
				go func() {
					defer close(restarted)
					s.restartLive(s.current(), "test")
				}()
				defer func() { <-restarted }()
				defer h.resume()
				h.waitEntered(t)
				want, from, most := ErrFailed, began, limit+time.Second
				if leaves {
					leave()
					want, from, most = context.Canceled, time.Now(), time.Second
				}
				select {
				case err := <-done:
					if !errors.Is(err, want) {
						t.Fatalf("err = %v, want %v", err, want)
					}
				case <-time.After(time.Until(from.Add(most))):
					t.Fatal("the start still waits on the paused restart")
				}
				// Nothing reads the source, though the restart is still paused.
				waitDead(t, tm.fake, "pids")
				if _, ok := tm.Get(s.ID()); ok {
					t.Error("the session is still there")
				}
				h.resume()
				<-restarted
				waitDead(t, tm.fake, "pids")
			})
		}
	}
}

// movedStart starts a channel whose clock jumps to a provider with other
// stream numbers, no segment written until letGo, the log held at pause. It
// returns once that is reached.
func movedStart(t *testing.T, raw bool, limit time.Duration, pause string) (tm testManager, s *Session, h *pauseHandler, leave func(), done <-chan error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h = &pauseHandler{pause: pause, entered: make(chan struct{}), release: make(chan struct{})}
	h.on.Store(true)
	tm = newManager(t, "forever", func(c *Config) {
		c.FFprobe = exe
		c.StartTimeout = limit
		h.Handler = c.Log.Handler()
		c.Log = slog.New(h)
	}, "FAKE_PTS_JUMP=2", "FAKE_PTS_JUMP_SECONDS=46", "FAKE_STREAMS_MOVED=1", "FAKE_HOLD=1")
	t.Cleanup(h.resume) // before the Manager closes, which waits for the restart
	ctx, leave := context.WithCancel(context.Background())
	t.Cleanup(leave)
	ended := make(chan error, 1)
	go func() {
		_, err := tm.StartLive(ctx, liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k", RawOnly: raw})
		ended <- err
	}()
	s = startingSession(t, tm)
	h.waitEntered(t)
	return tm, s, h, leave, ended
}

// A viewer who left, or a limit that passed, before the start took over the
// run its waiter began for the moved streams ends it, though that run plays
// by then.
func TestLiveStartEndsBeforeMovedStreamsRetry(t *testing.T) {
	for name, raw := range map[string]bool{"raw": true, "encoder": false} {
		for _, leaves := range []bool{true, false} {
			t.Run(name+map[bool]string{true: "/leaves", false: "/limit"}[leaves], func(t *testing.T) {
				checkGoroutines(t)
				limit, want := 30*time.Second, context.Canceled
				if !leaves {
					limit, want = 1500*time.Millisecond, ErrFailed
				}
				tm, s, h, leave, done := movedStart(t, raw, limit, "playback: starting again")
				// startReadyRun starts its clock after the first run launches.
				// At the retry pause that clock is running, regardless of how
				// long manager setup and the launch took on a busy machine.
				expiredBy := time.Now().Add(limit)
				waitRun(t, tm, s, 3)
				if leaves {
					leave()
				}
				letGo(t, tm)
				if err := s.waitReady(context.Background(), s.current(), 5*time.Second); err != nil {
					t.Fatalf("run 3: %v", err)
				}
				if !leaves {
					time.Sleep(time.Until(expiredBy))
				}
				h.resume()
				if err := <-done; !errors.Is(err, want) {
					t.Errorf("err = %v, want %v", err, want)
				}
				if _, ok := tm.Get(s.ID()); ok {
					t.Error("the session is still there")
				}
				waitDead(t, tm.fake, "pids")
			})
		}
	}
}

// Time the retry for moved streams spends waiting for a restart to finish
// counts toward the start's one limit.
func TestLiveStartMovedStreamsRetryKeepsTimeLimit(t *testing.T) {
	for name, raw := range map[string]bool{"raw": true, "encoder": false} {
		t.Run(name, func(t *testing.T) {
			checkGoroutines(t)
			const limit = 2 * time.Second
			began := time.Now()
			// The restart that began run 2 holds its lock.
			tm, _, h, _, done := movedStart(t, raw, limit, "playback: live pipeline restarted")
			waitLog(t, tm, "playback: starting again")
			time.Sleep(time.Until(began.Add(limit * 6 / 10)))
			h.resume()
			err := <-done
			// Spent twice, the limit would end past 1.5 times it.
			if took := time.Since(began); !errors.Is(err, ErrFailed) || took < limit || took >= limit*14/10 {
				t.Errorf("err = %v after %s, want ErrFailed after about %s", err, took, limit)
			}
		})
	}
}

// pauseHandler holds the first record with the message pause, once on is
// set, until release is closed.
type pauseHandler struct {
	slog.Handler
	pause            string
	on               atomic.Bool
	entered, release chan struct{}
	resumed          sync.Once
}

func (h *pauseHandler) resume() { h.resumed.Do(func() { close(h.release) }) }

func (h *pauseHandler) waitEntered(t *testing.T) {
	t.Helper()
	select {
	case <-h.entered:
	case <-time.After(5 * time.Second):
		h.resume()
		t.Fatalf("%q was never logged", h.pause)
	}
}

func (h *pauseHandler) Handle(ctx context.Context, rec slog.Record) error {
	if rec.Message == h.pause && h.on.CompareAndSwap(true, false) {
		close(h.entered)
		<-h.release
	}
	return h.Handler.Handle(ctx, rec)
}

// letGo lets the fakes held by FAKE_HOLD write.
func letGo(t *testing.T, tm testManager) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tm.fake, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// waitRun waits until run n of s is in place.
func waitRun(t *testing.T, tm testManager, s *Session, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for s.current().n < n {
		if time.Now().After(deadline) {
			t.Fatalf("no run %d; logs:\n%s", n, tm.logs.String())
		}
		time.Sleep(time.Millisecond)
	}
}

// startingSession is tm's only session, once its first run is in place.
func startingSession(t *testing.T, tm testManager) *Session {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tm.mu.Lock()
		for _, s := range tm.sessions {
			if s.current() != nil {
				tm.mu.Unlock()
				return s
			}
		}
		tm.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	panic("no session started")
}

func waitLog(t *testing.T, tm testManager, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(tm.logs.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("no %q; logs:\n%s", want, tm.logs.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
