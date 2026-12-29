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

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
)

// The DVR's settings, like the playback limits (server_settings.go): the
// environment's (REELTINEE_DVR_*, Options.DVR) are the defaults, and what an
// admin saves is an override, kept in the settings table under
// dvrSettingsKey as a JSON object of the overridden keys only, until it is
// reset (saved as null). Every change is in force at once.

// dvrSettingsKey is the settings row holding the DVR overrides.
const dvrSettingsKey = "dvr"

// Bounds on what an admin may save.
const (
	maxRetentionDays = 3650
	maxDVRGB         = 1_000_000
	maxPadding       = 120
	maxConcurrent    = 64
	maxQuotaCount    = 10_000
)

// Values of the DVR's choice settings.
const (
	recordEveryone = "everyone"
	recordAdmins   = "admins"
	recordPerUser  = "per_user"

	visibilityShared       = "shared"
	visibilityPrivate      = "private"
	visibilityPerRecording = "per_recording"

	commercialSkipOff      = "off"
	commercialSkipRecorder = "recorder"
)

// DVRSettings are the DVR's settings, as the API shows them. The keys
// are those of PUT /api/v1/admin/settings/dvr.
type DVRSettings struct {
	// Enabled turns the DVR on; it works once a source has a recorder.
	Enabled bool `json:"enabled"`
	// Record is who may record: "everyone", "admins" or "per_user" (the
	// users an admin allows, see /admin/dvr/users).
	Record string `json:"record"`
	// Visibility is who sees a recording: "shared" (everyone who can see
	// its channel's source), "private" (whoever recorded it, and admins)
	// or "per_recording" (the one recording chooses; shared if it
	// doesn't).
	Visibility string `json:"visibility"`
	// RetentionDays deletes a recording that many days after it
	// finished; 0 keeps it until deleted.
	RetentionDays int `json:"retention_days"`
	// RetentionGB deletes the oldest finished recordings while all of
	// them take more than this many gigabytes; 0 for no cap.
	RetentionGB int `json:"retention_gb"`
	// Series allows series rules; off, only single airings are recorded.
	Series bool `json:"series"`
	// PaddingBeforeMin and PaddingAfterMin are the minutes recorded
	// before a program starts and after it ends, unless a recording
	// asks for its own.
	PaddingBeforeMin int `json:"padding_before_min"`
	PaddingAfterMin  int `json:"padding_after_min"`
	// CommercialSkip is "off", or "recorder": once a recording finishes
	// Reeltinee asks the recorder to find its commercials (Dispatcharr's
	// Comskip, which cuts or marks them as Dispatcharr is set up).
	CommercialSkip string `json:"commercial_skip"`
	// MaxConcurrent is how many recordings may overlap on one source; 0
	// for the source's stream limit less one kept for live TV, or no
	// limit when the source has none.
	MaxConcurrent int `json:"max_concurrent"`
	// QuotaRecordings caps each user's scheduled recordings, QuotaGB the
	// space their finished ones take; 0 for none. Admins have none.
	QuotaRecordings int `json:"quota_recordings"`
	QuotaGB         int `json:"quota_gb"`
}

// dvrKeys are DVRSettings' keys, in order.
var dvrKeys = []string{"enabled", "record", "visibility", "retention_days", "retention_gb", "series",
	"padding_before_min", "padding_after_min", "commercial_skip", "max_concurrent", "quota_recordings", "quota_gb"}

// DefaultDVRSettings are the defaults with nothing in the environment:
// a household's (everyone records, recordings shared, deleted 14 days
// after they finish).
func DefaultDVRSettings() DVRSettings {
	return DVRSettings{Enabled: true, Record: recordEveryone, Visibility: visibilityShared, RetentionDays: 14,
		Series: true, PaddingBeforeMin: 1, PaddingAfterMin: 2, CommercialSkip: commercialSkipOff}
}

