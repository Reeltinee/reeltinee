//go:build unix

package api

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/playback/playbacktest"
	"github.com/reeltinee/reeltinee/internal/source"
	_ "github.com/reeltinee/reeltinee/internal/source/jellyfin"
)

// A Jellyfin server with Gelato: one library film (Heat), and items
// Gelato adds that live only in Jellyfin's search and play from a remote
// URL on a host Reeltinee can't reach.
const (
	jfKey      = "jfKey0123456789abcdef0123456789ab"
	jfUser     = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	jfMovies   = "11111111111111111111111111111111"
	jfHeat     = "a1000000000000000000000000000001" // in the library: a file
	jfGelato   = "a2000000000000000000000000000002" // remote, relayed by Jellyfin
	jfRedirect = "a3000000000000000000000000000003" // remote, redirected off Jellyfin
	jfGone     = "a4000000000000000000000000000004" // remote, its provider refuses
	jfEpisode  = "d1000000000000000000000000000001"
	// Gelato's stand-in for Heat in Jellyfin's search: the library's
	// film by its TMDB ID.
	jfStandIn = "a5000000000000000000000000000005"
)

type fakeJF struct {
	t   *testing.T
	far string // the remote host's URL

	mu       sync.Mutex
	reqs     []*http.Request
	searches int
	// searchHold, if set, holds each search's answer until it is closed.
	searchHold chan struct{}
	heatState  map[string]any
	body       []byte
}

