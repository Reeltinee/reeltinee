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
	def := Preferences{Subtitles: "off", AutoplayNext: true, AutoSkipIntros: "default", SkipSeconds: 10, FavoritesFirst: true,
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
	if want := `{"audio_language":"","subtitles":"off","subtitle_language":"","autoplay_next":true,"auto_skip_intros":"default",` +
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
	want.HiddenChannels, want.Clock = []string{"c1", "c2"}, "24"
	if got := decode[Preferences](t, w); !reflect.DeepEqual(got, want) {
		t.Errorf("after a change %+v, want %+v", got, want)
	}
	w = e.do("PATCH", path, ann, `{"start_page": "guide", "max_height": 720, "data_saver": true, "favorites_first": false,
		"guide_category": "Sports", "subtitle_language": "es", "new_player": false, "auto_skip_intros": "off"}`)
	expect(t, w, http.StatusOK, "")
	want.StartPage, want.MaxHeight, want.DataSaver, want.FavoritesFirst = "guide", 720, true, false
	want.GuideCategory, want.SubtitleLanguage, want.NewPlayer, want.AutoSkipIntros = "Sports", "es", false, "off"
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
		"subtitles":          `{"subtitles": "auto"}`,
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
