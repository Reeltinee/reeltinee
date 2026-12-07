//go:build seerr

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/seerr"
	"github.com/reeltinee/reeltinee/internal/source"
)

// keepProxy stands for the operator's Seerr proxy: what was asked, as whom.
type keepProxy struct {
	mu       sync.Mutex
	status   map[string]int // by path, Seerr's media status
	requests []string       // "<subject> <mediaType> <mediaId>"
	refuse   bool
}

func (p *keepProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.refuse {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	sub := r.Header.Get("X-Reeltinee-User-Subject")
	if r.Method == http.MethodPost && r.URL.Path == "/api/v1/request" {
		var b struct {
			MediaType string `json:"mediaType"`
			MediaID   int    `json:"mediaId"`
		}
		json.NewDecoder(r.Body).Decode(&b)
		p.requests = append(p.requests, sub+" "+b.MediaType+" "+itoa(b.MediaID))
		p.status["/api/v1/"+b.MediaType+"/"+itoa(b.MediaID)] = 3
		w.WriteHeader(http.StatusCreated)
		return
	}
	st, ok := p.status[r.URL.Path]
	if r.Method != http.MethodGet || !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	out := map[string]any{"firstAirDate": "2020-01-01", "releaseDate": "2020-01-01"}
	if st > 0 {
		out["mediaInfo"] = map[string]any{"status": st}
	}
	json.NewEncoder(w).Encode(out)
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestKeep(t *testing.T) {
	proxy := &keepProxy{status: map[string]int{"/api/v1/movie/101": 0, "/api/v1/tv/202": 5, "/api/v1/movie/303": 0, "/api/v1/movie/404": 0}}
	srv := httptest.NewServer(proxy)
	t.Cleanup(srv.Close)
	tf := filepath.Join(t.TempDir(), "token")
	os.WriteFile(tf, []byte("proxy-s3cret"), 0o600)
	client, err := seerr.New(seerr.Options{URL: srv.URL, TokenFile: tf})
	if err != nil {
		t.Fatal(err)
	}
	e := newEnvWith(t, func(o *Options) { o.Seerr = client })
	rootID, root := e.user("root", true)
	memberID, member := e.user("member", false)
	_, local := e.user("local", false)
	now := time.Now().Unix()
	for _, u := range []struct{ id, sub string }{{memberID, "sub-member"}, {rootID, "sub-root"}} {
		e.exec(`INSERT INTO identities (issuer, subject, user_id, created_at, last_login_at, checked_at) VALUES ('https://id.test', ?, ?, ?, ?, ?)`,
			u.sub, u.id, now, now, now)
	}
	setCatalog("S", "", source.Catalog{Items: []source.Item{
		{ID: "film", Kind: source.KindMovie, Title: "Streamed film", ProviderIDs: source.ProviderIDs{"tmdb": "101", "imdb": "tt1"}},
		{ID: "show", Kind: source.KindSeries, Title: "Streamed show", ProviderIDs: source.ProviderIDs{"tmdb": "202"}},
		{ID: "noid", Kind: source.KindMovie, Title: "No TMDB", ProviderIDs: source.ProviderIDs{"imdb": "tt2"}},
		{ID: "chan", Kind: source.KindChannel, Title: "A channel"},
	}})
	setCatalog("L", "acct", source.Catalog{Items: []source.Item{
		{ID: "owned", Kind: source.KindMovie, Title: "Owned film", ProviderIDs: source.ProviderIDs{"tmdb": "303"}},
		// A STRM file the library relays (the Discover catalog's).
		{ID: "strm", Kind: source.KindMovie, Title: "Discover film", Remote: true, ProviderIDs: source.ProviderIDs{"tmdb": "404"}},
	}})
	s := e.source(root, "fake", "S", map[string]any{"url": "http://192.0.2.1/s"})
	l := e.source(root, "fakeuser", "L", map[string]any{"url": "http://192.0.2.1/l"})
	expect(t, e.do("PUT", "/api/v1/admin/sources/"+l+"/accounts/"+memberID, root, map[string]any{"account_id": "acct"}), http.StatusOK, "")
	e.index()
	ref := func(src, item string) string { return source.Ref{Source: src, Item: item}.String() }
	detailKeep := func(tok, r string) bool {
		w := e.do("GET", "/api/v1/items/"+r, tok, nil)
		expect(t, w, http.StatusOK, "")
		return decode[Detail](t, w).Keep
	}

	// Offered for a streamed film and series with a TMDB ID, to a member
	// who signs in through the provider; never for a library's film, a
	// channel, a title without a TMDB ID, or a local account.
	if !detailKeep(member, ref(s, "film")) || !detailKeep(member, ref(s, "show")) {
		t.Fatal("not offered")
	}
	for _, r := range []string{ref(s, "noid"), ref(s, "chan"), ref(l, "owned")} {
		if detailKeep(member, r) {
			t.Fatalf("offered for %s", r)
		}
		expect(t, e.do("GET", "/api/v1/items/"+r+"/keep", member, nil), http.StatusNotFound, "not_found")
	}
	// A stream a library relays can be kept, though the library's own
	// file can't.
	if !detailKeep(member, ref(l, "strm")) {
		t.Fatal("not offered for a library's stream")
	}
	expect(t, e.do("GET", "/api/v1/items/"+ref(l, "strm")+"/keep", member, nil), http.StatusOK, "")
	if detailKeep(local, ref(s, "film")) {
		t.Fatal("offered to a local account")
	}
	expect(t, e.do("POST", "/api/v1/items/"+ref(s, "film")+"/keep", local, nil), http.StatusForbidden, "keep_no_account")

	w := e.do("GET", "/api/v1/items/"+ref(s, "show")+"/keep", member, nil)
	expect(t, w, http.StatusOK, "")
	if k := decode[Keep](t, w); k.State != "available" {
		t.Fatalf("show %+v", k)
	}
	w = e.do("GET", "/api/v1/items/"+ref(s, "film")+"/keep", member, nil)
	if k := decode[Keep](t, w); k.State != "none" {
		t.Fatalf("film %+v", k)
	}
	// Asked as the member themselves.
	w = e.do("POST", "/api/v1/items/"+ref(s, "film")+"/keep", member, nil)
	expect(t, w, http.StatusOK, "")
	if k := decode[Keep](t, w); k.State != "requested" {
		t.Fatalf("after %+v", k)
	}
	// Asking again, by anyone, asks nothing more.
	expect(t, e.do("POST", "/api/v1/items/"+ref(s, "film")+"/keep", root, nil), http.StatusOK, "")
	proxy.mu.Lock()
	if strings.Join(proxy.requests, ",") != "sub-member movie 101" {
		t.Fatalf("requests %v", proxy.requests)
	}
	proxy.refuse = true
	proxy.mu.Unlock()
	expect(t, e.do("POST", "/api/v1/items/"+ref(s, "show")+"/keep", root, nil), http.StatusForbidden, "keep_no_account")

	proxy.mu.Lock()
	proxy.refuse = false
	proxy.mu.Unlock()
	srv.Close()
	w = e.do("GET", "/api/v1/items/"+ref(s, "noid"), member, nil) // still fine without Seerr
	expect(t, w, http.StatusOK, "")
	expect(t, e.do("POST", "/api/v1/items/"+ref(s, "show")+"/keep", member, nil), http.StatusBadGateway, "keep_unavailable")
	assertNoSecrets(t, e.logs.String(), "proxy-s3cret")
}

func TestKeepOff(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	setCatalog("S2", "", source.Catalog{Items: []source.Item{
		{ID: "film", Kind: source.KindMovie, Title: "Streamed film", ProviderIDs: source.ProviderIDs{"tmdb": "101"}},
	}})
	s := e.source(root, "fake", "S2", map[string]any{"url": "http://192.0.2.1/s"})
	e.index()
	r := source.Ref{Source: s, Item: "film"}.String()
	w := e.do("GET", "/api/v1/items/"+r, root, nil)
	expect(t, w, http.StatusOK, "")
	if decode[Detail](t, w).Keep {
		t.Fatal("offered while off")
	}
	expect(t, e.do("GET", "/api/v1/items/"+r+"/keep", root, nil), http.StatusNotFound, "not_found")
}
