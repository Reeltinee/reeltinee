package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// A ticket the server no longer has, on every route a player calls with
// it, is 410 ticket_gone: the apps start a new play at their position on
// that code instead of showing an error.
func TestTicketGone(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakeplay", "films")
	tk := f.play(ann, source.Ref{Source: src, Item: "m1"}, "chrome")
	pos := map[string]any{"position_ms": 1000}
	expect(t, f.do("POST", "/api/v1/playback/"+tk.ID+"/progress", ann, pos), http.StatusNoContent, "")

	// As a restarted server sees it: an ID it never issued.
	for _, id := range []string{"nope", tk.ID} {
		if id == tk.ID {
			// Ended at shutdown, like every ticket on SIGTERM.
			f.svc.endAll(time.Second)
		}
		base := "/api/v1/playback/" + id
		expect(t, f.do("POST", base+"/progress", ann, pos), http.StatusGone, "ticket_gone")
		expect(t, f.do("POST", base+"/seek", ann, pos), http.StatusGone, "ticket_gone")
		expect(t, f.do("DELETE", base, ann, nil), http.StatusGone, "ticket_gone")
		expect(t, f.do("GET", base+"/trickplay/0.jpg", ann, nil), http.StatusGone, "ticket_gone")
		expect(t, f.get(base+"/file", ann, nil), http.StatusGone, "ticket_gone")
		expect(t, f.get(base+"/master.m3u8", ann, nil), http.StatusGone, "ticket_gone")
	}
	// The signed URL too, readable by a Cast receiver's page.
	w := f.get(tk.URL, "", nil)
	expect(t, w, http.StatusGone, "ticket_gone")
	if w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("gone signed URL not shared with other origins: %v", w.Header())
	}
}

// From shutdown on, a new play answers 503 draining with Retry-After (a
// player waits it out like a 429), Ready is false for /readyz, and every
// ticket is gone.
func TestDrainAtShutdown(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakeplay", "films")
	ref := source.Ref{Source: src, Item: "m1"}
	tk := f.play(ann, ref, "chrome")
	if !f.svc.Ready() {
		t.Fatal("not ready before shutdown")
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		f.svc.RunPlayback(ctx)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(shutdownFlush + 5*time.Second):
		t.Fatal("RunPlayback didn't return")
	}
	if f.svc.Ready() {
		t.Error("ready while draining")
	}
	expect(t, f.get(tk.URL, "", nil), http.StatusGone, "ticket_gone")
	w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref.String(), "profile": "chrome"})
	expect(t, w, http.StatusServiceUnavailable, "draining")
	if w.Header().Get("Retry-After") == "" {
		t.Errorf("no Retry-After: %v", w.Header())
	}
}

// A ticket the server ended on purpose is 409 ticket_ended, with words to
// show, for its user and its signed URLs (endedKeep); a player doesn't
// start again on it. Another user, an unsigned stranger, a restart or
// endedKeep later, it is ticket_gone.
func TestTicketEnded(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	src := f.playSource(admin, "fakeplay", "films")
	ref := source.Ref{Source: src, Item: "m1"}

	// Stopped by an admin.
	tk := f.play(ann, ref, "chrome")
	expect(t, f.do("DELETE", "/api/v1/admin/sessions/"+tk.ID, admin, nil), http.StatusNoContent, "")
	pos := map[string]any{"position_ms": 1000}
	w := f.do("POST", "/api/v1/playback/"+tk.ID+"/progress", ann, pos)
	expect(t, w, http.StatusConflict, "ticket_ended")
	if e := decode[httpapi.ErrorBody](t, w); e.Error.Message != "an admin stopped this play" {
		t.Errorf("message %q", e.Error.Message)
	}
	expect(t, f.get(tk.URL, "", nil), http.StatusConflict, "ticket_ended")
	expect(t, f.get("/api/v1/playback/"+tk.ID+"/file", ann, nil), http.StatusConflict, "ticket_ended")
	expect(t, f.do("POST", "/api/v1/playback/"+tk.ID+"/progress", bob, pos), http.StatusGone, "ticket_gone")
	expect(t, f.get("/api/v1/playback/"+tk.ID+"/file?exp=1&sig=AAAA", "", nil), http.StatusGone, "ticket_gone")

	// Replaced by the same user's newer play.
	f.svc.pb.MaxPerUser = 1
	first := f.play(ann, ref, "chrome")
	f.play(ann, source.Ref{Source: src, Item: "m2"}, "chrome")
	w = f.do("POST", "/api/v1/playback/"+first.ID+"/progress", ann, pos)
	expect(t, w, http.StatusConflict, "ticket_ended")
	if e := decode[httpapi.ErrorBody](t, w); e.Error.Message != "your account started another play, so this one stopped" {
		t.Errorf("message %q", e.Error.Message)
	}

	// Stopped by its own player: nobody asks again, so nothing is kept.
	mine := f.play(ann, ref, "chrome")
	expect(t, f.do("DELETE", "/api/v1/playback/"+mine.ID, ann, nil), http.StatusNoContent, "")
	expect(t, f.do("POST", "/api/v1/playback/"+mine.ID+"/progress", ann, pos), http.StatusGone, "ticket_gone")

	// endedKeep later it is only gone.
	f.svc.plays.pruneEnded(time.Now().Add(endedKeep + time.Minute))
	expect(t, f.do("POST", "/api/v1/playback/"+tk.ID+"/progress", ann, pos), http.StatusGone, "ticket_gone")
}

// The ended tickets kept stay within maxEnded, the oldest going first.
func TestEndedBound(t *testing.T) {
	var p plays
	now := time.Now()
	for i := range maxEnded + 1 {
		// All at one time: ties don't empty it.
		p.rememberEndedLocked(&ticket{id: string(rune(i)) + "x", userID: "u"}, "stopped by an admin", now)
	}
	if n := len(p.ended); n > maxEnded || n < maxEnded/3 {
		t.Errorf("%d kept", n)
	}
	if _, ok := p.endedFor(string(rune(maxEnded))+"x", now); !ok {
		t.Error("the newest was dropped")
	}
	p.rememberEndedLocked(&ticket{id: "idle"}, "idle", now)
	if _, ok := p.endedFor("idle", now); ok {
		t.Error("an idle end kept")
	}
}

// A session that stopped by itself (a channel's upstream dropped) is
// ticket_gone on the next progress report, before the sweep comes by,
// and its last position is written.
func TestProgressSessionStopped(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakeplay", "films")
	tk := f.play(ann, source.Ref{Source: src, Item: "m1"}, remuxProfile)
	pos := map[string]any{"position_ms": 4000}
	expect(t, f.do("POST", "/api/v1/playback/"+tk.ID+"/progress", ann, pos), http.StatusNoContent, "")
	f.mgr.Stop(tk.ID)
	expect(t, f.do("POST", "/api/v1/playback/"+tk.ID+"/progress", ann, pos), http.StatusGone, "ticket_gone")
	if f.svc.plays.get(tk.ID) != nil {
		t.Error("ticket kept")
	}
}
