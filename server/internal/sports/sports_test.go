package sports

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)

func prog(title, sub string, cats ...string) Program {
	return Program{Title: title, Subtitle: sub, Categories: cats, Start: t0, Stop: t0.Add(3 * time.Hour)}
}

func TestParse(t *testing.T) {
	cases := []struct {
		p      Program
		ok     bool
		sport  string
		league string
		teams  [2]string
		home   bool
		live   bool
	}{
		{prog("NFL Football", "Chicago Bears at Green Bay Packers", "Sports event", "Football"), true, Football, "NFL Football", [2]string{"Chicago Bears", "Green Bay Packers"}, true, false},
		{prog("NBA: Lakers vs. Celtics", ""), true, Basketball, "NBA", [2]string{"Lakers", "Celtics"}, false, false},
		{prog("Premier League: Arsenal v Chelsea", ""), true, Soccer, "Premier League", [2]string{"Arsenal", "Chelsea"}, false, false},
		{prog("LIVE: NHL Hockey", "Bruins @ Rangers (Live)"), true, Hockey, "NHL Hockey", [2]string{"Bruins", "Rangers"}, true, true},
		{prog("College Football", "#5 Ohio State at Michigan - Week 14"), true, Football, "College Football", [2]string{"Ohio State", "Michigan"}, true, false},
		{prog("Arsenal v Chelsea", "", "Sports"), true, Soccer, "Soccer", [2]string{"Arsenal", "Chelsea"}, false, false},
		{prog("Football", "Dallas Cowboys at Seattle Seahawks"), true, Football, "Football", [2]string{"Dallas Cowboys", "Seattle Seahawks"}, true, false},
		// Not games.
		{prog("NFL Highlights", "Bears at Packers"), false, "", "", [2]string{}, false, false},
		{prog("Pregame: Bears vs. Packers", ""), false, "", "", [2]string{}, false, false},
		{prog("Alien vs. Predator", "", "Movie"), false, "", "", [2]string{}, false, false},
		{prog("Kramer vs. Kramer", ""), false, "", "", [2]string{}, false, false},
		{prog("SportsCenter", "", "Sports"), false, "", "", [2]string{}, false, false},
		{Program{Title: "NBA: Lakers vs. Celtics", Start: t0, Stop: t0.Add(20 * time.Minute)}, false, "", "", [2]string{}, false, false},
	}
	for _, c := range cases {
		m, ok := Parse(c.p)
		if ok != c.ok {
			t.Errorf("%q / %q: ok = %v, want %v (%+v)", c.p.Title, c.p.Subtitle, ok, c.ok, m)
			continue
		}
		if !ok {
			continue
		}
		if m.Sport != c.sport || m.League != c.league || m.Teams != c.teams || m.Home != c.home || m.Live != c.live {
			t.Errorf("%q / %q: got %+v", c.p.Title, c.p.Subtitle, m)
		}
	}
}

func TestSameTeam(t *testing.T) {
	yes := [][2]string{{"Packers", "Green Bay Packers"}, {"Green Bay", "Green Bay Packers"}, {"Arsenal FC", "Arsenal"},
		{"Atlético Madrid", "Atletico Madrid"}, {"GB", "gb"}}
	no := [][2]string{{"GB", "Green Bay Packers"}, {"Lakers", "Clippers"}, {"New York Rangers", "New York Giants"}}
	for _, p := range yes {
		if !SameTeam(p[0], p[1]) {
			t.Errorf("SameTeam(%q, %q) = false", p[0], p[1])
		}
	}
	for _, p := range no {
		if SameTeam(p[0], p[1]) {
			t.Errorf("SameTeam(%q, %q) = true", p[0], p[1])
		}
	}
}

func airing(ch string, title, sub string, start time.Time) Airing {
	p := Program{Title: title, Subtitle: sub, Start: start, Stop: start.Add(3 * time.Hour)}
	m, ok := Parse(p)
	if !ok {
		panic("not a game: " + title + " " + sub)
	}
	return Airing{Channel: ch, Program: p, Match: m}
}

