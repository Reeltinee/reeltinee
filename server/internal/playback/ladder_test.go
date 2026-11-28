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

// lowData is chrome in low data mode (the API's lowDataProfile).
func lowData() DeviceProfile {
	p := chrome
	p.MaxHeight, p.MaxBitrate = 720, 4_000_000
	return p
}

func liveDecide(t *testing.T, m MediaInfo, p DeviceProfile) Decision {
	t.Helper()
	d, err := Decide(m, false, p, DecideOptions{Live: true})
	if err != nil {
		t.Fatal(err)
	}
	return LiveRung(m, d)
}

func TestLiveRung(t *testing.T) {
	m := liveMedia() // 1920x1080
	for _, c := range []struct {
		height, wantHeight int
		rate, wantRate     int64
	}{
		{0, 0, 0, 0},
		{1080, 0, 0, 0}, // the picture fits: no limit
		{2160, 0, 0, 0}, // the same
		{900, 720, 4_500_000, 4_000_000},
		{720, 720, 4_000_000, 4_000_000},
		{600, 540, 0, 0},
		{200, 200, 300_000, 300_000}, // below the last steps
		{0, 0, 100_000_000, 40_000_000},
	} {
		d := Decision{Method: Transcode, Video: VideoPlan{Action: Encode, Codec: "h264", MaxHeight: c.height, MaxBitrate: c.rate}}
		got := LiveRung(m, d)
		if got.Video.MaxHeight != c.wantHeight || got.Video.MaxBitrate != c.wantRate {
			t.Errorf("%dp at %d: %dp at %d, want %dp at %d", c.height, c.rate,
				got.Video.MaxHeight, got.Video.MaxBitrate, c.wantHeight, c.wantRate)
		}
	}
	// A copy, and a picture of unknown size, keep their limits.
	cp := Decision{Method: Remux, Video: VideoPlan{Action: Copy, Codec: "h264"}}
	if got := LiveRung(m, cp); got.Video != cp.Video {
		t.Errorf("copy: %+v", got.Video)
	}
	unsized := liveMedia()
	unsized.Video.Width, unsized.Video.Height = 0, 0
	d := Decision{Method: Transcode, Video: VideoPlan{Action: Encode, Codec: "h264", MaxHeight: 1080}}
	if got := LiveRung(unsized, d); got.Video.MaxHeight != 1080 {
		t.Errorf("unsized: %dp", got.Video.MaxHeight)
	}

	// Viewers whose limits differ a little decide the same rung.
	a, b := lowData(), lowData()
	b.MaxHeight, b.MaxBitrate = 800, 4_500_000
	if da, db := liveDecide(t, m, a), liveDecide(t, m, b); !SameOutput(da, db) {
		t.Errorf("not one rung: %+v and %+v", da.Video, db.Video)
	}
	c := chrome
	c.MaxHeight = 2160
	if dc, dd := liveDecide(t, m, c), liveDecide(t, m, chrome); !SameOutput(dc, dd) {
		t.Errorf("a 2160p limit on a 1080p channel: %+v and %+v", dc.Video, dd.Video)
	}
}

func TestShares(t *testing.T) {
	live := DecideOptions{Live: true}
	m := liveMedia()
	full := liveDecide(t, m, chrome)     // 1080p, AAC 5.1
	small := liveDecide(t, m, lowData()) // 720p at 4 Mbit/s
	for _, c := range []struct {
		name   string
		d      Decision
		p      DeviceProfile
		o      DecideOptions
		shares bool
		below  bool
	}{
		{"its own", full, chrome, live, true, false},
		{"Safari on Chrome's", full, safari, live, true, false},
		{"low data on 1080p", full, lowData(), live, false, false},
		{"1080p on low data's", small, chrome, live, false, true},
		{"low data on its own", small, lowData(), live, true, false},
		{"a lower cap on 4 Mbit/s", small, func() DeviceProfile { p := lowData(); p.MaxBitrate = 3_000_000; return p }(), live, false, false},
		{"another audio track", func() Decision { d := full; d.Audio.Index = 5; return d }(), chrome, live, false, false},
		{"a burned-in subtitle", func() Decision { d := full; d.Video.Burn, d.Video.BurnIndex = true, 3; return d }(), chrome, live, false, false},
	} {
		mine, err := Decide(m, false, c.p, c.o)
		if err != nil {
			t.Fatal(err)
		}
		mine = LiveRung(m, mine)
		if got := Shares(m, c.d, mine, c.p, c.o); got != c.shares {
			t.Errorf("%s: Shares %v", c.name, got)
		}
		if got := SharesBelow(m, c.d, mine, c.p, c.o); got != c.below {
			t.Errorf("%s: SharesBelow %v", c.name, got)
		}
	}
	// A capped viewer doesn't watch an uncapped encode of the same size:
	// its bitrate is unknown.
	capped := chrome
	capped.MaxBitrate = 8_000_000
	mine := liveDecide(t, m, capped)
	if Shares(m, full, mine, capped, live) {
		t.Error("a capped viewer shares an uncapped encode")
	}
	// Nor, the other way round, an uncapped viewer a capped encode: its
	// cap is its rung's, and theirs is another.
	if Shares(m, mine, full, chrome, live) {
		t.Error("an uncapped viewer shares a capped encode")
	}
	// A viewer who would copy the video watches an uncapped encode of it.
	cp := testMedia()
	audioOnly := liveDecide(t, cp, chrome) // copy
	conv := Decision{Method: Transcode, Video: VideoPlan{Action: Encode, Codec: "h264"}, Audio: audioOnly.Audio}
	if !Shares(cp, conv, audioOnly, chrome, live) {
		t.Error("a copying viewer can't share an uncapped encode of the same size")
	}
	conv.Video.MaxBitrate = 2_000_000
	if Shares(cp, conv, audioOnly, chrome, live) {
		t.Error("a copying viewer shares a capped encode")
	}
}

