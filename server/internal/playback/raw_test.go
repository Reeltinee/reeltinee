//go:build unix

package playback

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRawArgs(t *testing.T) {
	args := RawArgs(3, 2, 0, "mpeg2video", false)
	if !hasSeq(args, "-f", "mpegts", "-i", "pipe:0") || !hasSeq(args, "-c", "copy") ||
		argAfter(args, "-hls_time") != "1" || argAfter(args, "-hls_list_size") != "120" ||
		argAfter(args, "-hls_flags") != "delete_segments+temp_file" || argAfter(args, "-hls_segment_type") != "mpegts" ||
		argAfter(args, "-hls_segment_filename") != "r3_raw2_%06d.ts" || args[len(args)-1] != "r3_raw2.m3u8" ||
		slices.Contains(args, "-start_number") || slices.Contains(args, "-bsf:v") {
		t.Errorf("raw args: %q", args)
	}
	// One that replaces another numbers on and marks the break.
	// H.264 gets its parameter sets ahead of every keyframe.
	if args := RawArgs(3, 2, 0, "h264", false); !hasSeq(args, "-c", "copy", "-bsf:v", "dump_extra=freq=keyframe", "-f", "hls") {
		t.Errorf("h264 raw args: %q", args)
	}
	args = RawArgs(4, 1, 57, "hevc", false)
	if argAfter(args, "-start_number") != "57" || argAfter(args, "-hls_flags") != "delete_segments+temp_file+discont_start" ||
		argAfter(args, "-hls_segment_filename") != "r4_raw1_%06d.ts" {
		t.Errorf("raw args numbering on: %q", args)
	}
	for _, name := range []string{"r3_raw2_000000.ts", "r12_raw1_123456789.ts"} {
		if !rawSegmentName.MatchString(name) {
			t.Errorf("%s isn't a raw segment", name)
		}
	}
	for _, name := range []string{"r3_raw2.m3u8", "r3_seg000001.m4s", "../r3_raw2_000000.ts", "r3_raw2_000000.ts.tmp"} {
		if rawSegmentName.MatchString(name) {
			t.Errorf("%s is a raw segment", name)
		}
	}
}

func rawManager(t *testing.T, env ...string) testManager {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return newManager(t, "forever", func(c *Config) { c.FFprobe = exe }, env...)
}

func rawGet(t *testing.T, h func(http.ResponseWriter, *http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodGet, "/x", nil))
	return w
}

