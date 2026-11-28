package api

import (
	"context"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// settingsEnv is an API without playback whose environment gave the
// limits def.
func settingsEnv(t *testing.T, def PlaybackLimits) *env {
	t.Helper()
	return newEnvWith(t, func(o *Options) { o.Server.Limits = def })
}

func TestPlaybackSettings(t *testing.T) {
	def := PlaybackLimits{MaxTranscodes: 4, MaxSessions: 16, MaxPerUser: 3, MaxHeight: 1080, SubtitleLanguages: []string{"en", "es"}}
	e := settingsEnv(t, def)
	_, admin := e.user("root", true)
	_, ann := e.user("ann", false)
	const path = "/api/v1/admin/settings/playback"
	// The environment set no REELTINEE_MAX_HEIGHT_APPLIES_TO: conversions.
	envSettings := PlaybackSettings{MaxTranscodes: 4, MaxSessions: 16, MaxSessionsPerUser: 3, MaxHeight: 1080,
		MaxHeightAppliesTo: "conversions", SubtitleLanguages: []string{"en", "es"}}

	// Admins only.
	expect(t, e.do("PUT", path, "", map[string]any{"max_transcodes": 1}), http.StatusUnauthorized, "unauthenticated")
	expect(t, e.do("PUT", path, ann, map[string]any{"max_transcodes": 1}), http.StatusForbidden, "forbidden")
	expect(t, e.do("GET", "/api/v1/admin/server", ann, nil), http.StatusForbidden, "forbidden")

	// Nothing changed is the environment's.
	w := e.do("PUT", path, admin, map[string]any{})
	expect(t, w, http.StatusOK, "")
	if got := decode[PlaybackSettingsBody](t, w); !reflect.DeepEqual(got, PlaybackSettingsBody{Settings: envSettings, Defaults: envSettings, Overridden: []string{}}) {
		t.Errorf("unchanged: %+v", got)
	}

	for name, body := range map[string]string{
		"unknown key":        `{"max_bitrate": 1}`,
		"negative":           `{"max_sessions": -1}`,
		"too many":           `{"max_transcodes": 65}`,
		"fraction":           `{"max_sessions_per_user": 1.5}`,
		"a string":           `{"max_sessions": "4"}`,
		"too tall":           `{"max_height": 4321}`,
		"languages a string": `{"subtitle_languages": "en"}`,
		"a long language":    `{"subtitle_languages": ["english"]}`,
		"a short language":   `{"subtitle_languages": ["e"]}`,
		"not letters":        `{"subtitle_languages": ["e1"]}`,
		"not ASCII":          `{"subtitle_languages": ["éé"]}`,
		"too many languages": `{"subtitle_languages": ["` + strings.Join(manyLanguages(21), `","`) + `"]}`,
		"one bad of two":     `{"max_sessions": 2, "max_height": -1}`,
		"applies to what":    `{"max_height_applies_to": "every_play"}`,
		"applies to empty":   `{"max_height_applies_to": ""}`,
		"applies to a bool":  `{"max_height_applies_to": true}`,
		"prefer a string":    `{"prefer_streamed": "yes"}`,
		"prefer a number":    `{"prefer_streamed": 1}`,
		"not an object":      `[1]`,
	} {
		expect(t, e.do("PUT", path, admin, body), http.StatusBadRequest, "bad_request")
		if n := e.count(`SELECT count(*) FROM settings WHERE key = 'playback' AND value != '{}'`); n != 0 {
			t.Fatalf("%s: stored", name)
		}
	}

	// A partial change: the keys named, cleaned up; the rest as they were.
	w = e.do("PUT", path, admin, `{"max_transcodes": 2, "max_height": 0, "subtitle_languages": ["EN", "fra", "en"]}`)
	expect(t, w, http.StatusOK, "")
	want := envSettings
	want.MaxTranscodes, want.MaxHeight, want.SubtitleLanguages = 2, 0, []string{"en", "fra"}
	if got := decode[PlaybackSettingsBody](t, w); !reflect.DeepEqual(got, PlaybackSettingsBody{Settings: want, Defaults: envSettings,
		Overridden: []string{"max_transcodes", "max_height", "subtitle_languages"}}) {
		t.Errorf("after a change: %+v", got)
	}
	if !strings.Contains(e.logs.String(), "playback settings changed") || !strings.Contains(e.logs.String(), "by=root") {
		t.Error("the change, or who made it, wasn't logged")
	}
	// Only the overrides are stored.
	var stored string
	e.st.R.QueryRow(`SELECT value FROM settings WHERE key = 'playback'`).Scan(&stored)
	if stored != `{"max_transcodes":2,"max_height":0,"subtitle_languages":["en","fra"]}` {
		t.Errorf("stored %s", stored)
	}

	// Another key leaves those; an empty list is every language; the
	// maximum is allowed.
	w = e.do("PUT", path, admin, `{"max_sessions": 64, "subtitle_languages": []}`)
	expect(t, w, http.StatusOK, "")
	want.MaxSessions, want.SubtitleLanguages = 64, []string{}
	if got := decode[PlaybackSettingsBody](t, w); !reflect.DeepEqual(got.Settings, want) ||
		!slices.Equal(got.Overridden, []string{"max_transcodes", "max_sessions", "max_height", "subtitle_languages"}) {
		t.Errorf("after a second change: %+v", got)
	}

	// null goes back to the environment's value.
	w = e.do("PUT", path, admin, `{"max_transcodes": null, "subtitle_languages": null, "max_sessions_per_user": null}`)
	expect(t, w, http.StatusOK, "")
	want.MaxTranscodes, want.SubtitleLanguages = 4, []string{"en", "es"}
	if got := decode[PlaybackSettingsBody](t, w); !reflect.DeepEqual(got.Settings, want) ||
		!slices.Equal(got.Overridden, []string{"max_sessions", "max_height"}) {
		t.Errorf("after a reset: %+v", got)
	}

	// The server page shows the same.
	w = e.do("GET", "/api/v1/admin/server", admin, nil)
	expect(t, w, http.StatusOK, "")
	if got := decode[ServerOverview](t, w); !reflect.DeepEqual(got.Settings, want) || !reflect.DeepEqual(got.Defaults, envSettings) ||
		!slices.Equal(got.Overridden, []string{"max_sessions", "max_height"}) {
		t.Errorf("server page: %+v", got)
	}

	// What the height limit applies to: every play, stored, then back to
	// the environment's (conversions).
	w = e.do("PUT", path, admin, `{"max_height_applies_to": "all"}`)
	expect(t, w, http.StatusOK, "")
	want.MaxHeightAppliesTo = "all"
	if got := decode[PlaybackSettingsBody](t, w); !reflect.DeepEqual(got.Settings, want) || got.Defaults.MaxHeightAppliesTo != "conversions" ||
		!slices.Equal(got.Overridden, []string{"max_sessions", "max_height", "max_height_applies_to"}) {
		t.Errorf("applies to all: %+v", got)
	}
	e.st.R.QueryRow(`SELECT value FROM settings WHERE key = 'playback'`).Scan(&stored)
	if !strings.Contains(stored, `"max_height_applies_to":"all"`) {
		t.Errorf("stored %s", stored)
	}
	w = e.do("GET", "/api/v1/admin/server", admin, nil)
	if got := decode[ServerOverview](t, w); got.Settings.MaxHeightAppliesTo != "all" {
		t.Errorf("server page: applies to %q", got.Settings.MaxHeightAppliesTo)
	}
	w = e.do("PUT", path, admin, `{"max_height_applies_to": null}`)
	expect(t, w, http.StatusOK, "")
	want.MaxHeightAppliesTo = "conversions"
	if got := decode[PlaybackSettingsBody](t, w); !reflect.DeepEqual(got.Settings, want) ||
		!slices.Equal(got.Overridden, []string{"max_sessions", "max_height"}) {
		t.Errorf("applies to reset: %+v", got)
	}
}

// The Server page shows prefer_streamed only once a source of streamed
// copies exists: playback.streamed_sources says so.
func TestServerOverviewStreamedSources(t *testing.T) {
	e := settingsEnv(t, PlaybackLimits{MaxHeight: 1080})
	_, admin := e.user("root", true)
	w := e.do("GET", "/api/v1/admin/server", admin, nil)
	expect(t, w, http.StatusOK, "")
	if got := decode[ServerOverview](t, w); got.Playback.StreamedSources || got.Settings.PreferStreamed {
		t.Errorf("no AIOStreams source: %+v", got.Playback)
	}
	e.exec(`INSERT INTO sources (id, kind, name, enabled, config) VALUES ('aio', 'aiostreams', 'Streams', 0, '{}')`)
	w = e.do("GET", "/api/v1/admin/server", admin, nil)
	if got := decode[ServerOverview](t, w); !got.Playback.StreamedSources {
		t.Errorf("with a disabled AIOStreams source: %+v", got.Playback)
	}
}

// Preferring a streamed copy to avoid a conversion: the
// environment's default, an admin's override, stored, and reset.
func TestPlaybackSettingsPreferStreamed(t *testing.T) {
	e := settingsEnv(t, PlaybackLimits{MaxHeight: 1080, PreferStreamed: true})
	_, admin := e.user("root", true)
	const path = "/api/v1/admin/settings/playback"
	w := e.do("PUT", path, admin, `{}`)
	expect(t, w, http.StatusOK, "")
	if got := decode[PlaybackSettingsBody](t, w); !got.Settings.PreferStreamed || !got.Defaults.PreferStreamed {
		t.Fatalf("default: %+v", got)
	}
	w = e.do("PUT", path, admin, `{"prefer_streamed": false}`)
	expect(t, w, http.StatusOK, "")
	got := decode[PlaybackSettingsBody](t, w)
	if got.Settings.PreferStreamed || !got.Defaults.PreferStreamed || !slices.Equal(got.Overridden, []string{"prefer_streamed"}) {
		t.Errorf("off: %+v", got)
	}
	var stored string
	e.st.R.QueryRow(`SELECT value FROM settings WHERE key = 'playback'`).Scan(&stored)
	if stored != `{"prefer_streamed":false}` {
		t.Errorf("stored %s", stored)
	}
	if !strings.Contains(e.logs.String(), "prefer_streamed=false") {
		t.Error("the change wasn't logged")
	}
	w = e.do("GET", "/api/v1/admin/server", admin, nil)
	if got := decode[ServerOverview](t, w); got.Settings.PreferStreamed {
		t.Error("server page: still on")
	}
	w = e.do("PUT", path, admin, `{"prefer_streamed": null}`)
	expect(t, w, http.StatusOK, "")
	if got := decode[PlaybackSettingsBody](t, w); !got.Settings.PreferStreamed || len(got.Overridden) != 0 {
		t.Errorf("reset: %+v", got)
	}
	// The overrides apply to the limits in force.
	on := true
	off := false
	if l := (playbackOverrides{PreferStreamed: &off}).apply(PlaybackLimits{PreferStreamed: true}); l.PreferStreamed {
		t.Error("override off kept it on")
	}
	if l := (playbackOverrides{PreferStreamed: &on}).apply(PlaybackLimits{}); !l.PreferStreamed {
		t.Error("override on left it off")
	}
}

// An environment that holds every play to the height limit shows it as
// the default, and an admin may limit only conversions instead.
func TestPlaybackSettingsAppliesToAll(t *testing.T) {
	e := settingsEnv(t, PlaybackLimits{MaxHeight: 1080, MaxHeightAppliesTo: "all"})
	_, admin := e.user("root", true)
	w := e.do("PUT", "/api/v1/admin/settings/playback", admin, `{"max_height_applies_to": "conversions"}`)
	expect(t, w, http.StatusOK, "")
	got := decode[PlaybackSettingsBody](t, w)
	if got.Defaults.MaxHeightAppliesTo != "all" || got.Settings.MaxHeightAppliesTo != "conversions" ||
		!slices.Equal(got.Overridden, []string{"max_height_applies_to"}) {
		t.Errorf("got %+v", got)
	}
}

// The limits in force decide every play the same way: the height limit
// holds copies only when it applies to every play.
func TestLimitsDecideOptions(t *testing.T) {
	for _, c := range []struct {
		appliesTo string
		all       bool
	}{{"", false}, {"conversions", false}, {"all", true}} {
		o := PlaybackLimits{MaxHeight: 1080, MaxHeightAppliesTo: c.appliesTo, SubtitleLanguages: []string{"en"}}.decideOptions()
		if o.MaxHeight != 1080 || o.MaxHeightAll != c.all || !slices.Equal(o.SubtitleLanguages, []string{"en"}) {
			t.Errorf("%q: %+v", c.appliesTo, o)
		}
	}
}

func manyLanguages(n int) []string {
	var out []string
	for i := range n {
		out = append(out, string([]byte{'a' + byte(i/26), 'a' + byte(i%26)}))
	}
	return out
}

func TestServerOverview(t *testing.T) {
	started := time.Unix(1731250000, 0)
	cache := t.TempDir()
	e := newEnvWith(t, func(o *Options) {
		o.BaseURL = "https://reeltinee.test/"
		o.ImageCacheDir, o.ImageCacheBytes = cache, 512<<20
		o.Server = ServerInfo{StartedAt: started, HWAccel: "nvenc", Libplacebo: "interop",
			OIDC: true, OIDCName: "Pocket ID", OIDCIssuer: "https://id.test", OIDCCreateUsers: true, OIDCRequireGroup: true,
			DataDir: "/data", TranscodeDir: "/data/transcode",
			Limits: PlaybackLimits{MaxTranscodes: 4, MaxSessions: 16, MaxPerUser: 3}}
	})
	_, admin := e.user("root", true)
	expect(t, e.do("GET", "/api/v1/admin/server", "", nil), http.StatusUnauthorized, "unauthenticated")
	if err := e.svc.img.cache.put("k1", newCachedImage([]byte("an image"), "image/png")); err != nil {
		t.Fatal(err)
	}
	size, _ := e.svc.img.cache.bytes()

	w := e.do("GET", "/api/v1/admin/server", admin, nil)
	expect(t, w, http.StatusOK, "")
	got := decode[ServerOverview](t, w)
	limits := PlaybackSettings{MaxTranscodes: 4, MaxSessions: 16, MaxSessionsPerUser: 3, MaxHeightAppliesTo: "conversions", SubtitleLanguages: []string{}}
	want := ServerOverview{
		Version: "test", StartedAt: 1731250000, BaseURL: "https://reeltinee.test",
		// This server has no FFmpeg.
		Playback: ServerPlaybackInfo{Available: false, HWAccel: "nvenc", Libplacebo: "interop"},
		SignIn: ServerSignInInfo{OIDC: true, OIDCName: "Pocket ID", OIDCIssuer: "https://id.test", OIDCCreateUsers: true, OIDCRequireGroup: true, Password: true,
			PasswordHosts: []string{}},
		Storage: ServerStorageInfo{DataDir: "/data", TranscodeDir: "/data/transcode", ImageCacheDir: cache,
			ImageCacheLimitBytes: 512 << 20, ImageCacheBytes: &size},
		PlaybackSettingsBody: PlaybackSettingsBody{Settings: limits, Defaults: limits, Overridden: []string{}},
	}
	if size <= 0 || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v (image cache %d bytes)", got, want, size)
	}
	// Lists are lists, never null, for the web app to read.
	for _, part := range []string{`"password_hosts":[]`, `"overridden":[]`, `"subtitle_languages":[]`} {
		if !strings.Contains(w.Body.String(), part) {
			t.Errorf("no %s in %s", part, w.Body)
		}
	}

	// With playback, and no image cache: its size is left out.
	f := newFixture(t, 2)
	_, admin = f.user("root", true)
	w = f.do("GET", "/api/v1/admin/server", admin, nil)
	expect(t, w, http.StatusOK, "")
	got = decode[ServerOverview](t, w)
	if !got.Playback.Available || got.Settings.MaxTranscodes != 2 || got.StartedAt == 0 {
		t.Errorf("with playback: %+v", got)
	}
	if strings.Contains(w.Body.String(), "image_cache_bytes") {
		t.Errorf("an image cache size with no cache: %s", w.Body)
	}
}