func TestGroupAndAttach(t *testing.T) {
	games := Group([]Airing{
		airing("12", "NFL Football", "Chicago Bears at Green Bay Packers", t0),
		airing("48", "NFL: Bears vs Packers", "", t0.Add(30*time.Minute)),
		airing("31", "NBA: Lakers vs. Celtics", "", t0.Add(time.Hour)),
		// The same teams a week later are another game.
		airing("12", "NFL Football", "Chicago Bears at Green Bay Packers", t0.Add(7*24*time.Hour)),
	})
	if len(games) != 3 {
		t.Fatalf("games = %d, want 3", len(games))
	}
	g := games[0]
	if len(g.Airings) != 2 || g.Teams != [2]string{"Chicago Bears", "Green Bay Packers"} || !g.Home {
		t.Fatalf("first game = %+v", g)
	}
	if games[0].ID == games[2].ID {
		t.Error("two weeks' games share an ID")
	}
	evs := []Event{
		{Ref: "nfl/1", Sport: Football, Start: t0.Add(25 * time.Minute), State: StateLive,
			Teams: [2]EventTeam{{Name: "Chicago Bears", Short: "Bears", Location: "Chicago", Nickname: "Bears", Abbr: "CHI", Score: "17"},
				{Name: "Green Bay Packers", Short: "Packers", Location: "Green Bay", Nickname: "Packers", Abbr: "GB", Score: "24"}}},
		{Ref: "nba/2", Sport: Basketball, Start: t0.Add(time.Hour),
			Teams: [2]EventTeam{{Name: "Boston Celtics", Nickname: "Celtics", Location: "Boston"}, {Name: "Los Angeles Lakers", Nickname: "Lakers", Location: "Los Angeles"}}},
		{Ref: "nhl/3", Sport: Hockey, Start: t0, Teams: [2]EventTeam{{Name: "Boston Bruins"}, {Name: "New York Rangers"}}},
	}
	left := Attach(games, evs)
	if len(left) != 1 || left[0].Ref != "nhl/3" {
		t.Fatalf("unmatched = %+v", left)
	}
	if games[0].Event == nil || games[0].Event.Ref != "nfl/1" || games[1].Event == nil || games[1].Event.Ref != "nba/2" {
		t.Fatalf("attached: %+v %+v", games[0].Event, games[1].Event)
	}
	// The event's order (away, home) wins.
	if games[1].Teams != [2]string{"Boston Celtics", "Los Angeles Lakers"} {
		t.Errorf("teams = %v", games[1].Teams)
	}
	if games[2].Event != nil {
		t.Error("next week's game matched today's event")
	}
	if st := games[0].State(t0.Add(-time.Hour)); st != StateLive {
		t.Errorf("state = %s, want the event's live", st)
	}
	if st := games[2].State(t0); st != StatePre {
		t.Errorf("state = %s, want pre", st)
	}
}

const boardJSON = `{"events":[{"id":"401","date":"2026-12-13T18:25Z","competitions":[{"competitors":[
 {"homeAway":"home","score":"24","winner":false,"team":{"id":"9","location":"Green Bay","name":"Packers","abbreviation":"GB","displayName":"Green Bay Packers","shortDisplayName":"Packers","color":"203731"}},
 {"homeAway":"away","score":"17","team":{"id":"3","location":"Chicago","name":"Bears","abbreviation":"CHI","displayName":"Chicago Bears","shortDisplayName":"Bears","color":"0B162A"}}],
 "status":{"displayClock":"4:12","period":3,"type":{"state":"in","detail":"4:12 - 3rd Quarter","shortDetail":"4:12 - 3rd"}}}]},
 {"id":"402","date":"2026-12-14T01:20Z","competitions":[{"competitors":[
 {"homeAway":"home","score":"0","team":{"displayName":"Seattle Seahawks"}},{"homeAway":"away","score":"0","team":{"displayName":"Dallas Cowboys"}}],
 "status":{"type":{"state":"pre","shortDetail":"12/13 - 8:20 PM EST"}}}]}]}`

