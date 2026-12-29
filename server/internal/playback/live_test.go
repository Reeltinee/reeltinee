//go:build unix

package playback

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// liveMedia is an interlaced 1080i MPEG-2 broadcast with stereo AC-3, as
// an antenna channel is.
func liveMedia() MediaInfo {
	return MediaInfo{
		Container: "mpegts",
		Video: &VideoStream{Index: 0, Codec: "mpeg2video", PixFmt: "yuv420p", BitDepth: 8,
			Width: 1920, Height: 1080, Interlaced: true, FrameRate: "30000/1001"},
		Audio: []AudioTrack{{Index: 1, Codec: "ac3", Channels: 6, SampleRate: 48000, Language: "eng", Default: true}},
		Subtitles: []SubtitleTrack{
			{Index: 2, Codec: "subrip", Language: "eng", Text: true},
		},
	}
}

func liveRequest(t *testing.T, user string, m MediaInfo, p DeviceProfile) StartRequest {
	t.Helper()
	d, err := Decide(m, false, p, DecideOptions{Live: true})
	if err != nil {
		t.Fatal(err)
	}
	st := testStream()
	st.Live, st.Duration = true, 0
	return StartRequest{UserID: user, ItemKey: "channel-1", Stream: st, Media: m, Decision: d,
		Redact: []string{secretUser, secretPass}}
}

func TestDecideLive(t *testing.T) {
	// A channel that would play directly is still HLS, without text
	// subtitles (a bitmap one stays, to burn in).
	m := testMedia()
	m.Container = "mp4"
	d, err := Decide(m, true, chrome, DecideOptions{Live: true})
	if err != nil || d.Method != Remux || slices.ContainsFunc(d.Subtitles, func(sp SubtitlePlan) bool { return sp.Action == WebVTT }) ||
		!slices.Contains(d.Reasons, "live channels play as HLS") {
		t.Fatalf("%v %+v", err, d)
	}
	// An unsized picture is deinterlaced when live, not for VOD.
	m = liveMedia()
	m.Video.Height, m.Video.Width, m.Video.Interlaced = 0, 0, false
	d, _ = Decide(m, false, chrome, DecideOptions{Live: true})
	if d.Method != Transcode || !d.Video.Deinterlace {
		t.Errorf("live unsized: %+v", d.Video)
	}
	d, _ = Decide(m, false, chrome, DecideOptions{})
	if d.Video.Deinterlace {
		t.Error("VOD unsized deinterlaced")
	}
}

func TestPlays(t *testing.T) {
	live := DecideOptions{Live: true}
	// Chrome's transcode of MPEG-2 and AC-3 is H.264 and AAC 5.1: Safari
	// and Chrome play it; a stereo-only device doesn't.
	m := liveMedia()
	small := chrome.clone()
	small.MaxHeight = 720
	d, _ := Decide(m, false, chrome, live)
	if d.Method != Transcode || d.Video.Codec != "h264" || d.Audio.Codec != "aac" || d.Audio.Channels != 6 {
		t.Fatalf("decision %+v", d)
	}
	for _, c := range []struct {
		name string
		p    DeviceProfile
		o    DecideOptions
		want bool
	}{
		{"chrome", chrome, live, true},
		{"safari", safari, live, true},
		{"stereo only", conservative, live, false},
		{"smaller screen", small, live, false},
		// The server's limit holds the copy only on every play.
		{"server limit, every play", chrome, DecideOptions{Live: true, MaxHeight: 720, MaxHeightAll: true}, false},
		{"server limit, conversions only", chrome, DecideOptions{Live: true, MaxHeight: 720}, true},
	} {
		if got := Plays(m, d, c.p, c.o); got != c.want {
			t.Errorf("%s: plays = %v, want %v", c.name, got, c.want)
		}
	}
	// Safari copies HEVC and AC-3; Chrome plays neither.
	hevc := testMedia()
	hevc.Video.Codec, hevc.Video.Level = "hevc", 41
	hevc.Audio[0].Codec = "ac3"
	ds, _ := Decide(hevc, false, safari, live)
	if ds.Method != Remux {
		t.Fatalf("safari: %+v", ds)
	}
	if Plays(hevc, ds, chrome, live) || !Plays(hevc, ds, safari, live) {
		t.Error("an HEVC copy suits Safari only")
	}
	if Plays(hevc, Decision{Method: Direct}, safari, live) {
		t.Error("a direct decision is no session to share")
	}
}

