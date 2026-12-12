//go:build seerr

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/seerr"
	"github.com/reeltinee/reeltinee/internal/source"
)

func TestKeepReadyForYou(t *testing.T) {
	proxy := &keepProxy{status: map[string]int{"/api/v1/movie/101": 0, "/api/v1/movie/202": 0}}
	srv := httptest.NewServer(proxy)
	t.Cleanup(srv.Close)
	tf := filepath.Join(t.TempDir(), "token")
	os.WriteFile(tf, []byte("proxy-s3cret"), 0o600)
	var mu sync.Mutex
	clock := time.Now()
	now := func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	advance := func(d time.Duration) { mu.Lock(); clock = clock.Add(d); mu.Unlock() }
	client, err := seerr.New(seerr.Options{URL: srv.URL, TokenFile: tf, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	e := newEnvWith(t, func(o *Options) { o.Seerr = client })
	_, root := e.user("root", true)
	memberID, member := e.user("member", false)
	ts := time.Now().Unix()
	e.exec(`INSERT INTO identities (issuer, subject, user_id, created_at, last_login_at, checked_at) VALUES ('https://id.test', 'sub-member', ?, ?, ?, ?)`,
		memberID, ts, ts, ts)
	setCatalog("KS", "", source.Catalog{Items: []source.Item{
		{ID: "film", Kind: source.KindMovie, Title: "Streamed film", ProviderIDs: source.ProviderIDs{"tmdb": "101"}},
		{ID: "late", Kind: source.KindMovie, Title: "Never indexed", ProviderIDs: source.ProviderIDs{"tmdb": "202"}},
	}})
	s := e.source(root, "fake", "KS", map[string]any{"url": "http://192.0.2.1/ks"})
	l := e.source(root, "fakeuser", "KL", map[string]any{"url": "http://192.0.2.1/kl"})
	expect(t, e.do("PUT", "/api/v1/admin/sources/"+l+"/accounts/"+memberID, root, map[string]any{"account_id": "acct"}), http.StatusOK, "")
	e.index()
	ref := func(src, item string) string { return source.Ref{Source: src, Item: item}.String() }
	ctx := context.Background()

	expect(t, e.do("POST", "/api/v1/items/"+ref(s, "film")+"/keep", member, nil), http.StatusOK, "")
	expect(t, e.do("POST", "/api/v1/items/"+ref(s, "late")+"/keep", member, nil), http.StatusOK, "")
	if n := e.count(`SELECT COUNT(*) FROM keep_requests WHERE profile_id = ? AND title = 'Streamed film'`, memberID); n != 1 {
		t.Fatalf("request not remembered")
	}
	// Still on its way: nothing yet.
	e.exec(`UPDATE keep_requests SET checked_at = 0`)
	e.svc.checkKeeps(ctx)
	if n := e.count(`SELECT COUNT(*) FROM notifications`); n != 0 {
		t.Fatalf("notified while requested")
	}

	// In the library, and indexed: an item that opens the library's copy.
	proxy.mu.Lock()
	proxy.status["/api/v1/movie/101"] = 5
	proxy.status["/api/v1/movie/202"] = 5
	proxy.mu.Unlock()
	setCatalog("KL", "acct", source.Catalog{Items: []source.Item{
		{ID: "owned", Kind: source.KindMovie, Title: "Streamed film", ProviderIDs: source.ProviderIDs{"tmdb": "101"}},
	}})
	e.index()
	advance(2 * time.Minute)
	e.exec(`UPDATE keep_requests SET checked_at = 0`)
	e.svc.checkKeeps(ctx)
	got := decode[Notifications](t, e.do("GET", "/api/v1/me/notifications", member, nil))
	if len(got.Items) != 1 || got.Items[0].Kind != notifyRequested || got.Items[0].Ref != ref(l, "owned") || got.Items[0].Body != "In the library now" {
		t.Fatalf("items %+v", got.Items)
	}
	if n := e.count(`SELECT COUNT(*) FROM keep_requests WHERE ready_at IS NOT NULL`); n != 1 {
		t.Fatalf("%d ready", n)
	}

	// Available without an indexed copy: told without a link, a day later.
	e.exec(`UPDATE keep_requests SET checked_at = 0`)
	e.svc.checkKeeps(ctx)
	if n := e.count(`SELECT COUNT(*) FROM notifications`); n != 1 {
		t.Fatalf("told before the copy was indexed")
	}
	e.exec(`UPDATE keep_requests SET checked_at = 0, available_at = ?`, time.Now().Add(-keepNoCopy-time.Hour).Unix())
	e.svc.checkKeeps(ctx)
	got = decode[Notifications](t, e.do("GET", "/api/v1/me/notifications", member, nil))
	if len(got.Items) != 2 {
		t.Fatalf("items %+v", got.Items)
	}
	for _, n := range got.Items {
		if n.Title == "Never indexed" && n.Ref != "" {
			t.Fatalf("linked %+v", n)
		}
	}
}
