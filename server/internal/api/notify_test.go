package api

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/push"
	"github.com/reeltinee/reeltinee/internal/source"
)

// fakePusher keeps what was sent; gone tokens answer ErrGone.
type fakePusher struct {
	mu   sync.Mutex
	sent []struct {
		token string
		m     push.Message
	}
	gone map[string]bool
}

func (p *fakePusher) Send(_ context.Context, token string, _ bool, m push.Message) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.gone[token] {
		return push.ErrGone
	}
	p.sent = append(p.sent, struct {
		token string
		m     push.Message
	}{token, m})
	return nil
}

const (
	tokA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tokB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func TestNotifications(t *testing.T) {
	pusher := &fakePusher{gone: map[string]bool{tokB: true}}
	e := newEnvWith(t, func(o *Options) { o.Push = pusher })
	annID, ann := e.user("ann", false)
	_, bob := e.user("bob", false)
	ctx := context.Background()

	w := e.do("GET", "/api/v1/me/notifications", ann, nil)
	expect(t, w, http.StatusOK, "")
	if got := decode[Notifications](t, w); got.Unseen != 0 || len(got.Items) != 0 || !got.Push {
		t.Fatalf("empty: %+v", got)
	}

	// Devices: only APNs tokens, only "ios".
	expect(t, e.do("PUT", "/api/v1/me/push-devices/not-a-token", ann, `{"platform":"ios"}`), http.StatusBadRequest, "bad_request")
	expect(t, e.do("PUT", "/api/v1/me/push-devices/"+tokA, ann, `{"platform":"android"}`), http.StatusBadRequest, "bad_request")
	expect(t, e.do("PUT", "/api/v1/me/push-devices/"+tokA, ann, `{"platform":"ios"}`), http.StatusNoContent, "")
	expect(t, e.do("PUT", "/api/v1/me/push-devices/"+tokB, ann, `{"platform":"ios","sandbox":true}`), http.StatusNoContent, "")

	// A new item goes to Ann's devices, with her unseen count; the token
	// APNs no longer knows is forgotten. The same event again is nothing.
	for range 2 {
		if _, err := e.svc.notify(ctx, note{profileID: annID, kind: notifyRecording, dedup: "recording:r1", title: "Jeopardy!", body: "Your recording finished", ref: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	e.svc.notifyS.pushes.Wait()
	if len(pusher.sent) != 1 || pusher.sent[0].token != tokA || *pusher.sent[0].m.Badge != 1 || pusher.sent[0].m.Title != "Jeopardy!" || pusher.sent[0].m.Data["ref"] != "x" {
		t.Fatalf("sent %+v", pusher.sent)
	}
	if n := e.count(`SELECT COUNT(*) FROM push_devices`); n != 1 {
		t.Errorf("%d devices, want the gone one forgotten", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM notifications WHERE pushed_at IS NOT NULL`); n != 1 {
		t.Errorf("pushed_at not set")
	}
	e.svc.notify(ctx, note{profileID: annID, kind: notifyRequested, dedup: "requested:movie:1", title: "Dune", body: "In the library now"})
	e.svc.notifyS.pushes.Wait()
	if *pusher.sent[1].m.Badge != 2 {
		t.Errorf("second badge %d", *pusher.sent[1].m.Badge)
	}

	w = e.do("GET", "/api/v1/me/notifications", ann, nil)
	got := decode[Notifications](t, w)
	if got.Unseen != 2 || len(got.Items) != 2 || got.Items[0].Title != "Dune" && got.Items[1].Title != "Dune" {
		t.Fatalf("list %+v", got)
	}
	if b := decode[Notifications](t, e.do("GET", "/api/v1/me/notifications", bob, nil)); len(b.Items) != 0 {
		t.Fatalf("bob sees %+v", b)
	}

	// Opening Home marks them seen; Bob can't dismiss Ann's.
	expect(t, e.do("POST", "/api/v1/me/notifications/seen", ann, nil), http.StatusNoContent, "")
	if got := decode[Notifications](t, e.do("GET", "/api/v1/me/notifications", ann, nil)); got.Unseen != 0 || !got.Items[0].Seen {
		t.Fatalf("after seen %+v", got)
	}
	nid := got.Items[0].ID
	expect(t, e.do("DELETE", "/api/v1/me/notifications/"+nid, bob, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("DELETE", "/api/v1/me/notifications/"+nid, ann, nil), http.StatusNoContent, "")
	if got := decode[Notifications](t, e.do("GET", "/api/v1/me/notifications", ann, nil)); len(got.Items) != 1 || got.Items[0].ID == nid {
		t.Fatalf("after dismiss %+v", got)
	}

	// Old items leave the list; very old ones are deleted.
	e.exec(`UPDATE notifications SET created_at = ?`, time.Now().Add(-notifyKeep-time.Hour).Unix())
	if got := decode[Notifications](t, e.do("GET", "/api/v1/me/notifications", ann, nil)); len(got.Items) != 0 {
		t.Fatalf("old items listed %+v", got)
	}
	e.exec(`UPDATE notifications SET created_at = ?`, time.Now().Add(-notifyForget-time.Hour).Unix())
	e.svc.forgetNotifications(ctx)
	if n := e.count(`SELECT COUNT(*) FROM notifications`); n != 0 {
		t.Errorf("%d old items kept", n)
	}

	// A device moves to whoever registers it; DELETE forgets only one's own.
	expect(t, e.do("PUT", "/api/v1/me/push-devices/"+tokA, bob, `{"platform":"ios"}`), http.StatusNoContent, "")
	expect(t, e.do("DELETE", "/api/v1/me/push-devices/"+tokA, ann, nil), http.StatusNoContent, "")
	if n := e.count(`SELECT COUNT(*) FROM push_devices`); n != 1 {
		t.Errorf("ann deleted bob's device")
	}
	expect(t, e.do("DELETE", "/api/v1/me/push-devices/"+tokA, bob, nil), http.StatusNoContent, "")
	if n := e.count(`SELECT COUNT(*) FROM push_devices`); n != 0 {
		t.Errorf("device kept")
	}
}

func TestNotificationsWithoutPush(t *testing.T) {
	e := newEnv(t)
	annID, ann := e.user("ann", false)
	e.svc.notify(context.Background(), note{profileID: annID, kind: notifyRecording, dedup: "x", title: "t"})
	if got := decode[Notifications](t, e.do("GET", "/api/v1/me/notifications", ann, nil)); got.Push || got.Unseen != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestRecordingNotification(t *testing.T) {
	e := newEnv(t)
	annID, _ := e.user("ann", false)
	ctx := context.Background()
	x := recRow{ID: "r1", SourceID: "src", UpstreamID: "u1", UserID: annID, Title: "Jeopardy!", Subtitle: "Tournament", State: source.RecordingActive}
	for _, c := range []struct {
		id    string
		state source.RecordingState
		want  bool
	}{{"r1", source.RecordingCompleted, true}, {"r2", source.RecordingInterrupted, true},
		{"r3", source.RecordingStopped, false}, {"r4", source.RecordingFailed, false}} {
		x.ID = c.id
		if err := e.svc.updateRec(ctx, x, source.Recording{State: c.state}, time.Now()); err != nil {
			t.Fatal(err)
		}
		if got := e.count(`SELECT COUNT(*) FROM notifications WHERE dedup = ?`, "recording:"+c.id) == 1; got != c.want {
			t.Errorf("%s: notified %v, want %v", c.state, got, c.want)
		}
	}
	var title, body, ref string
	e.st.R.QueryRow(`SELECT title, body, ref FROM notifications WHERE dedup = 'recording:r1'`).Scan(&title, &body, &ref)
	if title != "Jeopardy!: Tournament" || body != "Your recording finished" || ref != (source.Ref{Source: "src", Item: source.RecordingItem("u1")}).String() {
		t.Errorf("item %q %q %q", title, body, ref)
	}
	// A recording that had already finished, or nobody's, isn't news.
	x.ID, x.FinishedAt = "r5", time.Now()
	e.svc.updateRec(ctx, x, source.Recording{State: source.RecordingCompleted, Bytes: 9}, time.Now())
	x.ID, x.FinishedAt, x.UserID = "r6", time.Time{}, ""
	e.svc.updateRec(ctx, x, source.Recording{State: source.RecordingCompleted}, time.Now())
	if n := e.count(`SELECT COUNT(*) FROM notifications WHERE dedup IN ('recording:r5', 'recording:r6')`); n != 0 {
		t.Errorf("%d notified", n)
	}
}

func TestFollowedSeriesNotification(t *testing.T) {
	e := newEnv(t)
	rootID, root := e.user("root", true)
	annID, ann := e.user("ann", false)
	_ = rootID
	setCatalog("F", "", source.Catalog{Items: []source.Item{
		{ID: "show", Kind: source.KindSeries, Title: "The Show"},
		{ID: "other", Kind: source.KindSeries, Title: "Not followed"},
		{ID: "film", Kind: source.KindMovie, Title: "A film"},
		// Episodes the source can describe (Detail), as Jellyfin does.
		{ID: "show/s1/e3", Kind: source.KindEpisode, Title: "Ep", SeriesID: "show", SeriesTitle: "The Show"},
		{ID: "show/s1/e4", Kind: source.KindEpisode, Title: "Ep", SeriesID: "show", SeriesTitle: "The Show"},
	}})
	src := e.source(root, "fake", "F", map[string]any{"url": "http://192.0.2.1/f"})
	e.index()
	ref := func(item string) string { return source.Ref{Source: src, Item: item}.String() }
	expect(t, e.do("PUT", "/api/v1/items/"+ref("show")+"/favorite", ann, nil), http.StatusNoContent, "")
	expect(t, e.do("PUT", "/api/v1/items/"+ref("film")+"/favorite", ann, nil), http.StatusNoContent, "")

	now := time.Now()
	t0 := now.Add(-48 * time.Hour)
	ep := func(n int, at time.Time) source.Item {
		return source.Item{ID: "show/s1/e" + string(rune('0'+n)), Kind: source.KindEpisode, Title: "Ep", Number: float64(n), Season: 1, Added: at}
	}
	set := func(eps ...source.Item) {
		fakeMu.Lock()
		fakeEpisodes["show"] = eps
		fakeMu.Unlock()
	}
	t.Cleanup(func() { fakeMu.Lock(); delete(fakeEpisodes, "show"); fakeMu.Unlock() })
	set(ep(1, t0), ep(2, t0.Add(time.Hour)))
	ctx := context.Background()

	// The first check only notes the newest episode.
	e.svc.checkFollows(ctx)
	if n := e.count(`SELECT COUNT(*) FROM notifications`); n != 0 {
		t.Fatalf("first check notified %d", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM notify_follows WHERE profile_id = ?`, annID); n != 1 {
		t.Fatalf("%d follows noted, want the series only", n)
	}

	// One new episode is an item naming it; one still to come isn't new.
	// Episode 3's time is fixed once: rebuilt from a later clock, it moves
	// past the noted newest (kept in whole seconds) and counts as new again.
	ep3 := now.Add(-time.Minute)
	set(ep(1, t0), ep(2, t0.Add(time.Hour)), ep(3, ep3), ep(4, now.Add(24*time.Hour)))
	e.svc.checkFollows(ctx)
	e.svc.checkFollows(ctx)
	w := e.do("GET", "/api/v1/me/notifications", ann, nil)
	got := decode[Notifications](t, w)
	if len(got.Items) != 1 || got.Items[0].Title != "The Show" || got.Items[0].Body != "New episode: S1 E3 · Ep" || got.Items[0].Ref != ref("show/s1/e3") {
		t.Fatalf("one new %+v", got)
	}

	// Several at once are one item.
	later := now.Add(-30 * time.Second)
	set(ep(1, t0), ep(2, t0.Add(time.Hour)), ep(3, ep3), ep(4, later), ep(5, later))
	e.svc.checkFollows(ctx)
	got = decode[Notifications](t, e.do("GET", "/api/v1/me/notifications", ann, nil))
	if len(got.Items) != 2 || !strings.HasPrefix(got.Items[0].Body, "2 new episodes") && !strings.HasPrefix(got.Items[1].Body, "2 new episodes") {
		t.Fatalf("several %+v", got)
	}

	// Home's row shows them, with what to dismiss; it can be hidden or moved like the others.
	w = e.do("GET", "/api/v1/home", ann, nil)
	expect(t, w, http.StatusOK, "")
	home := decode[Home](t, w)
	row := home.Rows[len(home.Rows)-1]
	if row.ID != "ready_for_you" || len(row.Items) != 2 || row.Items[0].Ready == nil || row.Items[0].Ready.ID == "" {
		t.Fatalf("home row %+v", row)
	}
	if !knownHomeRow("ready_for_you") {
		t.Error("ready_for_you isn't a Home row preference")
	}
}

func TestPushSession(t *testing.T) {
	p := &fakePusher{}
	e := newEnvWith(t, func(o *Options) { o.Push = p })
	id, token := e.user("ann", false)
	expect(t, e.do("PUT", "/api/v1/me/push-devices/"+tokA, token, `{"platform":"ios"}`), 204, "")
	e.exec("DELETE FROM sessions WHERE user_id=?", id)
	if _, err := e.svc.notify(t.Context(), note{profileID: id, kind: notifyRecording, dedup: "recording:r1", title: "Test"}); err != nil {
		t.Fatal(err)
	}
	e.svc.notifyS.pushes.Wait()
	if len(p.sent) != 0 {
		t.Error("sent to a signed-out device")
	}
}
