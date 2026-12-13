package api

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestPreferences(t *testing.T) {
	e := newEnv(t)
	annID, ann := e.user("ann", false)
	_, bob := e.user("bob", false)
	const path = "/api/v1/me/preferences"
	get := func(tok string) Preferences {
		t.Helper()
		w := e.do("GET", path, tok, nil)
		expect(t, w, http.StatusOK, "")
		return decode[Preferences](t, w)
	}
	def := Preferences{AudioLanguages: []string{}, SubtitleLanguages: []string{}, Subtitles: "off", AutoplayNext: true, AutoSkipIntros: "default", SkipSeconds: 10, FavoritesFirst: true,
		HiddenChannels: []string{}, StartPage: "home", NewPlayer: true, HomeRows: resolveHomeRows(nil),
		SportsTeams: []FollowedTeam{}, GuideCategories: []CategoryPref{}}

	expect(t, e.do("GET", path, "", nil), http.StatusUnauthorized, "unauthenticated")
	expect(t, e.do("PATCH", path, "", map[string]any{"clock": "24"}), http.StatusUnauthorized, "unauthenticated")

	// Nothing set is the defaults, spelled out.
	w := e.do("GET", path, ann, nil)
	expect(t, w, http.StatusOK, "")
	if got := decode[Preferences](t, w); !reflect.DeepEqual(got, def) {
		t.Errorf("defaults %+v, want %+v", got, def)
	}
	if want := `{"audio_languages":[],"subtitle_languages":[],"audio_language":"","subtitles":"off","subtitle_language":"","autoplay_next":true,"auto_skip_intros":"default",` +
		`"auto_skip_intros_default":false,"skip_seconds":10,` +
		`"max_height":0,"data_saver":false,"favorites_first":true,"hidden_channels":[],"guide_category":"","clock":"",` +
		`"start_page":"home","new_player":true,"home_rows":` + defaultHomeRowsJSON +
		`,"sports_teams":[],"sports_hide_scores":false,"first_run_done":false,"guide_categories":[]}`; strings.TrimSpace(w.Body.String()) != want {
		t.Errorf("defaults as JSON:\n%s\nwant\n%s", w.Body, want)
	}

	// A change merges into what is there, and answers everything.
	w = e.do("PATCH", path, ann, `{"audio_language": "ENG", "subtitles": "on", "skip_seconds": 30, "autoplay_next": false,
		"hidden_channels": ["c1", "c2", "c1"], "clock": "24"}`)
	expect(t, w, http.StatusOK, "")
	want := def
	want.AudioLanguage, want.Subtitles, want.SkipSeconds, want.AutoplayNext = "eng", "on", 30, false
	want.AudioLanguages = []string{"eng"}
	want.HiddenChannels, want.Clock = []string{"c1", "c2"}, "24"
	if got := decode[Preferences](t, w); !reflect.DeepEqual(got, want) {
		t.Errorf("after a change %+v, want %+v", got, want)
	}
	w = e.do("PATCH", path, ann, `{"start_page": "guide", "max_height": 720, "data_saver": true, "favorites_first": false,
		"guide_category": "Sports", "subtitle_language": "es", "new_player": false, "auto_skip_intros": "off"}`)
	expect(t, w, http.StatusOK, "")
	want.StartPage, want.MaxHeight, want.DataSaver, want.FavoritesFirst = "guide", 720, true, false
	want.GuideCategory, want.SubtitleLanguage, want.NewPlayer, want.AutoSkipIntros = "Sports", "es", false, "off"
	want.SubtitleLanguages = []string{"es"}
	if got := decode[Preferences](t, w); !reflect.DeepEqual(got, want) {
		t.Errorf("after a second change %+v, want %+v", got, want)
	}
	if got := get(ann); !reflect.DeepEqual(got, want) {
		t.Errorf("read back %+v, want %+v", got, want)
	}
	// They are ann's alone.
	if got := get(bob); !reflect.DeepEqual(got, def) {
		t.Errorf("bob's %+v, want the defaults", got)
	}
	expect(t, e.do("PATCH", path, bob, `{"clock": "12"}`), http.StatusOK, "")
	if got := get(ann); got.Clock != "24" {
		t.Errorf("ann's clock %q after bob set his", got.Clock)
	}

	// A value that isn't allowed changes nothing, not even the keys
	// beside it.
	for name, body := range map[string]string{
		"unknown key":        `{"theme": "dark"}`,
		"language too long":  `{"audio_language": "english"}`,
		"language a number":  `{"subtitle_language": 3}`,
		"language not ASCII": `{"audio_language": "éé"}`,
		"subtitles":          `{"subtitles": "sometimes"}`,
		"languages a string": `{"audio_languages": "eng"}`,
		"languages null in":  `{"audio_languages": [null]}`,
		"languages bad code": `{"subtitle_languages": ["eng", "english"]}`,
		"languages empty":    `{"subtitle_languages": [""]}`,
		"languages too many": `{"audio_languages": ["eng", "fre", "ger", "spa", "ita"]}`,
		"subtitles a bool":   `{"subtitles": true}`,
		"autoplay a string":  `{"autoplay_next": "yes"}`,
		"skip":               `{"skip_seconds": 20}`,
		"skip a fraction":    `{"skip_seconds": 10.5}`,
		"height":             `{"max_height": 2160}`,
		"hidden a string":    `{"hidden_channels": "c1"}`,
		"hidden empty ref":   `{"hidden_channels": [""]}`,
		"hidden long ref":    `{"hidden_channels": ["` + strings.Repeat("x", 201) + `"]}`,
		"hidden too many":    `{"hidden_channels": [` + strings.TrimSuffix(strings.Repeat(`"c",`, 2001), ",") + `]}`,
		"category too long":  `{"guide_category": "` + strings.Repeat("x", 201) + `"}`,
		"clock":              `{"clock": "13"}`,
		"start page":         `{"start_page": "settings"}`,
		"auto-skip":          `{"auto_skip_intros": true}`,
		"auto-skip default":  `{"auto_skip_intros_default": true}`,
		"one bad of two":     `{"data_saver": false, "clock": "25"}`,
		"not an object":      `["clock"]`,
	} {
		w := e.do("PATCH", path, ann, body)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400: %s", name, w.Code, w.Body)
		}
	}
	if got := get(ann); !reflect.DeepEqual(got, want) {
		t.Errorf("after refused changes %+v, want %+v", got, want)
	}
	// The bounds themselves pass.
	expect(t, e.do("PATCH", path, bob, `{"hidden_channels": ["`+strings.Repeat("x", 200)+`"], "guide_category": "`+
		strings.Repeat("y", 200)+`"}`), http.StatusOK, "")
	expect(t, e.do("PATCH", path, bob, strings.Repeat(" ", 1<<20)+`{}`), http.StatusRequestEntityTooLarge, "too_large")

	// null puts a preference back to its default; only what differs from
	// the defaults is stored.
	w = e.do("PATCH", path, ann, `{"audio_language": null, "autoplay_next": null, "skip_seconds": null, "hidden_channels": null,
		"start_page": null, "subtitles": null, "max_height": null, "data_saver": null, "favorites_first": null,
		"guide_category": null, "subtitle_language": null, "new_player": null, "auto_skip_intros": null}`)
	expect(t, w, http.StatusOK, "")
	want = def
	want.Clock = "24"
	if got := decode[Preferences](t, w); !reflect.DeepEqual(got, want) {
		t.Errorf("after resets %+v, want %+v", got, want)
	}
	var stored string
	e.st.R.QueryRow(`SELECT value FROM user_preferences WHERE profile_id = ?`, annID).Scan(&stored)
	if stored != `{"clock":"24"}` {
		t.Errorf("stored %s", stored)
	}

	// A stored value the rules no longer allow reads as the default, and
	// the preferences go with the user.
	e.exec(`UPDATE user_preferences SET value = '{"clock": "24", "skip_seconds": 7, "gone": 1}' WHERE profile_id = ?`, annID)
	if got := get(ann); !reflect.DeepEqual(got, want) {
		t.Errorf("with stale values stored %+v, want %+v", got, want)
	}
	// The new player is on for a user who never chose: one who turned it on
	// when it was off by default has that stored, and one who switched it
	// off since has that.
	e.exec(`UPDATE user_preferences SET value = '{"new_player": true}' WHERE profile_id = ?`, annID)
	if got := get(ann); !got.NewPlayer {
		t.Error("new_player off with true stored")
	}
	expect(t, e.do("PATCH", path, ann, `{"new_player": false}`), http.StatusOK, "")
	e.st.R.QueryRow(`SELECT value FROM user_preferences WHERE profile_id = ?`, annID).Scan(&stored)
	if stored != `{"new_player":false}` || get(ann).NewPlayer {
		t.Errorf("stored %s after switching the new player off", stored)
	}
	e.exec(`DELETE FROM users WHERE id = ?`, annID)
	if n := e.count(`SELECT count(*) FROM user_preferences`); n != 1 {
		t.Errorf("%d rows of preferences after deleting ann, want bob's", n)
	}
}

