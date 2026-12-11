//go:build unix

package playback

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

func newProber(t *testing.T, mode string) (*Prober, string, *syncBuffer) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env, dir := fakeEnv(t, "ffprobe", mode, "FAKE_PROBE_JSON="+movieProbe)
	logs := &syncBuffer{}
	return &Prober{
		FFprobe: exe, Env: env, Policy: testPolicy, Timeout: 5 * time.Second,
		Log: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}, dir, logs
}

func TestProbe(t *testing.T) {
	p, dir, logs := newProber(t, "ok")
	m, err := p.Probe(context.Background(), testStream(), secretUser, secretPass)
	if err != nil {
		t.Fatal(err)
	}
	if m.Video == nil || m.Video.Codec != "hevc" || len(m.Audio) != 2 {
		t.Errorf("%+v", m)
	}
	runs := fakeRuns(t, dir)
	if len(runs) != 1 {
		t.Fatalf("%d runs", len(runs))
	}
	args := runs[0]
	if argAfter(args, "-probesize") != "5000000" || argAfter(args, "-analyzeduration") != "5000000" ||
		argAfter(args, "-user_agent") != "Reeltinee/1" || argAfter(args, "-i") != testStream().URL ||
		!strings.HasPrefix(argAfter(args, "-headers"), "Authorization: MediaBrowser") || slices.Contains(args, "hls") ||
		slices.Contains(args, "-count_frames") {
		t.Errorf("args %q", args)
	}
	assertNoSecrets(t, "log", logs.String())
	if !strings.Contains(logs.String(), "-headers ***") {
		t.Errorf("log:\n%s", logs.String())
	}
}

func TestProbeFailureIsRedacted(t *testing.T) {
	p, _, logs := newProber(t, "fail")
	_, err := p.Probe(context.Background(), testStream(), secretUser, secretPass)
	if err == nil {
		t.Fatal("no error")
	}
	assertNoSecrets(t, "error", err.Error())
	assertNoSecrets(t, "log", logs.String())
	if !strings.Contains(logs.String(), "Invalid data") || !strings.Contains(logs.String(), "provider.example/movie/***/***/42.mkv?***") {
		t.Errorf("log:\n%s", logs.String())
	}
}

// A playlist that fails as a plain URL is tried again as HLS.
func TestProbeRetriesAsHLS(t *testing.T) {
	p, dir, _ := newProber(t, "fail-plain")
	s := testStream()
	s.URL = "http://provider.example/vod/1/index.m3u8"
	m, err := p.Probe(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	runs := fakeRuns(t, dir)
	if len(runs) != 2 || argAfter(runs[1], "-f") != "hls" || argAfter(runs[1], "-extension_picky") != "0" {
		t.Errorf("runs %q", runs)
	}
	if m.Container != "mkv" {
		t.Errorf("container %q", m.Container) // as the probe said
	}

	// Not a playlist: no second try.
	p, dir, _ = newProber(t, "fail-plain")
	if _, err := p.Probe(context.Background(), testStream()); err == nil || len(fakeRuns(t, dir)) != 1 {
		t.Errorf("non-playlist: %v, %d runs", err, len(fakeRuns(t, dir)))
	}
}

func TestProbeTimeout(t *testing.T) {
	p, _, _ := newProber(t, "hang")
	p.Timeout = 300 * time.Millisecond
	start := time.Now()
	_, err := p.Probe(context.Background(), testStream())
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
		t.Errorf("err %v after %v", err, time.Since(start))
	}
}

func TestProbeChecksURL(t *testing.T) {
	p, dir, _ := newProber(t, "ok")
	for _, u := range []string{"http://127.0.0.1/x.mkv", "file:///etc/passwd", "http://169.254.169.254/latest"} {
		s := testStream()
		s.URL = u
		if _, err := p.Probe(context.Background(), s); err == nil {
			t.Errorf("%s probed", u)
		}
	}
	if n := len(fakeRuns(t, dir)); n != 0 {
		t.Errorf("ffprobe ran %d times", n)
	}
}

func TestProbeMaxRuns(t *testing.T) {
	p, dir, _ := newProber(t, "ok")
	p.MaxRuns = 1
	hold, err := p.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := p.Probe(ctx, testStream()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("probe with no free slot: %v", err)
	}
	if runs := fakeRuns(t, dir); len(runs) != 0 {
		t.Fatalf("ffprobe ran %d times without a slot", len(runs))
	}
	hold()
	if _, err := p.Probe(context.Background(), testStream()); err != nil {
		t.Fatal(err)
	}
}

// A channel's or MPEG-TS's probe decodes its first packets, so ffprobe
// can report the closed captions in its video.
func TestProbeScansForCaptions(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(*source.Stream)
	}{
		{"live", func(s *source.Stream) { s.Live = true }},
		{"ts", func(s *source.Stream) { s.Container = "ts" }},
		{"mpegts", func(s *source.Stream) { s.Container = "mpegts" }},
	} {
		p, dir, _ := newProber(t, "ok")
		st := testStream()
		c.edit(&st)
		if _, err := p.Probe(context.Background(), st); err != nil {
			t.Fatal(err)
		}
		args := fakeRuns(t, dir)[0]
		packets := "%+#120"
		if c.name == "live" {
			packets = "%+#30" // what the short probe of a channel read
		}
		if !slices.Contains(args, "-analyze_frames") || argAfter(args, "-read_intervals") != packets ||
			slices.Index(args, "-read_intervals") > slices.Index(args, "-i") {
			t.Errorf("%s: %q", c.name, args)
		}
	}
}

