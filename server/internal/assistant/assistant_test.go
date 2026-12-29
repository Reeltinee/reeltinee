package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/reeltinee/reeltinee/internal/assistant/assistanttest"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

// A stand-in for the API key, for the redaction test.
const testKey = "test-api-key-not-a-secret-7f3a9c"

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type harness struct {
	t    *testing.T
	st   *store.Store
	lib  *fixtureLibrary
	fake *assistanttest.Fake
	svc  *Service
	logs *syncBuf
	now  atomic.Pointer[time.Time]
}

func newHarness(t *testing.T, script func(n int, req assistanttest.Request) (*anthropic.Message, error)) *harness {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := &harness{t: t, st: st, lib: newFixtureLibrary(), fake: &assistanttest.Fake{Script: script}, logs: &syncBuf{}}
	start := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	h.now.Store(&start)
	h.svc = New(Options{Store: st, Log: slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Library: h.lib, Messages: h.fake, Key: testKey, CapUSD: 15, Dialog: true, Now: func() time.Time { return *h.now.Load() }})
	h.svc.who = func(r *http.Request) (string, string) {
		u := r.Header.Get("X-Test-User")
		if u == "" {
			u = "ada"
		}
		return u, u + "-profile"
	}
	return h
}

func (h *harness) setNow(t time.Time) { h.now.Store(&t) }

func (h *harness) ask(user string, body any) *httptest.ResponseRecorder {
	h.t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, "/api/v1/assistant", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	if user != "" {
		r.Header.Set("X-Test-User", user)
	}
	w := httptest.NewRecorder()
	h.svc.Handler().ServeHTTP(w, r)
	return w
}

func (h *harness) answer(user string, body any) Response {
	h.t.Helper()
	w := h.ask(user, body)
	if w.Code != http.StatusOK {
		h.t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var res Response
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		h.t.Fatal(err)
	}
	return res
}

func (h *harness) spent() (spent, held, calls int64) {
	h.t.Helper()
	err := h.st.R.QueryRow(`SELECT spent_nano, held_nano, calls FROM assistant_spend WHERE month = ?`, month(*h.now.Load())).Scan(&spent, &held, &calls)
	if err != nil {
		h.t.Fatal(err)
	}
	return
}

var smallUsage = assistanttest.Usage{Input: 300, Output: 80, CacheRead: 1200, CacheWrite: 0}

func use(id, name string, in map[string]any) *anthropic.Message {
	return assistanttest.Message("tool_use", smallUsage, assistanttest.ToolUse(id, name, in))
}

func replyWith(text string, actions ...map[string]any) *anthropic.Message {
	if actions == nil {
		actions = []map[string]any{}
	}
	return use("toolu_reply", toolReply, map[string]any{"text": text, "actions": actions})
}

func play(ref string, startMS int64) map[string]any {
	return map[string]any{"type": "play", "ref": ref, "start_ms": startMS}
}

