//go:build unix

package api

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback/playbacktest"
	"github.com/reeltinee/reeltinee/internal/source"
)

// fakeVersions is a fake media server whose items have versions:
// "martian" the twelve of playbacktest.MartianVersions; "martian-dead"
// the same, but v8 fails to open and v9's file can't be probed (its URL
// ends .mkv, see FAKE_PROBE_FAIL_SUFFIX); "martian-remote" with v8 a
// remote stream its source can't open; "martian-extra" with v8 a 14
// minute file among versions of 141; "single" one version; "missing"
// none. Every version plays from the upstream's /media/, and but for
// "martian-extra" is as long as the fake probe says (mp4Probe).
type fakeVersions struct {
	*fake
	mu     sync.Mutex
	opened []string // item/version, in order
}

func init() {
	source.Register("fakeversions", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakeversions", source.Shared, source.Play)
		if err != nil {
			return nil, err
		}
		return &fakeVersions{fake: s.(*fake)}, nil
	})
}

var versionsMu sync.Mutex
var versionSources = map[string]*fakeVersions{}

func (f *fakeVersions) Versions(_ context.Context, _ source.Viewer, itemID string) ([]source.Version, error) {
	versionsMu.Lock()
	versionSources[f.id] = f
	versionsMu.Unlock()
	switch itemID {
	case "missing":
		return nil, source.ErrNotFound
	case "single":
		return []source.Version{{ID: "only", Container: "mp4"}}, nil
	case "martian-remote":
		vs := playbacktest.MartianVersions()
		for i := range vs {
			vs[i].Duration = 100 * time.Second
		}
		vs[8].Remote = true
		return vs, nil
	case "martian-extra":
		vs := playbacktest.MartianVersions()
		for i := range vs {
			vs[i].Duration = 141 * time.Minute
		}
		vs[8].Duration = 14 * time.Minute
		return vs, nil
	}
	vs := playbacktest.MartianVersions()
	for i := range vs {
		vs[i].Duration = 100 * time.Second
	}
	return vs, nil
}

func (f *fakeVersions) OpenVersion(_ context.Context, _ source.Viewer, itemID, versionID string) (source.Stream, error) {
	f.mu.Lock()
	f.opened = append(f.opened, itemID+"/"+versionID)
	f.mu.Unlock()
	ext := ".mp4"
	switch {
	case itemID == "martian-dead" && versionID == "v8":
		return source.Stream{}, fmt.Errorf("GET %s/x?token=s3cret: %w", f.url, source.ErrUnavailable)
	case itemID == "martian-dead" && versionID == "v9":
		ext = ".mkv"
	case itemID == "martian-remote" && versionID == "v8":
		return source.Stream{URL: f.url + "/gone/" + versionID, Remote: true}, nil
	}
	return source.Stream{
		URL:       f.url + "/media/" + url.PathEscape(itemID+"-"+versionID) + ext,
		Header:    http.Header{"Authorization": {upstreamSecret}},
		Container: "mp4", Duration: 100 * time.Second,
	}, nil
}

// Detail makes "martian-french" and "single" French films; the rest are
// as the fake has them (items it doesn't list are not found).
func (f *fakeVersions) Detail(ctx context.Context, v source.Viewer, itemID string) (source.Detail, error) {
	switch itemID {
	case "martian-french", "single":
		return source.Detail{OriginalLanguage: "fr"}, nil
	}
	return f.fake.Detail(ctx, v, itemID)
}

func (f *fakeVersions) Open(ctx context.Context, v source.Viewer, itemID string) (source.Stream, error) {
	f.mu.Lock()
	f.opened = append(f.opened, itemID+"/")
	f.mu.Unlock()
	return f.fake.Open(ctx, v, itemID)
}

func (f *fakeVersions) openedVersions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.opened)
}

func versionsOf(t *testing.T, src string) *fakeVersions {
	t.Helper()
	versionsMu.Lock()
	defer versionsMu.Unlock()
	f := versionSources[src]
	if f == nil {
		t.Fatal("no versions source", src)
	}
	return f
}

func selectedVersion(tk Ticket) string {
	for _, v := range tk.Versions {
		if v.Selected {
			return v.ID
		}
	}
	return ""
}

