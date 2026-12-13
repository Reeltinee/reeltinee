//go:build unix

package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/playback/playbacktest"
	"github.com/reeltinee/reeltinee/internal/source"
)

// The test binary doubles as a fake FFmpeg and ffprobe (see playbacktest).
func TestMain(m *testing.M) {
	playbacktest.Main()
	os.Exit(m.Run())
}

// The fake adapter's playback side. Items play from the source's url
// (an upstream test server): "live…" is a channel, "missing" doesn't
// exist, "down" fails as unavailable, anything else is a 100-second MP4.
var (
	fakeReports   = map[string][]source.Position{} // by source name
	fakeFavs      = map[string][]string{}          // by source name and account
	fakeResume    = map[string][]source.Resume{}   // by source name and account
	fakeResumeErr error                            // if set, Resuming fails
)

const upstreamSecret = "Bearer upstream-s3cret"

func (f *fake) Open(_ context.Context, v source.Viewer, itemID string) (source.Stream, error) {
	if f.identity == source.PerUser && v.Account == "" {
		return source.Stream{}, source.ErrNoAccount
	}
	switch {
	case itemID == "missing":
		return source.Stream{}, source.ErrNotFound
	case itemID == "down":
		return source.Stream{}, fmt.Errorf("GET %s/x?token=s3cret: %w", f.url, source.ErrUnavailable)
	case strings.HasPrefix(itemID, "livehls"):
		return source.Stream{URL: f.url + "/hls/live.m3u8", Container: "hls", Live: true}, nil
	case strings.HasPrefix(itemID, "live"):
		return source.Stream{URL: f.url + "/live.ts", Live: true}, nil
	}
	return source.Stream{
		URL:       f.url + "/media/" + url.PathEscape(itemID) + ".mp4?token=" + url.QueryEscape(upstreamSecret),
		Header:    http.Header{"Authorization": {upstreamSecret}, "User-Agent": {"Reeltinee-test"}},
		Container: "mp4", Duration: 100 * time.Second,
	}, nil
}

func (f *fake) Progress(context.Context, source.Viewer, string) (source.Position, error) {
	return source.Position{}, nil
}

func (f *fake) ReportProgress(ctx context.Context, v source.Viewer, itemID string, p source.Position) error {
	if strings.HasPrefix(itemID, "slow") {
		// A source that never answers: the write ends with its context.
		<-ctx.Done()
		return ctx.Err()
	}
	fakeMu.Lock()
	g := fakeGate
	if strings.HasPrefix(itemID, "gate") {
		fakeGate = nil
	} else {
		g = nil
	}
	fakeMu.Unlock()
	if g != nil {
		// The first write to a "gate…" item waits to be let through, as
		// a slow source's would.
		close(g.in)
		<-g.out
	}
	fakeMu.Lock()
	defer fakeMu.Unlock()
	fakeReports[f.name] = append(fakeReports[f.name], p)
	return nil
}

// fakeGate, when set, holds the next progress write to a "gate…" item:
// in closes when it arrives, and it goes on when out is closed.
var fakeGate *progressGate

type progressGate struct{ in, out chan struct{} }

func (f *fake) Favorites(_ context.Context, v source.Viewer) ([]string, error) {
	fakeMu.Lock()
	defer fakeMu.Unlock()
	return slices.Clone(fakeFavs[f.name+"/"+v.Account]), nil
}

func (f *fake) Resuming(_ context.Context, v source.Viewer, limit int) ([]source.Resume, error) {
	fakeMu.Lock()
	defer fakeMu.Unlock()
	if fakeResumeErr != nil {
		return nil, fakeResumeErr
	}
	rs := fakeResume[f.name+"/"+v.Account]
	return slices.Clone(rs[:min(limit, len(rs))]), nil
}

func (f *fake) SetFavorite(_ context.Context, v source.Viewer, itemID string, favorite bool) error {
	fakeMu.Lock()
	defer fakeMu.Unlock()
	k := f.name + "/" + v.Account
	fakeFavs[k] = slices.DeleteFunc(fakeFavs[k], func(s string) bool { return s == itemID })
	if favorite {
		fakeFavs[k] = append(fakeFavs[k], itemID)
	}
	return nil
}

func reports(name string) []source.Position {
	fakeMu.Lock()
	defer fakeMu.Unlock()
	return slices.Clone(fakeReports[name])
}

// mp4Probe is what fake ffprobe says every item is: H.264 and stereo AAC
// in MP4, with a text subtitle, 100 seconds.
const mp4Probe = `{"streams": [
  {"index": 0, "codec_type": "video", "codec_name": "h264", "profile": "High", "level": 40, "pix_fmt": "yuv420p",
   "width": 1920, "height": 1080, "field_order": "progressive", "avg_frame_rate": "24/1", "r_frame_rate": "24/1"},
  {"index": 1, "codec_type": "audio", "codec_name": "aac", "profile": "LC", "channels": 2, "sample_rate": "48000",
   "disposition": {"default": 1}, "tags": {"language": "eng"}},
  {"index": 2, "codec_type": "subtitle", "codec_name": "subrip", "tags": {"language": "eng"}}
], "format": {"format_name": "mov,mp4,m4a,3gp,3g2,mj2", "duration": "100.000", "bit_rate": "2000000"}}`

// Device profiles that make the fake item remux, transcode, or not play.
var (
	remuxProfile = map[string]any{"name": "tv", "containers": []string{"webm"},
		"video": []any{map[string]any{"codec": "h264"}}, "audio": []any{map[string]any{"codec": "aac"}}, "hls": true, "fmp4": true}
	transcodeProfile = map[string]any{"name": "hevc-only", "containers": []string{"mp4"},
		"video": []any{map[string]any{"codec": "hevc"}}, "audio": []any{map[string]any{"codec": "aac"}}, "hls": true, "fmp4": true}
	noProfile = map[string]any{"name": "nothing", "containers": []string{"webm"},
		"video": []any{map[string]any{"codec": "vp9"}}, "audio": []any{map[string]any{"codec": "opus"}}}
)

// upstream is a source's media server.
type upstream struct {
	*httptest.Server
	body []byte
	mu   sync.Mutex
	seen []*http.Request
	// archive, if set, answers an archive request (fakearchive's
	// /archive/...) with a body, or a status (body nil).
	archive func(path string) ([]byte, int)
	// refuse, if set, answers a live channel's stream (/live.ts) with a
	// status and a body instead, when its status isn't 0.
	refuse func() (int, string)
}

func newUpstream(t *testing.T) *upstream {
	u := &upstream{body: make([]byte, 10000)}
	for i := range u.body {
		u.body[i] = byte(i % 251)
	}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.seen = append(u.seen, r.Clone(context.Background()))
		archive, refuse := u.archive, u.refuse
		u.mu.Unlock()
		if refuse != nil && r.URL.Path == "/live.ts" {
			if status, body := refuse(); status != 0 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				w.Write([]byte(body))
				return
			}
		}
		if archive != nil && strings.HasPrefix(r.URL.Path, "/archive/") {
			body, status := archive(r.URL.Path)
			if body == nil {
				http.Error(w, http.StatusText(status), status)
				return
			}
			http.ServeContent(w, r, "x.ts", time.Time{}, bytes.NewReader(body))
			return
		}
		switch {
		case r.URL.Path == "/hls/live.m3u8":
			// A provider's live HLS channel, for passthrough; its segment
			// URLs carry the upstream's secret.
			tok := url.QueryEscape(upstreamSecret)
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXT-X-MEDIA-SEQUENCE:40\n#EXTINF:6.0,\nseg40.ts?token=" + tok +
				"\n#EXTINF:6.0,\nseg41.ts?token=" + tok + "\n"))
		case strings.HasPrefix(r.URL.Path, "/media/"), strings.HasSuffix(r.URL.Path, ".ts"):
			http.ServeContent(w, r, "x.mp4", time.Time{}, bytes.NewReader(u.body))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(u.Close)
	return u
}

