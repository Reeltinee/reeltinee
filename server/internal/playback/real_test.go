//go:build unix

package playback

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// The TestReal tests run live sessions through the real FFmpeg and
// ffprobe: the production ingest, split-audio and copy paths, against a
// channel served at real time. They run only with REELTINEE_TEST_FFMPEG=1,
// so plain go test needs no FFmpeg.

// realTools returns ffmpeg and ffprobe, or skips the test.
func realTools(t *testing.T) (ffmpeg, ffprobe string) {
	t.Helper()
	if os.Getenv("REELTINEE_TEST_FFMPEG") != "1" {
		t.Skip("REELTINEE_TEST_FFMPEG=1 runs the real-FFmpeg tests")
	}
	ffmpeg, err1 := exec.LookPath("ffmpeg")
	ffprobe, err2 := exec.LookPath("ffprobe")
	if err1 != nil || err2 != nil {
		t.Fatal("REELTINEE_TEST_FFMPEG=1 but ffmpeg or ffprobe is not on PATH")
	}
	out, _ := exec.Command(ffmpeg, "-hide_banner", "-version").Output()
	t.Logf("%s", strings.SplitN(string(out), "\n", 2)[0])
	return ffmpeg, ffprobe
}

// relayEnv is the environment the API gives FFmpeg and ffprobe for its
// relay at base (api.Relay.Env): the server they read is their HTTP proxy
// for every other host.
func relayEnv(base string) []string {
	return []string{"http_proxy=" + base, "no_proxy="}
}

// Source kinds for makeChannel.
const (
	mpeg2Interlaced = "mpeg2i" // 720x480i MPEG-2 (29.97 interlaced frames), AC-3 stereo
	mpeg2NoAudio    = "mpeg2i-silent"
	h264Progressive = "h264"       // 1280x720p30 H.264, AAC-LC stereo
	mpeg2Sync       = "mpeg2-sync" // 720p60 MPEG-2 with B-frames and 5.1 AC-3: black with a white flash and a beep together every 2 s
)

// makeChannel writes an MPEG-TS clip of kind lasting dur, its timestamps
// starting offset later than FFmpeg's own start.
func makeChannel(t *testing.T, ffmpeg, dir, kind string, dur, offset time.Duration) string {
	t.Helper()
	path := filepath.Join(dir, fmt.Sprintf("%s-%d.ts", kind, offset/time.Second))
	secs := fmt.Sprint(dur.Seconds())
	args := []string{"-hide_banner", "-loglevel", "error", "-y"}
	switch kind {
	case mpeg2Interlaced, mpeg2NoAudio:
		args = append(args, "-f", "lavfi", "-i", "testsrc2=size=720x480:rate=60000/1001,tinterlace=mode=interleave_top,setfield=tff")
		if kind == mpeg2Interlaced {
			args = append(args, "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000")
		}
		// setfield=tff marks the frames top field first, which the encoder
		// writes (FFmpeg 9.0 removed -top, which did the same).
		args = append(args, "-t", secs, "-c:v", "mpeg2video", "-flags", "+ildct+ilme",
			"-b:v", "4M", "-g", "15", "-pix_fmt", "yuv420p")
		if kind == mpeg2Interlaced {
			args = append(args, "-c:a", "ac3", "-ac", "2", "-b:a", "192k")
		}
	case mpeg2Sync:
		// The flash and the beep last 0.2 s from each even second. Its
		// timestamps start at 100 s, as a channel's are never 0.
		args = append(args, "-f", "lavfi", "-i", "color=black:size=1280x720:rate=60000/1001,"+
			"drawbox=c=white:t=fill:enable='lt(mod(t,2),0.2)'",
			"-f", "lavfi", "-i", "sine=frequency=1000:sample_rate=48000,volume=enable='gte(mod(t,2),0.2)':volume=0",
			"-t", secs, "-c:v", "mpeg2video", "-bf", "2", "-b:v", "4M", "-g", "60", "-pix_fmt", "yuv420p",
			"-c:a", "ac3", "-ac", "6", "-b:a", "384k", "-output_ts_offset", "100")
	case h264Progressive:
		args = append(args, "-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=30",
			"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000",
			"-t", secs, "-c:v", "libx264", "-preset", "ultrafast", "-g", "30", "-pix_fmt", "yuv420p",
			"-c:a", "aac", "-profile:a", "aac_low", "-ac", "2", "-b:a", "128k")
	default:
		t.Fatalf("kind %q", kind)
	}
	if offset > 0 {
		args = append(args, "-output_ts_offset", fmt.Sprint(offset.Seconds()))
	}
	args = append(args, "-f", "mpegts", path)
	if out, err := exec.Command(ffmpeg, args...).CombinedOutput(); err != nil {
		t.Fatalf("making %s: %v\n%s", kind, err, out)
	}
	return path
}