func (f *fakeJF) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.reqs = append(f.reqs, r.Clone(r.Context()))
	hold := f.searchHold
	state := f.heatState
	f.mu.Unlock()
	if !strings.Contains(r.Header.Get("Authorization"), `Token="`+jfKey+`"`) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	q := r.URL.Query()
	if !strings.HasPrefix(r.URL.Path, "/Videos/") && !strings.HasPrefix(r.URL.Path, "/hls/") && q.Get("userId") != jfUser {
		f.t.Errorf("%s %s not as the user", r.Method, r.URL)
	}
	writeJSON := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	remote := func(id string) any {
		return map[string]any{"MediaSources": []map[string]any{{"Id": "ms-" + id[:4], "Protocol": "Http", "IsRemote": true,
			"Path": f.far + "/play/provider-secret/" + id, "Container": "strm", "MediaStreams": []any{}}}}
	}
	switch p := r.URL.Path; {
	case p == "/UserViews":
		writeJSON(map[string]any{"Items": []map[string]any{{"Id": jfMovies, "Name": "Movies", "CollectionType": "movies"}}})
	case p == "/Items" && q.Get("parentId") == jfMovies:
		writeJSON(map[string]any{"Items": []map[string]any{{"Id": jfHeat, "Name": "Heat", "Type": "Movie", "ProductionYear": 1995,
			"ProviderIds": map[string]string{"Tmdb": "949", "Imdb": "tt0113277"}}},
			"TotalRecordCount": 1})
	case p == "/Items" && q.Has("searchTerm"):
		f.mu.Lock()
		f.searches++
		f.mu.Unlock()
		if hold != nil {
			select {
			case <-r.Context().Done():
				return
			case <-hold:
			}
		}
		writeJSON(map[string]any{"Items": []map[string]any{
			{"Id": jfHeat, "Name": "Heat", "Type": "Movie", "ProductionYear": 1995},
			{"Id": jfStandIn, "Name": "Heat", "Type": "Movie", "ProductionYear": 1995, "ProviderIds": map[string]string{"Tmdb": "949"}},
			{"Id": jfGelato, "Name": "Heat 2", "Type": "Movie", "ProductionYear": 2027, "ProviderIds": map[string]string{"Tmdb": "1000949"}},
			{"Id": jfEpisode, "Name": "Heat Wave", "Type": "Episode"},
		}})
	case p == "/Items/"+jfGelato:
		writeJSON(map[string]any{"Id": jfGelato, "Name": "Heat 2", "Type": "Movie", "Overview": "Gelato's.",
			"RunTimeTicks": int64(130 * 60 * 10_000_000)})
	case state != nil && p == "/Items" && q.Get("sortBy") == "DatePlayed":
		writeJSON(map[string]any{"Items": []any{}})
	case state != nil && p == "/UserItems/"+jfHeat+"/UserData":
		w.WriteHeader(http.StatusNoContent)
	case p == "/Items/"+jfHeat:
		writeJSON(map[string]any{"Id": jfHeat, "Name": "Heat", "Type": "Movie", "ProductionYear": 1995,
			"UserData": state, "RunTimeTicks": int64(100 * 10_000_000)})
	case p == "/Items/"+jfEpisode:
		writeJSON(map[string]any{"Id": jfEpisode, "Name": "Heat Wave", "Type": "Episode", "SeriesName": "Heat Show",
			"ParentIndexNumber": 1, "IndexNumber": 2, "RunTimeTicks": int64(100 * 10_000_000)})
	case p == "/Items/"+jfEpisode+"/PlaybackInfo":
		writeJSON(map[string]any{"MediaSources": []map[string]any{{"Id": "ms-ep", "Protocol": "File", "Container": "mkv"}}})
	case p == "/Items/"+jfHeat+"/PlaybackInfo":
		writeJSON(map[string]any{"MediaSources": []map[string]any{{"Id": "ms-heat", "Protocol": "File", "Container": "mp4"}}})
	case p == "/Items/"+jfGelato+"/PlaybackInfo", p == "/Items/"+jfRedirect+"/PlaybackInfo", p == "/Items/"+jfGone+"/PlaybackInfo":
		writeJSON(remote(strings.Split(p, "/")[2]))
	case p == "/Videos/"+jfGelato+"/stream":
		// Jellyfin fetches the remote Path itself and relays it.
		w.Header().Set("Accept-Ranges", "none")
		w.Header().Set("Content-Type", "video/x-matroska")
		w.Write(f.body)
	case p == "/Videos/"+jfRedirect+"/stream":
		http.Redirect(w, r, f.far+"/play/provider-secret/x", http.StatusFound)
	case p == "/hls/remote.m3u8":
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Write([]byte("#EXTM3U\n#EXTINF:4,\n" + f.far + "/seg1.ts\n#EXT-X-ENDLIST\n"))
	case p == "/Videos/"+jfGone+"/stream":
		http.Error(w, "upstream 404", http.StatusNotFound)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeJF) requests(path string) []*http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*http.Request
	for _, r := range f.reqs {
		if r.URL.Path == path {
			out = append(out, r)
		}
	}
	return out
}

// jfFixture is a playback fixture with the fake Jellyfin as a source, ann
// mapped to its user and bob to none, indexed.
type jfFixture struct {
	*fixture
	jf          *fakeJF
	jfURL       string
	far         *upstream
	src         string
	ann, bob    string
	root        string
	annID       string
	heat, heat2 source.Ref
}

func newJFFixture(t *testing.T, f *fixture) *jfFixture {
	t.Helper()
	far := newUpstream(t)
	jf := &fakeJF{t: t, far: far.URL, body: make([]byte, 5000)}
	srv := httptest.NewServer(jf)
	t.Cleanup(srv.Close)
	x := &jfFixture{fixture: f, jf: jf, jfURL: srv.URL, far: far}
	_, x.root = f.user("root", true)
	x.annID, x.ann = f.user("ann", false)
	_, x.bob = f.user("bob", false)
	// Allow-listed by host alone, every port: the remote host (also on
	// loopback) is reachable as far as the guard goes, so only the
	// remote-stream rules keep Reeltinee off it.
	w := f.do("POST", "/api/v1/admin/sources", x.root, map[string]any{"kind": "jellyfin", "name": "Jellyfin",
		"config": map[string]any{"url": srv.URL, "api_key": jfKey}, "allow_hosts": []string{"127.0.0.1"}})
	expect(t, w, http.StatusCreated, "")
	x.src = decode[Source](t, w).ID
	expect(t, f.do("PUT", "/api/v1/admin/sources/"+x.src+"/accounts/"+x.annID, x.root, map[string]any{"account_id": jfUser}),
		http.StatusOK, "")
	f.index()
	x.heat, x.heat2 = source.Ref{Source: x.src, Item: jfHeat}, source.Ref{Source: x.src, Item: jfGelato}
	return x
}