func TestLiveArgs(t *testing.T) {
	// 1080i MPEG-2 with AC-3: both converted, the audio split off.
	d, _ := Decide(liveMedia(), false, chrome, DecideOptions{Live: true})
	st := testStream()
	st.Live = true
	j := Job{Stream: st, Media: liveMedia(), Decision: d, Run: 1, Start: time.Minute, Live: true, LiveSegments: 45}
	args, err := Encoder{}.Args(j)
	if err != nil {
		t.Fatal(err)
	}
	for flag, want := range map[string]string{
		"-hls_list_size": "45",
		"-hls_flags":     "independent_segments+temp_file+delete_segments+program_date_time",
		"-hls_init_time": "1",
		// A keyframe at the first segment's end (1 s), then every segment.
		"-force_key_frames":   "expr:if(eq(n_forced,1),gte(t,1),gte(t,max(n_forced-1,0)*4))",
		"-c:v":                "libx264",
		"-fps_mode":           "vfr",
		"-i":                  LiveVideoInput,
		"-protocol_whitelist": "pipe",
		// MPEG-2 probes long enough to find a sequence header.
		"-probesize":       "5000000",
		"-analyzeduration": "1500000",
		"-vf":              "yadif=0,format=yuv420p",
	} {
		if got := argAfter(args, flag); got != want {
			t.Errorf("%s = %q, want %q", flag, got, want)
		}
	}
	if !SplitAudio(j) {
		t.Error("not split")
	}
	if !hasSeq(args, "-f", "mpegts", "-probesize", "500000", "-analyzeduration", "500000", "-i", LiveAudioInput) ||
		!hasSeq(args, "-map", "0:v:0", "-map", "1:a:0") {
		t.Errorf("split audio input: %q", args)
	}
	// ffmpeg 7 refuses -r beside -fps_mode vfr.
	for _, flag := range []string{"-ss", "-hls_playlist_type", "-segment_list", "-r", "-fpsmax", "-reconnect", "-start_number"} {
		if slices.Contains(args, flag) {
			t.Errorf("live args have %s", flag)
		}
	}
	if slices.Contains(args, st.URL) {
		t.Error("the encoder opens the source")
	}

	// The ingest alone opens the source, and copies the two streams.
	in, err := IngestArgs(j)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(in, "-reconnect_streamed") || argAfter(in, "-protocol_whitelist") == "" ||
		argAfter(in, "-i") != st.URL || argAfter(in, "-user_agent") != "Reeltinee/1" || !slices.Contains(in, "-copyts") ||
		!hasSeq(in, "-map", "0:0", "-map", "0:1", "-c", "copy", "-f", "mpegts", "pipe:1") {
		t.Errorf("ingest: %q", in)
	}
	if _, err := IngestArgs(Job{Media: testMedia(), Decision: d}); err == nil {
		t.Error("an ingest for a run that isn't live")
	}

	// A restart continues the numbering and marks the break.
	j.StartNumber, j.Discontinuity = 37, true
	args, _ = Encoder{}.Args(j)
	if argAfter(args, "-start_number") != "37" || !strings.HasSuffix(argAfter(args, "-hls_flags"), "+discont_start") {
		t.Errorf("restart: %q", args)
	}
}

// H.264 with HE-AAC, as many cable channels carry: the video is copied
// and only the audio converted to AAC-LC, from one demuxer.
func TestLiveArgsAudioOnly(t *testing.T) {
	m := testMedia()
	m.Container, m.Subtitles = "mpegts", nil
	m.Audio[0].Profile = "HE-AAC"
	d, err := Decide(m, false, chrome, DecideOptions{Live: true})
	if err != nil || d.Method != Transcode || d.Video.Action != Copy || d.Audio.Action != Encode {
		t.Fatalf("%v %+v", err, d)
	}
	st := testStream()
	st.Live = true
	j := Job{Stream: st, Media: m, Decision: d, Run: 1, Live: true}
	if SplitAudio(j) {
		t.Error("a video copy split its audio")
	}
	args, err := Encoder{Accel: NVENC}.Args(j)
	if err != nil {
		t.Fatal(err)
	}
	if argAfter(args, "-c:v") != "copy" || argAfter(args, "-profile:a") != "aac_low" ||
		!hasSeq(args, "-map", "0:v:0", "-map", "0:a:0") || slices.Contains(args, LiveAudioInput) ||
		slices.Contains(args, "-fps_mode") || slices.Contains(args, "-hwaccel") ||
		argAfter(args, "-probesize") != "500000" {
		t.Errorf("args: %q", args)
	}
}

