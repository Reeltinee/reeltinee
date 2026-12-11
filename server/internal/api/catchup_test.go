//go:build unix

package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/playback/playbacktest"
	"github.com/reeltinee/reeltinee/internal/source"
	_ "github.com/reeltinee/reeltinee/internal/source/xtream"
)

// "fakearchive" is a one-tuner channel source with a guide and an
// archive: OpenCatchup reads <url>/archive/<start>/<minutes>.ts.
func init() {
	source.Register("fakearchive", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakearchive", source.Shared, source.Guide, source.Catchup)
		if err != nil {
			return nil, err
		}
		return &fakeArchive{&fakeGuide{s.(*fake)}}, nil
	})
}

type fakeArchive struct{ *fakeGuide }

func (*fakeArchive) MaxStreams() int { return 1 }

func (a *fakeArchive) OpenCatchup(_ context.Context, _ source.Viewer, channelID string, start time.Time, length time.Duration) (source.Stream, error) {
	return source.Stream{URL: fmt.Sprintf("%s/archive/%d/%d.ts?token=%s", a.url, start.Unix(), int(length.Minutes()),
		url.QueryEscape(upstreamSecret)), Container: "ts", Duration: length}, nil
}

// xtreamServer is a fake Xtream provider: two channels, one archived for
// three days, a guide, and timeshift URLs it records.
type xtreamServer struct {
	*httptest.Server
	guide string
	mu    sync.Mutex
	paths []string
}

const (
	xtreamUser = "reeltinee-user"
	xtreamPass = "s3cr#t-pw"
)

func newXtreamServer(t *testing.T, guide string) *xtreamServer {
	x := &xtreamServer{guide: guide}
	x.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		x.mu.Lock()
		x.paths = append(x.paths, r.URL.EscapedPath())
		x.mu.Unlock()
		q := r.URL.Query()
		if r.URL.Path != "/xmltv.php" && r.URL.Path != "/player_api.php" {
			if strings.HasPrefix(r.URL.Path, "/timeshift/") {
				w.Write(make([]byte, 1000))
				return
			}
			http.NotFound(w, r)
			return
		}
		if q.Get("username") != xtreamUser || q.Get("password") != xtreamPass {
			w.Write([]byte(`{"user_info": {"auth": 0}}`))
			return
		}
		if r.URL.Path == "/xmltv.php" {
			w.Write([]byte(x.guide))
			return
		}
		switch q.Get("action") {
		case "get_live_categories":
			w.Write([]byte(`[{"category_id": "1", "category_name": "News"}]`))
		case "get_live_streams":
			w.Write([]byte(`[
				{"num": 1, "name": "Archived", "stream_id": 42, "epg_channel_id": "one.uk", "category_id": "1",
				 "tv_archive": 1, "tv_archive_duration": "3"},
				{"num": 2, "name": "Live Only", "stream_id": "43", "epg_channel_id": "two.uk", "category_id": 1,
				 "tv_archive": 0}]`))
		case "":
			w.Write([]byte(`{"user_info": {"auth": 1}, "server_info": {"timezone": "Europe/Amsterdam"}}`))
		default:
			w.Write([]byte(`[]`))
		}
	}))
	t.Cleanup(x.Close)
	return x
}

func (x *xtreamServer) timeshifts() []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	var out []string
	for _, p := range x.paths {
		if strings.HasPrefix(p, "/timeshift/") {
			out = append(out, p)
		}
	}
	return out
}

// xmltvProgramme is a program in XMLTV.
func xmltvProgramme(channel, title string, start, stop time.Time) string {
	const f = "20060102150405 -0700"
	return fmt.Sprintf(`<programme start="%s" stop="%s" channel="%s"><title>%s</title></programme>`,
		start.Format(f), stop.Format(f), channel, title)
}

