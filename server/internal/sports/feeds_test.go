package sports

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// The testdata responses are trimmed from the feeds' real answers on
// 2026-12-10 (the NHL's schedule for 2026-12-08 and score for 2026-12-09;
// MLB's schedule for 2026-09-20), with a few games added in the same shape
// for the states the real days lacked (overtime, extra innings, live,
// scheduled, outside the span).

func serveFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// nhlNow is during the Red Wings at Devils game.
var nhlNow = time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC)

func TestNHL(t *testing.T) {
	body := serveFile(t, "nhle-schedule-2026-12-08.json")
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		if r.URL.Path != "/v1/schedule/2026-12-08" {
			http.NotFound(w, r)
			return
		}
		w.Write(body)
	}))
	defer srv.Close()
	l, _ := LeagueByKey("nhl")
	evs, err := (&NHL{Base: srv.URL, Client: srv.Client()}).Events(context.Background(), l, nhlNow)
	if err != nil {
		t.Fatal(err)
	}
	// The 9th's day from 00:00 UTC to the end of the 11th: not the 8th's
	// 23:00 game, nor the 13th's.
	var refs []string
	for _, e := range evs {
		refs = append(refs, e.Ref)
	}
	if strings.Join(refs, " ") != "nhl/nhle.2026020486 nhl/nhle.2026020496 nhl/nhle.2026020497 nhl/nhle.2026020500" || len(asked) != 1 {
		t.Fatalf("refs %v, asked %v", refs, asked)
	}
	fin, live, ot, fut := evs[0], evs[1], evs[2], evs[3]
	if fin.State != StatePost || fin.Detail != "Final" || fin.Teams[0].Name != "Vegas Golden Knights" || fin.Teams[1].Location != "Montréal" ||
		fin.Teams[0].Score != "5" || fin.Teams[1].Score != "3" || !fin.Teams[0].Winner || fin.Teams[1].Winner || fin.Sport != Hockey || fin.Label != "NHL" {
		t.Errorf("final = %+v", fin)
	}
	if live.State != StateLive || live.Clock != "0:14" || live.Detail != "0:14 - 1st" || live.Period != 1 ||
		live.Teams[0].Abbr != "DET" || live.Teams[0].Score != "1" || live.Teams[1].Score != "4" || live.Teams[1].Winner ||
		!live.Start.Equal(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("live = %+v", live)
	}
	if ot.Detail != "Final/OT" || !ot.Teams[0].Winner {
		t.Errorf("overtime = %+v", ot)
	}
	if fut.State != StatePre || fut.Detail != "" || fut.Period != 0 || fut.Teams[0].Score != "" || fut.Teams[0].Name != "New York Rangers" {
		t.Errorf("future = %+v", fut)
	}
	// Matched to the guide's game as ESPN's events are.
	games := Group([]Airing{airing("5", "NHL Hockey", "Detroit Red Wings at New Jersey Devils", live.Start)})
	if left := Attach(games, evs); len(left) != 3 || games[0].Event == nil || games[0].Event.Ref != live.Ref {
		t.Errorf("not attached: %+v", games[0].Event)
	}
	games = Group([]Airing{airing("6", "NHL Hockey", "Golden Knights vs. Canadiens", fin.Start)})
	if Attach(games, evs); games[0].Event == nil || games[0].Event.Ref != fin.Ref {
		t.Errorf("not attached by nicknames: %+v", games[0].Event)
	}
}

// mlbNow is during the Brewers at Orioles game.
var mlbNow = time.Date(2026, 9, 20, 20, 0, 0, 0, time.UTC)

func TestMLB(t *testing.T) {
	body := serveFile(t, "mlbam-schedule-2026-09-19.json")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/api/v1/schedule" || q.Get("sportId") != "1" || q.Get("startDate") != "2026-09-19" ||
			q.Get("endDate") != "2026-09-22" || q.Get("hydrate") != "linescore,team" {
			http.Error(w, "unexpected "+r.URL.String(), http.StatusBadRequest)
			return
		}
		w.Write(body)
	}))
	defer srv.Close()
	l, _ := LeagueByKey("mlb")
	evs, err := (&MLB{Base: srv.URL, Client: srv.Client()}).Events(context.Background(), l, mlbNow)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 4 {
		t.Fatalf("events = %+v", evs)
	}
	fin, extra, live, pre := evs[0], evs[1], evs[2], evs[3]
	if fin.Ref != "mlb/mlbam.823570" || fin.State != StatePost || fin.Detail != "Final" || fin.Teams[0].Name != "Philadelphia Phillies" ||
		fin.Teams[1].Location != "New York" || fin.Teams[1].Nickname != "Mets" || fin.Teams[0].Score != "7" || !fin.Teams[0].Winner || fin.Sport != Baseball {
		t.Errorf("final = %+v", fin)
	}
	if extra.Detail != "Final/11" {
		t.Errorf("extra innings = %+v", extra)
	}
	if live.State != StateLive || live.Detail != "Mid 7th" || live.Period != 7 || live.Teams[0].Score != "2" || live.Teams[1].Score != "3" {
		t.Errorf("live = %+v", live)
	}
	if pre.State != StatePre || pre.Teams[0].Score != "" || pre.Detail != "" {
		t.Errorf("scheduled = %+v", pre)
	}
	games := Group([]Airing{airing("9", "MLB Baseball", "Milwaukee Brewers at Baltimore Orioles", live.Start)})
	if Attach(games, evs); games[0].Event == nil || games[0].Event.Ref != live.Ref {
		t.Errorf("not attached: %+v", games[0].Event)
	}
}