// A live session writes no raw ingest until a viewer asks; then a
// segmenter copies the ingest's output into an MPEG-TS playlist, served
// signed like the session's own, and probed on the server. It stops with
// the session, its files going with it.
func TestRawIngest(t *testing.T) {
	checkGoroutines(t)
	tm := rawManager(t, `FAKE_PROBE_JSON={"streams":[{"codec_name":"mpeg2video"}]}`)
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	// Nothing of it before it is asked for.
	if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRaw(w, r, s.ID(), RawPlaylist, nil) }); w.Code != http.StatusNotFound {
		t.Errorf("raw playlist before EnableRaw: %d", w.Code)
	}
	if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRawProbe(w, r, s.ID(), "streams") }); w.Code != http.StatusNotFound {
		t.Errorf("probe before EnableRaw: %d", w.Code)
	}
	if len(fakeLines(t, tm.fake, "raw_args")) != 0 {
		t.Fatal("a segmenter ran unasked")
	}

	if err := s.EnableRaw(); err != nil {
		t.Fatal(err)
	}
	if err := s.EnableRaw(); err != nil {
		t.Fatal(err)
	}
	w := rawGet(t, func(w http.ResponseWriter, r *http.Request) {
		tm.ServeRaw(w, r, s.ID(), RawPlaylist, func(n string) string { return n + "?sig=x" })
	})
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/vnd.apple.mpegurl" ||
		!strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("raw playlist: %d %v %s", w.Code, w.Header(), w.Body)
	}
	seg := regexp.MustCompile(`(?m)^(r1_raw1_[0-9]{6}\.ts)\?sig=x$`).FindStringSubmatch(w.Body.String())
	if seg == nil || strings.Contains(w.Body.String(), "EXT-X-MAP") {
		t.Fatalf("raw playlist:\n%s", w.Body)
	}
	// The new player asks for "bytes=0-" and needs a sized answer.
	rw := httptest.NewRecorder()
	rr := httptest.NewRequest(http.MethodGet, "/x", nil)
	rr.Header.Set("Range", "bytes=0-")
	tm.ServeRaw(rw, rr, s.ID(), RawPlaylist, func(n string) string { return n + "?sig=x" })
	if rw.Code != http.StatusPartialContent || rw.Header().Get("Content-Length") != strconv.Itoa(rw.Body.Len()) ||
		!strings.HasPrefix(rw.Header().Get("Content-Range"), "bytes 0-") {
		t.Fatalf("ranged raw playlist: %d %v", rw.Code, rw.Header())
	}
	if n := len(fakeLines(t, tm.fake, "raw_args")); n != 1 {
		t.Errorf("%d segmenters, want 1", n)
	}

	w = rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRaw(w, r, s.ID(), seg[1], nil) })
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "video/mp2t" || w.Body.Len() == 0 {
		t.Errorf("raw segment: %d %v", w.Code, w.Header())
	}
	for _, bad := range []string{"r2_raw1_000000.ts", "r1_raw1_999999.ts", "r1_seg000000.m4s", "../x.ts", "r1_raw1.m3u8"} {
		if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRaw(w, r, s.ID(), bad, nil) }); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}

	// The probe: ffprobe on a listed segment, by name, in the session's
	// directory; the second question about it is answered from memory.
	w = rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRawProbe(w, r, s.ID(), "streams") })
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "mpeg2video") || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("probe: %d %s", w.Code, w.Body)
	}
	probes := func() [][]string {
		var out [][]string
		for _, a := range fakeRuns(t, tm.fake) {
			if slices.Contains(a, "-of") {
				out = append(out, a)
			}
		}
		return out
	}
	p := probes()
	if len(p) != 1 || !slices.Contains(p[0], "-show_streams") || !rawSegmentName.MatchString(p[0][len(p[0])-1]) {
		t.Fatalf("probe runs: %q", p)
	}
	rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRawProbe(w, r, s.ID(), "streams") })
	if len(probes()) > 2 {
		t.Error("the probe isn't kept")
	}
	w = rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRawProbe(w, r, s.ID(), "frame") })
	if p := probes(); w.Code != http.StatusOK || !slices.Contains(p[len(p)-1], "-show_frames") || argAfter(p[len(p)-1], "-read_intervals") != "%+#1" {
		t.Errorf("frame probe: %d %q", w.Code, p)
	}
	if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRawProbe(w, r, s.ID(), "packets") }); w.Code != http.StatusBadRequest {
		t.Errorf("unknown kind: %d", w.Code)
	}

	dir := s.dir
	s.Stop()
	waitDead(t, tm.fake, "pids")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("session directory left: %v", err)
	}
	if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRaw(w, r, s.ID(), RawPlaylist, nil) }); w.Code != http.StatusNotFound {
		t.Errorf("raw playlist after stop: %d", w.Code)
	}
	if err := s.EnableRaw(); !errors.Is(err, ErrNotFound) {
		t.Errorf("EnableRaw after stop: %v", err)
	}
}

// A session that isn't live has no raw ingest.
func TestRawNotLive(t *testing.T) {
	checkGoroutines(t)
	tm := rawManager(t)
	s, err := tm.Start(context.Background(), request(t, "u1", remuxDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if err := s.EnableRaw(); !errors.Is(err, ErrNotLive) {
		t.Errorf("EnableRaw: %v", err)
	}
	if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRaw(w, r, s.ID(), RawPlaylist, nil) }); w.Code != http.StatusNotFound {
		t.Errorf("raw playlist: %d", w.Code)
	}
}

