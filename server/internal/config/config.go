// Package config reads the server's settings from the environment.
//
// Every setting is an environment variable starting with REELTINEE_, so a
// container needs no config file. Secrets (the OIDC client secret, source
// credentials) also arrive this way and are never logged.
package config

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config is the server's settings.
type Config struct {
	// Listen is the address the HTTP server listens on.
	Listen string
	// MetricsListen is the address the usage metrics (Prometheus text, at
	// /metrics) are served on: a private port, never the public one. Empty
	// serves none (REELTINEE_METRICS_LISTEN).
	MetricsListen string
	// DataDir holds the database and everything else the server writes.
	DataDir string
	// DatabaseURL (REELTINEE_DATABASE_URL), a postgres:// URL, puts the
	// database in Postgres instead of the SQLite file in DataDir: for
	// running more than one server. Empty is SQLite.
	DatabaseURL string
	// SecretKeyFile (REELTINEE_SECRET_KEY_FILE) holds the server key, 64 hex
	// digits, for servers sharing a database (a mounted Secret). Empty is
	// secret.key in DataDir, created on first start.
	SecretKeyFile string
	// BaseURL is where people reach the server, e.g. https://tv.example.org.
	// Sign-in redirects and signed video URLs are built from it.
	BaseURL *url.URL
	// LogLevel is debug, info, warn or error.
	LogLevel string
	// TrustedProxies are the reverse proxies whose X-Forwarded-For is
	// believed when working out a client's address (for rate limiting).
	TrustedProxies []netip.Prefix
	// PasswordLoginOff is set when no one signs in with a password, at any
	// host (REELTINEE_PASSWORD_LOGIN=false); only OIDC and pairing remain.
	PasswordLoginOff bool
	// Profiles switches nested profiles on (REELTINEE_PROFILES; off by
	// default until households are merged; server/docs/profiles.md):
	// GET /api/v1/server lists the "profiles" capability and the
	// /api/v1/profiles endpoints answer.
	Profiles bool
	// PasswordLoginHosts, if set, are the only Host headers (lowercase,
	// "host" or "host:port") that may sign in with a password; empty is any.
	PasswordLoginHosts []string
	// DelegateHosts are the only Host headers (as PasswordLoginHosts, with
	// "private") at which delegates are answered (REELTINEE_DELEGATE_HOSTS;
	// internal/agentapi delegate.go); empty is none.
	DelegateHosts []string

	// WebDir, if set, is a built web app (web/dist) served from disk instead
	// of the copy embedded in the binary; for developing the web app.
	WebDir string

	// ImageCacheDir keeps the posters and logos fetched from sources;
	// DataDir/images unless set. ImageCacheMB is its size cap in MiB; 0
	// for none.
	ImageCacheDir string
	ImageCacheMB  int

	// Recommendations turns on "More like this" on detail pages and
	// Home's "Because you watched" rows; RecommendationRows is how many
	// such rows Home shows (0 for none, at most 5).
	Recommendations    bool
	RecommendationRows int
	// CommunitySkipTimes asks IntroDB and SkipDB for skip markers where
	// a title's source has none.
	CommunitySkipTimes bool
	// DialogueSearch indexes films' and episodes' subtitles so Search
	// finds a remembered line (REELTINEE_DIALOGUE_SEARCH; on by default).
	DialogueSearch bool

	// LogKeepDays is how long a log a member's app sent (Settings, About,
	// Send Log; api/diagnostics.go) is kept, 1 to 90 days.
	LogKeepDays int

	// Admin is the first administrator, created at startup only while the
	// database has no users. Admin.Password is never logged.
	Admin Admin

	OIDC OIDC

	Playback Playback

	// MDBListAPIKey, if set, is an MDBList API key: IMDb, Rotten Tomatoes
	// and TMDb scores are fetched for films and series (see package
	// ratings). Never logged.
	MDBListAPIKey string
	DVR           DVR
	Downloads     Downloads

	// SeerrURL and SeerrTokenFile turn on "Keep in the library" for
	// streamed films and series: the base URL of the proxy in front of
	// Seerr that makes each request as the member, and a file holding
	// Reeltinee's credential for it (read on each call, never logged). Off
	// unless both are set (see package seerr).
	SeerrURL, SeerrTokenFile string

	// APNs sends "Ready for you" items to iPhones and iPads (see
	// internal/push); off unless the key file, key ID and team ID are set.
	APNs APNs

	// Assistant is "Describe it": members find a title by describing it
	// (internal/assistant); off unless an Anthropic API key is set.
	Assistant Assistant
}

