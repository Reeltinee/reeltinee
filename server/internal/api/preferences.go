package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// Per-account preferences.
//
// How one person likes Reeltinee to play and look, the same on all their
// devices. The server only keeps and checks them; the web app applies
// them. A user's row in user_preferences holds, as a JSON object, only
// the preferences that differ from the defaults, so a default that changes
// later reaches everyone who never chose otherwise.

// Preferences is GET and PATCH /api/v1/me/preferences' answer: every
// preference, the defaults where the user chose nothing.
type Preferences struct {
	// AudioLanguage and SubtitleLanguage are language codes of 2 or 3
	// letters, lower case; "" for the source's own default.
	AudioLanguage string `json:"audio_language"`
	// Subtitles is "off" or "on".
	Subtitles        string `json:"subtitles"`
	SubtitleLanguage string `json:"subtitle_language"`
	AutoplayNext     bool   `json:"autoplay_next"`
	// SkipSeconds is 5, 10, 15 or 30.
	SkipSeconds int `json:"skip_seconds"`
	// MaxHeight is 480, 720 or 1080; 0 for whatever suits the device.
	MaxHeight      int  `json:"max_height"`
	DataSaver      bool `json:"data_saver"`
	FavoritesFirst bool `json:"favorites_first"`
	// HiddenChannels are refs of channels left out of the user's lists.
	HiddenChannels []string `json:"hidden_channels"`
	GuideCategory  string   `json:"guide_category"`
	// Clock is "12" or "24"; "" to follow the device.
	Clock string `json:"clock"`
	// StartPage is "home", "guide", "movies" or "series".
	StartPage string `json:"start_page"`
	// NewPlayer is on unless the user switched it off.
	NewPlayer bool `json:"new_player"`
	// HomeRows is every Home row once, in the order Home shows them, with
	// which the person hid. The server resolves what they saved against the
	// rows it knows, so clients don't each reimplement the merge.
	HomeRows []HomeRowPref `json:"home_rows"`
}

// Bounds on preferences.
const (
	maxHiddenChannels = 2000
	maxPrefString     = 200 // bytes: a channel ref, the guide category
)

func defaultPreferences() Preferences {
	return Preferences{Subtitles: "off", AutoplayNext: true, SkipSeconds: 10, FavoritesFirst: true,
		HiddenChannels: []string{}, StartPage: "home", NewPlayer: true,
		HomeRows: resolveHomeRows(nil)}
}

