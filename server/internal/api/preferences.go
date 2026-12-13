package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// Per-account preferences.
//
// How one person likes Reeltinee to play and look, the same on all their
// devices. The server keeps and checks them and the apps apply them, but
// GET /api/v1/home leaves out the rows a person hid in home_rows that it
// would ask the sources for ("Because you watched", Today's pick). A user's row in user_preferences holds, as a JSON object, only
// the preferences that differ from the defaults, so a default that changes
// later reaches everyone who never chose otherwise.

// Preferences is GET and PATCH /api/v1/me/preferences' answer: every
// preference, the defaults where the user chose nothing.
type Preferences struct {
	// AudioLanguages and SubtitleLanguages are the person's languages in
	// the order they prefer them, at most maxPrefLanguages each, distinct
	// language codes of 2 or 3 letters, lower case: a player starts the
	// first of them a title has. Empty for the source's own default.
	AudioLanguages    []string `json:"audio_languages"`
	SubtitleLanguages []string `json:"subtitle_languages"`
	// AudioLanguage and SubtitleLanguage mirror the first of the lists
	// ("" when a list is empty), for apps from before the lists. Setting
	// one puts its language first in its list; "" empties the list.
	AudioLanguage string `json:"audio_language"`
	// Subtitles is "off", "on", or "auto": subtitles only when the audio
	// playing isn't in one of the person's languages (AudioLanguages, or
	// SubtitleLanguages while that is empty).
	Subtitles        string `json:"subtitles"`
	SubtitleLanguage string `json:"subtitle_language"`
	AutoplayNext     bool   `json:"autoplay_next"`
	// AutoSkipIntros is "default" (the server's setting), "on" or "off":
	// whether players skip intros by themselves (autoskip.go).
	AutoSkipIntros string `json:"auto_skip_intros"`
	// AutoSkipIntrosDefault is the server's setting, which "default"
	// follows. Read-only: it is filled in for answers, never stored.
	AutoSkipIntrosDefault bool `json:"auto_skip_intros_default"`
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
	// SportsTeams are the teams the person follows in the sports view, in
	// the order they added them; SportsHideScores hides every score and
	// stat there (the no-spoiler switch).
	SportsTeams      []FollowedTeam `json:"sports_teams"`
	SportsHideScores bool           `json:"sports_hide_scores"`
	// FirstRunDone says the person finished or skipped the first run
	// (favorite channels, subtitle language) on any device. Apps offer the
	// first run only while it is false and the person has no favorites.
	FirstRunDone bool `json:"first_run_done"`
	// GuideCategories is the person's order of the guide's channel
	// categories and which they hid, as they last sent it. GET
	// /api/v1/categories applies it to the categories of the moment.
	GuideCategories []CategoryPref `json:"guide_categories"`
}

// Bounds on preferences.
const (
	maxHiddenChannels = 2000
	maxPrefString     = 200 // bytes: a channel ref, the guide category
	maxPrefLanguages  = 4
)

// languageLists are the preference keys holding a list of languages, each
// with the key of its single-language mirror.
var languageLists = map[string]string{"audio_languages": "audio_language", "subtitle_languages": "subtitle_language"}

// prefKeys are the keys of req in the order set applies them: a language
// list after everything else, so that with both a list and its single
// key in one change (or one stored object) the list wins.
func prefKeys(req map[string]json.RawMessage) []string {
	keys := slices.Sorted(maps.Keys(req))
	slices.SortStableFunc(keys, func(a, b string) int {
		_, la := languageLists[a]
		_, lb := languageLists[b]
		return cmpBool(la, lb)
	})
	return keys
}

func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// first is the first of list, "" if it is empty.
func first(list []string) string {
	if len(list) == 0 {
		return ""
	}
	return list[0]
}

// putFirst is list with lang first: moved there if list has it, and at
// most maxPrefLanguages long. An empty lang is an empty list.
func putFirst(list []string, lang string) []string {
	if lang == "" {
		return []string{}
	}
	out := append([]string{lang}, slices.DeleteFunc(slices.Clone(list), func(l string) bool { return l == lang })...)
	return out[:min(len(out), maxPrefLanguages)]
}