// liveChannel serves a clip as a channel airing at real time: every
// request joins where the broadcast is now (on a packet boundary), and
// once the clip is over the connection stays open with nothing more, as a
// channel whose upstream stalls.
type liveChannel struct {
	data  []byte
	dur   time.Duration
	start time.Time // when it began to air
	// keyframe joins as the server's relay hands a channel on (api's
	// tsJoin): the program tables first, then from the next video
	// keyframe. Without it a request joins on any packet, and the ingest
	// copies up to a GOP of sound ahead of the first picture, which an
	// encoder's half-second probe can end on: whether it does depends on
	// when, in the GOP, the test happened to tune in.
	keyframe bool
	// behind starts every request after the first this far back, as
	// Dispatcharr starts a new client a few chunks behind its newest.
	behind time.Duration
	conns  atomic.Int32
}

// videoKeyframeAt reports whether the MPEG-TS packet p starts a video PES
// at a random access point.
func videoKeyframeAt(p []byte) bool {
	if len(p) < tsPacket || p[0] != 0x47 || p[1]&0x40 == 0 || p[3]&0x20 == 0 || p[4] == 0 || p[5]&0x40 == 0 {
		return false
	}
	off := 5 + int(p[4])
	return off+4 <= len(p) && p[off] == 0 && p[off+1] == 0 && p[off+2] == 1 && p[off+3]&0xF0 == 0xE0
}

// tables is the clip's first PAT packet and the first packet of the PMT
// it names.
func (c *liveChannel) tables() []byte {
	pid := func(p []byte) int { return int(p[1]&0x1f)<<8 | int(p[2]) }
	var pat []byte
	pmt := -1
	for at := 0; at+tsPacket <= len(c.data); at += tsPacket {
		p := c.data[at : at+tsPacket]
		switch {
		case pat == nil && pid(p) == 0 && p[1]&0x40 != 0:
			sec := 5 + int(p[4])
			// Programs start 8 bytes into the section; the first one
			// numbered other than 0 names the PMT.
			for e := sec + 8; e+4 <= tsPacket; e += 4 {
				if p[e] != 0 || p[e+1] != 0 {
					pat, pmt = p, int(p[e+2]&0x1f)<<8|int(p[e+3])
					break
				}
			}
		case pat != nil && pid(p) == pmt && p[1]&0x40 != 0:
			return append(append([]byte{}, pat...), p...)
		}
	}
	return nil
}

func (c *liveChannel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rate := float64(len(c.data)) / c.dur.Seconds() // bytes per second
	pos := func() int {
		n := int(time.Since(c.start).Seconds() * rate)
		return min(n-n%tsPacket, len(c.data))
	}
	w.Header().Set("Content-Type", "video/mp2t")
	fl, _ := w.(http.Flusher)
	at := pos()
	if c.conns.Add(1) > 1 && c.behind > 0 {
		at = max(at-int(c.behind.Seconds()*rate), 0)
		at -= at % tsPacket
	}
	if c.keyframe {
		// Wait for the next keyframe to air, then send the tables and it.
		for {
			end := pos()
			for ; at+tsPacket <= end && !videoKeyframeAt(c.data[at:at+tsPacket]); at += tsPacket {
			}
			if at+tsPacket <= end || end >= len(c.data) {
				break
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
		if _, err := w.Write(c.tables()); err != nil {
			return
		}
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		// A little ahead of the clock, as a live source's buffer is.
		end := min(pos()+int(rate/2)-int(rate/2)%tsPacket, len(c.data))
		if end > at {
			if _, err := w.Write(c.data[at:end]); err != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
			at = end
		}
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
		}
	}
}

// growth is one moment the session's playlist grew.
type growth struct {
	at       time.Time
	run      int
	segments int
	duration time.Duration
}

// watchPlaylist records every time the current run's playlist grows,
// until stop is closed.
func watchPlaylist(s *Session, stop <-chan struct{}) <-chan []growth {
	out := make(chan []growth, 1)
	go func() {
		var gs []growth
		last := growth{}
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				out <- gs
				return
			case <-tick.C:
			}
			r := s.current()
			if r == nil {
				continue
			}
			p, _ := readPlaylist(filepath.Join(s.dir, r.files.Playlist))
			if r.n != last.run || len(p.Segments) != last.segments {
				last = growth{at: time.Now(), run: r.n, segments: len(p.Segments), duration: p.Duration()}
				if last.segments > 0 {
					gs = append(gs, last)
				}
			}
		}
	}()
	return out
}

