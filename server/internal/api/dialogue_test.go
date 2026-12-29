package api

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// "fakesubs" is a per-user library (as Jellyfin is) that converts
// subtitles: fakeSubs are each item's, fakeVTT the files by
// "item/index", and fakeSubCalls records every call made.
func init() {
	source.Register("fakesubs", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakesubs", source.PerUser)
		if err != nil {
			return nil, err
		}
		return &fakeSubtitler{s.(*fake)}, nil
	})
}

var (
	fakeSubsMu   sync.Mutex
	fakeSubs     = map[string]source.TextSubtitleSet{}
	fakeVTT      = map[string]string{}
	fakeSubCalls []string
)

type fakeSubtitler struct{ *fake }

func (f *fakeSubtitler) TextSubtitles(_ context.Context, v source.Viewer, itemID string) (source.TextSubtitleSet, error) {
	fakeSubsMu.Lock()
	defer fakeSubsMu.Unlock()
	fakeSubCalls = append(fakeSubCalls, "list "+itemID+" as "+v.Account)
	set, ok := fakeSubs[itemID]
	if !ok {
		return set, source.ErrNotFound
	}
	return set, nil
}

func (f *fakeSubtitler) TextSubtitleVTT(_ context.Context, v source.Viewer, itemID, versionID string, index int) ([]byte, error) {
	fakeSubsMu.Lock()
	defer fakeSubsMu.Unlock()
	key := itemID + "/" + strconv.Itoa(index)
	fakeSubCalls = append(fakeSubCalls, "read "+key+" as "+v.Account)
	b, ok := fakeVTT[key]
	if !ok {
		return nil, source.ErrNotFound
	}
	return []byte(b), nil
}

func vtt(lines ...string) string {
	out := "WEBVTT\n\n"
	for i, l := range lines {
		s := (i + 1) * 60
		out += "00:" + two(s/60) + ":00.000 --> 00:" + two(s/60) + ":02.000\n" + l + "\n\n"
	}
	return out
}