const summary = `{"boxscore":{"teams":[
 {"homeAway":"away","statistics":[{"name":"thirdDownEff","displayValue":"6-13","value":0.46,"label":"3rd down efficiency"},{"name":"totalYards","displayValue":"276","value":"-","label":"Total Yards"},{"name":"turnovers","displayValue":"3","label":"Turnovers"},{"name":"possessionTime","displayValue":"28:36","label":"Possession"},{"name":"firstDowns","displayValue":"15","label":"1st Downs"}]},
 {"homeAway":"home","statistics":[{"name":"thirdDownEff","displayValue":"4-9","label":"3rd down efficiency"},{"name":"totalYards","displayValue":"336","label":"Total Yards"},{"name":"turnovers","displayValue":"0","label":"Turnovers"},{"name":"possessionTime","displayValue":"31:24","label":"Possession"},{"name":"firstDowns","displayValue":"22","label":"1st Downs"}]}]}}`

func TestESPN(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.String())
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/football/nfl/scoreboard"):
			// As ESPN since December 2026: one day a request, a range is a 400.
			switch r.URL.Query().Get("dates") {
			case "20261213":
				w.Write([]byte(boardJSON))
			case "20261214":
				// The evening game again (ESPN's day is US time): joined once.
				w.Write([]byte(`{"events":[` + boardJSON[strings.Index(boardJSON, `{"id":"402"`):]))
			case "20261215":
				http.Error(w, "busy", http.StatusServiceUnavailable)
			default:
				http.Error(w, `{"code":400,"detail":"Failed to get events endpoint."}`, http.StatusBadRequest)
			}
		case strings.HasSuffix(r.URL.Path, "/football/nfl/summary"):
			w.Write([]byte(summary))
		default:
			http.Error(w, "no", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	p := &ESPN{Base: srv.URL, Client: srv.Client()}
	evs, err := p.Events(context.Background(), []string{"nfl"}, t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 {
		t.Fatalf("events = %+v", evs)
	}
	e := evs[0]
	if e.Ref != "nfl/401" || e.State != StateLive || e.Clock != "4:12" || e.Period != 3 || e.Detail != "4:12 - 3rd" ||
		e.Teams[0].Name != "Chicago Bears" || e.Teams[0].Score != "17" || e.Teams[1].Score != "24" || e.Teams[0].Color != "#0b162a" {
		t.Errorf("event = %+v", e)
	}
	if evs[1].State != StatePre || evs[1].Teams[0].Score != "" || evs[1].Detail != "" {
		t.Errorf("a game not started shows %+v", evs[1])
	}
	// One request a day, the 13th to the 15th; the 15th failing leaves the
	// two days read.
	if len(asked) != 3 {
		t.Fatalf("asked %v", asked)
	}
	for _, day := range []string{"20261213", "20261214", "20261215"} {
		if !slices.ContainsFunc(asked, func(u string) bool { return strings.Contains(u, "dates="+day) && !strings.Contains(u, "-") }) {
			t.Errorf("didn't ask for %s alone: %v", day, asked)
		}
	}
	// Cached: a second call doesn't ask again.
	if _, err := p.Events(context.Background(), []string{"nfl"}, t0); err != nil || len(asked) != 3 {
		t.Errorf("asked %d times, err %v", len(asked), err)
	}
	stats, err := p.Stats(context.Background(), "nfl/401")
	if err != nil {
		t.Fatal(err)
	}
	want := []Stat{{"Total yards", "276", "336", 0.451}, {"Possession", "28:36", "31:24", 0.477}, {"Turnovers", "3", "0", 1}, {"3rd down", "6-13", "4-9", 0.509}}
	if len(stats) != len(want) {
		t.Fatalf("stats = %+v", stats)
	}
	for i := range want {
		if stats[i] != want[i] {
			t.Errorf("stat %d = %+v, want %+v", i, stats[i], want[i])
		}
	}
	if _, err := p.Stats(context.Background(), "nfl/../x"); err == nil {
		t.Error("a bad ref was asked for")
	}
	if _, err := p.Stats(context.Background(), "curling/1"); err == nil {
		t.Error("an unknown league was asked for")
	}
}
