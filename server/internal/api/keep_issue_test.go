//go:build seerr

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/seerr"
	"github.com/reeltinee/reeltinee/internal/source"
)

func TestReportIssue(t *testing.T) {
	var postStatus atomic.Int32
	postStatus.Store(http.StatusCreated)
	var posts atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "proxy-key" || r.Header.Get("X-Reeltinee-User-Subject") != "reporter-subject" {
			t.Error("unexpected proxy credentials or user")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/movie/101":
			w.Write([]byte(`{"mediaInfo":{"id":41}}`))
		case "GET /api/v1/tv/202":
			w.Write([]byte(`{"mediaInfo":{"id":42}}`))
		case "GET /api/v1/movie/303":
			w.Write([]byte(`{"mediaInfo":null}`))
		case "POST /api/v1/issue":
			var body struct {
				IssueType int    `json:"issueType"`
				MediaID   int    `json:"mediaId"`
				Message   string `json:"message"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body.MediaID == 41 {
				if body.IssueType != 2 || body.Message != "detailed audio report" {
					t.Errorf("movie issue %+v", body)
				}
			} else if body.MediaID != 42 || body.IssueType != 3 || body.Message != "" {
				t.Errorf("episode issue %+v", body)
			}
			posts.Add(1)
			w.WriteHeader(int(postStatus.Load()))
		default:
			t.Errorf("unexpected proxy request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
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
	id, member := e.user("reporter", true)
	_, local := e.user("local", false)
	now := time.Now().Unix()
	e.exec(`INSERT INTO identities (issuer, subject, user_id, created_at, last_login_at, checked_at)
		VALUES ('https://id.test', 'reporter-subject', ?, ?, ?, ?)`, id, now, now, now)
	setCatalog("Report", "", source.Catalog{Items: []source.Item{
		{ID: "film", Kind: source.KindMovie, Title: "Film", ProviderIDs: source.ProviderIDs{"tmdb": "101"}},
		{ID: "missing", Kind: source.KindMovie, Title: "Missing", ProviderIDs: source.ProviderIDs{"tmdb": "303"}},
		{ID: "noid", Kind: source.KindMovie, Title: "Without TMDB"},
		{ID: "show", Kind: source.KindSeries, Title: "Show", ProviderIDs: source.ProviderIDs{"tmdb": "202"}},
		{ID: "season", Kind: source.KindSeason, ParentID: "show", Title: "Season"},
		{ID: "ep", Kind: source.KindEpisode, ParentID: "season", Title: "Episode", ProviderIDs: source.ProviderIDs{"tmdb": "404"}},
	}})
	src := e.source(member, "fake", "Report", map[string]any{"url": "http://192.0.2.1/report"})
	e.index()
	path := func(id string) string {
		return "/api/v1/items/" + (source.Ref{Source: src, Item: id}).String()
	}
	for _, tt := range []struct {
		id, token string
		offered   bool
	}{{"film", member, true}, {"ep", member, true}, {"noid", member, false}, {"film", local, false}} {
		w := e.do("GET", path(tt.id), tt.token, nil)
		expect(t, w, http.StatusOK, "")
		if got := decode[Detail](t, w).ReportIssue; got != tt.offered {
			t.Errorf("%s: report_issue = %t", tt.id, got)
		}
	}

	submit := func(id, token string, body map[string]any, status int, code string) {
		t.Helper()
		w := e.do("POST", path(id)+"/issue", token, body)
		expect(t, w, status, code)
		if status == http.StatusCreated && !decode[map[string]bool](t, w)["ok"] {
			t.Error("missing issue acknowledgment")
		}
	}
	audio := map[string]any{"type": "audio", "message": "  detailed audio report  "}
	subtitles := map[string]any{"type": "subtitles"}
	submit("film", member, audio, http.StatusCreated, "")
	submit("ep", member, subtitles, http.StatusCreated, "")
	submit("missing", member, subtitles, http.StatusNotFound, "not_in_seerr")
	submit("film", local, audio, http.StatusForbidden, "no_seerr_user")
	submit("film", member, map[string]any{"type": "sound"}, http.StatusBadRequest, "bad_request")
	submit("film", member, map[string]any{"type": "video", "message": strings.Repeat("é", 501)}, http.StatusBadRequest, "bad_request")
	if got := posts.Load(); got != 2 {
		t.Fatalf("sent %d reports, want 2", got)
	}
	postStatus.Store(http.StatusForbidden)
	submit("film", member, audio, http.StatusForbidden, "no_seerr_user")
	postStatus.Store(http.StatusNotFound)
	submit("film", member, audio, http.StatusBadGateway, "seerr_unavailable")
	assertNoSecrets(t, e.logs.String(), "proxy-key", "detailed audio report")
}