// A channel's probe is half a second; one that leaves the picture's size
// or the default sound's format unknown runs again for two seconds.
func TestProbeLiveShortThenLonger(t *testing.T) {
	p, dir, logs := newProber(t, "ok")
	st := testStream()
	st.Live = true
	if _, err := p.Probe(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	runs := fakeRuns(t, dir)
	if len(runs) != 1 || argAfter(runs[0], "-analyzeduration") != "500000" {
		t.Fatalf("complete: %q", runs)
	}

	short := strings.Replace(movieProbe, `"height": 2160`, `"height": 0`, 1)
	if short == movieProbe {
		t.Fatal("the fixture's height moved")
	}
	env, dir := fakeEnv(t, "ffprobe", "ok", "FAKE_PROBE_JSON="+movieProbe, "FAKE_PROBE_SHORT_JSON="+short)
	p.Env = env
	m, err := p.Probe(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	runs = fakeRuns(t, dir)
	if len(runs) != 2 || argAfter(runs[1], "-analyzeduration") != "2000000" || m.Video == nil || m.Video.Height != 2160 {
		t.Fatalf("incomplete: %d runs %q, video %+v", len(runs), runs, m.Video)
	}
	if !strings.Contains(logs.String(), "longer=true") {
		t.Errorf("log:\n%s", logs.String())
	}

	// Not live: one run, whatever it found.
	st.Live = false
	env, dir = fakeEnv(t, "ffprobe", "ok", "FAKE_PROBE_JSON="+short)
	p.Env = env
	if _, err := p.Probe(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	if runs := fakeRuns(t, dir); len(runs) != 1 {
		t.Fatalf("not live: %q", runs)
	}
}

// An ffprobe before 8.0 refuses -analyze_frames: the probe runs again
// with -count_frames (which reports captions there), and later probes
// go straight to it.
func TestProbeScansForCaptionsOldFFprobe(t *testing.T) {
	p, dir, logs := newProber(t, "old")
	st := testStream()
	st.Live = true
	for range 2 {
		if _, err := p.Probe(context.Background(), st); err != nil {
			t.Fatal(err)
		}
	}
	runs := fakeRuns(t, dir)
	if len(runs) != 3 {
		t.Fatalf("%d runs: %q", len(runs), runs)
	}
	for i, args := range runs {
		want := "-count_frames"
		if i == 0 {
			want = "-analyze_frames"
		}
		if !slices.Contains(args, want) || argAfter(args, "-read_intervals") != "%+#30" {
			t.Errorf("run %d: %q", i, args)
		}
	}
	if strings.Contains(logs.String(), "probe failed") {
		t.Errorf("log:\n%s", logs.String())
	}
}

// An MKV whose Colour gives the matrix alone probes, on FFmpeg 8.0 and
// later, with no transfer: a video of ten bits or more then has its first
// picture's read, which says PQ. Anything else takes one run.
func TestProbeFrameTransfer(t *testing.T) {
	const partial = `{"streams": [{"index": 0, "codec_type": "video", "codec_name": "hevc",
	  "pix_fmt": "yuv420p10le", "width": 3840, "height": 2160, "color_space": "bt2020nc"}],
	  "format": {"format_name": "matroska,webm"}}`
	const pq = `{"frames": [{"color_transfer": "smpte2084", "side_data_list": [{}]}]}`
	for _, c := range []struct {
		name   string
		probe  string
		frames string
		live   bool
		hdr    string
		runs   int
	}{
		{"pq frame", partial, pq, false, HDR10, 2},
		{"hlg frame", partial, `{"frames": [{"color_transfer": "arib-std-b67"}]}`, false, HLG, 2},
		{"sdr frame", partial, `{"frames": [{"color_transfer": "bt709"}]}`, false, "", 2},
		{"no frame", partial, "", false, "", 2},
		{"live", partial, pq, true, "", 1},
		{"8-bit", strings.Replace(partial, "yuv420p10le", "yuv420p", 1), pq, false, "", 1},
		{"stream transfer", strings.Replace(partial, `"color_space"`, `"color_transfer": "bt709", "color_space"`, 1), pq, false, "", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			env, dir := fakeEnv(t, "ffprobe", "ok", "FAKE_PROBE_JSON="+c.probe, "FAKE_PROBE_FRAMES_JSON="+c.frames)
			p := &Prober{FFprobe: exe, Env: env, Policy: testPolicy, Timeout: 5 * time.Second}
			st := testStream()
			st.Live = c.live
			m, err := p.Probe(context.Background(), st, secretUser, secretPass)
			if err != nil {
				t.Fatal(err)
			}
			if m.Video.HDR != c.hdr {
				t.Errorf("HDR %q, want %q", m.Video.HDR, c.hdr)
			}
			runs := fakeRuns(t, dir)
			if len(runs) != c.runs {
				t.Fatalf("%d runs: %q", len(runs), runs)
			}
			if c.runs == 2 {
				args := runs[1]
				if argAfter(args, "-select_streams") != "0" || argAfter(args, "-read_intervals") != "%+#1" ||
					argAfter(args, "-i") != st.URL || argAfter(args, "-user_agent") != "Reeltinee/1" {
					t.Errorf("frame run args %q", args)
				}
			}
		})
	}
}
