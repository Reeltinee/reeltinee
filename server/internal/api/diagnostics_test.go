package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSendLogAndAdminReads(t *testing.T) {
	e := newEnv(t)
	_, admin := e.user("admin", true)
	memberID, member := e.user("ana", false)

	w := e.do("POST", "/api/v1/diagnostics/logs", member, LogSend{Platform: "web", Device: "Chrome (web)", AppVersion: "1.17.1",
		Note: "buffering", Log: "setup: fine\nGET https://ana:hunter2@tv.example.com/api/v1/playback/x/seg1.ts?sig=abc123def\n" +
			"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1MSJ9.c2lnbmF0dXJl\n{\"password\":\"hunter2\",\"user\":\"ana\"}\n"})
	expect(t, w, http.StatusCreated, "")
	sent := decode[LogSent](t, w)
	if len(sent.Code) != 9 || sent.Code[4] != '-' {
		t.Fatalf("code %q, want XXXX-XXXX", sent.Code)
	}
	if d := sent.ExpiresAt.Sub(sent.CreatedAt); d != DefaultLogKeep {
		t.Fatalf("kept %v, want %v", d, DefaultLogKeep)
	}

	// A member can't read logs.
	expect(t, e.do("GET", "/api/v1/admin/diagnostics/logs", member, nil), http.StatusForbidden, "")

	w = e.do("GET", "/api/v1/admin/diagnostics/logs", admin, nil)
	expect(t, w, http.StatusOK, "")
	list := decode[struct{ Logs []SentLog }](t, w).Logs
	if len(list) != 1 || list[0].Code != sent.Code || list[0].UserID != memberID || list[0].Username != "ana" ||
		list[0].Device != "Chrome (web)" || list[0].AppVersion != "1.17.1" || list[0].Platform != "web" || list[0].Body != nil {
		t.Fatalf("list %+v", list)
	}
	// Found by its code however it is typed.
	w = e.do("GET", "/api/v1/admin/diagnostics/logs?code="+strings.ToLower(strings.ReplaceAll(sent.Code, "-", "")), admin, nil)
	if got := decode[struct{ Logs []SentLog }](t, w).Logs; len(got) != 1 {
		t.Fatalf("by code: %d logs", len(got))
	}

	w = e.do("GET", "/api/v1/admin/diagnostics/logs/"+sent.Code, admin, nil)
	expect(t, w, http.StatusOK, "")
	got := decode[SentLog](t, w)
	if got.Body == nil || !strings.Contains(*got.Body, "setup: fine") {
		t.Fatalf("body %v", got.Body)
	}
	for _, secret := range []string{"hunter2", "abc123def", "eyJhbGciOiJIUzI1NiJ9", "c2lnbmF0dXJl"} {
		if strings.Contains(*got.Body, secret) {
			t.Errorf("stored log keeps %q:\n%s", secret, *got.Body)
		}
	}

	w = e.do("GET", "/api/v1/admin/diagnostics/logs/"+sent.ID+"/download", admin, nil)
	expect(t, w, http.StatusOK, "")
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("Content-Type %q", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") {
		t.Fatalf("Content-Disposition %q", cd)
	}
	for _, want := range []string{"Reeltinee log " + sent.Code, "Member: ana", "App: web 1.17.1", "Note: buffering", "setup: fine"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("download lacks %q:\n%s", want, w.Body.String())
		}
	}

	expect(t, e.do("DELETE", "/api/v1/admin/diagnostics/logs/"+sent.ID, admin, nil), http.StatusNoContent, "")
	expect(t, e.do("GET", "/api/v1/admin/diagnostics/logs/"+sent.ID, admin, nil), http.StatusNotFound, "")
}