// An AAC copy may be ADTS (a live copy always is, from the ingest's
// MPEG-TS), and fMP4 takes that only through aac_adtstoasc: live and VOD
// copies both take the filter.
func TestLiveArgsAACCopy(t *testing.T) {
	m := testMedia()
	m.Container, m.Subtitles = "mpegts", nil
	d, err := Decide(m, false, chrome, DecideOptions{Live: true})
	if err != nil || d.Method != Remux {
		t.Fatalf("%v %+v", err, d)
	}
	args, _ := Encoder{}.Args(Job{Stream: testStream(), Media: m, Decision: d, Run: 1, Live: true})
	if argAfter(args, "-c:a") != "copy" || argAfter(args, "-bsf:a") != "aac_adtstoasc" {
		t.Errorf("live: %q", args)
	}
	args, _ = Encoder{}.Args(Job{Stream: testStream(), Media: m, Decision: d, Run: 1})
	if argAfter(args, "-c:a") != "copy" || argAfter(args, "-bsf:a") != "aac_adtstoasc" {
		t.Errorf("VOD: %q", args)
	}
	// Other copied codecs take no filter.
	m.Audio[0].Codec = "mp3"
	d, _ = Decide(m, false, chrome, DecideOptions{})
	args, _ = Encoder{}.Args(Job{Stream: testStream(), Media: m, Decision: d, Run: 1})
	if argAfter(args, "-c:a") != "copy" || slices.Contains(args, "-bsf:a") {
		t.Errorf("mp3 copy: %q", args)
	}
}

// Interlaced MPEG-2 decodes in software on NVIDIA and deinterlaces on the
// GPU; progressive MPEG-2 decodes on the GPU.
func TestLiveArgsNVENCInterlaced(t *testing.T) {
	d, _ := Decide(liveMedia(), false, chrome, DecideOptions{Live: true})
	j := Job{Stream: testStream(), Media: liveMedia(), Decision: d, Run: 1, Live: true}
	args, _ := Encoder{Accel: NVENC}.Args(j)
	if slices.Contains(args, "-hwaccel") || argAfter(args, "-vf") != "format=nv12,hwupload_cuda,yadif_cuda=0,scale_cuda=format=nv12" ||
		argAfter(args, "-fps_mode") != "vfr" {
		t.Errorf("interlaced: %q", args)
	}
	m := liveMedia()
	m.Video.Interlaced = false
	d, _ = Decide(m, false, chrome, DecideOptions{Live: true})
	j.Media, j.Decision = m, d
	args, _ = Encoder{Accel: NVENC}.Args(j)
	// Hardware decode options belong to the video input, the first.
	if argAfter(args, "-hwaccel") != "cuda" || slices.Index(args, "-hwaccel") > slices.Index(args, LiveVideoInput) {
		t.Errorf("progressive: %q", args)
	}
}

// hasSeq reports whether seq appears in args in order, adjacent.
func hasSeq(args []string, seq ...string) bool {
	for i := 0; i+len(seq) <= len(args); i++ {
		if slices.Equal(args[i:i+len(seq)], seq) {
			return true
		}
	}
	return false
}

// ingestRuns are the argument lists of the fake's live ingests.
func ingestRuns(t *testing.T, dir string) [][]string {
	var out [][]string
	for _, l := range fakeLines(t, dir, "ingest_args") {
		out = append(out, strings.Split(strings.ReplaceAll(l, "\x1e", "\n"), "\x1f"))
	}
	return out
}

