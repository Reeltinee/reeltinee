package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/sports"
)

func TestSportsView(t *testing.T) {
	e := newEnv(t)
	_, admin := e.user("root", true)
	_, ann := e.user("ann", false)
	e.source(admin, "fakeguide", "sportsfeed", map[string]any{"url": "http://192.0.2.1"})
	setCatalog("sportsfeed", "", source.Catalog{
		Categories: []source.Category{{ID: "sports", Kind: source.KindChannel, Name: "Sports"}},
		Items: []source.Item{
			{ID: "c12", Kind: source.KindChannel, Category: "sports", Title: "Sports One", Number: 12, EPGID: "one.us"},
			{ID: "c13", Kind: source.KindChannel, Category: "sports", Title: "Sports One HD", Number: 13, EPGID: "one.us"},
			{ID: "c48", Kind: source.KindChannel, Category: "sports", Title: "Metro East", Number: 48, EPGID: "metro.us"},
			{ID: "c31", Kind: source.KindChannel, Category: "sports", Title: "Hoops Central", Number: 31, EPGID: "hoops.us"},
			{ID: "c5", Kind: source.KindChannel, Category: "sports", Title: "News", Number: 5, EPGID: "news.us"},
		},
	})
	now := time.Now().Truncate(time.Minute)
	prog := func(epg, title, sub string, from, to time.Duration) source.Programme {
		return source.Programme{EPGID: epg, Title: title, Subtitle: sub, Start: now.Add(from), Stop: now.Add(to)}
	}
	fakeMu.Lock()
	fakeGuides["sportsfeed"] = []source.Programme{
		prog("one.us", "NFL Football", "Harbor City Gulls at Ridgeback Foxes", -90*time.Minute, 90*time.Minute),
		prog("metro.us", "Gulls at Foxes", "", -80*time.Minute, 100*time.Minute),
		prog("hoops.us", "Pro Basketball: Lakeshore Comets vs. Summit Elks", "", 3*time.Hour, 6*time.Hour),
		prog("hoops.us", "Basketball Highlights", "", -time.Hour, 0),
		prog("news.us", "Evening News", "", 0, time.Hour),
		prog("hoops.us", "Pro Basketball: Northgate Owls vs. Bayside Rays", "", -5*time.Hour, -3*time.Hour),
	}
	fakeGuides["sportsfeed"][1].Categories = []string{"Sports"}
	fakeMu.Unlock()
	e.index()
	defer e.svc.guides.fetchWG.Wait()

	// Scores off: games from the guide alone.
	w := e.do("GET", "/api/v1/sports", ann, nil)
	expect(t, w, http.StatusOK, "")
	v := decode[SportsView](t, w)
	if v.ScoresSource != "" || len(v.Games) != 2 {
		t.Fatalf("view %+v", v)
	}
	g := v.Games[0]
	if g.State != "live" || g.Sport != sports.Football || g.Scored || g.Teams[0].Name != "Harbor City Gulls" || g.Teams[1].Abbr != "RF" {
		t.Errorf("game %+v", g)
	}
	var chans []string
	for _, c := range g.Channels {
		chans = append(chans, c.Channel.Title)
	}
	if strings.Join(chans, ",") != "Sports One HD,Sports One,Metro East" {
		t.Errorf("channels %v", chans)
	}
	if v.Games[1].State != "pre" || v.Games[1].Sport != sports.Basketball || v.Games[1].Teams[0].Score != "" {
		t.Errorf("later %+v", v.Games[1])
	}
	if strings.Join(v.Sports, ",") != "football,basketball" {
		t.Errorf("sports %v", v.Sports)
	}
	w = e.do("GET", "/api/v1/sports?live=1", ann, nil)
	if v := decode[SportsView](t, w); len(v.Games) != 1 {
		t.Errorf("live only: %d games", len(v.Games))
	}
	// Finals only when asked for: the game that ended, with its channel.
	if v.Finals != nil {
		t.Errorf("finals unasked: %+v", v.Finals)
	}
	v = decode[SportsView](t, e.do("GET", "/api/v1/sports?finals=1", ann, nil))
	if len(v.Games) != 2 || len(v.Finals) != 1 {
		t.Fatalf("finals view %+v", v)
	}
	if f := v.Finals[0]; f.State != "post" || f.Teams[0].Name != "Northgate Owls" || len(f.Channels) != 1 || f.Channels[0].Live ||
		f.Channels[0].Channel.Title != "Hoops Central" || f.ID == v.Games[1].ID {
		t.Errorf("final %+v", f)
	}
	if v := decode[SportsView](t, e.do("GET", "/api/v1/sports?finals=1&sport=football", ann, nil)); len(v.Finals) != 0 {
		t.Errorf("football finals %+v", v.Finals)
	}

	// Follow a team, hide a channel.
	w = e.do("PATCH", "/api/v1/me/preferences", ann, map[string]any{
		"sports_teams":       []map[string]string{{"name": "Gulls", "color": "#1F6F8B"}},
		"sports_hide_scores": true,
		"hidden_channels":    []string{g.Channels[2].Channel.Ref},
	})
	expect(t, w, http.StatusOK, "")
	if p := decode[Preferences](t, w); len(p.SportsTeams) != 1 || p.SportsTeams[0].Color != "#1f6f8b" || !p.SportsHideScores {
		t.Errorf("prefs %+v", p)
	}
	w = e.do("PATCH", "/api/v1/me/preferences", ann, map[string]any{"sports_teams": []map[string]string{{"name": ""}}})
	expect(t, w, http.StatusBadRequest, "")
	v = decode[SportsView](t, e.do("GET", "/api/v1/sports", ann, nil))
	if g := v.Games[0]; !g.Followed || !g.Teams[0].Followed || g.Teams[1].Followed || len(g.Channels) != 2 {
		t.Errorf("followed game %+v", g)
	}
	tl := decode[SportsTeamsList](t, e.do("GET", "/api/v1/sports/teams", ann, nil))
	if len(tl.Teams) != 4 || tl.Teams[0].Sport != sports.Football || !tl.Teams[0].Followed {
		t.Errorf("teams %+v", tl.Teams)
	}

	// Scores on: an admin picks ESPN; the game takes its score.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/football/nfl/scoreboard"):
			w.Write([]byte(`{"events":[{"id":"77","date":"` + now.Add(-75*time.Minute).UTC().Format(time.RFC3339) + `","competitions":[{"competitors":[
 {"homeAway":"home","score":"17","team":{"displayName":"Ridgeback Foxes","shortDisplayName":"Foxes","name":"Foxes","location":"Ridgeback","abbreviation":"RBF","color":"c8553d","logo":"https://a.espncdn.com/i/teamlogos/nfl/500/rbf.png"}},
 {"homeAway":"away","score":"24","team":{"displayName":"Harbor City Gulls","shortDisplayName":"Gulls","name":"Gulls","location":"Harbor City","abbreviation":"HCG","logo":"https://evil.example/i/teamlogos/nfl/500/hcg.png"}}],
 "status":{"displayClock":"4:12","period":3,"type":{"state":"in","shortDetail":"4:12 - 3rd"}}}]},
 {"id":"70","date":"` + now.Add(-20*time.Hour).UTC().Format(time.RFC3339) + `","competitions":[{"competitors":[
 {"homeAway":"home","score":"10","team":{"displayName":"Coastline Owls","name":"Owls","location":"Coastline","abbreviation":"CO"}},
 {"homeAway":"away","score":"31","winner":true,"team":{"displayName":"Harbor City Gulls","name":"Gulls","location":"Harbor City","abbreviation":"HCG"}}],
 "status":{"period":4,"type":{"state":"post","shortDetail":"Final"}}}]}]}`))
		case strings.HasSuffix(r.URL.Path, "/summary"):
			w.Write([]byte(`{"boxscore":{"teams":[{"homeAway":"away","statistics":[{"name":"totalYards","displayValue":"312"}]},{"homeAway":"home","statistics":[{"name":"totalYards","displayValue":"268"}]}]}}`))
		default:
			w.Write([]byte(`{"events":[]}`))
		}
	}))
	defer srv.Close()
	e.svc.sports.espn = &sports.ESPN{Base: srv.URL, Client: srv.Client()}

	expect(t, e.do("PUT", "/api/v1/admin/settings/sports", ann, map[string]any{"scores_source": "espn"}), http.StatusForbidden, "")
	expect(t, e.do("PUT", "/api/v1/admin/settings/sports", admin, map[string]any{"scores_source": "paid"}), http.StatusBadRequest, "")
	w = e.do("PUT", "/api/v1/admin/settings/sports", admin, map[string]any{"scores_source": "espn"})
	expect(t, w, http.StatusOK, "")
	if b := decode[SportsSettingsBody](t, w); len(b.Settings.Leagues) != len(sports.DefaultLeagues) || len(b.Sources) != 1 {
		t.Errorf("settings %+v", b.Settings)
	}
	w = e.do("PUT", "/api/v1/admin/settings/sports", admin, map[string]any{"scores_source": "espn", "leagues": []string{"nfl"}})
	expect(t, w, http.StatusOK, "")

	v = decode[SportsView](t, e.do("GET", "/api/v1/sports", ann, nil))
	if v.ScoresSource != "espn" || len(v.Games) != 2 {
		t.Fatalf("view %+v", v)
	}
	g = v.Games[0]
	if !g.Scored || g.Event != "nfl/77" || g.Detail != "4:12 - 3rd" || g.Teams[0].Score != "24" || g.Teams[1].Abbr != "RBF" ||
		g.Teams[1].Color != "#c8553d" || !g.HomeKnown || g.League != "NFL" || !g.Teams[0].Followed {
		t.Errorf("scored game %+v", g)
	}
	// A logo on the CDN becomes a logo path; one anywhere else is dropped.
	if g.Teams[1].Logo != "/api/v1/sports/logos/nfl/rbf.png" || g.Teams[0].Logo != "" {
		t.Errorf("logos %q %q", g.Teams[0].Logo, g.Teams[1].Logo)
	}
	// A followed team's finished game no channel showed is a final, with
	// its score; the guide's final stays too, the newest first.
	v = decode[SportsView](t, e.do("GET", "/api/v1/sports?finals=1", ann, nil))
	if len(v.Finals) != 2 || v.Finals[0].Teams[1].Name != "Northgate Owls" && v.Finals[0].Teams[0].Name != "Northgate Owls" {
		t.Fatalf("finals %+v", v.Finals)
	}
	if f := v.Finals[1]; !f.Scored || f.Event != "nfl/70" || f.Teams[0].Score != "31" || !f.Teams[0].Winner || !f.Followed || f.Detail != "Final" {
		t.Errorf("scored final %+v", f)
	}
	w = e.do("GET", "/api/v1/sports/stats?event=nfl/77", ann, nil)
	expect(t, w, http.StatusOK, "")
	if st := decode[SportsStats](t, w); len(st.Stats) != 1 || st.Stats[0].Away != "312" {
		t.Errorf("stats %+v", st)
	}
	// The admin page says where each league's scores came from.
	w = e.do("GET", "/api/v1/admin/settings/sports", admin, nil)
	expect(t, w, http.StatusOK, "")
	if b := decode[SportsSettingsBody](t, w); len(b.Status) != 1 || b.Status[0].League != "nfl" || b.Status[0].Source != "espn" ||
		b.Status[0].SourceName != "ESPN" || b.Status[0].ReadAt == nil || b.Status[0].Error != "" {
		t.Errorf("status %+v", b.Status)
	}
	expect(t, e.do("GET", "/api/v1/sports/stats?event=nba/1", ann, nil), http.StatusNotFound, "")

	// Off again: no scores, and no stats.
	expect(t, e.do("PUT", "/api/v1/admin/settings/sports", admin, map[string]any{"scores_source": ""}), http.StatusOK, "")
	v = decode[SportsView](t, e.do("GET", "/api/v1/sports", ann, nil))
	if v.ScoresSource != "" || v.Games[0].Scored {
		t.Errorf("scores still on: %+v", v.Games[0])
	}
	expect(t, e.do("GET", "/api/v1/sports/stats?event=nfl/77", ann, nil), http.StatusNotFound, "")
}
