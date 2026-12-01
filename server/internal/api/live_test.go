//go:build unix

package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/playback/playbacktest"
	"github.com/reeltinee/reeltinee/internal/source"
)

// "faketuner" plays like "fakeplay" but, like an HDHomeRun with one tuner,
// streams one channel at a time.
func init() {
	source.Register("faketuner", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "faketuner", source.Shared)
		if err != nil {
			return nil, err
		}
		return &fakeTuner{s.(*fake)}, nil
	})
}

type fakeTuner struct{ *fake }

func (*fakeTuner) MaxStreams() int { return 1 }

// runs counts the fake FFmpeg or ffprobe runs in dir.
func runs(t *testing.T, dir string) int {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, "args")); err != nil {
		return 0
	}
	return len(fakeArgs(t, dir))
}

func (f *fixture) session(ticketID string) *playback.Session {
	f.t.Helper()
	tk := f.svc.plays.get(ticketID)
	if tk == nil || tk.session == nil {
		f.t.Fatalf("ticket %s has no session", ticketID)
	}
	return tk.session
}

func TestLivePlayback(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	_, carol := f.user("carol", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "tv"), Item: "live-1"}

	w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref.String(), "profile": remuxProfile})
	expect(t, w, http.StatusCreated, "")
	noUpstreamSecrets(t, "ticket", w.Body.String(), f.up)
	if !strings.Contains(w.Body.String(), `"live":true`) {
		t.Errorf("ticket JSON: %s", w.Body.String())
	}
	a := decode[Ticket](t, w)
	if !a.Live || a.Method != "remux" || a.DurationMs != 0 || a.StartOffsetMs != 0 ||
		!slices.Contains(a.Reasons, "live channels play as HLS") || len(a.Tracks.Subtitles) != 0 ||
		!strings.HasPrefix(a.URL, "/api/v1/playback/"+a.ID+"/master.m3u8?exp=") {
		t.Fatalf("ticket %+v", a)
	}
	if a.LiveWindowSeconds != 180 {
		t.Errorf("live window %d s, want the default 180", a.LiveWindowSeconds)
	}
	// The ingest alone reads the relay; the encoder reads the ingest.
	ingest := fakeArgsIn(t, f.ffmpegDir, "ingest_args")[0]
	if in := playbacktest.ArgAfter(ingest, "-i"); !strings.HasPrefix(in, f.relay.base+"/relay/") ||
		playbacktest.ArgAfter(ingest, "-protocol_whitelist") == "" {
		t.Errorf("ingest args: %q", ingest)
	}
	args := fakeArgs(t, f.ffmpegDir)[0]
	if in := playbacktest.ArgAfter(args, "-i"); in != "pipe:0" {
		t.Errorf("ffmpeg input %q", in)
	}
	if slices.Contains(args, "-ss") || slices.Contains(args, "-hls_playlist_type") ||
		!strings.Contains(playbacktest.ArgAfter(args, "-hls_flags"), "delete_segments") ||
		playbacktest.ArgAfter(args, "-protocol_whitelist") != "pipe" {
		t.Errorf("live ffmpeg args: %q", args)
	}

	// Bob joins Ann's session with a ticket of his own: one probe, one FFmpeg.
	b := f.play(bob, ref, remuxProfile)
	if b.ID == a.ID || !b.Live {
		t.Fatalf("bob's ticket %+v", b)
	}
	sess := f.session(a.ID)
	if f.session(b.ID) != sess || sess.Info().Viewers != 2 {
		t.Fatal("bob didn't join ann's session")
	}
	if n, p := runs(t, f.ffmpegDir), runs(t, f.probeDir); n != 1 || p != 1 {
		t.Errorf("%d ffmpeg runs, %d probes", n, p)
	}

	// Bob's signed URLs serve the shared playlist; Ann can't use his ticket.
	dir := "/api/v1/playback/" + b.ID + "/"
	w = f.get(b.URL, "", nil)
	expect(t, w, http.StatusOK, "")
	video := ""
	for _, l := range strings.Split(w.Body.String(), "\n") {
		if strings.HasPrefix(l, "video.m3u8?exp=") {
			video = l
		}
	}
	if video == "" {
		t.Fatalf("master:\n%s", w.Body.String())
	}
	expect(t, f.get(dir+video, "", nil), http.StatusOK, "")
	expect(t, f.get(dir+"master.m3u8", ann, nil), http.StatusNotFound, "not_found")
	expect(t, f.get(dir+"master.m3u8", bob, nil), http.StatusOK, "")

	// No server seek; progress is taken but never written.
	expect(t, f.do("POST", "/api/v1/playback/"+a.ID+"/seek", ann, map[string]any{"position_ms": 60000}),
		http.StatusConflict, "not_seekable")
	expect(t, f.do("POST", "/api/v1/playback/"+a.ID+"/progress", ann, map[string]any{"position_ms": 30000}),
		http.StatusNoContent, "")
	ctx := context.Background()
	f.svc.sweep(ctx, time.Now())
	if p, _ := f.svc.watch.Get(ctx, annID, ref); p != (source.Position{}) {
		t.Errorf("live position written: %+v", p)
	}
	var views int
	f.st.R.QueryRow(`SELECT count FROM live_views WHERE user_id = ?`, annID).Scan(&views)
	if views != 1 {
		t.Errorf("ann's live views %d", views)
	}

	// A device that can't play the copy gets a rung of its own, reading
	// the channel's ingest: the channel is still read once.
	c := f.play(carol, ref, transcodeProfile)
	if c.Method != "transcode" || f.session(c.ID) == sess || f.session(c.ID).Info().Channel != sess.ID() {
		t.Fatalf("carol %+v", c)
	}
	if n := runs(t, f.ffmpegDir); n != 2 {
		t.Errorf("%d ffmpeg runs", n)
	}
	if n := len(fakeArgsIn(t, f.ffmpegDir, "ingest_args")); n != 1 {
		t.Errorf("%d ingests", n)
	}

	// The admin page shows each viewer.
	as := decode[AdminSessions](t, f.do("GET", "/api/v1/admin/sessions", admin, nil))
	if len(as.Sessions) != 3 || !as.Sessions[0].Live {
		t.Errorf("admin sessions %+v", as)
	}

	// The first viewer leaving keeps the session; the last ends it.
	expect(t, f.do("DELETE", "/api/v1/playback/"+a.ID, ann, nil), http.StatusNoContent, "")
	if _, ok := f.mgr.Get(sess.ID()); !ok {
		t.Fatal("the session ended with a viewer left")
	}
	expect(t, f.get(b.URL, "", nil), http.StatusOK, "")
	expect(t, f.do("DELETE", "/api/v1/playback/"+b.ID, bob, nil), http.StatusNoContent, "")
	// Carol's rung holds the channel until she leaves too.
	if _, ok := f.mgr.Get(sess.ID()); !ok {
		t.Fatal("the channel ended under carol's rung")
	}
	expect(t, f.get(b.URL, "", nil), http.StatusNotFound, "not_found")
	expect(t, f.do("DELETE", "/api/v1/playback/"+c.ID, carol, nil), http.StatusNoContent, "")
	if _, ok := f.mgr.Get(sess.ID()); ok {
		t.Fatal("the session outlived its viewers")
	}
	if n := len(f.relay.entries); n != 0 {
		t.Errorf("%d relay tokens left", n)
	}
}