func (x *jfFixture) search(tok, q string) []Item {
	x.t.Helper()
	w := x.do("GET", "/api/v1/search?"+q, tok, nil)
	expect(x.t, w, http.StatusOK, "")
	return decode[Items](x.t, w).Items
}

// A Gelato item plays through Jellyfin's own stream endpoint, with the
// key in headers, as a remux (never direct), and nothing reaches the
// remote host; a remote item Jellyfin redirects elsewhere, or can't open,
// fails clearly.
func TestJellyfinRemotePlay(t *testing.T) {
	x := newJFFixture(t, newFixture(t, 0))

	// Safari would play an MP4 direct; a remote stream is remuxed.
	w := x.do("POST", "/api/v1/playback", x.ann, map[string]any{"item": x.heat2.String(), "profile": "safari"})
	expect(t, w, http.StatusCreated, "")
	tk := decode[Ticket](t, w)
	if tk.Method != "remux" || !slices.Contains(tk.Reasons, "the source relays this item from a remote host") ||
		len(tk.Tracks.Audio) != 1 || tk.DurationMs != 100000 {
		t.Fatalf("ticket %+v", tk)
	}
	if strings.Contains(w.Body.String(), jfKey) || strings.Contains(w.Body.String(), "provider-secret") {
		t.Errorf("ticket leaks: %s", w.Body.String())
	}
	// Reeltinee checked the stream at Jellyfin, with the key in a header.
	reqs := x.jf.requests("/Videos/" + jfGelato + "/stream")
	if len(reqs) != 1 || !strings.Contains(reqs[0].Header.Get("Authorization"), jfKey) ||
		strings.Contains(reqs[0].URL.RawQuery, jfKey) || reqs[0].URL.Query().Get("static") != "true" ||
		reqs[0].URL.Query().Get("mediaSourceId") != "ms-a200" {
		t.Fatalf("stream requests %v", reqs)
	}
	// FFmpeg reads the relay, which reads Jellyfin with the same headers.
	in := playbacktest.ArgAfter(fakeArgs(t, x.ffmpegDir)[0], "-i")
	if !strings.HasPrefix(in, x.relay.base+"/relay/") {
		t.Fatalf("ffmpeg input %q", in)
	}
	resp, err := http.Get(in)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(b) != len(x.jf.body) {
		t.Errorf("relay read: %d, %d bytes", resp.StatusCode, len(b))
	}
	if reqs := x.jf.requests("/Videos/" + jfGelato + "/stream"); len(reqs) != 2 || !strings.Contains(reqs[1].Header.Get("Authorization"), jfKey) {
		t.Errorf("relay requests %v", reqs)
	}
	expect(t, x.do("DELETE", "/api/v1/playback/"+tk.ID, x.ann, nil), http.StatusNoContent, "")

	// Redirected off Jellyfin: refused before anything follows it.
	w = x.do("POST", "/api/v1/playback", x.ann, map[string]any{"item": source.Ref{Source: x.src, Item: jfRedirect}.String(), "profile": "safari"})
	expect(t, w, http.StatusBadGateway, "remote_source")
	// The provider refused Jellyfin.
	w = x.do("POST", "/api/v1/playback", x.ann, map[string]any{"item": source.Ref{Source: x.src, Item: jfGone}.String(), "profile": "safari"})
	expect(t, w, http.StatusBadGateway, "remote_source")

	// The relay keeps a remote stream on Jellyfin too: a redirect off it,
	// or a playlist URI on the remote host, is never followed.
	client := x.svc.reg.get(x.src).net.streams()
	hdr := http.Header{"Authorization": {`MediaBrowser Token="` + jfKey + `"`}}
	rs, _, revoke, err := x.relay.add(x.src, client, source.Stream{URL: x.jfURL + "/Videos/" + jfRedirect + "/stream", Header: hdr, Remote: true})
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := http.Get(rs.URL); err != nil || resp.StatusCode != http.StatusBadGateway {
		t.Errorf("relayed redirect: %v %v", resp, err)
	} else {
		resp.Body.Close()
	}
	revoke()
	rs, _, revoke, err = x.relay.add(x.src, client, source.Stream{URL: x.jfURL + "/hls/remote.m3u8", Header: hdr, Remote: true})
	if err != nil {
		t.Fatal(err)
	}
	defer revoke()
	resp, err = http.Get(rs.URL)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	var seg string
	for _, l := range strings.Split(string(b), "\n") {
		if l != "" && !strings.HasPrefix(l, "#") {
			seg = l
		}
	}
	if !strings.HasPrefix(seg, x.relay.base+"/relay/") {
		t.Fatalf("playlist:\n%s", b)
	}
	if resp, err := http.Get(seg); err != nil || resp.StatusCode != http.StatusNotFound {
		t.Errorf("remote segment: %v %v", resp, err)
	} else {
		resp.Body.Close()
	}

	if n := len(x.far.requests()); n != 0 {
		t.Errorf("the remote host got %d requests", n)
	}
	for _, s := range []string{x.logs.String()} {
		if strings.Contains(s, jfKey) || strings.Contains(s, "provider-secret") {
			t.Errorf("logs leak:\n%s", s)
		}
	}
	if !strings.Contains(x.logs.String(), "remote stream redirected off its source") {
		t.Errorf("no log of the redirect:\n%s", x.logs.String())
	}
}