// speed is media written per second of wall time between the first and
// the last growth of run n (each is when a segment was complete, so both
// ends are measured alike).
func speed(gs []growth, run int) (float64, int, time.Duration) {
	var first, last *growth
	for i := range gs {
		if gs[i].run != run {
			continue
		}
		if first == nil {
			first = &gs[i]
		}
		last = &gs[i]
	}
	if first == nil || last == first {
		return 0, 0, 0
	}
	return (last.duration - first.duration).Seconds() / last.at.Sub(first.at).Seconds(), last.segments, last.duration
}

// probeStreams returns "video:codec" and "audio:codec" for the
// session's init segment joined with segment name.
func probeStreams(t *testing.T, ffprobe string, s *Session, name string) []string {
	t.Helper()
	r := s.current()
	init, err1 := os.ReadFile(filepath.Join(s.dir, r.files.Init))
	seg, err2 := os.ReadFile(filepath.Join(s.dir, name))
	if err1 != nil || err2 != nil {
		t.Fatalf("reading the segment: %v %v", err1, err2)
	}
	path := filepath.Join(t.TempDir(), "joined.mp4")
	os.WriteFile(path, append(init, seg...), 0o600)
	out, err := exec.Command(ffprobe, "-v", "error", "-show_streams", "-of", "json", path).Output()
	if err != nil {
		t.Fatalf("ffprobe: %v", err)
	}
	var v struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			CodecName string `json:"codec_name"`
			Profile   string `json:"profile"`
		} `json:"streams"`
	}
	json.Unmarshal(out, &v)
	var got []string
	for _, st := range v.Streams {
		got = append(got, st.CodecType+":"+st.CodecName)
	}
	return got
}

type realCase struct {
	kind string
	clip time.Duration
	jump bool // a second clip follows, its timestamps 60 s ahead
	// switchBack makes the jump a switch to a provider whose clock is
	// 335 s behind, and a reconnect replays the 4 s before it
	// (liveChannel.behind).
	switchBack bool
	want       []string // streams of a written segment
	method     Method
	split      bool
	sync       bool // measure how far the sound is from the picture (mpeg2Sync)
	// rawFirst starts the session for the new player alone (RawOnly),
	// then asks for its HLS, which starts the encoder partway.
	rawFirst bool
	// rung adds a 480-line rung partway (ladder.go): its encoder joins the
	// channel's ingest mid-GOP, and is held to what the session is.
	rung bool
}