func TestLiveIdleViewer(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "tv"), Item: "live-1"}
	a := f.play(ann, ref, remuxProfile)
	b := f.play(bob, ref, remuxProfile)
	sess := f.session(a.ID)

	// Ann's player went away without stopping; Bob is still watching.
	ta := f.svc.plays.get(a.ID)
	ta.mu.Lock()
	ta.lastActive = time.Now().Add(-f.mgr.IdleTimeout() - time.Second)
	ta.mu.Unlock()
	f.svc.sweep(context.Background(), time.Now())
	if f.svc.plays.get(a.ID) != nil {
		t.Error("ann's idle ticket kept")
	}
	if f.svc.plays.get(b.ID) == nil || sess.Info().Viewers != 1 {
		t.Fatal("bob's ticket ended with ann's")
	}
	if _, ok := f.mgr.Get(sess.ID()); !ok {
		t.Fatal("the session ended with bob watching")
	}
	f.svc.sweep(context.Background(), time.Now().Add(f.mgr.IdleTimeout()+time.Second))
	if _, ok := f.mgr.Get(sess.ID()); ok || len(f.svc.plays.all()) != 0 {
		t.Error("the session outlived its last viewer")
	}
}

func TestLiveLimits(t *testing.T) {
	t.Run("per user", func(t *testing.T) {
		f := newFixture(t, 0)
		_, admin := f.user("root", true)
		_, ann := f.user("ann", false)
		src := f.playSource(admin, "fakeplay", "tv")
		f.svc.pb.MaxPerUser = 1
		one := f.play(ann, source.Ref{Source: src, Item: "live-1"}, remuxProfile)
		first := f.session(one.ID)
		two := f.play(ann, source.Ref{Source: src, Item: "live-2"}, remuxProfile)
		if f.svc.plays.get(one.ID) != nil {
			t.Error("ann's first channel kept past her limit")
		}
		if _, ok := f.mgr.Get(first.ID()); ok {
			t.Error("the first channel's session outlived its only viewer")
		}
		// Playing the same channel again joins it rather than restarting it.
		second := f.session(two.ID)
		before := runs(t, f.ffmpegDir)
		again := f.play(ann, source.Ref{Source: src, Item: "live-2"}, remuxProfile)
		if f.session(again.ID) != second || runs(t, f.ffmpegDir) != before || f.svc.plays.get(two.ID) != nil {
			t.Error("replaying a channel at the limit restarted it")
		}
		if _, ok := f.mgr.Get(second.ID()); !ok {
			t.Error("the replayed channel's session stopped")
		}
	})

	t.Run("transcodes", func(t *testing.T) {
		f := newFixture(t, 1)
		_, admin := f.user("root", true)
		_, ann := f.user("ann", false)
		_, bob := f.user("bob", false)
		src := f.playSource(admin, "fakeplay", "tv")
		a := f.play(ann, source.Ref{Source: src, Item: "live-1"}, transcodeProfile)
		if a.Method != "transcode" {
			t.Fatalf("ticket %+v", a)
		}
		// Joining takes no conversion of its own; a second channel does.
		b := f.play(bob, source.Ref{Source: src, Item: "live-1"}, transcodeProfile)
		if f.session(b.ID) != f.session(a.ID) {
			t.Error("bob didn't join")
		}
		w := f.do("POST", "/api/v1/playback", bob, map[string]any{"item": source.Ref{Source: src, Item: "live-2"}.String(),
			"profile": transcodeProfile})
		expect(t, w, http.StatusServiceUnavailable, "busy")
		if f.svc.plays.get(b.ID) == nil {
			t.Error("a refused play ended bob's other ticket")
		}
		if n := len(f.relay.entries); n != 1 {
			t.Errorf("%d relay tokens", n)
		}
	})

	t.Run("quiet ticket yields", func(t *testing.T) {
		f := newFixture(t, 1)
		_, admin := f.user("root", true)
		_, ann := f.user("ann", false)
		src := f.playSource(admin, "fakeplay", "tv")
		a := f.play(ann, source.Ref{Source: src, Item: "live-1"}, transcodeProfile)
		first := f.session(a.ID)
		// A player that left without ending its ticket: the channel keeps
		// the conversion slot, but gives way to ann's next play.
		tk := f.svc.plays.get(a.ID)
		tk.mu.Lock()
		tk.lastActive = time.Now().Add(-2 * liveYield)
		tk.mu.Unlock()
		b := f.play(ann, source.Ref{Source: src, Item: "live-2"}, transcodeProfile)
		if b.Method != "transcode" || f.svc.plays.get(a.ID) != nil {
			t.Errorf("ticket %+v, the quiet ticket still there: %v", b, f.svc.plays.get(a.ID) != nil)
		}
		if _, ok := f.mgr.Get(first.ID()); ok {
			t.Error("the quiet channel's session still runs")
		}
	})

	t.Run("tuners", func(t *testing.T) {
		f := newFixture(t, 0)
		_, admin := f.user("root", true)
		_, ann := f.user("ann", false)
		_, bob := f.user("bob", false)
		src := f.playSource(admin, "faketuner", "antenna")
		a := f.play(ann, source.Ref{Source: src, Item: "live-1"}, remuxProfile)
		f.play(bob, source.Ref{Source: src, Item: "live-1"}, remuxProfile)
		probes := runs(t, f.probeDir)
		w := f.do("POST", "/api/v1/playback", bob, map[string]any{"item": source.Ref{Source: src, Item: "live-2"}.String(),
			"profile": remuxProfile})
		expect(t, w, http.StatusServiceUnavailable, "busy")
		if !strings.Contains(w.Body.String(), "tuner") || runs(t, f.probeDir) != probes {
			t.Errorf("tuner refusal: %s (%d probes)", w.Body.String(), runs(t, f.probeDir))
		}
		// The tuner frees when its viewers leave.
		f.svc.endTicket(context.Background(), f.svc.plays.get(a.ID), "test")
		for _, tk := range f.svc.plays.all() {
			f.svc.endTicket(context.Background(), tk, "test")
		}
		f.play(bob, source.Ref{Source: src, Item: "live-2"}, remuxProfile)
	})
}