func TestPreferenceLanguages(t *testing.T) {
	e := newEnv(t)
	annID, ann := e.user("ann", false)
	const path = "/api/v1/me/preferences"
	patch := func(body string) Preferences {
		t.Helper()
		w := e.do("PATCH", path, ann, body)
		expect(t, w, http.StatusOK, "")
		return decode[Preferences](t, w)
	}
	check := func(what string, got Preferences, audio, subs []string) {
		t.Helper()
		if !reflect.DeepEqual(got.AudioLanguages, audio) || !reflect.DeepEqual(got.SubtitleLanguages, subs) {
			t.Errorf("%s: audio %q subtitles %q, want %q and %q", what, got.AudioLanguages, got.SubtitleLanguages, audio, subs)
		}
		if got.AudioLanguage != first(audio) || got.SubtitleLanguage != first(subs) {
			t.Errorf("%s: mirrors %q and %q, want the lists' first", what, got.AudioLanguage, got.SubtitleLanguage)
		}
	}

	// Canonical, distinct, in order; four distinct after repeats is fine.
	got := patch(`{"audio_languages": ["ENG", "fr", "eng", "Ger", "fr", "spa"], "subtitles": "auto"}`)
	check("lists", got, []string{"eng", "fr", "ger", "spa"}, []string{})
	if got.Subtitles != "auto" {
		t.Errorf("subtitles %q, want auto", got.Subtitles)
	}
	// The old single key puts its language first, moving it if it is there.
	check("single moved", patch(`{"audio_language": "ger"}`), []string{"ger", "eng", "fr", "spa"}, []string{})
	// A new one goes first and the last falls off.
	check("single new", patch(`{"audio_language": "ITA"}`), []string{"ita", "ger", "eng", "fr"}, []string{})
	check("subtitle single", patch(`{"subtitle_language": "es"}`), []string{"ita", "ger", "eng", "fr"}, []string{"es"})
	// "" empties the list, as does null; an empty list empties the mirror.
	check("single cleared", patch(`{"audio_language": ""}`), []string{}, []string{"es"})
	check("list emptied", patch(`{"audio_languages": ["eng"], "subtitle_languages": []}`), []string{"eng"}, []string{})
	check("null", patch(`{"audio_languages": null}`), []string{}, []string{})

	// With both the list and its single key in one change, the list wins,
	// whichever comes first in the body.
	check("list after single", patch(`{"audio_language": "jpn", "audio_languages": ["kor", "eng"]}`), []string{"kor", "eng"}, []string{})
	check("list before single", patch(`{"subtitle_languages": ["dut"], "subtitle_language": "swe"}`), []string{"kor", "eng"}, []string{"dut"})
	check("emptied list wins", patch(`{"audio_languages": [], "audio_language": "fin"}`), []string{}, []string{"dut"})

	// Stored lists and mirrors read back as they were; an older row with
	// only the single key reads as a list of one.
	patch(`{"audio_languages": ["fre", "eng"]}`)
	var stored string
	e.st.R.QueryRow(`SELECT value FROM user_preferences WHERE profile_id = ?`, annID).Scan(&stored)
	for range 10 { // map order: the list must win every time
		w := e.do("GET", path, ann, nil)
		check("read back "+stored, decode[Preferences](t, w), []string{"fre", "eng"}, []string{"dut"})
	}
	e.exec(`UPDATE user_preferences SET value = '{"audio_language": "spa", "subtitles": "on", "subtitle_language": "eng"}' WHERE profile_id = ?`, annID)
	w := e.do("GET", path, ann, nil)
	check("older row", decode[Preferences](t, w), []string{"spa"}, []string{"eng"})
	// A stored mirror that disagrees with its list (written by hand) loses.
	e.exec(`UPDATE user_preferences SET value = '{"audio_languages": ["ger", "eng"], "audio_language": "spa"}' WHERE profile_id = ?`, annID)
	for range 10 {
		w := e.do("GET", path, ann, nil)
		check("disagreeing mirror", decode[Preferences](t, w), []string{"ger", "eng"}, []string{})
	}
}
