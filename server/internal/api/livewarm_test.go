//go:build unix

package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// "faketuner4" is "faketuner" with four tuners.
func init() {
	source.Register("faketuner4", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "faketuner4", source.Shared)
		if err != nil {
			return nil, err
		}
		return &fakeTuner4{s.(*fake)}, nil
	})
}

type fakeTuner4 struct{ *fake }

func (*fakeTuner4) MaxStreams() int { return 4 }

// playNext plays ref for tok, naming next as the channels beside it, and
// waits for the warm that follows to end.
func (f *fixture) playNext(tok string, ref source.Ref, next ...source.Ref) Ticket {
	f.t.Helper()
	names := []string{}
	for _, n := range next {
		names = append(names, n.String())
	}
	w := f.do("POST", "/api/v1/playback", tok, map[string]any{"item": ref.String(), "profile": remuxProfile,
		"next_channels": names})
	expect(f.t, w, http.StatusCreated, "")
	waitFor(f.t, "the warm to end", func() bool { return !liveWarmBusy.Load() })
	return decode[Ticket](f.t, w)
}

func (f *fixture) probed() int {
	f.svc.plays.mu.Lock()
	defer f.svc.plays.mu.Unlock()
	return len(f.svc.plays.liveProbed)
}

// The two channels a player names beside the one it plays are probed
// ahead, on a source with connections to spare, and a change to one of
// them starts without a probe of its own; a third is ignored.
func TestLiveWarm(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "faketuner4", "tv")
	ch := func(item string) source.Ref { return source.Ref{Source: src, Item: item} }

	f.playNext(ann, ch("live-1"), ch("live-2"), ch("live-3"), ch("live-4"))
	if p, n := runs(t, f.probeDir), f.probed(); p != 3 || n != 3 {
		t.Fatalf("%d probes, %d channels probed: want 3 and 3 (the channel and the two beside it)", p, n)
	}
	b := f.playNext(ann, ch("live-2"))
	if !b.Live {
		t.Fatalf("%+v", b)
	}
	if p := runs(t, f.probeDir); p != 3 {
		t.Errorf("%d probes after changing to a warmed channel, want 3", p)
	}
	// Running or probed: not probed again.
	f.playNext(ann, ch("live-3"), ch("live-2"), ch("live-1"))
	if p := runs(t, f.probeDir); p != 3 {
		t.Errorf("%d probes, want 3", p)
	}
}

// No warm on a source with no connection to spare (one tuner), or one
// that doesn't know its limit unless REELTINEE_LIVE_WARM is on, or with it
// off.
func TestLiveWarmOnlyWithRoom(t *testing.T) {
	for _, c := range []struct {
		kind, mode string
		probes     int
	}{
		{"faketuner", "limited", 1},
		{"fakeplay", "limited", 1},
		{"fakeplay", "", 1},
		{"fakeplay", "on", 2},
		{"faketuner4", "off", 1},
	} {
		f := newFixture(t, 0)
		f.svc.pb.LiveWarm = c.mode
		_, admin := f.user("root", true)
		_, ann := f.user("ann", false)
		src := f.playSource(admin, c.kind, "tv")
		f.playNext(ann, source.Ref{Source: src, Item: "live-1"}, source.Ref{Source: src, Item: "live-2"})
		time.Sleep(20 * time.Millisecond)
		if p := runs(t, f.probeDir); p != c.probes {
			t.Errorf("%s with %q: %d probes, want %d", c.kind, c.mode, p, c.probes)
		}
	}
}
