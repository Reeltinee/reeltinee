//go:build unix

package playback

import (
	"context"
	"embed"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// liveCaptures is embedded: CI runs the compiled tests in the FFmpeg image,
// without the source tree.
//
//go:embed testdata/live-captures/*.ts
var liveCaptures embed.FS

// TestRealLiveCaptures probes synthetic clips (testdata/live-captures,
// made by make.sh there) that reproduce live channels' raw ingest, and asks
// whether the Reeltinee engine plays them from MPEG-TS: H.264 whose parameter
// sets come ahead of the access unit delimiter, with AAC-LC, yes; AAC whose
// ADTS headers signal AAC Main (live channels send HE-AAC that way; the
// fixture is LC-encoded and Main-signaled, so ffprobe calls it Main) only
// where the page says its browser decodes HE-AAC: elsewhere its play goes
// to the browser's player at once.
func TestRealLiveCaptures(t *testing.T) {
	_, ffprobe := realTools(t)
	captures, err := fs.Sub(liveCaptures, "testdata/live-captures")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.FileServer(http.FS(captures)))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	p := &Prober{FFprobe: ffprobe, Policy: source.URLPolicy{AllowHosts: []string{u.Hostname()}}}
	for _, c := range []struct {
		file, want string
		caps       NewPlayerCaps
	}{
		{"h264-ps-before-aud.ts", "", NewPlayerCaps{}},
		{"aac-main-24k.ts", "AAC Main", NewPlayerCaps{}},
		{"aac-main-24k.ts", "", NewPlayerCaps{HEAAC: true}},
	} {
		m, err := p.Probe(context.Background(), source.Stream{URL: srv.URL + "/" + c.file, Container: "mpegts", Live: true})
		if err != nil {
			t.Fatalf("%s: %v", c.file, err)
		}
		if m.Video == nil || m.Video.Codec != "h264" {
			t.Fatalf("%s: video %+v", c.file, m.Video)
		}
		m.Container = "ts"
		got := NewPlayerUnplayable(m, m.DefaultAudio(), nil, c.caps)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s (audio %+v): %q, want %q", c.file, m.Audio, got, c.want)
		}
	}

	// Two clips whose pictures carry CEA-608 captions in A/53 user data, as
	// US broadcast does: the probe finds them, and the engine plays them
	// with the captions chosen (it reads them from the video itself; its
	// webgpu/engine.patch tests read these same clips).
	for _, c := range []struct{ file, codec string }{
		{"h264-a53-captions.ts", "h264"},
		{"mpeg2-a53-captions.ts", "mpeg2video"},
	} {
		m, err := p.Probe(context.Background(), source.Stream{URL: srv.URL + "/" + c.file, Container: "mpegts", Live: true})
		if err != nil {
			t.Fatalf("%s: %v", c.file, err)
		}
		if m.Video == nil || m.Video.Codec != c.codec || !m.Video.ClosedCaptions {
			t.Fatalf("%s: video %+v", c.file, m.Video)
		}
		m.Container = "ts"
		if why := NewPlayerUnplayable(m, m.DefaultAudio(), &m.Video.Index, NewPlayerCaps{}); why != "" {
			t.Errorf("%s with captions: %s", c.file, why)
		}
	}
}
