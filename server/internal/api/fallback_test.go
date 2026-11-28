package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

const iPhoneSafari = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1"

// A fallback is logged at INFO with its reason, item, ticket, decode path
// and browser, without URLs, and admins see the last ones.
func TestPlayerFallback(t *testing.T) {
	f := newFixture(t, 0)
	f.svc.telemetry.burst = 1000 // this test posts more than a user may
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	ref := source.Ref{Source: "src", Item: "atlanta-s1e1"}.String()
	post := func(body any, ua string) *httptest.ResponseRecorder {
		t.Helper()
		b, _ := json.Marshal(body)
		r := httptest.NewRequest("POST", "/api/v1/player-fallbacks", bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer "+ann)
		r.Header.Set("User-Agent", ua)
		w := httptest.NewRecorder()
		f.api.ServeHTTP(w, r)
		return w
	}

	expect(t, post(map[string]any{"reason": ""}, iPhoneSafari), http.StatusBadRequest, "bad_request")
	expect(t, post(map[string]any{"reason": "It Failed!"}, iPhoneSafari), http.StatusBadRequest, "bad_request")
	w := post(map[string]any{
		"reason": "start_failed", "item": ref, "ticket": "abc123", "decode": "file", "at_start": true,
		"detail": "TypeError: Load failed ← https://reeltinee.example/api/v1/playback/abc123/file?exp=1&sig=SECRETSIG\n(again sig=SECRETSIG)",
	}, iPhoneSafari)
	expect(t, w, http.StatusNoContent, "")
	// Fields that don't fit are dropped, not refused.
	expect(t, post(map[string]any{"reason": "kept_loading", "item": "not a ref!", "ticket": "../x", "decode": "Bad Path"}, "curl/8"),
		http.StatusNoContent, "")

	logs := f.logs.String()
	var line string
	for _, l := range strings.Split(logs, "\n") {
		if strings.Contains(l, "fell back") && strings.Contains(l, "start_failed") {
			line = l
		}
	}
	for _, want := range []string{"level=INFO", "user=" + annID, "item=" + ref, "ticket=abc123", "decode=file", "at_start=true",
		`browser="safari iphone"`, "TypeError: Load failed"} {
		if !strings.Contains(line, want) {
			t.Errorf("log line lacks %q: %s", want, line)
		}
	}
	if strings.Contains(logs, "SECRETSIG") || strings.Contains(logs, "reeltinee.example") {
		t.Errorf("a URL or signature reached the logs:\n%s", logs)
	}

	expect(t, f.do("GET", "/api/v1/admin/player-fallbacks", ann, nil), http.StatusForbidden, "")
	w = f.do("GET", "/api/v1/admin/player-fallbacks", admin, nil)
	expect(t, w, http.StatusOK, "")
	var got struct {
		Total     int             `json:"total"`
		Fallbacks []FallbackEntry `json:"fallbacks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Total != 2 || len(got.Fallbacks) != 2 {
		t.Fatalf("%+v", got)
	}
	newest, first := got.Fallbacks[0], got.Fallbacks[1]
	if newest.Reason != "kept_loading" || newest.Item != "" || newest.Ticket != "" || newest.Decode != "" || newest.Browser != "other" {
		t.Errorf("newest %+v", newest)
	}
	if first.Reason != "start_failed" || first.Item != ref || first.UserID != annID || first.Browser != "safari iphone" ||
		strings.Contains(first.Detail, "SECRETSIG") || !first.AtStart {
		t.Errorf("first %+v", first)
	}

	// Only the last fallbacksKept are kept; the total counts them all.
	for range fallbacksKept {
		post(map[string]any{"reason": "failed"}, iPhoneSafari)
	}
	if n, total := len(f.svc.fallbacks.list), f.svc.fallbacks.total; n != fallbacksKept || total != fallbacksKept+2 {
		t.Errorf("%d kept, total %d", n, total)
	}
}

func TestBrowserFamily(t *testing.T) {
	for ua, want := range map[string]string{
		iPhoneSafari: "safari iphone",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36":                  "chrome mac",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/131.0 Mobile/15E148 Safari/604.1": "chrome iphone",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0":          "edge windows",
		"Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0":                                                                 "firefox linux",
		"Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36":                           "chrome android",
		"": "other",
	} {
		if got := browserFamily(ua); got != want {
			t.Errorf("%q: %q, want %q", ua, got, want)
		}
	}
}
