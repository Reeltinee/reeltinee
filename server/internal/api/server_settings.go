package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/assistant"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source/aiostreams"
)

// The server page and the playback settings.
//
// Nine playback settings come from the environment (REELTINEE_MAX_TRANSCODES,
// _MAX_SESSIONS, _MAX_SESSIONS_PER_USER, _MAX_HEIGHT, _MAX_HEIGHT_APPLIES_TO,
// _PREFER_STREAMED, _AUTO_SKIP_INTROS, _PASSTHROUGH, _SUBTITLE_LANGUAGES) and can be changed by an admin while the server runs. A value an admin
// saves is an override: it is kept in the settings table, under
// playbackSettingsKey, as a JSON object of the overridden keys only, and
// wins over the environment's value until it is reset (saved as null).
// LoadSettings puts the overrides in force at startup, and a save at once:
// plays that start from then on are held to them, and none running is
// ended.

// ServerInfo is what GET /api/v1/admin/server shows of how the server was
// started, beyond what the Service already knows. It holds no secrets.
type ServerInfo struct {
	// StartedAt is when the process started; when New ran, if zero.
	StartedAt time.Time
	// HWAccel is REELTINEE_HWACCEL; Libplacebo is how HDR tone maps on the
	// GPU, as detected at startup: "off", "host" or "interop".
	HWAccel, Libplacebo string
	// OIDC says whether the sign-in provider is configured; the rest are
	// its issuer, REELTINEE_OIDC_CREATE_USERS and REELTINEE_OIDC_REQUIRE_GROUP.
	OIDC             bool
	OIDCIssuer       string
	OIDCCreateUsers  bool
	OIDCRequireGroup bool
	// OIDCName is REELTINEE_OIDC_NAME.
	OIDCName string
	// PasswordOff is REELTINEE_PASSWORD_LOGIN=false.
	PasswordOff bool
	// PasswordHosts is REELTINEE_PASSWORD_LOGIN_HOSTS; empty for any host.
	PasswordHosts []string
	// DataDir and TranscodeDir are REELTINEE_DATA_DIR and REELTINEE_TRANSCODE_DIR.
	DataDir, TranscodeDir string
	// Limits are the environment's playback limits, shown as the defaults
	// when there is no Playback (no FFmpeg); with one, its own are.
	Limits PlaybackLimits
}

// playbackSettingsKey is the settings row holding the playback overrides.
const playbackSettingsKey = "playback"

// Bounds on what an admin may save.
const (
	maxLimitCount        = 64
	maxLimitHeight       = 4320
	maxSubtitleLanguages = 20
)

// PlaybackSettings are the nine playback settings, as the API shows them;
// 0, or no languages, for no limit. MaxHeightAppliesTo is what MaxHeight
// limits: "conversions" (only what a conversion writes) or "all" (every
// play). PreferStreamed plays a streamed copy rather than converting the
// owned one, when the device plays the streamed copy without a video
// conversion (prefer.go). AutoSkipIntros is the default of whether players
// skip intros by themselves (autoskip.go). Passthrough relays a channel's HLS with no
// FFmpeg when the device plays it as it is (live.go passable).
type PlaybackSettings struct {
	MaxTranscodes      int      `json:"max_transcodes"`
	MaxSessions        int      `json:"max_sessions"`
	MaxSessionsPerUser int      `json:"max_sessions_per_user"`
	MaxHeight          int      `json:"max_height"`
	MaxHeightAppliesTo string   `json:"max_height_applies_to"`
	PreferStreamed     bool     `json:"prefer_streamed"`
	AutoSkipIntros     bool     `json:"auto_skip_intros"`
	Passthrough        bool     `json:"passthrough"`
	SubtitleLanguages  []string `json:"subtitle_languages"`
}

// PlaybackSettingsBody is PUT /api/v1/admin/settings/playback's answer, and
// part of GET /api/v1/admin/server: the limits in force, the environment's,
// and the keys of those an admin has overridden, in the order above.
type PlaybackSettingsBody struct {
	Settings   PlaybackSettings `json:"settings"`
	Defaults   PlaybackSettings `json:"defaults"`
	Overridden []string         `json:"overridden"`
}

