//go:build unix

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// fakeLibVersions is fakeVersions as a media library (source.Library):
// its films and episodes are owned, so the ticket lists streamed copies
// of them. Every version of an item whose ID starts "dead" fails to open.
// Details are the catalog's, 100 seconds long (as the fake probe says
// every stream is).
type fakeLibVersions struct{ *fakeVersions }

// shortRuntime is the short-martian's runtime, against its streamed
// copies' 100 seconds.
const shortRuntime = 100 * time.Second * 10000 / 10240

func init() {
	source.Register("fakelibversions", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakelibversions", source.Shared, source.Play)
		if err != nil {
			return nil, err
		}
		return &fakeLibVersions{&fakeVersions{fake: s.(*fake)}}, nil
	})
}

func (f *fakeLibVersions) Library() bool { return true }

func (f *fakeLibVersions) OpenVersion(ctx context.Context, v source.Viewer, itemID, versionID string) (source.Stream, error) {
	if strings.HasPrefix(itemID, "dead") {
		f.mu.Lock()
		f.opened = append(f.opened, itemID+"/"+versionID)
		f.mu.Unlock()
		return source.Stream{}, fmt.Errorf("gone: %w", source.ErrUnavailable)
	}
	return f.fakeVersions.OpenVersion(ctx, v, itemID, versionID)
}

// Versions: "recut" is one owned version 10 seconds shorter than its
// streamed copies (another cut), the rest as fakeVersions.
func (f *fakeLibVersions) Versions(ctx context.Context, v source.Viewer, itemID string) ([]source.Version, error) {
	if itemID == "recut" {
		return []source.Version{{ID: "only", Container: "mp4", Duration: 90 * time.Second}}, nil
	}
	return f.fakeVersions.Versions(ctx, v, itemID)
}

// Trickplay: "single" and "recut" have sheets for their version "only";
// "martian" has them only for "v1" (a version of another length than its
// streamed copies), under the spelling "V1".
func (f *fakeLibVersions) Trickplay(_ context.Context, _ source.Viewer, itemID string) (map[string]source.Trickplay, error) {
	tp := source.Trickplay{Width: 320, Height: 180, TileWidth: 4, TileHeight: 3, Count: 10, Interval: 10 * time.Second}
	switch itemID {
	case "single", "recut":
		return map[string]source.Trickplay{"only": tp}, nil
	case "martian":
		return map[string]source.Trickplay{"V1": tp}, nil
	}
	return nil, nil
}

func (f *fakeLibVersions) OffersOnScreen() bool { return true }

// OnScreen: "single" and "recut" have a result for their version "only".
func (f *fakeLibVersions) OnScreen(_ context.Context, _ source.Viewer, itemID, versionID string) (source.OnScreen, error) {
	if (itemID == "single" || itemID == "recut") && versionID == "only" {
		return source.OnScreen{People: []source.Person{{Name: "Jessica Chastain", Kind: "actor"}},
			Scenes: []source.Scene{{Start: time.Second, End: 2 * time.Second, People: []int{0}}}}, nil
	}
	return source.OnScreen{}, source.ErrNotFound
}

func (f *fakeLibVersions) TrickplaySheet(itemID, versionID string, width, index int) (string, http.Header, error) {
	return f.url + "/sheets/" + itemID + "/" + versionID + "/" + fmt.Sprint(index) + ".jpg", nil, nil
}

func (f *fakeLibVersions) Detail(ctx context.Context, v source.Viewer, itemID string) (source.Detail, error) {
	d, err := f.fake.Detail(ctx, v, itemID)
	d.Runtime = 100 * time.Second
	d.People = []source.Person{{Name: "Ridley Scott", Kind: "director"}, {Name: "Matt Damon", Role: "Mark Watney", Kind: "actor"}}
	if itemID == "short-martian" {
		// Shorter than its streamed copies by about 2.4%.
		d.Runtime = shortRuntime
	}
	return d, err
}