func TestPlayVersions(t *testing.T) {
	f := newFixture(t, 0)
	f.svc.pb.Prober.Env = append(f.svc.pb.Prober.Env, "FAKE_PROBE_FAIL_SUFFIX=.mkv")
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakeversions", "films")
	play := func(item string, extra map[string]any) Ticket {
		t.Helper()
		body := map[string]any{"item": source.Ref{Source: src, Item: item}.String(), "start_ms": 0, "profile": "chrome"}
		for k, v := range extra {
			body[k] = v
		}
		w := f.do("POST", "/api/v1/playback", ann, body)
		expect(t, w, http.StatusCreated, "")
		tk := decode[Ticket](t, w)
		expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
		return tk
	}

	// Chrome plays no HEVC: the best 1080p H.264, opened and probed alone.
	tk := play("martian", nil)
	if selectedVersion(tk) != "v8" || len(tk.Versions) != 12 {
		t.Fatalf("versions %+v", tk.Versions)
	}
	if tk.Versions[0].Label != "2160p HEVC · TrueHD 7.1 · 31 Mbps" || tk.Versions[8].Label != "1080p H.264 · DD+ 5.1 · 10 Mbps" {
		t.Errorf("labels %+v", tk.Versions)
	}
	fv := versionsOf(t, src)
	if got := fv.openedVersions(); !slices.Equal(got, []string{"martian/v8"}) {
		t.Errorf("opened %v", got)
	}
	logs := f.logs.String()
	if !strings.Contains(logs, "playback: version chosen") || !strings.Contains(logs, "version=v8") ||
		!strings.Contains(logs, "tier=copy-video") || !strings.Contains(logs, "candidates=12") {
		t.Errorf("no log of the choice:\n%s", logs)
	}

	// The viewer's choice, with no fallback.
	tk = play("martian", map[string]any{"version": "v0", "audio": 1})
	if selectedVersion(tk) != "v0" || !tk.Tracks.Audio[0].Selected {
		t.Fatalf("versions %+v tracks %+v", tk.Versions, tk.Tracks)
	}
	expect(t, f.do("POST", "/api/v1/playback", ann, map[string]any{
		"item": source.Ref{Source: src, Item: "martian"}.String(), "profile": "chrome", "version": "v99"}),
		http.StatusBadRequest, "bad_request")

	// A version the device refused: Safari's next kind of video, and the
	// log says Reeltinee chose it. When every kind was refused, the best is
	// converted.
	safari := func(extra map[string]any) Ticket {
		t.Helper()
		extra["profile"] = "safari"
		return play("martian", extra)
	}
	if tk = safari(map[string]any{}); selectedVersion(tk) != "v3" {
		t.Fatalf("safari chose %+v", tk.Versions)
	}
	if tk = safari(map[string]any{"exclude_versions": []string{"v3"}}); selectedVersion(tk) != "v0" {
		t.Fatalf("after v3, chose %+v", tk.Versions)
	}
	if !strings.Contains(f.logs.String(), "version=v0") || !strings.Contains(f.logs.String(), "refused=1 convert=false") {
		t.Errorf("no log of the refusal:\n%s", f.logs.String())
	}
	tk = safari(map[string]any{"exclude_versions": []string{"v3", "v0", "v8"}})
	if selectedVersion(tk) != "v3" || tk.Method != "transcode" ||
		!slices.Contains(tk.Reasons, "the player could not play the video as it is") {
		t.Fatalf("after every kind, ticket %+v", tk)
	}
	// The viewer's choice is theirs whatever was refused; one kept from
	// an earlier ticket is not logged as theirs.
	if tk = safari(map[string]any{"version": "v3", "exclude_versions": []string{"v3"}}); selectedVersion(tk) != "v3" || tk.Method == "transcode" {
		t.Fatalf("chosen and refused: %+v", tk)
	}
	if !strings.Contains(f.logs.String(), "version=v3 index=3 tier=direct candidates=12 explicit=true") {
		t.Errorf("no log of the viewer's choice:\n%s", f.logs.String())
	}
	before := len(f.logs.String())
	safari(map[string]any{"version": "v3", "version_auto": true})
	if logs := f.logs.String()[before:]; !strings.Contains(logs, "version=v3") || !strings.Contains(logs, "explicit=false") ||
		!strings.Contains(logs, `profile="safari: h264, hevc 10-bit hdr10+hlg; audio aac, ac3, eac3, mp3, alac, flac"`) {
		t.Errorf("logs:\n%s", logs)
	}
	tooMany := make([]string, maxExcludeVersions+1)
	expect(t, f.do("POST", "/api/v1/playback", ann, map[string]any{
		"item": source.Ref{Source: src, Item: "martian"}.String(), "profile": "chrome", "exclude_versions": tooMany}),
		http.StatusBadRequest, "bad_request")

	// A version that won't open, then one that won't probe: the next.
	before = len(fv.openedVersions())
	tk = play("martian-dead", nil)
	if got := fv.openedVersions()[before:]; selectedVersion(tk) != "v7" ||
		!slices.Equal(got, []string{"martian-dead/v8", "martian-dead/v9", "martian-dead/v7"}) {
		t.Fatalf("chose %s, opened %v", selectedVersion(tk), got)
	}
	logs = f.logs.String()
	if !strings.Contains(logs, "playback: version failed to open") || !strings.Contains(logs, "playback: version failed") ||
		!strings.Contains(logs, "tried=3") || strings.Contains(logs, "s3cret") {
		t.Errorf("logs:\n%s", logs)
	}
	// A dead remote stream: the next.
	tk = play("martian-remote", nil)
	if selectedVersion(tk) != "v9" {
		t.Fatalf("chose %+v", tk.Versions)
	}
	// A featurette filed as a version of the film is not Reeltinee's choice,
	// and isn't opened; it is still the viewer's to choose.
	env := f.svc.pb.Prober.Env
	f.svc.pb.Prober.Env = append(slices.Clone(env), "FAKE_PROBE_JSON="+strings.Replace(mp4Probe, `"duration": "100.000"`, `"duration": "8460.000"`, 1))
	before = len(fv.openedVersions())
	tk = play("martian-extra", nil)
	if got := fv.openedVersions()[before:]; selectedVersion(tk) != "v9" || !slices.Equal(got, []string{"martian-extra/v9"}) {
		t.Fatalf("chose %s, opened %v", selectedVersion(tk), got)
	}
	if logs := f.logs.String(); !strings.Contains(logs, "playback: version passed over, it is not as long as the item") ||
		!strings.Contains(logs, "length=14m0s runtime=2h21m0s") {
		t.Errorf("logs:\n%s", logs)
	}
	if tk = play("martian-extra", map[string]any{"version": "v8"}); selectedVersion(tk) != "v8" {
		t.Fatalf("chose %+v", tk.Versions)
	}
	// One the source says is the film's length and the probe finds short
	// is passed over too; when every version tried is, the best ranked plays.
	f.svc.pb.Prober.Env = env
	before = len(fv.openedVersions())
	tk = play("martian-extra", nil)
	if got := fv.openedVersions()[before:]; selectedVersion(tk) != "v8" ||
		!slices.Equal(got, []string{"martian-extra/v9", "martian-extra/v7", "martian-extra/v6", "martian-extra/v8"}) {
		t.Fatalf("chose %s, opened %v", selectedVersion(tk), got)
	}
	// The viewer's dead choice is an error.
	w := f.do("POST", "/api/v1/playback", ann, map[string]any{
		"item": source.Ref{Source: src, Item: "martian-dead"}.String(), "profile": "chrome", "version": "v9"})
	expect(t, w, http.StatusBadGateway, "source_unavailable")

	// One version: played as before, with no versions listed.
	before = len(fv.openedVersions())
	tk = play("single", nil)
	if len(tk.Versions) != 0 || tk.Method != "direct" {
		t.Fatalf("ticket %+v", tk)
	}
	if got := fv.openedVersions()[before:]; !slices.Equal(got, []string{"single/"}) {
		t.Errorf("opened %v", got)
	}
	expect(t, f.do("POST", "/api/v1/playback", ann, map[string]any{
		"item": source.Ref{Source: src, Item: "missing"}.String(), "profile": "chrome"}), http.StatusNotFound, "not_found")

	// A source with no versions refuses a version.
	plain := f.playSource(admin, "fakeplay", "plain")
	expect(t, f.do("POST", "/api/v1/playback", ann, map[string]any{
		"item": source.Ref{Source: plain, Item: "m1"}.String(), "profile": "chrome", "version": "v1"}),
		http.StatusBadRequest, "bad_request")
}