// MaxAssistantCapUSD is the most REELTINEE_ASSISTANT_MONTHLY_CAP_USD may be.
// Raising it is a change to this code, not to a setting.
const MaxAssistantCapUSD = 15

// Assistant is the "Describe it" assistant's settings
// (REELTINEE_ANTHROPIC_API_KEY or REELTINEE_ANTHROPIC_API_KEY_FILE, and
// REELTINEE_ASSISTANT_MONTHLY_CAP_USD).
type Assistant struct {
	// APIKey is the Anthropic API key, or KeyFile a file holding it (read
	// once at start by Key). A secret: never logged, never in an error.
	APIKey, KeyFile string
	// MonthlyCapUSD is the most the assistant may spend in a UTC calendar
	// month, in US dollars: more than 0, at most MaxAssistantCapUSD.
	MonthlyCapUSD float64
}

// On reports whether a key is configured.
func (a Assistant) On() bool { return a.APIKey != "" || a.KeyFile != "" }

// Key is the API key: APIKey, or KeyFile's contents trimmed. An error
// names the file, never what it holds.
func (a Assistant) Key() (string, error) {
	if a.APIKey != "" {
		return a.APIKey, nil
	}
	if a.KeyFile == "" {
		return "", nil
	}
	b, err := os.ReadFile(a.KeyFile)
	if err != nil {
		return "", fmt.Errorf("REELTINEE_ANTHROPIC_API_KEY_FILE: %w", err)
	}
	k := strings.TrimSpace(string(b))
	if k == "" {
		return "", errors.New("REELTINEE_ANTHROPIC_API_KEY_FILE: the file is empty")
	}
	return k, nil
}

// Downloads are the offline downloads' settings a server starts with
// (REELTINEE_DOWNLOADS_*); an admin can change the first three while the
// server runs (Settings, Downloads).
type Downloads struct {
	// Enabled is the server's switch for saving titles for offline.
	Enabled bool
	// MaxHeight is the tallest copy a member may save: 720 or 1080.
	MaxHeight int
	// KeepDays is how long a ready copy is kept for devices to fetch.
	KeepDays int
	// Path is where copies are kept when the DVR records with Dispatcharr
	// (otherwise they are kept in the DVR's storage, under downloads/);
	// DataDir/downloads unless set.
	Path string
}

// APNs is Apple Push Notification service token authentication: a .p8
// signing key from the Apple Developer account (read once at start, never
// logged), its key ID, the team ID and the app's bundle ID.
type APNs struct {
	KeyFile, KeyID, TeamID, Topic string
}

// On reports whether push is configured.
func (a APNs) On() bool { return a.KeyFile != "" && a.KeyID != "" && a.TeamID != "" }

// DVR is the recording settings a server starts with (REELTINEE_DVR_*). An
// admin can change each of them while the server runs (Settings, DVR);
// what an admin saves wins over these.
type DVR struct {
	// Enabled turns the DVR on; it works only once a source has a
	// recorder (an IPTV source with a Dispatcharr API key).
	Enabled bool
	// Record is who may record: everyone, admins or per_user.
	Record string
	// Visibility is who sees a recording: shared (everyone who can see
	// its channel), private (whoever recorded it, and admins) or
	// per_recording (the one recording chooses).
	Visibility string
	// RetentionDays deletes a recording that many days after it
	// finished; 0 keeps it until deleted. RetentionGB deletes the
	// oldest finished recordings while they take more; 0 for no cap.
	RetentionDays, RetentionGB int
	// Series allows series rules (every airing, or new ones only).
	Series bool
	// PaddingBefore and PaddingAfter are minutes recorded before a
	// program starts and after it ends.
	PaddingBefore, PaddingAfter int
	// CommercialSkip is off, or recorder: Reeltinee asks the recorder to
	// find the commercials once a recording finishes.
	CommercialSkip string
	// MaxConcurrent is how many recordings may run at once on a source;
	// 0 for its stream limit less one kept for live TV, or no limit
	// when it has none.
	MaxConcurrent int
	// QuotaRecordings and QuotaGB cap each user's scheduled recordings
	// and the space their finished ones take; 0 for none.
	QuotaRecordings, QuotaGB int
	// Storage is what records: "dispatcharr" (Dispatcharr's DVR, for a
	// source with a dvr_api_key), or Reeltinee's own recorder writing to
	// "s3" (S3) or "filesystem" (Path, a local or mounted directory).
	Storage string
	Path    string
	S3      DVRS3
}