func (u *upstream) host() string { return strings.TrimPrefix(u.URL, "http://") }

func (u *upstream) requests() []*http.Request {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.seen)
}

// fixture is a playback test environment: an API whose playback runs the
// fake FFmpeg and ffprobe, and an upstream.
type fixture struct {
	*env
	up        *upstream
	relay     *Relay
	mgr       *playback.Manager
	ffmpegDir string
	probeDir  string
}

func newFixture(t *testing.T, maxTranscodes int) *fixture {
	t.Helper()
	return newFixtureProbe(t, maxTranscodes, mp4Probe)
}

// newFixtureProbe is newFixture with ffprobe saying probe of every item.
func newFixtureProbe(t *testing.T, maxTranscodes int, probe string) *fixture {
	t.Helper()
	return newFixtureFFmpeg(t, maxTranscodes, probe, "FAKE_MODE=forever")
}

// newFixtureFFmpeg is newFixtureProbe with fake FFmpeg run with env (its
// FAKE_MODE and the like).
func newFixtureFFmpeg(t *testing.T, maxTranscodes int, probe string, env ...string) *fixture {
	t.Helper()
	return newFixtureWith(t, maxTranscodes, probe, nil, env...)
}

// newFixtureWith is newFixtureFFmpeg with opt changing the API's options
// too.
func newFixtureWith(t *testing.T, maxTranscodes int, probe string, opt func(*Options), env ...string) *fixture {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	relay, err := NewRelay(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { relay.Close() })
	f := &fixture{up: newUpstream(t), relay: relay, ffmpegDir: t.TempDir(), probeDir: t.TempDir()}
	f.mgr, err = playback.NewManager(playback.Config{
		FFmpeg: exe, FFprobe: exe, WorkDir: t.TempDir(), Policy: relay.Policy(), MaxTranscodes: maxTranscodes,
		Env: append([]string{"REELTINEE_FAKE=ffmpeg", "FAKE_DIR=" + f.ffmpegDir}, env...),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.mgr.Close(context.Background()) })
	prober := &playback.Prober{FFprobe: exe, Policy: relay.Policy(), Timeout: 10 * time.Second,
		Env: []string{"REELTINEE_FAKE=ffprobe", "FAKE_MODE=ok", "FAKE_DIR=" + f.probeDir, "FAKE_PROBE_JSON=" + probe}}
	f.env = newEnvWith(t, func(o *Options) {
		o.Playback = &Playback{Manager: f.mgr, Prober: prober, Relay: relay, MaxTranscodes: maxTranscodes, Passthrough: true}
		if opt != nil {
			opt(o)
		}
	})
	return f
}

// playSource adds a playing source reading from f's upstream (and the
// extra hosts, allow-listed too) and returns its ID.
func (f *fixture) playSource(admin, kind, name string, extra ...string) string {
	f.t.Helper()
	w := f.do("POST", "/api/v1/admin/sources", admin, map[string]any{"kind": kind, "name": name,
		"config": map[string]any{"url": f.up.URL}, "allow_hosts": append([]string{f.up.host()}, extra...)})
	expect(f.t, w, http.StatusCreated, "")
	return decode[Source](f.t, w).ID
}

func (f *fixture) play(tok string, ref source.Ref, profile any) Ticket {
	f.t.Helper()
	w := f.do("POST", "/api/v1/playback", tok, map[string]any{"item": ref.String(), "start_ms": 0, "profile": profile})
	expect(f.t, w, http.StatusCreated, "")
	return decode[Ticket](f.t, w)
}

// get fetches path (relative to the ticket's directory if base is set).
func (e *env) get(path, token string, header http.Header) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	for k, vs := range header {
		r.Header[k] = vs
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	e.api.ServeHTTP(w, r)
	return w
}

// fakeArgs are the argument lists of every fake run in dir.
func fakeArgs(t *testing.T, dir string) [][]string { return fakeArgsIn(t, dir, "args") }

// fakeArgsIn reads the argument lists the fake logged to file name:
// "args" for encoders, "ingest_args" for live ingests.
func fakeArgsIn(t *testing.T, dir, name string) [][]string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	var out [][]string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		out = append(out, strings.Split(strings.ReplaceAll(l, "\x1e", "\n"), "\x1f"))
	}
	return out
}

func noUpstreamSecrets(t *testing.T, what, s string, up *upstream) {
	t.Helper()
	for _, bad := range []string{"upstream-s3cret", up.host(), "/relay/"} {
		if strings.Contains(s, bad) {
			t.Errorf("%s contains %q:\n%s", what, bad, s)
		}
	}
}