// TestFallback: ESPN refusing the NHL's scoreboard hands the league to the
// NHL's own feed, while the NFL, with no fallback, still fails; the status
// says where each league's scores came from.
func TestFallback(t *testing.T) {
	nhlBody := serveFile(t, "nhle-schedule-2026-12-08.json")
	var mu sync.Mutex
	feedAsked := 0
	espn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"code":400,"detail":"Failed to get events endpoint."}`, http.StatusBadRequest)
	}))
	defer espn.Close()
	nhle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		feedAsked++
		mu.Unlock()
		w.Write(nhlBody)
	}))
	defer nhle.Close()
	mlb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer mlb.Close()
	p := &ESPN{Base: espn.URL, Client: espn.Client(), Fallbacks: map[string]Feed{
		"nhl": &NHL{Base: nhle.URL, Client: nhle.Client()},
		"mlb": &MLB{Base: mlb.URL, Client: mlb.Client()},
	}}
	evs, err := p.Events(context.Background(), []string{"nhl", "nfl", "mlb"}, nhlNow)
	if err == nil || !strings.Contains(err.Error(), "NFL") || !strings.Contains(err.Error(), "MLB") || strings.Contains(err.Error(), "NHL") {
		t.Errorf("err = %v, want the NFL's and MLB's alone", err)
	}
	if len(evs) != 4 || evs[1].Ref != "nhl/nhle.2026020496" || evs[1].Teams[1].Score != "4" {
		t.Fatalf("events = %+v", evs)
	}
	st := p.Status([]string{"nhl", "nfl", "mlb", "nba"})
	if len(st) != 4 {
		t.Fatalf("status = %+v", st)
	}
	if s := st[0]; s.League != "nhl" || s.Source != "nhle" || s.SourceName != "NHL's own feed" || s.ReadAt == nil ||
		!strings.Contains(s.Error, "ESPN") || !strings.Contains(s.Error, "400") {
		t.Errorf("nhl status = %+v", s)
	}
	if s := st[1]; s.Source != "" || s.ReadAt != nil || s.Error == "" {
		t.Errorf("nfl status = %+v", s)
	}
	if s := st[2]; s.Source != "" || !strings.Contains(s.Error, "ESPN") || !strings.Contains(s.Error, "MLB's own feed") || !strings.Contains(s.Error, "503") {
		t.Errorf("mlb status = %+v", s)
	}
	if s := st[3]; s.Source != "" || s.Error != "" {
		t.Errorf("a league not read = %+v", s)
	}
	// Cached as ESPN's boards are: a second call asks nobody.
	if _, err := p.Events(context.Background(), []string{"nhl"}, nhlNow); err != nil || feedAsked != 1 {
		t.Errorf("feed asked %d times, err %v", feedAsked, err)
	}
	// A feed's event has no quick stats, and isn't asked of ESPN.
	if stats, err := p.Stats(context.Background(), "nhl/nhle.2026020496"); err != nil || len(stats) != 0 || stats == nil {
		t.Errorf("stats = %v, %v", stats, err)
	}
	for _, bad := range []string{"nhl/mlbam.1", "nhl/nhle.", "nhl/nhle.12x", "nfl/nhle.1"} {
		if _, err := p.Stats(context.Background(), bad); err == nil {
			t.Errorf("%s was asked for", bad)
		}
	}
}

// TestFallbackNotNeeded: when ESPN answers, the league's own feed isn't
// read, and the status names ESPN.
func TestFallbackNotNeeded(t *testing.T) {
	espn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"events":[]}`))
	}))
	defer espn.Close()
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the feed was read: %s", r.URL)
	}))
	defer feed.Close()
	p := &ESPN{Base: espn.URL, Client: espn.Client(), Fallbacks: map[string]Feed{"nhl": &NHL{Base: feed.URL, Client: feed.Client()}}}
	if _, err := p.Events(context.Background(), []string{"nhl"}, nhlNow); err != nil {
		t.Fatal(err)
	}
	if s := p.Status([]string{"nhl"})[0]; s.Source != SourceESPN || s.SourceName != "ESPN" || s.Error != "" || s.ReadAt == nil {
		t.Errorf("status = %+v", s)
	}
}

func TestOrdinalAndPeriods(t *testing.T) {
	for n, want := range map[int]string{1: "1st", 2: "2nd", 3: "3rd", 4: "4th", 11: "11th", 12: "12th", 13: "13th", 21: "21st", 22: "22nd"} {
		if got := ordinal(n); got != want {
			t.Errorf("ordinal(%d) = %s", n, got)
		}
	}
	for _, c := range []struct {
		n    int
		typ  string
		want string
	}{{2, "REG", "2nd"}, {4, "OT", "OT"}, {5, "OT", "2OT"}, {5, "SO", "SO"}, {0, "REG", ""}} {
		if got := nhlPeriod(c.n, c.typ); got != c.want {
			t.Errorf("nhlPeriod(%d, %s) = %s, want %s", c.n, c.typ, got, c.want)
		}
	}
}
