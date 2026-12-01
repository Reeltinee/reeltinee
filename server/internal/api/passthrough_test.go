//go:build unix

package api

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

// A provider's HLS channel a device plays as it is is passed through:
// no FFmpeg, its playlists renamed and its segments fetched once; a
// viewer who asks to convert, or the new player, gets FFmpeg's session.
func TestLivePassthrough(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	_, carol := f.user("carol", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "tv"), Item: "livehls-1"}

	a := f.play(ann, ref, remuxProfile)
	if !a.Passthrough || a.Method != "remux" || a.RawURL != "" || !a.Live || !slices.Contains(a.Reasons, playback.PassReason) ||
		a.LiveWindowSeconds != 0 {
		t.Fatalf("ann's ticket %+v", a)
	}
	if n := runs(t, f.ffmpegDir); n != 0 { // nor an ingest: its file would exist
		t.Errorf("%d FFmpeg runs", n)
	}
	w := f.get(a.URL, "", nil)
	expect(t, w, http.StatusOK, "")
	body := w.Body.String()
	noUpstreamSecrets(t, "playlist", body, f.up)
	seg := regexp.MustCompile(`(?m)^(p[0-9]+\.ts\?\S+)$`).FindStringSubmatch(body)
	if seg == nil || !strings.Contains(body, "#EXT-X-MEDIA-SEQUENCE:40") || strings.Contains(body, "token=") {
		t.Fatalf("playlist:\n%s", body)
	}
	dir := a.URL[:strings.LastIndex(a.URL, "/")+1]
	before := len(f.up.requests())
	for range 2 {
		expect(t, f.get(dir+seg[1], "", nil), http.StatusOK, "")
	}
	if n := len(f.up.requests()) - before; n != 1 {
		t.Errorf("the segment was fetched upstream %d times", n)
	}

	// Another viewer shares it.
	b := f.play(bob, ref, remuxProfile)
	if f.session(b.ID) != f.session(a.ID) || !b.Passthrough {
		t.Errorf("bob %+v", b)
	}
	// Converting is FFmpeg's, never the passed-through session's.
	w = f.do("POST", "/api/v1/playback", carol, map[string]any{"item": ref.String(), "profile": remuxProfile, "convert": true})
	expect(t, w, http.StatusCreated, "")
	c := decode[Ticket](t, w)
	if c.Passthrough || c.Method != "transcode" || f.session(c.ID) == f.session(a.ID) {
		t.Errorf("carol's converted ticket %+v", c)
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+c.ID, carol, nil), http.StatusNoContent, "")
	// The new player too: it reads a raw ingest.
	w = f.do("POST", "/api/v1/playback", carol, map[string]any{"item": ref.String(), "profile": remuxProfile, "raw": true})
	expect(t, w, http.StatusCreated, "")
	r := decode[Ticket](t, w)
	if r.Passthrough || r.RawURL == "" || f.session(r.ID) == f.session(a.ID) {
		t.Errorf("carol's raw ticket %+v", r)
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+r.ID, carol, nil), http.StatusNoContent, "")
	expect(t, f.do("DELETE", "/api/v1/playback/"+a.ID, ann, nil), http.StatusNoContent, "")
	expect(t, f.do("DELETE", "/api/v1/playback/"+b.ID, bob, nil), http.StatusNoContent, "")
	noUpstreamSecrets(t, "logs", f.logs.String(), f.up)
}

// The server's passthrough setting off (REELTINEE_PASSTHROUGH=off, or an
// admin's override), a channel the device would play as it is is read by
// FFmpeg like any other, and a session passed through before is joined by
// no one new; reset, the channel is passed through again.
func TestLivePassthroughOff(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "tv"), Item: "livehls-1"}

	// Bob's passed-through session, started while the setting was on, is
	// joined by no one once it's off.
	_, bob := f.user("bob", false)
	b0 := f.play(bob, ref, remuxProfile)
	if !b0.Passthrough {
		t.Fatalf("bob's ticket %+v", b0)
	}
	expect(t, f.do("PUT", "/api/v1/admin/settings/playback", admin, `{"passthrough": false}`), http.StatusOK, "")
	a := f.play(ann, ref, remuxProfile)
	if a.Passthrough || slices.Contains(a.Reasons, playback.PassReason) || f.session(a.ID) == f.session(b0.ID) {
		t.Fatalf("with passthrough off, ann's ticket %+v", a)
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+b0.ID, bob, nil), http.StatusNoContent, "")
	if !strings.Contains(f.logs.String(), "passthrough=false") {
		t.Error("the setting wasn't logged")
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+a.ID, ann, nil), http.StatusNoContent, "")

	expect(t, f.do("PUT", "/api/v1/admin/settings/playback", admin, `{"passthrough": null}`), http.StatusOK, "")
	b := f.play(ann, ref, remuxProfile)
	if !b.Passthrough {
		t.Fatalf("with passthrough reset, ann's ticket %+v", b)
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+b.ID, ann, nil), http.StatusNoContent, "")
}