func TestPlayVersionLanguages(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakeversions", "films")
	ref := source.Ref{Source: src, Item: "martian"}.String()

	// French audio is in v6 alone.
	w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref, "profile": "chrome", "audio_language": "fre"})
	expect(t, w, http.StatusCreated, "")
	if tk := decode[Ticket](t, w); selectedVersion(tk) != "v6" {
		t.Fatalf("versions %+v", tk.Versions)
	}
	// Without a version, a stream index is ignored, and the subtitle
	// language picks the (probed) English track: a remux for its WebVTT.
	w = f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref, "profile": "chrome", "subtitle": 7,
		"subtitle_language": "eng"})
	expect(t, w, http.StatusCreated, "")
	tk := decode[Ticket](t, w)
	if selectedVersion(tk) != "v8" || len(tk.Tracks.Subtitles) != 1 || !tk.Tracks.Subtitles[0].Selected || tk.Method != "remux" {
		t.Fatalf("ticket %+v", tk)
	}
}

// A film as dubbed releases come: every audio track marked default, and
// the original language not the first of them.
const dubbedProbe = `{"streams": [
  {"index": 0, "codec_type": "video", "codec_name": "h264", "profile": "High", "level": 40, "pix_fmt": "yuv420p",
   "width": 1920, "height": 1080, "field_order": "progressive", "avg_frame_rate": "24/1", "r_frame_rate": "24/1"},
  {"index": 1, "codec_type": "audio", "codec_name": "aac", "profile": "LC", "channels": 2, "sample_rate": "48000",
   "disposition": {"default": 1}, "tags": {"language": "bul"}},
  {"index": 2, "codec_type": "audio", "codec_name": "aac", "profile": "LC", "channels": 2, "sample_rate": "48000",
   "disposition": {"default": 1}, "tags": {"language": "fra"}},
  {"index": 3, "codec_type": "audio", "codec_name": "aac", "profile": "LC", "channels": 2, "sample_rate": "48000",
   "disposition": {"default": 1}, "tags": {"language": "eng"}}
], "format": {"format_name": "mov,mp4,m4a,3gp,3g2,mj2", "duration": "100.000", "bit_rate": "4000000"}}`