// set changes the preference named key to the JSON value raw, or to its
// default if raw is null. Its error is for the client.
func (p *Preferences) set(key string, raw json.RawMessage) error {
	if string(raw) == "null" {
		raw = defaultPreferences().fields()[key]
	}
	str := func(dst *string, what string, ok func(string) bool) error {
		var v string
		if err := json.Unmarshal(raw, &v); err != nil || !ok(v) {
			return &userError{key + " must be " + what}
		}
		*dst = v
		return nil
	}
	language := func(dst *string) error {
		var v string
		if err := json.Unmarshal(raw, &v); err == nil && v == "" {
			*dst = ""
			return nil
		} else if code, ok := languageCode(v); err == nil && ok {
			*dst = code
			return nil
		}
		return &userError{key + ` must be a language code of 2 or 3 letters, or ""`}
	}
	boolean := func(dst *bool) error {
		var v bool
		if err := json.Unmarshal(raw, &v); err != nil {
			return &userError{key + " must be true or false"}
		}
		*dst = v
		return nil
	}
	number := func(dst *int, what string, allowed ...int) error {
		var v int
		if err := json.Unmarshal(raw, &v); err != nil || !slices.Contains(allowed, v) {
			return &userError{key + " must be " + what}
		}
		*dst = v
		return nil
	}
	oneOf := func(allowed ...string) func(string) bool {
		return func(v string) bool { return slices.Contains(allowed, v) }
	}
	switch key {
	case "audio_language":
		return language(&p.AudioLanguage)
	case "subtitles":
		return str(&p.Subtitles, `"off" or "on"`, oneOf("off", "on"))
	case "subtitle_language":
		return language(&p.SubtitleLanguage)
	case "autoplay_next":
		return boolean(&p.AutoplayNext)
	case "skip_seconds":
		return number(&p.SkipSeconds, "5, 10, 15 or 30", 5, 10, 15, 30)
	case "max_height":
		return number(&p.MaxHeight, "0, 480, 720 or 1080", 0, 480, 720, 1080)
	case "data_saver":
		return boolean(&p.DataSaver)
	case "favorites_first":
		return boolean(&p.FavoritesFirst)
	case "hidden_channels":
		var in []string
		if err := json.Unmarshal(raw, &in); err != nil || in == nil {
			return &userError{"hidden_channels must be a list of channel refs"}
		}
		if len(in) > maxHiddenChannels {
			return &userError{fmt.Sprintf("hidden_channels takes at most %d channels", maxHiddenChannels)}
		}
		seen := make(map[string]struct{}, len(in))
		out := make([]string, 0, len(in))
		for _, ref := range in {
			if ref == "" || len(ref) > maxPrefString {
				return &userError{fmt.Sprintf("hidden_channels: each ref is 1 to %d bytes", maxPrefString)}
			}
			if _, dup := seen[ref]; !dup {
				seen[ref] = struct{}{}
				out = append(out, ref)
			}
		}
		p.HiddenChannels = out
		return nil
	case "guide_category":
		return str(&p.GuideCategory, fmt.Sprintf("text of at most %d bytes", maxPrefString),
			func(v string) bool { return len(v) <= maxPrefString })
	case "clock":
		return str(&p.Clock, `"", "12" or "24"`, oneOf("", "12", "24"))
	case "start_page":
		return str(&p.StartPage, `"home", "guide", "movies" or "series"`, oneOf("home", "guide", "movies", "series"))
	case "new_player":
		return boolean(&p.NewPlayer)
	case "home_rows":
		var in []HomeRowPref
		if err := json.Unmarshal(raw, &in); err != nil || in == nil {
			return &userError{"home_rows must be a list of {id, hidden}"}
		}
		// Unknown ids and repeats are dropped, not errors: a client from
		// before or after this server may send rows this one doesn't have.
		p.HomeRows = resolveHomeRows(in)
		return nil
	}
	return &userError{"unknown preference " + key}
}

// fields is p as its JSON object's fields.
func (p Preferences) fields() map[string]json.RawMessage {
	var out map[string]json.RawMessage
	if err := json.Unmarshal([]byte(mustJSON(p)), &out); err != nil {
		panic(err)
	}
	return out
}

// changed is the JSON object of p's fields that differ from the defaults:
// what is stored.
func (p Preferences) changed() string {
	out, def := p.fields(), defaultPreferences().fields()
	for key, v := range out {
		if string(v) == string(def[key]) {
			delete(out, key)
		}
	}
	return mustJSON(out)
}

// preferences reads userID's preferences through q. A stored value that
// no longer passes (the rules changed) counts as the default.
func (s *Service) preferences(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, userID string) (Preferences, error) {
	p := defaultPreferences()
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM user_preferences WHERE user_id = ?`, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	var stored map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		s.log.Warn("stored preferences unreadable; using the defaults", "user", userID, "err", err)
		return p, nil
	}
	for key, v := range stored {
		if err := p.set(key, v); err != nil {
			s.log.Debug("stored preference ignored", "user", userID, "key", key, "err", err)
		}
	}
	// A stored list may predate a row added since: resolve it against today's
	// canonical set, not the one it was written with.
	p.HomeRows = resolveHomeRows(p.HomeRows)
	return p, nil
}

func (s *Service) getPreferences(w http.ResponseWriter, r *http.Request) {
	p, err := s.preferences(r.Context(), s.st.R, currentUser(r).ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, p)
}

// patchPreferences is PATCH /api/v1/me/preferences: the body has the
// preferences to change, each with its new value or null for its default;
// the rest stay as they are.
func (s *Service) patchPreferences(w http.ResponseWriter, r *http.Request) {
	var req map[string]json.RawMessage
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	ctx, uid := r.Context(), currentUser(r).ID
	var p Preferences
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		if p, err = s.preferences(ctx, tx, uid); err != nil {
			return err
		}
		for key, raw := range req {
			if err := p.set(key, raw); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO user_preferences (user_id, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (user_id) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			uid, p.changed(), time.Now().Unix())
		return err
	})
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, p)
}