func two(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

type dialogueEnv struct {
	*env
	src                    string
	root, adult, kid       string
	rootID, adultID, kidID string
}

func newDialogueEnv(t *testing.T, on bool) *dialogueEnv {
	t.Helper()
	for _, p := range []*time.Duration{&dialogueItemEvery, &dialogueListEvery} {
		old := *p
		*p = 0
		t.Cleanup(func() { *p = old })
	}
	fakeSubsMu.Lock()
	fakeSubCalls = nil
	day := func(n int) time.Time { return time.Date(2026, 1, n, 0, 0, 0, 0, time.UTC) }
	fakeSubs = map[string]source.TextSubtitleSet{
		"up": {VersionID: "v1", Subtitles: []source.TextSubtitle{
			{Index: 2, Language: "spa", Format: "subrip", Default: true},
			{Index: 3, Language: "eng", Format: "subrip"},
		}},
		"heat":     {VersionID: "v1", Subtitles: []source.TextSubtitle{{Index: 2, Language: "eng", Format: "ass"}}},
		"pictures": {VersionID: "v1", Subtitles: []source.TextSubtitle{{Index: 2, Language: "eng", Format: "pgssub"}}},
		// Never asked: the catalog says these are streamed.
		"streamed":        {VersionID: "v1", Subtitles: []source.TextSubtitle{{Index: 2, Language: "eng", Format: "subrip"}}},
		"bluey/s1/e2":     {VersionID: "v1", Subtitles: []source.TextSubtitle{{Index: 2, Language: "eng", Format: "subrip"}}},
		"bluey/s1/e1":     {VersionID: "v1", Subtitles: []source.TextSubtitle{{Index: 4, Language: "en", Format: "webvtt"}}},
		"broken-subtitle": {VersionID: "v1", Subtitles: []source.TextSubtitle{{Index: 2, Language: "eng", Format: "subrip"}}},
	}
	fakeVTT = map[string]string{
		"up/3":          vtt("Adventure is out there!", "<i>That’s what she said</i>, in a way.", "Squirrel!"),
		"up/2":          vtt("¡Hola!"),
		"heat/2":        vtt("Don't get attached to anything.", "That's what she said.", "Cut to the chase."),
		"bluey/s1/e1/4": vtt("Bingo, it's my turn.", "- That's what she said\n- about the xylophone?"),
	}
	fakeSubsMu.Unlock()
	fakeMu.Lock()
	fakeEpisodes["bluey"] = []source.Item{
		{ID: "bluey/s1/e1", Kind: source.KindEpisode, Title: "Magic Xylophone", Number: 1, Season: 1, SeriesID: "bluey", SeriesTitle: "Bluey", ParentID: "bluey/s1", Added: day(5)},
		{ID: "bluey/s1/e2", Kind: source.KindEpisode, Title: "Hospital", Number: 2, Season: 1, SeriesID: "bluey", ParentID: "bluey/s1", Remote: true, Added: day(6)},
	}
	fakeMu.Unlock()
	t.Cleanup(func() {
		fakeMu.Lock()
		delete(fakeEpisodes, "bluey")
		fakeMu.Unlock()
	})
	film := func(id, title, rating string, added time.Time) source.Item {
		return source.Item{ID: id, Kind: source.KindMovie, Title: title, Year: 2001, ContentRating: rating, Added: added}
	}
	streamed := film("streamed", "Streamed Film", "PG", day(9))
	streamed.Remote = true
	setCatalog("dialoguelib", "acct", source.Catalog{Items: []source.Item{
		film("up", "Up", "PG", day(1)), film("heat", "Heat", "R", day(2)), film("pictures", "Pictures", "PG", day(3)),
		streamed, film("broken-subtitle", "Broken", "PG", day(4)),
		{ID: "bluey", Kind: source.KindSeries, Title: "Bluey", ContentRating: "TV-Y"},
	}})

	e := &dialogueEnv{env: newEnvWith(t, func(o *Options) { o.DialogueSearch = on })}
	e.rootID, e.root = e.user("root", true)
	e.adultID, e.adult = e.user("adult", false)
	e.kidID, e.kid = e.user("kid", false)
	e.src = e.source(e.root, "fakesubs", "dialoguelib", map[string]any{"url": "http://192.0.2.1/"})
	for _, u := range []string{e.rootID, e.adultID, e.kidID} {
		expect(t, e.do("PUT", "/api/v1/admin/sources/"+e.src+"/accounts/"+u, e.root, map[string]any{"account_id": "acct"}), http.StatusOK, "")
	}
	w := e.do("POST", "/api/v1/admin/groups", e.root, map[string]any{"name": "kids",
		"policy": map[string]any{"kids": map[string]any{"max_age": 10, "allow_unrated": false}}})
	expect(t, w, http.StatusCreated, "")
	expect(t, e.do("PUT", "/api/v1/admin/groups/"+decode[Group](t, w).ID+"/members/"+e.kidID, e.root, nil), http.StatusOK, "")
	e.index()
	return e
}

func (e *dialogueEnv) search(tok, q string) []DialogueHit {
	e.t.Helper()
	w := e.do("GET", "/api/v1/search/dialogue?q="+url.QueryEscape(q), tok, nil)
	expect(e.t, w, http.StatusOK, "")
	return decode[DialogueHits](e.t, w).Hits
}

func hitTitles(hs []DialogueHit) []string {
	var out []string
	for _, h := range hs {
		out = append(out, h.Item.Title)
	}
	slices.Sort(out)
	return out
}

func TestDialogueIndexer(t *testing.T) {
	e := newDialogueEnv(t, true)
	ctx := context.Background()
	e.svc.dialoguePass(ctx)

	fakeSubsMu.Lock()
	calls := slices.Clone(fakeSubCalls)
	fakeSubsMu.Unlock()
	// Newest first; streamed media is never asked about; only the picked
	// subtitle is read; every call as the source's mapped account.
	want := []string{
		"list bluey/s1/e1 as acct", "read bluey/s1/e1/4 as acct",
		"list broken-subtitle as acct", "read broken-subtitle/2 as acct",
		"list pictures as acct",
		"list heat as acct", "read heat/2 as acct",
		"list up as acct", "read up/3 as acct",
	}
	if !slices.Equal(calls, want) {
		t.Errorf("calls\n%q\nwant\n%q", calls, want)
	}
	states, err := e.cat.DialogueStates(ctx, e.src)
	if err != nil {
		t.Fatal(err)
	}
	for id, status := range map[string]string{
		"up": catalog.DialogueIndexed, "heat": catalog.DialogueIndexed, "bluey/s1/e1": catalog.DialogueIndexed,
		"pictures": catalog.DialogueNone, "streamed": catalog.DialogueNone, "bluey/s1/e2": catalog.DialogueNone,
		"broken-subtitle": catalog.DialogueFailed,
	} {
		if states[id].Status != status {
			t.Errorf("%s: %+v, want %s", id, states[id], status)
		}
	}

	// A second pass reads nothing: nothing changed, and the failure waits
	// for its retry.
	fakeSubsMu.Lock()
	fakeSubCalls = nil
	fakeSubsMu.Unlock()
	e.svc.dialoguePass(ctx)
	if len(fakeSubCalls) != 0 {
		t.Errorf("second pass %q", fakeSubCalls)
	}

	// A title gone from the catalog is forgotten; a changed one read again.
	setCatalog("dialoguelib", "acct", source.Catalog{Items: []source.Item{
		{ID: "up", Kind: source.KindMovie, Title: "Up", Year: 2001, ContentRating: "PG", Added: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)},
	}})
	e.index()
	e.svc.dialoguePass(ctx)
	if got := e.search(e.adult, "what she said"); !slices.Equal(hitTitles(got), []string{"Up"}) {
		t.Errorf("after the catalog changed: %v", hitTitles(got))
	}
	if !slices.Equal(fakeSubCalls, []string{"list up as acct", "read up/3 as acct"}) {
		t.Errorf("changed title %q", fakeSubCalls)
	}
}