// DVRS3 is the bucket Reeltinee's recorder writes to with Storage "s3"
// (REELTINEE_DVR_S3_*). Prefix starts every key and ends in "/".
type DVRS3 struct {
	Endpoint, Region, Bucket     string
	AccessKeyID, SecretAccessKey string
	Prefix                       string
	PathStyle                    bool
}

// Playback is how the server runs FFmpeg.
type Playback struct {
	// TranscodeDir is FFmpeg's scratch space, one directory per session;
	// DataDir/transcode unless set.
	TranscodeDir string
	// FFmpeg and FFprobe are the programs, looked up on PATH unless they
	// are paths.
	FFmpeg, FFprobe string
	// HWAccel is the video encoder: none, nvenc, vaapi or qsv.
	HWAccel string
	// VAAPIDevice is the render node for vaapi; the playback package's
	// default if empty.
	VAAPIDevice string
	// Libplacebo is HDR tone mapping on the GPU for nvenc: auto (when the
	// startup check finds Vulkan working), host (likewise, but never
	// sharing frames between CUDA and Vulkan) or off (on the CPU).
	Libplacebo string
	// Limits; 0 for none. The defaults suit one household on one mid-range
	// GPU (about four conversions at once). MaxSessionsPerUser stops a user's oldest session
	// when they start one more.
	MaxSessions, MaxSessionsPerUser, MaxTranscodes int
	// MaxHeight is the tallest picture a conversion writes; 0 for no
	// limit. It defaults to 1080 with HWAccel none: libx264 on the CPU
	// can't encode 2160p in real time, and its frames and lookahead at
	// that size passed 4 GiB.
	MaxHeight int
	// MaxHeightAppliesTo is what MaxHeight limits: MaxHeightConversions
	// (the default), only the pictures conversions write, so a device
	// that plays a taller picture as it is is given it; or MaxHeightAll,
	// every play, converting a taller picture even for such a device.
	MaxHeightAppliesTo string
	// PreferStreamed plays a streamed copy of an owned film or episode
	// that the device plays without a video conversion, when
	// the owned copy would need one: it saves the GPU, not the upload.
	// Off by default; off, the owned copy always wins.
	PreferStreamed bool
	// StreamedTrickplay makes seek-bar preview thumbnails of a streamed
	// copy that has none, a sheet at a time as players ask, each
	// thumbnail read from one keyframe of the stream. On by default.
	// TrickplayCacheDir keeps the sheets (DataDir/trickplay unless set),
	// up to TrickplayCacheMB MiB; 0 for no cap.
	StreamedTrickplay bool
	TrickplayCacheDir string
	TrickplayCacheMB  int
	// AutoSkipIntros skips an episode's intro by itself, for everyone who
	// hasn't chosen otherwise in their own settings. Off
	// by default: players offer a Skip intro button.
	AutoSkipIntros bool
	// Passthrough relays a channel's HLS as the provider serves it, with
	// no FFmpeg, when the device plays it as it is. On by
	// default; off (REELTINEE_PASSTHROUGH=off), every channel is read by
	// FFmpeg, as before passthrough.
	Passthrough bool
	// LiveWarm is which channels are probed ahead of a channel change,
	// when a player names the ones beside the channel it plays
	// (REELTINEE_LIVE_WARM): LiveWarmLimited (the default), only on a
	// source that knows its stream limit, with two connections to spare;
	// LiveWarmOn, on every source; LiveWarmOff, none.
	LiveWarm string
	// SubtitleLanguages are the only subtitle languages offered and
	// converted (ISO 639 codes); all of them if empty.
	SubtitleLanguages []string
	// LiveWindow is how much of a channel FFmpeg's live playlist keeps:
	// how far back a viewer can pause and rewind live TV
	// (REELTINEE_LIVE_WINDOW). It costs disk in the transcode directory
	// for each live session, at the channel's bitrate. A passed-through
	// channel keeps the provider's window. Zero is the default, 3 minutes.
	LiveWindow time.Duration
	// CUDACacheDir is where the NVIDIA driver keeps the CUDA filters'
	// compiled kernels (see startPlayback).
	CUDACacheDir string
}

