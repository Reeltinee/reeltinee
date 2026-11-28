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

// A Reeltinee engine play's summary is logged at INFO with its numbers, how it
// ended and the browser family; nonsense is refused, and loose fields that
// don't fit are left out.
func TestPlayerPlay(t *testing.T) {
	f := newFixture(t, 0)
	annID, ann := f.user("ann", false)
	ref := source.Ref{Source: "src", Item: "c1"}.String()
	post := func(body any, auth bool) *httptest.ResponseRecorder {
		t.Helper()
		b, _ := json.Marshal(body)
		r := httptest.NewRequest("POST", "/api/v1/player-plays", bytes.NewReader(b))
		if auth {
			r.Header.Set("Authorization", "Bearer "+ann)
		}
		r.Header.Set("User-Agent", iPhoneSafari)
		w := httptest.NewRecorder()
		f.api.ServeHTTP(w, r)
		return w
	}
	good := map[string]any{
		"decode": "live", "played_s": 1234.56, "stalled_s": 3.04, "stalls": 2, "longest_stall_s": 2.01,
		"loading": 1, "clock_rate": 0.98765, "ended_by": "stopped", "item": ref, "ticket": "abc123",
	}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for kk, vv := range good {
			m[kk] = vv
		}
		m[k] = v
		return m
	}

	if w := post(good, false); w.Code != http.StatusUnauthorized {
		t.Fatalf("without a sign-in: %d", w.Code)
	}
	expect(t, post(good, true), http.StatusNoContent, "")
	for _, bad := range []map[string]any{
		with("decode", "dvd"), with("ended_by", "bored"), with("played_s", -1), with("stalled_s", 1e9),
		with("stalls", -2), with("clock_rate", 1000),
	} {
		expect(t, post(bad, true), http.StatusBadRequest, "bad_request")
	}
	expect(t, post(with("ticket", "../x"), true), http.StatusNoContent, "")

	var lines []string
	for _, l := range strings.Split(f.logs.String(), "\n") {
		if strings.Contains(l, "the Reeltinee engine played") {
			lines = append(lines, l)
		}
	}
	if len(lines) != 2 {
		t.Fatalf("logged %d summaries, want 2:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for _, want := range []string{"level=INFO", "user=" + annID, "decode=live", "played_s=1234.6", "stalled_s=3",
		"stalls=2", "longest_stall_s=2", "loading=1", "clock_rate=0.988", "ended_by=stopped", "item=" + ref,
		"ticket=abc123", `browser="safari iphone"`} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("log line lacks %q: %s", want, lines[0])
		}
	}
	if strings.Contains(lines[1], "../x") {
		t.Errorf("a ticket that doesn't fit was logged: %s", lines[1])
	}
}