// The streams the AIOStreams fixture has of the library's titles, by
// exact ID: The Martian (four with URLs and a torrent), Breaking Bad's
// S1E2, the Paper Comet record the library's copy is not, and one title
// whose streams never come.
func streamedAddon(w http.ResponseWriter, r *http.Request, p, up string) bool {
	js := func(streams ...map[string]any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"streams": streams})
	}
	switch p {
	case "/stream/movie/tt3659388.json":
		js(map[string]any{"name": "[TB] 4K", "infoHash": "aabb"},
			map[string]any{"name": "[RD+] AIOStreams", "title": "The.Martian.2015.2160p.HDR.x265", "url": up + "/media/streamed-4k.mkv"},
			map[string]any{"name": "[RD+] AIOStreams", "title": "The.Martian.2015.1080p.H.264", "url": up + "/media/streamed-1080.mkv"},
			map[string]any{"name": "[RD] 720p", "title": "The Martian x264", "url": up + "/media/streamed-720.mkv"},
			map[string]any{"name": "[RD] 480p", "title": "The Martian x264", "url": up + "/media/streamed-480.mkv"})
	case "/stream/series/tt0903747:1:2.json":
		js(map[string]any{"name": "[RD+] AIOStreams", "title": "Breaking.Bad.S01E02.1080p.x264", "url": up + "/media/bb-s1e2.mkv"})
	case "/stream/movie/tmdb:9000011.json":
		js(map[string]any{"name": "[RD+] AIOStreams", "title": "The.Paper.Comet.2026.1080p.x264", "url": up + "/media/comet.mkv"})
	case "/stream/movie/tt0000777.json":
		// Low data mode's choice (prefer_test.go): over the cap, then
		// without a size, then a 720p copy of about 3.2 Mbps over the
		// fixture's 100 seconds.
		js(map[string]any{"name": "[RD+] 2160p", "title": "Film.2160p.x265\n💾 20 GB", "url": up + "/media/ld-2160.mkv"},
			map[string]any{"name": "[RD+] 1080p", "title": "Film.1080p.x264", "url": up + "/media/ld-1080.mkv",
				"behaviorHints": map[string]any{"videoSize": 1_000_000_000}},
			map[string]any{"name": "[RD] 720p", "title": "Film.720p.x264", "url": up + "/media/ld-720-nosize.mkv"},
			map[string]any{"name": "[RD] 720p", "description": "Film.720p.x264\n💾 40 MB", "url": up + "/media/ld-720.mkv"})
	case "/stream/movie/tt0000778.json":
		js(map[string]any{"name": "[RD] 720p", "title": "Film.720p.x264", "url": up + "/media/ld-nosize.mkv"})
	case "/stream/movie/tt0000779.json":
		// Two streams at the first search, then only the second: the
		// first is no longer listed when it is opened.
		vanish := map[string]any{"name": "[RD+] 2160p", "title": "Gone.2160p.x265", "url": up + "/media/gone-2160.mkv"}
		kept := map[string]any{"name": "[RD+] 1080p", "title": "Gone.1080p.x264", "url": up + "/media/gone-1080.mkv"}
		if vanishCalls.Add(1) == 1 {
			js(vanish, kept)
		} else {
			js(kept)
		}
	case "/stream/movie/tt0000666.json":
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	default:
		return false
	}
	return true
}

// vanishCalls counts the fixture's searches of tt0000779.
var vanishCalls atomic.Int32

type streamedFixture struct {
	*aioFixture
	lib string
}

func newStreamedFixture(t *testing.T) *streamedFixture {
	t.Helper()
	x := newAIOFixture(t)
	setCatalog("streamlib", "", source.Catalog{Items: []source.Item{
		{ID: "martian", Kind: source.KindMovie, Title: "The Martian", Year: 2015, ProviderIDs: source.ProviderIDs{"imdb": "tt3659388", "tmdb": "286217"}},
		{ID: "single", Kind: source.KindMovie, Title: "The Martian", Year: 2015, ProviderIDs: source.ProviderIDs{"imdb": "tt3659388"}},
		{ID: "short-martian", Kind: source.KindMovie, Title: "The Martian", Year: 2015, ProviderIDs: source.ProviderIDs{"imdb": "tt3659388"}},
		{ID: "recut", Kind: source.KindMovie, Title: "The Martian", Year: 2015, ProviderIDs: source.ProviderIDs{"imdb": "tt3659388"}},
		{ID: "dead-martian", Kind: source.KindMovie, Title: "The Martian", Year: 2015, ProviderIDs: source.ProviderIDs{"imdb": "tt3659388"}},
		// The library's The Paper Comet (2026): no provider IDs, then
		// another TMDB record than AIOStreams's. Neither is matched by
		// title and year.
		{ID: "comet", Kind: source.KindMovie, Title: "The Paper Comet", Year: 2026},
		{ID: "comet-tmdb", Kind: source.KindMovie, Title: "The Paper Comet", Year: 2026, ProviderIDs: source.ProviderIDs{"tmdb": "9000012"}},
		{ID: "slow", Kind: source.KindMovie, Title: "Slow", Year: 2001, ProviderIDs: source.ProviderIDs{"imdb": "tt0000666"}},
		{ID: "lowdata", Kind: source.KindMovie, Title: "Film", Year: 2020, ProviderIDs: source.ProviderIDs{"imdb": "tt0000777"}},
		{ID: "vanish", Kind: source.KindMovie, Title: "Gone", Year: 2022, ProviderIDs: source.ProviderIDs{"imdb": "tt0000779"}},
		{ID: "lowdata-nosize", Kind: source.KindMovie, Title: "Film", Year: 2021, ProviderIDs: source.ProviderIDs{"imdb": "tt0000778"}},
		{ID: "bb", Kind: source.KindSeries, Title: "Breaking Bad", Year: 2008, ProviderIDs: source.ProviderIDs{"imdb": "tt0903747"}},
		{ID: "bb-s1", Kind: source.KindSeason, Title: "Season 1", Number: 1, ParentID: "bb"},
		{ID: "bb-e2", Kind: source.KindEpisode, Title: "Cat's in the Bag...", Number: 2, ParentID: "bb-s1"},
	}})
	sx := &streamedFixture{aioFixture: x, lib: x.playSource(x.root, "fakelibversions", "streamlib")}
	x.index()
	return sx
}

