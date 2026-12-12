//go:build unix

package api

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// The kids profile: a group's policy limits what its
// members may watch by age rating and which live categories they may open,
// on every path, and admins and users in no such group are not touched.

// kidsEnv is a playing source "kidslib" with films, series, their seasons
// and episodes, and two live channels, and users: root (admin), adult,
// kid (group "kids": up to 10, unrated hidden, live "Kids TV"), tiny
// (group "tiny": all ages, unrated allowed, live "Kids TV" and "News")
// and both (in both groups).
type kidsEnv struct {
	*fixture
	src                               string
	root, adult, kid, tiny, both      string
	kidID, adultID, rootID            string
	kidsGroup, tinyGroup              string
	bambi, shrek, teen, grim, mystery source.Ref
	odd, bluey, dark, plain, kidsLive source.Ref
	newsLive, blueyEp1, blueyEp2      source.Ref
	darkEp1, darkSeason, plainEp1     source.Ref
	blueySeason                       source.Ref
}

func kidsFilm(id, title, rating string) source.Item {
	return source.Item{ID: id, Kind: source.KindMovie, Title: title, Year: 2001, Category: "c1", ContentRating: rating}
}

func newKidsEnv(t *testing.T) *kidsEnv {
	t.Helper()
	e := &kidsEnv{fixture: newFixture(t, 0)}
	var bothID string
	e.rootID, e.root = e.user("root", true)
	e.adultID, e.adult = e.user("adult", false)
	e.kidID, e.kid = e.user("kid", false)
	var tinyID string
	tinyID, e.tiny = e.user("tiny", false)
	bothID, e.both = e.user("both", false)
	setCatalog("kidslib", "", source.Catalog{
		Categories: []source.Category{
			{ID: "c1", Kind: source.KindMovie, Name: "Films"},
			{ID: "k", Kind: source.KindChannel, Name: "Kids TV"},
			{ID: "n", Kind: source.KindChannel, Name: "News"},
		},
		Items: []source.Item{
			kidsFilm("bambi", "Bambi", "G"), kidsFilm("shrek", "Shrek", "PG"), kidsFilm("teen", "Teen Movie", "PG-13"),
			kidsFilm("grim", "Grim Film", "R"), kidsFilm("mystery", "Mystery Film", ""), kidsFilm("odd", "Odd Film", "banana"),
			{ID: "bluey", Kind: source.KindSeries, Title: "Bluey", Category: "c1", ContentRating: "TV-Y"},
			{ID: "dark", Kind: source.KindSeries, Title: "Dark Show", Category: "c1", ContentRating: "TV-MA"},
			{ID: "plain", Kind: source.KindSeries, Title: "Plain Show", Category: "c1"},
			// Seasons and episodes aren't indexed: a source describes each, and one
			// without a rating of its own is its series'.
			{ID: "bluey/s1", Kind: source.KindSeason, Title: "Season 1", ParentID: "bluey"},
			{ID: "bluey/s1/e1", Kind: source.KindEpisode, Title: "Pilot", Number: 1, ParentID: "bluey/s1", SeriesID: "bluey"},
			{ID: "bluey/s1/e2", Kind: source.KindEpisode, Title: "Second", Number: 2, ParentID: "bluey/s1", SeriesID: "bluey"},
			{ID: "dark/s1", Kind: source.KindSeason, Title: "Season 1", ParentID: "dark"},
			{ID: "dark/s1/e1", Kind: source.KindEpisode, Title: "Pilot", Number: 1, ParentID: "dark/s1", SeriesID: "dark"},
			{ID: "dark/s1/e2", Kind: source.KindEpisode, Title: "Second", Number: 2, ParentID: "dark/s1", SeriesID: "dark"},
			{ID: "plain/s1/e1", Kind: source.KindEpisode, Title: "Pilot", Number: 1, ParentID: "plain/s1", SeriesID: "plain"},
			{ID: "live-kids", Kind: source.KindChannel, Title: "Cartoon Channel", Category: "k", Number: 1},
			{ID: "live-news", Kind: source.KindChannel, Title: "News Channel", Category: "n", Number: 2},
		},
	})
	e.src = e.playSource(e.root, "fakeplay", "kidslib")
	e.index()
	ref := func(id string) source.Ref { return source.Ref{Source: e.src, Item: id} }
	e.bambi, e.shrek, e.teen, e.grim, e.mystery, e.odd = ref("bambi"), ref("shrek"), ref("teen"), ref("grim"), ref("mystery"), ref("odd")
	e.bluey, e.dark, e.plain, e.kidsLive, e.newsLive = ref("bluey"), ref("dark"), ref("plain"), ref("live-kids"), ref("live-news")
	e.blueyEp1, e.blueyEp2, e.darkEp1, e.plainEp1 = ref("bluey/s1/e1"), ref("bluey/s1/e2"), ref("dark/s1/e1"), ref("plain/s1/e1")
	e.blueySeason, e.darkSeason = ref("bluey/s1"), ref("dark/s1")
	e.kidsGroup = e.group("kids", map[string]any{"kids": map[string]any{"max_age": 10, "allow_unrated": false, "live_categories": []string{"Kids TV"}}}, e.kidID, bothID)
	e.tinyGroup = e.group("tiny", map[string]any{"kids": map[string]any{"max_age": 0, "allow_unrated": true, "live_categories": []string{"kids tv", "News"}}}, tinyID, bothID)
	return e
}