// A channel with closed captions, two audio tracks, a DVB subtitle, a
// text one and teletext, as an IPTV channel may carry.
const tracksProbe = `{"streams": [
  {"index": 0, "codec_type": "video", "codec_name": "h264", "profile": "High", "level": 40, "pix_fmt": "yuv420p",
   "width": 1920, "height": 1080, "field_order": "progressive", "avg_frame_rate": "25/1", "r_frame_rate": "25/1",
   "closed_captions": 1},
  {"index": 1, "codec_type": "audio", "codec_name": "aac", "profile": "LC", "channels": 2, "sample_rate": "48000",
   "tags": {"language": "eng"}},
  {"index": 2, "codec_type": "audio", "codec_name": "aac", "profile": "LC", "channels": 1, "sample_rate": "48000",
   "tags": {"language": "spa"}},
  {"index": 3, "codec_type": "subtitle", "codec_name": "dvb_subtitle", "tags": {"language": "deu"}},
  {"index": 4, "codec_type": "subtitle", "codec_name": "subrip", "tags": {"language": "eng"}},
  {"index": 5, "codec_type": "subtitle", "codec_name": "dvb_teletext", "tags": {"language": "deu"}}
], "format": {"format_name": "mpegts", "bit_rate": "4000000"}}`

// A channel's ticket lists its audio tracks, a DVB subtitle to burn in
// and its closed captions (but no text or teletext track). Captions join
// the running session; another audio track or a burned-in subtitle start
// sessions of their own, the ingest copying what they need.
func TestLiveTracks(t *testing.T) {
	f := newFixtureProbe(t, 0, tracksProbe)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	_, carol := f.user("carol", false)
	_, dave := f.user("dave", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "tv"), Item: "live-1"}
	play := func(tok string, extra map[string]any) Ticket {
		t.Helper()
		body := map[string]any{"item": ref.String(), "profile": remuxProfile}
		for k, v := range extra {
			body[k] = v
		}
		w := f.do("POST", "/api/v1/playback", tok, body)
		expect(t, w, http.StatusCreated, "")
		return decode[Ticket](t, w)
	}

	a := play(ann, nil)
	if a.Method != "remux" || len(a.Tracks.Audio) != 2 || !a.Tracks.Audio[0].Selected || a.Tracks.Audio[1].Selected ||
		a.Tracks.Audio[1].Language != "spa" || a.Tracks.Audio[1].Channels != 1 || a.Tracks.Audio[1].Codec != "aac" {
		t.Fatalf("ann's ticket %+v", a)
	}
	subs := a.Tracks.Subtitles
	if len(subs) != 2 || subs[0].Index != 3 || subs[0].Delivery != "burn-in" || subs[0].Selected ||
		subs[1].Index != 0 || subs[1].Delivery != "captions" || subs[1].Label != "Captions (CC1)" || subs[1].Selected || subs[1].URL != "" {
		t.Fatalf("ann's subtitles %+v", subs)
	}
	w := f.get(a.URL, "", nil)
	expect(t, w, http.StatusOK, "")
	if !strings.Contains(w.Body.String(), `TYPE=CLOSED-CAPTIONS,GROUP-ID="cc",NAME="Captions (CC1)"`) ||
		!strings.Contains(w.Body.String(), `CLOSED-CAPTIONS="cc"`) {
		t.Errorf("master:\n%s", w.Body.String())
	}
	sess := f.session(a.ID)

	// Captions: the same session, the track selected on Bob's ticket only.
	b := play(bob, map[string]any{"subtitle": 0})
	if f.session(b.ID) != sess || runs(t, f.ffmpegDir) != 1 {
		t.Fatal("captions didn't join the session")
	}
	if s := b.Tracks.Subtitles; len(s) != 2 || !s[1].Selected || s[0].Selected {
		t.Errorf("bob's subtitles %+v", s)
	}
	if a2 := decode[Ticket](t, f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref.String(), "profile": remuxProfile})); a2.Tracks.Subtitles[1].Selected {
		t.Errorf("ann's second ticket shows bob's choice: %+v", a2.Tracks.Subtitles)
	}

	// Another audio track: a session of its own, its ingest copying it.
	c := play(carol, map[string]any{"audio": 2})
	if f.session(c.ID) == sess || !c.Tracks.Audio[1].Selected || c.Tracks.Audio[0].Selected {
		t.Fatalf("carol %+v", c)
	}
	ingest := fakeArgsIn(t, f.ffmpegDir, "ingest_args")
	if in := ingest[len(ingest)-1]; !hasArgs(in, "-map", "0:0", "-map", "0:2", "-c", "copy") {
		t.Errorf("carol's ingest %q", in)
	}

	// The DVB subtitle burned in: a transcode, the ingest copying it too.
	d := play(dave, map[string]any{"subtitle": 3})
	if d.Method != "transcode" || f.session(d.ID) == sess || !d.Tracks.Subtitles[0].Selected ||
		!slices.Contains(d.Reasons, "subtitle track 3 is burned into the picture") {
		t.Fatalf("dave %+v", d)
	}
	ingest = fakeArgsIn(t, f.ffmpegDir, "ingest_args")
	if in := ingest[len(ingest)-1]; !hasArgs(in, "-map", "0:0", "-map", "0:1", "-map", "0:3", "-c", "copy") {
		t.Errorf("dave's ingest %q", in)
	}
	args := fakeArgs(t, f.ffmpegDir)
	if enc := args[len(args)-1]; !strings.Contains(playbacktest.ArgAfter(enc, "-filter_complex"), "[base][0:s:0]overlay") {
		t.Errorf("dave's encoder %q", enc)
	}
}