func (x *streamedFixture) ticket(item string, extra map[string]any) (Ticket, time.Duration) {
	x.t.Helper()
	body := map[string]any{"item": source.Ref{Source: x.lib, Item: item}.String(), "start_ms": 0, "profile": "chrome"}
	for k, v := range extra {
		body[k] = v
	}
	began := time.Now()
	w := x.do("POST", "/api/v1/playback", x.ann, body)
	took := time.Since(began)
	expect(x.t, w, http.StatusCreated, "")
	tk := decode[Ticket](x.t, w)
	expect(x.t, x.do("DELETE", "/api/v1/playback/"+tk.ID, x.ann, nil), http.StatusNoContent, "")
	return tk, took
}

func streamedOnes(tk Ticket) []MediaVersion {
	var out []MediaVersion
	for _, v := range tk.Versions {
		if v.Streamed {
			out = append(out, v)
		}
	}
	return out
}

// An owned film's ticket lists AIOStreams's streams of it, matched by its
// exact IMDb ID, after every owned version, at most maxStreamed, labeled
// streamed; Reeltinee chooses an owned version, even one to convert, while
// any may play.
func TestStreamedVersions(t *testing.T) {
	x := newStreamedFixture(t)
	tk, _ := x.ticket("martian", nil)
	if selectedVersion(tk) != "v8" || tk.Streamed {
		t.Fatalf("ticket %+v", tk)
	}
	st := streamedOnes(tk)
	if len(tk.Versions) != 12+maxStreamed || len(st) != maxStreamed {
		t.Fatalf("versions %+v", tk.Versions)
	}
	for i, v := range tk.Versions {
		if v.Streamed != (i >= 12) {
			t.Fatalf("version %d %+v: streamed versions go after the owned ones", i, v)
		}
	}
	if !strings.HasPrefix(st[0].ID, "streamed:"+x.aio+":imdb-tt3659388:") || strings.Contains(st[0].ID, ".") || st[0].Label != "Streamed · 2160p HEVC HDR10" ||
		st[1].Label != "Streamed · 1080p H.264" || st[2].Label != "Streamed · 720p H.264" {
		t.Errorf("streamed %+v", st)
	}

	// Every owned version refused: the best owned one converted, never
	// a streamed one.
	owned := []string{}
	for _, v := range tk.Versions[:12] {
		owned = append(owned, v.ID)
	}
	tk, _ = x.ticket("martian", map[string]any{"exclude_versions": owned})
	if tk.Streamed || isStreamedID(selectedVersion(tk)) || tk.Method != "transcode" {
		t.Fatalf("every owned version refused: %+v", tk)
	}
	// So is a streamed version among those refused.
	tk, _ = x.ticket("martian", map[string]any{"exclude_versions": append(owned[:4:4], st[0].ID)})
	if tk.Streamed || isStreamedID(selectedVersion(tk)) {
		t.Fatalf("with a streamed one refused: %+v", tk)
	}

	// The viewer's pick: AIOStreams's stream, probed and decided as any
	// (remote, so never direct), the owned versions still listed.
	before := len(x.logs.String())
	tk, _ = x.ticket("martian", map[string]any{"version": st[1].ID})
	if !tk.Streamed || selectedVersion(tk) != st[1].ID || tk.Method == "direct" || len(tk.Versions) != 12+maxStreamed {
		t.Fatalf("streamed pick: %+v", tk)
	}
	logs := x.logs.String()[before:]
	if !strings.Contains(logs, "playback: streamed copy") || !strings.Contains(logs, "why=picked") ||
		!strings.Contains(logs, "title=imdb-tt3659388") || !strings.Contains(logs, "streamed=true") {
		t.Errorf("logs:\n%s", logs)
	}
	assertNoAIOURL(t, x.logs.String())
	seen := false
	for _, r := range x.up.requests() {
		seen = seen || r.URL.Path == "/media/streamed-1080.mkv"
	}
	if !seen {
		t.Error("the streamed copy was never read")
	}
	// The same stream has the same ID at the next ticket.
	if again := streamedOnes(tk); len(again) != maxStreamed || again[1].ID != st[1].ID {
		t.Errorf("the next ticket's streamed versions %+v, the first's %+v", again, st)
	}
	// An ID of the earlier form a client kept ("<place>.<hash>", the
	// 1080p copy's place) plays that stream, which the ticket names by
	// its ID of today, listed once.
	tk, _ = x.ticket("martian", map[string]any{"version": "streamed:" + x.aio + ":imdb-tt3659388:3.00000000", "version_auto": true})
	if !tk.Streamed || selectedVersion(tk) != st[1].ID || len(tk.Versions) != 12+maxStreamed {
		t.Fatalf("an ID of the earlier form: %+v", tk)
	}
	// The player's fallback is logged as such.
	before = len(x.logs.String())
	tk, _ = x.ticket("martian", map[string]any{"version": st[0].ID, "streamed_fallback": true})
	if !tk.Streamed || !strings.Contains(x.logs.String()[before:], "why=\"the player's retries of the owned copy were spent\"") {
		t.Errorf("fallback %+v:\n%s", tk, x.logs.String()[before:])
	}

	// A streamed version is the item's only: another title's key, another
	// source, one of the library's own or a malformed one is refused.
	for _, bad := range []string{
		"streamed:" + x.aio + ":imdb-tt0113277:2.00000000",
		"streamed:" + x.aio + ":tmdb-286217:2.00000000",
		"streamed:" + x.lib + ":imdb-tt3659388:2.00000000",
		"streamed:nosuch:imdb-tt3659388:2.00000000",
		"streamed:" + x.aio + ":imdb-tt3659388",
	} {
		w := x.do("POST", "/api/v1/playback", x.ann, map[string]any{"item": source.Ref{Source: x.lib, Item: "martian"}.String(),
			"profile": "chrome", "version": bad})
		expect(t, w, http.StatusBadRequest, "bad_request")
	}

	// An item with one owned version lists it, then the streamed ones.
	tk, _ = x.ticket("single", nil)
	if len(tk.Versions) != 1+maxStreamed || tk.Versions[0].ID != "only" || !tk.Versions[0].Selected || tk.Versions[0].Streamed {
		t.Fatalf("single %+v", tk.Versions)
	}
	tk, _ = x.ticket("single", map[string]any{"version": "only"})
	if selectedVersion(tk) != "only" || tk.Streamed {
		t.Fatalf("single, owned picked: %+v", tk.Versions)
	}

	// An episode: by its series' IMDb ID and its numbers.
	tk, _ = x.ticket("bb-e2", nil)
	if st := streamedOnes(tk); len(st) != 1 || !strings.Contains(st[0].ID, ":imdb-tt0903747-s1e2:") || st[0].Label != "Streamed · 1080p H.264" {
		t.Fatalf("episode %+v", tk.Versions)
	}
}