// A jump in the source's timestamps restarts the pipeline on the same
// session: a new ingest and encoder, the segment numbering continued and
// the break marked. Both of the encoder's pipes get the feed.
func TestLiveRestartsOnSourceJump(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "forever", nil, "FAKE_PTS_JUMP=15")
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	// The restart starts the encoder before its ingest: wait for both to
	// have recorded their arguments.
	deadline := time.Now().Add(5 * time.Second)
	for len(fakeRuns(t, tm.fake)) < 2 || len(ingestRuns(t, tm.fake)) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("no restart; logs:\n%s", tm.logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	runs := fakeRuns(t, tm.fake)
	if slices.Contains(runs[0], "-start_number") || strings.Contains(argAfter(runs[0], "-hls_flags"), "discont_start") {
		t.Errorf("first run: %q", runs[0])
	}
	if n, _ := strconv.Atoi(argAfter(runs[1], "-start_number")); n <= 0 ||
		!strings.Contains(argAfter(runs[1], "-hls_flags"), "discont_start") {
		t.Errorf("restart: %q", runs[1])
	}
	if n := len(ingestRuns(t, tm.fake)); n != 2 {
		t.Errorf("%d ingests", n)
	}
	if _, ok := tm.Get(s.ID()); !ok {
		t.Fatal("the session ended")
	}
	// The restarted run serves.
	if err := s.waitReady(context.Background(), s.current(), 5*time.Second); err != nil || s.current().n != 2 {
		t.Fatalf("restarted run: %v", err)
	}
	logs := tm.logs.String()
	if !strings.Contains(logs, "live source timestamps jumped") || !strings.Contains(logs, "live pipeline restarted") {
		t.Errorf("logs:\n%s", logs)
	}
	if p := fedPipes(t, tm.fake, s.dir, "video", "audio"); len(p) != 2 {
		t.Errorf("pipes fed: %q", p)
	}
	assertNoSecrets(t, "logs", logs)
}

