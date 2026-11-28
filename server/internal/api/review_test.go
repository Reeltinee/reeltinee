package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/source"
	_ "github.com/reeltinee/reeltinee/internal/source/m3u"
)

// Regression tests for the go/api review findings, one or more per finding.

// countingServer serves a playlist and counts requests.
func countingServer(t *testing.T, h http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func playlist(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "audio/x-mpegurl")
	fmt.Fprint(w, "#EXTM3U\n#EXTINF:-1 tvg-id=\"one\",One\nhttp://192.0.2.50/one.ts\n")
}

func port(t *testing.T, raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}

// Finding 1: a source's own reads go through a client held to its policy,
// checking the address dialled and every redirect.
func TestSourceFetchGuard(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	ctx := context.Background()
	live := []source.ItemKind{source.KindChannel}

	// Allowed by name: fetched, and its streams come from what it read.
	up, _ := countingServer(t, playlist)
	e.dns.set("ok.test", "127.0.0.1")
	w := e.do("POST", "/api/v1/admin/sources", root, map[string]any{"kind": "m3u", "name": "OK",
		"config": map[string]any{"url": "http://ok.test:" + port(t, up.URL) + "/list.m3u"}, "allow_hosts": []string{"ok.test"}})
	expect(t, w, http.StatusCreated, "")
	ok := e.svc.reg.get(decode[Source](t, w).ID)
	cat, err := ok.src.(source.Lister).List(ctx, source.Viewer{}, live)
	if err != nil || len(cat.Items) != 1 {
		t.Fatalf("allowed source: %v %+v", err, cat)
	}
	st, err := ok.src.(source.Player).Open(ctx, source.Viewer{}, cat.Items[0].ID)
	if err != nil || st.URL != "http://192.0.2.50/one.ts" {
		t.Fatalf("open: %v %+v", err, st)
	}

	// A name that passed when saved and points at loopback later is
	// refused when dialled.
	rebind, rebindHits := countingServer(t, playlist)
	e.dns.set("rebind.test", "192.0.2.10")
	w = e.do("POST", "/api/v1/admin/sources", root, map[string]any{"kind": "m3u", "name": "Rebind",
		"config": map[string]any{"url": "http://rebind.test:" + port(t, rebind.URL) + "/list.m3u"}})
	expect(t, w, http.StatusCreated, "")
	rb := e.svc.reg.get(decode[Source](t, w).ID)
	e.dns.set("rebind.test", "127.0.0.1")
	if _, err := rb.src.(source.Lister).List(ctx, source.Viewer{}, live); err == nil {
		t.Fatal("rebound source fetched")
	}
	if n := rebindHits.Load(); n != 0 {
		t.Fatalf("rebound host got %d requests", n)
	}

	// A redirect off the allowed host (to loopback, another port) is
	// refused, as is a redirect loop past 5.
	target, targetHits := countingServer(t, playlist)
	redir, _ := countingServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/loop" {
			http.Redirect(w, r, "/loop", http.StatusFound)
			return
		}
		http.Redirect(w, r, target.URL+"/list.m3u", http.StatusFound)
	})
	e.dns.set("redir.test", "127.0.0.1")
	for _, path := range []string{"/list.m3u", "/loop"} {
		w = e.do("POST", "/api/v1/admin/sources", root, map[string]any{"kind": "m3u", "name": "Redir" + path,
			"config": map[string]any{"url": "http://redir.test:" + port(t, redir.URL) + path}, "allow_hosts": []string{"redir.test"}})
		expect(t, w, http.StatusCreated, "")
		if _, err := e.svc.reg.get(decode[Source](t, w).ID).src.(source.Lister).List(ctx, source.Viewer{}, live); err == nil {
			t.Fatalf("%s: redirect followed", path)
		}
	}
	if n := targetHits.Load(); n != 0 {
		t.Fatalf("redirect target got %d requests", n)
	}
}

