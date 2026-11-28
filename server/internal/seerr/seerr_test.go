//go:build seerr

package seerr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var now = time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)

// fakeProxy stands for the operator's proxy: titles by path, and the
// requests made, with the headers they came with.
type fakeProxy struct {
	mu       sync.Mutex
	titles   map[string]map[string]any
	calls    []*http.Request
	bodies   []map[string]any
	noUser   bool
	quota    bool
	down     bool
	conflict bool
}

func (f *fakeProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r)
	switch {
	case f.down:
		w.WriteHeader(http.StatusBadGateway)
		return
	case f.noUser:
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(map[string]string{"message": "no Seerr user"})
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/seerr/api/v1/request" {
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		f.bodies = append(f.bodies, b)
		if f.quota {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if f.conflict {
			w.WriteHeader(http.StatusConflict)
			return
		}
		kind, _ := b["mediaType"].(string)
		id, _ := b["mediaId"].(float64)
		p := "/seerr/api/v1/" + kind + "/" + jsonNum(id)
		if f.titles[p] == nil {
			f.titles[p] = map[string]any{}
		}
		f.titles[p]["mediaInfo"] = map[string]any{"status": statusProcessing}
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{}`))
		return
	}
	t, ok := f.titles[r.URL.Path]
	if r.Method != http.MethodGet || !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	json.NewEncoder(w).Encode(t)
}

func jsonNum(f float64) string { b, _ := json.Marshal(f); return string(b) }

func newClient(t *testing.T, p *fakeProxy) *Client {
	t.Helper()
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	tf := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tf, []byte("k3y-s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := New(Options{URL: srv.URL + "/seerr/", TokenFile: tf, Now: func() time.Time { return now }})
	if err != nil || c == nil {
		t.Fatalf("New: %v %v", c, err)
	}
	return c
}

var member = Member{Subject: "sub-1", Email: "m@example.test", Username: "member"}

func TestOff(t *testing.T) {
	for _, o := range []Options{{}, {URL: "http://x"}, {TokenFile: "/t"}} {
		if c, err := New(o); c != nil || err != nil {
			t.Fatalf("%+v: %v %v", o, c, err)
		}
	}
	for _, u := range []string{"ftp://x", "http://u:p@x", "http://x?k=1", "x"} {
		if _, err := New(Options{URL: u, TokenFile: "/t"}); err == nil {
			t.Fatalf("%s accepted", u)
		}
	}
}

func TestStates(t *testing.T) {
	rel := func(typ int, date string) map[string]any {
		return map[string]any{"results": []any{map[string]any{"release_dates": []any{map[string]any{"type": typ, "release_date": date}}}}}
	}
	cases := []struct {
		name  string
		kind  Kind
		title map[string]any
		want  Status
	}{
		{"never asked", Movie, map[string]any{}, Status{State: None}},
		{"unknown", Movie, map[string]any{"mediaInfo": map[string]any{"status": 1}}, Status{State: None}},
		{"deleted", Movie, map[string]any{"mediaInfo": map[string]any{"status": 7}}, Status{State: None}},
		{"available", Movie, map[string]any{"mediaInfo": map[string]any{"status": 5}}, Status{State: Available}},
		{"partial", TV, map[string]any{"mediaInfo": map[string]any{"status": 4}}, Status{State: Partial}},
		{"blocked", Movie, map[string]any{"mediaInfo": map[string]any{"status": 6}}, Status{State: Blocked}},
		{"digital out", Movie, map[string]any{"mediaInfo": map[string]any{"status": 3}, "releases": rel(4, "2026-10-01T00:00:00.000Z")}, Status{State: Requested}},
		{"digital coming", Movie, map[string]any{"mediaInfo": map[string]any{"status": 3}, "releaseDate": "2026-11-01",
			"releases": rel(4, "2027-01-12T00:00:00.000Z")}, Status{State: Waiting, Release: time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC)}},
		{"theatrical only, new", Movie, map[string]any{"mediaInfo": map[string]any{"status": 2}, "releaseDate": "2026-11-01",
			"releases": rel(3, "2026-11-01T00:00:00.000Z")}, Status{State: Waiting}},
		{"theatrical only, old", Movie, map[string]any{"mediaInfo": map[string]any{"status": 3}, "releaseDate": "2025-01-01"}, Status{State: Requested}},
		{"series aired", TV, map[string]any{"mediaInfo": map[string]any{"status": 3}, "firstAirDate": "2020-01-01"}, Status{State: Requested}},
		{"proxy: downloading", Movie, map[string]any{"mediaInfo": map[string]any{"status": 3}, "homelab": map[string]any{"status": "downloading"}}, Status{State: Requested}},
		{"proxy: stuck", Movie, map[string]any{"mediaInfo": map[string]any{"status": 3}, "releases": rel(4, "2026-10-01T00:00:00.000Z"),
			"homelab": map[string]any{"status": "waiting for a release"}}, Status{State: Waiting}},
		{"proxy: not out", Movie, map[string]any{"mediaInfo": map[string]any{"status": 3}, "releases": rel(4, "2027-01-12T00:00:00.000Z"),
			"homelab": map[string]any{"status": "not released yet"}}, Status{State: Waiting, Release: time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC)}},
		{"proxy: partly", TV, map[string]any{"homelab": map[string]any{"status": "partly available"}}, Status{State: Partial}},
		{"proxy: unknown word", Movie, map[string]any{"mediaInfo": map[string]any{"status": 5}, "homelab": map[string]any{"status": "new"}}, Status{State: Available}},
		{"series to come", TV, map[string]any{"mediaInfo": map[string]any{"status": 3}, "firstAirDate": "2027-03-01"},
			Status{State: Waiting, Release: time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)}},
	}
	for _, tc := range cases {
		p := &fakeProxy{titles: map[string]map[string]any{"/seerr/api/v1/" + string(tc.kind) + "/7": tc.title}}
		got, err := newClient(t, p).Status(context.Background(), member, tc.kind, 7)
		if err != nil || !got.Release.Equal(tc.want.Release) || got.State != tc.want.State {
			t.Errorf("%s: %+v %v, want %+v", tc.name, got, err, tc.want)
		}
	}
}

func TestRequestAsMember(t *testing.T) {
	p := &fakeProxy{titles: map[string]map[string]any{"/seerr/api/v1/tv/9": {"firstAirDate": "2020-01-01"}}}
	c := newClient(t, p)
	ctx := context.Background()
	if st, err := c.Status(ctx, member, TV, 9); err != nil || st.State != None {
		t.Fatalf("before: %+v %v", st, err)
	}
	st, err := c.Request(ctx, member, TV, 9)
	if err != nil || st.State != Requested {
		t.Fatalf("after: %+v %v", st, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.bodies) != 1 || p.bodies[0]["mediaType"] != "tv" || p.bodies[0]["mediaId"] != 9.0 || p.bodies[0]["seasons"] != "all" {
		t.Fatalf("bodies %+v", p.bodies)
	}
	if _, has := p.bodies[0]["userId"]; has {
		t.Fatal("Reeltinee named a user ID")
	}
	for _, r := range p.calls {
		if r.Header.Get("X-Api-Key") != "k3y-s3cret" || r.Header.Get("X-Reeltinee-User-Subject") != "sub-1" ||
			r.Header.Get("X-Reeltinee-User-Email") != "m@example.test" || r.Header.Get("X-Reeltinee-User-Name") != "member" {
			t.Fatalf("headers %v", r.Header)
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			t.Fatalf("method %s", r.Method)
		}
	}
}

func TestRequestLeavesAskedTitlesAlone(t *testing.T) {
	p := &fakeProxy{titles: map[string]map[string]any{"/seerr/api/v1/movie/5": {"mediaInfo": map[string]any{"status": 5}}}}
	st, err := newClient(t, p).Request(context.Background(), member, Movie, 5)
	if err != nil || st.State != Available || len(p.bodies) != 0 {
		t.Fatalf("%+v %v %v", st, err, p.bodies)
	}
	// The member's limit is spent.
	p = &fakeProxy{titles: map[string]map[string]any{"/seerr/api/v1/movie/5": {}}, quota: true}
	if _, err := newClient(t, p).Request(context.Background(), member, Movie, 5); !errors.Is(err, ErrQuota) {
		t.Fatal(err)
	}
	// Someone asked meanwhile: 409 is fine.
	p = &fakeProxy{titles: map[string]map[string]any{"/seerr/api/v1/movie/5": {}}, conflict: true}
	if _, err := newClient(t, p).Request(context.Background(), member, Movie, 5); err != nil {
		t.Fatal(err)
	}
}

func TestCache(t *testing.T) {
	p := &fakeProxy{titles: map[string]map[string]any{"/seerr/api/v1/movie/5": {}}}
	c := newClient(t, p)
	t0 := now
	c.now = func() time.Time { return t0 }
	ctx := context.Background()
	c.Status(ctx, member, Movie, 5)
	c.Status(ctx, member, Movie, 5)
	if len(p.calls) != 1 {
		t.Fatalf("calls %d", len(p.calls))
	}
	// Another member asks for themselves.
	c.Status(ctx, Member{Subject: "sub-2"}, Movie, 5)
	t0 = t0.Add(keepFor)
	c.Status(ctx, member, Movie, 5)
	if len(p.calls) != 3 {
		t.Fatalf("calls %d", len(p.calls))
	}
}

func TestErrors(t *testing.T) {
	ctx := context.Background()
	c := newClient(t, &fakeProxy{noUser: true})
	if _, err := c.Status(ctx, member, Movie, 1); !errors.Is(err, ErrNoAccount) {
		t.Fatal(err)
	}
	c = newClient(t, &fakeProxy{down: true})
	_, err := c.Status(ctx, member, Movie, 1)
	if !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "s3cret") {
		t.Fatal(err)
	}
	c = newClient(t, &fakeProxy{titles: map[string]map[string]any{}})
	if _, err := c.Status(ctx, member, Movie, 1); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := c.Status(ctx, Member{}, Movie, 1); !errors.Is(err, ErrNoAccount) {
		t.Fatal(err)
	}
	os.WriteFile(c.tokenFile, nil, 0o600)
	if _, err := c.Status(ctx, Member{Subject: "x"}, Movie, 1); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
}

func TestNoRedirects(t *testing.T) {
	var leaked bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked = r.Header.Get("X-Api-Key") != "" }))
	defer other.Close()
	c := newClient(t, &fakeProxy{})
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))
	defer srv.Close()
	c.base.Scheme, c.base.Host = "http", strings.TrimPrefix(srv.URL, "http://")
	if _, err := c.Status(context.Background(), member, Movie, 1); !errors.Is(err, ErrUnavailable) || leaked {
		t.Fatalf("%v leaked=%v", err, leaked)
	}
}