// relayUpstreams are the upstream URLs the relay's tokens read.
func (f *fixture) relayUpstreams() []string {
	f.relay.mu.Lock()
	defer f.relay.mu.Unlock()
	var out []string
	for _, e := range f.relay.entries {
		out = append(out, e.upstream.EscapedPath())
	}
	return out
}

func TestCatchupXtream(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	bobID, bob := f.user("bob", false)

	now := time.Now()
	base := now.UTC().Truncate(time.Hour)
	earlier := base.Add(-3*time.Hour + 30*time.Second) // archives start on the minute: 30 s to skip
	ancient := base.AddDate(0, 0, -5)
	xs := newXtreamServer(t, `<?xml version="1.0"?><tv>`+
		xmltvProgramme("one.uk", "Ancient", ancient, ancient.Add(time.Hour))+
		xmltvProgramme("one.uk", "Earlier", earlier, base.Add(-2*time.Hour))+
		xmltvProgramme("one.uk", "Now", now.Add(-30*time.Minute), now.Add(30*time.Minute))+
		xmltvProgramme("one.uk", "Later", now.Add(30*time.Minute), now.Add(90*time.Minute))+
		xmltvProgramme("two.uk", "Past", base.Add(-3*time.Hour), base.Add(-2*time.Hour))+
		`</tv>`)
	w := f.do("POST", "/api/v1/admin/sources", admin, map[string]any{"kind": "xtream", "name": "iptv",
		"config":      map[string]any{"url": xs.URL, "username": xtreamUser, "password": xtreamPass},
		"allow_hosts": []string{strings.TrimPrefix(xs.URL, "http://")}})
	expect(t, w, http.StatusCreated, "")
	src := decode[Source](t, w).ID
	f.index()
	defer f.svc.guides.fetchWG.Wait()
	archived := source.Ref{Source: src, Item: "live:42"}
	liveOnly := source.Ref{Source: src, Item: "live:43"}

	// The guide marks the archived channel and its ended programs in
	// the last three days.
	q := url.Values{"from": {base.Add(-4 * time.Hour).Format(time.RFC3339)}, "to": {base.Add(2 * time.Hour).Format(time.RFC3339)}}
	w = f.do("GET", "/api/v1/guide?"+q.Encode(), ann, nil)
	expect(t, w, http.StatusOK, "")
	g := decode[Guide](t, w)
	if g.Incomplete || len(g.Channels) != 2 {
		t.Fatalf("guide %+v", g)
	}
	one, two := g.Channels[0], g.Channels[1]
	if one.Channel.Catchup == nil || one.Channel.Catchup.Days != 3 || two.Channel.Catchup != nil {
		t.Errorf("channels' archives: %+v, %+v", one.Channel.Catchup, two.Channel.Catchup)
	}
	marked := func(ps []Programme) []string {
		var out []string
		for _, p := range ps {
			if p.Catchup {
				out = append(out, p.Title)
			}
		}
		return out
	}
	if got := marked(one.Programmes); !slices.Equal(got, []string{"Earlier"}) || len(one.Programmes) < 3 {
		t.Errorf("one's catch-up programs %v of %v", got, progTitles(one.Programmes))
	}
	if got := marked(two.Programmes); len(got) != 0 {
		t.Errorf("two's catch-up programs %v", got)
	}
	q = url.Values{"from": {ancient.Add(-time.Hour).Format(time.RFC3339)}, "to": {ancient.Add(2 * time.Hour).Format(time.RFC3339)}}
	g = decode[Guide](t, f.do("GET", "/api/v1/guide?"+q.Encode(), ann, nil))
	if ps := g.Channels[0].Programmes; len(ps) != 1 || ps[0].Title != "Ancient" || ps[0].Catchup {
		t.Errorf("a program older than the archive: %+v", ps)
	}
	// Channel lists say so too.
	w = f.do("GET", "/api/v1/channels", ann, nil)
	if !strings.Contains(w.Body.String(), `"catchup":{"days":3}`) {
		t.Errorf("channels: %s", w.Body.String())
	}

	catchup := func(tok string, ref source.Ref, c map[string]any, extra ...any) *httptest.ResponseRecorder {
		t.Helper()
		body := map[string]any{"item": ref.String(), "profile": remuxProfile, "catchup": c}
		for i := 0; i+1 < len(extra); i += 2 {
			body[extra[i].(string)] = extra[i+1]
		}
		return f.do("POST", "/api/v1/playback", tok, body)
	}

	// Play "Earlier" from its start.
	w = catchup(ann, archived, map[string]any{"start": earlier.Format(time.RFC3339), "stop": base.Add(-2 * time.Hour)})
	expect(t, w, http.StatusCreated, "")
	tk := decode[Ticket](t, w)
	// Archive audio is encoded: the cut at the minute can split a frame.
	length := base.Add(-2 * time.Hour).Sub(earlier)
	if tk.Live || tk.Method != "transcode" || tk.DurationMs != length.Milliseconds() || tk.StartOffsetMs != 0 ||
		tk.Programme == nil || tk.Programme.Title != "Earlier" || !tk.Programme.Catchup || !tk.Programme.Start.Equal(earlier) {
		t.Fatalf("ticket %+v", tk)
	}
	for _, s := range []string{w.Body.String(), f.logs.String()} {
		for _, bad := range []string{xtreamPass, url.PathEscape(xtreamPass), xtreamUser, "/timeshift/"} {
			if strings.Contains(s, bad) {
				t.Errorf("%q leaked:\n%s", bad, s)
			}
		}
	}
	// The provider's timeshift URL, in its time zone, from the minute the
	// program starts in; FFmpeg skips the 30 seconds before its start.
	amsterdam, _ := time.LoadLocation("Europe/Amsterdam")
	stamp := func(t time.Time) string { return t.In(amsterdam).Format("2006-01-02:15-04") }
	first := "/timeshift/" + xtreamUser + "/s3cr%23t-pw/60/" + stamp(base.Add(-3*time.Hour)) + "/42.ts"
	if got := f.relayUpstreams(); !slices.Equal(got, []string{first}) {
		t.Errorf("relay reads %v, want %s", got, first)
	}
	args := fakeArgs(t, f.ffmpegDir)[0]
	in := playbacktest.ArgAfter(args, "-i")
	// The probe and FFmpeg read the archive once from its start, never
	// seeking it with more requests (source.Stream.Sequential).
	for _, a := range [][]string{fakeArgs(t, f.probeDir)[0], args} {
		if !hasArgs(a, "-seekable", "0", "-i", in) {
			t.Errorf("archive read without -seekable 0 before -i: %q", a)
		}
	}
	if !strings.HasPrefix(in, f.relay.base+"/relay/") || playbacktest.ArgAfter(args, "-ss") != "30" ||
		strings.Contains(strings.Join(args, " "), xtreamPass) || strings.Contains(strings.Join(args, " "), "timeshift") {
		t.Errorf("ffmpeg args %q", args)
	}
	// The relay reaches the provider's archive.
	resp, err := http.Get(in)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !slices.Contains(xs.timeshifts(), first) {
		t.Errorf("relay read: %d, provider saw %v", resp.StatusCode, xs.timeshifts())
	}

	// A seek past what is written asks for the archive from that minute,
	// and the session begins a second in, 44 s before the position.
	s := decode[SeekResult](t, f.do("POST", "/api/v1/playback/"+tk.ID+"/seek", ann, map[string]any{"position_ms": (30*time.Minute + 15*time.Second).Milliseconds()}))
	if !s.Restarted || s.OffsetMs != (29*time.Minute+31*time.Second).Milliseconds() {
		t.Fatalf("seek %+v", s)
	}
	second := "/timeshift/" + xtreamUser + "/s3cr%23t-pw/30/" + stamp(base.Add(-3*time.Hour+30*time.Minute)) + "/42.ts"
	if got := f.relayUpstreams(); !slices.Equal(got, []string{second}) {
		t.Errorf("relay reads %v after the seek, want %s", got, second)
	}
	// The second is skipped by reading (-ss after -i), not by seeking the archive.
	if runs := fakeArgs(t, f.ffmpegDir); len(runs) != 2 || playbacktest.ArgAfter(runs[1], "-i") != in ||
		playbacktest.ArgAfter(runs[1][slices.Index(runs[1], "-i"):], "-ss") != "1" ||
		playbacktest.ArgAfter(runs[1], "-i") != in {
		t.Errorf("ffmpeg after the seek: %q", runs)
	}

	// A program has no place to come back to: nothing is written.
	expect(t, f.do("POST", "/api/v1/playback/"+tk.ID+"/progress", ann, map[string]any{"position_ms": 1900000}), http.StatusNoContent, "")
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, map[string]any{"position_ms": 1900000}), http.StatusNoContent, "")
	if p, _ := f.svc.watch.Get(context.Background(), annID, archived); p != (source.Position{}) {
		t.Errorf("catch-up position written: %+v", p)
	}
	if n := len(f.relayUpstreams()); n != 0 {
		t.Errorf("%d relay tokens left", n)
	}

	// Starting part way in: from the minute that falls in, a second in.
	w = catchup(ann, archived, map[string]any{"start": earlier}, "start_ms", 10*60*1000)
	expect(t, w, http.StatusCreated, "")
	tk = decode[Ticket](t, w)
	if tk.StartOffsetMs != (9*time.Minute + 31*time.Second).Milliseconds() {
		t.Errorf("start offset %d", tk.StartOffsetMs)
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")

	// For the Reeltinee engine (raw), the archive is copied, never encoded:
	// a copy session served as the ticket's raw ingest, its url too.
	w = catchup(ann, archived, map[string]any{"start": earlier}, "raw", true)
	expect(t, w, http.StatusCreated, "")
	tk = decode[Ticket](t, w)
	if tk.Method != "remux" || tk.RawURL == "" || tk.URL != tk.RawURL || tk.ProbeURL == "" ||
		!slices.Contains(tk.Reasons, catchupCopied) || tk.Live {
		t.Fatalf("raw catch-up ticket %+v", tk)
	}
	if n := len(fakeArgsIn(t, f.ffmpegDir, "raw_args")); n != 1 {
		t.Errorf("%d copy runs", n)
	}
	rw := f.get(tk.RawURL, "", nil)
	expect(t, rw, http.StatusOK, "")
	if !strings.Contains(rw.Body.String(), "r1_raw0_") || strings.Contains(rw.Body.String(), "EXT-X-MAP") {
		t.Errorf("raw playlist:\n%s", rw.Body.String())
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
	// Past what the engine decodes in time, it plays as without raw.
	w = catchup(ann, archived, map[string]any{"start": earlier}, "raw", true, "raw_limit", map[string]any{"max_pixel_rate": 1000})
	expect(t, w, http.StatusCreated, "")
	tk = decode[Ticket](t, w)
	if tk.Method != "transcode" || tk.RawURL != "" {
		t.Errorf("over the raw limit: %+v", tk)
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
	// The viewer's quality pick below the picture holds it too; one it
	// fits doesn't.
	w = catchup(ann, archived, map[string]any{"start": earlier}, "raw", true, "max_height", 480)
	expect(t, w, http.StatusCreated, "")
	tk = decode[Ticket](t, w)
	if tk.Method != "transcode" || tk.RawURL != "" {
		t.Errorf("picked at 480p: %+v", tk)
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
	w = catchup(ann, archived, map[string]any{"start": earlier}, "raw", true, "max_height", 1080)
	expect(t, w, http.StatusCreated, "")
	tk = decode[Ticket](t, w)
	if tk.RawURL == "" || !slices.Contains(tk.Reasons, catchupCopied) {
		t.Errorf("picked at 1080p: %+v", tk)
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")

	// What the guide and the archive don't allow.
	for _, c := range []struct {
		name   string
		ref    source.Ref
		req    map[string]any
		status int
		code   string
	}{
		{"no start", archived, map[string]any{}, http.StatusBadRequest, "bad_request"},
		{"stop before start", archived, map[string]any{"start": earlier, "stop": earlier.Add(-time.Minute)}, http.StatusBadRequest, "bad_request"},
		{"not a program's start", archived, map[string]any{"start": earlier.Add(time.Minute)}, http.StatusNotFound, "not_found"},
		{"another stop", archived, map[string]any{"start": earlier, "stop": base}, http.StatusNotFound, "not_found"},
		{"still on", archived, map[string]any{"start": now.Add(-30 * time.Minute).Truncate(time.Second)}, http.StatusConflict, "not_ended"},
		{"not yet on", archived, map[string]any{"start": now.Add(30 * time.Minute).Truncate(time.Second)}, http.StatusNotFound, "not_found"},
		{"older than the archive", archived, map[string]any{"start": ancient}, http.StatusNotFound, "not_found"},
		{"no archive", liveOnly, map[string]any{"start": base.Add(-3 * time.Hour)}, http.StatusNotFound, "not_found"},
		{"no such channel", source.Ref{Source: src, Item: "live:99"}, map[string]any{"start": earlier}, http.StatusNotFound, "not_found"},
	} {
		w := catchup(ann, c.ref, c.req)
		if w.Code != c.status {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body.String())
			continue
		}
		expect(t, w, c.status, c.code)
	}

	// Someone who may not see the source can't play its archive.
	gw := f.do("POST", "/api/v1/admin/groups", admin, map[string]any{"name": "nothing", "policy": map[string]any{"sources": []string{}}})
	expect(t, gw, http.StatusCreated, "")
	expect(t, f.do("PUT", "/api/v1/admin/groups/"+decode[Group](t, gw).ID+"/members/"+bobID, admin, nil), http.StatusOK, "")
	expect(t, catchup(bob, archived, map[string]any{"start": earlier}), http.StatusNotFound, "not_found")
	if len(f.svc.plays.all()) != 0 {
		t.Errorf("tickets left: %d", len(f.svc.plays.all()))
	}
	for _, bad := range []string{xtreamPass, url.PathEscape(xtreamPass), "/timeshift/"} {
		if strings.Contains(f.logs.String(), bad) {
			t.Errorf("logs carry %q", bad)
		}
	}
}

// A catch-up program holds one of the source's connections, like a live
// channel: a one-tuner source plays one or the other.
func TestCatchupLimits(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	src := f.playSource(admin, "fakearchive", "archive")
	now := time.Now()
	past := now.Add(-3 * time.Hour).Truncate(time.Minute)
	setCatalog("archive", "", source.Catalog{Items: []source.Item{
		{ID: "live-1", Kind: source.KindChannel, Title: "One", Number: 1, EPGID: "one.uk", CatchupDays: 2},
		{ID: "live-2", Kind: source.KindChannel, Title: "Two", Number: 2, EPGID: "two.uk"},
	}})
	fakeMu.Lock()
	fakeGuides["archive"] = []source.Programme{{EPGID: "one.uk", Title: "Earlier", Start: past, Stop: past.Add(time.Hour)}}
	fakeMu.Unlock()
	f.index()
	defer f.svc.guides.fetchWG.Wait()
	channel := source.Ref{Source: src, Item: "live-1"}
	play := func(tok string) *httptest.ResponseRecorder {
		return f.do("POST", "/api/v1/playback", tok, map[string]any{"item": channel.String(), "profile": remuxProfile,
			"catchup": map[string]any{"start": past}})
	}

	live := f.play(ann, source.Ref{Source: src, Item: "live-2"}, remuxProfile)
	probes := runs(t, f.probeDir)
	w := play(bob)
	expect(t, w, http.StatusServiceUnavailable, "busy")
	if !strings.Contains(w.Body.String(), "tuner") || runs(t, f.probeDir) != probes {
		t.Errorf("tuner refusal: %s (%d probes)", w.Body.String(), runs(t, f.probeDir))
	}
	f.svc.endTicket(context.Background(), f.svc.plays.get(live.ID), "test")

	w = play(bob)
	expect(t, w, http.StatusCreated, "")
	tk := decode[Ticket](t, w)
	if want := fmt.Sprintf("/archive/%d/60.ts", past.Unix()); !slices.ContainsFunc(f.relayUpstreams(), func(p string) bool { return p == want }) {
		t.Errorf("relay reads %v, want %s", f.relayUpstreams(), want)
	}
	if f.mgr.GroupSessions(src) != 1 {
		t.Errorf("%d sessions on the source", f.mgr.GroupSessions(src))
	}
	w = f.do("POST", "/api/v1/playback", ann, map[string]any{"item": source.Ref{Source: src, Item: "live-2"}.String(), "profile": remuxProfile})
	expect(t, w, http.StatusServiceUnavailable, "busy")
	expect(t, play(ann), http.StatusServiceUnavailable, "busy")
	noUpstreamSecrets(t, "logs", f.logs.String(), f.up)

	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, bob, nil), http.StatusNoContent, "")
	f.play(ann, source.Ref{Source: src, Item: "live-2"}, remuxProfile)
}

// A catch-up copy of a program whose video carries closed captions the
// engine reads lists them as its captions track, selected when asked for,
// as a channel's ticket does: the page shows the engine's captions only
// for a track it lists. In video the engine
// reads none from, chosen captions aren't copied at all.
func TestCatchupCopyCaptions(t *testing.T) {
	m, err := playback.ParseProbe([]byte(tracksProbe))
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []*int{nil, ptrInt(0)} {
		d, why := catchupCopy(m, PlayRequest{Raw: true, Subtitle: sub}, PlaybackLimits{})
		if why != "" || len(d.Subtitles) != 1 {
			t.Fatalf("subtitle %v: %q %+v", sub, why, d.Subtitles)
		}
		sp := d.Subtitles[0]
		if sp.Index != 0 || sp.Action != playback.Captions || sp.Label != playback.CaptionsLabel || sp.Selected != (sub != nil) {
			t.Errorf("subtitle %v: %+v", sub, sp)
		}
		f := newFixture(t, 0)
		tj := f.svc.ticketJSON(&ticket{id: "t1", raw: true, copied: true, session: &playback.Session{}}, m, d)
		if st := tj.Tracks.Subtitles; len(st) != 1 || st[0].Delivery != "captions" || st[0].Selected != (sub != nil) {
			t.Errorf("subtitle %v: ticket tracks %+v", sub, st)
		}
	}
	vc1 := m
	v := *m.Video
	v.Codec = "vc1"
	vc1.Video = &v
	if _, why := catchupCopy(vc1, PlayRequest{Raw: true, Subtitle: ptrInt(0)}, PlaybackLimits{}); why == "" {
		t.Error("VC-1 captions copied")
	}
	d, _ := catchupCopy(vc1, PlayRequest{Raw: true}, PlaybackLimits{})
	f := newFixture(t, 0)
	tj := f.svc.ticketJSON(&ticket{id: "t1", raw: true, copied: true, session: &playback.Session{}}, vc1, d)
	if st := tj.Tracks.Subtitles; len(st) != 1 || st[0].Delivery != "none" {
		t.Errorf("VC-1 copy's captions %+v", st)
	}
}

// A program whose archive minute begins with no parameter sets (pictures
// nothing can decode until its next SPS and PPS, long after) is read from
// the minute before, its start skipped; and a seek into that minute does
// the same. An archive the provider has no connection for is "busy", not
// a failure.
func TestCatchupMinuteWithoutParamSets(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakearchive", "archive")
	past := time.Now().Add(-3 * time.Hour).Truncate(time.Minute)
	setCatalog("archive", "", source.Catalog{Items: []source.Item{
		{ID: "live-1", Kind: source.KindChannel, Title: "One", Number: 1, EPGID: "one.uk", CatchupDays: 2},
	}})
	fakeMu.Lock()
	fakeGuides["archive"] = []source.Programme{{EPGID: "one.uk", Title: "Earlier", Start: past, Stop: past.Add(time.Hour)}}
	fakeMu.Unlock()
	f.index()
	defer f.svc.guides.fetchWG.Wait()
	channel := source.Ref{Source: src, Item: "live-1"}

	ts := captureTS(t, "h264-a53-captions.ts")
	broken := repeatTo(withoutParamSets(t, ts), tsJoinScanFor+tsPacket)
	badMinute := past.Add(10 * time.Minute)
	bad := func(at time.Time) string { return fmt.Sprintf("/archive/%d/", at.Unix()) }
	var status int
	f.up.mu.Lock()
	f.up.archive = func(p string) ([]byte, int) {
		// fakearchive asks for <the position's wall-clock time>; the
		// provider serves from the minute it falls in.
		var unix int64
		fmt.Sscanf(p, "/archive/%d/", &unix)
		switch minute := time.Unix(unix, 0).Truncate(time.Minute); {
		case status != 0:
			return nil, status
		case minute.Equal(past), minute.Equal(badMinute):
			return broken, 0
		}
		return ts, 0
	}
	f.up.mu.Unlock()
	archiveReads := func() []string {
		var out []string
		for _, r := range f.up.requests() {
			if strings.HasPrefix(r.URL.Path, "/archive/") {
				out = append(out, r.URL.Path)
			}
		}
		return out
	}

	w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": channel.String(), "profile": remuxProfile,
		"catchup": map[string]any{"start": past}})
	expect(t, w, http.StatusCreated, "")
	tk := decode[Ticket](t, w)
	before := fmt.Sprintf("/archive/%d/61.ts", past.Add(-time.Minute).Unix())
	if got := f.relayUpstreams(); !slices.Equal(got, []string{before}) {
		t.Errorf("relay reads %v, want the minute before, %s", got, before)
	}
	if got := archiveReads(); len(got) != 2 || !strings.HasPrefix(got[0], bad(past)) || got[1] != before {
		t.Errorf("archive requests %v: want the program's first minute, then the minute before once", got)
	}
	if tk.StartOffsetMs != 0 {
		t.Errorf("start_offset_ms %d: the minute before the program is skipped, not played", tk.StartOffsetMs)
	}
	if !strings.Contains(f.logs.String(), `start="no parameter sets"`) || !strings.Contains(f.logs.String(), `minute_before=true`) {
		t.Errorf("logs don't show the check and the retry:\n%s", f.logs.String())
	}

	// A seek into another such minute.
	w = f.do("POST", "/api/v1/playback/"+tk.ID+"/seek", ann, map[string]any{"position_ms": (10*time.Minute + 20*time.Second).Milliseconds()})
	expect(t, w, http.StatusOK, "")
	want := bad(badMinute.Add(-time.Minute + 20*time.Second))
	if got := f.relayUpstreams(); len(got) != 1 || !strings.HasPrefix(got[0], want) {
		t.Errorf("after the seek the relay reads %v, want the minute before (%s...)\n%s", got, want, f.logs.String())
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")

	f.up.mu.Lock()
	status = http.StatusServiceUnavailable
	f.up.mu.Unlock()
	probes := runs(t, f.probeDir)
	w = f.do("POST", "/api/v1/playback", ann, map[string]any{"item": channel.String(), "profile": remuxProfile,
		"catchup": map[string]any{"start": past}})
	expect(t, w, http.StatusServiceUnavailable, "busy")
	if runs(t, f.probeDir) != probes {
		t.Error("probed an archive the provider refused")
	}
}