// Finding 2: secrets aren't carried over to a new destination, and
// credential-like path segments are redacted.
func TestSecretsRequired(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	sid := e.source(root, "fake", "S", map[string]any{"url": "http://192.0.2.1/a", "password": "pw"})
	patch := func(body map[string]any) *httptest.ResponseRecorder {
		return e.do("PATCH", "/api/v1/admin/sources/"+sid, root, body)
	}
	stored := func() map[string]any {
		var cfg string
		e.st.R.QueryRow(`SELECT config FROM sources WHERE id = ?`, sid).Scan(&cfg)
		var m map[string]any
		json.Unmarshal([]byte(cfg), &m)
		return m
	}
	for _, body := range []map[string]any{
		{"config": map[string]any{"url": "http://192.0.2.99/a"}},                       // host
		{"config": map[string]any{"url": "https://192.0.2.1/a", "password": Redacted}}, // scheme
		{"config": map[string]any{"url": "http://192.0.2.1:8080/a"}},                   // port
		{"allow_hosts": []string{"192.0.2.99"}},                                        // allow_hosts
		{"config": map[string]any{"url": "http://192.0.2.1/a", "epg_url": "http://192.0.2.2/"}},
	} {
		expect(t, patch(body), http.StatusBadRequest, "secrets_required")
		if stored()["password"] != "pw" || stored()["url"] != "http://192.0.2.1/a" {
			t.Fatalf("%v changed the source: %v", body, stored())
		}
	}
	// Same place: carried over.
	expect(t, patch(map[string]any{"name": "S2", "config": map[string]any{"url": "http://192.0.2.1/b"}}), http.StatusOK, "")
	if stored()["password"] != "pw" {
		t.Fatal("password not carried over")
	}
	// Re-entered: accepted.
	expect(t, patch(map[string]any{"config": map[string]any{"url": "http://192.0.2.99/a", "password": "pw2"}}), http.StatusOK, "")
	if stored()["password"] != "pw2" {
		t.Fatal("new password not stored")
	}

	// A URL holding credentials, sent back redacted, is a carried secret.
	xt := e.source(root, "fake", "X", map[string]any{"url": "http://192.0.2.1/live/alice/s3cret/1.ts"})
	w := e.do("GET", "/api/v1/admin/sources/"+xt, root, nil)
	expect(t, w, http.StatusOK, "")
	got := decode[Source](t, w)
	if u := got.Config["url"]; u != "http://192.0.2.1/live/"+Redacted+"/"+Redacted+"/1.ts" || strings.Contains(w.Body.String(), "s3cret") {
		t.Fatalf("redacted url %v", u)
	}
	expect(t, e.do("PATCH", "/api/v1/admin/sources/"+xt, root, map[string]any{"config": map[string]any{"url": got.Config["url"]},
		"allow_hosts": []string{"192.0.2.7"}}), http.StatusBadRequest, "secrets_required")
	expect(t, e.do("PATCH", "/api/v1/admin/sources/"+xt, root, map[string]any{"config": map[string]any{"url": got.Config["url"]}}),
		http.StatusOK, "")

	// Status errors and run errors are redacted too.
	e.exec(`INSERT INTO sources (id, kind, name, config) VALUES ('bad', 'fake', 'Bad', ?)`,
		`{"url":"http://unreachable/get/alice/s3cret/x"}`)
	if err := e.svc.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	w = e.do("GET", "/api/v1/admin/sources/bad", root, nil)
	if st := decode[Source](t, w).Status; st == nil || st.Error == "" || strings.Contains(w.Body.String(), "s3cret") || strings.Contains(w.Body.String(), "alice") {
		t.Fatalf("status error not redacted: %s", w.Body.String())
	}
	fakeMu.Lock()
	fakeListErr["S2"] = errors.New(`Get "http://192.0.2.1/p/AbCdEfGhIjKlMnOpQrStUvWx/list.m3u8": EOF`)
	fakeMu.Unlock()
	defer func() { fakeMu.Lock(); delete(fakeListErr, "S2"); fakeMu.Unlock() }()
	e.cat.Index(context.Background(), e.svc.reg.get(sid).src, []catalog.View{{}})
	w = e.do("GET", "/api/v1/admin/sources/"+sid+"/runs", root, nil)
	if !strings.Contains(w.Body.String(), "EOF") || strings.Contains(w.Body.String(), "AbCdEfGhIjKlMnOpQrStUvWx") {
		t.Fatalf("run error not redacted: %s", w.Body.String())
	}
	if strings.Contains(e.logs.String(), "s3cret") || strings.Contains(e.logs.String(), "AbCdEfGhIjKlMnOpQrStUvWx") {
		t.Fatal("a secret reached the log")
	}
}

func TestRedactURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://h/live/u/p/1.ts":           "http://h/live/" + Redacted + "/" + Redacted + "/1.ts",
		"http://h/get/u/p/":                "http://h/get/" + Redacted + "/" + Redacted + "/",
		"http://h/series/u/p/9.mkv":        "http://h/series/" + Redacted + "/" + Redacted + "/9.mkv",
		"http://h/s/AbCdEfGhIjKlMnOpQrSt/": "http://h/s/" + Redacted + "/",
		"http://h/series/12":               "http://h/series/12",
		"http://h/short-token/x":           "http://h/short-token/x",
	} {
		if got := redactURL(in); got != want {
			t.Errorf("redactURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// Finding 3: image allow_hosts entries are per port and first hop only,
// and private addresses are refused for a source that isn't private.
func TestImageGuard(t *testing.T) {
	e := newScopeEnv(t)
	img := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte("PNG"))
	}
	other, otherHits := countingServer(t, img)
	up, _ := countingServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hop" {
			http.Redirect(w, r, other.URL+"/x.png", http.StatusFound)
			return
		}
		img(w, r)
	})
	w := e.do("POST", "/api/v1/admin/sources", e.root, map[string]any{"kind": "fake", "name": "T",
		"config": map[string]any{"url": up.URL + "/"}, "allow_hosts": []string{"127.0.0.1"}})
	expect(t, w, http.StatusCreated, "")
	tid := decode[Source](t, w).ID
	get := func(sid, raw string) *httptest.ResponseRecorder {
		return e.do("GET", e.svc.img.path(sid, raw), e.adult, nil)
	}
	expect(t, get(tid, up.URL+"/x.png"), http.StatusOK, "")
	// Same host, another port: not the configured one.
	expect(t, get(tid, other.URL+"/x.png"), http.StatusBadGateway, "image_unavailable")
	// Redirected to another port on the allowed host.
	expect(t, get(tid, up.URL+"/hop"), http.StatusBadGateway, "image_unavailable")
	if n := otherHits.Load(); n != 0 {
		t.Fatalf("other port got %d requests", n)
	}
	// An entry with a port allows that port.
	expect(t, e.do("PATCH", "/api/v1/admin/sources/"+tid, e.root, map[string]any{
		"config":      map[string]any{"url": up.URL + "/"},
		"allow_hosts": []string{"127.0.0.1", "127.0.0.1:" + port(t, other.URL)}}), http.StatusOK, "")
	expect(t, get(tid, other.URL+"/x.png"), http.StatusOK, "")

	// Private addresses: refused for a public source; for one on the LAN,
	// allowed only at its own address and port.
	ctx := context.Background()
	e.dns.set("lan.test", "192.168.1.5")
	e.dns.set("public.test", "192.0.2.1")
	for _, c := range []struct {
		url string
		own string // the one private image URL allowed, if any
	}{
		{"http://public.test/", ""},
		{"http://192.0.2.1/", ""},
		{"http://lan.test/", "http://lan.test/a.png"},
		{"http://10.0.0.2:8096/", "http://10.0.0.2:8096/a.png"},
	} {
		_, n, err := e.svc.build("fake", "x", "x", mustJSON(map[string]any{"url": c.url}), nil)
		if err != nil {
			t.Fatal(err)
		}
		g, _ := n.images()
		for _, target := range []string{"http://10.1.2.3/a.png", "http://lan.test/a.png", "http://[fd00::1]/a.png",
			"http://100.64.0.1/a.png", "http://10.0.0.2/a.png", "http://10.0.0.2:8096/a.png", "http://lan.test:8096/a.png"} {
			err := g.checkURL(ctx, target, false)
			if (target == c.own) != (err == nil) {
				t.Errorf("source %s, image %s: %v", c.url, target, err)
			}
		}
		if err := g.checkURL(ctx, "http://192.0.2.9/a.png", false); err != nil {
			t.Errorf("source %s: public image refused: %v", c.url, err)
		}
	}
	// The public scope-env source A asks for a LAN image through the API.
	expect(t, get(e.a, "http://10.1.2.3/a.png"), http.StatusBadGateway, "image_unavailable")
}

