//go:build unix

package playback

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/id"
)

type testManager struct {
	*Manager
	fake string // FAKE_DIR
	logs *syncBuffer
}

func newManager(t *testing.T, mode string, tweak func(*Config), env ...string) testManager {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fenv, fake := fakeEnv(t, "ffmpeg", mode, append([]string{"FAKE_SECRET=" + secretAuth}, env...)...)
	logs := &syncBuffer{}
	c := Config{
		FFmpeg:       exe,
		WorkDir:      t.TempDir(),
		Env:          fenv,
		Policy:       testPolicy,
		StartTimeout: 5 * time.Second,
		SeekTimeout:  5 * time.Second,
		SegmentWait:  2 * time.Second,
		StopGrace:    300 * time.Millisecond,
		IdleTimeout:  time.Minute,
		Log:          slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	if tweak != nil {
		tweak(&c)
	}
	m, err := NewManager(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		m.Close(context.Background())
		waitDead(t, fake, "pids")
		waitDead(t, fake, "children")
		assertNoSecrets(t, "log", logs.String())
	})
	return testManager{m, fake, logs}
}

func TestStartRemuxAndStop(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "forever", nil)
	s, err := tm.Start(context.Background(), request(t, "u1", remuxDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	in := s.Info()
	if !in.Running || in.Offset != 0 || in.Ready < 8*time.Second || in.Method != Remux {
		t.Errorf("info = %+v", in)
	}
	if len(in.Subtitles) != 1 || in.Subtitles[0].File != "sub0.vtt" || in.Subtitles[0].Playlist != "sub0.m3u8" {
		t.Errorf("subtitles = %+v", in.Subtitles)
	}
	for _, f := range []string{MasterPlaylist, "r1_video.m3u8", "r1_init.mp4", "r1_seg000000.m4s", "r1_sub0.vtt"} {
		if _, err := os.Stat(filepath.Join(s.dir, f)); err != nil {
			t.Error(err)
		}
	}
	args := fakeRuns(t, tm.fake)[0]
	if argAfter(args, "-c:v") != "copy" || argAfter(args, "-c:a") != "copy" || slices.Contains(args, "-ss") {
		t.Errorf("args = %q", args)
	}
	if got, ok := tm.Get(s.ID()); !ok || got != s {
		t.Error("Get doesn't find the session")
	}
	if err := tm.Stop(s.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.dir); !os.IsNotExist(err) {
		t.Errorf("session directory left behind: %v", err)
	}
	if _, ok := tm.Get(s.ID()); ok {
		t.Error("stopped session still listed")
	}
	if err := tm.Stop(s.ID()); !errors.Is(err, ErrNotFound) {
		t.Errorf("second stop: %v", err)
	}
	s.Stop() // idempotent
	waitDead(t, tm.fake, "pids")
}

func TestStartAtOffset(t *testing.T) {
	tm := newManager(t, "forever", nil)
	req := request(t, "u1", transcodeDecision(t))
	req.StartAt = 90*time.Second + 500*time.Millisecond
	s, err := tm.Start(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if got := argAfter(fakeRuns(t, tm.fake)[0], "-ss"); got != "90.5" {
		t.Errorf("-ss %s", got)
	}
	if s.Info().Offset != req.StartAt {
		t.Errorf("offset %v", s.Info().Offset)
	}
}

func TestStartFailureIsRedacted(t *testing.T) {
	tm := newManager(t, "fail", nil)
	req := request(t, "u1", remuxDecision(t))
	req.Source = "src1"
	_, err := tm.Start(context.Background(), req)
	if !errors.Is(err, ErrFailed) {
		t.Fatalf("err = %v", err)
	}
	assertNoSecrets(t, "error", err.Error())
	if !strings.Contains(tm.logs.String(), "403 Forbidden") {
		t.Errorf("stderr not logged:\n%s", tm.logs.String())
	}
	// The log names what failed: the source, the item and the method.
	for _, want := range []string{"exited before the first segments", "source=src1", "item=item-u1", "method=remux"} {
		if !strings.Contains(tm.logs.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, tm.logs.String())
		}
	}
	if !strings.Contains(tm.logs.String(), "provider.example/movie/***/***/42.mkv?***") {
		t.Errorf("redacted URL not logged:\n%s", tm.logs.String())
	}
	if len(tm.Sessions()) != 0 {
		t.Error("failed session still listed")
	}
	entries, _ := os.ReadDir(tm.c.WorkDir)
	if len(entries) != 0 {
		t.Errorf("work directory not cleaned: %v", entries)
	}
}

func TestDiagnosticsAreRedacted(t *testing.T) {
	tm := newManager(t, "latefail", nil, "FAKE_SEGMENTS=2", "FAKE_DELAY=10ms")
	s, err := tm.Start(context.Background(), request(t, "u1", remuxDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for s.Info().Running && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	d := s.Diagnostics()
	if !strings.Contains(d, "Connection reset") || !strings.Contains(d, "***") {
		t.Errorf("diagnostics = %q", d)
	}
	assertNoSecrets(t, "diagnostics", d)
	if s.Info().Complete {
		t.Error("a failed run is not complete")
	}
}

func TestStartTimeoutKillsFFmpeg(t *testing.T) {
	tm := newManager(t, "silent", func(c *Config) { c.StartTimeout = 300 * time.Millisecond })
	start := time.Now()
	_, err := tm.Start(context.Background(), request(t, "u1", remuxDecision(t)))
	if !errors.Is(err, ErrFailed) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("start took %v", time.Since(start))
	}
	waitDead(t, tm.fake, "pids")
}

// A viewer who leaves while FFmpeg starts releases it
// (ffmpeg_session_test.test_archive_cancelled_startup_releases_encoder).
func TestStartCancelledReleasesFFmpeg(t *testing.T) {
	tm := newManager(t, "silent", nil)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	_, err := tm.Start(ctx, request(t, "u1", remuxDecision(t)))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if len(tm.Sessions()) != 0 {
		t.Error("canceled session still listed")
	}
	waitDead(t, tm.fake, "pids")
}

func TestStartRefuses(t *testing.T) {
	tm := newManager(t, "forever", nil)
	live := request(t, "u1", remuxDecision(t))
	live.Stream.Live = true
	direct := request(t, "u1", remuxDecision(t))
	direct.Decision.Method = Direct
	loop := request(t, "u1", remuxDecision(t))
	loop.Stream.URL = "http://127.0.0.1:8080/movie/x.mkv"
	for _, c := range []struct {
		name string
		req  StartRequest
		want error
	}{{"live", live, ErrLive}, {"direct", direct, ErrNoSession}} {
		if _, err := tm.Start(context.Background(), c.req); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	if _, err := tm.Start(context.Background(), loop); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Errorf("loopback: err = %v", err)
	}
	if runs := fakeRuns(t, tm.fake); len(runs) != 0 {
		t.Errorf("ffmpeg ran %d times", len(runs))
	}
}

func TestSeekWithinRunKeepsFFmpeg(t *testing.T) {
	tm := newManager(t, "forever", nil)
	s, err := tm.Start(context.Background(), request(t, "u1", remuxDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	// Written, and a little ahead of the encoder: both within the run.
	for _, at := range []time.Duration{4 * time.Second, s.Info().Ready + 5*time.Second} {
		res, err := s.Seek(context.Background(), at)
		if err != nil {
			t.Fatal(err)
		}
		if res.Restarted || res.Offset != 0 {
			t.Errorf("seek %v: %+v", at, res)
		}
	}
	if n := len(fakeRuns(t, tm.fake)); n != 1 {
		t.Errorf("%d runs, want 1", n)
	}
}

// A seek a little ahead of the encoder answers once the run has written
// the target (plus a second), so the player's next playlist read has it.
func TestSeekAheadWaitsForTheEncoder(t *testing.T) {
	tm := newManager(t, "forever", nil, "FAKE_DELAY=150ms")
	s, err := tm.Start(context.Background(), request(t, "u1", transcodeDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	at := s.Info().Ready + 5*time.Second
	res, err := s.Seek(context.Background(), at)
	if err != nil {
		t.Fatal(err)
	}
	if res.Restarted || res.Offset != 0 {
		t.Errorf("seek: %+v", res)
	}
	if in := s.Info(); in.Ready < at+seekReachRoom {
		t.Errorf("answered with %v written, want ≥ %v", in.Ready, at+seekReachRoom)
	}
	if n := len(fakeRuns(t, tm.fake)); n != 1 {
		t.Errorf("%d runs, want 1", n)
	}
}

// An encoder that stops writing doesn't hold the answer past seekReachWait,
// and the wait doesn't hold up a later seek that restarts the run.
func TestSeekAheadWaitIsBounded(t *testing.T) {
	old := seekReachWait
	seekReachWait = 300 * time.Millisecond
	t.Cleanup(func() { seekReachWait = old })
	tm := newManager(t, "stall", nil, "FAKE_SEGMENTS=2")
	s, err := tm.Start(context.Background(), request(t, "u1", transcodeDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	res, err := s.Seek(context.Background(), s.Info().Ready+2*time.Second)
	if err != nil || res.Restarted {
		t.Fatalf("seek: %+v, %v", res, err)
	}
	if d := time.Since(t0); d < 250*time.Millisecond || d > 3*time.Second {
		t.Errorf("answered after %v, want about %v", d, seekReachWait)
	}

	seekReachWait = time.Minute
	first := make(chan time.Duration, 1)
	go func() {
		t1 := time.Now()
		s.Seek(context.Background(), s.Info().Ready+2*time.Second)
		first <- time.Since(t1)
	}()
	time.Sleep(200 * time.Millisecond)
	t2 := time.Now()
	res, err = s.Seek(context.Background(), 30*time.Minute)
	if err != nil || !res.Restarted {
		t.Fatalf("restart: %+v, %v", res, err)
	}
	if d := time.Since(t2); d > 3*time.Second {
		t.Errorf("restart waited %v behind the first seek", d)
	}
	select {
	case d := <-first:
		if d > 5*time.Second {
			t.Errorf("first seek answered after %v", d)
		}
	case <-time.After(5 * time.Second):
		t.Error("first seek still waiting after its run was replaced")
	}
}

// A seek beyond what is written restarts FFmpeg at the new position and
// drops the old run's files (ffmpeg_session.seek_transcode).
func TestSeekRestartsFFmpeg(t *testing.T) {
	tm := newManager(t, "forever", nil)
	s, err := tm.Start(context.Background(), request(t, "u1", transcodeDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Seek(context.Background(), 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Restarted || res.Offset != 30*time.Minute {
		t.Errorf("seek: %+v", res)
	}
	runs := fakeRuns(t, tm.fake)
	if len(runs) != 2 || argAfter(runs[1], "-ss") != "1800" || runs[1][len(runs[1])-1] != "r2_video.m3u8" {
		t.Fatalf("runs = %q", runs)
	}
	if pids := fakeLines(t, tm.fake, "pids"); !alive(atoi(pids[1])) || alive(atoi(pids[0])) {
		t.Errorf("first run should be stopped, second running")
	}
	entries, _ := os.ReadDir(s.dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "r1_") {
			t.Errorf("old run's %s left behind", e.Name())
		}
	}
	if in := s.Info(); in.Offset != 30*time.Minute || !in.Running {
		t.Errorf("info = %+v", in)
	}

	// Back before the new run's start: another restart.
	res, err = s.Seek(context.Background(), 10*time.Second)
	if err != nil || !res.Restarted || res.Offset != 10*time.Second {
		t.Errorf("seek back: %+v, %v", res, err)
	}
	// Past the end: clamped a segment short of it.
	res, err = s.Seek(context.Background(), 2*time.Hour)
	if err != nil || res.Offset != time.Hour-DefaultSegmentDuration {
		t.Errorf("seek past end: %+v, %v", res, err)
	}
}

func TestSeekStoppedSession(t *testing.T) {
	tm := newManager(t, "forever", nil)
	s, err := tm.Start(context.Background(), request(t, "u1", remuxDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	s.Stop()
	if _, err := s.Seek(context.Background(), time.Minute); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}

func TestCompletedRun(t *testing.T) {
	tm := newManager(t, "ok", nil, "FAKE_SEGMENTS=3")
	s, err := tm.Start(context.Background(), request(t, "u1", remuxDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !s.Info().Complete && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if in := s.Info(); !in.Complete || in.Running || in.Ready != 12*time.Second {
		t.Fatalf("info = %+v", in)
	}
	// Within what was written: no restart. Beyond it: restart.
	if res, err := s.Seek(context.Background(), 11*time.Second); err != nil || res.Restarted {
		t.Errorf("seek within: %+v %v", res, err)
	}
	if res, err := s.Seek(context.Background(), 13*time.Second); err != nil || !res.Restarted {
		t.Errorf("seek beyond: %+v %v", res, err)
	}
}

// A short item can be complete before the first look.
func TestStartShortItem(t *testing.T) {
	tm := newManager(t, "ok", nil, "FAKE_SEGMENTS=1", "FAKE_DELAY=1ms")
	if _, err := tm.Start(context.Background(), request(t, "u1", remuxDecision(t))); err != nil {
		t.Fatal(err)
	}
}

func TestIdleSessionsAreReaped(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "forever", func(c *Config) { c.IdleTimeout = 300 * time.Millisecond })
	idle, err := tm.Start(context.Background(), request(t, "u1", remuxDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	busy, err := tm.Start(context.Background(), request(t, "u2", remuxDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		busy.Touch()
		time.Sleep(100 * time.Millisecond)
	}
	if _, ok := tm.Get(idle.ID()); ok {
		t.Error("idle session not reaped")
	}
	if _, err := os.Stat(idle.dir); !os.IsNotExist(err) {
		t.Error("idle session's directory left behind")
	}
	if _, ok := tm.Get(busy.ID()); !ok {
		t.Error("touched session reaped")
	}
	if pid := atoi(fakeLines(t, tm.fake, "pids")[0]); alive(pid) {
		// The reaper waits for FFmpeg, so it is gone by now.
		t.Errorf("idle session's ffmpeg %d still running", pid)
	}
}

func TestTranscodeCapacity(t *testing.T) {
	tm := newManager(t, "forever", func(c *Config) { c.MaxTranscodes = 1; c.MaxSessions = 3 })
	if _, err := tm.Start(context.Background(), request(t, "u1", transcodeDecision(t))); err != nil {
		t.Fatal(err)
	}
	if _, err := tm.Start(context.Background(), request(t, "u2", transcodeDecision(t))); !errors.Is(err, ErrCapacity) {
		t.Fatalf("second transcode: %v", err)
	}
	// Copies, and conversions of the audio alone, don't use the GPU.
	if _, err := tm.Start(context.Background(), request(t, "u2", audioOnlyDecision(t))); err != nil {
		t.Fatalf("audio-only transcode: %v", err)
	}
	if _, err := tm.Start(context.Background(), request(t, "u3", remuxDecision(t))); err != nil {
		t.Fatalf("remux: %v", err)
	}
	if _, err := tm.Start(context.Background(), request(t, "u4", remuxDecision(t))); !errors.Is(err, ErrBusy) {
		t.Fatalf("fourth session: %v", err)
	}
	if n := len(tm.Sessions()); n != 3 {
		t.Errorf("%d sessions", n)
	}
	if n := len(fakeRuns(t, tm.fake)); n != 3 {
		t.Errorf("ffmpeg ran %d times, want 3", n)
	}
}

// SetMaxTranscodes holds the sessions that start after it to the new
// limit, and stops none already converting.
func TestSetMaxTranscodes(t *testing.T) {
	tm := newManager(t, "forever", func(c *Config) { c.MaxTranscodes = 1 })
	ctx := context.Background()
	if _, err := tm.Start(ctx, request(t, "u1", transcodeDecision(t))); err != nil {
		t.Fatal(err)
	}
	if _, err := tm.Start(ctx, request(t, "u2", transcodeDecision(t))); !errors.Is(err, ErrCapacity) {
		t.Fatalf("second transcode at a limit of 1: %v", err)
	}
	tm.SetMaxTranscodes(2)
	if _, err := tm.Start(ctx, request(t, "u2", transcodeDecision(t))); err != nil {
		t.Fatalf("second transcode at a limit of 2: %v", err)
	}
	tm.SetMaxTranscodes(1)
	if _, err := tm.Start(ctx, request(t, "u3", transcodeDecision(t))); !errors.Is(err, ErrCapacity) {
		t.Fatalf("third transcode at a limit of 1: %v", err)
	}
	if n := len(tm.Sessions()); n != 2 {
		t.Errorf("%d sessions, want the 2 already converting", n)
	}
	tm.SetMaxTranscodes(0)
	if _, err := tm.Start(ctx, request(t, "u3", transcodeDecision(t))); err != nil {
		t.Fatalf("third transcode with no limit: %v", err)
	}
}

// A user at their limit loses their oldest session
// (ffmpeg_session.enforce_stream_limits), which also frees its GPU slot.
func TestPerUserLimitStopsOldest(t *testing.T) {
	tm := newManager(t, "forever", func(c *Config) { c.MaxPerUser = 1; c.MaxTranscodes = 1 })
	a, err := tm.Start(context.Background(), request(t, "u1", transcodeDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	b, err := tm.Start(context.Background(), request(t, "u1", transcodeDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tm.Get(a.ID()); ok {
		t.Error("oldest session kept")
	}
	if _, ok := tm.Get(b.ID()); !ok {
		t.Error("new session missing")
	}
	// Another user can't take the GPU, and that costs u1 nothing.
	if _, err := tm.Start(context.Background(), request(t, "u2", transcodeDecision(t))); !errors.Is(err, ErrCapacity) {
		t.Fatalf("u2: %v", err)
	}
	if _, ok := tm.Get(b.ID()); !ok {
		t.Error("u1's session stopped by u2's refused start")
	}
}

func TestCloseKillsProcessGroups(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "child", nil)
	var dirs []string
	for _, u := range []string{"u1", "u2"} {
		s, err := tm.Start(context.Background(), request(t, u, remuxDecision(t)))
		if err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, s.dir)
	}
	children := fakeLines(t, tm.fake, "children")
	if len(children) != 2 || !alive(atoi(children[0])) {
		t.Fatalf("children = %v", children)
	}
	if err := tm.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitDead(t, tm.fake, "pids")
	waitDead(t, tm.fake, "children")
	for _, d := range dirs {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("%s left behind", d)
		}
	}
	if _, err := tm.Start(context.Background(), request(t, "u3", remuxDecision(t))); !errors.Is(err, ErrClosed) {
		t.Errorf("start after close: %v", err)
	}
	if err := tm.Close(context.Background()); err != nil {
		t.Errorf("second close: %v", err)
	}
}

func TestStopKillsFFmpegThatIgnoresSIGTERM(t *testing.T) {
	tm := newManager(t, "stubborn", nil)
	s, err := tm.Start(context.Background(), request(t, "u1", remuxDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	s.Stop()
	if d := time.Since(start); d < 300*time.Millisecond || d > 3*time.Second {
		t.Errorf("stop took %v; want the 300ms grace, then a kill", d)
	}
	waitDead(t, tm.fake, "pids")
}

func TestNewManagerCleansLeftovers(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, id.New())
	other := filepath.Join(dir, "not-a-session")
	for _, d := range []string{old, other} {
		if err := os.MkdirAll(filepath.Join(d, "x"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m, err := NewManager(Config{WorkDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(context.Background())
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("old session directory kept")
	}
	if _, err := os.Stat(other); err != nil {
		t.Error("unrelated directory removed")
	}
	if _, err := NewManager(Config{}); err == nil {
		t.Error("no work directory accepted")
	}
}

func TestReapAfterJoin(t *testing.T) {
	m := &Manager{c: Config{IdleTimeout: time.Minute}, log: slog.Default(), sessions: map[string]*Session{}}
	scan := time.Now()
	s := &Session{id: "channel", m: m, refs: 1, live: &LiveOptions{Key: "live"}, lastAccess: scan.Add(-time.Hour), dir: t.TempDir()}
	m.sessions[s.id] = s
	// The scan has selected s. Join it while an earlier candidate is stopping.
	if got, ok := m.JoinLive("live", func(MediaInfo, Decision) bool { return true }); !ok || got != s {
		t.Fatal("join failed")
	}
	m.stopIdle(s, scan)
	if s.stopped || m.sessions[s.id] != s {
		t.Fatal("stale scan stopped a joined stream")
	}
	m.stopIdle(s, s.lastAccess.Add(2*time.Minute))
	if !s.stopped || m.sessions[s.id] != nil {
		t.Fatal("later scan did not stop idle stream")
	}
}