// LoadSettings puts what an admin saved in force at startup; what no
// longer passes is left to the environment.
func TestLoadSettings(t *testing.T) {
	f := newFixture(t, 1)
	f.svc.pb.MaxPerUser, f.svc.pb.MaxSessions, f.svc.pb.SubtitleLanguages = 3, 16, []string{"en"}
	ctx := context.Background()
	if err := f.svc.LoadSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.svc.pb.Limits(); !reflect.DeepEqual(got, f.svc.pb.Defaults()) {
		t.Errorf("with nothing saved: %+v, want the environment's %+v", got, f.svc.pb.Defaults())
	}
	f.exec(`INSERT INTO settings (key, value) VALUES ('playback',
		'{"max_sessions_per_user": 1, "max_transcodes": 0, "subtitle_languages": [], "max_height": 99999, "gone": true}')`)
	if err := f.svc.LoadSettings(ctx); err != nil {
		t.Fatal(err)
	}
	want := PlaybackLimits{MaxTranscodes: 0, MaxSessions: 16, MaxPerUser: 1, MaxHeight: 0, Passthrough: true, SubtitleLanguages: []string{}}
	if got := f.svc.pb.Limits(); !reflect.DeepEqual(got, want) {
		t.Errorf("loaded %+v, want %+v", got, want)
	}
	if !strings.Contains(f.logs.String(), "stored playback setting ignored") {
		t.Error("the values that no longer pass weren't logged")
	}
	f.exec(`UPDATE settings SET value = '[]' WHERE key = 'playback'`)
	if err := f.svc.LoadSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.svc.pb.Limits(); !reflect.DeepEqual(got, f.svc.pb.Defaults()) {
		t.Errorf("with an unreadable row: %+v, want the environment's", got)
	}
}