func defaultPreferences() Preferences {
	return Preferences{AudioLanguages: []string{}, SubtitleLanguages: []string{}, Subtitles: "off", AutoplayNext: true, AutoSkipIntros: autoSkipDefault, SkipSeconds: 10, FavoritesFirst: true,
		HiddenChannels: []string{}, StartPage: "home", NewPlayer: true,
		HomeRows: resolveHomeRows(nil), SportsTeams: []FollowedTeam{}, GuideCategories: []CategoryPref{}}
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
	languages := func(dst *[]string, mirror *string) error {
		var in []string
		if err := json.Unmarshal(raw, &in); err != nil || in == nil {
			return &userError{key + " must be a list of language codes of 2 or 3 letters"}
		}
		out := make([]string, 0, len(in))
		for _, v := range in {
			code, ok := languageCode(v)
			if !ok {
				return &userError{key + " must be a list of language codes of 2 or 3 letters"}
			}
			if !slices.Contains(out, code) {
				out = append(out, code)
			}
		}
		if len(out) > maxPrefLanguages {
			return &userError{fmt.Sprintf("%s takes at most %d languages", key, maxPrefLanguages)}
		}
		*dst, *mirror = out, first(out)
		return nil
	}
	single := func(list *[]string, dst *string) error {
		if err := language(dst); err != nil {
			return err
		}
		*list = putFirst(*list, *dst)
		return nil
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
		return single(&p.AudioLanguages, &p.AudioLanguage)
	case "audio_languages":
		return languages(&p.AudioLanguages, &p.AudioLanguage)
	case "subtitles":
		return str(&p.Subtitles, `"off", "on" or "auto"`, oneOf("off", "on", "auto"))
	case "subtitle_language":
		return single(&p.SubtitleLanguages, &p.SubtitleLanguage)
	case "subtitle_languages":
		return languages(&p.SubtitleLanguages, &p.SubtitleLanguage)
	case "autoplay_next":
		return boolean(&p.AutoplayNext)
	case "auto_skip_intros":
		return str(&p.AutoSkipIntros, `"default", "on" or "off"`, oneOf(autoSkipDefault, autoSkipOn, autoSkipOff))
	case "skip_seconds":
		return number(&p.SkipSeconds, "5, 10, 15 or 30", 5, 10, 15, 30)
	case "max_height":
		return number(&p.MaxHeight, "0, 480, 720 or 1080", 0, 480, 720, 1080)
	case "data_saver":
		return boolean(&p.DataSaver)
	case "favorites_first":
		return boolean(&p.FavoritesFirst)
	case "first_run_done":
		return boolean(&p.FirstRunDone)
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
	case "sports_teams":
		teams, err := followedTeams(raw)
		if err != nil {
			return err
		}
		p.SportsTeams = teams
		return nil
	case "sports_hide_scores":
		return boolean(&p.SportsHideScores)
	case "guide_categories":
		var in []CategoryPref
		if err := json.Unmarshal(raw, &in); err != nil || in == nil {
			return &userError{"guide_categories must be a list of {id, hidden}"}
		}
		out, err := checkGuideCategories(in)
		if err != nil {
			return err
		}
		p.GuideCategories = out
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
	delete(out, "auto_skip_intros_default") // the server's, not the person's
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
	err := q.QueryRowContext(ctx, `SELECT value FROM user_preferences WHERE profile_id = ?`, userID).Scan(&raw)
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
	for _, key := range prefKeys(stored) {
		if err := p.set(key, stored[key]); err != nil {
			s.log.Debug("stored preference ignored", "user", userID, "key", key, "err", err)
		}
	}
	// A stored list may predate a row added since: resolve it against today's
	// canonical set, not the one it was written with.
	p.HomeRows = resolveHomeRows(p.HomeRows)
	return p, nil
}

func (s *Service) getPreferences(w http.ResponseWriter, r *http.Request) {
	p, err := s.preferences(r.Context(), s.st.R, currentProfile(r))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	p.AutoSkipIntrosDefault = s.autoSkipDefaultNow()
	httpapi.JSON(w, http.StatusOK, p)
}

// changePreferences merges req into userID's stored preferences and
// returns the result.
func (s *Service) changePreferences(ctx context.Context, userID string, req map[string]json.RawMessage) (Preferences, error) {
	var p Preferences
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		if err := s.lockPreferences(ctx, tx, userID); err != nil {
			return err
		}
		var err error
		if p, err = s.preferences(ctx, tx, userID); err != nil {
			return err
		}
		for _, key := range prefKeys(req) {
			if err := p.set(key, req[key]); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO user_preferences (profile_id, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (profile_id) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			userID, p.changed(), time.Now().Unix())
		return err
	})
	return p, err
}

// lockPreferences holds userID's preferences row until tx ends, so that
// two servers sharing a Postgres database can't both read the same
// preferences and the second write drop the first one's change. The
// row is created first, holding the defaults, so a person's first change
// is covered too. SQLite needs nothing: it runs one writer at a time.
func (s *Service) lockPreferences(ctx context.Context, tx *sql.Tx, userID string) error {
	if !s.st.Postgres {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_preferences (profile_id, value, updated_at) VALUES (?, '{}', ?)
		ON CONFLICT (profile_id) DO NOTHING`, userID, time.Now().Unix()); err != nil {
		return err
	}
	var held string
	return tx.QueryRowContext(ctx, `SELECT profile_id FROM user_preferences WHERE profile_id = ? FOR UPDATE`, userID).Scan(&held)
}

// patchPreferences is PATCH /api/v1/me/preferences: the body has the
// preferences to change, each with its new value or null for its default;
// the rest stay as they are.
func (s *Service) patchPreferences(w http.ResponseWriter, r *http.Request) {
	var req map[string]json.RawMessage
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	p, err := s.changePreferences(r.Context(), currentProfile(r), req)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	p.AutoSkipIntrosDefault = s.autoSkipDefaultNow()
	httpapi.JSON(w, http.StatusOK, p)
}
