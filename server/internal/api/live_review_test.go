//go:build unix

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Regression tests for the live TV review's findings.

// gate holds the first play to reach stage (see plays.hook) until open is
// called; reached closes when it gets there.
func (f *fixture) gate(stage string) (reached <-chan struct{}, open func()) {
	r, release := make(chan struct{}), make(chan struct{})
	var first, opened sync.Once
	f.svc.plays.hook = func(st string) {
		if st != stage {
			return
		}
		held := false
		first.Do(func() { held = true; close(r) })
		if held {
			<-release
		}
	}
	open = func() { opened.Do(func() { close(release) }) }
	f.t.Cleanup(open)
	return r, open
}

// playAsync sends POST /playback in the background.
func (f *fixture) playAsync(tok string, ref source.Ref, body map[string]any) <-chan *httptest.ResponseRecorder {
	out := make(chan *httptest.ResponseRecorder, 1)
	b := map[string]any{"item": ref.String(), "profile": remuxProfile}
	for k, v := range body {
		b[k] = v
	}
	go func() { out <- f.do("POST", "/api/v1/playback", tok, b) }()
	return out
}

func (f *fixture) failProbes() {
	p := f.svc.pb.Prober
	for i, e := range p.Env {
		if strings.HasPrefix(e, "FAKE_MODE=") {
			p.Env[i] = "FAKE_MODE=fail"
		}
	}
}

// Finding 1: plays starting together are counted before they register.
func TestReviewStartingPlaysCount(t *testing.T) {
	cases := []struct {
		name, kind, stage string
		items             [2]string
	}{
		{"live", "fakeplay", "probe", [2]string{"live-1", "live-2"}},
		{"video", "fakeplay", "start", [2]string{"m1", "m2"}},
	}
	for _, c := range cases {
		t.Run(c.name+" per user", func(t *testing.T) {
			f := newFixture(t, 0)
			_, admin := f.user("root", true)
			_, ann := f.user("ann", false)
			src := f.playSource(admin, c.kind, "tv")
			f.svc.pb.MaxPerUser = 1
			reached, open := f.gate(c.stage)
			first := f.playAsync(ann, source.Ref{Source: src, Item: c.items[0]}, nil)
			<-reached
			w := f.do("POST", "/api/v1/playback", ann, map[string]any{
				"item": source.Ref{Source: src, Item: c.items[1]}.String(), "profile": remuxProfile})
			expect(t, w, http.StatusTooManyRequests, "busy")
			open()
			expect(t, <-first, http.StatusCreated, "")
			if n := len(f.svc.plays.all()); n != 1 {
				t.Errorf("%d tickets, want 1", n)
			}
		})
	}

	t.Run("server", func(t *testing.T) {
		f := newFixture(t, 0)
		_, admin := f.user("root", true)
		_, ann := f.user("ann", false)
		_, bob := f.user("bob", false)
		src := f.playSource(admin, "fakeplay", "tv")
		f.svc.pb.MaxSessions = 1
		reached, open := f.gate("probe")
		first := f.playAsync(ann, source.Ref{Source: src, Item: "live-1"}, nil)
		<-reached
		w := f.do("POST", "/api/v1/playback", bob, map[string]any{
			"item": source.Ref{Source: src, Item: "live-2"}.String(), "profile": remuxProfile})
		expect(t, w, http.StatusServiceUnavailable, "busy")
		open()
		expect(t, <-first, http.StatusCreated, "")
		if n := runs(t, f.ffmpegDir); n != 1 {
			t.Errorf("%d ffmpeg runs", n)
		}
	})
}

