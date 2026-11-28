package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlayerReport(t *testing.T) {
	f := newFixture(t, 0)
	_, ann := f.user("ann", false)
	dir := t.TempDir()
	f.svc.reportDir = dir
	expect(t, f.do("POST", "/api/v1/player-reports", ann, map[string]any{"reason": " "}), http.StatusBadRequest, "bad_request")
	long := "head " + strings.Repeat("x", 4*reportLogged) + " tail"
	for range reportsKept + 2 {
		if w := f.do("POST", "/api/v1/player-reports", ann, map[string]any{"reason": long, "item": "src:live-1"}); w.Code != http.StatusNoContent {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != reportsKept {
		t.Fatalf("%d reports kept (%v)", len(entries), err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if !strings.Contains(string(b), long) || !strings.Contains(string(b), "item: src:live-1") {
		t.Errorf("report file: %.80s", b)
	}
	if got := ends(long, reportLogged); len(got) > 2*reportLogged+10 || !strings.HasPrefix(got, "head ") || !strings.HasSuffix(got, " tail") {
		t.Errorf("ends: %d bytes", len(got))
	}
}

// The usual player's report names its player and ticket, and keeps no
// URL or signature.
func TestPlayerReportUsual(t *testing.T) {
	f := newFixture(t, 0)
	_, ann := f.user("ann", false)
	dir := t.TempDir()
	f.svc.reportDir = dir
	reason := "the usual player failed: the video element failed\nmedia error: code 4 (MEDIA_ERR_SRC_NOT_SUPPORTED)\n" +
		"at https://k.example/api/v1/playback/t1/master.m3u8?exp=9&sig=SECRET"
	w := f.do("POST", "/api/v1/player-reports", ann, map[string]any{"reason": reason, "item": "src:m1", "player": "usual", "ticket": "t1"})
	if w.Code != http.StatusNoContent {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	// A malformed ticket and an unknown player are left out.
	w = f.do("POST", "/api/v1/player-reports", ann, map[string]any{"reason": "x", "player": "other", "ticket": "../t1"})
	if w.Code != http.StatusNoContent {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("%d reports kept (%v)", len(entries), err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	for _, want := range []string{"player: usual", "item: src:m1", "ticket: t1", "code 4 (MEDIA_ERR_SRC_NOT_SUPPORTED)", "[url]"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("report file lacks %q: %s", want, b)
		}
	}
	if strings.Contains(string(b), "SECRET") || strings.Contains(string(b), "https://") {
		t.Errorf("report file keeps the URL: %s", b)
	}
	b, _ = os.ReadFile(filepath.Join(dir, entries[1].Name()))
	if !strings.Contains(string(b), "player: new\n") || !strings.Contains(string(b), "ticket: \n") {
		t.Errorf("second report file: %s", b)
	}
}

// Player telemetry is rate limited per user, across the three endpoints:
// one user's flood gets 429 and leaves another user's reports alone.
func TestPlayerTelemetryRateLimited(t *testing.T) {
	f := newFixture(t, 0)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	f.svc.reportDir = t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	f.svc.telemetry.now = func() time.Time { return now }
	for i := range telemetryBurst {
		path := []string{"/api/v1/player-reports", "/api/v1/player-fallbacks"}[i%2]
		body := map[string]any{"reason": "x"}
		if path == "/api/v1/player-fallbacks" {
			body = map[string]any{"reason": "failed"}
		}
		if w := f.do("POST", path, ann, body); w.Code != http.StatusNoContent {
			t.Fatalf("post %d: status %d: %s", i, w.Code, w.Body.String())
		}
	}
	w := f.do("POST", "/api/v1/player-reports", ann, map[string]any{"reason": "x"})
	expect(t, w, http.StatusTooManyRequests, "rate_limited")
	if w.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	if w := f.do("POST", "/api/v1/player-reports", bob, map[string]any{"reason": "x"}); w.Code != http.StatusNoContent {
		t.Errorf("bob limited by ann: %d", w.Code)
	}
	now = now.Add(telemetryEvery)
	if w := f.do("POST", "/api/v1/player-reports", ann, map[string]any{"reason": "x"}); w.Code != http.StatusNoContent {
		t.Errorf("not refilled: %d", w.Code)
	}
}

// Play starts are rate limited per user: past the burst, 429 with
// Retry-After before anything is probed.
func TestPlayStartRateLimited(t *testing.T) {
	f := newFixture(t, 0)
	_, ann := f.user("ann", false)
	now := time.Unix(1_800_000_000, 0)
	f.svc.starts.now = func() time.Time { return now }
	f.svc.starts.burst = 2
	for range 2 {
		if w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": "nope:x"}); w.Code == http.StatusTooManyRequests {
			t.Fatalf("limited inside the burst: %s", w.Body.String())
		}
	}
	w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": "nope:x"})
	expect(t, w, http.StatusTooManyRequests, "rate_limited")
	now = now.Add(playStartEvery)
	if w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": "nope:x"}); w.Code == http.StatusTooManyRequests {
		t.Errorf("not refilled")
	}
}
