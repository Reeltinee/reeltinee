//go:build unix

package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/playback/playbacktest"
	"github.com/reeltinee/reeltinee/internal/source"
)

// A live ticket asked with raw gets the session's raw ingest: an MPEG-TS
// playlist and a server-side probe, signed for that ticket alone. Other
// tickets on the same shared session, other users and unsigned requests
// get nothing of it, and VOD tickets never have it.
func TestRawPlayback(t *testing.T) {
	f := newFixtureFFmpeg(t, 0, mp4Probe, "FAKE_MODE=forever",
		`FAKE_PROBE_JSON={"streams":[{"codec_name":"mpeg2video"}]}`)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "tv"), Item: "live-1"}

	// Bob joins first without raw: no raw URLs, no segmenter.
	b := f.play(bob, ref, remuxProfile)
	if b.RawURL != "" || b.ProbeURL != "" {
		t.Fatalf("ticket without raw: %+v", b)
	}
	if _, err := os.Stat(filepath.Join(f.ffmpegDir, "raw_args")); err == nil {
		t.Fatal("a segmenter ran unasked")
	}

	w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref.String(), "profile": remuxProfile, "raw": true})
	expect(t, w, http.StatusCreated, "")
	a := decode[Ticket](t, w)
	dir := "/api/v1/playback/" + a.ID + "/"
	if !strings.HasPrefix(a.RawURL, dir+"raw.m3u8?exp=") || !strings.HasPrefix(a.ProbeURL, dir+"probe?exp=") {
		t.Fatalf("raw ticket: %+v", a)
	}
	if f.session(a.ID) != f.session(b.ID) {
		t.Fatal("ann didn't join bob's session")
	}
	// Each ticket's log line says whether the play asked for raw.
	ticketLogged(t, f.logs.String(), "playback: live ticket", b.ID, false)
	ticketLogged(t, f.logs.String(), "playback: live ticket", a.ID, true)

	w = f.get(a.RawURL, "", nil)
	expect(t, w, http.StatusOK, "")
	if ct := w.Header().Get("Content-Type"); ct != "application/vnd.apple.mpegurl" {
		t.Errorf("playlist type %q", ct)
	}
	seg := regexp.MustCompile(`(?m)^(r1_raw1_[0-9]{6}\.ts)\?exp=\S+$`).FindStringSubmatch(w.Body.String())
	if seg == nil {
		t.Fatalf("raw playlist:\n%s", w.Body)
	}
	w = f.get(dir+seg[0], "", nil)
	expect(t, w, http.StatusOK, "")
	if w.Header().Get("Content-Type") != "video/mp2t" || w.Body.Len() == 0 {
		t.Errorf("segment: %v", w.Header())
	}
	// Signed for its own name only.
	if w := f.get(dir+seg[1]+a.RawURL[strings.Index(a.RawURL, "?"):], "", nil); w.Code == http.StatusOK {
		t.Errorf("segment under the playlist's signature: %d", w.Code)
	}
	// Ann, signed in, may use her ticket without the signature.
	expect(t, f.get(dir+"raw.m3u8", ann, nil), http.StatusOK, "")

	for _, kind := range []string{"streams", "frame"} {
		w = f.get(a.ProbeURL+"&kind="+kind, "", nil)
		expect(t, w, http.StatusOK, "")
		if !strings.Contains(w.Body.String(), "mpeg2video") || w.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s probe: %v %s", kind, w.Header(), w.Body)
		}
	}
	expect(t, f.get(a.ProbeURL+"&kind=packets", "", nil), http.StatusBadRequest, "")
	expect(t, f.get(a.ProbeURL, "", nil), http.StatusBadRequest, "")

	// Bob's ticket is on the same session but didn't ask: nothing raw.
	bdir := "/api/v1/playback/" + b.ID + "/"
	for _, name := range []string{"raw.m3u8", "probe?kind=streams", seg[1]} {
		if w := f.get(bdir+name, bob, nil); w.Code != http.StatusNotFound {
			t.Errorf("bob's %s: %d %s", name, w.Code, w.Body)
		}
	}
	// Bob can't use Ann's ticket; nobody can unsigned.
	for _, name := range []string{"raw.m3u8", "probe?kind=streams", seg[1]} {
		if w := f.get(dir+name, bob, nil); w.Code/100 != 4 {
			t.Errorf("bob on ann's %s: %d", name, w.Code)
		}
		if w := f.get(dir+name, "", nil); w.Code/100 != 4 {
			t.Errorf("unsigned %s: %d", name, w.Code)
		}
	}

	// VOD tickets ignore raw.
	vod := source.Ref{Source: f.playSource(admin, "fakeplay", "films"), Item: "m1"}
	w = f.do("POST", "/api/v1/playback", ann, map[string]any{"item": vod.String(), "profile": remuxProfile, "raw": true})
	expect(t, w, http.StatusCreated, "")
	v := decode[Ticket](t, w)
	if v.RawURL != "" || v.ProbeURL != "" {
		t.Errorf("VOD ticket with raw: %+v", v)
	}
	if w := f.get("/api/v1/playback/"+v.ID+"/raw.m3u8", ann, nil); w.Code != http.StatusNotFound {
		t.Errorf("VOD raw playlist: %d", w.Code)
	}
	ticketLogged(t, f.logs.String(), "playback: ticket", v.ID, true)
	n := f.play(bob, vod, remuxProfile)
	ticketLogged(t, f.logs.String(), "playback: ticket", n.ID, false)
}