// Finding 2: a viewer joins only a session that writes what they'd get;
// one that doesn't gets a rung of the channel, which reads the channel's
// ingest (one conversion per channel), so the channel is still read once.
func TestReviewJoinNeedsSameDecision(t *testing.T) {
	low := map[string]any{}
	for k, v := range remuxProfile {
		low[k] = v
	}
	low["max_bitrate"] = 64000
	for name, body := range map[string]map[string]any{
		"height":  {"max_height": 144},
		"bitrate": {"profile": low},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, 0)
			_, admin := f.user("root", true)
			_, ann := f.user("ann", false)
			_, bob := f.user("bob", false)
			ref := source.Ref{Source: f.playSource(admin, "fakeplay", "tv"), Item: "live-1"}
			w := <-f.playAsync(ann, ref, body)
			expect(t, w, http.StatusCreated, "")
			a := decode[Ticket](t, w)
			if a.Method != "transcode" {
				t.Fatalf("ann's ticket %+v", a)
			}
			b := f.play(bob, ref, remuxProfile)
			if f.session(b.ID) == f.session(a.ID) || b.Method != "remux" {
				t.Errorf("bob joined ann's %s-limited session: %+v", name, b)
			}
			if in := f.session(b.ID).Info(); in.Channel != f.session(a.ID).ID() {
				t.Errorf("bob's session isn't a rung of ann's: %+v", in)
			}
			if n := len(fakeArgsIn(t, f.ffmpegDir, "ingest_args")); n != 1 {
				t.Errorf("the channel was read %d times", n)
			}
			// Ann's own device and limits join her session.
			c := decode[Ticket](t, <-f.playAsync(ann, ref, body))
			if f.session(c.ID) != f.session(a.ID) {
				t.Error("the same request didn't join")
			}
		})
	}
}

// Finding 3: viewers of a running session don't count toward MaxSessions.
func TestReviewJoinersDontCountTowardServer(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	src := f.playSource(admin, "fakeplay", "tv")
	f.svc.pb.MaxSessions = 2
	for _, name := range []string{"ann", "bob", "carol", "dave"} {
		_, tok := f.user(name, false)
		f.play(tok, source.Ref{Source: src, Item: "live-1"}, remuxProfile)
	}
	_, erin := f.user("erin", false)
	f.play(erin, source.Ref{Source: src, Item: "live-2"}, remuxProfile)
	_, fay := f.user("fay", false)
	w := f.do("POST", "/api/v1/playback", fay, map[string]any{
		"item": source.Ref{Source: src, Item: "live-3"}.String(), "profile": remuxProfile})
	expect(t, w, http.StatusServiceUnavailable, "busy")
	// A viewer of a running channel still gets in.
	f.play(fay, source.Ref{Source: src, Item: "live-1"}, remuxProfile)
}

// Finding 4: a source's settings changing ends its plays, live or not,
// and its new build's viewers never join the old session.
func TestReviewSourceChangeEndsPlays(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	src := f.playSource(admin, "fakeplay", "tv")
	live := f.play(ann, source.Ref{Source: src, Item: "live-1"}, remuxProfile)
	sess := f.session(live.ID)
	video := f.play(bob, source.Ref{Source: src, Item: "m1"}, "chrome")

	expect(t, f.do("PATCH", "/api/v1/admin/sources/"+src, admin, map[string]any{"name": "tv 2"}), http.StatusOK, "")
	again := f.play(bob, source.Ref{Source: src, Item: "live-1"}, remuxProfile)
	if f.session(again.ID) == sess {
		t.Error("a viewer of the rebuilt source joined the old session")
	}
	f.svc.recheck(context.Background(), false)
	if f.svc.plays.get(live.ID) != nil || f.svc.plays.get(video.ID) != nil {
		t.Error("plays of the old build kept")
	}
	if _, ok := f.mgr.Get(sess.ID()); ok {
		t.Error("the old build's session kept running")
	}
	if f.svc.plays.get(again.ID) == nil {
		t.Error("the new build's play ended")
	}
}

