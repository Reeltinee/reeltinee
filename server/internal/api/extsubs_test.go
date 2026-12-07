//go:build unix

package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// fakeExternal is the fake play adapter with a media server's external
// subtitle files: "ep" has a Spanish one (50) and an English one (51);
// "slow" lists them too, but reading either fails; "broken" fails to list;
// anything else has none. The fixture's file has an embedded English
// subtitle, index 2.
type fakeExternal struct{ *fake }

var (
	fakeExternalMu    sync.Mutex
	fakeExternalReads []string
)

func init() {
	source.Register("fakeexternal", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakeexternal", source.Shared, source.Play)
		if err != nil {
			return nil, err
		}
		return &fakeExternal{fake: s.(*fake)}, nil
	})
}

func (f *fakeExternal) ExternalSubtitles(_ context.Context, v source.Viewer, itemID, version string) ([]source.ExternalSubtitle, error) {
	switch itemID {
	case "ep", "slow":
		return []source.ExternalSubtitle{
			{Index: 50, Language: "spa", Title: "Latin", Format: "srt"},
			{Index: 51, Language: "eng", Format: "ass"},
			{Index: 2, Language: "eng", Format: "srt"}, // the same number as the file's own stream: dropped
		}, nil
	case "broken":
		return nil, errors.New("GET http://u:pw@192.0.2.1/x?token=s3cret: HTTP 500")
	}
	return nil, nil
}

func (f *fakeExternal) ExternalSubtitleVTT(_ context.Context, v source.Viewer, itemID, version string, index int) ([]byte, error) {
	fakeExternalMu.Lock()
	fakeExternalReads = append(fakeExternalReads, itemID+" "+version+" "+strconv.Itoa(index)+" as "+v.UserID)
	fakeExternalMu.Unlock()
	if itemID == "slow" {
		return nil, errors.New("GET http://u:pw@192.0.2.1/x?token=s3cret: HTTP 500")
	}
	return []byte("WEBVTT\n\n00:01.000 --> 00:02.000\nHola\n\n"), nil
}

func TestPlayExternalSubtitles(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	src := f.playSource(admin, "fakeexternal", "shows")
	ref := func(item string) string { return source.Ref{Source: src, Item: item}.String() }
	play := func(item string, extra map[string]any) Ticket {
		t.Helper()
		body := map[string]any{"item": ref(item), "start_ms": 0, "profile": "chrome"}
		for k, v := range extra {
			body[k] = v
		}
		w := f.do("POST", "/api/v1/playback", ann, body)
		expect(t, w, http.StatusCreated, "")
		tk := decode[Ticket](t, w)
		t.Cleanup(func() { f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil) })
		return tk
	}
	external := func(tk Ticket) (out []SubtitleTrack) {
		for _, s := range tk.Tracks.Subtitles {
			if s.External {
				out = append(out, s)
			}
		}
		return out
	}

	// They come after the file's own subtitle, as WebVTT served by Reeltinee, whatever the method.
	tk := play("ep", nil)
	if n := len(tk.Tracks.Subtitles); n != 3 || tk.Tracks.Subtitles[0].Index != 2 || tk.Tracks.Subtitles[0].External {
		t.Fatalf("tracks %+v", tk.Tracks.Subtitles)
	}
	ext := external(tk)
	if len(ext) != 2 || ext[0].Index != 50 || ext[0].Label != "Spanish · Latin" || ext[0].Language != "spa" ||
		ext[0].Delivery != "webvtt" || ext[0].Selected || ext[1].Index != 51 {
		t.Fatalf("external %+v", ext)
	}
	if !strings.HasPrefix(ext[0].URL, "/api/v1/playback/"+tk.ID+"/ext50.vtt?") || strings.Contains(ext[0].URL, "192.0.2.1") {
		t.Errorf("url %q", ext[0].URL)
	}
	w := f.do("GET", ext[0].URL, "", nil)
	expect(t, w, http.StatusOK, "")
	if !strings.HasPrefix(w.Body.String(), "WEBVTT") || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/vtt") {
		t.Errorf("served %q (%s)", w.Body.String(), w.Header().Get("Content-Type"))
	}
	fakeExternalMu.Lock()
	read := fakeExternalReads[len(fakeExternalReads)-1]
	fakeExternalMu.Unlock()
	if read != "ep  50 as "+annID {
		t.Errorf("read %q", read)
	}

	// Chosen by index, or by language when the file has none in it; the file's own English wins over an external one.
	if got := external(play("ep", map[string]any{"subtitle": 51})); len(got) != 2 || got[0].Selected || !got[1].Selected {
		t.Errorf("by index %+v", got)
	}
	if got := external(play("ep", map[string]any{"subtitle_language": "spa"})); len(got) != 2 || !got[0].Selected || got[1].Selected {
		t.Errorf("by language %+v", got)
	}
	tk = play("ep", map[string]any{"subtitle_language": "en"})
	if got := external(tk); got[0].Selected || got[1].Selected || !tk.Tracks.Subtitles[0].Selected {
		t.Errorf("embedded English: %+v", tk.Tracks.Subtitles)
	}

	// Nobody else's ticket, a name it doesn't list, or an unsigned or forged URL.
	tk = play("ep", nil)
	ext = external(tk)
	base := "/api/v1/playback/" + tk.ID + "/"
	expect(t, f.do("GET", base+"ext50.vtt", bob, nil), http.StatusNotFound, "not_found")
	expect(t, f.do("GET", base+"ext50.vtt", ann, nil), http.StatusOK, "")
	expect(t, f.do("GET", base+"ext99.vtt", ann, nil), http.StatusNotFound, "")
	expect(t, f.do("GET", base+"ext50.vtt?exp=9&sig=bad", "", nil), http.StatusNotFound, "not_found")
	expect(t, f.do("GET", strings.Replace(ext[0].URL, "ext50", "ext51", 1), "", nil), http.StatusNotFound, "not_found")
	expect(t, f.do("GET", ext[0].URL, "", nil), http.StatusOK, "")

	// A source that fails to list plays with none; one that fails to read answers 502 without its text.
	if tk := play("broken", nil); len(external(tk)) != 0 {
		t.Errorf("broken: %+v", tk.Tracks.Subtitles)
	}
	slow := play("slow", nil)
	w = f.do("GET", external(slow)[0].URL, "", nil)
	expect(t, w, http.StatusBadGateway, "subtitle_failed")
	if strings.Contains(w.Body.String(), "s3cret") {
		t.Errorf("leaked: %s", w.Body.String())
	}

	// An item with none, and a source without the capability, list only the file's own.
	if tk := play("plain", nil); len(external(tk)) != 0 || len(tk.Tracks.Subtitles) != 1 {
		t.Errorf("plain: %+v", tk.Tracks.Subtitles)
	}
	plainSrc := f.playSource(admin, "fakeplay", "films")
	tk = f.play(ann, source.Ref{Source: plainSrc, Item: "ep"}, "chrome")
	if len(external(tk)) != 0 {
		t.Errorf("fakeplay: %+v", tk.Tracks.Subtitles)
	}
}
