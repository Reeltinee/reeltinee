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
	bitmap := strings.Replace(mp4ProbeNamed, `"codec_name": "subrip"`, `"codec_name": "hdmv_pgs_subtitle"`, 1)
	mpeg2 := strings.Replace(mp4ProbeNamed, `"codec_name": "h264"`, `"codec_name": "mpeg2video"`, 1)
	for _, c := range []struct {
		name, probe string
		extra       map[string]any
	}{
		{"mpeg2 in mp4", mpeg2, nil},
		{"bitmap subtitle", bitmap, map[string]any{"subtitle": 2}},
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