func TestDirectPlay(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	src := f.playSource(admin, "fakeplay", "films")
	ref := source.Ref{Source: src, Item: "m1"}

	w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref.String(), "start_ms": 5000, "profile": "chrome"})
	expect(t, w, http.StatusCreated, "")
	noUpstreamSecrets(t, "ticket", w.Body.String(), f.up)
	tk := decode[Ticket](t, w)
	if tk.Method != "direct" || tk.DurationMs != 100000 || len(tk.Reasons) != 0 ||
		!strings.HasPrefix(tk.URL, "/api/v1/playback/"+tk.ID+"/file?exp=") {
		t.Fatalf("ticket %+v", tk)
	}
	if len(tk.Tracks.Audio) != 1 || !tk.Tracks.Audio[0].Selected || tk.Tracks.Audio[0].Label != "English" ||
		len(tk.Tracks.Subtitles) != 1 || tk.Tracks.Subtitles[0].Delivery != "none" {
		t.Errorf("tracks %+v", tk.Tracks)
	}
	// ffprobe read the relay, never the source.
	args := fakeArgs(t, f.probeDir)[0]
	if in := playbacktest.ArgAfter(args, "-i"); !strings.HasPrefix(in, f.relay.base+"/relay/") || !strings.HasSuffix(in, ".mp4") {
		t.Errorf("ffprobe input %q", in)
	}
	if j := strings.Join(args, " "); strings.Contains(j, "upstream-s3cret") || strings.Contains(j, f.up.host()) ||
		strings.Contains(j, "-headers") {
		t.Errorf("ffprobe args carry the source: %q", args)
	}

	// The signed URL, with Range and no credentials. Only Range reaches
	// the source, with the source's own credentials.
	before := len(f.up.requests())
	w = f.get(tk.URL, "", http.Header{"Range": {"bytes=100-199"}, "Cookie": {"c=1"}, "X-Extra": {"y"}})
	if w.Code != http.StatusPartialContent || !bytes.Equal(w.Body.Bytes(), f.up.body[100:200]) ||
		w.Header().Get("Content-Range") != "bytes 100-199/10000" || w.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("range: %d %q %v", w.Code, w.Body.String(), w.Header())
	}
	// A Cast receiver's page may read it, the ranges' headers included.
	if w.Header().Get("Access-Control-Allow-Origin") != "*" ||
		!strings.Contains(w.Header().Get("Access-Control-Expose-Headers"), "Content-Range") {
		t.Errorf("signed media without CORS: %v", w.Header())
	}
	got := f.up.requests()[before]
	if got.Header.Get("Range") != "bytes=100-199" || got.Header.Get("Authorization") != upstreamSecret ||
		got.Header.Get("Cookie") != "" || got.Header.Get("X-Extra") != "" {
		t.Errorf("upstream got %v", got.Header)
	}

	// Signed in instead of signed: the owner only.
	file := "/api/v1/playback/" + tk.ID + "/file"
	expect(t, f.get(file, ann, nil), http.StatusOK, "")
	expect(t, f.get(file, bob, nil), http.StatusGone, "ticket_gone")
	expect(t, f.get(file, "", nil), http.StatusUnauthorized, "")
	// Only a signed URL is shared with other origins.
	if w := f.get(file, ann, nil); w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("signed-in media shared with other origins: %v", w.Header())
	}
	if w := f.do("OPTIONS", tk.URL, "", nil); w.Code != http.StatusNoContent ||
		w.Header().Get("Access-Control-Allow-Headers") != "Range" || w.Body.Len() != 0 {
		t.Errorf("preflight: %d %v %q", w.Code, w.Header(), w.Body)
	}

	// Bad, expired, or another name's signatures are 404s.
	q, _ := url.ParseQuery(strings.SplitN(tk.URL, "?", 2)[1])
	for _, bad := range []string{
		file + "?exp=" + q.Get("exp") + "&sig=" + strings.Repeat("A", len(q.Get("sig"))),
		file + "?exp=" + q.Get("exp") + "0&sig=" + q.Get("sig"),
		file + "?sig=" + q.Get("sig"),
		file + "?" + f.svc.media.query(tk.ID, "someone-else", "file", time.Now().Add(time.Hour)),
		file + "?" + f.svc.media.query(tk.ID, f.svc.plays.get(tk.ID).userID, "file", time.Now().Add(-time.Second)),
		"/api/v1/playback/" + tk.ID + "/master.m3u8?" + q.Encode(),
	} {
		expect(t, f.get(bad, "", nil), http.StatusNotFound, "not_found")
	}

	// Someone else can't control it; the owner can.
	pos := map[string]any{"position_ms": 1000}
	expect(t, f.do("POST", "/api/v1/playback/"+tk.ID+"/progress", bob, pos), http.StatusGone, "ticket_gone")
	expect(t, f.do("POST", "/api/v1/playback/"+tk.ID+"/seek", bob, pos), http.StatusGone, "ticket_gone")
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, bob, nil), http.StatusGone, "ticket_gone")
	if s := decode[SeekResult](t, f.do("POST", "/api/v1/playback/"+tk.ID+"/seek", ann, pos)); s != (SeekResult{}) {
		t.Errorf("direct seek %+v", s)
	}

	// A disabled user's URLs stop at once.
	f.exec(`UPDATE users SET disabled = 1 WHERE username = 'ann'`)
	expect(t, f.get(tk.URL, "", nil), http.StatusNotFound, "not_found")
	f.exec(`UPDATE users SET disabled = 0 WHERE username = 'ann'`)
	expect(t, f.get(tk.URL, "", nil), http.StatusOK, "")
	// A store that can't say is a 503 to try again, not a 404 that ends the play.
	f.exec(`ALTER TABLE users RENAME TO users_away`)
	w = f.get(tk.URL, "", nil)
	f.exec(`ALTER TABLE users_away RENAME TO users`)
	expect(t, w, http.StatusServiceUnavailable, "unavailable")
	if w.Header().Get("Retry-After") == "" {
		t.Error("503 without Retry-After")
	}
	expect(t, f.get(tk.URL, "", nil), http.StatusOK, "")

	// Stopping ends the URL.
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
	expect(t, f.get(tk.URL, "", nil), http.StatusGone, "ticket_gone")
	noUpstreamSecrets(t, "logs", f.logs.String(), f.up)
}

func TestSessionPlay(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "films"), Item: "m1"}

	w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref.String(), "start_ms": 30000, "profile": remuxProfile})
	expect(t, w, http.StatusCreated, "")
	noUpstreamSecrets(t, "ticket", w.Body.String(), f.up)
	tk := decode[Ticket](t, w)
	if tk.Method != "remux" || tk.StartOffsetMs != 30000 || !slices.Equal(tk.Reasons, []string{"container mp4 is not played directly"}) ||
		!strings.HasPrefix(tk.URL, "/api/v1/playback/"+tk.ID+"/master.m3u8?exp=") {
		t.Fatalf("ticket %+v", tk)
	}
	if st := tk.Tracks.Subtitles; len(st) != 1 || st[0].Delivery != "webvtt" ||
		!strings.HasPrefix(st[0].URL, "/api/v1/playback/"+tk.ID+"/sub0.vtt?exp=") {
		t.Errorf("subtitles %+v", st)
	}
	// FFmpeg reads the relay, with nothing of the source in its arguments.
	args := fakeArgs(t, f.ffmpegDir)[0]
	if in := playbacktest.ArgAfter(args, "-i"); !strings.HasPrefix(in, f.relay.base+"/relay/") {
		t.Errorf("ffmpeg input %q", in)
	}
	if j := strings.Join(args, " "); strings.Contains(j, "upstream-s3cret") || strings.Contains(j, f.up.host()) {
		t.Errorf("ffmpeg args carry the source: %q", args)
	}

	// Follow the signed URLs without credentials, as a player would.
	dir := "/api/v1/playback/" + tk.ID + "/"
	w = f.get(tk.URL, "", nil)
	expect(t, w, http.StatusOK, "")
	video := ""
	for _, l := range strings.Split(w.Body.String(), "\n") {
		if strings.HasPrefix(l, "video.m3u8?exp=") {
			video = l
		}
		if strings.Contains(l, `URI="`) && !strings.Contains(l, `.m3u8?exp=`) {
			t.Errorf("unsigned URI in master: %s", l)
		}
	}
	if video == "" {
		t.Fatalf("master:\n%s", w.Body.String())
	}
	w = f.get(dir+video, "", nil)
	expect(t, w, http.StatusOK, "")
	var seg string
	for _, l := range strings.Split(w.Body.String(), "\n") {
		if l != "" && !strings.HasPrefix(l, "#") {
			if !strings.Contains(l, "?exp=") {
				t.Errorf("unsigned segment %q", l)
			}
			seg = l
		}
		if strings.HasPrefix(l, "#EXT-X-MAP") && !strings.Contains(l, "?exp=") {
			t.Errorf("unsigned init segment: %s", l)
		}
	}
	expect(t, f.get(dir+seg, "", nil), http.StatusOK, "")
	expect(t, f.get(dir+strings.Replace(seg, "sig=", "sig=x", 1), "", nil), http.StatusNotFound, "not_found")
	name, _, _ := strings.Cut(seg, "?")
	expect(t, f.get(dir+name, ann, nil), http.StatusOK, "")
	expect(t, f.get(dir+name, bob, nil), http.StatusGone, "ticket_gone")
	expect(t, f.get(dir+"master.m3u8", bob, nil), http.StatusGone, "ticket_gone")

	// Seek and stop, as the owner only.
	expect(t, f.do("POST", "/api/v1/playback/"+tk.ID+"/seek", bob, map[string]any{"position_ms": 0}), http.StatusGone, "ticket_gone")
	s := decode[SeekResult](t, f.do("POST", "/api/v1/playback/"+tk.ID+"/seek", ann, map[string]any{"position_ms": 80000}))
	if s.OffsetMs != 80000 || !s.Restarted {
		t.Errorf("seek %+v", s)
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
	if _, ok := f.mgr.Get(tk.ID); ok {
		t.Error("session still running")
	}
	expect(t, f.get(tk.URL, "", nil), http.StatusGone, "ticket_gone")
	if n := len(f.relay.entries); n != 0 {
		t.Errorf("%d relay tokens left", n)
	}
	noUpstreamSecrets(t, "logs", f.logs.String(), f.up)
}