// startChannel starts a live session for key, as the first viewer's.
func startChannel(t *testing.T, tm testManager, m MediaInfo, p DeviceProfile, lo LiveOptions) *Session {
	t.Helper()
	req := liveRequest(t, "ann", m, p)
	req.Decision = LiveRung(m, req.Decision)
	s, err := tm.StartLive(context.Background(), req, lo)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func decideFor(p DeviceProfile) func(MediaInfo) (Decision, error) {
	return func(m MediaInfo) (Decision, error) { return Decide(m, false, p, DecideOptions{Live: true}) }
}

// A rung's encoder reads its channel's ingest: the channel is read once,
// the rung holds the channel while it has viewers, and it ends with its
// last.
func TestRungSharesIngest(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "forever", func(c *Config) { c.LiveWindow = 20 * time.Second })
	var stopped atomic.Int32
	lo := LiveOptions{Key: "src\x00\x00ch1", Group: "src", MaxInGroup: 1, OnStop: func() { stopped.Add(1) }}
	ch := startChannel(t, tm, testMedia(), chrome, lo) // a copy
	if ch.Decision().Method != Remux {
		t.Fatalf("channel: %s", ch.Decision().Method)
	}

	if _, ok, err := tm.AddRung(context.Background(), "src\x00\x00ch2", "bob", decideFor(lowData()), false); ok || err != nil {
		t.Errorf("a rung of a channel that isn't running: %v %v", ok, err)
	}
	rung, ok, err := tm.AddRung(context.Background(), lo.Key, "bob", decideFor(lowData()), false)
	if !ok || err != nil {
		t.Fatalf("rung: %v %v", ok, err)
	}
	if d := rung.Decision(); d.Video.Action != Encode || d.Video.MaxHeight != 720 || d.Video.MaxBitrate != 4_000_000 {
		t.Errorf("rung decision %+v", d.Video)
	}
	if n := len(ingestRuns(t, tm.fake)); n != 1 {
		t.Errorf("%d ingests, want the channel's alone", n)
	}
	runs := fakeRuns(t, tm.fake)
	if len(runs) != 2 {
		t.Fatalf("%d encoder runs", len(runs))
	}
	enc := runs[1]
	if argAfter(enc, "-analyzeduration") != joinedProbe || !slices.Contains(enc, LiveVideoInput) || !slices.Contains(enc, LiveAudioInput) {
		t.Errorf("rung encoder: %q", enc)
	}
	if argAfter(enc, "-start_number") != "" {
		t.Errorf("rung's first run continues a numbering: %q", enc)
	}
	// Its encoder gets the channel's feed, on both pipes.
	deadline := time.Now().Add(3 * time.Second)
	for len(fakeLines(t, tm.fake, "pipes")) < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if p := fakeLines(t, tm.fake, "pipes"); !slices.Contains(p, "video") || !slices.Contains(p, "audio") {
		t.Errorf("pipes fed: %q", p)
	}
	if _, err := os.Stat(filepath.Join(rung.dir, MasterPlaylist)); err != nil {
		t.Errorf("rung master: %v", err)
	}
	// It takes none of the source's connections.
	if n := tm.GroupSessions("src"); n != 1 {
		t.Errorf("group counts %d", n)
	}

	// A low data viewer joins the rung, a full one the channel.
	accept := func(p DeviceProfile) func(MediaInfo, Decision) bool {
		return func(m MediaInfo, d Decision) bool {
			mine, err := Decide(m, false, p, DecideOptions{Live: true})
			return err == nil && Shares(m, d, LiveRung(m, mine), p, DecideOptions{Live: true})
		}
	}
	if j, ok := tm.JoinLive(lo.Key, accept(lowData())); !ok || j != rung {
		t.Fatalf("low data join: %v", ok)
	}
	if j, ok := tm.JoinLive(lo.Key, accept(safari)); !ok || j != ch {
		t.Fatalf("full join: %v", ok)
	}
	if in := ch.Info(); in.Viewers != 2 || in.Channel != "" {
		t.Errorf("channel info %+v", in)
	}
	if in := rung.Info(); in.Viewers != 2 || in.Channel != ch.ID() || !in.Live {
		t.Errorf("rung info %+v", in)
	}

	// The channel's own viewers leaving keeps it for the rung's.
	ch.Release()
	ch.Release()
	if _, ok := tm.Get(ch.ID()); !ok || stopped.Load() != 0 {
		t.Fatal("the channel stopped with its rung watched")
	}
	rung.Release()
	if _, ok := tm.Get(rung.ID()); !ok {
		t.Fatal("the rung stopped with a viewer left")
	}
	rung.Release()
	if _, ok := tm.Get(rung.ID()); ok {
		t.Fatal("the rung runs with no viewers")
	}
	if _, ok := tm.Get(ch.ID()); ok {
		t.Fatal("the channel runs with no viewers")
	}
	if stopped.Load() != 1 {
		t.Errorf("OnStop ran %d times", stopped.Load())
	}
	for _, d := range []string{rung.dir, ch.dir} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("directory left: %v", err)
		}
	}
	waitDead(t, tm.fake, "pids")
}