// hasArgs reports whether seq appears in args in order, adjacent.
func hasArgs(args []string, seq ...string) bool {
	for i := 0; i+len(seq) <= len(args); i++ {
		if slices.Equal(args[i:i+len(seq)], seq) {
			return true
		}
	}
	return false
}

// A channel started again soon after is not probed again: what the last
// probe found still answers, until a start with it fails.
func TestLiveProbeRemembered(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "tv"), Item: "live-1"}

	a := f.play(ann, ref, remuxProfile)
	sess := f.session(a.ID)
	expect(t, f.do("DELETE", "/api/v1/playback/"+a.ID, ann, nil), http.StatusNoContent, "")
	f.svc.sweep(context.Background(), time.Now().Add(f.mgr.IdleTimeout()+time.Second))
	if _, ok := f.mgr.Get(sess.ID()); ok {
		t.Fatal("the session outlived its viewer")
	}
	b := f.play(ann, ref, remuxProfile)
	if !b.Live || b.Method != a.Method {
		t.Fatalf("second ticket %+v", b)
	}
	if n, p := runs(t, f.ffmpegDir), runs(t, f.probeDir); n != 2 || p != 1 {
		t.Errorf("%d ffmpeg runs, %d probes: want 2 and 1", n, p)
	}

	key := ""
	for k := range f.svc.plays.liveProbed {
		key = k
	}
	f.svc.plays.forgetProbe(key)
	if _, ok := f.svc.plays.probedLive(key); ok {
		t.Error("a forgotten probe still answers")
	}
}