// set changes the setting named key to the JSON value raw. Its error is
// for the client.
func (d *DVRSettings) set(key string, raw json.RawMessage) error {
	count := func(dst *int, max int) error {
		var n int
		if err := json.Unmarshal(raw, &n); err != nil || n < 0 || n > max {
			return &userError{fmt.Sprintf("%s must be a whole number from 0 to %d", key, max)}
		}
		*dst = n
		return nil
	}
	flag := func(dst *bool) error {
		if err := json.Unmarshal(raw, dst); err != nil {
			return &userError{key + " must be true or false"}
		}
		return nil
	}
	choice := func(dst *string, options ...string) error {
		var v string
		if err := json.Unmarshal(raw, &v); err != nil || !slices.Contains(options, v) {
			return &userError{fmt.Sprintf("%s must be one of %q", key, options)}
		}
		*dst = v
		return nil
	}
	switch key {
	case "enabled":
		return flag(&d.Enabled)
	case "record":
		return choice(&d.Record, recordEveryone, recordAdmins, recordPerUser)
	case "visibility":
		return choice(&d.Visibility, visibilityShared, visibilityPrivate, visibilityPerRecording)
	case "retention_days":
		return count(&d.RetentionDays, maxRetentionDays)
	case "retention_gb":
		return count(&d.RetentionGB, maxDVRGB)
	case "series":
		return flag(&d.Series)
	case "padding_before_min":
		return count(&d.PaddingBeforeMin, maxPadding)
	case "padding_after_min":
		return count(&d.PaddingAfterMin, maxPadding)
	case "commercial_skip":
		return choice(&d.CommercialSkip, commercialSkipOff, commercialSkipRecorder)
	case "max_concurrent":
		return count(&d.MaxConcurrent, maxConcurrent)
	case "quota_recordings":
		return count(&d.QuotaRecordings, maxQuotaCount)
	case "quota_gb":
		return count(&d.QuotaGB, maxDVRGB)
	}
	return &userError{"unknown setting " + key}
}

// valid is d with any value out of bounds (from the environment) replaced
// by the built-in default's.
func (d DVRSettings) valid() DVRSettings {
	def := DefaultDVRSettings()
	raw, _ := json.Marshal(d)
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	out := def
	for _, k := range dvrKeys {
		if v, ok := m[k]; ok {
			_ = out.set(k, v) // a bad value leaves def's
		}
	}
	return out
}

// dvrOverrides is the stored row: the overridden keys and their values.
type dvrOverrides map[string]json.RawMessage

// apply is d with o's overrides; a stored value that no longer passes is
// skipped.
func (o dvrOverrides) apply(d DVRSettings) DVRSettings {
	for _, k := range dvrKeys {
		if v, ok := o[k]; ok {
			_ = d.set(k, v)
		}
	}
	return d
}