// ticketLogged fails unless logs has msg's line for the ticket id with
// the field raw as given.
func ticketLogged(t *testing.T, logs, msg, id string, raw bool) {
	t.Helper()
	for _, l := range strings.Split(logs, "\n") {
		if strings.Contains(l, `msg="`+msg+`" ticket=`+id+" ") {
			if !strings.Contains(l, fmt.Sprintf(" raw=%t ", raw)) {
				t.Errorf("ticket %s logged without raw=%t: %s", id, raw, l)
			}
			return
		}
	}
	t.Errorf("no %q line for ticket %s", msg, id)
}

// heAACProbe is a news channel's HE-AAC raw ingest as ffprobe sees it: H.264
// with HE-AAC, which browsers' WebCodecs turn down.
const heAACProbe = `{"streams": [
  {"index": 0, "codec_type": "video", "codec_name": "h264", "profile": "High", "level": 42, "pix_fmt": "yuv420p",
   "width": 1920, "height": 1080, "field_order": "progressive", "avg_frame_rate": "60000/1001", "r_frame_rate": "60000/1001"},
  {"index": 1, "codec_type": "audio", "codec_name": "aac", "profile": "HE-AAC", "channels": 2, "sample_rate": "48000",
   "disposition": {"default": 1}}
], "format": {"format_name": "mpegts"}}`

// ltpProbe is heAACProbe with AAC LTP, a profile the engine doesn't play
// and the ingest doesn't convert.
var ltpProbe = strings.Replace(heAACProbe, `"profile": "HE-AAC"`, `"profile": "LTP"`, 1)

// A channel the engine can't play from its raw ingest (AAC LTP audio) gets
// a ticket without raw, so the page plays it in the browser's player at
// once, and its session's encoder starts.
func TestRawPlaybackDeclined(t *testing.T) {
	f := newFixtureFFmpeg(t, 0, ltpProbe, "FAKE_MODE=forever")
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "tv"), Item: "live-1"}

	w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref.String(), "profile": remuxProfile, "raw": true})
	expect(t, w, http.StatusCreated, "")
	a := decode[Ticket](t, w)
	if a.RawURL != "" || a.ProbeURL != "" {
		t.Fatalf("AAC LTP channel's ticket with raw: %+v", a)
	}
	if !strings.Contains(f.logs.String(), `why="the new player doesn't play AAC LTP audio"`) {
		t.Errorf("no live-not-raw line:\n%s", f.logs.String())
	}
	if _, err := os.Stat(filepath.Join(f.ffmpegDir, "raw_args")); err == nil {
		t.Error("a segmenter ran for a channel the engine can't play")
	}
	// Its HLS plays.
	expect(t, f.get(a.URL, ann, nil), http.StatusOK, "")
}

// ingestConvertsAudio says whether the live ingest FFmpeg ran with args
// encodes its audio to AAC-LC, copying the video.
func ingestConvertsAudio(args []string) bool {
	return playbacktest.ArgAfter(args, "-c") == "copy" && playbacktest.ArgAfter(args, "-c:a") == "aac" &&
		playbacktest.ArgAfter(args, "-profile:a") == "aac_low"
}