func TestToolLoopSearchThenPlay(t *testing.T) {
	var h *harness
	h = newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		switch n {
		case 0:
			return use("toolu_1", toolSearch, map[string]any{"query": "WALL-E", "kind": "movie", "year": 0, "genre": ""}), nil
		case 1:
			res := req.ToolResults()["toolu_1"]
			if res.IsError || !strings.Contains(res.Text, `"ref":"m-walle"`) {
				t.Errorf("search result %+v", res)
			}
			return replyWith("That's WALL-E (2008).", play("m-walle", 0)), nil
		}
		t.Fatalf("call %d", n)
		return nil, nil
	})
	res := h.answer("", Request{Text: "that space film with the robot"})
	if res.Reply != "That's WALL-E (2008)." || len(res.Actions) != 1 || res.Conversation == "" {
		t.Fatalf("answer %+v", res)
	}
	a := res.Actions[0]
	if a.Type != "play" || a.Item.Ref != "m-walle" || a.Item.Kind != "movie" || a.Item.Title != "WALL-E" || a.StartMS != nil {
		t.Errorf("action %+v", a)
	}
	calls := h.fake.Calls()
	if len(calls) != 2 {
		t.Fatalf("%d model calls", len(calls))
	}
	// The request: the model, low effort, small output, strict tools, and
	// the cache breakpoints on the system prompt and the conversation.
	j := calls[0].JSON
	if j["model"] != Model || j["max_tokens"] != float64(MaxTokens) {
		t.Errorf("model %v max_tokens %v", j["model"], j["max_tokens"])
	}
	if oc, _ := j["output_config"].(map[string]any); oc["effort"] != "low" {
		t.Errorf("output_config %v", j["output_config"])
	}
	if j["cache_control"] == nil {
		t.Error("no top-level cache_control")
	}
	sys, _ := j["system"].([]any)
	if len(sys) != 1 || sys[0].(map[string]any)["cache_control"] == nil {
		t.Errorf("system %v", j["system"])
	}
	if _, ok := j["thinking"]; ok {
		t.Error("thinking set; Haiku 5.5's adaptive default is wanted")
	}
	tools, _ := j["tools"].([]any)
	if len(tools) != 5 {
		t.Errorf("%d tools", len(tools))
	}
	for _, tl := range tools {
		m := tl.(map[string]any)
		schema, _ := m["input_schema"].(map[string]any)
		if m["strict"] != true || schema["additionalProperties"] != false {
			t.Errorf("tool %v isn't strict", m["name"])
		}
	}
	// The same bytes before the conversation on every call, for the cache.
	a0, _ := json.Marshal([]any{calls[0].JSON["tools"], calls[0].JSON["system"]})
	a1, _ := json.Marshal([]any{calls[1].JSON["tools"], calls[1].JSON["system"]})
	if !bytes.Equal(a0, a1) {
		t.Error("tools and system prompt differ between calls")
	}
	spent, held, n := h.spent()
	if want := 2 * cost(Model, anthropic.Usage{InputTokens: 300, OutputTokens: 80, CacheReadInputTokens: 1200}); spent != want || held != 0 || n != 2 {
		t.Errorf("spent %d held %d calls %d, want %d, 0, 2", spent, held, n, want)
	}
}

func TestToolLoopEpisodeByOverview(t *testing.T) {
	h := newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		switch n {
		case 0:
			return use("toolu_1", toolSearch, map[string]any{"query": "Harbor Lights", "kind": "series", "year": 0, "genre": ""}), nil
		case 1:
			return use("toolu_2", toolEpisodes, map[string]any{"series": "s-harbor", "season": 0}), nil
		case 2:
			res := req.ToolResults()["toolu_2"]
			if !strings.Contains(res.Text, "sandcastle") || !strings.Contains(res.Text, `"ref":"s-harbor/s1e2"`) {
				t.Errorf("episodes %+v", res)
			}
			return replyWith("Harbor Lights, season 1 episode 2: The Beach Day.", play("s-harbor/s1e2", 0)), nil
		}
		return nil, errors.New("too many calls")
	})
	res := h.answer("", Request{Text: "the harbor lights episode where they go to the beach"})
	if len(res.Actions) != 1 {
		t.Fatalf("answer %+v", res)
	}
	it := res.Actions[0].Item
	if it.Ref != "s-harbor/s1e2" || it.Kind != "episode" || it.Season != 1 || it.Episode != 2 || it.Series != "s-harbor" {
		t.Errorf("item %+v", it)
	}
}

func TestToolLoopDialogStartsAtTheLine(t *testing.T) {
	h := newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		switch n {
		case 0:
			return use("toolu_1", toolDialog, map[string]any{"line": "bigger boat"}), nil
		case 1:
			if !strings.Contains(req.ToolResults()["toolu_1"].Text, `"start_ms":4210000`) {
				t.Errorf("dialog %+v", req.ToolResults())
			}
			return replyWith("That's Jaws.", play("m-jaws", 4210000)), nil
		}
		return nil, errors.New("too many calls")
	})
	res := h.answer("", Request{Text: `"you're gonna need a bigger boat"`})
	if len(res.Actions) != 1 || res.Actions[0].StartMS == nil || *res.Actions[0].StartMS != 4210000 {
		t.Fatalf("answer %+v", res)
	}
}