// keys are the overridden keys, in dvrKeys' order.
func (o dvrOverrides) keys() []string {
	out := []string{}
	for _, k := range dvrKeys {
		if _, ok := o[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

func (s *Service) dvrOverrides(ctx context.Context) (dvrOverrides, error) {
	return s.dvrOverridesIn(ctx, s.st.R)
}

// dvrOverridesIn is dvrOverrides read through q, for a transaction.
func (s *Service) dvrOverridesIn(ctx context.Context, q policyReader) (dvrOverrides, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, dvrSettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return dvrOverrides{}, nil
	}
	if err != nil {
		return nil, err
	}
	var o dvrOverrides
	if err := json.Unmarshal([]byte(raw), &o); err != nil || o == nil {
		s.log.Warn("stored DVR settings unreadable; using the environment's", "err", err)
		return dvrOverrides{}, nil
	}
	return o, nil
}

// dvrSettings are the DVR settings in force.
func (s *Service) dvrSettings(ctx context.Context) (DVRSettings, error) {
	o, err := s.dvrOverrides(ctx)
	if err != nil {
		return DVRSettings{}, err
	}
	return o.apply(s.dvrDefaults), nil
}

// DVRRecorder is a source that can record, as the admin's DVR page lists
// it.
type DVRRecorder struct {
	Source SourceBrief `json:"source"`
	// MaxConcurrent is the overlap allowed on it under the settings in
	// force; 0 for no limit.
	MaxConcurrent int `json:"max_concurrent"`
}

// DVRSettingsBody is GET and PUT /api/v1/admin/settings/dvr: the settings
// in force, the environment's, the overridden keys, whether the DVR works
// (enabled, with a recorder), the sources that can record, and what the
// finished recordings take.
type DVRSettingsBody struct {
	Settings   DVRSettings   `json:"settings"`
	Defaults   DVRSettings   `json:"defaults"`
	Overridden []string      `json:"overridden"`
	Active     bool          `json:"active"`
	Recorders  []DVRRecorder `json:"recorders"`
	Recordings int           `json:"recordings"`
	Bytes      int64         `json:"bytes"`
}

func (s *Service) dvrSettingsBody(ctx context.Context, o dvrOverrides) (DVRSettingsBody, error) {
	set := o.apply(s.dvrDefaults)
	out := DVRSettingsBody{Settings: set, Defaults: s.dvrDefaults, Overridden: o.keys(), Recorders: []DVRRecorder{}}
	for _, l := range s.recorders() {
		out.Recorders = append(out.Recorders, DVRRecorder{Source: SourceBrief{ID: l.id, Name: l.name, Kind: l.kind},
			MaxConcurrent: concurrentLimit(set, l)})
	}
	out.Active = set.Enabled && len(out.Recorders) > 0
	err := s.st.R.QueryRowContext(ctx, `SELECT count(*), COALESCE(SUM(bytes), 0) FROM recordings`).Scan(&out.Recordings, &out.Bytes)
	return out, err
}

func (s *Service) getDVRSettings(w http.ResponseWriter, r *http.Request) {
	o, err := s.dvrOverrides(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	body, err := s.dvrSettingsBody(r.Context(), o)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, body)
}

// putDVRSettings is PUT /api/v1/admin/settings/dvr: the body has the keys
// to change, each with its new value or null to go back to the
// environment's.
func (s *Service) putDVRSettings(w http.ResponseWriter, r *http.Request) {
	var req map[string]json.RawMessage
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	o, err := s.dvrOverrides(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	changed := make([]string, 0, len(req))
	for key, raw := range req {
		if string(raw) == "null" {
			if !slices.Contains(dvrKeys, key) {
				s.writeErr(w, r, &userError{"unknown setting " + key})
				return
			}
			delete(o, key)
		} else {
			probe := s.dvrDefaults
			if err := probe.set(key, raw); err != nil {
				s.writeErr(w, r, err)
				return
			}
			o[key] = raw
		}
		changed = append(changed, key)
	}
	slices.Sort(changed)
	if _, err := s.st.W.ExecContext(r.Context(), `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, dvrSettingsKey, mustJSON(o)); err != nil {
		s.internalError(w, r, err)
		return
	}
	u := currentUser(r)
	s.log.Info("DVR settings changed", "by", u.Username, "user_id", u.ID, "changed", changed, "overridden", o.keys())
	body, err := s.dvrSettingsBody(r.Context(), o)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// A shorter retention applies now, not at the next sweep.
	s.pokeDVR()
	httpapi.JSON(w, http.StatusOK, body)
}

// DVRUser is a user and whether they may record when the server's record
// setting is per_user.
type DVRUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Admin       bool   `json:"admin"`
	MayRecord   bool   `json:"may_record"`
}

// DVRUserList is GET /api/v1/admin/dvr/users.
type DVRUserList struct {
	Users []DVRUser `json:"users"`
}

// DVRUserRequest is PUT /api/v1/admin/dvr/users/{id}.
type DVRUserRequest struct {
	MayRecord bool `json:"may_record"`
}

func (s *Service) listDVRUsers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.st.R.QueryContext(r.Context(), `SELECT u.id, u.username, u.display_name, `+auth.IsAdminSQL+`,
		EXISTS (SELECT 1 FROM dvr_recorders d WHERE d.user_id = u.id)
		FROM users u WHERE u.disabled = 0 ORDER BY u.username`)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer rows.Close()
	out := DVRUserList{Users: []DVRUser{}}
	for rows.Next() {
		var u DVRUser
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Admin, &u.MayRecord); err != nil {
			s.internalError(w, r, err)
			return
		}
		out.Users = append(out.Users, u)
	}
	if err := rows.Err(); err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, out)
}

func (s *Service) putDVRUser(w http.ResponseWriter, r *http.Request) {
	var req DVRUserRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	uid := r.PathValue("id")
	var exists bool
	if err := s.st.R.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id = ?)`, uid).Scan(&exists); err != nil {
		s.internalError(w, r, err)
		return
	}
	if !exists {
		notFound(w)
		return
	}
	var err error
	if req.MayRecord {
		_, err = s.st.W.ExecContext(r.Context(), `INSERT INTO dvr_recorders (user_id, created_at) VALUES (?, ?)
			ON CONFLICT (user_id) DO NOTHING`, uid, time.Now().Unix())
	} else {
		_, err = s.st.W.ExecContext(r.Context(), `DELETE FROM dvr_recorders WHERE user_id = ?`, uid)
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	u := currentUser(r)
	s.log.Info("DVR user changed", "by", u.Username, "user_id", uid, "may_record", req.MayRecord)
	w.WriteHeader(http.StatusNoContent)
}

// newRecordingID is a Reeltinee recording or series ID.
func newRecordingID() string { return id.New() }