// An HE-AAC channel's ingest converts its sound to AAC-LC, copying the
// picture, so every player gets AAC-LC: a page that doesn't say its
// browser decodes HE-AAC gets the raw ingest too, and another viewer's
// page joins the same session with it. The Apple apps' engine
// re-encoded HE-AAC on the device and lost the picture's timing at a
// provider's gap.
func TestRawPlaybackHEAAC(t *testing.T) {
	f := newFixtureFFmpeg(t, 0, heAACProbe, "FAKE_MODE=forever")
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "tv"), Item: "live-1"}

	w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref.String(), "profile": remuxProfile, "raw": true})
	expect(t, w, http.StatusCreated, "")
	a := decode[Ticket](t, w)
	if !strings.Contains(a.RawURL, "/raw.m3u8?exp=") || a.ProbeURL == "" {
		t.Fatalf("HE-AAC channel's ticket without raw: %+v", a)
	}
	if strings.Contains(f.logs.String(), "playback: live not raw") {
		t.Errorf("live-not-raw line:\n%s", f.logs.String())
	}
	if a.Method != "remux" || len(a.Tracks.Audio) != 1 || a.Tracks.Audio[0].Codec != "aac" {
		t.Errorf("ticket for the converted channel: %+v", a)
	}
	expect(t, f.get(a.RawURL, "", nil), http.StatusOK, "")
	ingest := fakeArgsIn(t, f.ffmpegDir, "ingest_args")
	if len(ingest) != 1 || !ingestConvertsAudio(ingest[0]) {
		t.Errorf("ingest doesn't convert HE-AAC to AAC-LC: %q", ingest)
	}

	w = f.do("POST", "/api/v1/playback", bob, map[string]any{"item": ref.String(), "profile": remuxProfile, "raw": true,
		"raw_audio": []string{"he-aac"}})
	expect(t, w, http.StatusCreated, "")
	b := decode[Ticket](t, w)
	if !strings.Contains(b.RawURL, "/raw.m3u8?exp=") {
		t.Fatalf("bob's ticket without raw: %+v", b)
	}
	if f.session(a.ID) != f.session(b.ID) {
		t.Fatal("bob didn't join ann's session")
	}
	expect(t, f.get(b.URL, bob, nil), http.StatusOK, "")
}

// The Apple apps get an HE-AAC channel's raw ingest with its sound
// converted to AAC-LC, which their engine copies; a web page too.
func TestRawPlaybackHEAACApple(t *testing.T) {
	f := newFixtureFFmpeg(t, 0, heAACProbe, "FAKE_MODE=forever")
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "tv"), Item: "live-1"}

	for _, client := range []string{"tvos", "ios", "web"} {
		w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref.String(), "profile": remuxProfile, "raw": true,
			"client": client, "app_version": "1.0.1"})
		expect(t, w, http.StatusCreated, "")
		a := decode[Ticket](t, w)
		if !strings.Contains(a.RawURL, "/raw.m3u8?exp=") || a.ProbeURL == "" {
			t.Fatalf("%s: HE-AAC channel's ticket without raw: %+v", client, a)
		}
		expect(t, f.get(a.RawURL, "", nil), http.StatusOK, "")
		expect(t, f.do("DELETE", "/api/v1/playback/"+a.ID, ann, nil), http.StatusNoContent, "")
	}
	if strings.Contains(f.logs.String(), "playback: live not raw") {
		t.Errorf("live-not-raw line:\n%s", f.logs.String())
	}
	for _, args := range fakeArgsIn(t, f.ffmpegDir, "ingest_args") {
		if !ingestConvertsAudio(args) {
			t.Errorf("ingest doesn't convert HE-AAC to AAC-LC: %q", args)
		}
	}
}

// A viewer's quality pick (max_height) below the channel's picture takes
// the engine off the raw ingest, which is the channel as it is: the play
// is converted down to the pick instead. A pick the picture already fits
// keeps the raw ingest.
func TestRawPlaybackQualityPick(t *testing.T) {
	f := newFixtureFFmpeg(t, 0, heAACProbe, "FAKE_MODE=forever")
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "tv"), Item: "live-1"}
	play := func(maxHeight int) Ticket {
		t.Helper()
		w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref.String(), "profile": remuxProfile, "raw": true,
			"raw_audio": []string{"he-aac"}, "max_height": maxHeight})
		expect(t, w, http.StatusCreated, "")
		return decode[Ticket](t, w)
	}

	a := play(480)
	if a.RawURL != "" || a.ProbeURL != "" || a.Method != "transcode" {
		t.Fatalf("1080p channel picked at 480p, raw: %+v", a)
	}
	if !strings.Contains(f.logs.String(), `why="1080p is over the 480p cap"`) {
		t.Errorf("no live-not-raw line:\n%s", f.logs.String())
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+a.ID, ann, nil), http.StatusNoContent, "")

	if b := play(1080); !strings.Contains(b.RawURL, "/raw.m3u8?exp=") {
		t.Fatalf("1080p channel picked at 1080p, not raw: %+v", b)
	}
}
