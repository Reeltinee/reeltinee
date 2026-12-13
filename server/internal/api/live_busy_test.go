package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Dispatcharr's refusals of a channel whose connections are all in use
// (apps/proxy/live_proxy/views.py), and of a user over their stream limit.
const (
	busyAnswer      = `{"error": "All active M3U profiles have reached maximum connection limits", "waited": "10s"}`
	streamLimitBody = `{"error": "Stream limit exceeded (2 concurrent streams allowed)"}`
)

func TestUpstreamBusy(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
		want   bool
	}{
		{http.StatusServiceUnavailable, busyAnswer, true},
		{http.StatusTooManyRequests, streamLimitBody, true},
		{http.StatusServiceUnavailable, `{"error": "No available streams for this channel", "waited": "0s"}`, false},
		{http.StatusServiceUnavailable, `{"error": "Channel is stopping, retry shortly"}`, false},
		{http.StatusServiceUnavailable, "maximum connection limits reached", false}, // not Dispatcharr's JSON
		{http.StatusBadGateway, busyAnswer, false},
	} {
		if got := upstreamBusy(c.status, []byte(c.body)); got != c.want {
			t.Errorf("upstreamBusy(%d, %s) = %v, want %v", c.status, c.body, got, c.want)
		}
	}
}

// expectChannelBusy checks a play's answer is the busy channel's, and that
// it came well before the probe's or the first run's timeout.
func expectChannelBusy(t *testing.T, w interface {
	Header() http.Header
}, began time.Time) {
	t.Helper()
	if got := w.Header().Get("Retry-After"); got != "5" {
		t.Errorf("Retry-After %q, want 5", got)
	}
	if d := time.Since(began); d > 5*time.Second {
		t.Errorf("the busy channel was answered after %v", d)
	}
}

// A channel whose source refuses it as busy is answered channel_busy,
// whether the refusal comes to the probe or, with the channel's probe
// remembered, to its first run.
func TestLiveChannelBusy(t *testing.T) {
	for _, c := range []struct{ name, body string }{
		{"connection limit", busyAnswer},
		{"stream limit", streamLimitBody},
	} {
		status := http.StatusServiceUnavailable
		if c.body == streamLimitBody {
			status = http.StatusTooManyRequests
		}
		t.Run("probe/"+c.name, func(t *testing.T) {
			f := newFixture(t, 0)
			f.svc.pb.Prober.Env = append(f.svc.pb.Prober.Env, "FAKE_FETCH=1")
			_, admin := f.user("root", true)
			_, ann := f.user("ann", false)
			ref := source.Ref{Source: f.playSource(admin, "fakeplay", "tv"), Item: "live-1"}
			f.up.mu.Lock()
			f.up.refuse = func() (int, string) { return status, c.body }
			f.up.mu.Unlock()
			began := time.Now()
			w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref.String(), "profile": remuxProfile})
			expect(t, w, http.StatusServiceUnavailable, "channel_busy")
			expectChannelBusy(t, w, began)
		})
	}

	t.Run("probe remembered", func(t *testing.T) {
		f := newFixtureFFmpeg(t, 0, mp4Probe, "FAKE_MODE=forever", "FAKE_FETCH=1")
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
		f.up.mu.Lock()
		f.up.refuse = func() (int, string) { return http.StatusServiceUnavailable, busyAnswer }
		f.up.mu.Unlock()
		began := time.Now()
		w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref.String(), "profile": remuxProfile})
		expect(t, w, http.StatusServiceUnavailable, "channel_busy")
		expectChannelBusy(t, w, began)
		if p := runs(t, f.probeDir); p != 1 {
			t.Errorf("%d probes, want 1: the second start should use the remembered probe", p)
		}
		if n := len(f.mgr.Sessions()); n != 0 {
			t.Errorf("%d sessions left running after the refusal", n)
		}
	})
}