// With no audio language of the viewer's, the item's original language
// chooses the version and the track, where the source knows it; the
// viewer's language and a track they name still win.
func TestPlayOriginalLanguage(t *testing.T) {
	f := newFixtureProbe(t, 0, dubbedProbe)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakeversions", "films")
	play := func(item string, extra map[string]any) Ticket {
		t.Helper()
		body := map[string]any{"item": source.Ref{Source: src, Item: item}.String(), "profile": "chrome"}
		maps.Copy(body, extra)
		w := f.do("POST", "/api/v1/playback", ann, body)
		expect(t, w, http.StatusCreated, "")
		return decode[Ticket](t, w)
	}
	audio := func(tk Ticket) string {
		for _, a := range tk.Tracks.Audio {
			if a.Selected {
				return a.Language
			}
		}
		return ""
	}
	// French audio is in v6 alone.
	if tk := play("martian-french", nil); selectedVersion(tk) != "v6" || audio(tk) != "fra" {
		t.Fatalf("version %s, audio %q", selectedVersion(tk), audio(tk))
	}
	if tk := play("single", nil); audio(tk) != "fra" {
		t.Fatalf("audio %q of %+v", audio(tk), tk.Tracks.Audio)
	}
	if tk := play("single", map[string]any{"audio_language": "en"}); audio(tk) != "eng" {
		t.Fatalf("audio %q", audio(tk))
	}
	if tk := play("single", map[string]any{"audio": 1}); audio(tk) != "bul" {
		t.Fatalf("audio %q", audio(tk))
	}
	// A source that doesn't know: the file's default track, as before.
	if tk := play("martian", nil); audio(tk) != "bul" {
		t.Fatalf("audio %q", audio(tk))
	}
}