func TestDialogToolOnlyWhenOn(t *testing.T) {
	for _, on := range []bool{true, false} {
		n := 0
		for _, tl := range toolList(on) {
			if tl.OfTool.Name == toolDialog {
				n++
			}
		}
		if (n == 1) != on {
			t.Errorf("dialog %v: %d dialog tools", on, n)
		}
	}
}

func TestReplyKeepsOnlyRefsTheToolsReturned(t *testing.T) {
	h := newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		if n == 0 {
			return use("toolu_1", toolSearch, map[string]any{"query": "Harbor", "kind": "any", "year": 0, "genre": ""}), nil
		}
		return replyWith("Here you go.",
			play("m-made-up", 0), // never returned
			play("m-walle", 0),   // in the library, not returned
			play("s-harbor", 0),  // a series: opened instead
			map[string]any{"type": "delete", "ref": "s-harbor", "start_ms": 0}, // not an action
		), nil
	})
	res := h.answer("", Request{Text: "the hotel sitcom"})
	if len(res.Actions) != 1 || res.Actions[0].Type != "open" || res.Actions[0].Item.Ref != "s-harbor" {
		t.Fatalf("actions %+v", res.Actions)
	}
}

func TestToolLoopStopsAtSixCalls(t *testing.T) {
	h := newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		return use("toolu_"+string(rune('a'+n)), toolSearch, map[string]any{"query": "robot", "kind": "any", "year": 0, "genre": ""}), nil
	})
	res := h.answer("", Request{Text: "something with a robot"})
	if n := len(h.fake.Calls()); n != MaxCalls {
		t.Errorf("%d model calls, want %d", n, MaxCalls)
	}
	if res.Reply != replyOutOfTries || len(res.Actions) != 0 || res.Conversation != "" {
		t.Errorf("answer %+v", res)
	}
	if _, held, calls := h.spent(); held != 0 || calls != MaxCalls {
		t.Errorf("held %d calls %d", held, calls)
	}
}

func TestRefusalRunsNoTools(t *testing.T) {
	h := newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		return assistanttest.Message("refusal", smallUsage,
			assistanttest.ToolUse("toolu_1", toolSearch, map[string]any{"query": "x", "kind": "any", "year": 0, "genre": ""})), nil
	})
	res := h.answer("", Request{Text: "something"})
	if res.Reply != replyRefused || len(res.Actions) != 0 || res.Conversation != "" {
		t.Errorf("answer %+v", res)
	}
	if n := h.lib.calls.Load(); n != 0 {
		t.Errorf("%d library calls after a refusal", n)
	}
	if n := len(h.fake.Calls()); n != 1 {
		t.Errorf("%d model calls", n)
	}
}

func TestMaxTokensRunsNoTools(t *testing.T) {
	h := newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		return assistanttest.Message("max_tokens", smallUsage,
			assistanttest.ToolUse("toolu_1", toolSearch, map[string]any{"query": "x"})), nil
	})
	res := h.answer("", Request{Text: "something"})
	if res.Reply != replyTooLong || h.lib.calls.Load() != 0 || res.Conversation != "" {
		t.Errorf("answer %+v, %d library calls", res, h.lib.calls.Load())
	}
}