func (e *kidsEnv) group(name string, policy map[string]any, members ...string) string {
	e.t.Helper()
	w := e.do("POST", "/api/v1/admin/groups", e.root, map[string]any{"name": name, "policy": policy})
	expect(e.t, w, http.StatusCreated, "")
	id := decode[Group](e.t, w).ID
	for _, m := range members {
		expect(e.t, e.do("PUT", "/api/v1/admin/groups/"+id+"/members/"+m, e.root, nil), http.StatusOK, "")
	}
	return id
}

func (e *kidsEnv) films(tok string) []string {
	e.t.Helper()
	w := e.do("GET", "/api/v1/movies?sort=title", tok, nil)
	expect(e.t, w, http.StatusOK, "")
	return titles(decode[Page](e.t, w).Items)
}

func (e *kidsEnv) shows(tok string) []string {
	e.t.Helper()
	w := e.do("GET", "/api/v1/series?sort=title", tok, nil)
	expect(e.t, w, http.StatusOK, "")
	return titles(decode[Page](e.t, w).Items)
}

func (e *kidsEnv) channels(tok string) []string {
	e.t.Helper()
	w := e.do("GET", "/api/v1/channels", tok, nil)
	expect(e.t, w, http.StatusOK, "")
	return titles(decode[Page](e.t, w).Items)
}

func (e *kidsEnv) status(path, tok string) int { return e.do("GET", path, tok, nil).Code }

func (e *kidsEnv) homeRefs(tok, row string) []string {
	e.t.Helper()
	for _, r := range decode[Home](e.t, e.do("GET", "/api/v1/home", tok, nil)).Rows {
		if r.ID == row {
			var out []string
			for _, it := range r.Items {
				out = append(out, it.Ref)
			}
			return out
		}
	}
	e.t.Fatalf("no %s row", row)
	return nil
}

