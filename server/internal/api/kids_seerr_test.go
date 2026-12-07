//go:build seerr

package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/seerr"
	"github.com/reeltinee/reeltinee/internal/source"
)

// A kids profile is offered neither Keep (a request to the people who run
// the media) nor Report a problem, and the routes answer 404, for a title
// they may otherwise see.
func TestKidsKeepAndReportHidden(t *testing.T) {
	var asked atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.Write([]byte(`{"mediaInfo":{"id":41}}`))
	}))
	defer proxy.Close()
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("proxy-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := seerr.New(seerr.Options{URL: proxy.URL, TokenFile: tokenFile})
	if err != nil {
		t.Fatal(err)
	}
	e := newEnvWith(t, func(o *Options) { o.Seerr = client })
	_, root := e.user("root", true)
	adultID, adult := e.user("adult", false)
	kidID, kid := e.user("kid", false)
	now := time.Now().Unix()
	for _, u := range []struct{ id, sub string }{{adultID, "adult-sub"}, {kidID, "kid-sub"}} {
		e.exec(`INSERT INTO identities (issuer, subject, user_id, created_at, last_login_at, checked_at)
			VALUES ('https://id.test', ?, ?, ?, ?, ?)`, u.sub, u.id, now, now, now)
	}
	setCatalog("KidsKeep", "", source.Catalog{Items: []source.Item{
		{ID: "film", Kind: source.KindMovie, Title: "Film", ContentRating: "G", ProviderIDs: source.ProviderIDs{"tmdb": "101"}},
	}})
	src := e.source(root, "fake", "KidsKeep", map[string]any{"url": "http://192.0.2.1/k"})
	e.index()
	w := e.do("POST", "/api/v1/admin/groups", root, map[string]any{"name": "kids", "policy": map[string]any{"kids": map[string]any{"max_age": 10}}})
	expect(t, w, http.StatusCreated, "")
	expect(t, e.do("PUT", "/api/v1/admin/groups/"+decode[Group](t, w).ID+"/members/"+kidID, root, nil), http.StatusOK, "")

	path := "/api/v1/items/" + source.Ref{Source: src, Item: "film"}.String()
	d := decode[Detail](t, e.do("GET", path, adult, nil))
	if !d.Keep || !d.ReportIssue {
		t.Fatalf("not offered to an adult: %+v", d)
	}
	w = e.do("GET", path, kid, nil)
	expect(t, w, http.StatusOK, "")
	if d := decode[Detail](t, w); d.Keep || d.ReportIssue {
		t.Errorf("offered to a kid: %+v", d)
	}
	asked.Store(0)
	expect(t, e.do("GET", path+"/keep", kid, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("POST", path+"/keep", kid, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("GET", "/api/v1/tmdb/movie/101/keep", kid, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("POST", "/api/v1/tmdb/movie/101/keep", kid, nil), http.StatusNotFound, "not_found")
	expect(t, e.do("POST", path+"/issue", kid, map[string]any{"type": "video"}), http.StatusNotFound, "not_found")
	if n := asked.Load(); n != 0 {
		t.Errorf("the kid's requests reached Seerr %d times", n)
	}
	expect(t, e.do("GET", path+"/keep", adult, nil), http.StatusOK, "")
	expect(t, e.do("GET", "/api/v1/tmdb/movie/101/keep", adult, nil), http.StatusOK, "")
}