// Only the exact ID matches: the library's The Paper Comet with no provider
// IDs, or under another TMDB record than AIOStreams's, gets no streamed
// copy, though AIOStreams lists one of that title and year.
func TestStreamedExactIDOnly(t *testing.T) {
	x := newStreamedFixture(t)
	for _, item := range []string{"comet", "comet-tmdb"} {
		tk, _ := x.ticket(item, nil)
		if len(streamedOnes(tk)) != 0 {
			t.Fatalf("%s: %+v", item, tk.Versions)
		}
	}
	reqs := x.streamRequests()
	if slices.Contains(reqs, "/stream/movie/tmdb:9000011.json") || !slices.Contains(reqs, "/stream/movie/tmdb:9000012.json") || len(reqs) != 1 {
		t.Fatalf("stream requests %v", reqs)
	}
	// A film from a source that is no library (AIOStreams's own) lists
	// none.
	tk := x.play(x.ann, x.aioHeat2, "chrome")
	if len(tk.Versions) != 0 || tk.Streamed {
		t.Fatalf("aiostreams item %+v", tk)
	}
}

// AIOStreams slower than streamedWait leaves the streamed versions out,
// without holding the owned play up past it.
func TestStreamedTimeout(t *testing.T) {
	old, oldGrace := streamedWait, streamedGrace
	streamedWait, streamedGrace = 300*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { streamedWait, streamedGrace = old, oldGrace })
	x := newStreamedFixture(t)
	tk, took := x.ticket("slow", nil)
	if len(streamedOnes(tk)) != 0 || selectedVersion(tk) != "v8" || tk.Streamed {
		t.Fatalf("ticket %+v", tk)
	}
	if took > 3*time.Second {
		t.Errorf("the ticket took %s", took)
	}
	// The search ends at the same deadline as the ticket's wait, and may
	// log it just after the ticket is answered.
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end) &&
		!strings.Contains(x.logs.String(), "playback: streamed versions left out"); {
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(x.logs.String(), "playback: streamed versions left out") {
		t.Errorf("logs:\n%s", x.logs.String())
	}
}