func TestKidsLists(t *testing.T) {
	e := newKidsEnv(t)
	all := []string{"Bambi", "Grim Film", "Mystery Film", "Odd Film", "Shrek", "Teen Movie"}
	for name, tok := range map[string]string{"root": e.root, "adult": e.adult} {
		if got := e.films(tok); !slices.Equal(got, all) {
			t.Errorf("%s films %v", name, got)
		}
		if got := e.shows(tok); !slices.Equal(got, []string{"Bluey", "Dark Show", "Plain Show"}) {
			t.Errorf("%s series %v", name, got)
		}
	}
	// Up to 10: G and PG; unrated and unreadable ratings are out.
	if got := e.films(e.kid); !slices.Equal(got, []string{"Bambi", "Shrek"}) {
		t.Errorf("kid films %v", got)
	}
	if got := e.shows(e.kid); !slices.Equal(got, []string{"Bluey"}) {
		t.Errorf("kid series %v", got)
	}
	// All ages with unrated allowed: G and TV-Y, and what has no rating.
	if got := e.films(e.tiny); !slices.Equal(got, []string{"Bambi", "Mystery Film", "Odd Film"}) {
		t.Errorf("tiny films %v", got)
	}
	if got := e.shows(e.tiny); !slices.Equal(got, []string{"Bluey", "Plain Show"}) {
		t.Errorf("tiny series %v", got)
	}
	// In both groups: the strictest of each.
	if got := e.films(e.both); !slices.Equal(got, []string{"Bambi"}) {
		t.Errorf("both films %v", got)
	}
	// Another page and a filter don't find what is hidden.
	w := e.do("GET", "/api/v1/movies?limit=1&sort=title&category="+source.Ref{Source: e.src, Item: "c1"}.String(), e.kid, nil)
	p := decode[Page](t, w)
	if len(p.Items) != 1 || p.Next == "" {
		t.Fatalf("page %+v", p)
	}
	more := decode[Page](t, e.do("GET", "/api/v1/movies?limit=5&sort=title&cursor="+url.QueryEscape(p.Next), e.kid, nil))
	if got := titles(more.Items); !slices.Equal(got, []string{"Shrek"}) {
		t.Errorf("page 2 %v", got)
	}
	if g := decode[GenreList](t, e.do("GET", "/api/v1/genres?kind=movie", e.kid, nil)); len(g.Genres) != 0 {
		t.Errorf("genres %+v", g)
	}
}

func TestKidsSearch(t *testing.T) {
	e := newKidsEnv(t)
	search := func(tok, q string) []string {
		w := e.do("GET", "/api/v1/search?q="+url.QueryEscape(q), tok, nil)
		expect(t, w, http.StatusOK, "")
		return titles(decode[Items](t, w).Items)
	}
	for _, q := range []string{"grim", "teen movie", "dark show", "mystery", "news"} {
		if got := search(e.kid, q); len(got) != 0 {
			t.Errorf("kid search %q found %v", q, got)
		}
		if got := search(e.adult, q); len(got) != 1 {
			t.Errorf("adult search %q found %v", q, got)
		}
		if got := search(e.root, q); len(got) != 1 {
			t.Errorf("admin search %q found %v", q, got)
		}
	}
	if got := search(e.kid, "bambi"); !slices.Equal(got, []string{"Bambi"}) {
		t.Errorf("kid search bambi %v", got)
	}
	if got := search(e.kid, "cartoon"); !slices.Equal(got, []string{"Cartoon Channel"}) {
		t.Errorf("kid search channel %v", got)
	}
	if got := search(e.tiny, "mystery"); !slices.Equal(got, []string{"Mystery Film"}) {
		t.Errorf("tiny search %v", got)
	}
}

