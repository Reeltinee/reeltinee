//go:build unix

package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/playback/playbacktest"
	"github.com/reeltinee/reeltinee/internal/source"
)

// mp4ProbeNamed is mp4Probe as ffprobe really writes it, naming its
// input.
var mp4ProbeNamed = strings.Replace(mp4Probe, `"format": {`,
	`"format": {"filename": "http://127.0.0.1:1/relay/relay-t0ken/m1.mp4", `, 1)

// newPlayerFixture is a fixture whose fake source counts as a media
// server for the new player.
func newPlayerFixture(t *testing.T, maxTranscodes int) *fixture {
	t.Helper()
	old := newPlayerSources
	newPlayerSources = append(slices.Clone(old), "fakeplay")
	t.Cleanup(func() { newPlayerSources = old })
	return newFixtureProbe(t, maxTranscodes, mp4ProbeNamed)
}

func rawPlay(f *fixture, tok string, ref source.Ref, extra map[string]any) Ticket {
	f.t.Helper()
	body := map[string]any{"item": ref.String(), "start_ms": 0, "profile": remuxProfile, "raw": true}
	for k, v := range extra {
		body[k] = v
	}
	w := f.do("POST", "/api/v1/playback", tok, body)
	expect(f.t, w, http.StatusCreated, "")
	noUpstreamSecrets(f.t, "ticket", w.Body.String(), f.up)
	return decode[Ticket](f.t, w)
}