func TestTextAnswerAndFollowUp(t *testing.T) {
	h := newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		switch n {
		case 0:
			return assistanttest.Message("end_turn", smallUsage, assistanttest.Text("Do you mean a film or a series?")), nil
		case 1:
			// The earlier turn is resent, then the member's new words.
			msgs := req.JSON["messages"].([]any)
			if len(msgs) != 3 {
				t.Errorf("%d messages, want 3", len(msgs))
			}
			return use("toolu_1", toolSearch, map[string]any{"query": "WALL-E", "kind": "movie", "year": 0, "genre": ""}), nil
		case 2:
			return replyWith("WALL-E.", play("m-walle", 0)), nil
		case 3:
			// The reply's tool call gets its result before the new words.
			if res, ok := req.ToolResults()["toolu_reply"]; !ok || res.IsError {
				t.Errorf("no result for the reply: %v", req.ToolResults())
			}
			// m-walle, found in an earlier turn, may still be an action.
			return replyWith("Opening it.", map[string]any{"type": "open", "ref": "m-walle", "start_ms": 0}), nil
		}
		return nil, errors.New("too many calls")
	})
	first := h.answer("", Request{Text: "the robot one"})
	if first.Reply != "Do you mean a film or a series?" || first.Conversation == "" {
		t.Fatalf("first %+v", first)
	}
	second := h.answer("", Request{Text: "a film", Conversation: first.Conversation})
	if second.Conversation != first.Conversation || len(second.Actions) != 1 {
		t.Fatalf("second %+v", second)
	}
	third := h.answer("", Request{Text: "open its page instead", Conversation: second.Conversation})
	if len(third.Actions) != 1 || third.Actions[0].Type != "open" {
		t.Fatalf("third %+v", third)
	}
	// Someone else can't continue it: theirs starts afresh.
	h.fake.Script = func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		if msgs := req.JSON["messages"].([]any); len(msgs) != 1 {
			t.Errorf("another member's request carried %d messages", len(msgs))
		}
		return assistanttest.Message("end_turn", smallUsage, assistanttest.Text("Hello.")), nil
	}
	other := h.answer("sam", Request{Text: "hello", Conversation: third.Conversation})
	if other.Conversation == third.Conversation {
		t.Error("another member got the same conversation")
	}
}

func TestCapReachedMakesNoCall(t *testing.T) {
	h := newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		t.Error("the model was called")
		return nil, errors.New("no")
	})
	h.exec(`INSERT INTO assistant_spend (month, spent_nano) VALUES (?, ?)`, "2026-12", int64(15e9))
	res := h.answer("", Request{Text: "anything"})
	if res.Reply != Resting || !res.Resting || len(res.Actions) != 0 {
		t.Errorf("answer %+v", res)
	}
	st, err := h.svc.Status(context.Background())
	if err != nil || !st.Resting || st.SpentUSD != 15 || st.CapUSD != 15 || !st.On {
		t.Errorf("status %+v %v", st, err)
	}
}

func TestCapNearMakesNoCall(t *testing.T) {
	h := newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		t.Error("the model was called")
		return nil, errors.New("no")
	})
	// Below the cap, but not by a call's worst case (MaxTokens of output
	// alone is half a millidollar).
	h.exec(`INSERT INTO assistant_spend (month, spent_nano) VALUES (?, ?)`, "2026-12", int64(15e9)-1000)
	res := h.answer("", Request{Text: "anything"})
	if res.Reply != Resting || !res.Resting {
		t.Errorf("answer %+v", res)
	}
	if spent, held, _ := h.spent(); spent != int64(15e9)-1000 || held != 0 {
		t.Errorf("spent %d held %d", spent, held)
	}
}

func TestCapMidLoopStops(t *testing.T) {
	var h *harness
	h = newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		// The first call's cost brings the month to just under the cap.
		h.exec(`UPDATE assistant_spend SET spent_nano = ? WHERE month = ?`, int64(15e9)-int64(1e5), "2026-12")
		return use("toolu_1", toolSearch, map[string]any{"query": "WALL-E", "kind": "movie", "year": 0, "genre": ""}), nil
	})
	res := h.answer("", Request{Text: "the robot film"})
	if len(h.fake.Calls()) != 1 || res.Reply != Resting || res.Conversation != "" {
		t.Errorf("answer %+v after %d calls", res, len(h.fake.Calls()))
	}
}