func TestKidsDetailSeasonsEpisodes(t *testing.T) {
	e := newKidsEnv(t)
	item := func(r source.Ref) string { return "/api/v1/items/" + r.String() }
	for _, r := range []source.Ref{e.grim, e.teen, e.mystery, e.odd, e.dark, e.plain, e.darkSeason, e.darkEp1, e.plainEp1, e.newsLive} {
		expect(t, e.do("GET", item(r), e.kid, nil), http.StatusNotFound, "not_found")
		expect(t, e.do("GET", item(r), e.adult, nil), http.StatusOK, "")
		expect(t, e.do("GET", item(r), e.root, nil), http.StatusOK, "")
	}
	for _, r := range []source.Ref{e.bambi, e.shrek, e.bluey, e.blueySeason, e.blueyEp1, e.kidsLive} {
		expect(t, e.do("GET", item(r), e.kid, nil), http.StatusOK, "")
	}
	// A season and episode list of a series they may not see is not there,
	// nor is anything else that takes a ref.
	seasons := func(r source.Ref) string { return "/api/v1/series/" + r.String() + "/seasons" }
	expect(t, e.do("GET", seasons(e.dark), e.kid, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("GET", seasons(e.dark), e.adult, nil), http.StatusOK, "")
	expect(t, e.do("GET", seasons(e.bluey), e.kid, nil), http.StatusOK, "")
	expect(t, e.do("GET", seasons(e.dark)+"/"+e.darkSeason.String()+"/episodes", e.kid, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("GET", seasons(e.bluey)+"/"+e.blueySeason.String()+"/episodes", e.kid, nil), http.StatusOK, "")
	expect(t, e.do("PUT", item(e.grim)+"/favorite", e.kid, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("PUT", item(e.grim)+"/played", e.kid, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("GET", item(e.grim)+"/similar", e.kid, nil), http.StatusNotFound, "not_found")
	// An episode of a unrated series is as unrated as it; tiny allows that.
	expect(t, e.do("GET", item(e.plainEp1), e.tiny, nil), http.StatusOK, "")
	expect(t, e.do("GET", item(e.darkEp1), e.tiny, nil), http.StatusNotFound, "not_found")
}

func TestKidsNextUp(t *testing.T) {
	e := newKidsEnv(t)
	next := func(r source.Ref, tok string) int {
		return e.do("GET", "/api/v1/items/"+r.String()+"/next", tok, nil).Code
	}
	if c := next(e.darkEp1, e.kid); c != http.StatusNotFound {
		t.Errorf("next of a blocked episode: %d", c)
	}
	if c := next(e.darkEp1, e.adult); c != http.StatusOK {
		t.Errorf("adult next: %d", c)
	}
	w := e.do("GET", "/api/v1/items/"+e.blueyEp1.String()+"/next", e.kid, nil)
	expect(t, w, http.StatusOK, "")
	if n := decode[NextEpisode](t, w); n.Item == nil || n.Item.Ref != e.blueyEp2.String() {
		t.Errorf("next %+v", n)
	}

	// Up next, in Home: the episode after each finished one, but only of series
	// they may see.
	ctx := context.Background()
	for _, id := range []string{e.kidID, e.adultID} {
		e.svc.watch.Put(ctx, id, e.darkEp1, source.Position{Played: true})
		e.svc.watch.Put(ctx, id, e.blueyEp1, source.Position{Played: true})
	}
	if got := e.homeRefs(e.kid, "up_next"); len(got) != 1 || got[0] != e.blueyEp2.String() {
		t.Errorf("kid up next %v", got)
	}
	if got := e.homeRefs(e.adult, "up_next"); len(got) != 2 {
		t.Errorf("adult up next %v", got)
	}
}

func TestKidsHomeRows(t *testing.T) {
	e := newKidsEnv(t)
	ctx := context.Background()
	// Partway through a film, an episode and a channel of each kind.
	for _, id := range []string{e.kidID, e.adultID} {
		for _, r := range []source.Ref{e.grim, e.bambi, e.darkEp1, e.blueyEp1} {
			e.svc.watch.Put(ctx, id, r, source.Position{At: time.Minute, Duration: time.Hour})
		}
	}
	for _, r := range []source.Ref{e.grim, e.bambi, e.dark, e.bluey, e.newsLive, e.kidsLive} {
		expect(t, e.do("PUT", "/api/v1/items/"+r.String()+"/favorite", e.adult, nil), http.StatusNoContent, "")
	}
	for _, r := range []source.Ref{e.bambi, e.bluey, e.kidsLive} {
		expect(t, e.do("PUT", "/api/v1/items/"+r.String()+"/favorite", e.kid, nil), http.StatusNoContent, "")
	}
	// A favorite they had before the group's policy changed is hidden too.
	e.exec(`INSERT INTO favorites (profile_id, source_id, item_id, created_at) VALUES (?, ?, 'grim', 1)`, e.kidID, e.src)

	has := func(refs []string, r source.Ref) bool { return slices.Contains(refs, r.String()) }
	cont := e.homeRefs(e.kid, "continue_watching")
	if !has(cont, e.bambi) || !has(cont, e.blueyEp1) || has(cont, e.grim) || has(cont, e.darkEp1) {
		t.Errorf("kid continue watching %v", cont)
	}
	cont = e.homeRefs(e.adult, "continue_watching")
	if !has(cont, e.grim) || !has(cont, e.darkEp1) {
		t.Errorf("adult continue watching %v", cont)
	}
	favs := e.homeRefs(e.kid, "favorites")
	if !has(favs, e.bambi) || !has(favs, e.bluey) || has(favs, e.grim) {
		t.Errorf("kid favorites %v", favs)
	}
	if favs = e.homeRefs(e.adult, "favorites"); !has(favs, e.grim) || !has(favs, e.dark) {
		t.Errorf("adult favorites %v", favs)
	}
	// What a row lists, every row: only what the lists allow.
	blocked := []source.Ref{e.grim, e.teen, e.mystery, e.odd, e.dark, e.plain, e.darkEp1, e.newsLive}
	for _, r := range decode[Home](t, e.do("GET", "/api/v1/home", e.kid, nil)).Rows {
		for _, it := range r.Items {
			for _, b := range blocked {
				if it.Ref == b.String() {
					t.Errorf("kid's %s lists %s", r.ID, it.Title)
				}
			}
		}
	}
	for row, want := range map[string][]string{"recently_added": {"Bambi", "Shrek", "Bluey"}, "new_films": {"Bambi", "Shrek"},
		"new_series": {"Bluey"}, "on_now": {"Cartoon Channel"}} {
		var got []string
		for _, r := range decode[Home](t, e.do("GET", "/api/v1/home", e.kid, nil)).Rows {
			if r.ID == row {
				got = titles(itemsOf(r))
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("kid %s %v, want %v", row, got, want)
		}
	}
	if got := e.homeRefs(e.adult, "new_films"); len(got) != 6 {
		t.Errorf("adult new films %v", got)
	}
	// The landing page counts only what they can see.
	l := decode[Landing](t, e.do("GET", "/api/v1/library/landing?kind=movie", e.kid, nil))
	if len(l.Decades) != 1 || l.Decades[0].Count != 2 {
		t.Errorf("kid decades %+v", l.Decades)
	}
	if l = decode[Landing](t, e.do("GET", "/api/v1/library/landing?kind=movie", e.adult, nil)); len(l.Decades) != 1 || l.Decades[0].Count != 6 {
		t.Errorf("adult decades %+v", l.Decades)
	}
}

func TestKidsPlaybackTicket(t *testing.T) {
	e := newKidsEnv(t)
	play := func(r source.Ref, tok string) *http.Response {
		w := e.do("POST", "/api/v1/playback", tok, map[string]any{"item": r.String(), "start_ms": 0, "profile": "chrome"})
		return &http.Response{StatusCode: w.Code}
	}
	for _, r := range []source.Ref{e.grim, e.mystery, e.darkEp1, e.dark, e.newsLive} {
		if c := play(r, e.kid).StatusCode; c != http.StatusNotFound {
			t.Errorf("kid played %s: %d", r.Item, c)
		}
	}
	for _, r := range []source.Ref{e.grim, e.mystery, e.darkEp1} {
		for name, tok := range map[string]string{"root": e.root, "adult": e.adult} {
			if c := play(r, tok).StatusCode; c != http.StatusCreated {
				t.Errorf("%s played %s: %d", name, r.Item, c)
			}
		}
	}
	for _, r := range []source.Ref{e.bambi, e.blueyEp1} {
		if c := play(r, e.kid).StatusCode; c != http.StatusCreated {
			t.Errorf("kid played %s: %d", r.Item, c)
		}
	}
	// A ticket made before the policy tightened ends at the next check; an
	// adult's does not.
	tk := e.play(e.tiny, e.mystery, "chrome")
	adultTk := e.play(e.adult, e.grim, "chrome")
	e.svc.recheck(context.Background(), true)
	if e.svc.plays.get(tk.ID) == nil || e.svc.plays.get(adultTk.ID) == nil {
		t.Fatal("a ticket ended while still allowed")
	}
	e.exec(`UPDATE groups SET policy = ? WHERE id = ?`, `{"kids":{"max_age":0,"allow_unrated":false,"live_categories":["Kids TV"]}}`, e.tinyGroup)
	e.svc.recheck(context.Background(), true)
	if e.svc.plays.get(tk.ID) != nil {
		t.Error("tiny still plays a film their profile no longer allows")
	}
	if e.svc.plays.get(adultTk.ID) == nil {
		t.Error("an adult's ticket ended")
	}
}

func TestKidsLive(t *testing.T) {
	e := newKidsEnv(t)
	if got := e.channels(e.kid); !slices.Equal(got, []string{"Cartoon Channel"}) {
		t.Errorf("kid channels %v", got)
	}
	if got := e.channels(e.tiny); !slices.Equal(got, []string{"Cartoon Channel", "News Channel"}) {
		t.Errorf("tiny channels %v", got)
	}
	// Both groups: the categories they share.
	if got := e.channels(e.both); !slices.Equal(got, []string{"Cartoon Channel"}) {
		t.Errorf("both channels %v", got)
	}
	for _, tok := range []string{e.root, e.adult} {
		if got := e.channels(tok); len(got) != 2 {
			t.Errorf("channels %v", got)
		}
	}
	guide := func(tok string) []string {
		q := url.Values{"from": {strconv.FormatInt(time.Now().Unix(), 10)}, "to": {strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)}}
		w := e.do("GET", "/api/v1/guide?"+q.Encode(), tok, nil)
		expect(t, w, http.StatusOK, "")
		var out []string
		for _, c := range decode[Guide](t, w).Channels {
			out = append(out, c.Channel.Title)
		}
		return out
	}
	if got := guide(e.kid); !slices.Equal(got, []string{"Cartoon Channel"}) {
		t.Errorf("kid guide %v", got)
	}
	if got := guide(e.adult); len(got) != 2 {
		t.Errorf("adult guide %v", got)
	}
	now := func(r source.Ref) string { return "/api/v1/channels/" + r.String() + "/now" }
	expect(t, e.do("GET", now(e.newsLive), e.kid, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("GET", now(e.newsLive), e.adult, nil), http.StatusOK, "")
	expect(t, e.do("GET", now(e.kidsLive), e.kid, nil), http.StatusOK, "")
	// Categories: only the allowed ones, matched without regard to case.
	cats := func(tok string) []string {
		var out []string
		for _, c := range decode[CategoryList](t, e.do("GET", "/api/v1/categories?kind=channel", tok, nil)).Categories {
			out = append(out, c.Name)
		}
		return out
	}
	if got := cats(e.kid); !slices.Equal(got, []string{"Kids TV"}) {
		t.Errorf("kid categories %v", got)
	}
	if got := cats(e.tiny); !slices.Equal(got, []string{"Kids TV", "News"}) {
		t.Errorf("tiny categories %v", got)
	}
	if got := cats(e.adult); len(got) != 2 {
		t.Errorf("adult categories %v", got)
	}
	// No categories listed: no live TV at all.
	e.exec(`UPDATE groups SET policy = ? WHERE id = ?`, `{"kids":{"max_age":10,"allow_unrated":false}}`, e.kidsGroup)
	if got := e.channels(e.kid); len(got) != 0 {
		t.Errorf("kid channels with no categories %v", got)
	}
	if got := decode[Home](t, e.do("GET", "/api/v1/home", e.kid, nil)); len(got.Rows) == 0 {
		t.Error("no home")
	}
	expect(t, e.do("GET", now(e.kidsLive), e.kid, nil), http.StatusNotFound, "not_found")
}

func TestKidsMeAndDefaultPolicy(t *testing.T) {
	e := newKidsEnv(t)
	kids := func(tok string) bool {
		w := e.do("GET", "/api/v1/me", tok, nil)
		expect(t, w, http.StatusOK, "")
		return strings.Contains(w.Body.String(), `"kids":true`)
	}
	if !kids(e.kid) || !kids(e.tiny) || !kids(e.both) || kids(e.adult) || kids(e.root) {
		t.Fatal("me.kids")
	}
	// The default policy's profile is for users in no group that sets one;
	// admins are never restricted, groups that set one are.
	expect(t, e.do("PUT", "/api/v1/admin/settings/default-policy", e.root, map[string]any{"policy": map[string]any{
		"sources": []string{"*"}, "kids": map[string]any{"max_age": 7, "allow_unrated": false, "live_categories": []string{}}}}), http.StatusOK, "")
	if !kids(e.adult) || kids(e.root) {
		t.Fatal("default policy's kids")
	}
	if got := e.films(e.adult); !slices.Equal(got, []string{"Bambi"}) {
		t.Errorf("adult under a kids default %v", got)
	}
	if got := e.films(e.kid); !slices.Equal(got, []string{"Bambi", "Shrek"}) {
		t.Errorf("kid under a kids default %v", got)
	}
	if got := e.films(e.root); len(got) != 6 {
		t.Errorf("admin under a kids default %v", got)
	}
}

func TestKidsPolicyValidation(t *testing.T) {
	e := newKidsEnv(t)
	post := func(kids any) int {
		return e.do("POST", "/api/v1/admin/groups", e.root, map[string]any{"name": "g" + strconv.Itoa(int(time.Now().UnixNano()%1e9)),
			"policy": map[string]any{"kids": kids}}).Code
	}
	for name, kids := range map[string]any{
		"negative age":  map[string]any{"max_age": -1},
		"over 18":       map[string]any{"max_age": 19},
		"empty name":    map[string]any{"max_age": 7, "live_categories": []string{" "}},
		"unknown field": map[string]any{"max_age": 7, "bogus": true},
		"long name":     map[string]any{"max_age": 7, "live_categories": []string{strings.Repeat("x", 300)}},
		"not a number":  map[string]any{"max_age": "seven"},
	} {
		if c := post(kids); c != http.StatusBadRequest {
			t.Errorf("%s: %d", name, c)
		}
	}
	for _, kids := range []any{
		map[string]any{"max_age": 0}, map[string]any{"max_age": 18, "allow_unrated": true, "live_categories": []string{"A", "a", " B "}},
	} {
		if c := post(kids); c != http.StatusCreated {
			t.Errorf("%v: %d", kids, c)
		}
	}
	// Names are trimmed and listed once; an absent list is stored as [].
	w := e.do("POST", "/api/v1/admin/groups", e.root, map[string]any{"name": "norm", "policy": map[string]any{"kids": map[string]any{
		"max_age": 12, "live_categories": []string{"A", "a", " B "}}}})
	expect(t, w, http.StatusCreated, "")
	if p := decode[Group](t, w).Policy; p.Kids == nil || p.Kids.MaxAge != 12 || !slices.Equal(p.Kids.LiveCategories, []string{"A", "B"}) {
		t.Errorf("stored %+v", p.Kids)
	}
	w = e.do("POST", "/api/v1/admin/groups", e.root, map[string]any{"name": "bare", "policy": map[string]any{"kids": map[string]any{"max_age": 7}}})
	expect(t, w, http.StatusCreated, "")
	if !strings.Contains(w.Body.String(), `"live_categories":[]`) {
		t.Errorf("bare kids policy %s", w.Body.String())
	}
	expect(t, e.do("PUT", "/api/v1/admin/settings/default-policy", e.root, map[string]any{"policy": map[string]any{
		"kids": map[string]any{"max_age": 30}}}), http.StatusBadRequest, "bad_request")
}

// Today's pick fills out with what a streaming source offers: a kids
// profile gets those it rates for them, and those it doesn't rate only
// when it allows unrated ones.
func TestKidsDiscover(t *testing.T) {
	e := newPickEnv(t)
	t.Cleanup(func() { today = time.Now })
	themes := pickThemes()
	i := slices.IndexFunc(themes, func(th pickTheme) bool { return th.title == "A 90s classic" })
	today = func() time.Time { return dayFor(t, i) }
	fakeMu.Lock()
	lib := fakeData["picklib"][""]
	for n := range lib.Items {
		if strings.HasPrefix(lib.Items[n].ID, "classic") {
			lib.Items[n].ContentRating = "PG"
		}
	}
	fakeData["picklib"][""] = lib
	fakeMu.Unlock()
	var offered []source.Item
	for n, rating := range []string{"PG", "PG", "R", "R", "", ""} {
		it := streamed("s9"+strconv.Itoa(n), 1990+n, 7.5, "Comedy")
		it.ContentRating = rating
		offered = append(offered, it)
	}
	e.addDiscover("kidaio", offered)
	group := func(name string, kids map[string]any, user string) string {
		w := e.do("POST", "/api/v1/admin/groups", e.root, map[string]any{"name": name, "policy": map[string]any{"kids": kids}})
		expect(t, w, http.StatusCreated, "")
		uid, tok := e.user(name+"-user", false)
		expect(t, e.do("PUT", "/api/v1/admin/groups/"+decode[Group](t, w).ID+"/members/"+uid, e.root, nil), http.StatusOK, "")
		return tok
	}
	strict := group("strict", map[string]any{"max_age": 10, "allow_unrated": false}, "")
	lax := group("lax", map[string]any{"max_age": 10, "allow_unrated": true}, "")
	pickTitles := func(tok string) []string {
		row, _ := e.pick(tok)
		got := titles(itemsOf(row))
		slices.Sort(got)
		return got
	}
	has := func(got []string, ids ...string) bool {
		for _, id := range ids {
			if !slices.Contains(got, id) {
				return false
			}
		}
		return true
	}
	adult := pickTitles(e.ann)
	if !has(adult, "s92", "s93", "s94", "s90") {
		t.Errorf("adult's pick %v", adult)
	}
	if got := pickTitles(strict); !has(got, "s90", "s91", "classic1") || has(got, "s92", "s93", "s94", "s95") {
		t.Errorf("strict kid's pick %v", got)
	}
	if got := pickTitles(lax); !has(got, "s90", "s91", "s94", "s95") || has(got, "s92", "s93") {
		t.Errorf("lax kid's pick %v", got)
	}
}

// The episode after an allowed one is shown only if its own rating is
// allowed too: its title, overview and image are not the profile's to see.
func TestKidsNextUpRatedEpisode(t *testing.T) {
	e := newKidsEnv(t)
	fakeMu.Lock()
	fakeEpisodes["bluey"] = []source.Item{
		{ID: "bluey/s1/e1", Kind: source.KindEpisode, Title: "Pilot", Number: 1, ParentID: "bluey/s1"},
		{ID: "bluey/s1/e2", Kind: source.KindEpisode, Title: "Second", Number: 2, ParentID: "bluey/s1", ContentRating: "TV-MA"},
	}
	fakeMu.Unlock()
	t.Cleanup(func() { fakeMu.Lock(); delete(fakeEpisodes, "bluey"); fakeMu.Unlock() })
	w := e.do("GET", "/api/v1/items/"+e.blueyEp1.String()+"/next", e.kid, nil)
	expect(t, w, http.StatusOK, "")
	if n := decode[NextEpisode](t, w); n.Item != nil {
		t.Errorf("kid's next is a TV-MA episode: %+v", n.Item)
	}
	w = e.do("GET", "/api/v1/items/"+e.blueyEp1.String()+"/next", e.adult, nil)
	if n := decode[NextEpisode](t, w); n.Item == nil || n.Item.Ref != e.blueyEp2.String() {
		t.Errorf("adult's next %+v", n)
	}
}