// The values of Playback.LiveWarm (REELTINEE_LIVE_WARM).
const (
	LiveWarmOff     = "off"
	LiveWarmLimited = "limited"
	LiveWarmOn      = "on"
)

// The values of Playback.MaxHeightAppliesTo (REELTINEE_MAX_HEIGHT_APPLIES_TO).
const (
	MaxHeightConversions = "conversions"
	MaxHeightAll         = "all"
)

// Admin is the first-run administrator account.
type Admin struct {
	Username string
	Password string
}

// OIDC is the optional OpenID Connect provider (e.g. Pocket ID).
type OIDC struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	// Name is what people see the provider called, as in "Sign in with
	// <Name>" (REELTINEE_OIDC_NAME).
	Name string
	// CreateUsers lets a person the provider signs in, but Reeltinee doesn't
	// know yet, get an account on their first sign-in.
	CreateUsers bool
	// RequireGroup admits only people in at least one provider group that
	// maps to a Reeltinee group, at sign-in and at every re-check. It defaults
	// to CreateUsers.
	RequireGroup bool
}

// Enabled reports whether OIDC sign-in is configured.
func (o OIDC) Enabled() bool { return o.Issuer != "" && o.ClientID != "" }

// DatabasePath is the SQLite file inside DataDir.
func (c Config) DatabasePath() string { return filepath.Join(c.DataDir, Database) }

// DatabaseTarget is what store.Open opens: DatabaseURL when set, else the
// SQLite file.
func (c Config) DatabaseTarget() string {
	if c.DatabaseURL != "" {
		return c.DatabaseURL
	}
	return c.DatabasePath()
}

// The bounds of REELTINEE_LIVE_WINDOW: under a minute leaves too few
// segments for a player joining late, and 6 hours of a channel is tens of
// gigabytes per session.
const (
	MinLiveWindow = time.Minute
	MaxLiveWindow = 6 * time.Hour
)

// Database is the database's file name in the data directory.
const Database = "reeltinee.db"

// FromEnv reads the configuration from the environment.
func FromEnv() (Config, error) { return Load(os.Getenv) }