// Finding 4: disabling a source while it is being indexed leaves no rows.
func TestDisableDuringIndex(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	setCatalog("Slow", "", movies(3, "slow"))
	sid := e.source(root, "fake", "Slow", map[string]any{"url": "http://192.0.2.1/s"})
	block := struct{ entered, release chan struct{} }{make(chan struct{}), make(chan struct{})}
	fakeMu.Lock()
	fakeBlock["Slow"] = block
	fakeMu.Unlock()
	defer func() { fakeMu.Lock(); delete(fakeBlock, "Slow"); fakeMu.Unlock() }()

	src := e.svc.reg.get(sid).src
	done := make(chan error, 1)
	go func() { done <- e.cat.Index(context.Background(), src, []catalog.View{{}}) }()
	<-block.entered
	expect(t, e.do("POST", "/api/v1/admin/sources/"+sid+"/disable", root, nil), http.StatusOK, "")
	close(block.release)
	if err := <-done; !errors.Is(err, catalog.ErrSourceGone) {
		t.Fatalf("index: %v", err)
	}
	var items, views int
	e.st.R.QueryRow(`SELECT count(*) FROM catalog_items WHERE source_id = ?`, sid).Scan(&items)
	e.st.R.QueryRow(`SELECT count(*) FROM catalog_views WHERE source_id = ?`, sid).Scan(&views)
	if items != 0 || views != 0 {
		t.Fatalf("%d items and %d views left after disabling", items, views)
	}
}

// Finding 5: at most imagePerUser fetches per user; the next waits
// imageWait and gets 503, while other users are unaffected.
func TestImageLimiter(t *testing.T) {
	e := newScopeEnv(t)
	up, _ := countingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte("PNG"))
	})
	w := e.do("POST", "/api/v1/admin/sources", e.root, map[string]any{"kind": "fake", "name": "T",
		"config": map[string]any{"url": up.URL + "/"}, "allow_hosts": []string{"127.0.0.1"}})
	expect(t, w, http.StatusCreated, "")
	tid := decode[Source](t, w).ID
	defer func(d time.Duration) { imageWait = d }(imageWait)
	imageWait = 50 * time.Millisecond

	var releases []func()
	for range imagePerUser {
		rel, err := e.svc.img.acquire(context.Background(), e.adultID)
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, rel)
	}
	p := e.svc.img.path(tid, up.URL+"/x.png")
	w = e.do("GET", p, e.adult, nil)
	expect(t, w, http.StatusServiceUnavailable, "busy")
	if w.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	expect(t, e.do("GET", p, e.root, nil), http.StatusOK, "")
	releases[0]()
	expect(t, e.do("GET", p, e.adult, nil), http.StatusOK, "")
	for _, rel := range releases[1:] {
		rel()
	}
}