// A channel stopped stops its rungs, and a rung stopped leaves the
// channel to its own viewers.
func TestRungStopsWithChannel(t *testing.T) {
	checkGoroutines(t)
	tm := newManager(t, "forever", nil)
	lo := LiveOptions{Key: "k"}
	ch := startChannel(t, tm, testMedia(), chrome, lo)
	rung, _, err := tm.AddRung(context.Background(), "k", "bob", decideFor(lowData()), false)
	if err != nil {
		t.Fatal(err)
	}
	// A rung reads only what the channel's ingest copies: another audio
	// track needs a channel session of its own.
	other := func(m MediaInfo) (Decision, error) {
		d, err := Decide(m, false, lowData(), DecideOptions{Live: true})
		d.Audio.Index = 7
		return d, err
	}
	if _, ok, err := tm.AddRung(context.Background(), "k", "bob", other, false); ok || err != nil {
		t.Errorf("a rung for a track the ingest doesn't carry: %v %v", ok, err)
	}
	rung.Stop()
	if _, ok := tm.Get(ch.ID()); !ok {
		t.Fatal("the channel stopped with its rung")
	}
	if len(ch.rungList()) != 0 {
		t.Error("the channel still lists its rung")
	}
	rung2, _, err := tm.AddRung(context.Background(), "k", "bob", decideFor(lowData()), false)
	if err != nil {
		t.Fatal(err)
	}
	ch.Stop()
	if _, ok := tm.Get(rung2.ID()); ok {
		t.Fatal("the rung outlived its channel")
	}
	if _, ok, _ := tm.AddRung(context.Background(), "k", "bob", decideFor(lowData()), false); ok {
		t.Error("a rung of a stopped channel")
	}
	waitDead(t, tm.fake, "pids")
}

