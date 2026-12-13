package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

func TestAcceptLanguages(t *testing.T) {
	for _, c := range []struct {
		header string
		want   []string
	}{
		{"", nil},
		{"en", []string{"en"}},
		{"en-US,en;q=0.9", []string{"en"}},
		{"fr-CA;q=0.5, de, en;q=0.8", []string{"de", "en", "fr"}},
		{"*, es;q=0", nil},
		{"en, fr, de, es, it", []string{"en", "fr", "de", "es"}},
		{"zh-Hant-TW, x-klingon, en", []string{"zh", "en"}},
	} {
		if got := acceptLanguages(c.header); !slices.Equal(got, c.want) {
			t.Errorf("acceptLanguages(%q) = %q, want %q", c.header, got, c.want)
		}
	}
}

// An app that sends no languages (released before the lists) plays the
// profile's audio language, else its device's, not the file's default.
func TestPlayNoLanguages(t *testing.T) {
	f := newFixtureProbe(t, 0, listsProbe)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakeversions", "films")
	play := func(acceptLanguage string, extra map[string]any) string {
		t.Helper()
		body := map[string]any{"item": source.Ref{Source: src, Item: "single"}.String(), "profile": "chrome"}
		for k, v := range extra {
			body[k] = v
		}
		j, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/api/v1/playback", bytes.NewReader(j))
		r.Header.Set("Authorization", "Bearer "+ann)
		if acceptLanguage != "" {
			r.Header.Set("Accept-Language", acceptLanguage)
		}
		w := httptest.NewRecorder()
		f.api.ServeHTTP(w, r)
		expect(t, w, http.StatusCreated, "")
		tk := decode[Ticket](t, w)
		t.Cleanup(func() { f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil) })
		for _, a := range tk.Tracks.Audio {
			if a.Selected {
				return a.Language
			}
		}
		return ""
	}
	// The file's default is French, with English as its second track.
	if got := play("", nil); got != "fre" {
		t.Errorf("no languages anywhere: audio %q, want the default fre", got)
	}
	if got := play("en-US,en;q=0.9", nil); got != "eng" {
		t.Errorf("English device: audio %q, want eng", got)
	}
	// A language in the request wins over the device's.
	if got := play("en-US", map[string]any{"audio_language": "fre"}); got != "fre" {
		t.Errorf("request names French: audio %q, want fre", got)
	}
	// The profile's saved languages win over the device's.
	expect(t, f.do("PATCH", "/api/v1/me/preferences", ann, map[string]any{"audio_languages": []string{"fre"}}), http.StatusOK, "")
	if got := play("en-US", nil); got != "fre" {
		t.Errorf("profile prefers French: audio %q, want fre", got)
	}
	expect(t, f.do("PATCH", "/api/v1/me/preferences", ann, map[string]any{"audio_languages": []string{"eng"}}), http.StatusOK, "")
	if got := play("", nil); got != "eng" {
		t.Errorf("profile prefers English: audio %q, want eng", got)
	}
}