// Finding 6: a failed start ends nothing of the viewer's, and viewers who
// waited on it are given its failure rather than probing again.
func TestReviewFailedStart(t *testing.T) {
	t.Run("keeps the oldest", func(t *testing.T) {
		f := newFixture(t, 0)
		_, admin := f.user("root", true)
		_, ann := f.user("ann", false)
		src := f.playSource(admin, "fakeplay", "tv")
		f.svc.pb.MaxPerUser = 1
		one := f.play(ann, source.Ref{Source: src, Item: "live-1"}, remuxProfile)
		f.failProbes()
		w := f.do("POST", "/api/v1/playback", ann, map[string]any{
			"item": source.Ref{Source: src, Item: "live-2"}.String(), "profile": remuxProfile})
		expect(t, w, http.StatusBadGateway, "source_unavailable")
		if f.svc.plays.get(one.ID) == nil {
			t.Error("a failed start ended the viewer's other channel")
		}
	})

	t.Run("shared with waiters", func(t *testing.T) {
		f := newFixture(t, 0)
		_, admin := f.user("root", true)
		_, ann := f.user("ann", false)
		_, bob := f.user("bob", false)
		_, carol := f.user("carol", false)
		src := f.playSource(admin, "fakeplay", "tv")
		f.failProbes()
		// What one failed start probes.
		w := f.do("POST", "/api/v1/playback", ann, map[string]any{
			"item": source.Ref{Source: src, Item: "live-9"}.String(), "profile": remuxProfile})
		expect(t, w, http.StatusBadGateway, "source_unavailable")
		one := runs(t, f.probeDir)

		reached, open := f.gate("probe")
		ref := source.Ref{Source: src, Item: "live-1"}
		first := f.playAsync(ann, ref, nil)
		<-reached
		second := f.playAsync(bob, ref, nil)
		// Bob waits on the channel's lock.
		deadline := time.Now().Add(5 * time.Second)
		for waiting := false; !waiting; {
			f.svc.plays.mu.Lock()
			for _, l := range f.svc.plays.live {
				waiting = waiting || l.n == 2
			}
			f.svc.plays.mu.Unlock()
			if time.Now().After(deadline) {
				t.Fatal("bob never waited")
			}
			time.Sleep(5 * time.Millisecond)
		}
		open()
		expect(t, <-first, http.StatusBadGateway, "source_unavailable")
		expect(t, <-second, http.StatusBadGateway, "source_unavailable")
		expect(t, <-f.playAsync(carol, ref, nil), http.StatusBadGateway, "source_unavailable")
		if n := runs(t, f.probeDir); n != 2*one {
			t.Errorf("%d probes, want %d: the waiters probed again", n, 2*one)
		}
	})
}

// Finding 7: channels starting together on a source can't both take its
// last tuner.
func TestReviewTunerCountsStarts(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	src := f.playSource(admin, "faketuner", "antenna")
	reached, open := f.gate("probe")
	first := f.playAsync(ann, source.Ref{Source: src, Item: "live-1"}, nil)
	<-reached
	probes := runs(t, f.probeDir)
	w := f.do("POST", "/api/v1/playback", bob, map[string]any{
		"item": source.Ref{Source: src, Item: "live-2"}.String(), "profile": remuxProfile})
	expect(t, w, http.StatusServiceUnavailable, "busy")
	if !strings.Contains(w.Body.String(), "tuner") || runs(t, f.probeDir) != probes {
		t.Errorf("tuner refusal: %s", w.Body.String())
	}
	open()
	expect(t, <-first, http.StatusCreated, "")
}

// Finding 5: a guide is bounded however much a source sends, and a
// failing one is retried less and less often.
func TestReviewGuideBounds(t *testing.T) {
	now := time.Now()
	from, to := now.Add(-time.Hour), now.Add(time.Hour)
	var progs []source.Programme
	for i := range 300 {
		at := from.Add(time.Duration(i) * 10 * time.Second)
		progs = append(progs, source.Programme{EPGID: "a", Start: at, Stop: at.Add(10 * time.Second),
			Description: strings.Repeat("é", guideMaxDescription)})
	}
	progs = append(progs,
		source.Programme{EPGID: "old", Start: from.Add(-2 * time.Hour), Stop: from.Add(-time.Hour)},
		source.Programme{EPGID: "late", Start: to, Stop: to.Add(time.Hour)})
	idx := newGuideIndex(progs, from, to)
	if _, ok := idx["old"]; ok {
		t.Error("a programme before the span kept")
	}
	if _, ok := idx["late"]; ok {
		t.Error("a programme after the span kept")
	}
	w := idx.window("a", from, to)
	if len(w) != guideMaxPerChannel {
		t.Errorf("%d programmes in a window, want %d", len(w), guideMaxPerChannel)
	}
	if d := w[0].Description; len(d) > guideMaxDescription || !strings.HasPrefix(strings.Repeat("é", guideMaxDescription), d) {
		t.Errorf("description of %d bytes", len(d))
	}

	many := make([]source.Programme, guideMaxProgrammes+10)
	for i := range many {
		many[i] = source.Programme{EPGID: "b", Start: from, Stop: to}
	}
	if n := len(newGuideIndex(many, from, to)["b"]); n != guideMaxProgrammes {
		t.Errorf("%d programmes kept, want %d", n, guideMaxProgrammes)
	}

	for failures, want := range map[int]time.Duration{0: time.Minute, 1: time.Minute, 2: 2 * time.Minute,
		3: 4 * time.Minute, 5: 16 * time.Minute, 6: 30 * time.Minute, 40: 30 * time.Minute} {
		if got := retryAfter(failures); got != want {
			t.Errorf("retry after %d failures: %s, want %s", failures, got, want)
		}
	}
}