// The subtitle a play asks for: a text one turns a direct play into a
// remux serving its WebVTT; a bitmap one is burned in by a transcode.
func TestPlaySubtitle(t *testing.T) {
	probe := strings.Replace(mp4Probe,
		`{"index": 2, "codec_type": "subtitle", "codec_name": "subrip", "tags": {"language": "eng"}}`,
		`{"index": 2, "codec_type": "subtitle", "codec_name": "subrip", "tags": {"language": "eng"}},
  {"index": 3, "codec_type": "subtitle", "codec_name": "hdmv_pgs_subtitle", "tags": {"language": "fre"}}`, 1)
	f := newFixtureProbe(t, 0, probe)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "films"), Item: "m1"}
	play := func(sub any) Ticket {
		t.Helper()
		body := map[string]any{"item": ref.String(), "start_ms": 0, "profile": "chrome"}
		if sub != nil {
			body["subtitle"] = sub
		}
		w := f.do("POST", "/api/v1/playback", ann, body)
		expect(t, w, http.StatusCreated, "")
		tk := decode[Ticket](t, w)
		expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
		return tk
	}

	tk := play(nil)
	if st := tk.Tracks.Subtitles; tk.Method != "direct" || len(st) != 2 || st[0].Delivery != "none" || st[0].Selected ||
		st[1].Delivery != "burn-in" || st[1].Selected {
		t.Fatalf("no subtitle: %s %+v", tk.Method, st)
	}

	tk = play(2)
	if st := tk.Tracks.Subtitles; tk.Method != "remux" || st[0].Delivery != "webvtt" || !st[0].Selected ||
		!strings.HasPrefix(st[0].URL, "/api/v1/playback/"+tk.ID+"/sub0.vtt?exp=") || st[1].Selected ||
		!slices.Equal(tk.Reasons, []string{"subtitle track 2 is converted to WebVTT"}) {
		t.Fatalf("text: %s %+v %q", tk.Method, st, tk.Reasons)
	}

	tk = play(3)
	if st := tk.Tracks.Subtitles; tk.Method != "transcode" || st[0].Delivery != "webvtt" || st[0].Selected ||
		st[1].Delivery != "burn-in" || !st[1].Selected {
		t.Fatalf("bitmap: %s %+v", tk.Method, st)
	}
	runs := fakeArgs(t, f.ffmpegDir)
	args := runs[len(runs)-1]
	if g := playbacktest.ArgAfter(args, "-filter_complex"); !strings.Contains(g, "[base][0:3]overlay=eof_action=pass") ||
		!slices.Contains(args, "[v]") {
		t.Errorf("burn-in args %q", args)
	}

	// A track that isn't there is ignored.
	if tk = play(7); tk.Method != "direct" {
		t.Errorf("unknown subtitle: %+v", tk)
	}
}

func TestPlayErrors(t *testing.T) {
	f := newFixture(t, 1)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakeplay", "films")
	hidden := f.playSource(admin, "fakeplayuser", "library") // ann has no account on it
	play := func(item string, profile any) *httptest.ResponseRecorder {
		return f.do("POST", "/api/v1/playback", ann, map[string]any{"item": source.Ref{Source: src, Item: item}.String(), "profile": profile})
	}
	expect(t, play("missing", "chrome"), http.StatusNotFound, "not_found")
	expect(t, play("down", "chrome"), http.StatusBadGateway, "source_unavailable")
	expect(t, play("m1", noProfile), http.StatusUnsupportedMediaType, "unplayable")
	expect(t, play("m1", "netscape"), http.StatusBadRequest, "bad_request")
	expect(t, play("m1", map[string]any{"name": strings.Repeat("x", maxProfileName+1)}), http.StatusBadRequest, "bad_request")
	expect(t, play("m1", map[string]any{"name": "a\nb"}), http.StatusBadRequest, "bad_request")
	expect(t, f.do("POST", "/api/v1/playback", ann, map[string]any{"item": source.Ref{Source: hidden, Item: "m1"}.String()}),
		http.StatusNotFound, "not_found")
	expect(t, f.do("POST", "/api/v1/playback", ann, map[string]any{"item": "garbage"}), http.StatusNotFound, "not_found")

	// The GPU takes one conversion; a second is refused cleanly, a copy isn't.
	f.play(ann, source.Ref{Source: src, Item: "m1"}, transcodeProfile)
	w := play("m2", transcodeProfile)
	expect(t, w, http.StatusServiceUnavailable, "busy")
	if w.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	f.play(ann, source.Ref{Source: src, Item: "m3"}, remuxProfile)

	// Without FFmpeg the server still answers, with 503.
	e := newEnv(t)
	_, tok := e.user("ann", false)
	expect(t, e.do("POST", "/api/v1/playback", tok, map[string]any{"item": "x"}), http.StatusServiceUnavailable, "playback_unavailable")
}