// Search merges Jellyfin's own search (where Gelato's titles are) with the
// index: index results first and once, then Jellyfin's others, less a
// stand-in for a film the index holds (same provider ID). Only a
// source the caller may see is asked, as their account; a slow source
// is cut off; a result found only there opens and plays.
func TestJellyfinSearch(t *testing.T) {
	x := newJFFixture(t, newFixture(t, 0))

	items := x.search(x.ann, "q=heat")
	if got := titles(items); !slices.Equal(got, []string{"Heat", "Heat 2"}) {
		t.Fatalf("search %v", got)
	}
	if items[0].Ref != x.heat.String() || items[1].Ref != x.heat2.String() || items[1].Source.Kind != "jellyfin" {
		t.Errorf("refs %+v", items)
	}
	// Kinds and limit apply to the sources' results too.
	if got := titles(x.search(x.ann, "q=heat&kinds=series")); len(got) != 0 {
		t.Errorf("series search %v", got)
	}
	if got := titles(x.search(x.ann, "q=heat&limit=1")); !slices.Equal(got, []string{"Heat"}) {
		t.Errorf("limit 1 %v", got)
	}
	// Channels only: no source is asked.
	before := x.jf.searches
	x.search(x.ann, "q=heat&kinds=channel")
	// bob has no account on the source: he sees neither, and Jellyfin is
	// never asked for him.
	if got := x.search(x.bob, "q=heat"); len(got) != 0 {
		t.Errorf("bob's search %v", got)
	}
	x.jf.mu.Lock()
	if x.jf.searches != before {
		t.Errorf("%d searches made for channels or for bob", x.jf.searches-before)
	}
	x.jf.mu.Unlock()

	// The live-only result opens (from Jellyfin) and plays.
	w := x.do("GET", "/api/v1/items/"+x.heat2.String(), x.ann, nil)
	expect(t, w, http.StatusOK, "")
	if d := decode[Detail](t, w); d.Title != "Heat 2" || d.Overview != "Gelato's." || d.RuntimeSeconds != 130*60 || d.Partial {
		t.Errorf("detail %s", w.Body.String())
	}
	expect(t, x.do("GET", "/api/v1/items/"+x.heat2.String(), x.bob, nil), http.StatusNotFound, "not_found")
	tk := decode[Ticket](t, x.do("POST", "/api/v1/playback", x.ann, map[string]any{"item": x.heat2.String(), "profile": "chrome"}))
	if tk.Method != "remux" {
		t.Errorf("ticket %+v", tk)
	}
	expect(t, x.do("POST", "/api/v1/playback", x.bob, map[string]any{"item": x.heat2.String()}), http.StatusNotFound, "not_found")

	// A slow source: the index's results come back after the timeout.
	old := sourceSearchTimeout
	sourceSearchTimeout = 100 * time.Millisecond
	t.Cleanup(func() { sourceSearchTimeout = old })
	hold := make(chan struct{})
	answer := sync.OnceFunc(func() { close(hold) })
	defer answer()
	x.jf.mu.Lock()
	x.jf.searchHold = hold
	x.jf.mu.Unlock()
	// The searches above are kept for a while: forget them, so this one asks.
	x.svc.late = lateSearches{}
	slow := func() Items {
		w := x.do("GET", "/api/v1/search?q=heat&limit=19", x.ann, nil)
		expect(t, w, http.StatusOK, "")
		return decode[Items](t, w)
	}
	start := time.Now()
	res := slow()
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("search took %s", took)
	}
	if got := titles(res.Items); !slices.Equal(got, []string{"Heat"}) || !res.Incomplete {
		t.Errorf("slow search %v, incomplete %v", got, res.Incomplete)
	}
	// The source's search went on: asked again once it has answered, the
	// same search has its results without asking the source, and is complete.
	answer()
	waitLateSearches(t, x.svc)
	asked := func() int { x.jf.mu.Lock(); defer x.jf.mu.Unlock(); return x.jf.searches }
	before = asked()
	res = slow()
	if n := asked() - before; n != 0 {
		t.Errorf("the kept search asked the source %d more times", n)
	}
	if got := titles(res.Items); !slices.Contains(got, "Heat 2") || res.Incomplete {
		t.Errorf("search again %v, incomplete %v", got, res.Incomplete)
	}
}

