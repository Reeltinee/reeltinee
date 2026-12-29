package config

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaults(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != ":8080" || c.DataDir != "/data" || c.LogLevel != "info" {
		t.Errorf("defaults: %+v", c)
	}
	if c.BaseURL.String() != "http://localhost:8080" {
		t.Errorf("base URL %s", c.BaseURL)
	}
	if c.OIDC.Enabled() {
		t.Error("OIDC enabled with nothing set")
	}
	if c.DatabasePath() != "/data/reeltinee.db" {
		t.Errorf("database path %s", c.DatabasePath())
	}
}

func TestBaseURLTrailingSlash(t *testing.T) {
	c, err := Load(env(map[string]string{"REELTINEE_BASE_URL": "https://tv.example.org/"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.BaseURL.String(); got != "https://tv.example.org" {
		t.Errorf("base URL %s", got)
	}
}

func TestInvalid(t *testing.T) {
	for name, m := range map[string]map[string]string{
		"no scheme":       {"REELTINEE_BASE_URL": "tv.example.org"},
		"ftp":             {"REELTINEE_BASE_URL": "ftp://x"},
		"log level":       {"REELTINEE_LOG_LEVEL": "loud"},
		"issuer only":     {"REELTINEE_OIDC_ISSUER": "https://pocket.example"},
		"client id only":  {"REELTINEE_OIDC_CLIENT_ID": "abc"},
		"admin name only": {"REELTINEE_ADMIN_USERNAME": "root"},
		"admin pw only":   {"REELTINEE_ADMIN_PASSWORD": "secret-secret"},
		"bad bool":        {"REELTINEE_OIDC_CREATE_USERS": "maybe"},
		"bad proxy":       {"REELTINEE_TRUSTED_PROXIES": "10.0.0.0/8, nonsense"},
		"too many rows":   {"REELTINEE_RECOMMENDATION_ROWS": "6"},
		"bad recs":        {"REELTINEE_RECOMMENDATIONS": "sometimes"},
	} {
		if _, err := Load(env(m)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestAuthSettings(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !c.OIDC.CreateUsers || !c.OIDC.RequireGroup || c.Admin != (Admin{}) || len(c.TrustedProxies) != 0 {
		t.Errorf("defaults: %+v %+v %v", c.OIDC, c.Admin, c.TrustedProxies)
	}
	c, err = Load(env(map[string]string{
		"REELTINEE_ADMIN_USERNAME":     "root",
		"REELTINEE_ADMIN_PASSWORD":     " spaced password ",
		"REELTINEE_OIDC_CREATE_USERS":  "false",
		"REELTINEE_OIDC_REQUIRE_GROUP": "1",
		"REELTINEE_TRUSTED_PROXIES":    "10.0.0.0/8, 192.168.1.5 fd00::/8",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Admin.Username != "root" || c.Admin.Password != " spaced password " {
		t.Errorf("admin %+v", c.Admin)
	}
	if c.OIDC.CreateUsers || !c.OIDC.RequireGroup {
		t.Errorf("oidc %+v", c.OIDC)
	}
	var got []string
	for _, p := range c.TrustedProxies {
		got = append(got, p.String())
	}
	if strings.Join(got, " ") != "10.0.0.0/8 192.168.1.5/32 fd00::/8" {
		t.Errorf("proxies %v", got)
	}
}

func TestRequireGroupFollowsCreateUsers(t *testing.T) {
	for _, tc := range []struct {
		create, require string
		want            bool
	}{
		{"", "", true},
		{"true", "", true},
		{"false", "", false},
		{"true", "false", false},
		{"false", "true", true},
	} {
		c, err := Load(env(map[string]string{"REELTINEE_OIDC_CREATE_USERS": tc.create, "REELTINEE_OIDC_REQUIRE_GROUP": tc.require}))
		if err != nil {
			t.Fatal(err)
		}
		if c.OIDC.RequireGroup != tc.want {
			t.Errorf("create=%q require=%q: RequireGroup %v", tc.create, tc.require, c.OIDC.RequireGroup)
		}
	}
}

func TestPasswordLoginOff(t *testing.T) {
	if _, err := Load(env(map[string]string{"REELTINEE_PASSWORD_LOGIN": "false"})); err == nil {
		t.Error("passwords off without OIDC accepted")
	}
	oidc := map[string]string{"REELTINEE_PASSWORD_LOGIN": "false", "REELTINEE_OIDC_ISSUER": "https://id.example.test",
		"REELTINEE_OIDC_CLIENT_ID": "klieg", "REELTINEE_OIDC_CLIENT_SECRET": "x"}
	c, err := Load(env(oidc))
	if err != nil {
		t.Fatal(err)
	}
	if !c.PasswordLoginOff || c.OIDC.Name != "SSO" {
		t.Errorf("off %v, name %q", c.PasswordLoginOff, c.OIDC.Name)
	}
	oidc["REELTINEE_OIDC_NAME"] = "Pocket ID"
	if c, _ := Load(env(oidc)); c.OIDC.Name != "Pocket ID" {
		t.Errorf("name %q", c.OIDC.Name)
	}
	if c, _ := Load(env(nil)); c.PasswordLoginOff {
		t.Error("passwords off by default")
	}
}

func TestPlaybackSettings(t *testing.T) {
	c, err := Load(env(map[string]string{"REELTINEE_DATA_DIR": "/srv/reeltinee"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.ImageCacheDir != "/srv/reeltinee/images" || c.ImageCacheMB != 512 {
		t.Errorf("image cache %q, %d MiB", c.ImageCacheDir, c.ImageCacheMB)
	}
	want := Playback{TranscodeDir: "/srv/reeltinee/transcode", CUDACacheDir: "/srv/reeltinee/cuda-cache", FFmpeg: "ffmpeg", FFprobe: "ffprobe", HWAccel: "none",
		Libplacebo: "auto", MaxSessions: 16, MaxSessionsPerUser: 3, MaxTranscodes: 4, MaxHeight: 1080, MaxHeightAppliesTo: "conversions", Passthrough: true, LiveWarm: "limited",
		StreamedTrickplay: true, TrickplayCacheDir: "/srv/reeltinee/trickplay", TrickplayCacheMB: 1024}
	if !reflect.DeepEqual(c.Playback, want) {
		t.Errorf("defaults %+v", c.Playback)
	}
	c, err = Load(env(map[string]string{
		"REELTINEE_TRANSCODE_DIR": "/scratch", "REELTINEE_FFMPEG": "/opt/ff/ffmpeg", "REELTINEE_FFPROBE": "/opt/ff/ffprobe",
		"REELTINEE_HWACCEL": "NVENC", "REELTINEE_MAX_SESSIONS": "10", "REELTINEE_MAX_SESSIONS_PER_USER": "2", "REELTINEE_MAX_TRANSCODES": "5",
		"REELTINEE_LIBPLACEBO": "Host", "REELTINEE_SUBTITLE_LANGUAGES": "EN, es,fr", "REELTINEE_MAX_HEIGHT_APPLIES_TO": "All", "REELTINEE_PREFER_STREAMED": "false",
		"REELTINEE_PASSTHROUGH": "off", "REELTINEE_LIVE_WINDOW": "30m", "REELTINEE_AUTO_SKIP_INTROS": "true", "REELTINEE_LIVE_WARM": "On",
		"REELTINEE_STREAMED_TRICKPLAY": "off", "REELTINEE_TRICKPLAY_CACHE_DIR": "/cache/sheets", "REELTINEE_TRICKPLAY_CACHE_MB": "64",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want = Playback{TranscodeDir: "/scratch", CUDACacheDir: "/data/cuda-cache", FFmpeg: "/opt/ff/ffmpeg", FFprobe: "/opt/ff/ffprobe", HWAccel: "nvenc",
		Libplacebo: "host", MaxSessions: 10, MaxSessionsPerUser: 2, MaxTranscodes: 5, MaxHeightAppliesTo: "all",
		SubtitleLanguages: []string{"en", "es", "fr"}, LiveWindow: 30 * time.Minute, AutoSkipIntros: true, LiveWarm: "on",
		TrickplayCacheDir: "/cache/sheets", TrickplayCacheMB: 64}
	if !reflect.DeepEqual(c.Playback, want) {
		t.Errorf("set %+v", c.Playback)
	}
	// What the height limit applies to: conversions unless set.
	for v, want := range map[string]string{"": "conversions", "conversions": "conversions", " CONVERSIONS ": "conversions", "all": "all"} {
		got, err := Load(env(map[string]string{"REELTINEE_MAX_HEIGHT_APPLIES_TO": v}))
		if err != nil || got.Playback.MaxHeightAppliesTo != want {
			t.Errorf("REELTINEE_MAX_HEIGHT_APPLIES_TO=%q: %q, %v; want %q", v, got.Playback.MaxHeightAppliesTo, err, want)
		}
	}
	// A GPU has no default height limit; the setting overrides either.
	for _, c := range []struct {
		env  map[string]string
		want int
	}{
		{map[string]string{"REELTINEE_HWACCEL": "vaapi"}, 0},
		{map[string]string{"REELTINEE_MAX_HEIGHT": "720"}, 720},
		{map[string]string{"REELTINEE_MAX_HEIGHT": "0"}, 0},
		{map[string]string{"REELTINEE_HWACCEL": "qsv", "REELTINEE_MAX_HEIGHT": "1440"}, 1440},
	} {
		got, err := Load(env(c.env))
		if err != nil || got.Playback.MaxHeight != c.want {
			t.Errorf("%v: max height %d, %v; want %d", c.env, got.Playback.MaxHeight, err, c.want)
		}
	}
	for k, v := range map[string]string{"REELTINEE_HWACCEL": "cuda", "REELTINEE_MAX_TRANSCODES": "-1", "REELTINEE_MAX_SESSIONS": "lots", "REELTINEE_MAX_HEIGHT": "tall", "REELTINEE_LIBPLACEBO": "on",
		"REELTINEE_MAX_HEIGHT_APPLIES_TO": "every_play", "REELTINEE_PREFER_STREAMED": "sometimes", "REELTINEE_PASSTHROUGH": "never",
		"REELTINEE_LIVE_WINDOW": "2 hours", "REELTINEE_AUTO_SKIP_INTROS": "maybe"} {
		if _, err := Load(env(map[string]string{k: v})); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%s: %v", k, v, err)
		}
	}
}

// The live window: a duration within its bounds, or the default.
func TestLiveWindow(t *testing.T) {
	for v, want := range map[string]time.Duration{"": 0, "3m": 3 * time.Minute, " 2h ": 2 * time.Hour, "1m": time.Minute, "6h": 6 * time.Hour} {
		c, err := Load(env(map[string]string{"REELTINEE_LIVE_WINDOW": v}))
		if err != nil || c.Playback.LiveWindow != want {
			t.Errorf("REELTINEE_LIVE_WINDOW=%q: %v, %v; want %v", v, c.Playback.LiveWindow, err, want)
		}
	}
	for _, v := range []string{"30s", "7h", "-5m", "120"} {
		if _, err := Load(env(map[string]string{"REELTINEE_LIVE_WINDOW": v})); err == nil || !strings.Contains(err.Error(), "REELTINEE_LIVE_WINDOW") {
			t.Errorf("REELTINEE_LIVE_WINDOW=%q: %v", v, err)
		}
	}
}

func TestDVRSettings(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := DVR{Enabled: true, Record: "everyone", Visibility: "shared", RetentionDays: 14, Series: true,
		PaddingBefore: 1, PaddingAfter: 2, CommercialSkip: "off", Storage: "dispatcharr"}
	if c.DVR != want {
		t.Errorf("DVR defaults %+v", c.DVR)
	}
	c, err = Load(env(map[string]string{"REELTINEE_DVR_ENABLED": "false", "REELTINEE_DVR_RECORD": "per_user",
		"REELTINEE_DVR_VISIBILITY": "Private", "REELTINEE_DVR_RETENTION_DAYS": "0", "REELTINEE_DVR_COMMERCIAL_SKIP": "recorder",
		"REELTINEE_DVR_MAX_CONCURRENT": "2", "REELTINEE_DVR_QUOTA_GB": "50"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.DVR.Enabled || c.DVR.Record != "per_user" || c.DVR.Visibility != "private" || c.DVR.RetentionDays != 0 ||
		c.DVR.CommercialSkip != "recorder" || c.DVR.MaxConcurrent != 2 || c.DVR.QuotaGB != 50 {
		t.Errorf("DVR %+v", c.DVR)
	}
	for k, v := range map[string]string{"REELTINEE_DVR_RECORD": "some", "REELTINEE_DVR_VISIBILITY": "public",
		"REELTINEE_DVR_COMMERCIAL_SKIP": "cut", "REELTINEE_DVR_RETENTION_DAYS": "-1", "REELTINEE_DVR_STORAGE": "tape"} {
		if _, err := Load(env(map[string]string{k: v})); err == nil {
			t.Errorf("%s=%s loads", k, v)
		}
	}
}

func TestDVRStorage(t *testing.T) {
	for _, bad := range []map[string]string{
		{"REELTINEE_DVR_STORAGE": "filesystem"},
		{"REELTINEE_DVR_STORAGE": "s3", "REELTINEE_DVR_S3_ENDPOINT": "https://s3.example.test"},
	} {
		if _, err := Load(env(bad)); err == nil {
			t.Errorf("%v loads", bad)
		}
	}
	c, err := Load(env(map[string]string{"REELTINEE_DVR_STORAGE": "Filesystem", "REELTINEE_DVR_PATH": "/recordings"}))
	if err != nil || c.DVR.Storage != "filesystem" || c.DVR.Path != "/recordings" {
		t.Fatalf("%+v %v", c.DVR, err)
	}
	c, err = Load(env(map[string]string{"REELTINEE_DVR_STORAGE": "s3", "REELTINEE_DVR_S3_ENDPOINT": "https://s3.example.test",
		"REELTINEE_DVR_S3_REGION": "us-east-va", "REELTINEE_DVR_S3_BUCKET": "recs", "REELTINEE_DVR_S3_ACCESS_KEY_ID": "id",
		"REELTINEE_DVR_S3_SECRET_ACCESS_KEY": "x", "REELTINEE_DVR_S3_PREFIX": "/dvr"}))
	if err != nil {
		t.Fatal(err)
	}
	if s := c.DVR.S3; s.Bucket != "recs" || s.Prefix != "dvr/" || s.PathStyle || s.Region != "us-east-va" {
		t.Errorf("%+v", s)
	}
}

func TestRecommendationSettings(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Recommendations || c.RecommendationRows != 1 {
		t.Errorf("defaults %v %d", c.Recommendations, c.RecommendationRows)
	}
	c, err = Load(env(map[string]string{"REELTINEE_RECOMMENDATIONS": "false", "REELTINEE_RECOMMENDATION_ROWS": "3"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Recommendations || c.RecommendationRows != 3 {
		t.Errorf("set %v %d", c.Recommendations, c.RecommendationRows)
	}
}

func TestDialogueSearchSetting(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !c.DialogueSearch {
		t.Error("dialogue search is off by default")
	}
	c, err = Load(env(map[string]string{"REELTINEE_DIALOGUE_SEARCH": "false"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.DialogueSearch {
		t.Error("REELTINEE_DIALOGUE_SEARCH=false left it on")
	}
}