// A movie asked for with raw plays from its file: a direct ticket whose
// file is its raw_url, read in byte ranges, with the file's probe and its
// text subtitles beside it.
func TestNewPlayerVOD(t *testing.T) {
	f := newPlayerFixture(t, 1)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	src := f.playSource(admin, "fakeplay", "films")
	ref := source.Ref{Source: src, Item: "m1"}

	// remuxProfile would remux it; the new player takes the file.
	tk := rawPlay(f, ann, ref, nil)
	if tk.Method != "direct" || len(tk.Reasons) != 0 || tk.RawURL != tk.URL ||
		!strings.HasPrefix(tk.URL, "/api/v1/playback/"+tk.ID+"/file?exp=") ||
		!strings.HasPrefix(tk.ProbeURL, "/api/v1/playback/"+tk.ID+"/probe?exp=") {
		t.Fatalf("ticket %+v", tk)
	}
	if len(tk.Tracks.Subtitles) != 1 || tk.Tracks.Subtitles[0].Delivery != "webvtt" ||
		!strings.HasPrefix(tk.Tracks.Subtitles[0].URL, "/api/v1/playback/"+tk.ID+"/text2.vtt?exp=") {
		t.Fatalf("subtitles %+v", tk.Tracks.Subtitles)
	}
	if n := len(f.mgr.Sessions()); n != 0 {
		t.Errorf("%d transcode sessions", n)
	}

	// Ranges and HEAD, signed, pass the source's 206 on; only Range and
	// the source's own credentials reach it.
	before := len(f.up.requests())
	w := f.get(tk.RawURL, "", http.Header{"Range": {"bytes=9000-"}, "Cookie": {"c=1"}})
	if w.Code != http.StatusPartialContent || !bytes.Equal(w.Body.Bytes(), f.up.body[9000:]) ||
		w.Header().Get("Content-Range") != "bytes 9000-9999/10000" || w.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("range: %d %v", w.Code, w.Header())
	}
	if got := f.up.requests()[before]; got.Header.Get("Range") != "bytes=9000-" ||
		got.Header.Get("Authorization") != upstreamSecret || got.Header.Get("Cookie") != "" {
		t.Errorf("upstream got %v", got.Header)
	}
	hw := httptest.NewRecorder()
	f.api.ServeHTTP(hw, httptest.NewRequest("HEAD", tk.RawURL, nil))
	if hw.Code != http.StatusOK || hw.Body.Len() != 0 || hw.Header().Get("Content-Length") != "10000" {
		t.Errorf("HEAD: %d %v %d bytes", hw.Code, hw.Header(), hw.Body.Len())
	}

	// The probe: ffprobe read the relay, and its answer names neither
	// the relay nor the source.
	w = f.get(tk.ProbeURL+"&kind=streams", "", nil)
	expect(t, w, http.StatusOK, "")
	noUpstreamSecrets(t, "probe", w.Body.String(), f.up)
	var probe struct {
		Streams []json.RawMessage `json:"streams"`
		Format  map[string]any    `json:"format"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &probe); err != nil || len(probe.Streams) != 3 ||
		probe.Format["duration"] != "100.000" || probe.Format["filename"] != nil ||
		strings.Contains(w.Body.String(), "relay-t0ken") {
		t.Errorf("probe %v: %s", err, w.Body.String())
	}
	w = f.get(tk.ProbeURL+"&kind=frame", "", nil)
	expect(t, w, http.StatusOK, "")
	args := fakeArgs(t, f.probeDir)
	last := args[len(args)-1]
	if !slices.Contains(last, "-show_frames") || !strings.HasPrefix(playbacktest.ArgAfter(last, "-i"), f.relay.base+"/relay/") {
		t.Errorf("frame probe args %q", last)
	}
	// Each kind is probed once per ticket.
	n := len(fakeArgs(t, f.probeDir))
	expect(t, f.get(tk.ProbeURL+"&kind=streams", "", nil), http.StatusOK, "")
	if len(fakeArgs(t, f.probeDir)) != n {
		t.Error("probe not kept")
	}
	expect(t, f.get(tk.ProbeURL+"&kind=format", "", nil), http.StatusBadRequest, "bad_request")

	// The subtitle: WebVTT from the asked position, read through the
	// relay.
	sub := tk.Tracks.Subtitles[0].URL
	w = f.get(sub+"&from=61500", "", nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/vtt; charset=utf-8" ||
		!strings.Contains(w.Body.String(), "00:01:01.500 --> 00:01:02.500\nHello") {
		t.Fatalf("subtitle: %d %v %q", w.Code, w.Header(), w.Body.String())
	}
	sargs := fakeArgsIn(t, f.ffmpegDir, "sub_args")
	sa := sargs[len(sargs)-1]
	if playbacktest.ArgAfter(sa, "-ss") != "61.500" || playbacktest.ArgAfter(sa, "-map") != "0:2" ||
		!strings.HasPrefix(playbacktest.ArgAfter(sa, "-i"), f.relay.base+"/relay/") {
		t.Errorf("subtitle args %q", sa)
	}
	expect(t, f.get(sub+"&from=-1", "", nil), http.StatusBadRequest, "")
	q := strings.SplitN(sub, "?", 2)[1]
	expect(t, f.get("/api/v1/playback/"+tk.ID+"/text1.vtt?"+q, "", nil), http.StatusNotFound, "not_found")

	// Signed for one name only; signed in, the owner only.
	fq, _ := url.ParseQuery(strings.SplitN(tk.RawURL, "?", 2)[1])
	expect(t, f.get("/api/v1/playback/"+tk.ID+"/probe?kind=streams&"+fq.Encode(), "", nil), http.StatusNotFound, "not_found")
	expect(t, f.get("/api/v1/playback/"+tk.ID+"/text2.vtt?"+fq.Encode(), "", nil), http.StatusNotFound, "not_found")
	expect(t, f.get("/api/v1/playback/"+tk.ID+"/probe?kind=streams", "", nil), http.StatusUnauthorized, "")
	expect(t, f.get("/api/v1/playback/"+tk.ID+"/probe?kind=streams", bob, nil), http.StatusNotFound, "not_found")
	expect(t, f.get("/api/v1/playback/"+tk.ID+"/probe?kind=streams", ann, nil), http.StatusOK, "")

	// No transcode slot taken: bob's transcode still starts.
	bt := f.play(bob, ref, transcodeProfile)
	if bt.Method != "transcode" {
		t.Errorf("bob's ticket %+v", bt)
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+bt.ID, bob, nil), http.StatusNoContent, "")

	// Stopping ends its URLs and the relay token.
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
	for _, u := range []string{tk.RawURL, tk.ProbeURL + "&kind=frame", sub} {
		expect(t, f.get(u, "", nil), http.StatusNotFound, "not_found")
	}
	f.relay.mu.Lock()
	left := len(f.relay.entries)
	f.relay.mu.Unlock()
	if left != 0 {
		t.Errorf("%d relay tokens left", left)
	}
	noUpstreamSecrets(t, "logs", f.logs.String(), f.up)
	if strings.Contains(f.logs.String(), "relay-t0ken") {
		t.Error("logs carry the probe's input")
	}
}

// A picture-based subtitle no longer sends a movie to the usual player:
// the raw direct ticket serves it as WebVTT cues of images, for the page
// to draw, read from the file through the relay.
func TestNewPlayerVODPictureSubtitle(t *testing.T) {
	old := newPlayerSources
	newPlayerSources = append(slices.Clone(old), "fakeplay")
	t.Cleanup(func() { newPlayerSources = old })
	// A PGS track, on a 16:9 picture stored 1440 wide.
	probe := strings.Replace(mp4ProbeNamed, `"codec_name": "subrip"`, `"codec_name": "hdmv_pgs_subtitle"`, 1)
	probe = strings.Replace(probe, `"width": 1920, "height": 1080,`, `"width": 1440, "height": 1080, "sample_aspect_ratio": "4:3",`, 1)
	f := newFixtureProbe(t, 1, probe)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "films"), Item: "m1"}

	for _, extra := range []map[string]any{nil, {"subtitle": 2}} {
		tk := rawPlay(f, ann, ref, extra)
		if tk.Method != "direct" || tk.RawURL != tk.URL || len(f.mgr.Sessions()) != 0 {
			t.Fatalf("ticket %+v", tk)
		}
		st := tk.Tracks.Subtitles
		if len(st) != 1 || st[0].Delivery != "picture" || st[0].Selected != (extra != nil) ||
			!strings.HasPrefix(st[0].URL, "/api/v1/playback/"+tk.ID+"/picture2.vtt?exp=") {
			t.Fatalf("subtitles %+v", st)
		}
		expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
	}

	tk := rawPlay(f, ann, ref, map[string]any{"subtitle": 2})
	sub := tk.Tracks.Subtitles[0].URL
	w := f.get(sub+"&from=61500", "", nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/vtt; charset=utf-8" {
		t.Fatalf("subtitle: %d %v %q", w.Code, w.Header(), w.Body.String())
	}
	body := w.Body.String()
	head, payload, ok := strings.Cut(strings.TrimPrefix(body, "WEBVTT\n\n"), "\n")
	var cue playback.PictureCue
	if !ok || head != "00:01:01.500 --> 00:01:02.500" || json.Unmarshal([]byte(strings.TrimSpace(payload)), &cue) != nil ||
		cue.X != 8 || cue.Y != 4 || cue.Width != 4 || cue.Height != 2 || cue.CanvasWidth != 16 || cue.CanvasHeight != 8 ||
		cue.Aspect < 1.777 || cue.Aspect > 1.778 || !strings.HasPrefix(cue.Src, "data:image/png;base64,") {
		t.Fatalf("picture cue %+v from %q", cue, body)
	}
	pargs := fakeArgsIn(t, f.ffmpegDir, "pic_args")
	pa := pargs[len(pargs)-1]
	if playbacktest.ArgAfter(pa, "-ss") != "61.500" || playbacktest.ArgAfter(pa, "-filter_complex") != "[0:2]null[pic]" ||
		!strings.HasPrefix(playbacktest.ArgAfter(pa, "-i"), f.relay.base+"/relay/") {
		t.Errorf("picture subtitle args %q", pa)
	}
	// Not a text track, nor another stream; signed for its own name only.
	q := strings.SplitN(sub, "?", 2)[1]
	expect(t, f.get("/api/v1/playback/"+tk.ID+"/text2.vtt?"+q, "", nil), http.StatusNotFound, "not_found")
	expect(t, f.get("/api/v1/playback/"+tk.ID+"/picture1.vtt?"+q, "", nil), http.StatusNotFound, "not_found")
	noUpstreamSecrets(t, "logs", f.logs.String(), f.up)

	// A catch-up copy is a stream, not a file: there a picture still sends
	// the play to the usual player (playback.NewPlayerUnplayable).
	m, _ := playback.ParseProbe([]byte(probe))
	if playback.NewPlayerUnplayable(m, 1, ptrInt(2), playback.NewPlayerCaps{}) == "" || playback.NewPlayerFileUnplayable(m, 1, ptrInt(2), playback.NewPlayerCaps{}) != "" {
		t.Error("picture subtitle rules")
	}
}

func ptrInt(i int) *int { return &i }

// A raw direct ticket counts toward the session limits like any play.
func TestNewPlayerVODLimits(t *testing.T) {
	f := newPlayerFixture(t, 0)
	f.svc.pb.MaxSessions = 1
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "films"), Item: "m1"}
	rawPlay(f, ann, ref, nil)
	w := f.do("POST", "/api/v1/playback", bob, map[string]any{"item": ref.String(), "profile": "chrome", "raw": true})
	expect(t, w, http.StatusServiceUnavailable, "busy")
}

// What the new player can't play goes the usual way.
func TestNewPlayerVODRefused(t *testing.T) {
	mpeg2 := strings.Replace(mp4ProbeNamed, `"codec_name": "h264"`, `"codec_name": "mpeg2video"`, 1)
	for _, c := range []struct {
		name, probe string
		extra       map[string]any
	}{
		{"mpeg2 in mp4", mpeg2, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			old := newPlayerSources
			newPlayerSources = append(slices.Clone(old), "fakeplay")
			t.Cleanup(func() { newPlayerSources = old })
			f := newFixtureProbe(t, 1, c.probe)
			_, admin := f.user("root", true)
			_, ann := f.user("ann", false)
			ref := source.Ref{Source: f.playSource(admin, "fakeplay", "films"), Item: "m1"}
			body := map[string]any{"item": ref.String(), "profile": "chrome", "raw": true}
			for k, v := range c.extra {
				body[k] = v
			}
			w := f.do("POST", "/api/v1/playback", ann, body)
			expect(t, w, http.StatusCreated, "")
			tk := decode[Ticket](t, w)
			if tk.Method == "direct" || tk.RawURL != "" || tk.ProbeURL != "" {
				t.Errorf("ticket %+v", tk)
			}
		})
	}
}

// A raw request says what the browser's decode keeps up with (raw_limit):
// a film past it plays the usual way, one within it from its file.
func TestNewPlayerVODRawLimit(t *testing.T) {
	uhd := strings.Replace(mp4ProbeNamed, `"width": 1920, "height": 1080`, `"width": 3840, "height": 2160`, 1)
	mobile := map[string]any{"max_pixel_rate": 1920 * 1080 * 60}
	for _, c := range []struct {
		name, probe string
		limit       map[string]any
		direct      bool
	}{
		{"4K24 past 1080p60", uhd, mobile, false},
		{"1080p24 within 1080p60", mp4ProbeNamed, mobile, true},
		{"4K24 with no limit", uhd, nil, true},
		{"8-bit within 8-bit", mp4ProbeNamed, map[string]any{"max_bit_depth": 8}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			old := newPlayerSources
			newPlayerSources = append(slices.Clone(old), "fakeplay")
			t.Cleanup(func() { newPlayerSources = old })
			f := newFixtureProbe(t, 1, c.probe)
			_, admin := f.user("root", true)
			_, ann := f.user("ann", false)
			ref := source.Ref{Source: f.playSource(admin, "fakeplay", "films"), Item: "m1"}
			body := map[string]any{"item": ref.String(), "profile": remuxProfile, "raw": true}
			if c.limit != nil {
				body["raw_limit"] = c.limit
			}
			w := f.do("POST", "/api/v1/playback", ann, body)
			expect(t, w, http.StatusCreated, "")
			tk := decode[Ticket](t, w)
			if got := tk.Method == "direct" && tk.RawURL != ""; got != c.direct {
				t.Errorf("from its file %v, want %v: %+v", got, c.direct, tk)
			}
		})
	}
}

// HE-AAC plays from its file only where the page says its browser decodes
// it (raw_audio "he-aac"); AAC Main from an MP4 file never does, since its
// AudioSpecificConfig names Main, which WebCodecs has no codec string for.
func TestNewPlayerVODHEAAC(t *testing.T) {
	heAACv2 := strings.Replace(mp4ProbeNamed, `"codec_name": "aac", "profile": "LC"`, `"codec_name": "aac", "profile": "HE-AACv2"`, 1)
	main := strings.Replace(mp4ProbeNamed, `"codec_name": "aac", "profile": "LC"`, `"codec_name": "aac", "profile": "Main"`, 1)
	if heAACv2 == mp4ProbeNamed || main == mp4ProbeNamed {
		t.Fatal("the probe's AAC track moved")
	}
	for _, c := range []struct {
		name, probe string
		rawAudio    []string
		direct      bool
	}{
		{"HE-AACv2, decoded", heAACv2, []string{"he-aac"}, true},
		{"HE-AACv2, not said", heAACv2, nil, false},
		{"HE-AACv2, unknown name", heAACv2, []string{"xhe-aac"}, false},
		{"AAC Main in MP4, decoded", main, []string{"he-aac"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			old := newPlayerSources
			newPlayerSources = append(slices.Clone(old), "fakeplay")
			t.Cleanup(func() { newPlayerSources = old })
			f := newFixtureProbe(t, 1, c.probe)
			_, admin := f.user("root", true)
			_, ann := f.user("ann", false)
			ref := source.Ref{Source: f.playSource(admin, "fakeplay", "films"), Item: "m1"}
			body := map[string]any{"item": ref.String(), "profile": remuxProfile, "raw": true}
			if c.rawAudio != nil {
				body["raw_audio"] = c.rawAudio
			}
			w := f.do("POST", "/api/v1/playback", ann, body)
			expect(t, w, http.StatusCreated, "")
			tk := decode[Ticket](t, w)
			if got := tk.Method == "direct" && tk.RawURL != ""; got != c.direct {
				t.Errorf("from its file %v, want %v: %+v", got, c.direct, tk)
			}
		})
	}
}

// The server's height limit: on conversions only (the
// default), a 4K film the device plays as it is is copied, and the new
// player plays it from its file; on every play, it is converted, and the
// new player doesn't get the file.
func TestHeightLimitAppliesTo(t *testing.T) {
	uhd := strings.Replace(mp4ProbeNamed, `"width": 1920, "height": 1080`, `"width": 3840, "height": 2160`, 1)
	for _, c := range []struct {
		name, appliesTo string
		raw             bool
		method          string
	}{
		{"conversions only", "", false, "remux"},
		{"conversions only, named", "conversions", false, "remux"},
		{"every play", "all", false, "transcode"},
		{"conversions only, new player", "", true, "direct"},
		{"every play, new player", "all", true, "transcode"},
	} {
		t.Run(c.name, func(t *testing.T) {
			old := newPlayerSources
			newPlayerSources = append(slices.Clone(old), "fakeplay")
			t.Cleanup(func() { newPlayerSources = old })
			f := newFixtureProbe(t, 1, uhd)
			lim := f.svc.pb.Defaults()
			lim.MaxHeight, lim.MaxHeightAppliesTo = 1080, c.appliesTo
			f.svc.pb.SetLimits(lim)
			_, admin := f.user("root", true)
			_, ann := f.user("ann", false)
			ref := source.Ref{Source: f.playSource(admin, "fakeplay", "films"), Item: "m1"}
			body := map[string]any{"item": ref.String(), "profile": remuxProfile, "raw": c.raw}
			w := f.do("POST", "/api/v1/playback", ann, body)
			expect(t, w, http.StatusCreated, "")
			tk := decode[Ticket](t, w)
			if tk.Method != c.method || (tk.RawURL != "") != (c.method == "direct") {
				t.Errorf("method %s (raw %q), want %s: %+v", tk.Method, tk.RawURL, c.method, tk)
			}
		})
	}
}

// hdr10Probe is what ffprobe writes of an HDR10 HEVC Main 10 film in
// Matroska (x265's encode, as TestRealNewPlayerHDR10 makes one), with
// E-AC-3 sound.
const hdr10Probe = `{"streams": [
  {"index": 0, "codec_type": "video", "codec_name": "hevc", "profile": "Main 10", "level": 120, "pix_fmt": "yuv420p10le",
   "width": 1920, "height": 1080, "field_order": "progressive", "avg_frame_rate": "24/1", "r_frame_rate": "24/1",
   "color_range": "tv", "color_space": "bt2020nc", "color_transfer": "smpte2084", "color_primaries": "bt2020"},
  {"index": 1, "codec_type": "audio", "codec_name": "eac3", "channels": 6, "sample_rate": "48000",
   "disposition": {"default": 1}, "tags": {"language": "eng"}}
], "format": {"format_name": "matroska,webm", "duration": "100.000", "bit_rate": "20000000"}}`

// An HDR10 HEVC film: a browser whose own player would need it tone
// mapped on the server (the chrome profile has neither HEVC nor HDR)
// gets its file for the Reeltinee engine, which tone-maps it in the page;
// without raw, or past an iPhone's or iPad's raw_limit (4K), it is
// converted as before.
func TestNewPlayerVODHDR10(t *testing.T) {
	uhd := strings.Replace(hdr10Probe, `"width": 1920, "height": 1080`, `"width": 3840, "height": 2160`, 1)
	mobile := map[string]any{"max_pixel_rate": 1920 * 1080 * 60}
	for _, c := range []struct {
		name, probe string
		raw         bool
		limit       map[string]any
		direct      bool
	}{
		{"1080p raw", hdr10Probe, true, nil, true},
		{"4K raw on a desktop", uhd, true, nil, true},
		{"1080p raw within mobile WebKit's limit", hdr10Probe, true, mobile, true},
		{"4K raw past mobile WebKit's limit", uhd, true, mobile, false},
		{"1080p without raw", hdr10Probe, false, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			old := newPlayerSources
			newPlayerSources = append(slices.Clone(old), "fakeplay")
			t.Cleanup(func() { newPlayerSources = old })
			f := newFixtureProbe(t, 1, c.probe)
			_, admin := f.user("root", true)
			_, ann := f.user("ann", false)
			ref := source.Ref{Source: f.playSource(admin, "fakeplay", "films"), Item: "m1"}
			body := map[string]any{"item": ref.String(), "profile": "chrome", "raw": c.raw}
			if c.limit != nil {
				body["raw_limit"] = c.limit
			}
			w := f.do("POST", "/api/v1/playback", ann, body)
			expect(t, w, http.StatusCreated, "")
			tk := decode[Ticket](t, w)
			if got := tk.Method == "direct" && tk.RawURL != "" && tk.ProbeURL != ""; got != c.direct {
				t.Fatalf("from its file %v, want %v: %+v", got, c.direct, tk)
			}
			if !c.direct && tk.Method != "transcode" {
				t.Errorf("converted ticket %+v", tk)
			}
			if c.direct && len(f.mgr.Sessions()) != 0 {
				t.Errorf("%d transcode sessions", len(f.mgr.Sessions()))
			}
		})
	}
}

// Closed captions chosen on a file the new player plays: it reads CEA-608
// from H.264, HEVC and MPEG-2 pictures itself, so the ticket stays raw and
// direct and serves them as "captions"; in other video (VC-1) they show
// only in the usual player, so the ticket is the usual remux.
func TestNewPlayerVODCaptions(t *testing.T) {
	for _, c := range []struct {
		codec string
		raw   bool
	}{{"h264", true}, {"vc1", false}} {
		t.Run(c.codec, func(t *testing.T) {
			probe := strings.Replace(mp4ProbeNamed, `"codec_name": "h264", "profile": "High",`,
				`"codec_name": "`+c.codec+`", "closed_captions": 1, "profile": "High",`, 1)
			old := newPlayerSources
			newPlayerSources = append(slices.Clone(old), "fakeplay")
			t.Cleanup(func() { newPlayerSources = old })
			f := newFixtureProbe(t, 1, probe)
			_, admin := f.user("root", true)
			_, ann := f.user("ann", false)
			src := f.playSource(admin, "fakeplay", "films")
			tk := rawPlay(f, ann, source.Ref{Source: src, Item: "m1"}, map[string]any{"subtitle": 0})
			var captions *SubtitleTrack
			for i, s := range tk.Tracks.Subtitles {
				if s.Index == 0 {
					captions = &tk.Tracks.Subtitles[i]
				}
			}
			if captions == nil || !captions.Selected || captions.Label != "Captions (CC1)" {
				t.Fatalf("subtitles %+v", tk.Tracks.Subtitles)
			}
			if c.raw && (tk.Method != "direct" || tk.RawURL == "" || captions.Delivery != "captions") {
				t.Errorf("ticket %s raw %q, captions %q", tk.Method, tk.RawURL, captions.Delivery)
			}
			if !c.raw && (tk.RawURL != "" || tk.Method == "direct") {
				t.Errorf("ticket %s raw %q, want the usual play", tk.Method, tk.RawURL)
			}
			expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")

			// Started with captions off, the file plays raw either way. The
			// track is "captions" only where the engine reads them; in VC-1
			// it is "none", so turning it on asks for a ticket that shows
			// them rather than the engine's, which shows nothing.
			tk = rawPlay(f, ann, source.Ref{Source: src, Item: "m1"}, nil)
			want := "none"
			if c.raw {
				want = "captions"
			}
			captions = nil
			for i, s := range tk.Tracks.Subtitles {
				if s.Index == 0 {
					captions = &tk.Tracks.Subtitles[i]
				}
			}
			if tk.Method != "direct" || tk.RawURL == "" || captions == nil || captions.Selected || captions.Delivery != want {
				t.Errorf("captions off: ticket %s raw %q, captions %+v, want %q", tk.Method, tk.RawURL, captions, want)
			}
		})
	}
}

// The viewer's quality pick (max_height) holds a file the new player
// would play raw: a film taller than the pick is converted down to it, as
// it would be without raw; one that fits stays raw.
func TestNewPlayerVODQualityPick(t *testing.T) {
	f := newPlayerFixture(t, 1)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "films"), Item: "m1"}

	tk := rawPlay(f, ann, ref, map[string]any{"max_height": 480})
	if tk.Method != "transcode" || tk.RawURL != "" {
		t.Fatalf("1080p film picked at 480p: %+v", tk)
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
	for _, h := range []int{0, 1080, 2160} {
		tk := rawPlay(f, ann, ref, map[string]any{"max_height": h})
		if tk.Method != "direct" || tk.RawURL == "" {
			t.Fatalf("1080p film picked at %d: %+v", h, tk)
		}
		expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
	}
}