// A channel whose video stops while its audio keeps coming (after an
// upstream reconnect moved the video PIDs) restarts the pipeline by itself.
func TestLiveRestartsWhenVideoStops(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "forever", nil, "FAKE_DELAY=10ms", "FAKE_INGEST_AUDIO=1", "FAKE_INGEST_VIDEO_STOP=30")
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	deadline := time.Now().Add(10 * time.Second)
	// The new run may start before the restart is logged: wait for both.
	for len(ingestRuns(t, tm.fake)) < 2 || !strings.Contains(tm.logs.String(), `reason="source video stopped"`) {
		if time.Now().After(deadline) {
			t.Fatalf("no restart after the video stopped; logs:\n%s", tm.logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	logs := tm.logs.String()
	if !strings.Contains(logs, "live source video stopped while the audio runs") ||
		!strings.Contains(logs, `reason="source video stopped"`) {
		t.Errorf("logs:\n%s", logs)
	}
	if _, ok := tm.Get(s.ID()); !ok {
		t.Fatal("the session ended")
	}
	if n := len(ingestRuns(t, tm.fake)); n != 2 {
		t.Errorf("%d ingests, want 2", n)
	}
}

// A source switched to another provider mid-stream, its clock 335 s
// behind: the restarted ingest first gets Dispatcharr's replay of the
// seconds before the switch, the jump in it once more. The new run skips
// the replay instead of jumping again, so one switch costs one restart
// and the budget's cooldown never refuses the replayed jump (which
// would stall the channel).
func TestLiveSourceSwitchReplayRestartsOnce(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "forever", nil, "FAKE_PTS_JUMP=15", "FAKE_PTS_JUMP_SECONDS=-335", "FAKE_PTS_REPLAY=40")
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	deadline := time.Now().Add(5 * time.Second)
	for s.current().n < 2 || len(ingestRuns(t, tm.fake)) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("no restart; logs:\n%s", tm.logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := s.waitReady(context.Background(), s.current(), 5*time.Second); err != nil || s.current().n != 2 {
		t.Fatalf("restarted run: %v", err)
	}
	// Past the replay, its jump and a second of the new clock. Stopping
	// then waits until the session has read all of it.
	deadline = time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(tm.fake, "replayed")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the replay didn't end; logs:\n%s", tm.logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	s.Stop()
	logs := tm.logs.String()
	if n := strings.Count(logs, "live source timestamps jumped"); n != 1 {
		t.Errorf("%d jumps logged, want 1:\n%s", n, logs)
	}
	if strings.Contains(logs, "restart budget is spent") || strings.Count(logs, "live pipeline restarted") != 1 {
		t.Errorf("logs:\n%s", logs)
	}
	if !strings.Contains(logs, "live restart is past the jump") || !strings.Contains(logs, "skipped_replay=true") {
		t.Errorf("no replay skipped:\n%s", logs)
	}
	if n := len(ingestRuns(t, tm.fake)); n != 2 || s.current().n != 2 {
		t.Errorf("%d ingests, run %d", n, s.current().n)
	}
}

// An ingest that can't read the channel fails the start, and what it
// printed reaches the log without credentials.
func TestLiveIngestFails(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "fail", nil)
	_, err := tm.StartLive(context.Background(), liveRequest(t, "ann", liveMedia(), chrome), LiveOptions{Key: "k"})
	if !errors.Is(err, ErrFailed) {
		t.Fatalf("start: %v", err)
	}
	assertNoSecrets(t, "error", err.Error())
	logs := tm.logs.String()
	if !strings.Contains(logs, "403 Forbidden") {
		t.Errorf("the ingest's error isn't logged:\n%s", logs)
	}
	assertNoSecrets(t, "logs", logs)
}

// Once the restart budget is spent, a jump is only logged.
func TestPermitRestart(t *testing.T) {
	s := &Session{}
	t0 := time.Now()
	for i, c := range []struct {
		at   time.Duration
		want bool
	}{
		{0, true},
		{2 * time.Second, false}, // 5 s after the first
		{6 * time.Second, true},
		{15 * time.Second, false}, // 15 s after the second
		{22 * time.Second, true},
		{60 * time.Second, false}, // three in five minutes
		{5*time.Minute + time.Second, true},
	} {
		if got := s.permitRestart(t0.Add(c.at)); got != c.want {
			t.Errorf("%d at %s: %v, want %v", i, c.at, got, c.want)
		}
	}
}

func TestLiveSharedSession(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "forever", func(c *Config) { c.MaxPerUser = 1; c.LiveWindow = 20 * time.Second })
	var stopped atomic.Int32
	lo := LiveOptions{Key: "src\x00\x00ch1", Group: "src", OnStop: func() { stopped.Add(1) }}
	req := liveRequest(t, "ann", liveMedia(), chrome)
	s, err := tm.StartLive(context.Background(), req, lo)
	if err != nil {
		t.Fatal(err)
	}
	if args := fakeRuns(t, tm.fake)[0]; argAfter(args, "-hls_list_size") != "5" {
		t.Errorf("window: %v", args)
	}
	accept := func(m MediaInfo, d Decision) bool { return Plays(m, d, safari, DecideOptions{Live: true}) }
	j, ok := tm.JoinLive(lo.Key, accept)
	if !ok || j != s {
		t.Fatalf("join: %v %v", j, ok)
	}
	if _, ok := tm.JoinLive("src\x00\x00ch2", accept); ok {
		t.Error("joined another channel")
	}
	if _, ok := tm.JoinLive(lo.Key, func(MediaInfo, Decision) bool { return false }); ok {
		t.Error("joined a session the device can't play")
	}
	if in := s.Info(); !in.Live || in.Viewers != 2 || in.Duration != 0 {
		t.Errorf("info %+v", in)
	}
	if _, err := s.Seek(context.Background(), time.Minute); !errors.Is(err, ErrLiveSeek) {
		t.Errorf("seek: %v", err)
	}

	// A user's own play doesn't evict the channel they share (the API
	// limits viewers' tickets itself).
	vod, err := tm.Start(context.Background(), request(t, "ann", remuxDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	defer vod.Stop()
	if _, ok := tm.Get(s.ID()); !ok {
		t.Fatal("the live session was evicted")
	}

	// The first viewer leaving keeps it; the last ends it.
	s.Release()
	if _, ok := tm.Get(s.ID()); !ok || stopped.Load() != 0 {
		t.Fatal("stopped with a viewer left")
	}
	s.Release()
	if _, ok := tm.Get(s.ID()); ok {
		t.Fatal("still running with no viewers")
	}
	if stopped.Load() != 1 {
		t.Errorf("OnStop ran %d times", stopped.Load())
	}
	if _, err := os.Stat(s.dir); !os.IsNotExist(err) {
		t.Errorf("directory left: %v", err)
	}
	if _, ok := tm.JoinLive(lo.Key, accept); ok {
		t.Error("joined a stopped session")
	}
}

func TestLiveLimits(t *testing.T) {
	tm := newManager(t, "forever", func(c *Config) { c.MaxTranscodes = 1 })
	req := liveRequest(t, "ann", liveMedia(), chrome) // a transcode
	a, err := tm.StartLive(context.Background(), req, LiveOptions{Key: "a", Group: "tuner", MaxInGroup: 2})
	if err != nil {
		t.Fatal(err)
	}
	// Shared viewers don't take another conversion.
	if _, ok := tm.JoinLive("a", func(MediaInfo, Decision) bool { return true }); !ok {
		t.Fatal("no join")
	}
	if _, err := tm.StartLive(context.Background(), req, LiveOptions{Key: "b", Group: "tuner", MaxInGroup: 2}); !errors.Is(err, ErrCapacity) {
		t.Errorf("second transcode: %v", err)
	}
	copyReq := liveRequest(t, "bob", testMedia(), chrome)
	if _, err := tm.StartLive(context.Background(), copyReq, LiveOptions{Key: "c", Group: "tuner", MaxInGroup: 2}); err != nil {
		t.Fatalf("a copy on the second tuner: %v", err)
	}
	if n := tm.GroupSessions("tuner"); n != 2 {
		t.Errorf("%d live sessions", n)
	}
	if _, err := tm.StartLive(context.Background(), copyReq, LiveOptions{Key: "d", Group: "tuner", MaxInGroup: 2}); !errors.Is(err, ErrSourceBusy) {
		t.Errorf("third tuner: %v", err)
	}
	a.Stop()
	if _, err := tm.StartLive(context.Background(), copyReq, LiveOptions{Key: "d", Group: "tuner", MaxInGroup: 2}); err != nil {
		t.Errorf("after a tuner freed: %v", err)
	}
	if _, err := tm.StartLive(context.Background(), request(t, "bob", remuxDecision(t)), LiveOptions{Key: "e"}); err == nil {
		t.Error("StartLive took a stream that isn't live")
	}
}

func TestLiveEndsWithStream(t *testing.T) {
	// Long enough that the start sees its first segments before the end.
	tm := newManager(t, "ok", nil, "FAKE_SEGMENTS=6", "FAKE_DELAY=100ms")
	var stopped atomic.Int32
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", testMedia(), chrome),
		LiveOptions{Key: "k", OnStop: func() { stopped.Add(1) }})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, ok := tm.Get(s.ID()); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the session outlived its stream")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// OnStop runs once the session is gone from the list.
	for stopped.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if stopped.Load() != 1 {
		t.Errorf("OnStop ran %d times", stopped.Load())
	}
}

// A stopped channel's FFmpeg holds its tuner until it exits, so the
// session counts toward its group until then (review finding 7).
func TestLiveStoppingHoldsTuner(t *testing.T) {
	tm := newManager(t, "stubborn", func(c *Config) { c.StopGrace = 700 * time.Millisecond })
	lo := LiveOptions{Key: "k1", Group: "tuner", MaxInGroup: 1}
	s, err := tm.StartLive(context.Background(), liveRequest(t, "ann", testMedia(), chrome), lo)
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() { s.Stop(); close(stopped) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, ok := tm.Get(s.ID()); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the session wasn't stopped")
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-stopped:
		t.Fatal("FFmpeg exited at once; the test needs it to linger")
	default:
	}
	if n := tm.GroupSessions("tuner"); n != 1 {
		t.Errorf("a stopping session counts %d, want 1", n)
	}
	lo.Key = "k2"
	if _, err := tm.StartLive(context.Background(), liveRequest(t, "bob", testMedia(), chrome), lo); !errors.Is(err, ErrSourceBusy) {
		t.Errorf("start while the tuner is still held: %v, want ErrSourceBusy", err)
	}
	<-stopped
	if n := tm.GroupSessions("tuner"); n != 0 {
		t.Errorf("%d sessions after FFmpeg exited", n)
	}
}

// Viewers share a session only when their own decision is its decision
// (review finding 2).
func TestSameOutput(t *testing.T) {
	m := liveMedia()
	m.Audio = append(m.Audio, AudioTrack{Index: 3, Codec: "ac3", Channels: 2, SampleRate: 48000, Language: "spa"})
	base, err := Decide(m, false, chrome, DecideOptions{Live: true})
	if err != nil {
		t.Fatal(err)
	}
	same, _ := Decide(m, false, chrome, DecideOptions{Live: true})
	if !SameOutput(base, same) {
		t.Fatalf("equal decisions differ: %+v %+v", base, same)
	}
	spanish := 3
	for name, o := range map[string]DecideOptions{
		"height": {Live: true, MaxHeight: 144},
		"audio":  {Live: true, Audio: &spanish},
	} {
		d, err := Decide(m, false, chrome, o)
		if err != nil {
			t.Fatal(name, err)
		}
		if SameOutput(base, d) {
			t.Errorf("%s: %+v counted the same as %+v", name, d, base)
		}
	}
	low := chrome
	low.MaxBitrate = 64000
	d, err := Decide(m, false, low, DecideOptions{Live: true})
	if err != nil {
		t.Fatal(err)
	}
	if SameOutput(base, d) {
		t.Errorf("bitrate: %+v counted the same as %+v", d, base)
	}
}

// The chosen audio track: the ingest copies that stream (by its index in
// the source) and the encoder maps the only audio the ingest wrote, both
// copied and split off an encode.
func TestLiveArgsChosenAudio(t *testing.T) {
	m := testMedia()
	m.Container, m.Subtitles = "mpegts", nil
	m.Audio = append(m.Audio, AudioTrack{Index: 4, Codec: "aac", Profile: "LC", Channels: 1, SampleRate: 48000, Language: "spa"})
	st := testStream()
	st.Live = true
	for _, c := range []struct {
		name  string
		o     DecideOptions
		split bool
		maps  []string
	}{
		{"copy", DecideOptions{Live: true, Audio: new(4)}, false, []string{"-map", "0:v:0", "-map", "0:a:0"}},
		{"split", DecideOptions{Live: true, Audio: new(4), MaxHeight: 480, MaxHeightAll: true}, true, []string{"-map", "0:v:0", "-map", "1:a:0"}},
	} {
		d, err := Decide(m, false, chrome, c.o)
		if err != nil || d.Audio.Index != 4 {
			t.Fatalf("%s: %+v %v", c.name, d, err)
		}
		j := Job{Stream: st, Media: m, Decision: d, Run: 1, Live: true}
		if SplitAudio(j) != c.split {
			t.Errorf("%s: split %v", c.name, !c.split)
		}
		in, err := IngestArgs(j)
		if err != nil || !hasSeq(in, "-map", "0:0", "-map", "0:4", "-c", "copy") {
			t.Errorf("%s ingest: %q %v", c.name, in, err)
		}
		args, err := Encoder{}.Args(j)
		if err != nil || !hasSeq(args, c.maps...) || slices.Contains(args, "0:4") {
			t.Errorf("%s args: %q %v", c.name, args, err)
		}
	}
}

// A DVB subtitle burned into a channel: the ingest copies it after the
// audio, and the encoder overlays the ingest's only subtitle stream on
// its video (on the CPU), the audio still split off.
func TestLiveArgsBurnIn(t *testing.T) {
	m := liveMedia()
	m.Subtitles = []SubtitleTrack{{Index: 5, Codec: "dvb_subtitle", Language: "deu", Bitmap: true}}
	d, err := Decide(m, false, chrome, DecideOptions{Live: true, Subtitle: new(5)})
	if err != nil || !d.Video.Burn || d.Video.BurnIndex != 5 || !d.Video.Deinterlace {
		t.Fatalf("%+v %v", d, err)
	}
	st := testStream()
	st.Live = true
	j := Job{Stream: st, Media: m, Decision: d, Run: 1, Live: true}
	in, err := IngestArgs(j)
	if err != nil || !hasSeq(in, "-map", "0:0", "-map", "0:1", "-map", "0:5", "-c", "copy", "-f", "mpegts", "pipe:1") {
		t.Errorf("ingest: %q %v", in, err)
	}
	for _, e := range []Encoder{{}, {Accel: NVENC}} {
		args, err := e.Args(j)
		if err != nil {
			t.Fatal(err)
		}
		graph := argAfter(args, "-filter_complex")
		if !strings.HasPrefix(graph, "[0:v:0]yadif=0[base];[base][0:s:0]overlay=eof_action=pass,") ||
			!hasSeq(args, "-map", "[v]", "-map", "1:a:0") || slices.Contains(args, "-vf") ||
			slices.Contains(args, "-hwaccel") || argAfter(args, "-fps_mode") != "vfr" {
			t.Errorf("%s: %q", e.Accel, args)
		}
	}
	// Without the choice, nothing of the subtitle reaches the pipeline.
	plain, _ := Decide(m, false, chrome, DecideOptions{Live: true})
	j.Decision = plain
	in, _ = IngestArgs(j)
	args, _ := Encoder{}.Args(j)
	if slices.Contains(in, "0:5") || slices.Contains(args, "-filter_complex") || !hasSeq(args, "-map", "0:v:0", "-map", "1:a:0") {
		t.Errorf("plain: %q / %q", in, args)
	}
}