// A streamed copy its source no longer lists when the viewer picks it
// answers 404, and later tickets leave it out though the title's search
// is still kept (or AIOStreams still lists it from its cache).
func TestStreamedGoneLeftOut(t *testing.T) {
	vanishCalls.Store(0)
	x := newStreamedFixture(t)
	tk, _ := x.ticket("vanish", nil)
	st := streamedOnes(tk)
	if len(st) != 2 || st[0].Label != "Streamed · 2160p HEVC" {
		t.Fatalf("streamed %+v", st)
	}
	w := x.do("POST", "/api/v1/playback", x.ann, map[string]any{"item": source.Ref{Source: x.lib, Item: "vanish"}.String(),
		"profile": "chrome", "version": st[0].ID})
	expect(t, w, http.StatusNotFound, "not_found")
	tk, _ = x.ticket("vanish", nil)
	if again := streamedOnes(tk); len(again) != 1 || again[0].ID != st[1].ID {
		t.Fatalf("after the failed pick: %+v", again)
	}
}

// When every owned version fails on the server and the viewer named
// none, the first streamed version plays instead of an error.
func TestStreamedServerFallback(t *testing.T) {
	x := newStreamedFixture(t)
	tk, _ := x.ticket("dead-martian", nil)
	st := streamedOnes(tk)
	if !tk.Streamed || len(st) != maxStreamed || selectedVersion(tk) != st[0].ID {
		t.Fatalf("ticket %+v", tk)
	}
	if !strings.Contains(x.logs.String(), "owned copy failed, falling back on a streamed copy") ||
		!strings.Contains(x.logs.String(), `why="the owned copy failed on the server"`) {
		t.Errorf("logs:\n%s", x.logs.String())
	}
	// The viewer's own pick of an owned version that fails is the error.
	w := x.do("POST", "/api/v1/playback", x.ann, map[string]any{"item": source.Ref{Source: x.lib, Item: "dead-martian"}.String(),
		"profile": "chrome", "version": "v8"})
	expect(t, w, http.StatusBadGateway, "source_unavailable")
}