// A saved limit holds the plays that start after it, and ends none
// already running.
func TestPlaybackSettingsApply(t *testing.T) {
	f := newFixture(t, 1)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	src := f.playSource(admin, "fakeplay", "films")
	ref := func(item string) source.Ref { return source.Ref{Source: src, Item: item} }
	set := func(body string) {
		t.Helper()
		expect(t, f.do("PUT", "/api/v1/admin/settings/playback", admin, body), http.StatusOK, "")
	}
	busy := func(tok, item string, profile any) {
		t.Helper()
		w := f.do("POST", "/api/v1/playback", tok, map[string]any{"item": ref(item).String(), "profile": profile})
		expect(t, w, http.StatusServiceUnavailable, "busy")
	}

	// Conversions: one at a time as started, then two, then one again.
	f.play(ann, ref("m1"), transcodeProfile)
	busy(bob, "m2", transcodeProfile)
	set(`{"max_transcodes": 2}`)
	f.play(bob, ref("m2"), transcodeProfile)
	set(`{"max_transcodes": 1}`)
	if n := len(f.svc.plays.all()); n != 2 {
		t.Fatalf("%d plays after lowering the limit, want both still running", n)
	}
	busy(bob, "m3", transcodeProfile)
	set(`{"max_transcodes": null}`)
	busy(bob, "m3", transcodeProfile)

	// Plays per user: unlimited as started, so ann's second stays; at a
	// limit of one her next ends her older ones.
	f.play(ann, ref("m4"), "chrome")
	if n := len(f.svc.plays.all()); n != 3 {
		t.Fatalf("%d plays, want 3", n)
	}
	set(`{"max_sessions_per_user": 1}`)
	last := f.play(ann, ref("m5"), "chrome")
	var anns []string
	for _, tk := range f.svc.plays.all() {
		if tk.userID != f.svc.plays.get(last.ID).userID {
			continue
		}
		anns = append(anns, tk.id)
	}
	if !slices.Equal(anns, []string{last.ID}) {
		t.Errorf("ann's plays at a limit of one: %v, want only %s", anns, last.ID)
	}

	// Plays at once: bob's and ann's make two.
	set(`{"max_sessions": 2, "max_sessions_per_user": null}`)
	busy(bob, "m6", "chrome")
	set(`{"max_sessions": 3}`)
	f.play(bob, ref("m6"), "chrome")

	// The picture's height: a conversion started now is held to it.
	set(`{"max_height": 480, "max_transcodes": 0, "max_sessions": 0}`)
	f.play(bob, ref("m7"), transcodeProfile)
	runs := fakeArgs(t, f.ffmpegDir)
	if args := strings.Join(runs[len(runs)-1], " "); !strings.Contains(args, "scale=852:478") {
		t.Errorf("no scale to 480 lines in the conversion started under max_height 480: %s", args)
	}
}

// Settings saved while plays start race with nothing (run with -race):
// each play sees one set of limits or the other.
func TestPlaybackSettingsConcurrent(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakeplay", "films")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 20 {
			body := map[string]any{"max_sessions_per_user": 1 + i%2, "max_transcodes": i % 3, "subtitle_languages": []string{"en", "fr"}[:i%3]}
			if w := f.do("PUT", "/api/v1/admin/settings/playback", admin, body); w.Code != http.StatusOK {
				t.Errorf("saving settings: %d %s", w.Code, w.Body)
			}
		}
	}()
	for i := range 6 {
		profile := any("chrome")
		if i%2 == 1 {
			profile = remuxProfile
		}
		f.play(ann, source.Ref{Source: src, Item: "m1"}, profile)
	}
	<-done
	if n := len(f.svc.plays.all()); n < 1 || n > 2 {
		t.Errorf("%d plays of ann's, want 1 or 2 (her limit was one or the other)", n)
	}
}
