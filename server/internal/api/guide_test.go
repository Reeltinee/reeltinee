package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// "fakeguide" is a shared channel source with a guide: fakeGuides, by
// source name, counting its fetches.
func init() {
	source.Register("fakeguide", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakeguide", source.Shared, source.Guide)
		if err != nil {
			return nil, err
		}
		return &fakeGuide{s.(*fake)}, nil
	})
}

var (
	fakeGuides     = map[string][]source.Programme{}
	fakeGuideCalls = map[string]int{}
	// fakeGuideHolds holds a source's guide fetch until its channel closes.
	fakeGuideHolds = map[string]chan struct{}{}
)

type fakeGuide struct{ *fake }

func (g *fakeGuide) Guide(_ context.Context, _ source.Viewer, from, to time.Time) ([]source.Programme, error) {
	fakeMu.Lock()
	fakeGuideCalls[g.name]++
	hold := fakeGuideHolds[g.name]
	fakeMu.Unlock()
	if hold != nil {
		<-hold
	}
	fakeMu.Lock()
	defer fakeMu.Unlock()
	var out []source.Programme
	for _, p := range fakeGuides[g.name] {
		if p.Stop.After(from) && p.Start.Before(to) {
			out = append(out, p)
		}
	}
	return out, nil
}

func guideCalls(name string) int {
	fakeMu.Lock()
	defer fakeMu.Unlock()
	return fakeGuideCalls[name]
}

func progTitles(ps []Programme) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Title)
	}
	return out
}