// Finding 6: concurrent updates don't lose each other's changes, and
// deleting a source takes it out of every policy.
func TestSourceWriteRaces(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	sid := e.source(root, "fake", "R", map[string]any{"url": "http://192.0.2.1/0", "password": "pw"})
	cur := func() Source { return decode[Source](t, e.do("GET", "/api/v1/admin/sources/"+sid, root, nil)) }
	applied, conflicts := 0, 0
	for i := range 20 {
		before := cur()
		var wg sync.WaitGroup
		codes := make([]int, 2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			codes[0] = e.do("PATCH", "/api/v1/admin/sources/"+sid, root, map[string]any{"name": fmt.Sprintf("R%d", i)}).Code
		}()
		go func() {
			defer wg.Done()
			codes[1] = e.do("PATCH", "/api/v1/admin/sources/"+sid, root, map[string]any{
				"config": map[string]any{"url": fmt.Sprintf("http://192.0.2.1/%d", i)}}).Code
		}()
		wg.Wait()
		got := cur()
		for _, c := range codes {
			if c != http.StatusOK && c != http.StatusConflict {
				t.Fatalf("round %d: status %d", i, c)
			}
			if c == http.StatusConflict {
				conflicts++
				continue
			}
			applied++
		}
		// An update that answered 200 is in the row; one that answered
		// 409 changed nothing.
		wantName, wantURL := before.Name, before.Config["url"]
		if codes[0] == http.StatusOK {
			wantName = fmt.Sprintf("R%d", i)
		}
		if codes[1] == http.StatusOK {
			wantURL = fmt.Sprintf("http://192.0.2.1/%d", i)
		}
		if codes[0] == http.StatusConflict && codes[1] == http.StatusConflict {
			t.Fatalf("round %d: both updates refused", i)
		}
		if got.Name != wantName || got.Config["url"] != wantURL {
			t.Fatalf("round %d (%v): got %q %v, want %q %v", i, codes, got.Name, got.Config["url"], wantName, wantURL)
		}
	}
	t.Logf("%d applied, %d conflicts", applied, conflicts)

	// A stale update is a 409 conflict.
	e.dns.set("stale.test", "192.0.2.3")
	held := struct{ entered, release chan struct{} }{make(chan struct{}), make(chan struct{})}
	e.dns.mu.Lock()
	e.dns.hold["stale.test"] = held
	e.dns.mu.Unlock()
	res := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		res <- e.do("PATCH", "/api/v1/admin/sources/"+sid, root, map[string]any{"config": map[string]any{"url": "http://stale.test/", "password": "pw"}})
	}()
	<-held.entered
	// Someone else changes the source while the first update is checked.
	expect(t, e.do("PATCH", "/api/v1/admin/sources/"+sid, root, map[string]any{"name": "Other"}), http.StatusOK, "")
	close(held.release)
	expect(t, <-res, http.StatusConflict, "conflict")
	if got := cur(); got.Name != "Other" || got.Config["url"] == "http://stale.test/" {
		t.Fatalf("after conflict: %q %v", got.Name, got.Config["url"])
	}

	a := e.source(root, "fake", "A", map[string]any{"url": "http://192.0.2.1/a"})
	b := e.source(root, "fake", "B", map[string]any{"url": "http://192.0.2.1/b"})
	g := e.do("POST", "/api/v1/admin/groups", root, map[string]any{"name": "g", "policy": map[string]any{"sources": []string{a, b}}})
	expect(t, g, http.StatusCreated, "")
	gid := decode[Group](t, g).ID
	expect(t, e.do("PUT", "/api/v1/admin/settings/default-policy", root, map[string]any{"policy": map[string]any{"sources": []string{a}, "prefer": []string{"fake"}}}),
		http.StatusOK, "")
	expect(t, e.do("DELETE", "/api/v1/admin/sources/"+a, root, nil), http.StatusNoContent, "")
	if got := decode[Group](t, e.do("GET", "/api/v1/admin/groups/"+gid, root, nil)); got.Policy.Sources == nil ||
		strings.Join(*got.Policy.Sources, ",") != b {
		t.Fatalf("group policy %+v", got.Policy)
	}
	w := e.do("GET", "/api/v1/admin/settings/default-policy", root, nil)
	expect(t, w, http.StatusOK, "")
	if dp := decode[DefaultPolicyBody](t, w).Policy; dp.Sources == nil || len(*dp.Sources) != 0 || len(dp.Prefer) != 1 {
		t.Fatalf("default policy %s", w.Body.String())
	}
	// Both still save as they are.
	expect(t, e.do("PATCH", "/api/v1/admin/groups/"+gid, root, map[string]any{"name": "g2"}), http.StatusOK, "")
}

// Checking an update's URLs (DNS) holds no write transaction: other writes
// go ahead meanwhile. Follow-up to finding 6.
func TestUpdateDoesNotHoldWrites(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	sid := e.source(root, "fake", "S", map[string]any{"url": "http://192.0.2.1/a"})
	e.dns.set("slow.test", "192.0.2.4")
	held := struct{ entered, release chan struct{} }{make(chan struct{}), make(chan struct{})}
	e.dns.mu.Lock()
	e.dns.hold["slow.test"] = held
	e.dns.mu.Unlock()
	res := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		res <- e.do("PATCH", "/api/v1/admin/sources/"+sid, root, map[string]any{"config": map[string]any{"url": "http://slow.test/"}})
	}()
	<-held.entered
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := e.st.W.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ('probe', '1')`); err != nil {
		t.Fatalf("a write waited on an update's URL check: %v", err)
	}
	close(held.release)
	expect(t, <-res, http.StatusOK, "")
}