// Load reads the configuration through getenv, so tests can supply their own.
func Load(getenv func(string) string) (Config, error) {
	get := func(key, fallback string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return fallback
	}
	c := Config{
		Listen:        get("REELTINEE_LISTEN", ":8080"),
		MetricsListen: get("REELTINEE_METRICS_LISTEN", ""),
		DataDir:       get("REELTINEE_DATA_DIR", "/data"),
		// A secret: never logged.
		DatabaseURL:   get("REELTINEE_DATABASE_URL", ""),
		SecretKeyFile: get("REELTINEE_SECRET_KEY_FILE", ""),
		LogLevel:      strings.ToLower(get("REELTINEE_LOG_LEVEL", "info")),
		WebDir:        get("REELTINEE_WEB_DIR", ""),
		OIDC: OIDC{
			Issuer:       get("REELTINEE_OIDC_ISSUER", ""),
			ClientID:     get("REELTINEE_OIDC_CLIENT_ID", ""),
			ClientSecret: get("REELTINEE_OIDC_CLIENT_SECRET", ""),
		},
		MDBListAPIKey: get("REELTINEE_MDBLIST_API_KEY", ""),
		Assistant: Assistant{
			// A secret: never logged, never repeated in an error.
			APIKey:  get("REELTINEE_ANTHROPIC_API_KEY", ""),
			KeyFile: get("REELTINEE_ANTHROPIC_API_KEY_FILE", ""),
		},
		SeerrURL:       get("REELTINEE_SEERR_URL", ""),
		SeerrTokenFile: get("REELTINEE_SEERR_TOKEN_FILE", ""),
		APNs: APNs{
			KeyFile: get("REELTINEE_APNS_KEY_FILE", ""),
			KeyID:   get("REELTINEE_APNS_KEY_ID", ""),
			TeamID:  get("REELTINEE_APNS_TEAM_ID", ""),
			Topic:   get("REELTINEE_APNS_TOPIC", "io.github.reeltinee.app"),
		},
		Admin: Admin{
			Username: get("REELTINEE_ADMIN_USERNAME", ""),
			// Not trimmed: a password may start or end with a space.
			Password: getenv("REELTINEE_ADMIN_PASSWORD"),
		},
	}
	var errs []error
	boolean := func(key string, fallback bool) bool {
		v := get(key, "")
		if v == "" {
			return fallback
		}
		switch strings.ToLower(v) {
		case "on":
			return true
		case "off":
			return false
		}
		b, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: want true or false, got %q", key, v))
		}
		return b
	}
	count := func(key string, def int) int {
		v := get(key, "")
		if v == "" {
			return def
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			errs = append(errs, fmt.Errorf("%s: want a whole number, 0 for no limit, got %q", key, v))
		}
		return max(n, 0)
	}
	c.ImageCacheDir = get("REELTINEE_IMAGE_CACHE_DIR", filepath.Join(c.DataDir, "images"))
	c.ImageCacheMB = count("REELTINEE_IMAGE_CACHE_MB", 512)
	c.Recommendations = boolean("REELTINEE_RECOMMENDATIONS", true)
	c.CommunitySkipTimes = boolean("REELTINEE_COMMUNITY_SKIP_TIMES", true)
	c.DialogueSearch = boolean("REELTINEE_DIALOGUE_SEARCH", true)
	if c.RecommendationRows = count("REELTINEE_RECOMMENDATION_ROWS", 1); c.RecommendationRows > 5 {
		errs = append(errs, fmt.Errorf("REELTINEE_RECOMMENDATION_ROWS: want 0 to 5, got %d", c.RecommendationRows))
	}
	if c.LogKeepDays = count("REELTINEE_LOG_KEEP_DAYS", 14); c.LogKeepDays < 1 || c.LogKeepDays > 90 {
		errs = append(errs, fmt.Errorf("REELTINEE_LOG_KEEP_DAYS: want 1 to 90, got %d", c.LogKeepDays))
	}
	if c.Assistant.APIKey != "" && c.Assistant.KeyFile != "" {
		errs = append(errs, errors.New("REELTINEE_ANTHROPIC_API_KEY and REELTINEE_ANTHROPIC_API_KEY_FILE: set one, not both"))
	}
	c.Assistant.MonthlyCapUSD = MaxAssistantCapUSD
	if v := get("REELTINEE_ASSISTANT_MONTHLY_CAP_USD", ""); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		switch {
		case err != nil || math.IsNaN(f) || math.IsInf(f, 0):
			errs = append(errs, fmt.Errorf("REELTINEE_ASSISTANT_MONTHLY_CAP_USD: want US dollars such as 5 or 7.50, got %q", v))
		case f <= 0 || f > MaxAssistantCapUSD:
			errs = append(errs, fmt.Errorf("REELTINEE_ASSISTANT_MONTHLY_CAP_USD: want more than 0 and at most %d (raising the most is a code change), got %q", MaxAssistantCapUSD, v))
		default:
			c.Assistant.MonthlyCapUSD = f
		}
	}
	if c.DatabaseURL != "" && !strings.HasPrefix(c.DatabaseURL, "postgres://") && !strings.HasPrefix(c.DatabaseURL, "postgresql://") {
		// The value may hold a password: not repeated.
		errs = append(errs, errors.New("REELTINEE_DATABASE_URL: want a postgres:// URL"))
	}
	c.Playback = Playback{
		TranscodeDir:       get("REELTINEE_TRANSCODE_DIR", filepath.Join(c.DataDir, "transcode")),
		CUDACacheDir:       filepath.Join(c.DataDir, "cuda-cache"),
		FFmpeg:             get("REELTINEE_FFMPEG", "ffmpeg"),
		FFprobe:            get("REELTINEE_FFPROBE", "ffprobe"),
		HWAccel:            strings.ToLower(get("REELTINEE_HWACCEL", "none")),
		VAAPIDevice:        get("REELTINEE_VAAPI_DEVICE", ""),
		Libplacebo:         strings.ToLower(get("REELTINEE_LIBPLACEBO", "auto")),
		MaxSessions:        count("REELTINEE_MAX_SESSIONS", 16),
		MaxSessionsPerUser: count("REELTINEE_MAX_SESSIONS_PER_USER", 3),
		MaxTranscodes:      count("REELTINEE_MAX_TRANSCODES", 4),
	}
	defaultHeight := 0
	if c.Playback.HWAccel == "none" {
		defaultHeight = 1080
	}
	c.Playback.MaxHeight = count("REELTINEE_MAX_HEIGHT", defaultHeight)
	c.Playback.MaxHeightAppliesTo = strings.ToLower(get("REELTINEE_MAX_HEIGHT_APPLIES_TO", MaxHeightConversions))
	c.Playback.PreferStreamed = boolean("REELTINEE_PREFER_STREAMED", false)
	c.Playback.StreamedTrickplay = boolean("REELTINEE_STREAMED_TRICKPLAY", true)
	c.Playback.TrickplayCacheDir = get("REELTINEE_TRICKPLAY_CACHE_DIR", filepath.Join(c.DataDir, "trickplay"))
	c.Playback.TrickplayCacheMB = count("REELTINEE_TRICKPLAY_CACHE_MB", 1024)
	c.Playback.AutoSkipIntros = boolean("REELTINEE_AUTO_SKIP_INTROS", false)
	c.Playback.Passthrough = boolean("REELTINEE_PASSTHROUGH", true)
	c.Playback.LiveWarm = strings.ToLower(get("REELTINEE_LIVE_WARM", LiveWarmLimited))
	if v := get("REELTINEE_LIVE_WINDOW", ""); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < MinLiveWindow || d > MaxLiveWindow {
			errs = append(errs, fmt.Errorf("REELTINEE_LIVE_WINDOW: want a duration from %v to %v such as 30m, got %q", MinLiveWindow, MaxLiveWindow, v))
		} else {
			c.Playback.LiveWindow = d
		}
	}
	for _, l := range strings.FieldsFunc(get("REELTINEE_SUBTITLE_LANGUAGES", ""), func(r rune) bool { return r == ',' || r == ' ' }) {
		c.Playback.SubtitleLanguages = append(c.Playback.SubtitleLanguages, strings.ToLower(l))
	}
	switch c.Playback.HWAccel {
	case "none", "nvenc", "vaapi", "qsv":
	default:
		errs = append(errs, fmt.Errorf("REELTINEE_HWACCEL: want none, nvenc, vaapi or qsv, got %q", c.Playback.HWAccel))
	}
	switch c.Playback.MaxHeightAppliesTo {
	case MaxHeightConversions, MaxHeightAll:
	default:
		errs = append(errs, fmt.Errorf("REELTINEE_MAX_HEIGHT_APPLIES_TO: want conversions or all, got %q", c.Playback.MaxHeightAppliesTo))
	}
	switch c.Playback.LiveWarm {
	case LiveWarmOff, LiveWarmLimited, LiveWarmOn:
	default:
		errs = append(errs, fmt.Errorf("REELTINEE_LIVE_WARM: want off, limited or on, got %q", c.Playback.LiveWarm))
	}
	switch c.Playback.Libplacebo {
	case "auto", "host", "off":
	default:
		errs = append(errs, fmt.Errorf("REELTINEE_LIBPLACEBO: want auto, host or off, got %q", c.Playback.Libplacebo))
	}
	c.DVR = DVR{
		Enabled:         boolean("REELTINEE_DVR_ENABLED", true),
		Record:          strings.ToLower(get("REELTINEE_DVR_RECORD", "everyone")),
		Visibility:      strings.ToLower(get("REELTINEE_DVR_VISIBILITY", "shared")),
		RetentionDays:   count("REELTINEE_DVR_RETENTION_DAYS", 14),
		RetentionGB:     count("REELTINEE_DVR_RETENTION_GB", 0),
		Series:          boolean("REELTINEE_DVR_SERIES", true),
		PaddingBefore:   count("REELTINEE_DVR_PADDING_BEFORE", 1),
		PaddingAfter:    count("REELTINEE_DVR_PADDING_AFTER", 2),
		CommercialSkip:  strings.ToLower(get("REELTINEE_DVR_COMMERCIAL_SKIP", "off")),
		MaxConcurrent:   count("REELTINEE_DVR_MAX_CONCURRENT", 0),
		QuotaRecordings: count("REELTINEE_DVR_QUOTA_RECORDINGS", 0),
		QuotaGB:         count("REELTINEE_DVR_QUOTA_GB", 0),
		Storage:         strings.ToLower(get("REELTINEE_DVR_STORAGE", "dispatcharr")),
		Path:            get("REELTINEE_DVR_PATH", ""),
	}
	c.Downloads = Downloads{
		Enabled:   boolean("REELTINEE_DOWNLOADS_ENABLED", true),
		MaxHeight: count("REELTINEE_DOWNLOADS_MAX_HEIGHT", 1080),
		KeepDays:  count("REELTINEE_DOWNLOADS_KEEP_DAYS", 7),
		Path:      get("REELTINEE_DOWNLOADS_PATH", filepath.Join(c.DataDir, "downloads")),
	}
	if c.Downloads.MaxHeight != 720 && c.Downloads.MaxHeight != 1080 {
		errs = append(errs, fmt.Errorf("REELTINEE_DOWNLOADS_MAX_HEIGHT: want 720 or 1080, got %d", c.Downloads.MaxHeight))
	}
	if c.Downloads.KeepDays < 1 || c.Downloads.KeepDays > 30 {
		errs = append(errs, fmt.Errorf("REELTINEE_DOWNLOADS_KEEP_DAYS: want 1 to 30, got %d", c.Downloads.KeepDays))
	}
	switch c.DVR.Storage {
	case "dispatcharr":
	case "filesystem":
		if c.DVR.Path == "" {
			errs = append(errs, errors.New("REELTINEE_DVR_STORAGE=filesystem needs REELTINEE_DVR_PATH"))
		}
	case "s3":
		c.DVR.S3 = DVRS3{Endpoint: get("REELTINEE_DVR_S3_ENDPOINT", ""), Region: get("REELTINEE_DVR_S3_REGION", ""),
			Bucket: get("REELTINEE_DVR_S3_BUCKET", ""), AccessKeyID: get("REELTINEE_DVR_S3_ACCESS_KEY_ID", ""),
			SecretAccessKey: get("REELTINEE_DVR_S3_SECRET_ACCESS_KEY", ""),
			Prefix:          strings.Trim(get("REELTINEE_DVR_S3_PREFIX", "recordings/"), "/") + "/",
			PathStyle:       boolean("REELTINEE_DVR_S3_PATH_STYLE", false)}
		if c.DVR.S3.Prefix == "/" {
			c.DVR.S3.Prefix = ""
		}
		for name, v := range map[string]string{"ENDPOINT": c.DVR.S3.Endpoint, "REGION": c.DVR.S3.Region,
			"BUCKET": c.DVR.S3.Bucket, "ACCESS_KEY_ID": c.DVR.S3.AccessKeyID, "SECRET_ACCESS_KEY": c.DVR.S3.SecretAccessKey} {
			if v == "" {
				errs = append(errs, fmt.Errorf("REELTINEE_DVR_STORAGE=s3 needs REELTINEE_DVR_S3_%s", name))
			}
		}
	default:
		errs = append(errs, fmt.Errorf("REELTINEE_DVR_STORAGE: want dispatcharr, s3 or filesystem, got %q", c.DVR.Storage))
	}
	switch c.DVR.Record {
	case "everyone", "admins", "per_user":
	default:
		errs = append(errs, fmt.Errorf("REELTINEE_DVR_RECORD: want everyone, admins or per_user, got %q", c.DVR.Record))
	}
	switch c.DVR.Visibility {
	case "shared", "private", "per_recording":
	default:
		errs = append(errs, fmt.Errorf("REELTINEE_DVR_VISIBILITY: want shared, private or per_recording, got %q", c.DVR.Visibility))
	}
	switch c.DVR.CommercialSkip {
	case "off", "recorder":
	default:
		errs = append(errs, fmt.Errorf("REELTINEE_DVR_COMMERCIAL_SKIP: want off or recorder, got %q", c.DVR.CommercialSkip))
	}
	c.OIDC.Name = get("REELTINEE_OIDC_NAME", "SSO")
	c.OIDC.CreateUsers = boolean("REELTINEE_OIDC_CREATE_USERS", true)
	// Creating accounts for whoever the provider signs in is safe only if
	// they must also be in a mapped group, so that is the default with it.
	c.OIDC.RequireGroup = boolean("REELTINEE_OIDC_REQUIRE_GROUP", c.OIDC.CreateUsers)
	for _, p := range strings.FieldsFunc(get("REELTINEE_TRUSTED_PROXIES", ""), func(r rune) bool { return r == ',' || r == ' ' }) {
		prefix, err := netip.ParsePrefix(p)
		if err != nil {
			addr, aerr := netip.ParseAddr(p)
			if aerr != nil {
				errs = append(errs, fmt.Errorf("REELTINEE_TRUSTED_PROXIES: %q is not an address or CIDR", p))
				continue
			}
			prefix = netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen())
		}
		c.TrustedProxies = append(c.TrustedProxies, prefix.Masked())
	}
	for _, h := range strings.FieldsFunc(get("REELTINEE_PASSWORD_LOGIN_HOSTS", ""), func(r rune) bool { return r == ',' || r == ' ' }) {
		c.PasswordLoginHosts = append(c.PasswordLoginHosts, strings.ToLower(h))
	}
	for _, h := range strings.FieldsFunc(get("REELTINEE_DELEGATE_HOSTS", ""), func(r rune) bool { return r == ',' || r == ' ' }) {
		c.DelegateHosts = append(c.DelegateHosts, strings.ToLower(h))
	}
	c.PasswordLoginOff = !boolean("REELTINEE_PASSWORD_LOGIN", true)
	c.Profiles = boolean("REELTINEE_PROFILES", false)
	if c.PasswordLoginOff && !c.OIDC.Enabled() {
		// Pairing needs someone already signed in to approve the code.
		errs = append(errs, errors.New("REELTINEE_PASSWORD_LOGIN=false needs an OIDC provider (REELTINEE_OIDC_ISSUER and REELTINEE_OIDC_CLIENT_ID), or no one could sign in"))
	}
	if (c.Admin.Username == "") != (c.Admin.Password == "") {
		errs = append(errs, errors.New("REELTINEE_ADMIN_USERNAME and REELTINEE_ADMIN_PASSWORD are set together or not at all"))
	}
	base := get("REELTINEE_BASE_URL", "http://localhost:8080")
	u, err := url.Parse(strings.TrimRight(base, "/"))
	switch {
	case err != nil:
		errs = append(errs, fmt.Errorf("REELTINEE_BASE_URL: %w", err))
	case u.Scheme != "http" && u.Scheme != "https", u.Host == "":
		errs = append(errs, fmt.Errorf("REELTINEE_BASE_URL: want http(s)://host, got %q", base))
	default:
		c.BaseURL = u
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("REELTINEE_LOG_LEVEL: want debug, info, warn or error, got %q", c.LogLevel))
	}
	if (c.OIDC.Issuer == "") != (c.OIDC.ClientID == "") {
		errs = append(errs, errors.New("REELTINEE_OIDC_ISSUER and REELTINEE_OIDC_CLIENT_ID are set together or not at all"))
	}
	return c, errors.Join(errs...)
}