// A live restart starts the raw ingest again for the new run, and the
// old run's raw files go.
func TestRawIngestRestart(t *testing.T) {
	checkGoroutines(t)
	tm := rawManager(t, "FAKE_PTS_JUMP=40")
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if err := s.EnableRaw(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(fakeLines(t, tm.fake, "raw_args")) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("no second segmenter; logs:\n%s", tm.logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if s.current().n != 2 {
		t.Fatalf("run %d", s.current().n)
	}
	w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRaw(w, r, s.ID(), RawPlaylist, nil) })
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "r2_raw1_") {
		t.Fatalf("raw playlist after restart: %d %s", w.Code, w.Body)
	}
	if old, _ := filepath.Glob(filepath.Join(s.dir, "r1_raw*")); len(old) != 0 {
		t.Errorf("old raw files: %q", old)
	}
	// The new run's segmenter numbers on from the old one's last segment,
	// so the playlist's media sequence never goes back.
	raws := fakeLines(t, tm.fake, "raw_args")
	second := strings.Split(raws[1], "\x1f")
	if n, _ := strconv.Atoi(argAfter(second, "-start_number")); n <= 0 ||
		!strings.Contains(argAfter(second, "-hls_flags"), "discont_start") {
		t.Errorf("restarted segmenter: %q", second)
	}
}

