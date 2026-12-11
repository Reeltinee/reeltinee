package agentapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// Agents are off by default: with the
// setting off, POST /api/v1/agent/mcp answers 404 agents_off to every
// token, and the admin routes still list, make and revoke tokens. The
// environment's default is REELTINEE_AGENTS; without it, agents are on only
// when the environment provisions a token (REELTINEE_AGENT_TOKEN_<NAME>),
// which is an opt-in of its own. An admin's choice (PUT
// /api/v1/admin/settings/agents) is kept in the settings table under
// settingKey and wins over the environment's until it is reset (null).

// settingKey is the settings row holding an admin's choice.
const settingKey = "agents"

// EnabledFromEnv is the environment's default for the agents setting:
// REELTINEE_AGENTS (true or false) if set, else whether tokens (FromEnv) has
// any. env is os.Environ's form.
func EnabledFromEnv(env []string, tokens []EnvToken) (bool, error) {
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k != "REELTINEE_AGENTS" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "":
		case "true", "1", "yes":
			return true, nil
		case "false", "0", "no":
			return false, nil
		default:
			return false, errors.New("REELTINEE_AGENTS: true or false")
		}
	}
	return len(tokens) > 0, nil
}

// Setting is GET and PUT /api/v1/admin/settings/agents's answer: whether
// agents may use the server, the environment's default, and whether an
// admin's choice overrides it.
type Setting struct {
	Enabled    bool `json:"enabled"`
	Default    bool `json:"default"`
	Overridden bool `json:"overridden"`
}

// stored is the admin's choice, or nil.
func (s *Service) stored(ctx context.Context) (*bool, error) {
	var raw string
	err := s.st.R.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, settingKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var v struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		s.log.Warn("stored agents setting unreadable; using the environment's", "err", err)
		return nil, nil
	}
	return v.Enabled, nil
}

// LoadSetting puts an admin's stored choice in force and logs the result.
// Call it once, before serving.
func (s *Service) LoadSetting(ctx context.Context) error {
	s.settingMu.Lock()
	defer s.settingMu.Unlock()
	o, err := s.stored(ctx)
	if err != nil {
		return err
	}
	on := s.def
	if o != nil {
		on = *o
	}
	s.on.Store(on)
	s.log.Info("agents", "enabled", on, "default", s.def, "overridden", o != nil)
	return nil
}

// ReloadSetting puts the stored setting in force again, for a change
// another server sharing the database made, logging it if it changed here.
func (s *Service) ReloadSetting(ctx context.Context) error {
	s.settingMu.Lock()
	defer s.settingMu.Unlock()
	o, err := s.stored(ctx)
	if err != nil {
		return err
	}
	on := s.def
	if o != nil {
		on = *o
	}
	if s.on.Swap(on) != on {
		s.log.Info("agents setting changed on another server", "enabled", on, "overridden", o != nil)
	}
	return nil
}

// Enabled says whether agents may use the server now.
func (s *Service) Enabled() bool { return s.on.Load() }

func (s *Service) setting(ctx context.Context) (Setting, error) {
	o, err := s.stored(ctx)
	if err != nil {
		return Setting{}, err
	}
	return Setting{Enabled: s.on.Load(), Default: s.def, Overridden: o != nil}, nil
}

func (s *Service) getSetting(w http.ResponseWriter, r *http.Request) {
	out, err := s.setting(r.Context())
	if err != nil {
		s.internal(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// putSetting is PUT /api/v1/admin/settings/agents: {"enabled": true or
// false}, or null to go back to the environment's default.
func (s *Service) putSetting(w http.ResponseWriter, r *http.Request) {
	var req map[string]json.RawMessage
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	raw, ok := req["enabled"]
	if !ok || len(req) != 1 {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "send {\"enabled\": true, false or null}")
		return
	}
	var v *bool
	if err := json.Unmarshal(raw, &v); err != nil {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "enabled must be true, false or null")
		return
	}
	s.settingMu.Lock()
	defer s.settingMu.Unlock()
	var err error
	if v == nil {
		_, err = s.st.W.ExecContext(r.Context(), `DELETE FROM settings WHERE key = ?`, settingKey)
	} else {
		b, _ := json.Marshal(map[string]bool{"enabled": *v})
		_, err = s.st.W.ExecContext(r.Context(), `INSERT INTO settings (key, value) VALUES (?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, settingKey, string(b))
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	on := s.def
	if v != nil {
		on = *v
	}
	s.on.Store(on)
	if s.changed != nil {
		s.changed()
	}
	s.log.Info("agents setting changed", "enabled", on, "overridden", v != nil, "by", auth.UserFrom(r.Context()).ID)
	out, err := s.setting(r.Context())
	if err != nil {
		s.internal(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, out)
}