// waitLateSearches waits until the sources' searches s started have ended,
// those that outlast their request included.
func waitLateSearches(t *testing.T, s *Service) {
	t.Helper()
	s.late.mu.Lock()
	searches := slices.Collect(maps.Values(s.late.m))
	s.late.mu.Unlock()
	if len(searches) == 0 {
		t.Fatal("no search under way or kept")
	}
	limit := time.After(30 * time.Second)
	for _, e := range searches {
		select {
		case <-e.done:
		case <-limit:
			t.Fatal("a source's search never ended")
		}
	}
}

// A play that ends within seconds having delivered nothing is logged as
// a WARN, with the source, item, method and FFmpeg's last words, with
// credentials removed; one that delivered media is not.
func TestQuietEndLogged(t *testing.T) {
	f := newFixtureFFmpeg(t, 0, mp4Probe, "FAKE_MODE=latefail", "FAKE_SEGMENTS=2", "FAKE_SECRET=fake-s3cret")
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	src := f.playSource(admin, "fakeplay", "films")
	warns := func(ref source.Ref) []string {
		var out []string
		for _, l := range strings.Split(f.logs.String(), "\n") {
			if strings.Contains(l, "level=WARN") && strings.Contains(l, "ended quickly") && strings.Contains(l, ref.String()) {
				out = append(out, l)
			}
		}
		return out
	}
	// Every ticket's end says how long it lived and what it delivered.
	ended := func(id string) string {
		for _, l := range strings.Split(f.logs.String(), "\n") {
			if strings.Contains(l, "playback: ticket ended") && strings.Contains(l, "ticket="+id) {
				return l
			}
		}
		return ""
	}
	has := func(l, kv string) bool { return strings.Contains(l, kv+" ") || strings.HasSuffix(l, kv) }

	// Direct, stopped before the player read anything.
	m1 := source.Ref{Source: src, Item: "m1"}
	tk := f.play(ann, m1, "chrome")
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
	if w := warns(m1); len(w) != 1 || !strings.Contains(w[0], "source="+src) || !strings.Contains(w[0], "method=direct") ||
		!strings.Contains(w[0], "bytes=0") {
		t.Errorf("direct: %q", w)
	}
	if l := ended(tk.ID); !has(l, "bytes=0") || !has(l, "why=stopped") || !strings.Contains(l, " after=") {
		t.Errorf("direct ended: %q", l)
	}

	// A remux whose FFmpeg failed: its stderr is in the WARN, redacted.
	m2 := source.Ref{Source: src, Item: "m2"}
	tk = f.play(ann, m2, remuxProfile)
	// FFmpeg fails after its first segments.
	deadline := time.Now().Add(5 * time.Second)
	for f.svc.plays.get(tk.ID).session.Info().Running && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
	w := warns(m2)
	if len(w) != 1 || !strings.Contains(w[0], "method=remux") || !strings.Contains(w[0], "segments=0") ||
		!strings.Contains(w[0], "Connection reset") || !strings.Contains(w[0], "/relay/***: ") {
		t.Errorf("remux: %q", w)
	}
	if l := ended(tk.ID); !has(l, "segments=0") {
		t.Errorf("remux ended: %q", l)
	}

	// A remux whose segments were fetched: no WARN.
	m3 := source.Ref{Source: src, Item: "m3"}
	tk = f.play(ann, m3, remuxProfile)
	dir := "/api/v1/playback/" + tk.ID + "/"
	video := ""
	for _, l := range strings.Split(f.get(tk.URL, "", nil).Body.String(), "\n") {
		if strings.HasPrefix(l, "video.m3u8?") {
			video = l
		}
	}
	var seg string
	for _, l := range strings.Split(f.get(dir+video, "", nil).Body.String(), "\n") {
		if strings.Contains(l, ".m4s?") {
			seg = l
		}
	}
	if seg == "" {
		t.Fatal("no segment")
	}
	expect(t, f.get(dir+seg, "", nil), http.StatusOK, "")
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
	if w := warns(m3); len(w) != 0 {
		t.Errorf("delivered, yet: %q", w)
	}
	if l := ended(tk.ID); !has(l, "segments=1") || !strings.Contains(l, " after=") {
		t.Errorf("ended: %q", l)
	}
}

