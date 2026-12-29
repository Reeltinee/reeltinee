//go:build unix

package playback

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// stallingChannel is a channel whose upstream drops part way, as
// Dispatcharr's can when it changes providers: clip a
// airs until at, then nothing comes for gap with the connection held
// open, then clip b, whose timestamps start over (Dispatcharr's new FFmpeg
// for the same request). b airs from at, as if the source had gone on
// during the gap: a connection open across it gets b from its start in one
// burst, as Dispatcharr's catch-up does, and a new one joins b where it is.
type stallingChannel struct {
	a, b       []byte
	aDur, bDur time.Duration
	at, gap    time.Duration
	start      time.Time
}

func (c *stallingChannel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "video/mp2t")
	fl, _ := w.(http.Flusher)
	rateA := float64(len(c.a)) / c.aDur.Seconds()
	rateB := float64(len(c.b)) / c.bDur.Seconds()
	align := func(n int, max int) int { return min(n-n%tsPacket, max) }
	posA := func() int { return align(int(time.Since(c.start).Seconds()*rateA), len(c.a)) }
	posB := func() int { return align(int((time.Since(c.start)-c.at).Seconds()*rateB), len(c.b)) }
	write := func(b []byte) bool {
		if len(b) == 0 {
			return true
		}
		if _, err := w.Write(b); err != nil {
			return false
		}
		if fl != nil {
			fl.Flush()
		}
		return true
	}
	wait := func(d time.Duration) bool {
		select {
		case <-r.Context().Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	at := 0
	inA := time.Since(c.start) < c.at
	if inA {
		at = posA()
		for time.Since(c.start) < c.at {
			end := align(posA()+int(rateA/2), len(c.a))
			if end > at && !write(c.a[at:end]) {
				return
			}
			at = max(at, end)
			if !wait(50 * time.Millisecond) {
				return
			}
		}
	}
	// The gap: the connection stays open, nothing comes.
	if !wait(time.Until(c.start.Add(c.at + c.gap))) {
		return
	}
	at = 0
	if !inA {
		at = posB() // a new connection joins b where it is
	}
	for {
		end := align(posB()+int(rateB/2), len(c.b))
		if end > at && !write(c.b[at:end]) {
			return
		}
		at = max(at, end)
		if !wait(50 * time.Millisecond) {
			return
		}
	}
}

var mediaSequence = regexp.MustCompile(`#EXT-X-MEDIA-SEQUENCE:(\d+)`)

// rawPoll is one read of the raw playlist, as a player refreshing it.
type rawPoll struct {
	at       time.Duration // since the channel began
	code     int
	sequence int // EXT-X-MEDIA-SEQUENCE
	last     int // the last segment's number, -1 if none
	discont  bool
}

// runRealStall plays a stallingChannel to the raw ingest alone (the Apple
// TV app's path) and reads the raw playlist every half second as a player
// would. The playlist's media sequence must never go back, the break must
// be marked, and segments must come again soon after the source does.
func runRealStall(t *testing.T, at, gap time.Duration, wantReason string) {
	ffmpeg, ffprobe := realTools(t)
	dir := t.TempDir()
	clipA, clipB := 20*time.Second, 40*time.Second
	// a's timestamps are 43 minutes in, b's start over at 0, as on the night.
	a, err := os.ReadFile(makeChannel(t, ffmpeg, dir, h264Progressive, clipA, 2600*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(makeChannel(t, ffmpeg, dir, h264Progressive, clipB, 0))
	if err != nil {
		t.Fatal(err)
	}
	ch := &stallingChannel{a: a, b: b, aDur: clipA, bDur: clipB, at: at, gap: gap, start: time.Now()}
	srv := httptest.NewServer(ch)
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	policy := source.URLPolicy{AllowHosts: []string{u.Hostname()}}
	stream := source.Stream{URL: srv.URL + "/live.ts", Container: "mpegts", Live: true}
	m, err := (&Prober{FFprobe: ffprobe, Policy: policy}).Probe(context.Background(), stream)
	if err != nil {
		t.Fatal(err)
	}
	d, err := Decide(m, false, chrome, DecideOptions{Live: true})
	if err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	mgr, err := NewManager(Config{FFmpeg: ffmpeg, WorkDir: t.TempDir(), Policy: policy,
		Encoder:         Encoder{Accel: Accel(cmp.Or(os.Getenv("REELTINEE_TEST_ACCEL"), string(Software)))},
		SegmentDuration: 2 * time.Second, StartTimeout: 40 * time.Second,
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
		LiveOptions{Key: "ch", RawOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	var polls []rawPoll
	end := ch.start.Add(at + gap + 15*time.Second)
	for time.Now().Before(end) {
		w := httptest.NewRecorder()
		mgr.ServeRaw(w, httptest.NewRequest(http.MethodGet, "/x", nil), s.ID(), RawPlaylist, nil)
		p := rawPoll{at: time.Since(ch.start).Round(100 * time.Millisecond), code: w.Code, last: -1}
		if w.Code == http.StatusOK {
			body := w.Body.String()
			if sub := mediaSequence.FindStringSubmatch(body); sub != nil {
				p.sequence, _ = strconv.Atoi(sub[1])
			}
			p.discont = strings.Contains(body, "#EXT-X-DISCONTINUITY")
			var names []string
			for _, l := range strings.Split(body, "\n") {
				if strings.HasSuffix(l, ".ts") {
					names = append(names, l)
				}
			}
			if len(names) > 0 {
				if sub := rawSegmentName.FindStringSubmatch(filepath.Base(names[len(names)-1])); sub != nil {
					p.last, _ = strconv.Atoi(sub[3])
				}
			}
		}
		polls = append(polls, p)
		time.Sleep(500 * time.Millisecond)
	}
	if _, ok := mgr.Get(s.ID()); !ok {
		t.Fatalf("the session ended:\n%s", s.Diagnostics())
	}

	// Never backwards, and the break marked.
	seq, last, discont := -1, -1, false
	var resumed time.Duration
	for _, p := range polls {
		if p.code != http.StatusOK {
			continue
		}
		if p.sequence < seq || (p.last >= 0 && p.last < last) {
			t.Errorf("at %s the playlist went back: sequence %d after %d, last segment %d after %d", p.at, p.sequence, seq, p.last, last)
		}
		if p.discont {
			discont = true
		}
		if resumed == 0 && p.at > at+gap && p.last > last && last >= 0 {
			resumed = p.at
		}
		seq, last = max(seq, p.sequence), max(last, p.last)
	}
	var trace strings.Builder
	for _, p := range polls {
		trace.WriteString(p.at.String() + " " + strconv.Itoa(p.code) + " seq " + strconv.Itoa(p.sequence) +
			" last " + strconv.Itoa(p.last) + " discont " + strconv.FormatBool(p.discont) + "\n")
	}
	t.Logf("polls:\n%s", trace.String())
	if !discont {
		t.Error("no #EXT-X-DISCONTINUITY after the break")
	}
	if resumed == 0 || resumed > at+gap+8*time.Second {
		t.Errorf("segments came again at %s, want within 8 s of the source's return at %s", resumed, at+gap)
	} else {
		t.Logf("source back at %s, raw playlist growing again at %s", at+gap, resumed)
	}
	if n := strings.Count(logs.String(), "live pipeline restarted"); n != 1 || !strings.Contains(logs.String(), wantReason) {
		t.Errorf("%d restarts, want one for %q", n, wantReason)
	}
	// What is written after the break plays: video and audio, as before.
	p, _ := readPlaylist(filepath.Join(s.dir, rawPlaylistFile(s.current().n, 1)))
	if len(p.Segments) == 0 {
		t.Fatal("no segments after the break")
	}
	out, err := exec.Command(ffprobe, "-v", "error", "-show_entries", "stream=codec_type,codec_name", "-of", "csv=p=0",
		filepath.Join(s.dir, p.Segments[len(p.Segments)-1].Name)).Output()
	// ffprobe lists the streams under their program as well: once each.
	if got := slices.Compact(slices.Sorted(slices.Values(strings.Fields(string(out))))); err != nil ||
		strings.Join(got, " ") != "aac,audio h264,video" {
		t.Errorf("streams after the break: %q %v", got, err)
	}
}

// The upstream stalls for 6 s, then comes back on a timeline that started
// over, in a burst (Dispatcharr's reconnect): the jump restarts the
// pipeline and the raw playlist numbers on across it.
func TestRealLiveUpstreamReconnect(t *testing.T) {
	runRealStall(t, 8*time.Second, 6*time.Second, "source timestamps jumped")
}

// The upstream stalls for 25 s with its connection open: the server
// reconnects after Config.LiveSilence, and the new connection plays once
// the source is back.
func TestRealLiveUpstreamStall(t *testing.T) {
	runRealStall(t, 8*time.Second, 25*time.Second, "source went silent")
}