func TestMonthRollover(t *testing.T) {
	h := newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		return assistanttest.Message("end_turn", smallUsage, assistanttest.Text("Hi.")), nil
	})
	h.setNow(time.Date(2026, 11, 30, 23, 59, 0, 0, time.UTC))
	h.exec(`INSERT INTO assistant_spend (month, spent_nano) VALUES (?, ?)`, "2026-11", int64(15e9))
	if res := h.answer("", Request{Text: "hello"}); !res.Resting {
		t.Fatalf("November %+v", res)
	}
	// A minute later, in UTC, it is December.
	h.setNow(time.Date(2026, 12, 1, 0, 0, 30, 0, time.UTC))
	if res := h.answer("", Request{Text: "hello"}); res.Resting || res.Reply != "Hi." {
		t.Fatalf("December %+v", res)
	}
	if spent, _, calls := h.spent(); spent == 0 || calls != 1 {
		t.Errorf("December spent %d calls %d", spent, calls)
	}
}

func TestHoldsAreConcurrencySafe(t *testing.T) {
	h := newHarness(t, nil)
	s := spend{st: h.st, capNano: 1000}
	now := *h.now.Load()
	var ok atomic.Int64
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			got, err := s.hold(context.Background(), now, 100)
			if err != nil {
				t.Error(err)
			}
			if got {
				ok.Add(1)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 10 {
		t.Errorf("%d holds of 100 fit a cap of 1000", ok.Load())
	}
	// Settled for less, they leave room again.
	for range 10 {
		if err := s.settle(context.Background(), now, month(now), 100, 10, anthropic.Usage{}, true); err != nil {
			t.Fatal(err)
		}
	}
	if spent, held, _ := h.spent(); spent != 100 || held != 0 {
		t.Errorf("spent %d held %d", spent, held)
	}
	// Holds a crashed server left are dropped once stale.
	if got, _ := s.hold(context.Background(), now, 800); !got {
		t.Fatal("no room after settling")
	}
	if got, _ := s.hold(context.Background(), now, 800); got {
		t.Fatal("past the cap")
	}
	if got, _ := s.hold(context.Background(), now.Add(staleHold+time.Second), 800); !got {
		t.Error("a stale hold kept the cap")
	}
}

func TestCutOffCallCountsItsWorstCase(t *testing.T) {
	h := newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		return nil, context.DeadlineExceeded
	})
	w := h.ask("", Request{Text: "anything"})
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status %d", w.Code)
	}
	if spent, held, _ := h.spent(); spent == 0 || held != 0 {
		t.Errorf("spent %d held %d: a cut-off call should count its worst case", spent, held)
	}
	// An error the API answered with costs nothing.
	h2 := newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		return nil, &anthropic.Error{StatusCode: 529}
	})
	if w := h2.ask("", Request{Text: "anything"}); w.Code != http.StatusBadGateway {
		t.Fatalf("status %d", w.Code)
	}
	if spent, held, _ := h2.spent(); spent != 0 || held != 0 {
		t.Errorf("spent %d held %d after an API error", spent, held)
	}
}

func TestMemberLimits(t *testing.T) {
	h := newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		return assistanttest.Message("end_turn", smallUsage, assistanttest.Text("Hi.")), nil
	})
	start := *h.now.Load()
	for i := range RequestsPerHour {
		if w := h.ask("ada", Request{Text: "hi"}); w.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i+1, w.Code)
		}
	}
	w := h.ask("ada", Request{Text: "hi"})
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("over the hour's limit: %d %q", w.Code, w.Header().Get("Retry-After"))
	}
	// Someone else isn't limited by Ada's asking.
	if w := h.ask("sam", Request{Text: "hi"}); w.Code != http.StatusOK {
		t.Fatalf("another member: %d", w.Code)
	}
	// An hour on, the hour's limit is back; the day's stops at RequestsPerDay.
	asked := RequestsPerHour
	for hour := 1; asked < RequestsPerDay; hour++ {
		h.setNow(start.Add(time.Duration(hour)*time.Hour + time.Minute))
		for range RequestsPerHour {
			if asked == RequestsPerDay {
				break
			}
			if w := h.ask("ada", Request{Text: "hi"}); w.Code != http.StatusOK {
				t.Fatalf("hour %d, request %d: %d", hour, asked+1, w.Code)
			}
			asked++
		}
	}
	h.setNow(start.Add(10 * time.Hour))
	if w := h.ask("ada", Request{Text: "hi"}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("over the day's limit: %d", w.Code)
	}
	h.setNow(start.Add(24*time.Hour + time.Minute))
	if w := h.ask("ada", Request{Text: "hi"}); w.Code != http.StatusOK {
		t.Fatalf("a day on: %d", w.Code)
	}
}