func TestRelay(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	other := newUpstream(t)   // another origin, allow-listed
	outside := newUpstream(t) // loopback, not allow-listed
	src := f.playSource(admin, "fakeplay", "films", other.host())
	client := f.svc.reg.get(src).net.streams()
	mux := http.NewServeMux()
	mux.HandleFunc("/hls/index.m3u8", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"key.bin\"\n#EXTINF:4,\nseg1.ts\n#EXTINF:4,\n%s/seg2.ts\n#EXT-X-ENDLIST\n", other.URL)
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, outside.URL+"/media/x", http.StatusFound)
	})
	mux.Handle("/", f.up.Config.Handler)
	f.up.Config.Handler = mux
	get := func(u string, h http.Header) *http.Response {
		t.Helper()
		req, _ := http.NewRequest("GET", u, nil)
		for k, v := range h {
			req.Header[k] = v
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	hdr := http.Header{"Authorization": {upstreamSecret}, "User-Agent": {"Reeltinee-test"}}

	// A redirect to loopback is refused: nothing reaches it.
	s, _, revoke, err := f.relay.add(src, client, source.Stream{URL: f.up.URL + "/redirect", Header: hdr})
	if err != nil {
		t.Fatal(err)
	}
	if resp := get(s.URL, nil); resp.StatusCode != http.StatusBadGateway || len(outside.requests()) != 0 {
		t.Errorf("redirect to loopback: %d, %d requests", resp.StatusCode, len(outside.requests()))
	}
	revoke()
	if resp := get(s.URL, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("revoked: %d", resp.StatusCode)
	}

	// Range is forwarded.
	s, _, _, _ = f.relay.add(src, client, source.Stream{URL: f.up.URL + "/media/m1.mp4", Header: hdr})
	resp := get(s.URL, http.Header{"Range": {"bytes=10-19"}, "X-Extra": {"1"}})
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusPartialContent || !bytes.Equal(body, f.up.body[10:20]) {
		t.Errorf("range: %d %v", resp.StatusCode, body)
	}

	// An HLS upstream: every URI goes through the relay, and the source's
	// headers go to its own origin only.
	s, _, _, _ = f.relay.add(src, client, source.Stream{URL: f.up.URL + "/hls/index.m3u8", Header: hdr})
	if !strings.HasSuffix(s.URL, "/media.m3u8") {
		t.Errorf("relay URL %s", s.URL)
	}
	resp = get(s.URL, nil)
	b, _ := io.ReadAll(resp.Body)
	pl := string(b)
	var uris []string
	for _, l := range strings.Split(pl, "\n") {
		switch {
		case strings.HasPrefix(l, "#EXT-X-KEY"):
			uris = append(uris, regexp.MustCompile(`URI="([^"]*)"`).FindStringSubmatch(l)[1])
		case l != "" && !strings.HasPrefix(l, "#"):
			uris = append(uris, l)
		}
	}
	if len(uris) != 3 || strings.Contains(pl, f.up.host()) || strings.Contains(pl, other.host()) {
		t.Fatalf("playlist:\n%s", pl)
	}
	for _, u := range uris {
		if !strings.HasPrefix(u, f.relay.base+"/relay/") {
			t.Errorf("not relayed: %s", u)
		}
	}
	if resp := get(uris[1], nil); resp.StatusCode != http.StatusOK {
		t.Errorf("segment 1: %d", resp.StatusCode)
	}
	if r := f.up.requests(); r[len(r)-1].URL.Path != "/hls/seg1.ts" || r[len(r)-1].Header.Get("Authorization") != upstreamSecret {
		t.Errorf("same-origin segment request %s %v", r[len(r)-1].URL, r[len(r)-1].Header)
	}
	if resp := get(uris[2], nil); resp.StatusCode != http.StatusOK {
		t.Errorf("segment 2: %d", resp.StatusCode)
	}
	if r := other.requests(); len(r) != 1 || r[0].Header.Get("Authorization") != "" || r[0].Header.Get("User-Agent") != "Reeltinee-test" {
		t.Errorf("other-origin segment request %v", r)
	}
	// A URI no playlist named is refused.
	u, _ := url.Parse(uris[2])
	parts := strings.Split(u.Path, "/")
	mac, _, _ := strings.Cut(parts[3], ".")
	forged := f.relay.base + "/relay/" + parts[2] + "/" + mac + "." +
		base64.RawURLEncoding.EncodeToString([]byte(other.URL+"/admin")) + "/media"
	if resp := get(forged, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("forged child: %d", resp.StatusCode)
	}
	if resp := get(f.relay.base+"/relay/nope/0/media.mp4", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown token: %d", resp.StatusCode)
	}
	// The playback manager may read the relay and nothing else on loopback.
	pol := f.relay.Policy()
	if source.CheckURL(context.Background(), s.URL, pol) != nil || source.CheckURL(context.Background(), outside.URL, pol) == nil {
		t.Error("relay policy")
	}
}

// A stop's last position is the last write, even when a periodic write
// to a slow source is still under way: it waits for that write instead
// of being overtaken by it.
func TestProgressStopWaitsForPeriodicWrite(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	perUser := f.playSource(admin, "fakeplayuser", "gated")
	expect(t, f.do("PUT", "/api/v1/admin/sources/"+perUser+"/accounts/"+annID, admin, map[string]any{"account_id": "jf-ann"}),
		http.StatusOK, "")
	before := len(reports("gated"))
	g := &progressGate{in: make(chan struct{}), out: make(chan struct{})}
	fakeMu.Lock()
	fakeGate = g
	fakeMu.Unlock()
	t.Cleanup(func() {
		fakeMu.Lock()
		fakeGate = nil
		fakeMu.Unlock()
	})

	tk := f.play(ann, source.Ref{Source: perUser, Item: "gate1"}, "chrome")
	periodic := make(chan struct{})
	go func() {
		defer close(periodic)
		f.do("POST", "/api/v1/playback/"+tk.ID+"/progress", ann, map[string]any{"position_ms": 20000, "paused": false})
	}()
	select {
	case <-g.in: // the periodic write is at the source, held
	case <-time.After(5 * time.Second):
		t.Fatal("the periodic write never reached the source")
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, map[string]any{"position_ms": 50000})
	}()
	// Give the stop time to overtake the held write, as it did before.
	select {
	case <-stopped:
		t.Error("the stop finished while an earlier write was still under way")
	case <-time.After(200 * time.Millisecond):
	}
	close(g.out)
	<-periodic
	<-stopped
	got := reports("gated")[before:]
	if len(got) != 2 || got[0].At != 20*time.Second || got[1].At != 50*time.Second {
		t.Errorf("writes %+v, want 20s then the stop's 50s", got)
	}
}