// playbackOverrides is the stored row: a nil field is not overridden.
type playbackOverrides struct {
	MaxTranscodes      *int      `json:"max_transcodes,omitempty"`
	MaxSessions        *int      `json:"max_sessions,omitempty"`
	MaxSessionsPerUser *int      `json:"max_sessions_per_user,omitempty"`
	MaxHeight          *int      `json:"max_height,omitempty"`
	MaxHeightAppliesTo *string   `json:"max_height_applies_to,omitempty"`
	PreferStreamed     *bool     `json:"prefer_streamed,omitempty"`
	AutoSkipIntros     *bool     `json:"auto_skip_intros,omitempty"`
	Passthrough        *bool     `json:"passthrough,omitempty"`
	SubtitleLanguages  *[]string `json:"subtitle_languages,omitempty"`
}

// apply is d with o's overrides.
func (o playbackOverrides) apply(d PlaybackLimits) PlaybackLimits {
	if o.MaxTranscodes != nil {
		d.MaxTranscodes = *o.MaxTranscodes
	}
	if o.MaxSessions != nil {
		d.MaxSessions = *o.MaxSessions
	}
	if o.MaxSessionsPerUser != nil {
		d.MaxPerUser = *o.MaxSessionsPerUser
	}
	if o.MaxHeight != nil {
		d.MaxHeight = *o.MaxHeight
	}
	if o.MaxHeightAppliesTo != nil {
		d.MaxHeightAppliesTo = *o.MaxHeightAppliesTo
	}
	if o.PreferStreamed != nil {
		d.PreferStreamed = *o.PreferStreamed
	}
	if o.AutoSkipIntros != nil {
		d.AutoSkipIntros = *o.AutoSkipIntros
	}
	if o.Passthrough != nil {
		d.Passthrough = *o.Passthrough
	}
	if o.SubtitleLanguages != nil {
		d.SubtitleLanguages = *o.SubtitleLanguages
	}
	return d
}

// keys are the overridden keys.
func (o playbackOverrides) keys() []string {
	out := []string{}
	for _, k := range []struct {
		name string
		set  bool
	}{
		{"max_transcodes", o.MaxTranscodes != nil},
		{"max_sessions", o.MaxSessions != nil},
		{"max_sessions_per_user", o.MaxSessionsPerUser != nil},
		{"max_height", o.MaxHeight != nil},
		{"max_height_applies_to", o.MaxHeightAppliesTo != nil},
		{"prefer_streamed", o.PreferStreamed != nil},
		{"auto_skip_intros", o.AutoSkipIntros != nil},
		{"passthrough", o.Passthrough != nil},
		{"subtitle_languages", o.SubtitleLanguages != nil},
	} {
		if k.set {
			out = append(out, k.name)
		}
	}
	return out
}