func TestKeyNeverLoggedOrAnswered(t *testing.T) {
	h := newHarness(t, func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		return nil, errors.New("connection to api.anthropic.com failed with key " + testKey)
	})
	w := h.ask("", Request{Text: "anything"})
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status %d", w.Code)
	}
	if strings.Contains(w.Body.String(), testKey) || strings.Contains(h.logs.String(), testKey) {
		t.Fatal("the key was answered or logged")
	}
	if !strings.Contains(h.logs.String(), "[redacted]") {
		t.Errorf("logs %q", h.logs.String())
	}
}

func TestOffAndInputChecks(t *testing.T) {
	h := newHarness(t, nil)
	off := New(Options{Store: h.st, Library: h.lib, CapUSD: 15})
	r := httptest.NewRequest(http.MethodPost, "/api/v1/assistant", strings.NewReader(`{"text":"hi"}`))
	w := httptest.NewRecorder()
	off.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "assistant_off") {
		t.Errorf("off: %d %s", w.Code, w.Body.String())
	}
	if off.On() {
		t.Error("on without a client")
	}
	for _, text := range []string{"", "   ", strings.Repeat("a", MaxText+1)} {
		if w := h.ask("", Request{Text: text}); w.Code != http.StatusBadRequest {
			t.Errorf("text of %d characters: %d", len(text), w.Code)
		}
	}
	if w := h.ask("", Request{Text: strings.Repeat("é", MaxText)}); w.Code == http.StatusBadRequest {
		t.Error("MaxText characters refused")
	}
}

func TestCapability(t *testing.T) {
	h := newHarness(t, nil)
	for _, on := range []bool{true, false} {
		api := httpapi.New(h.st, slog.New(slog.DiscardHandler), "test")
		svc := h.svc
		if !on {
			svc = New(Options{Store: h.st, Library: h.lib, CapUSD: 15})
		}
		svc.Register(api, passGuard{})
		w := httptest.NewRecorder()
		api.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/server", nil))
		var info httpapi.ServerInfo
		json.Unmarshal(w.Body.Bytes(), &info)
		has := false
		for _, c := range info.Capabilities {
			has = has || c == Capability
		}
		if has != on {
			t.Errorf("on %v: capabilities %v", on, info.Capabilities)
		}
	}
}

type passGuard struct{}

func (passGuard) RequireUser(h http.Handler) http.Handler { return h }

func TestCost(t *testing.T) {
	u := anthropic.Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000}
	// $0.10 + $0.50 per million at Haiku's short-prompt prices.
	if got := cost(Model, anthropic.Usage{InputTokens: 50_000, OutputTokens: 1_000_000}); got != 50_000*100+500_000_000 {
		t.Errorf("short prompt %d", got)
	}
	// Over 100K prompt tokens: $0.50 / $2.50.
	if got := cost(Model, u); got != 500_000_000+2_500_000_000 {
		t.Errorf("long prompt %d", got)
	}
	// Cache reads 0.1x, writes 1.25x.
	if got := cost(Model, anthropic.Usage{CacheReadInputTokens: 10_000, CacheCreationInputTokens: 10_000}); got != 10_000*10+10_000*125 {
		t.Errorf("cache %d", got)
	}
	if worstCase("another-model", 100, 100) < 1<<60 {
		t.Error("an unknown model's worst case should never fit")
	}
}

func (h *harness) exec(q string, args ...any) {
	h.t.Helper()
	if _, err := h.st.W.Exec(q, args...); err != nil {
		h.t.Fatalf("%s: %v", q, err)
	}
}