func TestDialogueSearchAPI(t *testing.T) {
	e := newDialogueEnv(t, true)
	e.svc.dialoguePass(context.Background())

	got := e.search(e.adult, "That's what she said")
	if !slices.Equal(hitTitles(got), []string{"Heat", "Magic Xylophone", "Up"}) {
		t.Fatalf("adult %v", hitTitles(got))
	}
	for _, h := range got {
		if !h.Phrase || h.Item.Source.ID != e.src {
			t.Errorf("hit %+v", h)
		}
		switch h.Item.Title {
		case "Magic Xylophone":
			ref := source.Ref{Source: e.src, Item: "bluey"}.String()
			if h.Item.Kind != "episode" || h.Item.Series != ref || h.Item.SeriesTitle != "Bluey" || h.Item.Season != 1 ||
				h.Item.Number != 1 || h.StartMS != 120000 || h.Line != "That's what she said about the xylophone?" ||
				h.Before != "Bingo, it's my turn." || h.After != "" {
				t.Errorf("episode %+v", h)
			}
		case "Up":
			if h.Item.Ref != (source.Ref{Source: e.src, Item: "up"}).String() || h.Item.Kind != "movie" ||
				h.Line != "That's what she said, in a way." || h.Before != "Adventure is out there!" || h.After != "Squirrel!" {
				t.Errorf("film %+v", h)
			}
		}
	}
	// A kids profile can't find a line of a title it may not see.
	if got := e.search(e.kid, "That's what she said"); !slices.Equal(hitTitles(got), []string{"Magic Xylophone", "Up"}) {
		t.Errorf("kid %v", hitTitles(got))
	}
	if got := e.search(e.kid, "attached to anything"); len(got) != 0 {
		t.Errorf("kid found Heat: %v", hitTitles(got))
	}
	if got := e.search(e.adult, "attached to anything"); !slices.Equal(hitTitles(got), []string{"Heat"}) {
		t.Errorf("adult %v", hitTitles(got))
	}
	// Someone with no account on the source finds nothing.
	_, other := e.user("other", false)
	if got := e.search(other, "squirrel"); len(got) != 0 {
		t.Errorf("no account %v", hitTitles(got))
	}

	for _, q := range []string{"ok", "a1 ", "12345", ""} {
		expect(t, e.do("GET", "/api/v1/search/dialogue?q="+url.QueryEscape(q), e.adult, nil), http.StatusBadRequest, "bad_request")
	}
	expect(t, e.do("GET", "/api/v1/search/dialogue?q=squirrel&limit=21", e.adult, nil), http.StatusBadRequest, "bad_request")
	expect(t, e.do("GET", "/api/v1/search/dialogue?q=squirrel", "", nil), http.StatusUnauthorized, "")

	info := decode[httpapi.ServerInfo](t, e.do("GET", "/api/v1/server", "", nil))
	if !slices.Contains(info.Capabilities, CapabilityDialogueSearch) {
		t.Errorf("capabilities %v", info.Capabilities)
	}
	o := decode[ServerOverview](t, e.do("GET", "/api/v1/admin/server", e.root, nil))
	if d := o.DialogueSearch; !d.On || d.Titles != 3 || d.Lines != 8 || d.Seen != 7 {
		t.Errorf("status %+v", d)
	}
}

func TestDialogueSearchOff(t *testing.T) {
	e := newDialogueEnv(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e.svc.RunDialogue(ctx)
	if len(fakeSubCalls) != 0 {
		t.Errorf("calls while off: %q", fakeSubCalls)
	}
	expect(t, e.do("GET", "/api/v1/search/dialogue?q=squirrel", e.adult, nil), http.StatusNotFound, "dialogue_search_off")
	info := decode[httpapi.ServerInfo](t, e.do("GET", "/api/v1/server", "", nil))
	if slices.Contains(info.Capabilities, CapabilityDialogueSearch) {
		t.Errorf("capabilities %v", info.Capabilities)
	}
	if o := decode[ServerOverview](t, e.do("GET", "/api/v1/admin/server", e.root, nil)); o.DialogueSearch.On {
		t.Errorf("status %+v", o.DialogueSearch)
	}
}