func TestSendLogRefuses(t *testing.T) {
	e := newEnv(t)
	_, member := e.user("ana", false)
	expect(t, e.do("POST", "/api/v1/diagnostics/logs", "", LogSend{Platform: "web", Log: "x"}), http.StatusUnauthorized, "")
	expect(t, e.do("POST", "/api/v1/diagnostics/logs", member, LogSend{Platform: "windows", Log: "x"}), http.StatusBadRequest, "bad_request")
	expect(t, e.do("POST", "/api/v1/diagnostics/logs", member, LogSend{Platform: "ios", Log: "  "}), http.StatusBadRequest, "bad_request")
	expect(t, e.do("POST", "/api/v1/diagnostics/logs", member, LogSend{Platform: "ios", Log: strings.Repeat("x", maxLogBytes+1)}),
		http.StatusRequestEntityTooLarge, "too_large")
	if n := e.count(`SELECT COUNT(*) FROM diagnostic_logs`); n != 0 {
		t.Fatalf("%d logs kept from refused sends", n)
	}
}

func TestSendLogRateLimitAndRetention(t *testing.T) {
	e := newEnvWith(t, func(o *Options) { o.LogKeep = time.Hour })
	_, member := e.user("ana", false)
	_, other := e.user("bea", false)
	for range logBurst {
		expect(t, e.do("POST", "/api/v1/diagnostics/logs", member, LogSend{Platform: "tvos", Log: "x"}), http.StatusCreated, "")
	}
	w := e.do("POST", "/api/v1/diagnostics/logs", member, LogSend{Platform: "tvos", Log: "x"})
	expect(t, w, http.StatusTooManyRequests, "rate_limited")
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
	// Another member has their own allowance.
	expect(t, e.do("POST", "/api/v1/diagnostics/logs", other, LogSend{Platform: "android", Log: "x"}), http.StatusCreated, "")

	// Expired logs are neither listed nor kept.
	e.exec(`UPDATE diagnostic_logs SET expires_at = ? WHERE platform = 'tvos'`, time.Now().Add(-time.Minute).Unix())
	_, admin := e.user("admin", true)
	if got := decode[struct{ Logs []SentLog }](t, e.do("GET", "/api/v1/admin/diagnostics/logs", admin, nil)).Logs; len(got) != 1 {
		t.Fatalf("%d logs listed, want 1", len(got))
	}
	e.svc.forgetLogs(context.Background())
	if n := e.count(`SELECT COUNT(*) FROM diagnostic_logs`); n != 1 {
		t.Fatalf("%d logs kept, want 1", n)
	}
}

func TestSendLogKeepsNewestPerUser(t *testing.T) {
	e := newEnv(t)
	uid, member := e.user("ana", false)
	e.svc.logSends.burst = 1000
	for range logsPerUser + 5 {
		expect(t, e.do("POST", "/api/v1/diagnostics/logs", member, LogSend{Platform: "web", Log: "x"}), http.StatusCreated, "")
	}
	if n := e.count(`SELECT COUNT(*) FROM diagnostic_logs WHERE user_id = ?`, uid); n != logsPerUser {
		t.Fatalf("%d logs kept, want %d", n, logsPerUser)
	}
}

func TestRedactLog(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Authorization: Bearer abcdefgh12345678", "Authorization: [redacted]"},
		{"bearer abcdefgh12345678 then", "bearer [redacted] then"},
		{`{"password":"p@ss w0rd","user":"ana"}`, `{"password":"[redacted]","user":"ana"}`},
		{"refresh_token=abc123&x=1", "refresh_token=[redacted]&x=1"},
		{"api_key: 'k-123'", "api_key: '[redacted]'"},
		{"token eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1In0.sig-nature_", "token [redacted]"},
		{"agent kag_" + strings.Repeat("A", 43), "agent [redacted]"},
		{"Cookie: reeltinee_access=abc; other=1", "Cookie: [redacted]"},
		{"X-Emby-Token: 0123456789abcdef", "X-Emby-Token: [redacted]"},
		{"http://bob:secret@host.example/live/bob/secret/1.ts", "http://…@host.example/live/…/…/1.ts"},
		{"https://tv.example.com/api/v1/items/x?sig=abc&exp=1", "https://tv.example.com/api/v1/items/x?…"},
		// Ordinary lines are left alone.
		{"signal: aborted; tokens left 3", "signal: aborted; tokens left 3"},
		{"key: ArrowDown pressed", "key: ArrowDown pressed"},
	} {
		if got := redactLog(c.in); got != c.want {
			t.Errorf("redactLog(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}