// A source that goes silent with its connection open (an upstream
// stalling) restarts the pipeline on a new connection; the raw playlist
// numbers on across it.
func TestLiveRestartsOnSourceSilence(t *testing.T) {
	checkGoroutines(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tm := newManager(t, "forever", func(c *Config) { c.FFprobe = exe; c.LiveSilence = 500 * time.Millisecond },
		"FAKE_INGEST_SILENT=60")
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k", RawOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRaw(w, r, s.ID(), RawPlaylist, nil) })
	if w.Code != http.StatusOK {
		t.Fatalf("raw playlist: %d %s", w.Code, w.Body)
	}
	deadline := time.Now().Add(10 * time.Second)
	// The new run may start before the restart is logged: wait for both.
	for len(ingestRuns(t, tm.fake)) < 2 || len(fakeLines(t, tm.fake, "raw_args")) < 2 ||
		!strings.Contains(tm.logs.String(), `reason="source went silent"`) {
		if time.Now().After(deadline) {
			t.Fatalf("no restart after the source went silent; logs:\n%s", tm.logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	logs := tm.logs.String()
	if !strings.Contains(logs, "live source silent, reconnecting") || !strings.Contains(logs, "reason=\"source went silent\"") {
		t.Errorf("logs:\n%s", logs)
	}
	if _, ok := tm.Get(s.ID()); !ok {
		t.Fatal("the session ended")
	}
	raws := fakeLines(t, tm.fake, "raw_args")
	second := strings.Split(raws[1], "\x1f")
	if n, _ := strconv.Atoi(argAfter(second, "-start_number")); n <= 0 {
		t.Errorf("restarted segmenter: %q", second)
	}
	// The new connection flows, and only one restart happened for one
	// silence.
	time.Sleep(1500 * time.Millisecond)
	if n := len(ingestRuns(t, tm.fake)); n != 2 {
		t.Errorf("%d ingests, want 2", n)
	}
}

// A run that stops writing segments while its source still sends (FFmpeg
// stuck after Dispatcharr switched the source under it) restarts the
// pipeline once no new segment came for Config.LiveOutputStall, though
// the silence watch never fires; the raw playlist numbers on across it.
func TestLiveRestartsWhenTheOutputStalls(t *testing.T) {
	checkGoroutines(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tm := newManager(t, "forever", func(c *Config) {
		c.FFprobe = exe
		c.LiveSilence = 5 * time.Second
		c.LiveOutputStall = 600 * time.Millisecond
	}, "FAKE_OUTPUT_STUCK=5")
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k", RawOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRaw(w, r, s.ID(), RawPlaylist, nil) })
	if w.Code != http.StatusOK {
		t.Fatalf("raw playlist: %d %s", w.Code, w.Body)
	}
	deadline := time.Now().Add(4 * time.Second)
	// The new run may start before the restart is logged: wait for both.
	for len(ingestRuns(t, tm.fake)) < 2 || len(fakeLines(t, tm.fake, "raw_args")) < 2 ||
		!strings.Contains(tm.logs.String(), `reason="output stalled"`) {
		if time.Now().After(deadline) {
			t.Fatalf("no restart while the output stood still; logs:\n%s", tm.logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	logs := tm.logs.String()
	if !strings.Contains(logs, "live output stalled while the source sends, reconnecting") ||
		!strings.Contains(logs, "reason=\"output stalled\"") {
		t.Errorf("logs:\n%s", logs)
	}
	if strings.Contains(logs, "live source silent") {
		t.Errorf("the silence watch fired on a flowing source; logs:\n%s", logs)
	}
	if _, ok := tm.Get(s.ID()); !ok {
		t.Fatal("the session ended")
	}
	raws := fakeLines(t, tm.fake, "raw_args")
	if n, _ := strconv.Atoi(argAfter(strings.Split(raws[1], "\x1f"), "-start_number")); n <= 0 {
		t.Errorf("restarted segmenter: %q", raws[1])
	}
	// The new run writes on: one restart for one stall.
	time.Sleep(1500 * time.Millisecond)
	if n := len(ingestRuns(t, tm.fake)); n != 2 {
		t.Errorf("%d ingests, want 2", n)
	}
}

// The same for a transcode: an encoder that stops writing while its
// input flows is restarted (it can happen after a provider switch, and
// a player would otherwise stand frozen).
func TestLiveRestartsWhenTheEncoderStalls(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "forever", func(c *Config) {
		c.LiveSilence = 5 * time.Second
		c.LiveOutputStall = 600 * time.Millisecond
	}, "FAKE_OUTPUT_STUCK=5")
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	deadline := time.Now().Add(4 * time.Second)
	for len(ingestRuns(t, tm.fake)) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("no restart while the encoder stood still; logs:\n%s", tm.logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := s.waitReady(context.Background(), s.current(), 5*time.Second); err != nil || s.current().n != 2 {
		t.Fatalf("restarted run: %v", err)
	}
	if logs := tm.logs.String(); !strings.Contains(logs, "reason=\"output stalled\"") || strings.Contains(logs, "live source silent") {
		t.Errorf("logs:\n%s", logs)
	}
}

// An output pause shorter than Config.LiveOutputStall is ridden out:
// bursty feeds pause the segments for seconds.
func TestLiveRidesAShortOutputPause(t *testing.T) {
	checkGoroutines(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tm := newManager(t, "forever", func(c *Config) {
		c.FFprobe = exe
		c.LiveSilence = 5 * time.Second
		c.LiveOutputStall = 5 * time.Second
	}, "FAKE_OUTPUT_STUCK=5")
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k", RawOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRaw(w, r, s.ID(), RawPlaylist, nil) }); w.Code != http.StatusOK {
		t.Fatalf("raw playlist: %d %s", w.Code, w.Body)
	}
	time.Sleep(2500 * time.Millisecond)
	if n := len(ingestRuns(t, tm.fake)); n != 1 {
		t.Errorf("%d ingests during a short output pause, want 1; logs:\n%s", n, tm.logs.String())
	}
}

// A source that comes back from a silence with other stream numbers (the
// provider behind the channel switched) is started again on its first
// video and audio, instead of ending the channel, and its cached probe is
// dropped for the next start.
func TestLiveRestartFindsTheStreamsMoved(t *testing.T) {
	checkGoroutines(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var forgot atomic.Int32
	tm := newManager(t, "forever", func(c *Config) {
		c.FFprobe = exe
		c.LiveSilence = 500 * time.Millisecond
		c.OnLiveAudioChanged = func(string) { forgot.Add(1) }
	}, "FAKE_INGEST_SILENT=60", "FAKE_STREAMS_MOVED=1")
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k", RawOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	deadline := time.Now().Add(15 * time.Second)
	for len(ingestRuns(t, tm.fake)) < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("no third ingest; logs:\n%s", tm.logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, ok := tm.Get(s.ID()); !ok {
		t.Fatalf("the session ended; logs:\n%s", tm.logs.String())
	}
	runs := ingestRuns(t, tm.fake)
	if len(runs) != 3 {
		t.Errorf("%d ingests, want 3", len(runs))
	}
	first, third := runs[0], runs[len(runs)-1]
	if !hasSeq(first, "-map", "0:0") {
		t.Errorf("first ingest maps: %q", first)
	}
	if !hasSeq(third, "-map", "0:v:0", "-map", "0:a:0?") {
		t.Errorf("third ingest maps: %q", third)
	}
	if forgot.Load() != 1 {
		t.Errorf("cached probe dropped %d times, want 1", forgot.Load())
	}
	if logs := tm.logs.String(); !strings.Contains(logs, "reason=\"the source's streams changed\"") {
		t.Errorf("logs:\n%s", logs)
	}
}

// A segmenter that falls behind is stopped, never holding up the
// encoder, and the next playlist request starts another.
func TestRawIngestFallsBehind(t *testing.T) {
	checkGoroutines(t)
	tm := rawManager(t)
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if err := s.EnableRaw(); err != nil {
		t.Fatal(err)
	}
	g := s.current().ing
	k := g.currentRaw()
	if k == nil {
		t.Fatal("no segmenter")
	}
	// A full queue, as a stuck segmenter leaves it.
	g.rawMu.Lock()
	real := k.sink
	k.sink = &pipeSink{ch: make(chan []byte, 1), done: real.done}
	k.sink.ch <- nil
	g.rawMu.Unlock()
	g.feedRaw([]byte{0x47})
	close(real.ch)
	if g.currentRaw() != nil {
		t.Fatal("the segmenter wasn't stopped")
	}
	if !strings.Contains(tm.logs.String(), "raw segmenter fell behind") {
		t.Errorf("logs:\n%s", tm.logs.String())
	}
	w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRaw(w, r, s.ID(), RawPlaylist, nil) })
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "r1_raw2_") {
		t.Fatalf("raw playlist: %d %s", w.Code, w.Body)
	}
}

// A raw-only run's copy waits for a segmenter whose queue is full, as a
// source's opening burst leaves it, and stops it only once it has taken
// nothing for rawFeedWait; the start then begins another.
func TestRawOnlyIngestWaits(t *testing.T) {
	checkGoroutines(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Restored after the session's stop, which ends the copy reading it.
	defer func(d time.Duration) { rawFeedWait = d }(rawFeedWait)
	rawFeedWait = time.Second
	tm := newManager(t, "forever", func(c *Config) { c.FFprobe = exe })
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k", RawOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	r := s.current()
	g := r.ing
	k := g.currentRaw()
	if k == nil {
		t.Fatal("no segmenter")
	}
	// A full queue, as a segmenter that isn't reading yet leaves it.
	g.rawMu.Lock()
	real := k.sink
	stuck := &pipeSink{ch: make(chan []byte, 1), done: real.done}
	stuck.ch <- nil
	k.sink = stuck
	g.rawMu.Unlock()

	// The queue empties while the copy waits: nothing is lost. (The
	// ingest's own copy may be feeding it too.)
	mine := []byte{0x47}
	fed := make(chan struct{})
	go func() {
		g.feedRaw(mine)
		close(fed)
	}()
	select {
	case <-fed:
		t.Fatal("the copy didn't wait")
	case <-time.After(50 * time.Millisecond):
	}
	got := false
	for waiting := true; waiting || len(stuck.ch) > 0; {
		select {
		case b := <-stuck.ch:
			got = got || (len(b) == 1 && &b[0] == &mine[0])
		case <-fed:
			waiting, fed = false, nil
		}
	}
	if !got || g.currentRaw() != k {
		t.Fatalf("fed %v, segmenter %v", got, g.currentRaw())
	}

	// It never empties: the segmenter is stopped, and a start begins another.
	select {
	case stuck.ch <- nil:
	default: // the ingest's copy filled it
	}
	g.feedRaw(mine)
	close(real.ch)
	if g.currentRaw() != nil || !strings.Contains(tm.logs.String(), "raw segmenter fell behind") {
		t.Fatalf("the segmenter wasn't stopped; logs:\n%s", tm.logs.String())
	}
	if err := s.waitReady(context.Background(), r, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if k2 := g.currentRaw(); k2 == nil || k2.gen != 2 {
		t.Fatalf("segmenter after the start: %+v", k2)
	}
}

// The player probes as soon as it starts, before the segmenter has
// written anything: the probe waits for the first segment, no longer.
func TestRawProbeWaits(t *testing.T) {
	checkGoroutines(t)
	tm := rawManager(t, `FAKE_PROBE_JSON={"streams":[]}`)
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if err := s.EnableRaw(); err != nil {
		t.Fatal(err)
	}
	w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRawProbe(w, r, s.ID(), "streams") })
	if w.Code != http.StatusOK {
		t.Fatalf("probe at once: %d %s", w.Code, w.Body)
	}
	k := s.current().ing.currentRaw()
	p, _ := readPlaylist(filepath.Join(s.dir, k.playlist))
	if len(p.Segments) == 0 {
		t.Error("probed with no segment listed")
	}
}

// encoderRuns counts the FFmpeg runs that wrote HLS (the encoder's).
func encoderRuns(t *testing.T, dir string) int {
	n := 0
	for _, a := range fakeRuns(t, dir) {
		if slices.Contains(a, "hls") {
			n++
		}
	}
	return n
}

// A live session started for the new player alone runs no encoder and
// takes no conversion slot; the first request for its HLS starts the
// encoder, under the conversion limit, and the raw ingest goes on.
func TestRawOnlyLive(t *testing.T) {
	checkGoroutines(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tm := newManager(t, "forever", func(c *Config) { c.FFprobe = exe; c.MaxTranscodes = 1 })
	req := liveRequest(t, "ann", liveMedia(), chrome) // a transcode
	s, err := tm.StartLive(context.Background(), req, LiveOptions{Key: "k", RawOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if n := encoderRuns(t, tm.fake); n != 0 {
		t.Fatalf("%d encoder runs for a raw-only session", n)
	}
	if !s.Info().RawOnly {
		t.Error("Info doesn't say raw-only")
	}
	w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRaw(w, r, s.ID(), RawPlaylist, nil) })
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "r1_raw1_") {
		t.Fatalf("raw playlist: %d %s", w.Code, w.Body)
	}

	// It holds no conversion slot: another channel converts.
	other, err := tm.StartLive(context.Background(), req, LiveOptions{Key: "other"})
	if err != nil {
		t.Fatalf("a transcode beside a raw-only session: %v", err)
	}
	// Now its encoder has no slot: its HLS is refused, and it plays on raw.
	w = rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), VideoPlaylist, nil) })
	if w.Code != http.StatusServiceUnavailable || encoderRuns(t, tm.fake) != 1 {
		t.Fatalf("HLS without a slot: %d, %d encoder runs", w.Code, encoderRuns(t, tm.fake))
	}
	if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRaw(w, r, s.ID(), RawPlaylist, nil) }); w.Code != http.StatusOK {
		t.Fatalf("raw playlist after a refused encoder: %d", w.Code)
	}

	other.Stop()
	// The master playlist starts the encoder without waiting; the video
	// playlist waits for it.
	if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), MasterPlaylist, nil) }); w.Code != http.StatusOK {
		t.Fatalf("master: %d", w.Code)
	}
	w = rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), VideoPlaylist, nil) })
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "r2_") {
		t.Fatalf("video playlist: %d %s", w.Code, w.Body)
	}
	if n := encoderRuns(t, tm.fake); n != 2 || s.Info().RawOnly {
		t.Fatalf("%d encoder runs (one refused above), raw-only %v", n, s.Info().RawOnly)
	}
	// The raw ingest goes on in the new run.
	w = rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRaw(w, r, s.ID(), RawPlaylist, nil) })
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "r2_raw1_") {
		t.Fatalf("raw playlist with the encoder: %d %s", w.Code, w.Body)
	}
	// And it holds the slot now.
	if _, err := tm.StartLive(context.Background(), req, LiveOptions{Key: "third"}); !errors.Is(err, ErrCapacity) {
		t.Errorf("a transcode beside the started encoder: %v", err)
	}
	if err := s.EnableHLS(context.Background()); err != nil {
		t.Errorf("EnableHLS again: %v", err)
	}
	if n := encoderRuns(t, tm.fake); n != 2 {
		t.Errorf("%d encoder runs after asking again", n)
	}
}