// A channel restarted (its source's timestamps jumped) restarts its rungs
// on the new ingest, each continuing its own numbering.
func TestRungRestartsWithChannel(t *testing.T) {
	checkGoroutines(t)
	// The jump comes after the rung has started.
	tm := newManager(t, "forever", nil, "FAKE_PTS_JUMP=40")
	ch := startChannel(t, tm, testMedia(), chrome, LiveOptions{Key: "k"})
	defer ch.Stop()
	rung, _, err := tm.AddRung(context.Background(), "k", "bob", decideFor(lowData()), false)
	if err != nil {
		t.Fatal(err)
	}
	first := rung.current()
	deadline := time.Now().Add(5 * time.Second)
	for len(ingestRuns(t, tm.fake)) < 2 || len(fakeRuns(t, tm.fake)) < 4 {
		if time.Now().After(deadline) {
			t.Fatalf("no restart: %d ingests, %d encoders; logs:\n%s", len(ingestRuns(t, tm.fake)), len(fakeRuns(t, tm.fake)), tm.logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n := len(ingestRuns(t, tm.fake)); n != 2 {
		t.Errorf("%d ingests", n)
	}
	var again []string
	for _, r := range fakeRuns(t, tm.fake)[2:] {
		if argAfter(r, "-analyzeduration") == joinedProbe {
			again = r
		}
	}
	if n, _ := strconv.Atoi(argAfter(again, "-start_number")); n <= 0 || !strings.Contains(argAfter(again, "-hls_flags"), "discont_start") {
		t.Errorf("rung restart: %q", again)
	}
	if err := rung.waitReady(context.Background(), rung.current(), 5*time.Second); err != nil || rung.current() == first {
		t.Fatalf("rung's new run: %v", err)
	}
	if r := rung.current(); r.on != ch.current() {
		t.Error("the rung reads the old ingest")
	}
	if _, ok := tm.Get(rung.ID()); !ok {
		t.Fatal("the rung ended")
	}
	assertNoSecrets(t, "logs", tm.logs.String())
}

// A rung that converts the video takes a conversion slot; one that copies
// doesn't.
func TestRungCapacity(t *testing.T) {
	tm := newManager(t, "forever", func(c *Config) { c.MaxTranscodes = 1 })
	ch := startChannel(t, tm, liveMedia(), chrome, LiveOptions{Key: "k"}) // a transcode
	defer ch.Stop()
	if _, ok, err := tm.AddRung(context.Background(), "k", "bob", decideFor(lowData()), false); !ok || !errors.Is(err, ErrCapacity) {
		t.Errorf("a second conversion: %v %v", ok, err)
	}
	// Raw-only, it takes none until its HLS is asked for.
	raw, ok, err := tm.AddRung(context.Background(), "k", "bob", decideFor(lowData()), true)
	if !ok || err != nil {
		t.Fatalf("raw-only rung: %v %v", ok, err)
	}
	if raw.current() != nil || len(fakeRuns(t, tm.fake)) != 1 {
		t.Errorf("a raw-only rung runs an encoder")
	}
	if !raw.needsEncoder() || raw.Info().RawOnly != true {
		t.Error("raw-only rung info")
	}
	if err := raw.EnableHLS(context.Background()); !errors.Is(err, ErrCapacity) {
		t.Errorf("its HLS at capacity: %v", err)
	}
	tm.SetMaxTranscodes(2)
	if err := raw.EnableHLS(context.Background()); err != nil {
		t.Fatalf("its HLS: %v", err)
	}
	if n := len(ingestRuns(t, tm.fake)); n != 1 {
		t.Errorf("its encoder restarted the channel: %d ingests", n)
	}
	if r := raw.current(); r == nil || r.on != ch.current() {
		t.Error("its encoder doesn't read the channel's ingest")
	}
	// Its raw ingest is the channel's.
	if raw.rawHost() != ch {
		t.Error("raw host")
	}
}

// A rung's encoder a whole queue behind is cut off; the others are fed.
func TestFeedRungsCutsBehind(t *testing.T) {
	tm := newManager(t, "forever", nil)
	s := &Session{m: tm.Manager, id: "s"}
	g := &liveIngest{s: s, r: &run{n: 1}}
	mk := func(queue int) *rungFeed {
		k := &pipeSink{ch: make(chan []byte, queue), done: make(chan struct{})}
		return &rungFeed{sinks: []*pipeSink{k}, cut: make(chan struct{})}
	}
	slow, fast := mk(1), mk(4)
	g.outs = []*rungFeed{slow, fast}
	g.feedRungs([]byte("a"), nil)
	g.feedRungs([]byte("b"), nil)
	if !slow.behind.Load() || fast.behind.Load() {
		t.Errorf("behind: slow %v, fast %v", slow.behind.Load(), fast.behind.Load())
	}
	select {
	case <-slow.cut:
	default:
		t.Error("the slow feed wasn't cut")
	}
	if len(g.outs) != 1 || g.outs[0] != fast || len(fast.sinks[0].ch) != 2 {
		t.Errorf("outs %d, fast queue %d", len(g.outs), len(fast.sinks[0].ch))
	}
	g.endRungs()
	select {
	case <-fast.cut:
	default:
		t.Error("the end didn't close the fast feed")
	}
}
