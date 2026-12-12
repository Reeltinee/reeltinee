package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

func TestAuthz(t *testing.T) {
	e := newEnv(t)
	_, user := e.user("ann", false)
	_, admin := e.user("root", true)
	for _, path := range []string{"/api/v1/movies", "/api/v1/search?q=x", "/api/v1/admin/sources", "/api/v1/admin/groups"} {
		expect(t, e.do("GET", path, "", nil), http.StatusUnauthorized, "")
	}
	for _, r := range []struct{ method, path string }{
		{"GET", "/api/v1/admin/sources"},
		{"POST", "/api/v1/admin/sources"},
		{"GET", "/api/v1/admin/groups"},
		{"PUT", "/api/v1/admin/settings/default-policy"},
		{"PUT", "/api/v1/admin/sources/x/accounts/y"},
	} {
		expect(t, e.do(r.method, r.path, user, "{}"), http.StatusForbidden, "forbidden")
	}
	expect(t, e.do("GET", "/api/v1/movies", user, nil), http.StatusOK, "")
	expect(t, e.do("GET", "/api/v1/admin/sources", admin, nil), http.StatusOK, "")

	// Admin through a group's policy.
	gid := decode[Group](t, e.do("POST", "/api/v1/admin/groups", admin,
		map[string]any{"name": "ops", "policy": map[string]any{"admin": true}})).ID
	uid, bob := e.user("bob", false)
	expect(t, e.do("GET", "/api/v1/admin/sources", bob, nil), http.StatusForbidden, "forbidden")
	expect(t, e.do("PUT", "/api/v1/admin/groups/"+gid+"/members/"+uid, admin, nil), http.StatusOK, "")
	expect(t, e.do("GET", "/api/v1/admin/sources", bob, nil), http.StatusOK, "")
}

func TestSourceCRUDAndSecrets(t *testing.T) {
	e := newEnv(t)
	_, admin := e.user("root", true)

	// Validation.
	expect(t, e.do("POST", "/api/v1/admin/sources", admin, map[string]any{"kind": "nope", "name": "x", "config": map[string]any{}}),
		http.StatusBadRequest, "bad_request")
	expect(t, e.do("POST", "/api/v1/admin/sources", admin, map[string]any{"kind": "fake", "name": "x", "config": map[string]any{}}),
		http.StatusBadRequest, "bad_request") // the adapter wants a url
	expect(t, e.do("POST", "/api/v1/admin/sources", admin, map[string]any{"kind": "fake", "name": "x", "config": map[string]any{"url": "http://127.0.0.1/"}}),
		http.StatusBadRequest, "bad_request") // loopback
	expect(t, e.do("POST", "/api/v1/admin/sources", admin, map[string]any{"kind": "fake", "name": "x", "config": map[string]any{"url": "file:///etc/passwd"}}),
		http.StatusBadRequest, "bad_request")
	expect(t, e.do("POST", "/api/v1/admin/sources", admin, map[string]any{"kind": "fake", "name": "x", "bogus": 1}),
		http.StatusBadRequest, "bad_request")
	expect(t, e.do("POST", "/api/v1/admin/sources", admin, map[string]any{"kind": "fake", "name": "x",
		"config": map[string]any{"url": "http://192.0.2.1/", "password": Redacted}}), http.StatusBadRequest, "bad_request")
	w := e.do("POST", "/api/v1/admin/sources", admin, map[string]any{"kind": "fake", "name": "tuner",
		"config": map[string]any{"url": "http://127.0.0.1:5004/lineup"}, "allow_hosts": []string{"127.0.0.1"}})
	expect(t, w, http.StatusCreated, "")

	const pw, tok = "hunter2-pw", "tok-abc123"
	w = e.do("POST", "/api/v1/admin/sources", admin, map[string]any{"kind": "fake", "name": "iptv",
		"config": map[string]any{"url": "http://user:" + pw + "@192.0.2.1/get.php?username=u&password=" + tok, "password": pw, "username": "u"}})
	expect(t, w, http.StatusCreated, "")
	assertNoSecrets(t, w.Body.String(), pw, tok)
	src := decode[Source](t, w)
	if src.Config["password"] != Redacted || !slices.Equal(src.SecretsSet, []string{"password", "url"}) || src.Config["username"] != "u" {
		t.Fatalf("config %v, secrets %v", src.Config, src.SecretsSet)
	}
	redURL := src.Config["url"].(string)
	if !strings.Contains(redURL, "192.0.2.1/get.php") || !strings.Contains(redURL, "password="+url.QueryEscape(Redacted)) && !strings.Contains(redURL, "password="+Redacted) {
		t.Fatalf("redacted url %q", redURL)
	}
	if src.Status == nil || !src.Status.Loaded || src.Status.Identity != "shared" {
		t.Fatalf("status %+v", src.Status)
	}

	stored := func() string {
		var c string
		e.st.R.QueryRow(`SELECT config FROM sources WHERE id = ?`, src.ID).Scan(&c)
		return c
	}
	// Update leaving the secret out, sending the redacted URL back: both kept.
	w = e.do("PATCH", "/api/v1/admin/sources/"+src.ID, admin, map[string]any{"name": "IPTV", "config": map[string]any{"url": redURL, "username": "v"}})
	expect(t, w, http.StatusOK, "")
	assertNoSecrets(t, w.Body.String(), pw, tok)
	if c := stored(); !strings.Contains(c, `"password":"`+pw+`"`) || !strings.Contains(c, tok) || !strings.Contains(c, `"username":"v"`) {
		t.Fatalf("stored config %s", c)
	}
	// The placeholder keeps it too; a new value replaces it.
	expect(t, e.do("PATCH", "/api/v1/admin/sources/"+src.ID, admin, map[string]any{"config": map[string]any{"url": redURL, "password": Redacted}}), http.StatusOK, "")
	if !strings.Contains(stored(), pw) {
		t.Fatal("placeholder replaced the password")
	}
	expect(t, e.do("PATCH", "/api/v1/admin/sources/"+src.ID, admin, map[string]any{"config": map[string]any{"url": "http://192.0.2.2/x", "password": "new-pw"}}), http.StatusOK, "")
	if c := stored(); strings.Contains(c, pw) || !strings.Contains(c, "new-pw") || strings.Contains(c, tok) {
		t.Fatalf("stored config %s", c)
	}
	// A URL edited around the placeholder is refused, not stored.
	expect(t, e.do("PATCH", "/api/v1/admin/sources/"+src.ID, admin, map[string]any{"config": map[string]any{"url": "http://192.0.2.2/x?token=" + Redacted}}),
		http.StatusBadRequest, "bad_request")
	expect(t, e.do("PATCH", "/api/v1/admin/sources/"+src.ID, admin, map[string]any{"kind": "m3u"}), http.StatusBadRequest, "bad_request")

	// List, order, enable and disable, refresh, runs.
	list := decode[SourceList](t, e.do("GET", "/api/v1/admin/sources", admin, nil))
	if len(list.Sources) != 2 || list.Sources[0].Name != "tuner" || list.Sources[1].Name != "IPTV" {
		t.Fatalf("sources %+v", list.Sources)
	}
	assertNoSecrets(t, e.do("GET", "/api/v1/admin/sources", admin, nil).Body.String(), pw, "new-pw")
	tuner := list.Sources[0].ID
	expect(t, e.do("PUT", "/api/v1/admin/sources/order", admin, map[string]any{"ids": []string{src.ID}}), http.StatusBadRequest, "bad_request")
	w = e.do("PUT", "/api/v1/admin/sources/order", admin, map[string]any{"ids": []string{src.ID, tuner}})
	expect(t, w, http.StatusOK, "")
	if l := decode[SourceList](t, w); l.Sources[0].ID != src.ID {
		t.Fatalf("order %+v", l.Sources)
	}
	setCatalog("IPTV", "", movies(3, "a"))
	expect(t, e.do("POST", "/api/v1/admin/sources/"+src.ID+"/refresh", admin, nil), http.StatusAccepted, "")
	e.index()
	runs := decode[RunList](t, e.do("GET", "/api/v1/admin/sources/"+src.ID+"/runs", admin, nil))
	if len(runs.Runs) != 1 || !runs.Runs[0].OK || runs.Runs[0].Items != 3 {
		t.Fatalf("runs %+v", runs)
	}
	w = e.do("POST", "/api/v1/admin/sources/"+src.ID+"/disable", admin, nil)
	expect(t, w, http.StatusOK, "")
	if decode[Source](t, w).Enabled || e.svc.reg.get(src.ID) != nil {
		t.Fatal("still enabled")
	}
	if n := countRows(t, e, `SELECT count(*) FROM catalog_items WHERE source_id = ?`, src.ID); n != 0 {
		t.Fatalf("%d items indexed after disable", n)
	}
	expect(t, e.do("POST", "/api/v1/admin/sources/"+src.ID+"/refresh", admin, nil), http.StatusConflict, "not_loaded")
	expect(t, e.do("POST", "/api/v1/admin/sources/"+src.ID+"/enable", admin, nil), http.StatusOK, "")
	e.index()
	expect(t, e.do("DELETE", "/api/v1/admin/sources/"+src.ID, admin, nil), http.StatusNoContent, "")
	expect(t, e.do("GET", "/api/v1/admin/sources/"+src.ID, admin, nil), http.StatusNotFound, "not_found")
	if n := countRows(t, e, `SELECT count(*) FROM catalog_views WHERE source_id = ?`, src.ID); n != 0 {
		t.Fatal("index kept after delete")
	}
	assertNoSecrets(t, e.logs.String(), pw, "new-pw", tok)
}