// set changes the override named key to the JSON value raw, or removes it
// if raw is null. Its error is for the client.
func (o *playbackOverrides) set(key string, raw json.RawMessage) error {
	null := string(raw) == "null"
	count := func(dst **int, max int) error {
		if null {
			*dst = nil
			return nil
		}
		var n int
		if err := json.Unmarshal(raw, &n); err != nil || n < 0 || n > max {
			return &userError{fmt.Sprintf("%s must be a whole number from 0 to %d", key, max)}
		}
		*dst = &n
		return nil
	}
	flag := func(dst **bool) error {
		if null {
			*dst = nil
			return nil
		}
		var v bool
		if err := json.Unmarshal(raw, &v); err != nil {
			return &userError{key + " must be true or false"}
		}
		*dst = &v
		return nil
	}
	switch key {
	case "max_transcodes":
		return count(&o.MaxTranscodes, maxLimitCount)
	case "max_sessions":
		return count(&o.MaxSessions, maxLimitCount)
	case "max_sessions_per_user":
		return count(&o.MaxSessionsPerUser, maxLimitCount)
	case "max_height":
		return count(&o.MaxHeight, maxLimitHeight)
	case "max_height_applies_to":
		if null {
			o.MaxHeightAppliesTo = nil
			return nil
		}
		var v string
		if err := json.Unmarshal(raw, &v); err != nil || (v != maxHeightConversions && v != maxHeightAll) {
			return &userError{"max_height_applies_to must be \"conversions\" or \"all\""}
		}
		o.MaxHeightAppliesTo = &v
		return nil
	case "prefer_streamed":
		return flag(&o.PreferStreamed)
	case "auto_skip_intros":
		return flag(&o.AutoSkipIntros)
	case "passthrough":
		return flag(&o.Passthrough)
	case "subtitle_languages":
		if null {
			o.SubtitleLanguages = nil
			return nil
		}
		var in []string
		if err := json.Unmarshal(raw, &in); err != nil || in == nil {
			return &userError{"subtitle_languages must be a list of language codes"}
		}
		if len(in) > maxSubtitleLanguages {
			return &userError{fmt.Sprintf("subtitle_languages takes at most %d languages", maxSubtitleLanguages)}
		}
		langs := []string{}
		for _, l := range in {
			l, ok := languageCode(l)
			if !ok {
				return &userError{"subtitle_languages: each language is a code of 2 or 3 letters, like en"}
			}
			if !slices.Contains(langs, l) {
				langs = append(langs, l)
			}
		}
		o.SubtitleLanguages = &langs
		return nil
	}
	return &userError{"unknown setting " + key}
}

// languageCode is s in lower case, if s is 2 or 3 ASCII letters.
func languageCode(s string) (string, bool) {
	if len(s) < 2 || len(s) > 3 {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i] | 0x20; c < 'a' || c > 'z' {
			return "", false
		}
	}
	return strings.ToLower(s), true
}

func playbackSettings(l PlaybackLimits) PlaybackSettings {
	langs := slices.Clone(l.SubtitleLanguages)
	if langs == nil {
		langs = []string{}
	}
	appliesTo := l.MaxHeightAppliesTo
	if appliesTo != maxHeightAll {
		appliesTo = maxHeightConversions
	}
	return PlaybackSettings{MaxTranscodes: l.MaxTranscodes, MaxSessions: l.MaxSessions,
		MaxSessionsPerUser: l.MaxPerUser, MaxHeight: l.MaxHeight, MaxHeightAppliesTo: appliesTo,
		PreferStreamed: l.PreferStreamed, AutoSkipIntros: l.AutoSkipIntros, Passthrough: l.Passthrough, SubtitleLanguages: langs}
}

// limitDefaults are the environment's playback limits.
func (s *Service) limitDefaults() PlaybackLimits {
	if s.pb != nil {
		return s.pb.Defaults()
	}
	return s.info.Limits
}

// playbackOverrides reads the stored overrides. A row that no longer
// reads, or a value out of today's bounds, counts as not overridden.
func (s *Service) playbackOverrides(ctx context.Context) (playbackOverrides, error) {
	var raw string
	err := s.st.R.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, playbackSettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return playbackOverrides{}, nil
	}
	if err != nil {
		return playbackOverrides{}, err
	}
	var stored map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		s.log.Warn("stored playback settings unreadable; using the environment's", "err", err)
		return playbackOverrides{}, nil
	}
	var o playbackOverrides
	for key, v := range stored {
		if err := o.set(key, v); err != nil {
			s.log.Warn("stored playback setting ignored", "key", key, "err", err)
		}
	}
	return o, nil
}

// settingsBody is the limits with overrides o.
func (s *Service) settingsBody(o playbackOverrides) PlaybackSettingsBody {
	d := s.limitDefaults()
	return PlaybackSettingsBody{Settings: playbackSettings(o.apply(d)), Defaults: playbackSettings(d), Overridden: o.keys()}
}

