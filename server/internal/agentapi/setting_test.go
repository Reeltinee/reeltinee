package agentapi

import (
	"context"
	"encoding/json"
	"testing"
)

func TestEnabledFromEnv(t *testing.T) {
	tok := []EnvToken{{Name: "Robin"}}
	for _, c := range []struct {
		env    []string
		tokens []EnvToken
		want   bool
		err    bool
	}{
		{nil, nil, false, false},
		{nil, tok, true, false},
		{[]string{"REELTINEE_AGENTS=true"}, nil, true, false},
		{[]string{"REELTINEE_AGENTS=false"}, tok, false, false},
		{[]string{"REELTINEE_AGENTS="}, tok, true, false},
		{[]string{"REELTINEE_AGENTS=maybe"}, nil, false, true},
	} {
		got, err := EnabledFromEnv(c.env, c.tokens)
		if (err != nil) != c.err || got != c.want {
			t.Errorf("%v with %d tokens: %v, %v", c.env, len(c.tokens), got, err)
		}
	}
}

// Off, every token is refused; an admin turns agents on and
// off, the choice is kept, and null goes back to the environment's.
func TestAgentsSetting(t *testing.T) {
	e, _ := standard(t)
	e.user("root", true)
	root, ana := e.login("root"), e.login("ana")
	setting := func(body any) Setting {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "PUT"
		}
		w := e.do(method, "/api/v1/admin/settings/agents", root, body)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body)
		}
		var s Setting
		json.Unmarshal(w.Body.Bytes(), &s)
		return s
	}
	if w := e.do("GET", "/api/v1/admin/settings/agents", ana, nil); w.Code != 403 {
		t.Errorf("member: %d", w.Code)
	}
	if got := setting(nil); got != (Setting{Enabled: true, Default: true}) {
		t.Errorf("default: %+v", got)
	}
	if got := setting(map[string]any{"enabled": false}); got != (Setting{Enabled: false, Default: true, Overridden: true}) {
		t.Errorf("off: %+v", got)
	}
	w := e.do("POST", "/api/v1/agent/mcp", anaToken, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	if w.Code != 404 || !json.Valid(w.Body.Bytes()) {
		t.Errorf("off, mcp: %d %s", w.Code, w.Body)
	}
	// Tokens can still be listed while off.
	if w := e.do("GET", "/api/v1/admin/agents", root, nil); w.Code != 200 {
		t.Errorf("off, list: %d", w.Code)
	}
	// The choice is kept across a restart.
	again := New(Options{Store: e.st, Enabled: true})
	if err := again.LoadSetting(context.Background()); err != nil || again.Enabled() {
		t.Errorf("after a restart: %v, %v", again.Enabled(), err)
	}
	if w := e.do("PUT", "/api/v1/admin/settings/agents", root, map[string]any{"enabled": "yes"}); w.Code != 400 {
		t.Errorf("bad value: %d", w.Code)
	}
	if got := setting(map[string]any{"enabled": nil}); got != (Setting{Enabled: true, Default: true}) {
		t.Errorf("reset: %+v", got)
	}
	if _, errText := e.tool(anaToken, "whats_on", nil); errText != "" {
		t.Errorf("back on: %s", errText)
	}
	// Off by default with no environment tokens.
	off := New(Options{Store: e.st})
	if err := off.LoadSetting(context.Background()); err != nil || off.Enabled() {
		t.Errorf("no tokens: %v, %v", off.Enabled(), err)
	}
}
