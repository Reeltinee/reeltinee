package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

func TestPlayClient(t *testing.T) {
	for in, want := range map[string]string{
		"": "unknown", "  ": "unknown", "web": "web", "TVOS": "tvos", " ios ": "ios", "android": "android",
		"android-tv": "android-tv", "roku": "other", `x"}` + "\n": "other",
	} {
		if got := playClient(in); got != want {
			t.Errorf("playClient(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAppVersion(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "1.16.0": "1.16.0", " 1.0.1 (251208.1200) ": "1.0.1251208.1200", "0.7.1+debug": "0.7.1+debug",
		"v1\n\"evil\"": "v1evil", strings.Repeat("9", 50): strings.Repeat("9", maxAppVersion),
	} {
		if got := appVersion(in); got != want {
			t.Errorf("appVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

// A live ticket logs its client and app version and counts toward
// reeltinee_plays_total; the metrics never name the person.
func TestPlayCountsAndMetrics(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "tv"), Item: "live-1"}

	w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref.String(), "profile": remuxProfile,
		"client": "tvos", "app_version": "1.0.1"})
	expect(t, w, http.StatusCreated, "")
	logs := f.logs.String()
	if !strings.Contains(logs, "playback: live ticket") || !strings.Contains(logs, "client=tvos") || !strings.Contains(logs, "app_version=1.0.1") {
		t.Errorf("live ticket line lacks client and app version:\n%s", logs)
	}
	if f.svc.NewMember(context.Background(), annID) {
		t.Error("ann watched a channel but counts as a new member")
	}
	if n := f.svc.playCounts.snapshot()[playKey{"tvos", true}]; n != 1 {
		t.Errorf("tvos live plays = %d, want 1", n)
	}

	var b strings.Builder
	f.svc.writeMetrics(context.Background(), &b, time.Now())
	out := b.String()
	for _, want := range []string{
		"# TYPE reeltinee_plays_total counter",
		`reeltinee_plays_total{client="tvos",live="true"} 1`,
		"reeltinee_active_people_7d 1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("metrics lack %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, annID) {
		t.Errorf("metrics name the person:\n%s", out)
	}
	// No per-person library source: no library gauge.
	if strings.Contains(out, "reeltinee_people_without_library") {
		t.Errorf("library gauge without a per-person source:\n%s", out)
	}
	// A week later nobody is active.
	b.Reset()
	f.svc.writeMetrics(context.Background(), &b, time.Now().Add(8*24*time.Hour))
	if !strings.Contains(b.String(), "reeltinee_active_people_7d 0") {
		t.Errorf("active people a week later:\n%s", b.String())
	}
}

// GET /me says whether the person's library is connected, the admin gets
// a line when a sign-in leaves it unconnected, and the gauge counts them.
func TestLibraryState(t *testing.T) {
	e := newEnv(t)
	rootID, root := e.user("root", true)
	ctx := context.Background()
	if got := e.svc.LibraryState(ctx, rootID); got != "" {
		t.Errorf("no per-person source: state %q, want none", got)
	}
	j := e.source(root, "fakelinked", "J", map[string]any{"url": "http://192.0.2.1/j"})
	memberID, member := e.user("member", false)
	linkedID, _ := e.user("linked", false)
	expect(t, e.do("PUT", "/api/v1/admin/sources/"+j+"/accounts/"+linkedID, root, map[string]any{"account_id": "jf-1"}), http.StatusOK, "")

	if got := e.svc.LibraryState(ctx, memberID); got != LibraryNotConnected {
		t.Errorf("member: %q", got)
	}
	if got := e.svc.LibraryState(ctx, linkedID); got != LibraryConnected {
		t.Errorf("linked: %q", got)
	}
	e.svc.BindLinkedAccounts(ctx, memberID, "https://id.example.test", "sub-nobody")
	if logs := e.logs.String(); !strings.Contains(logs, "library: member signed in with no linked library") ||
		!strings.Contains(logs, "user_id="+memberID) {
		t.Errorf("no admin line for the unlinked member:\n%s", logs)
	}
	n, err := e.svc.peopleWithoutLibrary(ctx)
	if err != nil || n != 2 { // root and member
		t.Errorf("people without a library = %d, %v; want 2", n, err)
	}
	for tok, want := range map[string]string{member: `"new_member":true`, root: `"library":"not_connected"`} {
		w := e.do("GET", "/api/v1/me", tok, nil)
		expect(t, w, http.StatusOK, "")
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("GET /me: %s, want %s", w.Body.String(), want)
		}
	}
}