func assertNoSecrets(t *testing.T, s string, secrets ...string) {
	t.Helper()
	for _, x := range secrets {
		if strings.Contains(s, x) {
			t.Fatalf("secret %q leaked in %s", x, s)
		}
	}
}

func countRows(t *testing.T, e *env, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.st.R.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// scopeEnv has shared sources A and B, per-user source J, and users:
// kid (group "kids": sources [A]), adult (no group), root (admin).
type scopeEnv struct {
	*env
	a, b, j                string
	root, kid, adult       string
	kidID, adultID, rootID string
}

func newScopeEnv(t *testing.T) *scopeEnv {
	e := &scopeEnv{env: newEnv(t)}
	e.rootID, e.root = e.user("root", true)
	e.kidID, e.kid = e.user("kid", false)
	e.adultID, e.adult = e.user("adult", false)
	setCatalog("A", "", movies(3, "a"))
	setCatalog("B", "", movies(3, "b"))
	setCatalog("J", "acct-adult", movies(2, "jadult"))
	setCatalog("J", "acct-root", movies(1, "jroot"))
	e.a = e.source(e.root, "fake", "A", map[string]any{"url": "http://192.0.2.1/a"})
	e.b = e.source(e.root, "fake", "B", map[string]any{"url": "http://192.0.2.1/b"})
	e.j = e.source(e.root, "fakeuser", "J", map[string]any{"url": "http://192.0.2.1/j", "api_key": "jkey"})
	g := e.do("POST", "/api/v1/admin/groups", e.root, map[string]any{"name": "kids", "policy": map[string]any{"sources": []string{e.a}}})
	expect(t, g, http.StatusCreated, "")
	expect(t, e.do("PUT", "/api/v1/admin/groups/"+decode[Group](t, g).ID+"/members/"+e.kidID, e.root, nil), http.StatusOK, "")
	expect(t, e.do("PUT", "/api/v1/admin/sources/"+e.j+"/accounts/"+e.adultID, e.root, map[string]any{"account_id": "acct-adult"}), http.StatusOK, "")
	expect(t, e.do("PUT", "/api/v1/admin/sources/"+e.j+"/accounts/"+e.rootID, e.root, map[string]any{"account_id": "acct-root"}), http.StatusOK, "")
	e.index()
	return e
}

func (e *scopeEnv) movieTitles(token string) []string {
	e.t.Helper()
	w := e.do("GET", "/api/v1/movies", token, nil)
	expect(e.t, w, http.StatusOK, "")
	return titles(decode[Page](e.t, w).Items)
}

func TestScoping(t *testing.T) {
	e := newScopeEnv(t)
	kid := e.movieTitles(e.kid)
	if !slices.Equal(kid, []string{"a film 000", "a film 001", "a film 002"}) {
		t.Fatalf("kid sees %v", kid)
	}
	adult := e.movieTitles(e.adult)
	if len(adult) != 8 || !slices.Contains(adult, "jadult film 000") || slices.Contains(adult, "jroot film 000") {
		t.Fatalf("adult sees %v", adult)
	}
	root := e.movieTitles(e.root)
	if len(root) != 7 || !slices.Contains(root, "jroot film 000") || slices.Contains(root, "jadult film 000") {
		t.Fatalf("root sees %v", root)
	}

	// A hidden source's item, category and image are 404, never 403.
	bItem := source.Ref{Source: e.b, Item: "b-m000"}.String()
	expect(t, e.do("GET", "/api/v1/items/"+bItem, e.kid, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("GET", "/api/v1/items/"+bItem, e.adult, nil), http.StatusOK, "")
	jItem := source.Ref{Source: e.j, Item: "jadult-m000"}.String()
	expect(t, e.do("GET", "/api/v1/items/"+jItem, e.kid, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("GET", "/api/v1/items/"+jItem, e.root, nil), http.StatusNotFound, "not_found") // not in root's account
	expect(t, e.do("GET", "/api/v1/items/"+jItem, e.adult, nil), http.StatusOK, "")
	expect(t, e.do("GET", "/api/v1/items/garbage", e.adult, nil), http.StatusNotFound, "not_found")
	w := e.do("GET", "/api/v1/movies?category="+source.Ref{Source: e.b, Item: "c1"}.String(), e.kid, nil)
	if len(decode[Page](t, w).Items) != 0 {
		t.Fatal("kid listed a hidden category")
	}
	cats := decode[CategoryList](t, e.do("GET", "/api/v1/categories?kind=movie", e.kid, nil))
	if len(cats.Categories) != 1 || cats.Categories[0].Source.ID != e.a {
		t.Fatalf("kid categories %+v", cats)
	}
	w = e.do("GET", "/api/v1/movies?category="+cats.Categories[0].ID, e.kid, nil)
	if len(decode[Page](t, w).Items) != 3 {
		t.Fatalf("category list %s", w.Body.String())
	}
	sr := decode[Items](t, e.do("GET", "/api/v1/search?q=film", e.kid, nil))
	for _, it := range sr.Items {
		if it.Source.ID != e.a {
			t.Fatalf("kid search found %+v", it)
		}
	}
	if len(sr.Items) != 3 {
		t.Fatalf("kid search %v", titles(sr.Items))
	}

	// Responses carry refs and image paths, never upstream URLs.
	body := e.do("GET", "/api/v1/movies", e.adult, nil).Body.String()
	assertNoSecrets(t, body, "192.0.2.1", "s3cret", "jkey")
	adultPage := decode[Page](t, e.do("GET", "/api/v1/movies?sort=title", e.adult, nil))
	var bImage string
	for _, it := range adultPage.Items {
		if it.Source.ID == e.b {
			bImage = it.Image
		}
	}
	if !strings.HasPrefix(bImage, "/api/v1/images/") {
		t.Fatalf("image %q", bImage)
	}
	expect(t, e.do("GET", bImage, e.kid, nil), http.StatusNotFound, "not_found")

	// Default policy: nothing for users in no group that sets sources.
	expect(t, e.do("PUT", "/api/v1/admin/settings/default-policy", e.root, map[string]any{"policy": map[string]any{"sources": []string{}}}), http.StatusOK, "")
	if got := e.movieTitles(e.adult); len(got) != 0 {
		t.Fatalf("adult sees %v under an empty default", got)
	}
	if got := e.movieTitles(e.kid); len(got) != 3 {
		t.Fatalf("kid sees %v", got)
	}
	if got := e.movieTitles(e.root); len(got) != 7 {
		t.Fatalf("admin sees %v", got)
	}
	expect(t, e.do("PUT", "/api/v1/admin/settings/default-policy", e.root, map[string]any{"policy": map[string]any{"admin": true}}), http.StatusBadRequest, "bad_request")

	// Disabling a source hides it at once.
	expect(t, e.do("POST", "/api/v1/admin/sources/"+e.a+"/disable", e.root, nil), http.StatusOK, "")
	if got := e.movieTitles(e.kid); len(got) != 0 {
		t.Fatalf("kid sees %v of a disabled source", got)
	}
}

func TestDetailAndSeries(t *testing.T) {
	e := newScopeEnv(t)
	fakeMu.Lock()
	fakeExtras["jadult-m001"] = source.Detail{People: []source.Person{
		{Name: "Al Pacino", Role: "Vincent Hanna", Kind: "actor",
			Image: "http://192.0.2.1/people/al.jpg?token=s3cret"},
		{Name: "Michael Mann", Kind: "director",
			Image: "http://192.0.2.1/people/mm.jpg?token=s3cret"},
	}}
	fakeMu.Unlock()
	t.Cleanup(func() {
		fakeMu.Lock()
		delete(fakeExtras, "jadult-m001")
		fakeMu.Unlock()
	})
	jRef := source.Ref{Source: e.j, Item: "jadult-m001"}.String()
	w := e.do("GET", "/api/v1/items/"+jRef, e.adult, nil)
	expect(t, w, http.StatusOK, "")
	d := decode[Detail](t, w)
	if d.Overview != "about jadult film 001" || d.RuntimeSeconds != 5400 || d.Partial || d.Ref != jRef ||
		!strings.HasPrefix(d.Backdrop, "/api/v1/images/") || d.Category == "" ||
		!strings.HasPrefix(d.Logo, "/api/v1/images/") || d.Logo == d.Backdrop ||
		d.Network != "HBO" || d.SeasonCount != 5 || d.EndYear != 2008 {
		t.Fatalf("detail %+v", d)
	}
	if len(d.People) != 2 ||
		d.People[0].Name != "Al Pacino" || d.People[0].Role != "Vincent Hanna" || d.People[0].Kind != "actor" ||
		!strings.HasPrefix(d.People[0].Image, "/api/v1/images/") ||
		d.People[1].Name != "Michael Mann" || d.People[1].Role != "" || d.People[1].Kind != "director" ||
		!strings.HasPrefix(d.People[1].Image, "/api/v1/images/") {
		t.Fatalf("people %+v", d.People)
	}
	assertNoSecrets(t, w.Body.String(), "192.0.2.1", "s3cret")
	fakeMu.Lock()
	viewers := slices.Clone(fakeViewers["J"])
	fakeMu.Unlock()
	if len(viewers) == 0 || viewers[len(viewers)-1] != (source.Viewer{UserID: e.adultID, Account: "acct-adult"}) {
		t.Fatalf("viewers %+v", viewers)
	}

	w = e.do("GET", "/api/v1/series/"+jRef+"/seasons", e.adult, nil)
	expect(t, w, http.StatusOK, "")
	seasons := decode[Items](t, w).Items
	if len(seasons) != 1 || seasons[0].Kind != "season" || seasons[0].Parent != jRef {
		t.Fatalf("seasons %+v", seasons)
	}
	w = e.do("GET", "/api/v1/series/"+jRef+"/seasons/"+seasons[0].Ref+"/episodes", e.adult, nil)
	expect(t, w, http.StatusOK, "")
	if eps := decode[Items](t, w).Items; len(eps) != 2 || eps[0].Title != "Pilot" {
		t.Fatalf("episodes %+v", eps)
	}
	expect(t, e.do("GET", "/api/v1/series/"+jRef+"/seasons", e.kid, nil), http.StatusNotFound, "not_found")
	other := source.Ref{Source: e.a, Item: "x"}.String()
	expect(t, e.do("GET", "/api/v1/series/"+jRef+"/seasons/"+other+"/episodes", e.adult, nil), http.StatusNotFound, "not_found")

	// A source that is down: the index's copy, marked partial; and the
	// adapter's error text (with its credentials) stays out of responses and logs.
	fakeMu.Lock()
	fakeDown["A"] = true
	fakeMu.Unlock()
	t.Cleanup(func() { fakeMu.Lock(); delete(fakeDown, "A"); fakeMu.Unlock() })
	w = e.do("GET", "/api/v1/items/"+source.Ref{Source: e.a, Item: "a-m000"}.String(), e.kid, nil)
	expect(t, w, http.StatusOK, "")
	if d := decode[Detail](t, w); !d.Partial || d.Title != "a film 000" {
		t.Fatalf("partial %+v", d)
	}
	expect(t, e.do("GET", "/api/v1/items/"+source.Ref{Source: e.a, Item: "unindexed"}.String(), e.kid, nil), http.StatusBadGateway, "source_unavailable")
	assertNoSecrets(t, e.logs.String(), "s3cret", ":pw@")
}

func TestDetailFavorite(t *testing.T) {
	e := newScopeEnv(t)
	path := "/api/v1/items/" + source.Ref{Source: e.a, Item: "a-m000"}.String()
	if d := decode[Detail](t, e.do("GET", path, e.kid, nil)); d.Favorite {
		t.Fatalf("favorite before setting it: %+v", d)
	}
	expect(t, e.do("PUT", path+"/favorite", e.kid, nil), http.StatusNoContent, "")
	w := e.do("GET", path, e.kid, nil)
	expect(t, w, http.StatusOK, "")
	if d := decode[Detail](t, w); !d.Favorite || !strings.Contains(w.Body.String(), `"favorite":true`) {
		t.Fatalf("favorite not in detail: %s", w.Body.String())
	}
}

// A shared source keeps no watch state: the details read Reeltinee's,
// which playback and Mark played write, so they agree with Continue
// watching and a played mark sticks.
func TestDetailProgressSharedSource(t *testing.T) {
	e := newScopeEnv(t)
	ctx := context.Background()
	ref := source.Ref{Source: e.a, Item: "a-m001"}
	path := "/api/v1/items/" + ref.String()
	a, err := e.svc.accessFor(ctx, e.kidID, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.watch.Put(ctx, a.profileID, ref, source.Position{At: 12 * time.Minute, Duration: 90 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	if d := decode[Detail](t, e.do("GET", path, e.kid, nil)); d.ResumeSeconds != 720 || d.Played {
		t.Fatalf("resume not in detail: %+v", d)
	}
	expect(t, e.do("PUT", path+"/played", e.kid, nil), http.StatusNoContent, "")
	if d := decode[Detail](t, e.do("GET", path, e.kid, nil)); !d.Played || d.ResumeSeconds != 0 {
		t.Fatalf("played mark didn't stick: %+v", d)
	}
	// While the source is down the index's copy still carries the mark.
	fakeMu.Lock()
	fakeDown["A"] = true
	fakeMu.Unlock()
	t.Cleanup(func() { fakeMu.Lock(); delete(fakeDown, "A"); fakeMu.Unlock() })
	if d := decode[Detail](t, e.do("GET", path, e.kid, nil)); !d.Partial || !d.Played {
		t.Fatalf("partial detail lost the mark: %+v", d)
	}
	fakeMu.Lock()
	delete(fakeDown, "A")
	fakeMu.Unlock()
	expect(t, e.do("DELETE", path+"/played", e.kid, nil), http.StatusNoContent, "")
	if d := decode[Detail](t, e.do("GET", path, e.kid, nil)); d.Played {
		t.Fatalf("unplayed mark didn't stick: %+v", d)
	}
	// Another profile's progress isn't this one's.
	if d := decode[Detail](t, e.do("GET", path, e.adult, nil)); d.Played || d.ResumeSeconds != 0 {
		t.Fatalf("adult sees the kid's state: %+v", d)
	}
}

func TestPaging(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	setCatalog("Big", "", movies(120, "big"))
	e.source(root, "fake", "Big", map[string]any{"url": "http://192.0.2.1/big"})
	e.index()
	for _, srt := range []string{"title", "added", "year", "rating"} {
		var got []string
		cursor := ""
		pages := 0
		for {
			w := e.do("GET", "/api/v1/movies?limit=50&sort="+srt+"&cursor="+cursor, root, nil)
			expect(t, w, http.StatusOK, "")
			p := decode[Page](t, w)
			got = append(got, titles(p.Items)...)
			pages++
			if p.Next == "" {
				break
			}
			cursor = p.Next
		}
		slices.Sort(got)
		if pages != 3 || len(slices.Compact(got)) != 120 {
			t.Fatalf("sort %s: %d pages, %d distinct of %d", srt, pages, len(slices.Compact(got)), len(got))
		}
	}
	expect(t, e.do("GET", "/api/v1/movies?cursor=nope", root, nil), http.StatusBadRequest, "bad_cursor")
	p := decode[Page](t, e.do("GET", "/api/v1/movies?limit=10&sort=title", root, nil))
	expect(t, e.do("GET", "/api/v1/movies?sort=year&cursor="+p.Next, root, nil), http.StatusBadRequest, "bad_cursor")
	expect(t, e.do("GET", "/api/v1/movies?sort=size", root, nil), http.StatusBadRequest, "bad_request")
	expect(t, e.do("GET", "/api/v1/movies?limit=501", root, nil), http.StatusBadRequest, "bad_request")
	expect(t, e.do("GET", "/api/v1/search?q=", root, nil), http.StatusBadRequest, "bad_request")
	expect(t, e.do("GET", "/api/v1/search?q=big&kinds=book", root, nil), http.StatusBadRequest, "bad_request")
	if got := decode[Items](t, e.do("GET", "/api/v1/search?q=big+film+01&limit=5", root, nil)).Items; len(got) != 5 {
		t.Fatalf("search %v", titles(got))
	}
}

func TestGroupsAndAccounts(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	uid, _ := e.user("ann", false)
	a := e.source(root, "fake", "A", map[string]any{"url": "http://192.0.2.1/a"})

	w := e.do("POST", "/api/v1/admin/groups", root, map[string]any{"name": "Friends", "oidc_group": "friends",
		"policy": map[string]any{"sources": []string{a, a}, "prefer": []string{"fakeuser"}}})
	expect(t, w, http.StatusCreated, "")
	g := decode[Group](t, w)
	if g.OIDCGroup == nil || *g.OIDCGroup != "friends" || len(*g.Policy.Sources) != 1 || g.Policy.Prefer[0] != "fakeuser" {
		t.Fatalf("group %+v", g)
	}
	expect(t, e.do("POST", "/api/v1/admin/groups", root, map[string]any{"name": "friends"}), http.StatusConflict, "conflict")
	expect(t, e.do("POST", "/api/v1/admin/groups", root, map[string]any{"name": "x", "policy": map[string]any{"sources": []string{"nope"}}}), http.StatusBadRequest, "bad_request")
	expect(t, e.do("POST", "/api/v1/admin/groups", root, map[string]any{"name": "x", "policy": map[string]any{"streams": 2}}), http.StatusBadRequest, "bad_request")
	expect(t, e.do("POST", "/api/v1/admin/groups", root, map[string]any{"name": "x", "policy": map[string]any{"prefer": []string{"no-such-kind"}}}), http.StatusBadRequest, "bad_request")
	expect(t, e.do("PUT", "/api/v1/admin/groups/"+g.ID+"/members/nobody", root, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("PUT", "/api/v1/admin/groups/nogroup/members/"+uid, root, nil), http.StatusNotFound, "not_found")
	w = e.do("PUT", "/api/v1/admin/groups/"+g.ID+"/members/"+uid, root, nil)
	expect(t, w, http.StatusOK, "")
	if m := decode[Group](t, w).Members; len(m) != 1 || m[0].Username != "ann" {
		t.Fatalf("members %+v", m)
	}
	w = e.do("PATCH", "/api/v1/admin/groups/"+g.ID, root, map[string]any{"oidc_group": "", "name": "Pals"})
	expect(t, w, http.StatusOK, "")
	if g2 := decode[Group](t, w); g2.OIDCGroup != nil || g2.Name != "Pals" || len(*g2.Policy.Sources) != 1 {
		t.Fatalf("patched %+v", g2)
	}
	if gl := decode[GroupList](t, e.do("GET", "/api/v1/admin/groups", root, nil)); len(gl.Groups) != 1 {
		t.Fatalf("groups %+v", gl)
	}
	expect(t, e.do("DELETE", "/api/v1/admin/groups/"+g.ID+"/members/"+uid, root, nil), http.StatusNoContent, "")
	expect(t, e.do("DELETE", "/api/v1/admin/groups/"+g.ID+"/members/"+uid, root, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("DELETE", "/api/v1/admin/groups/"+g.ID, root, nil), http.StatusNoContent, "")
	expect(t, e.do("GET", "/api/v1/admin/groups/"+g.ID, root, nil), http.StatusNotFound, "not_found")

	// Accounts: only on per-user sources.
	expect(t, e.do("PUT", "/api/v1/admin/sources/"+a+"/accounts/"+uid, root, map[string]any{"account_id": "x"}), http.StatusConflict, "not_per_user")
	j := e.source(root, "fakeuser", "J", map[string]any{"url": "http://192.0.2.1/j"})
	expect(t, e.do("PUT", "/api/v1/admin/sources/"+j+"/accounts/"+uid, root, map[string]any{"account_id": ""}), http.StatusBadRequest, "bad_request")
	expect(t, e.do("PUT", "/api/v1/admin/sources/"+j+"/accounts/nobody", root, map[string]any{"account_id": "x"}), http.StatusNotFound, "not_found")
	expect(t, e.do("PUT", "/api/v1/admin/sources/"+j+"/accounts/"+uid, root, map[string]any{"account_id": "jf-1"}), http.StatusOK, "")
	expect(t, e.do("PUT", "/api/v1/admin/sources/"+j+"/accounts/"+uid, root, map[string]any{"account_id": "jf-2"}), http.StatusOK, "")
	al := decode[AccountList](t, e.do("GET", "/api/v1/admin/sources/"+j+"/accounts", root, nil))
	if len(al.Accounts) != 1 || al.Accounts[0].AccountID != "jf-2" || al.Accounts[0].Username != "ann" {
		t.Fatalf("accounts %+v", al)
	}
	ts, err := e.svc.Targets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range ts {
		if tg.Source.ID() == j && (len(tg.Views) != 1 || tg.Views[0].Viewer.Account != "jf-2") {
			t.Fatalf("views %+v", tg.Views)
		}
	}
	expect(t, e.do("DELETE", "/api/v1/admin/sources/"+j+"/accounts/"+uid, root, nil), http.StatusNoContent, "")
	expect(t, e.do("DELETE", "/api/v1/admin/sources/"+j+"/accounts/"+uid, root, nil), http.StatusNotFound, "not_found")
}

func TestImages(t *testing.T) {
	e := newScopeEnv(t)
	big := strings.Repeat("x", maxImage+1)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("caller's credentials forwarded")
		}
		switch r.URL.Path {
		case "/poster.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte("PNGDATA"))
		case "/page.html":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte("<script>"))
		case "/big.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte(big))
		case "/redirect":
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
		}
	}))
	defer up.Close()
	// Loopback is refused unless the source allows the host.
	expect(t, e.do("POST", "/api/v1/admin/sources", e.root, map[string]any{"kind": "fake", "name": "T", "config": map[string]any{"url": up.URL}}),
		http.StatusBadRequest, "bad_request")

	w := e.do("POST", "/api/v1/admin/sources", e.root, map[string]any{"kind": "fake", "name": "T", "config": map[string]any{"url": up.URL + "/"},
		"allow_hosts": []string{"127.0.0.1"}})
	expect(t, w, http.StatusCreated, "")
	tid := decode[Source](t, w).ID
	untrusted := e.a

	get := func(sourceID, path, token string) *httptest.ResponseRecorder {
		return e.do("GET", e.svc.img.path(sourceID, up.URL+path), token, nil)
	}
	w = get(tid, "/poster.png", e.adult)
	expect(t, w, http.StatusOK, "")
	if w.Body.String() != "PNGDATA" || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("image %q %v", w.Body.String(), w.Header())
	}
	expect(t, get(tid, "/poster.png", e.kid), http.StatusNotFound, "not_found") // kid can't see T
	expect(t, get(tid, "/page.html", e.adult), http.StatusBadGateway, "image_unavailable")
	expect(t, get(tid, "/big.png", e.adult), http.StatusBadGateway, "image_unavailable")
	expect(t, get(tid, "/redirect", e.adult), http.StatusBadGateway, "image_unavailable")
	expect(t, get(untrusted, "/poster.png", e.adult), http.StatusBadGateway, "image_unavailable") // loopback, not allowed for A
	expect(t, e.do("GET", "/api/v1/images/AAAA", e.adult, nil), http.StatusNotFound, "not_found")
	p := e.svc.img.path(tid, up.URL+"/poster.png")
	// Change the signature's last two characters; "AA" may be what they are.
	tail := "AA"
	if strings.HasSuffix(p, tail) {
		tail = "BB"
	}
	forged := p[:len(p)-2] + tail
	expect(t, e.do("GET", forged, e.adult, nil), http.StatusNotFound, "not_found")
	if e.svc.img.path(tid, up.URL+"/poster.png") != p {
		t.Fatal("image refs are not stable")
	}
}

func TestGenres(t *testing.T) {
	e := newScopeEnv(t)
	withGenres := func(c source.Catalog, g ...string) source.Catalog {
		c.Items[0].Genres = g
		return c
	}
	setCatalog("A", "", withGenres(movies(3, "a"), "Comedy"))
	setCatalog("B", "", withGenres(movies(3, "b"), "Comedy", "Drama"))
	e.index()

	kid := decode[GenreList](t, e.do("GET", "/api/v1/genres?kind=movie", e.kid, nil))
	if !slices.Equal(kid.Genres, []GenreJSON{{"Comedy", 1}}) {
		t.Errorf("kid genres %+v", kid)
	}
	adult := decode[GenreList](t, e.do("GET", "/api/v1/genres?kind=movie", e.adult, nil))
	if !slices.Equal(adult.Genres, []GenreJSON{{"Comedy", 2}, {"Drama", 1}}) {
		t.Errorf("adult genres %+v", adult)
	}
	if got := decode[GenreList](t, e.do("GET", "/api/v1/genres?kind=series", e.adult, nil)); got.Genres == nil || len(got.Genres) != 0 {
		t.Errorf("series genres %+v", got)
	}
	expect(t, e.do("GET", "/api/v1/genres?kind=channel", e.adult, nil), http.StatusBadRequest, "bad_request")
	expect(t, e.do("GET", "/api/v1/genres", e.adult, nil), http.StatusBadRequest, "bad_request")

	drama := func(token string) []string {
		return titles(decode[Page](t, e.do("GET", "/api/v1/movies?genre=Drama", token, nil)).Items)
	}
	if got := drama(e.kid); len(got) != 0 {
		t.Errorf("kid dramas %v", got)
	}
	if got := drama(e.adult); !slices.Equal(got, []string{"b film 000"}) {
		t.Errorf("adult dramas %v", got)
	}
}

func TestPendingAccounts(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	a := e.source(root, "fake", "A", map[string]any{"url": "http://192.0.2.1/a"})
	j := e.source(root, "fakeuser", "J", map[string]any{"url": "http://192.0.2.1/j"})
	pending := "/api/v1/admin/sources/" + j + "/pending-accounts"

	// Only on per-user sources; email and account checked.
	expect(t, e.do("PUT", "/api/v1/admin/sources/"+a+"/pending-accounts", root, map[string]any{"email": "x@example.test", "account_id": "x"}),
		http.StatusConflict, "not_per_user")
	expect(t, e.do("PUT", "/api/v1/admin/sources/nope/pending-accounts", root, map[string]any{"email": "x@example.test", "account_id": "x"}),
		http.StatusNotFound, "not_found")
	for _, body := range []map[string]any{
		{"email": "", "account_id": "x"},
		{"email": "no-at-sign", "account_id": "x"},
		{"email": "a b@example.test", "account_id": "x"},
		{"email": strings.Repeat("a", 250) + "@x.test", "account_id": "x"},
		{"email": "x@example.test", "account_id": ""},
		{"email": "x@example.test", "account_id": "a\x00b"},
	} {
		expect(t, e.do("PUT", pending, root, body), http.StatusBadRequest, "bad_request")
	}

	// Nobody has the email yet: it waits, stored in lower case.
	w := e.do("PUT", pending, root, map[string]any{"email": " New.Member@Example.TEST ", "account_id": "jf-1"})
	expect(t, w, http.StatusOK, "")
	if got := decode[SetPendingAccountResponse](t, w); got != (SetPendingAccountResponse{Email: "new.member@example.test", AccountID: "jf-1", Pending: true}) {
		t.Fatalf("put %+v", got)
	}
	expect(t, e.do("PUT", pending, root, map[string]any{"email": "new.member@example.test", "account_id": "jf-2"}), http.StatusOK, "")
	pl := decode[PendingAccountList](t, e.do("GET", pending, root, nil)).PendingAccounts
	if len(pl) != 1 || pl[0].Email != "new.member@example.test" || pl[0].AccountID != "jf-2" || pl[0].CreatedAt.IsZero() {
		t.Fatalf("pending %+v", pl)
	}
	if n := e.count(`SELECT count(*) FROM source_accounts`); n != 0 {
		t.Fatalf("%d accounts mapped", n)
	}
	expect(t, e.do("DELETE", pending+"?email=NEW.member@example.test", root, nil), http.StatusNoContent, "")
	expect(t, e.do("DELETE", pending+"?email=new.member@example.test", root, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("DELETE", pending, root, nil), http.StatusBadRequest, "bad_request")
	if pl := decode[PendingAccountList](t, e.do("GET", pending, root, nil)).PendingAccounts; pl == nil || len(pl) != 0 {
		t.Fatalf("pending after delete %+v", pl)
	}

	// Someone already has the email (any case): mapped to them at once.
	uid, _ := e.user("ann", false)
	e.exec(`UPDATE users SET email = 'Ann@Example.test' WHERE id = ?`, uid)
	w = e.do("PUT", pending, root, map[string]any{"email": "ann@example.TEST", "account_id": "jf-ann"})
	expect(t, w, http.StatusOK, "")
	if got := decode[SetPendingAccountResponse](t, w); got.Pending || got.AppliedToUser != uid {
		t.Fatalf("put for an existing user %+v", got)
	}
	al := decode[AccountList](t, e.do("GET", "/api/v1/admin/sources/"+j+"/accounts", root, nil)).Accounts
	if len(al) != 1 || al[0].UserID != uid || al[0].AccountID != "jf-ann" {
		t.Fatalf("accounts %+v", al)
	}
	if n := e.count(`SELECT count(*) FROM pending_source_accounts`); n != 0 {
		t.Fatalf("%d pending", n)
	}

	// Two users with the email: refused rather than guessed.
	bob, _ := e.user("bob", false)
	e.exec(`UPDATE users SET email = 'shared@example.test' WHERE id IN (?, ?)`, uid, bob)
	expect(t, e.do("PUT", pending, root, map[string]any{"email": "shared@example.test", "account_id": "x"}),
		http.StatusConflict, "ambiguous_email")
	if n := e.count(`SELECT count(*) FROM pending_source_accounts`) + e.count(`SELECT count(*) FROM source_accounts WHERE account_id = 'x'`); n != 0 {
		t.Fatalf("ambiguous email stored %d rows", n)
	}

	// Deleting the source takes its pending accounts with it.
	expect(t, e.do("PUT", pending, root, map[string]any{"email": "later@example.test", "account_id": "jf-3"}), http.StatusOK, "")
	expect(t, e.do("DELETE", "/api/v1/admin/sources/"+j, root, nil), http.StatusNoContent, "")
	if n := e.count(`SELECT count(*) FROM pending_source_accounts`); n != 0 {
		t.Fatalf("%d pending after the source went", n)
	}
}

// The landing page's cached genre and decade counts follow a change to
// what the user may see at once, not a minute later.
func TestLandingOverviewFollowsAccess(t *testing.T) {
	e := newScopeEnv(t)
	landing := func() string {
		w := e.do("GET", "/api/v1/library/landing?kind=movie", e.adult, nil)
		expect(t, w, http.StatusOK, "")
		return w.Body.String()
	}
	before := landing()
	expect(t, e.do("PUT", "/api/v1/admin/settings/default-policy", e.root, map[string]any{"policy": map[string]any{"sources": []string{}}}), http.StatusOK, "")
	if after := landing(); after == before {
		t.Errorf("landing unchanged after the user lost every source: %s", after)
	}
}

// GET /favorites pages through every favorite, beyond the favorites row's
// twenty, and narrows them by kind.
func TestFavoritesList(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	setCatalog("Favs", "", movies(30, "fav"))
	e.source(root, "fake", "Favs", map[string]any{"url": "http://192.0.2.1/favs"})
	e.index()
	list := decode[Page](t, e.do("GET", "/api/v1/movies?limit=30&sort=title", root, nil)).Items
	if len(list) != 30 {
		t.Fatalf("movies %d", len(list))
	}
	for _, it := range list[:25] {
		expect(t, e.do("PUT", "/api/v1/items/"+it.Ref+"/favorite", root, nil), http.StatusNoContent, "")
	}
	var got []string
	cursor, pages := "", 0
	for {
		w := e.do("GET", "/api/v1/favorites?kind=movie&limit=10&cursor="+cursor, root, nil)
		expect(t, w, http.StatusOK, "")
		p := decode[Page](t, w)
		for _, it := range p.Items {
			got = append(got, it.Ref)
		}
		pages++
		if p.Next == "" {
			break
		}
		cursor = p.Next
	}
	slices.Sort(got)
	if pages != 3 || len(slices.Compact(got)) != 25 {
		t.Fatalf("%d pages, %d favorites", pages, len(got))
	}
	if all := decode[Page](t, e.do("GET", "/api/v1/favorites", root, nil)); len(all.Items) != 25 || all.Next != "" {
		t.Fatalf("one page: %d, next %q", len(all.Items), all.Next)
	}
	if s := decode[Page](t, e.do("GET", "/api/v1/favorites?kind=series", root, nil)); len(s.Items) != 0 || s.Items == nil {
		t.Fatalf("series %+v", s)
	}
	expect(t, e.do("GET", "/api/v1/favorites?kind=book", root, nil), http.StatusBadRequest, "bad_request")
	expect(t, e.do("GET", "/api/v1/favorites?cursor=nope", root, nil), http.StatusBadRequest, "bad_cursor")
	expect(t, e.do("GET", "/api/v1/favorites?limit=501", root, nil), http.StatusBadRequest, "bad_request")
}

// Home's favorites row keeps up to twenty titles and twenty channels:
// newer starred channels don't push a saved film off it.
func TestFavoritesRowTitlesAndChannels(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	c := movies(2, "fav")
	c.Categories = append(c.Categories, source.Category{ID: "tv", Kind: source.KindChannel, Name: "TV"})
	for i := range 25 {
		c.Items = append(c.Items, source.Item{ID: fmt.Sprintf("ch%02d", i), Kind: source.KindChannel, Category: "tv", Title: fmt.Sprintf("Channel %02d", i), Number: float64(i + 1)})
	}
	setCatalog("Mix", "", c)
	src := e.source(root, "fake", "Mix", map[string]any{"url": "http://192.0.2.1/mix"})
	e.index()
	fav := func(item string, at int) {
		ref := source.Ref{Source: src, Item: item}
		expect(t, e.do("PUT", "/api/v1/items/"+ref.String()+"/favorite", root, nil), http.StatusNoContent, "")
		e.exec(`UPDATE favorites SET created_at = ? WHERE source_id = ? AND item_id = ?`, at, src, item)
	}
	fav("fav-m000", 1000)
	for i := range 25 {
		fav(fmt.Sprintf("ch%02d", i), 2000+i)
	}
	var row []HomeItem
	for _, r := range decode[Home](t, e.do("GET", "/api/v1/home", root, nil)).Rows {
		if r.ID == "favorites" {
			row = r.Items
		}
	}
	var films, chans []string
	for _, it := range row {
		if it.Kind == string(source.KindChannel) {
			chans = append(chans, it.Title)
		} else {
			films = append(films, it.Title)
		}
	}
	if len(films) != 1 || films[0] != "fav film 000" {
		t.Fatalf("films in the row: %v", films)
	}
	if len(chans) != homeRow || chans[0] != "Channel 24" {
		t.Fatalf("channels in the row: %d, first %v", len(chans), chans)
	}
	// The row keeps the favorites' order: the film, starred first, is last.
	if row[len(row)-1].Title != "fav film 000" {
		t.Fatalf("order: last is %q", row[len(row)-1].Title)
	}
}

// A /home's rows read the favorites once (withFavoritesOnce); elsewhere
// each reading is fresh.
func TestFavoritesReadOncePerHome(t *testing.T) {
	e := newEnv(t)
	uid, root := e.user("root", true)
	setCatalog("Once", "", movies(3, "once"))
	e.source(root, "fake", "Once", map[string]any{"url": "http://192.0.2.1/once"})
	e.index()
	list := decode[Page](t, e.do("GET", "/api/v1/movies?limit=3&sort=title", root, nil)).Items
	a, err := e.svc.accessFor(context.Background(), uid, true)
	if err != nil {
		t.Fatal(err)
	}
	ctx := withFavoritesOnce(context.Background())
	expect(t, e.do("PUT", "/api/v1/items/"+list[0].Ref+"/favorite", root, nil), http.StatusNoContent, "")
	if refs, _ := e.svc.favoriteRefs(ctx, a); len(refs) != 1 {
		t.Fatalf("first reading %v", refs)
	}
	expect(t, e.do("PUT", "/api/v1/items/"+list[1].Ref+"/favorite", root, nil), http.StatusNoContent, "")
	if refs, _ := e.svc.favoriteRefs(ctx, a); len(refs) != 1 {
		t.Fatalf("read again under the same /home: %v", refs)
	}
	if refs, _ := e.svc.favoriteRefs(context.Background(), a); len(refs) != 2 {
		t.Fatalf("fresh reading %v", refs)
	}
}