func TestGuide(t *testing.T) {
	e := newEnv(t)
	_, admin := e.user("root", true)
	annID, ann := e.user("ann", false)
	src := e.source(admin, "fakeguide", "antenna", map[string]any{"url": "http://192.0.2.1"})
	setCatalog("antenna", "", source.Catalog{
		Categories: []source.Category{{ID: "news", Kind: source.KindChannel, Name: "News"}, {ID: "film", Kind: source.KindChannel, Name: "Films"}},
		Items: []source.Item{
			{ID: "ch1", Kind: source.KindChannel, Category: "news", Title: "One", Number: 1, EPGID: "one.uk"},
			{ID: "ch2", Kind: source.KindChannel, Category: "film", Title: "Two", Number: 2, EPGID: "two.uk"},
			{ID: "ch3", Kind: source.KindChannel, Category: "news", Title: "Three", Number: 3},
			{ID: "m1", Kind: source.KindMovie, Title: "A film"},
		},
	})
	now := time.Now().Truncate(time.Hour)
	prog := func(epg, title string, from, to time.Duration) source.Programme {
		return source.Programme{EPGID: epg, Title: title, Start: now.Add(from), Stop: now.Add(to)}
	}
	fakeMu.Lock()
	fakeGuides["antenna"] = []source.Programme{
		prog("one.uk", "Yesterday", -24*time.Hour, -23*time.Hour),
		prog("ONE.uk", "Earlier", -3*time.Hour, -2*time.Hour),
		prog("one.uk", "Now", 0, time.Hour),
		prog("one.uk", "Later", time.Hour, 2*time.Hour),
		prog("one.uk", "Tomorrow", 20*time.Hour, 21*time.Hour),
		prog("two.uk", "Film", -30*time.Minute, 90*time.Minute),
		prog("nobody", "Orphan", 0, time.Hour),
	}
	fakeGuides["antenna"][2].Description, fakeGuides["antenna"][2].Categories = "What's on.", []string{"News"}
	fakeMu.Unlock()
	e.index()
	defer e.svc.guides.fetchWG.Wait()

	// The default window is an hour back and six ahead.
	w := e.do("GET", "/api/v1/guide", ann, nil)
	expect(t, w, http.StatusOK, "")
	g := decode[Guide](t, w)
	if g.Incomplete || len(g.Channels) != 3 || g.To.Sub(g.From) != 7*time.Hour {
		t.Fatalf("guide %+v", g)
	}
	if got := titles([]Item{g.Channels[0].Channel, g.Channels[1].Channel, g.Channels[2].Channel}); !slices.Equal(got, []string{"One", "Two", "Three"}) {
		t.Errorf("channels %v", got)
	}
	if got := progTitles(g.Channels[0].Programmes); !slices.Equal(got, []string{"Now", "Later"}) {
		t.Errorf("one: %v", got)
	}
	if p := g.Channels[0].Programmes[0]; p.Description != "What's on." || len(p.Categories) != 1 || !p.Start.Equal(now) {
		t.Errorf("program %+v", p)
	}
	if got := progTitles(g.Channels[1].Programmes); !slices.Equal(got, []string{"Film"}) {
		t.Errorf("two: %v", got)
	}
	if g.Channels[2].Programmes == nil || len(g.Channels[2].Programmes) != 0 {
		t.Errorf("three: %+v", g.Channels[2].Programmes)
	}

	// Another window, in Unix seconds or RFC 3339, filters the same parse.
	q := url.Values{"from": {strconv.FormatInt(now.Add(-4*time.Hour).Unix(), 10)}, "to": {now.Add(-150 * time.Minute).Format(time.RFC3339)}}
	g = decode[Guide](t, e.do("GET", "/api/v1/guide?"+q.Encode(), ann, nil))
	if got := progTitles(g.Channels[0].Programmes); !slices.Equal(got, []string{"Earlier"}) {
		t.Errorf("earlier window: %v", got)
	}
	q = url.Values{"from": {now.Add(-25 * time.Hour).Format(time.RFC3339)}}
	g = decode[Guide](t, e.do("GET", "/api/v1/guide?"+q.Encode(), ann, nil))
	if got := progTitles(g.Channels[0].Programmes); !slices.Equal(got, []string{"Yesterday"}) {
		t.Errorf("yesterday: %v", got)
	}
	if n := guideCalls("antenna"); n != 1 {
		t.Errorf("guide fetched %d times", n)
	}

	// A category, and pages.
	q = url.Values{"category": {source.Ref{Source: src, Item: "news"}.String()}}
	g = decode[Guide](t, e.do("GET", "/api/v1/guide?"+q.Encode(), ann, nil))
	if len(g.Channels) != 2 || g.Channels[0].Channel.Title != "One" || g.Channels[1].Channel.Title != "Three" {
		t.Errorf("news: %+v", g.Channels)
	}
	g = decode[Guide](t, e.do("GET", "/api/v1/guide?limit=2", ann, nil))
	if len(g.Channels) != 2 || g.Next == "" {
		t.Fatalf("page 1: %+v", g)
	}
	g = decode[Guide](t, e.do("GET", "/api/v1/guide?limit=2&cursor="+url.QueryEscape(g.Next), ann, nil))
	if len(g.Channels) != 1 || g.Channels[0].Channel.Title != "Three" || g.Next != "" {
		t.Errorf("page 2: %+v", g)
	}

	// Now and next.
	ch1 := source.Ref{Source: src, Item: "ch1"}.String()
	nn := decode[NowNext](t, e.do("GET", "/api/v1/channels/"+ch1+"/now", ann, nil))
	if nn.Channel.Title != "One" || nn.Now == nil || nn.Now.Title != "Now" || nn.Next == nil || nn.Next.Title != "Later" {
		t.Errorf("now/next %+v", nn)
	}
	w = e.do("GET", "/api/v1/channels/"+source.Ref{Source: src, Item: "ch3"}.String()+"/now", ann, nil)
	expect(t, w, http.StatusOK, "")
	if raw := decode[map[string]json.RawMessage](t, w); string(raw["now"]) != "null" || string(raw["next"]) != "null" {
		t.Errorf("a channel without a guide: %s", w.Body.String())
	}
	expect(t, e.do("GET", "/api/v1/channels/"+source.Ref{Source: src, Item: "m1"}.String()+"/now", ann, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("GET", "/api/v1/channels/"+source.Ref{Source: src, Item: "nope"}.String()+"/now", ann, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("GET", "/api/v1/channels/"+ch1+"/now", "", nil), http.StatusUnauthorized, "")

	// Several at once: by ref as asked, those not channels the caller can see left out.
	ch3 := source.Ref{Source: src, Item: "ch3"}.String()
	m1 := source.Ref{Source: src, Item: "m1"}.String()
	nq := url.Values{"refs": {ch1 + "," + ch3 + "," + m1 + ",nope," + ch1}}
	w = e.do("GET", "/api/v1/channels/now?"+nq.Encode(), ann, nil)
	expect(t, w, http.StatusOK, "")
	many := decode[NowNexts](t, w)
	if len(many.Channels) != 2 || many.Channels[ch1].Now == nil || many.Channels[ch1].Now.Title != "Now" || many.Channels[ch1].Next.Title != "Later" ||
		many.Channels[ch3].Channel.Title == "" || many.Channels[ch3].Now != nil {
		t.Errorf("several: %s", w.Body.String())
	}
	if one := decode[NowNext](t, e.do("GET", "/api/v1/channels/"+ch1+"/now", ann, nil)); !reflect.DeepEqual(one, many.Channels[ch1]) {
		t.Errorf("batched %+v, alone %+v", many.Channels[ch1], one)
	}
	w = e.do("GET", "/api/v1/channels/now", ann, nil)
	expect(t, w, http.StatusOK, "")
	if strings.TrimSpace(w.Body.String()) != `{"channels":{}}` {
		t.Errorf("none asked: %s", w.Body.String())
	}
	var lots []string
	for i := range maxNowNexts + 1 {
		lots = append(lots, fmt.Sprintf("x:%d", i))
	}
	expect(t, e.do("GET", "/api/v1/channels/now?refs="+strings.Join(lots, ","), ann, nil), http.StatusBadRequest, "bad_request")
	expect(t, e.do("GET", "/api/v1/channels/now?refs="+url.QueryEscape(ch1), "", nil), http.StatusUnauthorized, "")
	if n := guideCalls("antenna"); n != 1 {
		t.Errorf("guide fetched %d times", n)
	}

	// Bad windows.
	for _, raw := range []string{
		"from=yesterday",
		"to=soon",
		"from=" + url.QueryEscape(now.Format(time.RFC3339)) + "&to=" + url.QueryEscape(now.Format(time.RFC3339)),
		"from=" + url.QueryEscape(now.Format(time.RFC3339)) + "&to=" + url.QueryEscape(now.Add(25*time.Hour).Format(time.RFC3339)),
		"from=" + url.QueryEscape(now.Add(-8*24*time.Hour).Format(time.RFC3339)),
		"to=" + url.QueryEscape(now.Add(8*24*time.Hour).Format(time.RFC3339)),
	} {
		expect(t, e.do("GET", "/api/v1/guide?"+raw, ann, nil), http.StatusBadRequest, "bad_request")
	}

	// A user whose group sees no sources sees no channels, and no guide.
	gr := e.do("POST", "/api/v1/admin/groups", admin, map[string]any{"name": "none", "policy": map[string]any{"sources": []string{}}})
	expect(t, gr, http.StatusCreated, "")
	expect(t, e.do("PUT", "/api/v1/admin/groups/"+decode[Group](t, gr).ID+"/members/"+annID, admin, nil), http.StatusOK, "")
	g = decode[Guide](t, e.do("GET", "/api/v1/guide", ann, nil))
	if len(g.Channels) != 0 {
		t.Errorf("hidden channels: %+v", g.Channels)
	}
	g = decode[Guide](t, e.do("GET", "/api/v1/guide?category="+url.QueryEscape(source.Ref{Source: src, Item: "news"}.String()), ann, nil))
	if len(g.Channels) != 0 {
		t.Errorf("hidden category: %+v", g.Channels)
	}
	expect(t, e.do("GET", "/api/v1/channels/"+ch1+"/now", ann, nil), http.StatusNotFound, "not_found")
}

// A cold guide page starts every source's guide fetch before waiting for
// any, so two slow sources take as long as the slower, not the sum.
func TestGuideColdFetchesTogether(t *testing.T) {
	e := newEnv(t)
	_, admin := e.user("root", true)
	e.source(admin, "fakeguide", "slowa", map[string]any{"url": "http://192.0.2.1"})
	e.source(admin, "fakeguide", "slowb", map[string]any{"url": "http://192.0.2.2"})
	setCatalog("slowa", "", source.Catalog{Items: []source.Item{{ID: "a1", Kind: source.KindChannel, Title: "A One", Number: 1, EPGID: "a.uk"}}})
	setCatalog("slowb", "", source.Catalog{Items: []source.Item{{ID: "b1", Kind: source.KindChannel, Title: "B One", Number: 2, EPGID: "b.uk"}}})
	holdA, holdB := make(chan struct{}), make(chan struct{})
	fakeMu.Lock()
	fakeGuideHolds["slowa"], fakeGuideHolds["slowb"] = holdA, holdB
	fakeMu.Unlock()
	t.Cleanup(func() {
		fakeMu.Lock()
		delete(fakeGuideHolds, "slowa")
		delete(fakeGuideHolds, "slowb")
		fakeMu.Unlock()
	})
	e.index()
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- e.do("GET", "/api/v1/guide", admin, nil) }()
	deadline := time.Now().Add(5 * time.Second)
	for guideCalls("slowa") == 0 || guideCalls("slowb") == 0 {
		if time.Now().After(deadline) {
			close(holdA)
			close(holdB)
			<-done
			t.Fatalf("one fetch waited for the other: a %d, b %d", guideCalls("slowa"), guideCalls("slowb"))
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(holdA)
	close(holdB)
	w := <-done
	expect(t, w, http.StatusOK, "")
	e.svc.guides.fetchWG.Wait()
}

func TestSearchLiveChannels(t *testing.T) {
	e := newEnv(t)
	_, admin := e.user("root", true)
	annID, ann := e.user("ann", false)
	src := e.source(admin, "fakeguide", "aerial", map[string]any{"url": "http://192.0.2.1"})
	other := e.source(admin, "fakeguide", "cable", map[string]any{"url": "http://192.0.2.2"})
	setCatalog("aerial", "", source.Catalog{Items: []source.Item{
		{ID: "ch1", Kind: source.KindChannel, Title: "Channel One", Number: 101, EPGID: "one.uk"},
		{ID: "ch2", Kind: source.KindChannel, Title: "Channel Two", Number: 102, EPGID: "two.uk"},
		{ID: "ch3", Kind: source.KindChannel, Title: "Quiz Channel", Number: 103},
		{ID: "m1", Kind: source.KindMovie, Title: "Bake Off: The Film"},
	}})
	setCatalog("cable", "", source.Catalog{Items: []source.Item{
		{ID: "ch9", Kind: source.KindChannel, Title: "Cable One", Number: 101, EPGID: "one.uk"},
	}})
	now := time.Now()
	prog := func(epg, title string, from, to time.Duration) source.Programme {
		return source.Programme{EPGID: epg, Title: title, Start: now.Add(from), Stop: now.Add(to)}
	}
	fakeMu.Lock()
	fakeGuides["aerial"] = []source.Programme{
		prog("one.uk", "The Great Bake Off", -10*time.Minute, 50*time.Minute),
		prog("one.uk", "Late News", 50*time.Minute, 80*time.Minute),
		prog("TWO.uk", "Bake Off: An Extra Slice", -2*time.Hour, -time.Hour), // over
		prog("two.uk", "Snooker", -time.Hour, time.Hour),
	}
	fakeGuides["cable"] = []source.Programme{prog("one.uk", "The Great Bake Off", -10*time.Minute, 50*time.Minute)}
	fakeMu.Unlock()
	e.index()
	defer e.svc.guides.fetchWG.Wait()
	ref := func(s, id string) string { return source.Ref{Source: s, Item: id}.String() }

	// Ann sees only the aerial source.
	gr := e.do("POST", "/api/v1/admin/groups", admin, map[string]any{"name": "aerial", "policy": map[string]any{"sources": []string{src}}})
	expect(t, gr, http.StatusCreated, "")
	expect(t, e.do("PUT", "/api/v1/admin/groups/"+decode[Group](t, gr).ID+"/members/"+annID, admin, nil), http.StatusOK, "")

	// A search never waits for a guide: the first finds titles only, and
	// starts the fetch.
	got := decode[Items](t, e.do("GET", "/api/v1/search?q=bake", ann, nil)).Items
	if !slices.Equal(titles(got), []string{"Bake Off: The Film"}) {
		t.Errorf("cold: %v", titles(got))
	}
	e.svc.guides.fetchWG.Wait()

	// What's on now: Channel One (its show on now), not Channel Two (its
	// Bake Off is over), not cable's (hidden from ann).
	got = decode[Items](t, e.do("GET", "/api/v1/search?q=great+bake", ann, nil)).Items
	if len(got) != 1 || got[0].Ref != ref(src, "ch1") || got[0].Now == nil || got[0].Now.Title != "The Great Bake Off" {
		t.Fatalf("on now: %+v", got)
	}
	got = decode[Items](t, e.do("GET", "/api/v1/search?q=bake&kinds=channel", ann, nil)).Items
	if !slices.Equal(titles(got), []string{"Channel One"}) {
		t.Errorf("channels only: %v", titles(got))
	}
	got = decode[Items](t, e.do("GET", "/api/v1/search?q=bake&kinds=movie", ann, nil)).Items
	if !slices.Equal(titles(got), []string{"Bake Off: The Film"}) || got[0].Now != nil {
		t.Errorf("movies only: %+v", got)
	}

	// By number, first; a title match carries what's on too.
	got = decode[Items](t, e.do("GET", "/api/v1/search?q=102", ann, nil)).Items
	if len(got) != 1 || got[0].Title != "Channel Two" || got[0].Now == nil || got[0].Now.Title != "Snooker" {
		t.Errorf("by number: %+v", got)
	}
	got = decode[Items](t, e.do("GET", "/api/v1/search?q=channel", ann, nil)).Items
	on := map[string]string{}
	for _, it := range got {
		on[it.Title] = ""
		if it.Now != nil {
			on[it.Title] = it.Now.Title
		}
	}
	if len(got) != 3 || on["Channel One"] != "The Great Bake Off" || on["Channel Two"] != "Snooker" || on["Quiz Channel"] != "" {
		t.Errorf("by title: %v", on)
	}
	if got := decode[Items](t, e.do("GET", "/api/v1/search?q=channel&limit=1", ann, nil)).Items; len(got) != 1 {
		t.Errorf("limit: %v", titles(got))
	}

	// The admin sees both sources' channels (once cable's guide is in).
	got = decode[Items](t, e.do("GET", "/api/v1/search?q=101", admin, nil)).Items
	if g := titles(got); len(g) != 2 || !slices.Contains(g, "Channel One") || !slices.Contains(g, "Cable One") {
		t.Errorf("admin by number: %v", g)
	}
	e.svc.guides.fetchWG.Wait()
	got = decode[Items](t, e.do("GET", "/api/v1/search?q=great+bake&kinds=channel", admin, nil)).Items
	refs := []string{}
	for _, it := range got {
		refs = append(refs, it.Ref)
	}
	slices.Sort(refs)
	want := []string{ref(src, "ch1"), ref(other, "ch9")}
	slices.Sort(want)
	if !slices.Equal(refs, want) {
		t.Errorf("admin on now: %v", refs)
	}

	// A user who sees no sources finds nothing.
	bobID, bob := e.user("bob", false)
	gr = e.do("POST", "/api/v1/admin/groups", admin, map[string]any{"name": "none", "policy": map[string]any{"sources": []string{}}})
	expect(t, gr, http.StatusCreated, "")
	expect(t, e.do("PUT", "/api/v1/admin/groups/"+decode[Group](t, gr).ID+"/members/"+bobID, admin, nil), http.StatusOK, "")
	for _, q := range []string{"101", "great+bake", "channel"} {
		if got := decode[Items](t, e.do("GET", "/api/v1/search?q="+q, bob, nil)).Items; len(got) != 0 {
			t.Errorf("bob %s: %v", q, titles(got))
		}
	}
}

func TestChannelNumberQuery(t *testing.T) {
	for q, want := range map[string]float64{"101": 101, "4.1": 4.1, "007": 7} {
		if n, ok := channelNumber(q); !ok || n != want {
			t.Errorf("%q: %v %v", q, n, ok)
		}
	}
	for _, q := range []string{"", "0", "1e3", "inf", ".5", "5.", "1.2.3", "-1", "0x10", "12 ab", "1234567890123"} {
		if _, ok := channelNumber(q); ok {
			t.Errorf("%q read as a number", q)
		}
	}
}

// A search's limit is shared by its kinds: a full page says nothing of
// which kinds have more, so More names only those that do. Searching "a"
// showed Movies (15+) though all 15 were shown, and Show more found none.
func TestSearchMoreByKind(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	e.source(root, "fakeguide", "Mixed", map[string]any{"url": "http://192.0.2.1"})
	items := []source.Item{}
	for i := 1; i <= 3; i++ {
		items = append(items, source.Item{ID: fmt.Sprintf("m%d", i), Kind: source.KindMovie, Title: fmt.Sprintf("Alpha A %d", i)})
	}
	for i := 1; i <= 20; i++ {
		items = append(items,
			source.Item{ID: fmt.Sprintf("c%d", i), Kind: source.KindChannel, Title: fmt.Sprintf("Alpha C %02d", i), Number: float64(500 + i)},
			source.Item{ID: fmt.Sprintf("s%d", i), Kind: source.KindSeries, Title: fmt.Sprintf("Alpha S %02d", i)})
	}
	setCatalog("Mixed", "", source.Catalog{Items: items})
	e.index()
	defer e.svc.guides.fetchWG.Wait()
	search := func(query string) Items {
		t.Helper()
		return decode[Items](t, e.do("GET", "/api/v1/search?"+query, root, nil))
	}
	count := func(its []Item) map[string]int {
		n := map[string]int{}
		for _, it := range its {
			n[it.Kind]++
		}
		return n
	}

	// The page is full: all three movies are on it, so movies have no more.
	r := search("q=alpha&limit=10")
	if n := count(r.Items); len(r.Items) != 10 || n["movie"] != 3 {
		t.Fatalf("full page: %v", titles(r.Items))
	}
	if !slices.Equal(r.More, []string{"channel", "series"}) {
		t.Errorf("full page: more %v, want channel and series", r.More)
	}
	// Every result fits: nothing has more.
	if r := search("q=alpha&limit=50"); len(r.Items) != 43 || len(r.More) != 0 {
		t.Errorf("all fit: %d items, more %v", len(r.Items), r.More)
	}
	// One kind alone: more only beyond the limit, never at exactly it.
	for _, c := range []struct {
		query string
		n     int
		more  bool
	}{
		{"q=alpha&kinds=movie&limit=3", 3, false},
		{"q=alpha&kinds=movie&limit=2", 2, true},
		{"q=alpha&kinds=channel&limit=20", 20, false},
		{"q=alpha&kinds=channel&limit=19", 19, true},
		{"q=alpha&kinds=series&limit=20", 20, false},
	} {
		r := search(c.query)
		if len(r.Items) != c.n || (len(r.More) > 0) != c.more {
			t.Errorf("%s: %d items, more %v", c.query, len(r.Items), r.More)
		}
	}
}
