//go:build unix

package api

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/id"
)

// agentToken gives userID an agent token (as an admin would) and returns it.
func (x *dvrFixture) agentToken(userID string, record bool) string {
	x.t.Helper()
	b := make([]byte, 32)
	rand.Read(b)
	tok := "kag_" + base64.RawURLEncoding.EncodeToString(b)
	h := sha256.Sum256([]byte(tok))
	x.exec(`INSERT INTO agent_tokens (id, name, user_id, hash, can_record, source, created_at) VALUES (?, 'Robin', ?, ?, ?, 'app', ?)`,
		id.New(), userID, h[:], record, time.Now().Unix())
	return tok
}

// agentTool calls an agent tool; its structured result, or its error text.
func (x *dvrFixture) agentTool(tok, name string, args map[string]any) (map[string]any, string) {
	x.t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	r := httptest.NewRequest("POST", "/api/v1/agent/mcp", bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	x.api.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		x.t.Fatalf("%s: %d %s", name, w.Code, w.Body)
	}
	var out struct {
		Result struct {
			IsError bool             `json:"isError"`
			Content []map[string]any `json:"content"`
			Data    map[string]any   `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		x.t.Fatal(err)
	}
	if out.Result.IsError {
		return nil, out.Result.Content[0]["text"].(string)
	}
	return out.Result.Data, ""
}

// An agent acts as its member through the real library: it sees their
// guide, records in their name within the DVR's rules, cancels only what
// they may, and never deletes a finished recording.
func TestAgentUsesTheLibraryAsItsMember(t *testing.T) {
	x := newDVRFixture(t)
	ann := x.agentToken(x.annID, true)

	on, errText := x.agentTool(ann, "whats_on", map[string]any{"query": "news"})
	if errText != "" {
		t.Fatal(errText)
	}
	chans := on["channels"].([]any)
	if len(chans) != 1 {
		t.Fatalf("%v", on)
	}
	news := chans[0].(map[string]any)
	if news["ref"] != x.news.String() || news["now"].(map[string]any)["title"] != "Now Show" || news["recordable"] != true {
		t.Fatalf("%v", news)
	}

	g, _ := x.agentTool(ann, "guide", map[string]any{"channel": "News", "query": "Evening", "from": x.now.Format(time.RFC3339), "hours": 3})
	progs := g["channels"].([]any)[0].(map[string]any)["programmes"].([]any)
	start := progs[0].(map[string]any)["start"].(string)

	rec, errText := x.agentTool(ann, "record", map[string]any{"channel": x.news.String(), "start": start})
	if errText != "" {
		t.Fatal(errText)
	}
	r := rec["recording"].(map[string]any)
	if r["state"] != "scheduled" || r["mine"] != true {
		t.Fatalf("%v", rec)
	}
	// It is Ann's recording, as Ann's own app sees it.
	if mine := x.list(x.ann, "scheduled"); len(mine) != 1 || !mine[0].Mine || mine[0].ID != r["id"] {
		t.Fatalf("%+v", mine)
	}
	// Bob's recording isn't Ann's to cancel.
	bobs := x.record(x.bob, x.sports, x.game, nil).Recording
	if _, errText := x.agentTool(ann, "cancel_recording", map[string]any{"id": bobs.ID}); errText == "" {
		t.Fatal("cancelled someone else's recording")
	}
	if _, errText := x.agentTool(ann, "cancel_recording", map[string]any{"id": r["id"]}); errText != "" {
		t.Fatal(errText)
	}
	if left := x.list(x.ann, "scheduled"); len(left) != 1 || left[0].ID != bobs.ID {
		t.Fatalf("%+v", left)
	}
	// One already recording is never stopped (that would delete what's
	// written): neither by the agent nor through ?only=scheduled.
	running := x.record(x.ann, x.news, x.onNow, nil).Recording
	if _, errText := x.agentTool(ann, "cancel_recording", map[string]any{"id": running.ID}); errText == "" {
		t.Fatal("cancelled a running recording")
	}
	if w := x.do("DELETE", "/api/v1/recordings/"+running.ID+"?only=scheduled", x.ann, nil); w.Code != http.StatusConflict {
		t.Fatalf("only=scheduled on a running recording: %d %s", w.Code, w.Body)
	}
	if n := len(x.list(x.ann, "scheduled")); n != 2 {
		t.Fatalf("%d left", n)
	}
	// A read-only token may not record.
	readOnly := x.agentToken(x.rootID, false)
	if _, errText := x.agentTool(readOnly, "record", map[string]any{"channel": x.news.String(), "start": start}); !strings.Contains(errText, "may not") {
		t.Fatalf("%q", errText)
	}
}