// A film with French audio first (its default) and English, and English
// and Spanish subtitles.
const listsProbe = `{"streams": [
  {"index": 0, "codec_type": "video", "codec_name": "h264", "profile": "High", "level": 40, "pix_fmt": "yuv420p",
   "width": 1920, "height": 1080, "field_order": "progressive", "avg_frame_rate": "24/1", "r_frame_rate": "24/1"},
  {"index": 1, "codec_type": "audio", "codec_name": "aac", "profile": "LC", "channels": 2, "sample_rate": "48000",
   "disposition": {"default": 1}, "tags": {"language": "fre"}},
  {"index": 2, "codec_type": "audio", "codec_name": "aac", "profile": "LC", "channels": 2, "sample_rate": "48000",
   "tags": {"language": "eng"}},
  {"index": 3, "codec_type": "subtitle", "codec_name": "subrip", "tags": {"language": "eng"}},
  {"index": 4, "codec_type": "subtitle", "codec_name": "subrip", "tags": {"language": "spa"}}
], "format": {"format_name": "matroska,webm", "duration": "100.000", "bit_rate": "4000000"}}`

// The viewer's languages in order: the first the file has wins, for audio
// and for subtitles, and subtitles "auto" shows them only when the audio
// playing isn't one of the viewer's languages.
func TestPlayLanguageLists(t *testing.T) {
	f := newFixtureProbe(t, 0, listsProbe)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakeversions", "films")
	play := func(extra map[string]any) (audio, subtitle string) {
		t.Helper()
		body := map[string]any{"item": source.Ref{Source: src, Item: "single"}.String(), "profile": "chrome"}
		maps.Copy(body, extra)
		w := f.do("POST", "/api/v1/playback", ann, body)
		expect(t, w, http.StatusCreated, "")
		tk := decode[Ticket](t, w)
		t.Cleanup(func() { f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil) })
		for _, a := range tk.Tracks.Audio {
			if a.Selected {
				audio = a.Language
			}
		}
		for _, s := range tk.Tracks.Subtitles {
			if s.Selected {
				subtitle = s.Language
			}
		}
		return audio, subtitle
	}
	for _, c := range []struct {
		name            string
		req             map[string]any
		audio, subtitle string
	}{
		{"first the file has", map[string]any{"audio_languages": []string{"jpn", "en", "fr"}}, "eng", ""},
		{"list over single", map[string]any{"audio_languages": []string{"fr"}, "audio_language": "eng"}, "fre", ""},
		{"single still works", map[string]any{"audio_language": "eng", "subtitle_language": "spa"}, "eng", "spa"},
		{"subtitle list", map[string]any{"subtitle_languages": []string{"ger", "es", "en"}}, "fre", "spa"},
		{"off", map[string]any{"subtitle_languages": []string{"spa"}, "subtitles": "off"}, "fre", ""},
		// "on" falls back to the audio languages for the subtitle.
		{"on falls back to audio", map[string]any{"audio_languages": []string{"jpn", "eng"}, "subtitle_languages": []string{"ger"},
			"subtitles": "on"}, "eng", "eng"},
		// "auto": English audio is one of the viewer's, so no subtitles.
		{"auto own audio", map[string]any{"audio_languages": []string{"eng"}, "subtitle_languages": []string{"spa"},
			"subtitles": "auto"}, "eng", ""},
		// Japanese isn't in the file: the French default plays, which isn't
		// the viewer's, so Spanish subtitles.
		{"auto other audio", map[string]any{"audio_languages": []string{"jpn"}, "subtitle_languages": []string{"spa"},
			"subtitles": "auto"}, "fre", "spa"},
		// The audio the viewer named counts, not their languages.
		{"auto named audio", map[string]any{"audio_languages": []string{"eng"}, "subtitles": "auto", "audio": 1}, "fre", "eng"},
		// With no audio languages, the subtitle languages are the viewer's.
		{"auto subtitle languages own", map[string]any{"subtitle_languages": []string{"fre", "spa"}, "subtitles": "auto"}, "fre", ""},
	} {
		if a, s := play(c.req); a != c.audio || s != c.subtitle {
			t.Errorf("%s: audio %q subtitle %q, want %q and %q", c.name, a, s, c.audio, c.subtitle)
		}
	}
}