// LoadSettings puts the stored playback overrides in force and logs the
// limits that result. Call it once, before serving.
func (s *Service) LoadSettings(ctx context.Context) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	o, err := s.playbackOverrides(ctx)
	if err != nil {
		return err
	}
	l := o.apply(s.limitDefaults())
	if s.pb != nil {
		s.pb.SetLimits(l)
	}
	s.log.Info("playback settings", "max_transcodes", l.MaxTranscodes, "max_sessions", l.MaxSessions,
		"max_sessions_per_user", l.MaxPerUser, "max_height", l.MaxHeight, "max_height_applies_to", playbackSettings(l).MaxHeightAppliesTo, "prefer_streamed", l.PreferStreamed, "auto_skip_intros", l.AutoSkipIntros, "passthrough", l.Passthrough, "subtitle_languages", l.SubtitleLanguages,
		"overridden", o.keys())
	return nil
}

// reloadSettings puts the stored playback overrides in force again, for a
// change another server sharing the database made (cluster.go), and logs
// the limits when they changed here.
func (s *Service) reloadSettings(ctx context.Context) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	o, err := s.playbackOverrides(ctx)
	if err != nil {
		return err
	}
	l := o.apply(s.limitDefaults())
	if s.pb == nil || sameLimits(s.pb.Limits(), l) {
		return nil
	}
	s.pb.SetLimits(l)
	s.log.Info("playback settings changed on another server", "max_transcodes", l.MaxTranscodes, "max_sessions", l.MaxSessions,
		"max_sessions_per_user", l.MaxPerUser, "max_height", l.MaxHeight, "prefer_streamed", l.PreferStreamed, "auto_skip_intros", l.AutoSkipIntros,
		"passthrough", l.Passthrough, "subtitle_languages", l.SubtitleLanguages, "overridden", o.keys())
	return nil
}

// sameLimits reports whether a and b are the same limits (no languages
// and an empty list alike).
func sameLimits(a, b PlaybackLimits) bool {
	if !slices.Equal(a.SubtitleLanguages, b.SubtitleLanguages) {
		return false
	}
	a.SubtitleLanguages, b.SubtitleLanguages = nil, nil
	return reflect.DeepEqual(a, b)
}

// ServerOverview is GET /api/v1/admin/server: the admin's Server page.
type ServerOverview struct {
	Version string `json:"version"`
	// StartedAt is when the server started, in Unix seconds.
	StartedAt int64              `json:"started_at"`
	BaseURL   string             `json:"base_url"`
	Playback  ServerPlaybackInfo `json:"playback"`
	SignIn    ServerSignInInfo   `json:"sign_in"`
	Storage   ServerStorageInfo  `json:"storage"`
	// DialogueSearch is dialogue search's state (dialogue.go).
	DialogueSearch DialogueStatus `json:"dialogue_search"`
	// Assistant is the "Describe it" assistant's month so far: whether it
	// is on, what it has spent and its cap (internal/assistant).
	Assistant assistant.Status `json:"assistant"`
	// The playback limits, as in PlaybackSettingsBody.
	PlaybackSettingsBody
}

// ServerPlaybackInfo says how the server plays: Available is false with no
// FFmpeg; Libplacebo is "off", "host" or "interop" (ServerInfo.Libplacebo).
// StreamedSources says whether a source of streamed copies (AIOStreams)
// is configured, enabled or not: the Server page shows prefer_streamed
// only then.
type ServerPlaybackInfo struct {
	Available       bool   `json:"available"`
	HWAccel         string `json:"hwaccel"`
	Libplacebo      string `json:"libplacebo"`
	StreamedSources bool   `json:"streamed_sources"`
}

// ServerSignInInfo says how people sign in. Password is false when no one
// signs in with a password; else PasswordHosts are the only hosts offering
// it, empty for any.
type ServerSignInInfo struct {
	OIDC             bool     `json:"oidc"`
	OIDCName         string   `json:"oidc_name"`
	OIDCIssuer       string   `json:"oidc_issuer"`
	OIDCCreateUsers  bool     `json:"oidc_create_users"`
	OIDCRequireGroup bool     `json:"oidc_require_group"`
	Password         bool     `json:"password"`
	PasswordHosts    []string `json:"password_hosts"`
}