// A streamed copy's progress reports are written in the item's own time
// when the two lengths differ by more than 1%, and count as
// played by the copy's own share; the item's own copy's are as reported.
func TestStreamedProgress(t *testing.T) {
	x := newStreamedFixture(t)
	ref := source.Ref{Source: x.lib, Item: "short-martian"}
	open := func(version string) Ticket {
		t.Helper()
		body := map[string]any{"item": ref.String(), "start_ms": 0, "profile": "chrome"}
		if version != "" {
			body["version"] = version
		}
		w := x.do("POST", "/api/v1/playback", x.ann, body)
		expect(t, w, http.StatusCreated, "")
		return decode[Ticket](t, w)
	}
	stop := func(tk Ticket, ms int64) source.Position {
		t.Helper()
		expect(t, x.do("DELETE", "/api/v1/playback/"+tk.ID, x.ann, map[string]any{"position_ms": ms}), http.StatusNoContent, "")
		p, err := x.svc.watch.Get(context.Background(), x.annID, ref)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	near := func(got, want time.Duration) bool {
		d := got - want
		return d > -10*time.Millisecond && d < 10*time.Millisecond
	}

	owned := open("")
	st := streamedOnes(owned)
	if owned.Streamed || owned.DurationMs != 100000 || len(st) == 0 {
		t.Fatalf("owned ticket %+v", owned)
	}
	// The item's own copy: as reported, though the source's runtime
	// differs.
	if p := stop(owned, 50000); p.At != 50*time.Second || p.Duration != 100*time.Second || p.Played {
		t.Errorf("owned copy %+v", p)
	}

	tk := open(st[0].ID)
	if !tk.Streamed || tk.DurationMs != 100000 {
		t.Fatalf("streamed ticket %+v", tk)
	}
	expect(t, x.do("POST", "/api/v1/playback/"+tk.ID+"/progress", x.ann, map[string]any{"position_ms": 50000}), http.StatusNoContent, "")
	if p, _ := x.svc.watch.Get(context.Background(), x.annID, ref); !near(p.At, shortRuntime/2) || !near(p.Duration, shortRuntime) {
		t.Errorf("progress on the streamed copy %+v, want %s of %s", p, shortRuntime/2, shortRuntime)
	}
	if p := stop(tk, 94000); !near(p.At, shortRuntime*94/100) || !near(p.Duration, shortRuntime) || p.Played {
		t.Errorf("stop at 94%% of the streamed copy %+v", p)
	}
	if p := stop(open(st[0].ID), 96000); !p.Played {
		t.Errorf("stop at 96%% of the streamed copy %+v", p)
	}

	// A resume from watch state (no start_duration_ms) onto a streamed
	// copy: the start is in the item's time, carried to the copy's.
	body := map[string]any{"item": ref.String(), "start_ms": (shortRuntime / 2).Milliseconds(), "profile": "chrome",
		"version": st[0].ID}
	w := x.do("POST", "/api/v1/playback", x.ann, body)
	expect(t, w, http.StatusCreated, "")
	if rt := decode[Ticket](t, w); !near(time.Duration(rt.StartMs)*time.Millisecond, 50*time.Second) {
		t.Errorf("resume onto the streamed copy starts at %d ms, want 50000", rt.StartMs)
	}

	// A streamed copy within 1% of the item's runtime: as reported.
	ref = source.Ref{Source: x.lib, Item: "martian"}
	body = map[string]any{"item": ref.String(), "start_ms": 0, "profile": "chrome"}
	w = x.do("POST", "/api/v1/playback", x.ann, body)
	expect(t, w, http.StatusCreated, "")
	body["version"] = streamedOnes(decode[Ticket](t, w))[0].ID
	w = x.do("POST", "/api/v1/playback", x.ann, body)
	expect(t, w, http.StatusCreated, "")
	if p := stop(decode[Ticket](t, w), 60000); p.At != 60*time.Second || p.Duration != 100*time.Second {
		t.Errorf("streamed copy as long as the item %+v", p)
	}
}

// The listed streamed copies keep one order, highest resolution first,
// whatever order AIOStreams gives them in.
func TestListedStreamedOrder(t *testing.T) {
	mk := func(id, name string) streamedVersion {
		sv := streamedVersion{id: id, vid: id}
		sv.meta.Name = name
		return sv
	}
	a := mk("b2", "Film.2026.2160p.HEVC.HDR10")
	b := mk("c1", "Film.2026.1080p.H264")
	c := mk("a3", "Film.2026.2160p.HEVC.DV")
	want := []string{"a3", "b2", "c1"}
	for _, in := range [][]streamedVersion{{a, b, c}, {b, c, a}, {c, a, b}} {
		var got []string
		for _, sv := range listedStreamed(in) {
			got = append(got, sv.id)
		}
		if !slices.Equal(got, want) {
			t.Errorf("listed %v, want %v", got, want)
		}
	}

	// The same file from a second place ("-2") is listed once, and the
	// next file takes its place.
	dup := mk("a3-2", "Film.2026.2160p.HEVC.DV")
	d := mk("d4", "Film.2026.720p.H264")
	var got []string
	for _, sv := range listedStreamed([]streamedVersion{c, dup, a, b, d}) {
		got = append(got, sv.id)
	}
	if want := []string{"a3", "b2", "c1"}; !slices.Equal(got, want) {
		t.Errorf("with a duplicate: listed %v, want %v", got, want)
	}
}

// A streamed copy's label says its picture, never the stream's own name
// with whatever service or indexer tags it carries.
func TestStreamedVersionLabelClean(t *testing.T) {
	for name, want := range map[string]string{
		"Film.2026.2160p.HEVC.HDR10":               "Streamed · 2160p HEVC HDR10",
		"[RD+] Some Addon 1080p\nFilm 2026 WEB":    "Streamed · 1080p",
		"[TB⚡] Indexer | Film (2026) 4K":           "Streamed · 2160p",
		"[AD+] Some Addon\nFilm 2026 WEB-DL group": "Streamed",
		"": "Streamed",
	} {
		if got := streamedVersionLabel(source.Version{ID: "x", Name: name}); got != want {
			t.Errorf("%q: label %q, want %q", name, got, want)
		}
	}

	mk := func(id, name string) streamedVersion {
		sv := streamedVersion{id: id, vid: id, label: streamedVersionLabel(source.Version{Name: name})}
		sv.meta.Name = name
		return sv
	}
	var got []string
	for _, sv := range listedStreamed([]streamedVersion{
		mk("b", "[RD+] Addon A"), mk("a", "Film.2026.1080p.H264"), mk("c", "[AD] Addon B"),
	}) {
		got = append(got, sv.label)
	}
	if want := []string{"Streamed · 1080p H.264", "Streamed · Copy 1", "Streamed · Copy 2"}; !slices.Equal(got, want) {
		t.Errorf("listed labels %v, want %v", got, want)
	}
}

// A streamed copy shows the owned version's previews when the two are as
// long, within trickplayMatch: "single" (its version says
// no length, so the item's runtime, 100 s, as long as its copies) does;
// "recut", 10 seconds shorter than its copies, doesn't.
func TestStreamedTrickplay(t *testing.T) {
	x := newStreamedFixture(t)
	tk, _ := x.ticket("single", nil)
	if tk.Streamed || tk.Trickplay == nil {
		t.Fatalf("owned: %+v", tk)
	}
	st := streamedOnes(tk)
	if len(st) == 0 {
		t.Fatalf("no streamed copies: %+v", tk.Versions)
	}
	before := len(x.logs.String())
	tk, _ = x.ticket("single", map[string]any{"version": st[1].ID})
	want := Trickplay{Width: 320, Height: 180, TileWidth: 4, TileHeight: 3, Count: 10, IntervalMs: 10_000, Sheets: 1}
	if !tk.Streamed || tk.Trickplay == nil || *tk.Trickplay != want {
		t.Fatalf("streamed copy of single: streamed %v, trickplay %+v", tk.Streamed, tk.Trickplay)
	}
	if !strings.Contains(x.logs.String()[before:], "playback: streamed copy shows the owned version's previews") {
		t.Errorf("logs:\n%s", x.logs.String()[before:])
	}
	// The borrowed sheet comes from the owned item and version, through
	// the library's source, on the streamed ticket.
	w := x.do("POST", "/api/v1/playback", x.ann, map[string]any{"item": source.Ref{Source: x.lib, Item: "single"}.String(),
		"profile": "chrome", "version": st[1].ID})
	expect(t, w, http.StatusCreated, "")
	open := decode[Ticket](t, w)
	x.do("GET", "/api/v1/playback/"+open.ID+"/trickplay/0.jpg", x.ann, nil)
	asked := false
	for _, r := range x.up.requests() {
		asked = asked || r.URL.Path == "/sheets/single/only/0.jpg"
	}
	if !asked {
		t.Error("the borrowed sheet wasn't read from the owned version")
	}
	expect(t, x.do("GET", "/api/v1/playback/"+open.ID+"/trickplay/1.jpg", x.ann, nil), http.StatusNotFound, "")
	expect(t, x.do("DELETE", "/api/v1/playback/"+open.ID, x.ann, nil), http.StatusNoContent, "")

	tk, _ = x.ticket("recut", nil)
	if tk.Streamed || tk.Trickplay == nil {
		t.Fatalf("recut owned: %+v", tk)
	}
	st = streamedOnes(tk)
	if len(st) == 0 {
		t.Fatalf("recut: no streamed copies")
	}
	tk, _ = x.ticket("recut", map[string]any{"version": st[1].ID})
	if !tk.Streamed || tk.Trickplay != nil {
		t.Fatalf("streamed copy of recut: streamed %v, trickplay %+v", tk.Streamed, tk.Trickplay)
	}

	// "martian": every owned version is as long as the copies, but the
	// only sheets are listed under another ID. The owned ticket falls back
	// to them; a streamed copy, which must match its version, doesn't.
	tk, _ = x.ticket("martian", nil)
	if tk.Streamed || tk.Trickplay == nil {
		t.Fatalf("martian owned: %+v", tk)
	}
	st = streamedOnes(tk)
	tk, _ = x.ticket("martian", map[string]any{"version": st[1].ID})
	if !tk.Streamed || tk.Trickplay != nil {
		t.Fatalf("streamed copy of martian: streamed %v, trickplay %+v", tk.Streamed, tk.Trickplay)
	}
}

// A streamed copy as long as an owned version shows who is on screen by
// that version's times, by the previews' rule; any other gets the cast.
func TestStreamedOnScreen(t *testing.T) {
	x := newStreamedFixture(t)
	for _, c := range []struct {
		item  string
		names bool
	}{{"single", true}, {"recut", false}, {"martian", false}} {
		tk, _ := x.ticket(c.item, nil)
		w := x.do("POST", "/api/v1/playback", x.ann, map[string]any{"item": source.Ref{Source: x.lib, Item: c.item}.String(),
			"profile": "chrome", "version": streamedOnes(tk)[1].ID})
		expect(t, w, http.StatusCreated, "")
		tk = decode[Ticket](t, w)
		w = x.do("GET", "/api/v1/playback/"+tk.ID+"/on-screen", x.ann, nil)
		expect(t, w, http.StatusOK, "")
		got := decode[OnScreen](t, w)
		if !tk.Streamed || !tk.OnScreen {
			t.Errorf("%s: streamed %v, on_screen %v", c.item, tk.Streamed, tk.OnScreen)
		}
		if c.names && (len(got.Scenes) != 1 || got.People[0].Name != "Jessica Chastain" || got.Cast != nil) {
			t.Errorf("%s, as long as its copy: %+v", c.item, got)
		}
		if !c.names && (len(got.Scenes) != 0 || len(got.People) != 0 || len(got.Cast) != 1 || got.Cast[0].Name != "Matt Damon") {
			t.Errorf("%s: %+v, want its cast alone", c.item, got)
		}
		expect(t, x.do("DELETE", "/api/v1/playback/"+tk.ID, x.ann, nil), http.StatusNoContent, "")
	}
}

func TestStreamedTrickplayVersion(t *testing.T) {
	s := time.Second
	vs := []source.Version{{ID: "a", Duration: 100 * s}, {ID: "b", Duration: 101 * s}, {ID: "c"}, {ID: "d", Duration: 200 * s}}
	for _, c := range []struct {
		runtime, copyLen time.Duration
		want             string
	}{
		{0, 101 * s, "b"},
		{0, 100*s + 400*time.Millisecond, "a"},
		{0, 103 * s, "b"},
		{0, 104 * s, ""},
		{150 * s, 151 * s, "c"},
		{0, 199 * s, "d"},
		{0, 0, ""},
		{0, 300 * s, ""},
	} {
		if got := streamedTrickplayVersion(vs, c.runtime, c.copyLen); got != c.want {
			t.Errorf("runtime %v, copy %v: %q, want %q", c.runtime, c.copyLen, got, c.want)
		}
	}
	// A tie: the version that says its length wins, in either order.
	tie := []source.Version{{ID: "guess"}, {ID: "said", Duration: 100 * s}}
	if got := streamedTrickplayVersion(tie, 100*s, 100*s); got != "said" {
		t.Errorf("tie: %q", got)
	}
	if got := streamedTrickplayVersion([]source.Version{tie[1], tie[0]}, 100*s, 100*s); got != "said" {
		t.Errorf("tie, reversed: %q", got)
	}
	if got := streamedTrickplayVersion(nil, 100*s, 100*s); got != "" {
		t.Errorf("no owned versions: %q", got)
	}
}

// A re-ticket (the player starting a play again after a server restart)
// that names a streamed copy an earlier ticket chose, which no longer
// opens, is chosen again rather than answered 404: with prefer_streamed,
// the next streamed copy that plays without a conversion, else the
// owned copy. The player's own streamed fallback tries the next streamed
// copy. The viewer's own pick still answers 404 (TestStreamedGoneLeftOut).
func TestStreamedReticketFallsBack(t *testing.T) {
	first := func(x *streamedFixture) []MediaVersion {
		t.Helper()
		vanishCalls.Store(0)
		tk, _ := x.ticket("vanish", nil)
		st := streamedOnes(tk)
		if len(st) != 2 {
			t.Fatalf("streamed %+v", st)
		}
		return st
	}

	t.Run("preferred", func(t *testing.T) {
		x := newStreamedFixture(t)
		x.preferStreamed(true, 0)
		x.probes(ownedEncode1080, streamed1080)
		st := first(x)
		before := len(x.logs.String())
		tk, _ := x.ticket("vanish", map[string]any{"version": st[0].ID, "version_auto": true, "start_ms": 41_000,
			"start_duration_ms": 100_000})
		if !tk.Streamed || !tk.StreamedPreferred || selectedVersion(tk) != st[1].ID {
			t.Fatalf("ticket %+v", tk)
		}
		if tk.StartMs != 41_000 {
			t.Errorf("start %v", tk.StartMs)
		}
		for _, v := range tk.Versions {
			if v.ID == st[0].ID {
				t.Errorf("the copy that failed is still listed: %+v", tk.Versions)
			}
		}
		if logs := x.logsSince(before); !strings.Contains(logs, "the streamed copy an earlier ticket played failed, choosing again") {
			t.Errorf("logs:\n%s", logs)
		}
	})

	t.Run("owned", func(t *testing.T) {
		x := newStreamedFixture(t)
		st := first(x)
		tk, _ := x.ticket("vanish", map[string]any{"version": st[0].ID, "version_auto": true})
		if tk.Streamed || isStreamedID(selectedVersion(tk)) {
			t.Fatalf("ticket %+v", tk)
		}
	})

	t.Run("player fallback", func(t *testing.T) {
		x := newStreamedFixture(t)
		st := first(x)
		before := len(x.logs.String())
		tk, _ := x.ticket("vanish", map[string]any{"version": st[0].ID, "version_auto": true, "streamed_fallback": true})
		if !tk.Streamed || selectedVersion(tk) != st[1].ID {
			t.Fatalf("ticket %+v", tk)
		}
		if logs := x.logsSince(before); !strings.Contains(logs, "the streamed copy the player fell back on failed, trying another") {
			t.Errorf("logs:\n%s", logs)
		}
	})
}