func runReal(t *testing.T, c realCase) {
	ffmpeg, ffprobe := realTools(t)
	dir := t.TempDir()
	first, second := time.Duration(0), c.clip+60*time.Second
	if c.switchBack {
		first, second = 400*time.Second, 400*time.Second+c.clip-335*time.Second
	}
	data, err := os.ReadFile(makeChannel(t, ffmpeg, dir, c.kind, c.clip, first))
	if err != nil {
		t.Fatal(err)
	}
	if c.sync {
		data = leadVideo(data, time.Second)
	}
	total := c.clip
	if c.jump {
		more, err := os.ReadFile(makeChannel(t, ffmpeg, dir, c.kind, c.clip, second))
		if err != nil {
			t.Fatal(err)
		}
		data, total = append(data, more...), 2*c.clip
	}
	start := time.Now()
	if c.sync {
		// Joined partway, as a viewer tunes in: the audio starts before
		// the first keyframe. (The other clips carry their H.264 headers
		// only at the start.)
		start = start.Add(-7300 * time.Millisecond)
	}
	ch := &liveChannel{data: data, dur: total, start: start, keyframe: !c.sync}
	if c.switchBack {
		ch.behind = 4 * time.Second
	}
	srv := httptest.NewServer(ch)
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	policy := source.URLPolicy{AllowHosts: []string{u.Hostname()}}
	stream := source.Stream{URL: srv.URL + "/live.ts", Container: "mpegts", Live: true}

	m, err := (&Prober{FFprobe: ffprobe, Policy: policy, Env: relayEnv(srv.URL)}).Probe(context.Background(), stream)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("probe: %+v video %+v audio %+v", m.Container, *m.Video, m.Audio)
	d, err := Decide(m, false, chrome, DecideOptions{Live: true})
	if err != nil {
		t.Fatal(err)
	}
	if d.Method != c.method {
		t.Fatalf("decision %+v, want %s", d, c.method)
	}
	if c.kind != h264Progressive && c.kind != mpeg2Sync && !d.Video.Deinterlace {
		t.Errorf("the interlaced source isn't deinterlaced: %+v (probe %+v)", d.Video, *m.Video)
	}

	logs := &syncBuffer{}
	mgr, err := NewManager(Config{FFmpeg: ffmpeg, WorkDir: t.TempDir(), Policy: policy, Env: relayEnv(srv.URL),
		Encoder: Encoder{Accel: Accel(cmp.Or(os.Getenv("REELTINEE_TEST_ACCEL"), string(Software)))}, SegmentDuration: 2 * time.Second, StartTimeout: 40 * time.Second,
		Log: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close(context.Background())
	defer func() {
		if t.Failed() {
			t.Logf("logs:\n%s", logs.String())
		}
	}()
	s, err := mgr.StartLive(context.Background(), StartRequest{UserID: "u", ItemKey: "ch", Stream: stream, Media: m, Decision: d},
		LiveOptions{Key: "ch", RawOnly: c.rawFirst})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	wantRun := 1
	if c.rawFirst {
		w := httptest.NewRecorder()
		mgr.ServeRaw(w, httptest.NewRequest(http.MethodGet, "/x", nil), s.ID(), RawPlaylist, nil)
		if w.Code != http.StatusOK || !s.Info().RawOnly {
			t.Fatalf("raw-only start: %d, raw-only %v", w.Code, s.Info().RawOnly)
		}
		time.Sleep(3 * time.Second)
		if err := s.EnableHLS(context.Background()); err != nil {
			t.Fatal(err)
		}
		wantRun = 2
	}
	if got := SplitAudio(Job{Live: true, Decision: d}); got != c.split {
		t.Errorf("split audio %v, want %v", got, c.split)
	}
	stop := make(chan struct{})
	watched := watchPlaylist(s, stop)
	var rung *Session
	var rungWatched <-chan []growth
	if c.rung {
		time.Sleep(3 * time.Second)
		small := chrome
		small.MaxHeight, small.MaxBitrate = 480, 2_000_000
		var ok bool
		rung, ok, err = mgr.AddRung(context.Background(), "ch", "v", func(m MediaInfo) (Decision, error) {
			return Decide(m, false, small, DecideOptions{Live: true})
		}, false)
		if !ok || err != nil {
			t.Fatalf("rung: %v %v", ok, err)
		}
		defer rung.Stop()
		rungWatched = watchPlaylist(rung, stop)
	}

	// Until the channel has aired and the encoder had a moment more.
	time.Sleep(time.Until(ch.start.Add(total + 3*time.Second)))
	close(stop)
	gs := <-watched
	if _, ok := mgr.Get(s.ID()); !ok {
		t.Fatalf("the session ended:\n%s", s.Diagnostics())
	}
	r := s.current()
	p, _ := readPlaylist(filepath.Join(s.dir, r.files.Playlist))
	if len(p.Segments) < 3 {
		t.Fatalf("run %d wrote %d segments", r.n, len(p.Segments))
	}
	v, segs, dur := speed(gs, r.n)
	t.Logf("%s: run %d wrote %d segments, %s of media; %.3fx real time", c.kind, r.n, segs, dur, v)
	if v < 0.9 {
		t.Errorf("speed %.3fx, want at least 0.9x", v)
	}
	got := probeStreams(t, ffprobe, s, p.Segments[len(p.Segments)-1].Name)
	if strings.Join(got, ",") != strings.Join(c.want, ",") {
		t.Errorf("segment streams %v, want %v", got, c.want)
	}

	if c.sync {
		checkSync(t, ffmpeg, s, p.Segments)
	}
	if rung != nil {
		checkRung(t, ffprobe, ffmpeg, rung, <-rungWatched, c)
		if n := strings.Count(logs.String(), "playback: starting ingest"); n != 1 {
			t.Errorf("%d ingests, want the channel's alone", n)
		}
	}

	restarts := strings.Count(logs.String(), "live pipeline restarted")
	// A channel whose H.264 headers came only at the clip's start, joined
	// partway, starts again once with the long probe (probeFailedIn): that
	// restart is the fix for late parameter sets, not a
	// fault, and its run counts as the one wanted.
	if late := strings.Count(logs.String(), `reason="the video's parameters came after the probe"`); late > 0 {
		restarts -= late
		wantRun += late
	}
	if !c.jump {
		if restarts != 0 || r.n != wantRun {
			t.Errorf("%d restarts, run %d, without a jump", restarts, r.n)
		}
		return
	}
	b, _ := os.ReadFile(filepath.Join(s.dir, r.files.Playlist))
	t.Logf("after the jump: %d restart(s), run %d, playlist:\n%s", restarts, r.n, b)
	if restarts != 1 || r.n != 2 || !strings.Contains(logs.String(), "live source timestamps jumped") {
		t.Errorf("%d restarts, run %d, want one restart", restarts, r.n)
	}
	if !strings.Contains(string(b), "#EXT-X-DISCONTINUITY") {
		t.Error("no #EXT-X-DISCONTINUITY after the restart")
	}
	// The restarted run carried on for most of the second clip.
	if dur < c.clip/2 {
		t.Errorf("the restarted run wrote only %s", dur)
	}
}

// Interlaced MPEG-2 with AC-3, as an antenna channel: deinterlaced and
// encoded to H.264, the audio converted from its own demuxer.
func TestRealLiveMPEG2SplitAudio(t *testing.T) {
	runReal(t, realCase{kind: mpeg2Interlaced, clip: 30 * time.Second, method: Transcode, split: true,
		want: []string{"video:h264", "audio:aac"}})
}

// The same with no audio track.
func TestRealLiveMPEG2NoAudio(t *testing.T) {
	runReal(t, realCase{kind: mpeg2NoAudio, clip: 30 * time.Second, method: Transcode,
		want: []string{"video:h264"}})
}

// H.264 with AAC-LC plays as it is: the copy path, no encoder.
func TestRealLiveH264Copy(t *testing.T) {
	runReal(t, realCase{kind: h264Progressive, clip: 30 * time.Second, method: Remux,
		want: []string{"video:h264", "audio:aac"}})
}

// The source's timestamps jump 60 s ahead halfway (an upstream failing
// over): the session restarts once, carries on, and marks the break.
func TestRealLiveTimestampJump(t *testing.T) {
	runReal(t, realCase{kind: mpeg2Interlaced, clip: 25 * time.Second, jump: true,
		method: Transcode, split: true, want: []string{"video:h264", "audio:aac"}})
}

// Halfway, the upstream switches to another provider whose clock is
// 335 s behind, and the reconnect replays the seconds before the switch
// (as Dispatcharr's fail-back does): one restart, not two, and the
// channel carries on.
func TestRealLiveSourceSwitchBack(t *testing.T) {
	runReal(t, realCase{kind: mpeg2Interlaced, clip: 25 * time.Second, jump: true, switchBack: true,
		method: Transcode, split: true, want: []string{"video:h264", "audio:aac"}})
}

// Interlaced MPEG-2 with AC-3 whose flashes and beeps coincide: after
// the split-audio encode, each beep must still start with its flash.
func TestRealLiveAVSync(t *testing.T) {
	runReal(t, realCase{kind: mpeg2Sync, clip: 30 * time.Second, method: Transcode, split: true, sync: true,
		want: []string{"video:h264", "audio:aac"}})
}

// The same, started for the new player alone: its encoder starts once the
// usual player asks, partway, and keeps the sound with the picture.
func TestRealLiveRawFirst(t *testing.T) {
	runReal(t, realCase{kind: mpeg2Sync, clip: 45 * time.Second, method: Transcode, split: true, sync: true, rawFirst: true,
		want: []string{"video:h264", "audio:aac"}})
}

// The same with a 480p rung added partway: its encoder joins the
// channel's ingest mid-GOP, keeps pace, is 480 lines high and keeps the
// sound with the picture; the channel is read once.
func TestRealLiveRung(t *testing.T) {
	runReal(t, realCase{kind: mpeg2Sync, clip: 30 * time.Second, method: Transcode, split: true, sync: true, rung: true,
		want: []string{"video:h264", "audio:aac"}})
}

// checkRung checks rung after its channel has aired (see TestRealLiveRung).
func checkRung(t *testing.T, ffprobe, ffmpeg string, rung *Session, gs []growth, c realCase) {
	t.Helper()
	r := rung.current()
	if r == nil {
		t.Fatal("the rung has no run")
	}
	p, _ := readPlaylist(filepath.Join(rung.dir, r.files.Playlist))
	if len(p.Segments) < 3 {
		t.Fatalf("the rung wrote %d segments:\n%s", len(p.Segments), rung.Diagnostics())
	}
	v, segs, dur := speed(gs, r.n)
	t.Logf("rung: run %d wrote %d segments, %s of media; %.3fx real time", r.n, segs, dur, v)
	if v < 0.9 {
		t.Errorf("rung speed %.3fx, want at least 0.9x", v)
	}
	last := p.Segments[len(p.Segments)-1].Name
	if got := probeStreams(t, ffprobe, rung, last); strings.Join(got, ",") != strings.Join(c.want, ",") {
		t.Errorf("rung segment streams %v, want %v", got, c.want)
	}
	joined := append(mustRead(t, filepath.Join(rung.dir, r.files.Init)), mustRead(t, filepath.Join(rung.dir, last))...)
	f := filepath.Join(t.TempDir(), "rung.mp4")
	if err := os.WriteFile(f, joined, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(ffprobe, "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=height",
		"-of", "csv=p=0", f).Output()
	// fitSize keeps both sides even: 1280x720 in a 480-line box is 852x478.
	if h, _ := strconv.Atoi(strings.TrimSpace(string(out))); err != nil || h < 470 || h > 480 {
		t.Errorf("rung height %q (%v), want about 480", out, err)
	}
	checkStart(t, ffprobe, rung, p.Segments[0].Name)
	if c.sync {
		checkSync(t, ffmpeg, rung, p.Segments)
	}
}

// checkStart fails if the sound in a session's first segment starts more
// than 80 ms from its picture, the most a viewer won't notice: a rung that
// joined its channel mid-GOP had sound 1.7 s ahead of a picture still
// waiting for a keyframe, and one joined at a keyframe still began with
// the AAC PES muxed before it (159 ms ahead before audioTrim).
func checkStart(t *testing.T, ffprobe string, s *Session, first string) {
	t.Helper()
	r := s.current()
	joined := append(mustRead(t, filepath.Join(s.dir, r.files.Init)), mustRead(t, filepath.Join(s.dir, first))...)
	f := filepath.Join(t.TempDir(), "first.mp4")
	if err := os.WriteFile(f, joined, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(ffprobe, "-v", "error", "-show_entries", "stream=codec_type,start_time",
		"-of", "csv=p=0", f).Output()
	if err != nil {
		t.Fatalf("probing the first segment: %v", err)
	}
	start := map[string]float64{}
	for _, line := range strings.Fields(string(out)) {
		kind, at, ok := strings.Cut(line, ",")
		if v, err := strconv.ParseFloat(at, 64); ok && err == nil {
			if _, seen := start[kind]; !seen {
				start[kind] = v
			}
		}
	}
	a, okA := start["audio"]
	v, okV := start["video"]
	if !okA || !okV {
		t.Fatalf("first segment starts %q", out)
	}
	t.Logf("first segment: sound starts %+.3fs from the picture", a-v)
	if d := a - v; d < -0.08 || d > 0.08 {
		t.Errorf("sound starts %+.3fs from the picture, want within 0.08s", d)
	}
}

// checkSync joins the session's init segment and segs and fails if a
// beep (the end of a silence) starts more than 80 ms from its flash (the
// end of a black stretch), the most a viewer won't notice.
func checkSync(t *testing.T, ffmpeg string, s *Session, segs []segmentEntry) {
	t.Helper()
	r := s.current()
	joined := filepath.Join(t.TempDir(), "joined.mp4")
	var all []byte
	for _, name := range append([]string{r.files.Init}, segNames(segs)...) {
		b, err := os.ReadFile(filepath.Join(s.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, b...)
	}
	if err := os.WriteFile(joined, all, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(ffmpeg, "-hide_banner", "-nostats", "-i", joined,
		"-vf", "blackdetect=d=0.05:pix_th=0.3", "-af", "silencedetect=n=-30dB:d=0.05", "-f", "null", "-").CombinedOutput()
	if err != nil {
		t.Fatalf("measuring: %v\n%s", err, out)
	}
	// Chrome's MSE ignores edit lists: a track whose start lives only in
	// an empty edit plays from 0 there, out of step with the other.
	if n := emptyEdits(mustRead(t, filepath.Join(s.dir, r.files.Init))); n > 0 {
		t.Errorf("the init segment keeps %d track start(s) in empty edits, which MSE ignores", n)
	}
	flashes, beeps := detected(string(out), "black_end:"), detected(string(out), "silence_end:")
	if len(flashes) < 5 || len(beeps) < 5 {
		t.Fatalf("%d flashes, %d beeps:\n%s", len(flashes), len(beeps), out)
	}
	var offsets []float64
	for _, b := range beeps {
		// The audio of a join starts before the first keyframe: a beep
		// before the picture has no flash to match.
		if b < flashes[0]-1 {
			continue
		}
		best := flashes[0]
		for _, f := range flashes {
			if abs(b-f) < abs(b-best) {
				best = f
			}
		}
		offsets = append(offsets, b-best)
	}
	t.Logf("audio minus video at each beep (s): %.3f", offsets)
	for _, o := range offsets {
		if abs(o) > 0.08 {
			t.Errorf("the sound is %.3f s from the picture (positive: late)", o)
			return
		}
	}
}

func segNames(segs []segmentEntry) []string {
	names := make([]string, len(segs))
	for i, s := range segs {
		names[i] = s.Name
	}
	return names
}

// detected returns the seconds after each key in FFmpeg's filter log.
func detected(log, key string) []float64 {
	var out []float64
	for _, f := range strings.Fields(log) {
		if v, ok := strings.CutPrefix(f, key); ok && v != "" {
			var x float64
			if _, err := fmt.Sscan(v, &x); err == nil {
				out = append(out, x)
			}
		}
	}
	// "black_end: 1.23" has a space after the colon.
	fields := strings.Fields(log)
	for i, f := range fields {
		if f == key && i+1 < len(fields) {
			var x float64
			if _, err := fmt.Sscan(fields[i+1], &x); err == nil {
				out = append(out, x)
			}
		}
	}
	return out
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// leadVideo re-interleaves an MPEG-TS clip so each video packet travels
// lead ahead of the audio of the same time, as a broadcast multiplex
// carries it (the decoder buffers the video longer). Timestamps are kept.
func leadVideo(data []byte, lead time.Duration) []byte {
	type pkt struct {
		at  float64
		buf []byte
		seq int
	}
	last := map[int]float64{}
	var cur float64
	var pkts []pkt
	for i := 0; i+tsPacket <= len(data); i += tsPacket {
		p := data[i : i+tsPacket]
		pid := int(p[1]&0x1f)<<8 | int(p[2])
		// Tables (no PES) travel with whatever came just before them.
		at, timed := last[pid]
		if !timed {
			at = cur
		}
		if p[1]&0x40 != 0 { // payload unit start: a PES header may carry a PTS
			off := 4
			if p[3]&0x20 != 0 {
				off += 1 + int(p[4])
			}
			h := p[off:]
			if len(h) > 14 && h[0] == 0 && h[1] == 0 && h[2] == 1 && h[7]&0x80 != 0 {
				pts := int64(h[9]>>1&7)<<30 | int64(h[10])<<22 | int64(h[11]>>1)<<15 | int64(h[12])<<7 | int64(h[13]>>1)
				at = float64(pts) / 90000
				if h[3] >= 0xe0 && h[3] <= 0xef { // video
					at -= lead.Seconds()
				}
				last[pid] = at
			}
		}
		cur = max(cur, at)
		pkts = append(pkts, pkt{at, p, len(pkts)})
	}
	sort.SliceStable(pkts, func(i, j int) bool { return pkts[i].at < pkts[j].at })
	out := make([]byte, 0, len(data))
	for _, p := range pkts {
		out = append(out, p.buf...)
	}
	return out
}

func mustRead(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// emptyEdits counts the empty edits (media_time -1) in an MP4 init
// segment's edit lists.
func emptyEdits(b []byte) int {
	n := 0
	for len(b) >= 8 {
		size := int(binary.BigEndian.Uint32(b))
		if size < 8 || size > len(b) {
			break
		}
		body := b[8:size]
		switch string(b[4:8]) {
		case "moov", "trak", "edts":
			n += emptyEdits(body)
		case "elst":
			if len(body) < 8 {
				break
			}
			v, count := body[0], int(binary.BigEndian.Uint32(body[4:]))
			entry := 12
			if v == 1 {
				entry = 20
			}
			for i := 0; i < count && 8+(i+1)*entry <= len(body); i++ {
				e := body[8+i*entry:]
				if v == 1 && int64(binary.BigEndian.Uint64(e[8:])) == -1 || v == 0 && int32(binary.BigEndian.Uint32(e[4:])) == -1 {
					n++
				}
			}
		}
		b = b[size:]
	}
	return n
}

// A 480p rung of an H.264 channel with AAC at 128 kb/s, as most IPTV
// channels are: the rung's sound starts with its picture, though AAC's
// PES each carry a few frames (audioTrim).
func TestRealLiveRungAAC(t *testing.T) {
	runReal(t, realCase{kind: h264Progressive, clip: 30 * time.Second, method: Remux, rung: true,
		want: []string{"video:h264", "audio:aac"}})
}

// TestRealProbeSequentialArchive probes a catch-up archive the way a
// provider (through Dispatcharr) answers one: a whole MPEG-TS file with
// Content-Length and Accept-Ranges. Seekable, ffprobe opens it again for
// its end and its start (several opens, each of which can take a second
// or more); a source.Stream.Sequential probe opens it
// once, from its start with no Range, which the relay's held read answers.
func TestRealProbeSequentialArchive(t *testing.T) {
	ffmpeg, ffprobe := realTools(t)
	data, err := os.ReadFile(makeChannel(t, ffmpeg, t.TempDir(), h264Progressive, 40*time.Second, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) <= 5000000 {
		t.Fatalf("the archive (%d bytes) must be more than the probe reads", len(data))
	}
	var mu sync.Mutex
	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range"))
		mu.Unlock()
		w.Header().Set("Content-Type", "video/mp2t")
		http.ServeContent(w, r, "archive.ts", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	p := &Prober{FFprobe: ffprobe, Policy: source.URLPolicy{AllowHosts: []string{u.Hostname()}}}
	probe := func(sequential bool) []string {
		t.Helper()
		mu.Lock()
		ranges = nil
		mu.Unlock()
		m, err := p.Probe(context.Background(), source.Stream{URL: srv.URL + "/archive.ts", Container: "ts", Sequential: sequential})
		if err != nil {
			t.Fatal(err)
		}
		if m.Video == nil || m.Video.Codec != "h264" || m.Video.Height != 720 || len(m.Audio) != 1 {
			t.Errorf("sequential %v: probed %+v", sequential, m)
		}
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(ranges)
	}
	seekable := probe(false)
	t.Logf("seekable probe's requests (Range): %q", seekable)
	if len(seekable) < 2 {
		t.Errorf("a seekable probe opened the archive %d times: this test no longer shows the reopen it guards against", len(seekable))
	}
	if got := probe(true); len(got) != 1 || (got[0] != "" && got[0] != "bytes=0-") {
		t.Errorf("a sequential probe's requests (Range): %q, want one from the start", got)
	}
}
