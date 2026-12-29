//go:build unix

package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/reeltinee/reeltinee/internal/assistant"
	"github.com/reeltinee/reeltinee/internal/assistant/assistanttest"
	"github.com/reeltinee/reeltinee/internal/auth"
)

// The assistant's tools read the library as the member asking, through the
// same routes and checks as their app: a kids profile (or a login a kids
// group limits) can't find, list or be offered what it couldn't browse.
func TestAssistantFindsOnlyWhatTheMemberMaySee(t *testing.T) {
	e := newKidsEnv(t)
	_, adultHH := e.profileOf(e.adultID)
	kidsProfile := e.profileSession(e.adultID, e.kidsProfile(adultHH, "June",
		auth.KidsLimits{MaxAge: 10, AllowUnrated: false, LiveCategories: []string{"Kids TV"}}))

	type run struct {
		search, episodes string
		episodesErr      bool
	}
	var mu sync.Mutex
	var got run
	fake := &assistanttest.Fake{Script: func(n int, req assistanttest.Request) (*anthropic.Message, error) {
		u := assistanttest.Usage{Input: 200, Output: 40}
		switch n % 3 {
		case 0:
			return assistanttest.Message("tool_use", u, assistanttest.ToolUse("toolu_1", "search_titles",
				map[string]any{"query": "Grim", "kind": "any", "year": 0, "genre": ""})), nil
		case 1:
			mu.Lock()
			got.search = req.ToolResults()["toolu_1"].Text
			mu.Unlock()
			return assistanttest.Message("tool_use", u, assistanttest.ToolUse("toolu_2", "list_episodes",
				map[string]any{"series": e.dark.String(), "season": 0})), nil
		default:
			r := req.ToolResults()["toolu_2"]
			mu.Lock()
			got.episodes, got.episodesErr = r.Text, r.IsError
			mu.Unlock()
			return assistanttest.Message("tool_use", u, assistanttest.ToolUse("toolu_3", "reply", map[string]any{
				"text": "Here.", "actions": []any{
					map[string]any{"type": "play", "ref": e.grim.String(), "start_ms": 0},
					map[string]any{"type": "play", "ref": e.darkEp1.String(), "start_ms": 0},
				}})), nil
		}
	}}
	svc := assistant.New(assistant.Options{Store: e.st, Library: e.api, Messages: fake, CapUSD: 15})
	h := e.authn.RequireUser(svc.Handler())
	ask := func(tok string) (assistant.Response, run) {
		t.Helper()
		got = run{}
		b, _ := json.Marshal(assistant.Request{Text: "that grim film"})
		r := httptest.NewRequest(http.MethodPost, "/api/v1/assistant", bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		var res assistant.Response
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		return res, got
	}

	// The adult finds the R-rated film and the TV-MA series' episodes, and
	// both may be played.
	res, r := ask(e.adult)
	if !strings.Contains(r.search, e.grim.String()) || r.episodesErr || !strings.Contains(r.episodes, e.darkEp1.String()) {
		t.Fatalf("adult's tools: %+v", r)
	}
	if len(res.Actions) != 2 {
		t.Fatalf("adult's actions %+v", res.Actions)
	}

	// A login limited by a kids group (profiles off), and a kids profile
	// (profiles on): neither finds them, nor is offered them.
	for name, tok := range map[string]string{"kids group": e.kid, "kids profile": kidsProfile} {
		e.svc.profiles = name == "kids profile"
		res, r := ask(tok)
		if strings.Contains(r.search, e.grim.String()) || strings.Contains(r.search, "Grim") {
			t.Errorf("%s: search found %s", name, r.search)
		}
		if !r.episodesErr || strings.Contains(r.episodes, e.darkEp1.String()) {
			t.Errorf("%s: episodes %q (error %v)", name, r.episodes, r.episodesErr)
		}
		if len(res.Actions) != 0 {
			t.Errorf("%s: offered %+v", name, res.Actions)
		}
	}
	e.svc.profiles = false
}

// The admin's Server page shows the assistant's month: off here.
func TestAssistantStatusOnServerPage(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	w := e.do("GET", "/api/v1/admin/server", root, nil)
	expect(t, w, http.StatusOK, "")
	var o struct {
		Assistant *assistant.Status `json:"assistant"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &o); err != nil || o.Assistant == nil || o.Assistant.On {
		t.Fatalf("assistant %+v %v", o.Assistant, err)
	}
	// The route is there, and says it is off.
	_, ada := e.user("ada", false)
	expect(t, e.do("POST", "/api/v1/assistant", ada, map[string]any{"text": "hi"}), http.StatusNotFound, "assistant_off")
}