func TestProgressRouting(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	shared := f.playSource(admin, "fakeplay", "films")
	perUser := f.playSource(admin, "fakeplayuser", "library")
	expect(t, f.do("PUT", "/api/v1/admin/sources/"+perUser+"/accounts/"+annID, admin, map[string]any{"account_id": "jf-ann"}),
		http.StatusOK, "")
	ctx := context.Background()
	progress := func(id string, ms int64) {
		t.Helper()
		expect(t, f.do("POST", "/api/v1/playback/"+id+"/progress", ann, map[string]any{"position_ms": ms, "paused": false}),
			http.StatusNoContent, "")
	}
	watched := func(item string) source.Position {
		t.Helper()
		p, err := f.svc.watch.Get(ctx, annID, source.Ref{Source: shared, Item: item})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Shared: Reeltinee's watch state, at most every 10 seconds, and the last
	// position on stop.
	tk := f.play(ann, source.Ref{Source: shared, Item: "m1"}, "chrome")
	progress(tk.ID, 30000)
	if p := watched("m1"); p.At != 30*time.Second || p.Duration != 100*time.Second || p.Played {
		t.Errorf("first report %+v", p)
	}
	progress(tk.ID, 40000)
	if p := watched("m1"); p.At != 30*time.Second {
		t.Errorf("second report written within 10s: %+v", p)
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
	if p := watched("m1"); p.At != 40*time.Second {
		t.Errorf("after stop %+v", p)
	}
	if len(reports("library")) != 0 {
		t.Error("shared progress went to a source")
	}

	// 95% counts as played.
	tk = f.play(ann, source.Ref{Source: shared, Item: "m2"}, "chrome")
	progress(tk.ID, 96000)
	if p := watched("m2"); !p.Played || p.At != 0 {
		t.Errorf("at 96%% %+v", p)
	}
	tk = f.play(ann, source.Ref{Source: shared, Item: "m3"}, "chrome")
	progress(tk.ID, 94000)
	if p := watched("m3"); p.Played || p.At != 94*time.Second {
		t.Errorf("at 94%% %+v", p)
	}

	// Per-user: the source's tracker, as the user's account; nothing in Reeltinee.
	tk = f.play(ann, source.Ref{Source: perUser, Item: "m1"}, "chrome")
	progress(tk.ID, 20000)
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, map[string]any{"position_ms": 97000}), http.StatusNoContent, "")
	got := reports("library")
	if len(got) != 2 || got[0] != (source.Position{At: 20 * time.Second, Duration: 100 * time.Second}) ||
		got[1] != (source.Position{At: 97 * time.Second, Duration: 100 * time.Second, Played: true}) {
		t.Errorf("tracker got %+v", got)
	}
	if p, _ := f.svc.watch.Get(ctx, annID, source.Ref{Source: perUser, Item: "m1"}); p != (source.Position{}) {
		t.Errorf("per-user progress in Reeltinee: %+v", p)
	}

	// A play whose place hasn't moved since its last write (a paused
	// player still reporting) writes it idle, so the source leaves when
	// the item was last played as it is; its first write and one that
	// moved don't.
	tk = f.play(ann, source.Ref{Source: perUser, Item: "m2"}, "chrome")
	due := func() {
		t.Helper()
		pt := f.svc.plays.get(tk.ID)
		pt.mu.Lock()
		pt.written = time.Time{}
		pt.mu.Unlock()
	}
	progress(tk.ID, 20000)
	due()
	progress(tk.ID, 20000)
	due()
	progress(tk.ID, 20400)
	due()
	progress(tk.ID, 30000)
	got = reports("library")[2:]
	if len(got) != 4 || got[0].Idle || !got[1].Idle || !got[2].Idle || got[3].Idle || got[3].At != 30*time.Second {
		t.Errorf("paused reports %+v", got)
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")

	// A session that ends by itself writes its last report.
	tk = f.play(ann, source.Ref{Source: shared, Item: "m4"}, remuxProfile)
	progress(tk.ID, 10000)
	progress(tk.ID, 12000)
	f.mgr.Stop(tk.ID)
	f.svc.sweep(ctx, time.Now())
	if p := watched("m4"); p.At != 12*time.Second {
		t.Errorf("after the session ended %+v", p)
	}
	if f.svc.plays.get(tk.ID) != nil || len(f.relay.entries) != 0 {
		t.Error("ended session's ticket or relay token kept")
	}

	// An idle direct ticket ends.
	tk = f.play(ann, source.Ref{Source: shared, Item: "m5"}, "chrome")
	f.svc.sweep(ctx, time.Now())
	if f.svc.plays.get(tk.ID) == nil {
		t.Fatal("fresh direct ticket swept")
	}
	f.svc.sweep(ctx, time.Now().Add(directIdle+time.Second))
	if f.svc.plays.get(tk.ID) != nil {
		t.Error("idle direct ticket kept")
	}
}

func TestItemState(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	shared := f.playSource(admin, "fakeplay", "films")
	perUser := f.playSource(admin, "fakeplayuser", "statelib")
	hidden := f.playSource(admin, "fakeplayuser", "elsewhere")
	expect(t, f.do("PUT", "/api/v1/admin/sources/"+perUser+"/accounts/"+annID, admin, map[string]any{"account_id": "jf-ann"}),
		http.StatusOK, "")
	ctx := context.Background()
	item := func(src, id, what string) string {
		return "/api/v1/items/" + source.Ref{Source: src, Item: id}.String() + "/" + what
	}

	expect(t, f.do("PUT", item(shared, "m1", "played"), ann, nil), http.StatusNoContent, "")
	if p, _ := f.svc.watch.Get(ctx, annID, source.Ref{Source: shared, Item: "m1"}); !p.Played {
		t.Errorf("played %+v", p)
	}
	expect(t, f.do("DELETE", item(shared, "m1", "played"), ann, nil), http.StatusNoContent, "")
	if p, _ := f.svc.watch.Get(ctx, annID, source.Ref{Source: shared, Item: "m1"}); p.Played {
		t.Errorf("unplayed %+v", p)
	}
	expect(t, f.do("PUT", item(shared, "m1", "favorite"), ann, nil), http.StatusNoContent, "")
	if favs, _ := f.svc.watch.Favorites(ctx, annID); len(favs) != 1 || favs[0].Item != "m1" {
		t.Errorf("favorites %v", favs)
	}
	expect(t, f.do("DELETE", item(shared, "m1", "favorite"), ann, nil), http.StatusNoContent, "")
	if favs, _ := f.svc.watch.Favorites(ctx, annID); len(favs) != 0 {
		t.Errorf("favorites %v", favs)
	}

	// Per-user: at the source.
	expect(t, f.do("PUT", item(perUser, "m1", "played"), ann, nil), http.StatusNoContent, "")
	if r := reports("statelib"); len(r) != 1 || !r[0].Played {
		t.Errorf("tracker %+v", r)
	}
	expect(t, f.do("DELETE", item(perUser, "m1", "played"), ann, nil), http.StatusNotImplemented, "not_supported")

	// A per-user tracker that implements source.Unplayer (Jellyfin and
	// Emby) clears the mark at the source.
	unplayed := f.playSource(admin, "fakeplayunplayed", "unplaylib")
	expect(t, f.do("PUT", "/api/v1/admin/sources/"+unplayed+"/accounts/"+annID, admin, map[string]any{"account_id": "jf-ann"}),
		http.StatusOK, "")
	expect(t, f.do("PUT", item(unplayed, "m1", "played"), ann, nil), http.StatusNoContent, "")
	expect(t, f.do("DELETE", item(unplayed, "m1", "played"), ann, nil), http.StatusNoContent, "")
	if r := reports("unplaylib"); len(r) != 1 || !r[0].Played {
		t.Errorf("unplayer reported %+v", r)
	}
	fakeMu.Lock()
	cleared := slices.Clone(fakeUnplayed["unplaylib"])
	fakeMu.Unlock()
	if !slices.Equal(cleared, []string{"m1"}) {
		t.Errorf("unplayed at the source %v", cleared)
	}

	expect(t, f.do("PUT", item(perUser, "m2", "favorite"), ann, nil), http.StatusNoContent, "")
	fakeMu.Lock()
	favs := slices.Clone(fakeFavs["statelib/jf-ann"])
	fakeMu.Unlock()
	if !slices.Equal(favs, []string{"m2"}) {
		t.Errorf("source favorites %v", favs)
	}
	if favs, _ := f.svc.watch.Favorites(ctx, annID); len(favs) != 0 {
		t.Errorf("per-user favorite in Reeltinee: %v", favs)
	}

	// A source the caller can't see is a 404.
	expect(t, f.do("PUT", item(hidden, "m1", "favorite"), ann, nil), http.StatusNotFound, "not_found")
	expect(t, f.do("PUT", "/api/v1/items/garbage/played", ann, nil), http.StatusNotFound, "not_found")
}

func TestHome(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	cat := movies(4, "a")
	for i := range cat.Items {
		cat.Items[i].Added = time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC)
		cat.Items[i].ProviderIDs = source.ProviderIDs{"tmdb": fmt.Sprint(100 + i)}
	}
	setCatalog("homea", "", cat)
	// The same first film in a second source, which wins the dedup.
	setCatalog("homeb", "", source.Catalog{Items: []source.Item{{ID: "b-m000", Kind: source.KindMovie, Title: "a film 000",
		Year: 2000, ProviderIDs: source.ProviderIDs{"tmdb": "100"}}}})
	setCatalog("homelib", "jf-ann", movies(2, "lib"))
	a := f.playSource(admin, "fakeplay", "homea")
	b := f.playSource(admin, "fakeplay", "homeb")
	lib := f.playSource(admin, "fakeplayuser", "homelib")
	expect(t, f.do("PUT", "/api/v1/admin/sources/"+lib+"/accounts/"+annID, admin, map[string]any{"account_id": "jf-ann"}),
		http.StatusOK, "")
	f.index()
	ctx := context.Background()
	firstCopy := func() string {
		t.Helper()
		for _, it := range decode[Page](t, f.do("GET", "/api/v1/movies?sort=title", ann, nil)).Items {
			if it.Title == "a film 000" {
				return it.Source.ID
			}
		}
		t.Fatal("film not listed")
		return ""
	}
	loser := b
	if firstCopy() == b {
		loser = a
	}
	loserItem := map[string]string{a: "a-m000", b: "b-m000"}[loser]

	// Partway through the other copy: it is the one listed, for ann.
	if err := f.svc.watch.Put(ctx, annID, source.Ref{Source: loser, Item: loserItem},
		source.Position{At: time.Minute, Duration: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if got := firstCopy(); got != loser {
		t.Errorf("dedup ignored progress: listed %s, want %s", got, loser)
	}
	f.svc.watch.SetFavorite(ctx, annID, source.Ref{Source: a, Item: "a-m002"}, true)
	f.svc.watch.SetFavorite(ctx, annID, source.Ref{Source: a, Item: "gone"}, true)
	f.svc.watch.SetFavorite(ctx, annID, source.Ref{Source: "hidden", Item: "x"}, true)
	fakeMu.Lock()
	fakeFavs["homelib/jf-ann"] = []string{"lib-m001"}
	// The library's own resume list: one played after Reeltinee's entry, one
	// with no date (after the dated ones), one it can't describe.
	fakeResume["homelib/jf-ann"] = []source.Resume{
		{ItemID: "lib-m001", Position: source.Position{At: 2 * time.Minute, Duration: time.Hour}, LastPlayed: time.Now().Add(time.Hour)},
		{ItemID: "lib-m000", Position: source.Position{At: 3 * time.Minute, Duration: time.Hour}},
		{ItemID: "gone", Position: source.Position{At: time.Minute}},
	}
	fakeMu.Unlock()

	home := decode[Home](t, f.do("GET", "/api/v1/home", ann, nil))
	if len(home.Rows) != 12 || home.Rows[0].ID != "continue_watching" || home.Rows[1].ID != "up_next" ||
		home.Rows[2].ID != "recordings" || len(home.Rows[2].Items) != 0 || home.Rows[3].ID != "favorites" ||
		home.Rows[4].ID != "recently_added" || home.Rows[5].ID != "top_rated" ||
		home.Rows[6].ID != "on_now" || home.Rows[7].ID != "recent_channels" || home.Rows[8].ID != "start_series" ||
		home.Rows[9].ID != "new_films" || home.Rows[10].ID != "new_series" || home.Rows[11].ID != "ready_for_you" {
		t.Fatalf("rows %+v", home.Rows)
	}
	cw := home.Rows[0].Items
	if len(cw) != 3 || cw[0].Ref != (source.Ref{Source: lib, Item: "lib-m001"}).String() || cw[0].PositionMs != 120000 ||
		cw[1].Ref != (source.Ref{Source: loser, Item: loserItem}).String() || cw[1].PositionMs != 60000 ||
		cw[1].DurationMs != 3600000 || cw[2].Ref != (source.Ref{Source: lib, Item: "lib-m000"}).String() {
		t.Errorf("continue watching %+v", cw)
	}
	var favTitles []string
	for _, it := range home.Rows[3].Items {
		favTitles = append(favTitles, it.Title)
	}
	if !slices.Equal(favTitles, []string{"a film 002", "lib film 001"}) {
		t.Errorf("favorites %v", favTitles)
	}
	recent := home.Rows[4].Items
	if len(recent) == 0 || recent[0].Title != "a film 003" {
		t.Errorf("recently added %v", titles(func() []Item {
			var out []Item
			for _, h := range recent {
				out = append(out, h.Item)
			}
			return out
		}()))
	}
	// A source that can't list its resume points leaves only its own out.
	fakeMu.Lock()
	fakeResumeErr = fmt.Errorf("GET %s/x?token=s3cret: %w", "http://lib", source.ErrUnavailable)
	fakeMu.Unlock()
	t.Cleanup(func() { fakeMu.Lock(); fakeResumeErr = nil; fakeMu.Unlock() })
	home = decode[Home](t, f.do("GET", "/api/v1/home", ann, nil))
	if cw := home.Rows[0].Items; len(cw) != 1 || cw[0].Ref != (source.Ref{Source: loser, Item: loserItem}).String() {
		t.Errorf("continue watching with the source down %+v", cw)
	}
	expect(t, f.do("GET", "/api/v1/home", "", nil), http.StatusUnauthorized, "")
}

func TestHomeLive(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	bobID, _ := f.user("bob", false)
	cat := source.Catalog{Items: []source.Item{
		{ID: "ch1", Kind: source.KindChannel, Title: "One", Number: 1},
		{ID: "ch2", Kind: source.KindChannel, Title: "Two", Number: 2},
		{ID: "ch3", Kind: source.KindChannel, Title: "Three", Number: 3},
		{ID: "ch4", Kind: source.KindChannel, Title: "Four", Number: 4},
		{ID: "film", Kind: source.KindMovie, Title: "A film", Year: 2001},
	}}
	setCatalog("homelive", "", cat)
	src := f.playSource(admin, "fakeplay", "homelive")
	f.index()
	ctx := context.Background()
	ch := func(id string) source.Ref { return source.Ref{Source: src, Item: id} }
	row := func(home Home, id string) []string {
		t.Helper()
		for _, r := range home.Rows {
			if r.ID == id {
				out := []string{}
				for _, it := range r.Items {
					out = append(out, it.Title)
				}
				return out
			}
		}
		t.Fatalf("no %s row in %+v", id, home.Rows)
		return nil
	}

	// Nothing watched or starred: the first channels by number.
	home := decode[Home](t, f.do("GET", "/api/v1/home", ann, nil))
	if got := row(home, "on_now"); !slices.Equal(got, []string{"One", "Two", "Three", "Four"}) {
		t.Errorf("on now with nothing to go on %v", got)
	}
	if got := row(home, "recent_channels"); len(got) != 0 {
		t.Errorf("recently watched with nothing watched %v", got)
	}

	// Bob watches Three most; ann watches Two twice, then Four, and stars
	// One and a film (not a channel).
	for range 3 {
		f.svc.watch.RecordLiveView(ctx, bobID, ch("ch3"))
	}
	f.svc.watch.RecordLiveView(ctx, annID, ch("ch2"))
	f.svc.watch.RecordLiveView(ctx, annID, ch("ch2"))
	time.Sleep(1100 * time.Millisecond) // last_at is in seconds
	f.svc.watch.RecordLiveView(ctx, annID, ch("ch4"))
	f.svc.watch.SetFavorite(ctx, annID, ch("film"), true)
	f.svc.watch.SetFavorite(ctx, annID, ch("ch1"), true)

	home = decode[Home](t, f.do("GET", "/api/v1/home", ann, nil))
	// Favorites, then ann's usual channels, then everyone's.
	if got := row(home, "on_now"); !slices.Equal(got, []string{"One", "Two", "Four", "Three"}) {
		t.Errorf("on now %v", got)
	}
	if got := row(home, "recent_channels"); !slices.Equal(got, []string{"Four", "Two"}) {
		t.Errorf("recently watched %v", got)
	}
}

func TestAdminSessions(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	setCatalog("films", "", movies(2, "f"))
	src := f.playSource(admin, "fakeplay", "films")
	f.index()
	ref := source.Ref{Source: src, Item: "f-m001"}
	tk := f.play(ann, ref, remuxProfile)
	direct := f.play(ann, ref, "chrome")

	expect(t, f.do("GET", "/api/v1/admin/sessions", ann, nil), http.StatusForbidden, "forbidden")
	w := f.do("GET", "/api/v1/admin/sessions", admin, nil)
	expect(t, w, http.StatusOK, "")
	for _, bad := range []string{"http", "/relay/", "sig=", "m3u8", "upstream-s3cret"} {
		if strings.Contains(w.Body.String(), bad) {
			t.Errorf("admin sessions show %q: %s", bad, w.Body.String())
		}
	}
	list := decode[AdminSessions](t, w).Sessions
	if len(list) != 2 {
		t.Fatalf("sessions %+v", list)
	}
	s := list[0]
	if s.ID != tk.ID || s.User != (UserBrief{ID: annID, Username: "ann"}) || s.Item.Ref != ref.String() ||
		s.Item.Title != "f film 001" || s.Method != "remux" || len(s.Reasons) != 1 || s.StartedAt.IsZero() || s.Source.ID != src {
		t.Errorf("session %+v", s)
	}
	if list[1].ID != direct.ID || list[1].Method != "direct" {
		t.Errorf("direct %+v", list[1])
	}

	expect(t, f.do("DELETE", "/api/v1/admin/sessions/"+tk.ID, ann, nil), http.StatusForbidden, "forbidden")
	expect(t, f.do("DELETE", "/api/v1/admin/sessions/"+tk.ID, admin, nil), http.StatusNoContent, "")
	expect(t, f.do("DELETE", "/api/v1/admin/sessions/"+tk.ID, admin, nil), http.StatusNotFound, "not_found")
	if _, ok := f.mgr.Get(tk.ID); ok {
		t.Error("session still running")
	}
	expect(t, f.get(tk.URL, "", nil), http.StatusConflict, "ticket_ended")
	if l := decode[AdminSessions](t, f.do("GET", "/api/v1/admin/sessions", admin, nil)).Sessions; len(l) != 1 {
		t.Errorf("after stop %+v", l)
	}
}

// A position carried from a copy of another length (start_duration_ms)
// is scaled to this copy's when the two differ by more than 1%
// ; the ticket's start_ms says where it starts.
func TestCarriedStart(t *testing.T) {
	const m = time.Minute
	for _, c := range []struct {
		start, from, to, want time.Duration
	}{
		// The Odyssey: 2:56:47 streamed, 2:52:55 owned, near the end.
		{170 * m, 176*m + 47*time.Second, 172*m + 55*time.Second, 166*m + 17*time.Second},
		{60 * m, 120 * m, 126 * m, 63 * m},
		// Within 1%: the same timeline.
		{60 * m, 120 * m, 121 * m, 60 * m},
		{60 * m, 120 * m, 120 * m, 60 * m},
		// A length unknown, or the start: as it is.
		{60 * m, 0, 120 * m, 60 * m},
		{60 * m, 120 * m, 0, 60 * m},
		{0, 120 * m, 100 * m, 0},
		// Never past the copy's end.
		{160 * m, 150 * m, 100 * m, 100 * m},
	} {
		got := carriedStart(c.start, c.from, c.to)
		if d := got - c.want; d < -time.Second || d > time.Second {
			t.Errorf("carriedStart(%s, %s, %s) = %s, want %s", c.start, c.from, c.to, got, c.want)
		}
	}

	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	ref := source.Ref{Source: f.playSource(admin, "fakeplay", "films"), Item: "m1"}
	play := func(profile any, startMs, fromMs int64) Ticket {
		t.Helper()
		body := map[string]any{"item": ref.String(), "start_ms": startMs, "profile": profile}
		if fromMs != 0 {
			body["start_duration_ms"] = fromMs
		}
		w := f.do("POST", "/api/v1/playback", ann, body)
		expect(t, w, http.StatusCreated, "")
		tk := decode[Ticket](t, w)
		expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
		return tk
	}
	// The fixture's copy is 100 seconds long; the position came from one
	// of 125 seconds: 40s there is 32s here, direct or as a session.
	if tk := play("chrome", 40000, 125000); tk.Method != "direct" || tk.StartMs != 32000 {
		t.Errorf("direct: %+v", tk)
	}
	if tk := play(remuxProfile, 40000, 125000); tk.Method != "remux" || tk.StartMs != 32000 || tk.StartOffsetMs != 32000 {
		t.Errorf("remux: %+v", tk)
	}
	if !strings.Contains(f.logs.String(), "playback: start scaled to this copy's length") {
		t.Errorf("logs:\n%s", f.logs.String())
	}
	// From a copy within 1%, or of no length said: as asked.
	if tk := play("chrome", 40000, 100500); tk.StartMs != 40000 {
		t.Errorf("within 1%%: %+v", tk)
	}
	if tk := play("chrome", 40000, 0); tk.StartMs != 40000 {
		t.Errorf("no length: %+v", tk)
	}
	w := f.do("POST", "/api/v1/playback", ann, map[string]any{"item": ref.String(), "start_ms": 0, "start_duration_ms": -1, "profile": "chrome"})
	expect(t, w, http.StatusBadRequest, "")
}

// A position reported in a copy of another length than the item's is
// saved in the item's time when the two differ by more than 1%
// , the inverse of carriedStart; the played share stays the
// copy's.
func TestSavedPosition(t *testing.T) {
	const (
		ms       = time.Millisecond
		owned    = 10355744 * ms // The Odyssey's owned copy
		streamed = 10607008 * ms // ...and its streamed one
	)
	for _, c := range []struct {
		at, copyLen, runtime, want, wantLen time.Duration
	}{
		// 2:02:54.7 on the streamed copy is 2h of the item's.
		{7374695 * ms, streamed, owned, 2 * time.Hour, owned},
		// The item's own copy, or one within 1%: as reported.
		{7374695 * ms, owned, owned, 7374695 * ms, owned},
		{60 * time.Minute, 120 * time.Minute, 121 * time.Minute, 60 * time.Minute, 120 * time.Minute},
		// A length unknown: as reported.
		{60 * time.Minute, 120 * time.Minute, 0, 60 * time.Minute, 120 * time.Minute},
		{60 * time.Minute, 0, 120 * time.Minute, 60 * time.Minute, 0},
		// The start, and never past the item's end.
		{0, streamed, owned, 0, owned},
		{streamed + time.Minute, streamed, owned, owned, owned},
	} {
		p := savedPosition(c.at, c.copyLen, c.runtime)
		if d := p.At - c.want; d < -time.Second || d > time.Second || p.Duration != c.wantLen {
			t.Errorf("savedPosition(%s, %s, %s) = %+v, want %s of %s", c.at, c.copyLen, c.runtime, p, c.want, c.wantLen)
		}
		if p.Played {
			t.Errorf("savedPosition(%s, %s, %s) played", c.at, c.copyLen, c.runtime)
		}
	}
	// Carried back to the streamed copy, where it came from.
	if at := carriedStart(savedPosition(7374695*ms, streamed, owned).At, owned, streamed); at < 7374694*ms || at > 7374696*ms {
		t.Errorf("there and back: %s", at)
	}
}

// Continue watching shows at most continueRowCap items, newest first.
func TestContinueWatchingCap(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	annID, ann := f.user("ann", false)
	setCatalog("capa", "", movies(15, "c"))
	src := f.playSource(admin, "fakeplay", "capa")
	f.index()
	ctx := context.Background()
	for i := range 15 {
		if err := f.svc.watch.Put(ctx, annID, source.Ref{Source: src, Item: fmt.Sprintf("c-m%03d", i)},
			source.Position{At: time.Minute, Duration: time.Hour}); err != nil {
			t.Fatal(err)
		}
	}
	home := decode[Home](t, f.do("GET", "/api/v1/home", ann, nil))
	if home.Rows[0].ID != "continue_watching" || len(home.Rows[0].Items) != continueRowCap {
		t.Fatalf("continue watching has %d items, want %d", len(home.Rows[0].Items), continueRowCap)
	}
}

// A remux whose FFmpeg fails before its first segments is transcoded on
// the server in the same request, rather than answered with an error the
// player then asks again for with convert.
func TestPlaybackRemuxFallsBackToTranscode(t *testing.T) {
	f := newFixtureFFmpeg(t, 0, mp4Probe, "FAKE_MODE=forever", "FAKE_COPY=fail")
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	setCatalog("films", "", movies(1, "f"))
	src := f.playSource(admin, "fakeplay", "films")
	f.index()
	tk := f.play(ann, source.Ref{Source: src, Item: "f-m001"}, remuxProfile)
	if tk.Method != "transcode" {
		t.Fatalf("method %q, want transcode", tk.Method)
	}
	runs := fakeArgs(t, f.ffmpegDir)
	if len(runs) != 2 || playbacktest.ArgAfter(runs[0], "-c:v") != "copy" || playbacktest.ArgAfter(runs[1], "-c:v") == "copy" {
		t.Fatalf("runs %q", runs)
	}
	s, ok := f.mgr.Get(tk.ID)
	if !ok {
		t.Fatal("no session")
	}
	if in := s.Info(); in.Decision.Method != playback.Transcode ||
		!slices.Contains(in.Decision.Reasons, "the remux failed to start on the server") {
		t.Errorf("session %+v", in.Decision)
	}
}