// TestProfileFavoritesStayLocal: on a per-user source, only the login's
// default profile's favorites live in the login's account there; another
// profile's stay in Reeltinee, so they aren't shared with the default.
func TestProfileFavoritesStayLocal(t *testing.T) {
	x := newJFFixture(t, newFixture(t, 0))
	ctx := context.Background()
	var hh string
	if err := x.svc.st.R.QueryRow(`SELECT household_id FROM household_logins WHERE user_id = ?`, x.annID).Scan(&hh); err != nil {
		t.Fatal(err)
	}
	alex := id.New()
	if _, err := x.svc.st.W.Exec(`INSERT INTO profiles (id, household_id, name, created_at) VALUES (?, ?, 'Alex', ?)`,
		alex, hh, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	x.svc.profiles = true
	for _, tc := range []struct {
		profile  string
		upstream bool
	}{{x.annID, true}, {alex, false}} {
		a, err := x.svc.accessForProfile(ctx, x.annID, tc.profile, false)
		if err != nil {
			t.Fatal(err)
		}
		v, ok := a.sources[x.src]
		if !ok {
			t.Fatal("no Jellyfin source")
		}
		if _, up := tracksFavorites(v); up != tc.upstream {
			t.Errorf("profile %s: favorites at the source %v, want %v", tc.profile, up, tc.upstream)
		}
	}
}