// ServerStorageInfo says where the server keeps things. ImageCacheBytes
// is the image cache's size now; absent with no cache.
type ServerStorageInfo struct {
	DataDir              string `json:"data_dir"`
	TranscodeDir         string `json:"transcode_dir"`
	ImageCacheDir        string `json:"image_cache_dir"`
	ImageCacheLimitBytes int64  `json:"image_cache_limit_bytes"`
	ImageCacheBytes      *int64 `json:"image_cache_bytes,omitempty"`
}

func (s *Service) serverOverview(w http.ResponseWriter, r *http.Request) {
	o, err := s.playbackOverrides(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var streamed bool
	if err := s.st.R.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM sources WHERE kind = ?)`, aiostreams.Kind).Scan(&streamed); err != nil {
		s.internalError(w, r, err)
		return
	}
	hosts := slices.Clone(s.info.PasswordHosts)
	if hosts == nil {
		hosts = []string{}
	}
	out := ServerOverview{
		Version: s.version, StartedAt: s.info.StartedAt.Unix(), BaseURL: s.baseURL,
		Playback: ServerPlaybackInfo{
			Available: s.pb != nil && s.pb.Manager != nil && s.pb.Prober != nil && s.pb.Relay != nil,
			HWAccel:   s.info.HWAccel, Libplacebo: s.info.Libplacebo, StreamedSources: streamed,
		},
		SignIn: ServerSignInInfo{OIDC: s.info.OIDC, OIDCName: s.info.OIDCName, OIDCIssuer: s.info.OIDCIssuer,
			OIDCCreateUsers: s.info.OIDCCreateUsers, OIDCRequireGroup: s.info.OIDCRequireGroup,
			Password: !s.info.PasswordOff, PasswordHosts: hosts},
		Storage: ServerStorageInfo{DataDir: s.info.DataDir, TranscodeDir: s.info.TranscodeDir,
			ImageCacheDir: s.imageDir, ImageCacheLimitBytes: s.imageMax},
		PlaybackSettingsBody: s.settingsBody(o),
	}
	if n, ok := s.img.cache.bytes(); ok {
		out.Storage.ImageCacheBytes = &n
	}
	if out.DialogueSearch, err = s.dialogueStatus(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}
	if s.assistant != nil {
		if out.Assistant, err = s.assistant.Status(r.Context()); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// putPlaybackSettings is PUT /api/v1/admin/settings/playback: the body has
// the keys to change, each with its new value or null to go back to the
// environment's. The change is stored, then in force for new plays.
func (s *Service) putPlaybackSettings(w http.ResponseWriter, r *http.Request) {
	var req map[string]json.RawMessage
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	o, err := s.playbackOverrides(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	changed := make([]string, 0, len(req))
	for key, raw := range req {
		if err := o.set(key, raw); err != nil {
			s.writeErr(w, r, err)
			return
		}
		changed = append(changed, key)
	}
	slices.Sort(changed)
	if _, err := s.st.W.ExecContext(r.Context(), `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, playbackSettingsKey, mustJSON(o)); err != nil {
		s.internalError(w, r, err)
		return
	}
	l := o.apply(s.limitDefaults())
	if s.pb != nil {
		s.pb.SetLimits(l)
	}
	s.cluster.Wake(wakeConfig, configSettings)
	u := currentUser(r)
	s.log.Info("playback settings changed", "by", u.Username, "user_id", u.ID, "changed", changed,
		"max_transcodes", l.MaxTranscodes, "max_sessions", l.MaxSessions, "max_sessions_per_user", l.MaxPerUser,
		"max_height", l.MaxHeight, "max_height_applies_to", playbackSettings(l).MaxHeightAppliesTo, "prefer_streamed", l.PreferStreamed, "auto_skip_intros", l.AutoSkipIntros, "passthrough", l.Passthrough, "subtitle_languages", l.SubtitleLanguages, "overridden", o.keys())
	httpapi.JSON(w, http.StatusOK, s.settingsBody(o))
}
