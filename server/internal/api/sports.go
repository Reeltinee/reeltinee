package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/sports"
)

// The sports view.
//
// GET /api/v1/sports lists the games on the caller's channels, found in
// the guide (sports.Parse): those on now and those starting in the next
// hours, each with every channel of theirs that shows it. When the admin
// has turned a scores source on (off by default; PUT
// /api/v1/admin/settings/sports), each game the source knows also has its
// score and clock, and GET /api/v1/sports/stats its quick stats. A
// person's followed teams and their no-spoiler switch are preferences
// (sports_teams, sports_hide_scores); the server marks followed teams and
// leaves hiding scores to the clients, which reveal one game on request.

const (
	sportsSettingsKey = "sports"
	// sportsDefaultHours and sportsMaxHours bound how far ahead
	// GET /api/v1/sports looks; teams look sportsTeamsHours ahead.
	sportsDefaultHours = 36
	sportsMaxHours     = 7 * 24
	sportsTeamsHours   = 7 * 24
	maxFollowedTeams   = 100
	maxTeamName        = 60
	// sportsParseCache bounds the parsed-title cache.
	sportsParseCache = 50_000
	// sportsFinalsHours is how far back ?finals=1 looks for games that
	// are over; at most maxFinals are listed.
	sportsFinalsHours = 24
	maxFinals         = 40
)

// Scores sources an admin can pick.
const scoresESPN = "espn"

// FollowedTeam is a team a person follows: its name as the sports view
// showed it, and what helps show it again (abbreviation, color, sport).
type FollowedTeam struct {
	Name  string `json:"name"`
	Abbr  string `json:"abbr,omitempty"`
	Color string `json:"color,omitempty"`
	Sport string `json:"sport,omitempty"`
}

var colorRE = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// followedTeams checks a sports_teams value.
func followedTeams(raw json.RawMessage) ([]FollowedTeam, error) {
	var in []FollowedTeam
	if err := json.Unmarshal(raw, &in); err != nil || in == nil {
		return nil, &userError{"sports_teams must be a list of {name, abbr, color, sport}"}
	}
	if len(in) > maxFollowedTeams {
		return nil, &userError{fmt.Sprintf("sports_teams takes at most %d teams", maxFollowedTeams)}
	}
	out := make([]FollowedTeam, 0, len(in))
	seen := map[string]bool{}
	for _, t := range in {
		t.Name = strings.Join(strings.Fields(t.Name), " ")
		if t.Name == "" || len(t.Name) > maxTeamName || sports.Key(t.Name) == "" {
			return nil, &userError{fmt.Sprintf("sports_teams: each name is 1 to %d bytes", maxTeamName)}
		}
		if len(t.Abbr) > 8 {
			return nil, &userError{"sports_teams: abbr is at most 8 bytes"}
		}
		t.Color = strings.ToLower(t.Color)
		if t.Color != "" && !colorRE.MatchString(t.Color) {
			return nil, &userError{`sports_teams: color is "#rrggbb" or ""`}
		}
		if t.Sport != "" && !slices.Contains(sports.Sports, t.Sport) {
			return nil, &userError{"sports_teams: sport is one of " + strings.Join(sports.Sports, ", ")}
		}
		if k := sports.Key(t.Name); !seen[k] {
			seen[k] = true
			out = append(out, t)
		}
	}
	return out, nil
}

// SportsSettings is the admin's choice of scores source: "" (off) or
// "espn", and the leagues read from it.
type SportsSettings struct {
	ScoresSource string   `json:"scores_source"`
	Leagues      []string `json:"leagues"`
}

// ScoresSourceInfo describes a scores source an admin can pick.
type ScoresSourceInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Note string `json:"note"`
}

// SportsSettingsBody is GET and PUT /api/v1/admin/settings/sports.
type SportsSettingsBody struct {
	Settings SportsSettings     `json:"settings"`
	Sources  []ScoresSourceInfo `json:"sources"`
	Leagues  []sports.League    `json:"leagues"`
	// Error is the last failure reading the source, if its last read
	// failed.
	Error string `json:"error,omitempty"`
	// Status is how each picked league was last read: from ESPN or, when
	// ESPN failed, the league's own feed.
	Status []sports.LeagueStatus `json:"status"`
}

var scoresSources = []ScoresSourceInfo{{ID: scoresESPN, Name: "ESPN scoreboards",
	Note: "ESPN's public scoreboards: free, with no key or account. They are unofficial and undocumented, so they can change or stop without notice. When ESPN can't be read, NHL and MLB scores come from the leagues' own free public feeds, for personal, non-commercial use."}}

// sportsSettings reads the admin's choice; off when there is none.
func (s *Service) sportsSettings(ctx context.Context) (SportsSettings, error) {
	out := SportsSettings{Leagues: []string{}}
	var raw string
	err := s.st.R.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, sportsSettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if json.Unmarshal([]byte(raw), &out) != nil || (out.ScoresSource != "" && out.ScoresSource != scoresESPN) {
		return SportsSettings{Leagues: []string{}}, nil
	}
	out.Leagues = slices.DeleteFunc(out.Leagues, func(k string) bool { _, ok := sports.LeagueByKey(k); return !ok })
	return out, nil
}

func (s *Service) sportsSettingsBody(ctx context.Context) (SportsSettingsBody, error) {
	set, err := s.sportsSettings(ctx)
	return SportsSettingsBody{Settings: set, Sources: scoresSources, Leagues: sports.Leagues, Error: s.sportsErr.get(),
		Status: s.scoresProvider().Status(set.Leagues)}, err
}

func (s *Service) getSportsSettings(w http.ResponseWriter, r *http.Request) {
	out, err := s.sportsSettingsBody(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// putSportsSettings is PUT /api/v1/admin/settings/sports: the whole
// setting. Turning a source on with no leagues picks sports.DefaultLeagues.
func (s *Service) putSportsSettings(w http.ResponseWriter, r *http.Request) {
	var req SportsSettings
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if req.ScoresSource != "" && req.ScoresSource != scoresESPN {
		badRequest(w, `scores_source is "" (off) or "espn"`)
		return
	}
	leagues := []string{}
	for _, k := range req.Leagues {
		if _, ok := sports.LeagueByKey(k); !ok {
			badRequest(w, "unknown league %q", k)
			return
		}
		if !slices.Contains(leagues, k) {
			leagues = append(leagues, k)
		}
	}
	if req.ScoresSource != "" && len(leagues) == 0 {
		leagues = slices.Clone(sports.DefaultLeagues)
	}
	req.Leagues = leagues
	if _, err := s.st.W.ExecContext(r.Context(), `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, sportsSettingsKey, mustJSON(req)); err != nil {
		s.internalError(w, r, err)
		return
	}
	out, err := s.sportsSettingsBody(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// SportsTeam is one side of a game. Score is "" when no source covers
// the game or it hasn't started.
type SportsTeam struct {
	Name  string `json:"name"`
	Short string `json:"short,omitempty"`
	Abbr  string `json:"abbr"`
	Color string `json:"color,omitempty"`
	// Logo is the team's logo (GET /api/v1/sports/logos/...), when the
	// scores source names one; a client draws Abbr without it.
	Logo     string `json:"logo,omitempty"`
	Score    string `json:"score,omitempty"`
	Winner   bool   `json:"winner,omitempty"`
	Followed bool   `json:"followed,omitempty"`
}

// SportsChannel is a channel of the caller's that shows a game, with the
// guide's program for it. Live: the program is on now.
type SportsChannel struct {
	Channel   Item                `json:"channel"`
	Title     string              `json:"title"`
	Subtitle  string              `json:"subtitle,omitempty"`
	Start     time.Time           `json:"start"`
	Stop      time.Time           `json:"stop"`
	Live      bool                `json:"live,omitempty"`
	Catchup   bool                `json:"catchup,omitempty"`
	LiveMark  bool                `json:"live_mark,omitempty"` // the guide marks the program live
	Recording *ProgrammeRecording `json:"recording,omitempty"`
}

// SportsGame is one game. Teams are away then home when HomeKnown, else in
// the guide's order. State is "pre", "live" or "post"; with a scores
// source Detail is its status ("Q3 4:12", "Final"), and Event names the
// game for GET /api/v1/sports/stats. Scored: a scores source covers the
// game. Channels are best first: on now, then the sharpest picture, then
// by number; a followed team's game no channel of the caller's shows has
// none.
type SportsGame struct {
	ID        string          `json:"id"`
	Sport     string          `json:"sport"`
	League    string          `json:"league"`
	Start     time.Time       `json:"start"`
	Stop      time.Time       `json:"stop"`
	State     string          `json:"state"`
	Detail    string          `json:"detail,omitempty"`
	Clock     string          `json:"clock,omitempty"`
	Period    int             `json:"period,omitempty"`
	HomeKnown bool            `json:"home_known,omitempty"`
	Teams     [2]SportsTeam   `json:"teams"`
	Scored    bool            `json:"scored,omitempty"`
	Event     string          `json:"event,omitempty"`
	Followed  bool            `json:"followed,omitempty"`
	Channels  []SportsChannel `json:"channels"`
}

// SportsView is GET /api/v1/sports. ScoresSource is the admin's source, ""
// when scores are off. Sports are those of the games listed, in filter
// order. ScoresError says the source couldn't be read just now (the games
// are still listed, with what is cached). Incomplete: some guide is still
// loading, so ask again shortly. Finals, with ?finals=1 only, are the
// games over in the last sportsFinalsHours, most recent first: those a
// channel of the caller's showed (each channel with its past airing, and
// catchup when it can be played from the start) and followed teams'
// games the scores source knows. A game a channel still shows stays in
// Games instead.
type SportsView struct {
	ScoresSource string       `json:"scores_source"`
	ScoresError  bool         `json:"scores_error,omitempty"`
	Sports       []string     `json:"sports"`
	Games        []SportsGame `json:"games"`
	Finals       []SportsGame `json:"finals,omitempty"`
	Incomplete   bool         `json:"incomplete,omitempty"`
}

// sportsState is the Service's sports view state.
type sportsState struct {
	once  sync.Once
	espn  *sports.ESPN
	mu    sync.Mutex
	parse map[string]parsed
}

type parsed struct {
	m  sports.Matchup
	ok bool
}

// lastError keeps the last scores error for the admin page.
type lastError struct {
	mu  sync.Mutex
	err string
}

func (e *lastError) set(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err == nil {
		e.err = ""
	} else {
		e.err = err.Error()
	}
}

func (e *lastError) get() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.err
}

func (s *Service) scoresProvider() *sports.ESPN {
	s.sports.once.Do(func() {
		if s.sports.espn == nil {
			s.sports.espn = sports.NewESPN()
		}
	})
	return s.sports.espn
}

// parseCached is sports.Parse, remembered by title, episode title,
// categories and length: the guide repeats them across channels and days.
func (s *Service) parseCached(p source.Programme) (sports.Matchup, bool) {
	dur := p.Stop.Sub(p.Start)
	key := p.Title + "\x00" + p.Subtitle + "\x00" + strings.Join(p.Categories, "\x01") + "\x00" + strconv.FormatInt(int64(dur/time.Minute), 10)
	c := &s.sports
	c.mu.Lock()
	if got, ok := c.parse[key]; ok {
		c.mu.Unlock()
		return got.m, got.ok
	}
	c.mu.Unlock()
	m, ok := sports.Parse(sports.Program{Title: p.Title, Subtitle: p.Subtitle, Categories: p.Categories, Start: p.Start, Stop: p.Stop})
	c.mu.Lock()
	if c.parse == nil || len(c.parse) >= sportsParseCache {
		c.parse = map[string]parsed{}
	}
	c.parse[key] = parsed{m, ok}
	c.mu.Unlock()
	return m, ok
}

// airingRef ties a game's airing to the channel and program it came from.
type airingRef struct {
	v  visible
	e  catalog.Entry
	it Item
	p  source.Programme
}

// sportsGames finds the games on a's channels airing in [now, to): every
// program on now or starting before to that Parse reads as a game, grouped,
// with the channels they're on. Channels hidden lists are left out.
func (s *Service) sportsGames(ctx context.Context, a *access, now, to time.Time, hidden map[string]bool) ([]*sports.Game, []airingRef, bool, error) {
	type found struct {
		m sports.Matchup
		p source.Programme
	}
	byEPG := map[catalog.Scope]map[string][]found{}
	epg := map[catalog.Scope][]string{}
	complete := true
	for _, v := range a.sources {
		if !source.Has(v.src, source.Guide) {
			continue
		}
		idx, ok := s.guideFor(ctx, v, a.userID)
		complete = complete && ok
		for k := range idx {
			for _, p := range idx.window(k, now, to) {
				if p.Placeholder {
					continue
				}
				m, ok := s.parseCached(p)
				if !ok {
					continue
				}
				if byEPG[v.scope] == nil {
					byEPG[v.scope] = map[string][]found{}
				}
				if len(byEPG[v.scope][k]) == 0 {
					epg[v.scope] = append(epg[v.scope], k)
				}
				byEPG[v.scope][k] = append(byEPG[v.scope][k], found{m, p})
			}
		}
	}
	if ctx.Err() != nil {
		return nil, nil, complete, ctx.Err()
	}
	var refs []airingRef
	var airings []sports.Airing
	if len(epg) > 0 {
		for _, ids := range epg {
			slices.Sort(ids)
		}
		es, err := s.cat.ChannelsByEPGForSports(ctx, a.catalog, epg, catalog.MaxSportsChannels)
		if err != nil {
			return nil, nil, complete, err
		}
		for _, e := range es {
			v, ok := a.sources[e.Key.SourceID]
			if !ok {
				continue
			}
			it, ok := s.entryJSON(a, e)
			if !ok || hidden[it.Ref] {
				continue
			}
			for _, f := range byEPG[v.scope][strings.ToLower(strings.TrimSpace(e.EPGID))] {
				refs = append(refs, airingRef{v: v, e: e, it: it, p: f.p})
				airings = append(airings, sports.Airing{Channel: strconv.Itoa(len(refs) - 1),
					Program: sports.Program{Title: f.p.Title, Subtitle: f.p.Subtitle, Categories: f.p.Categories, Start: f.p.Start, Stop: f.p.Stop},
					Match:   f.m})
			}
		}
	}
	return sports.Group(airings), refs, complete, nil
}

// sportsHours reads ?hours=.
func sportsHours(w http.ResponseWriter, r *http.Request) (int, bool) {
	h := sportsDefaultHours
	if raw := r.URL.Query().Get("hours"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > sportsMaxHours {
			badRequest(w, "hours is 1 to %d", sportsMaxHours)
			return 0, false
		}
		h = n
	}
	return h, true
}

// sportsView is GET /api/v1/sports[?hours=36][&live=1][&sport=football][&finals=1].
func (s *Service) sportsView(w http.ResponseWriter, r *http.Request) {
	hours, ok := sportsHours(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	onlyLive := q.Get("live") == "1" || q.Get("live") == "true"
	onlySport := q.Get("sport")
	withFinals := !onlyLive && (q.Get("finals") == "1" || q.Get("finals") == "true")
	if onlySport != "" && !slices.Contains(sports.Sports, onlySport) {
		badRequest(w, "sport is one of %s", strings.Join(sports.Sports, ", "))
		return
	}
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	prefs, err := s.preferences(ctx, s.st.R, a.profileID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	set, err := s.sportsSettings(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	now := time.Now()
	hidden := map[string]bool{}
	for _, ref := range prefs.HiddenChannels {
		hidden[ref] = true
	}
	games, refs, complete, err := s.sportsGames(ctx, a, now, now.Add(time.Duration(hours)*time.Hour), hidden)
	if err != nil {
		if ctx.Err() == nil {
			s.internalError(w, r, err)
		}
		return
	}
	out := SportsView{ScoresSource: set.ScoresSource, Sports: []string{}, Games: []SportsGame{}, Incomplete: !complete}
	var extra, evs []sports.Event
	if set.ScoresSource == scoresESPN && len(set.Leagues) > 0 {
		evs, err = s.scoresProvider().Events(ctx, set.Leagues, now)
		s.sportsErr.set(err)
		if err != nil {
			out.ScoresError = true
			s.log.Debug("sports: scores", "err", err)
		}
		extra = sports.Attach(games, evs)
	}
	// A followed team's game that no channel shows is still listed.
	for _, e := range extra {
		if e.State == sports.StatePost || e.Start.After(now.Add(time.Duration(hours)*time.Hour)) {
			continue
		}
		if followedAny(prefs.SportsTeams, e.Teams[0].Name, e.Teams[1].Name) {
			ev := e
			games = append(games, &sports.Game{ID: "e" + strings.ReplaceAll(e.Ref, "/", "-"), Sport: e.Sport, League: e.Label,
				Teams: [2]string{e.Teams[0].Name, e.Teams[1].Name}, Home: true, Start: e.Start, Stop: e.Start.Add(3 * time.Hour), Event: &ev})
		}
	}
	slices.SortStableFunc(games, sports.ByStart(now))
	marks, err := s.guideMarksFor(ctx, a, now.Add(-maxProgramme), now.Add(time.Duration(hours)*time.Hour))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	seenSport := map[string]bool{}
	for _, g := range games {
		state := g.State(now)
		if state == sports.StatePost && !anyAiringNow(g, now) {
			continue // over, and no channel still shows it
		}
		if onlyLive && state != sports.StateLive {
			continue
		}
		seenSport[g.Sport] = true
		if onlySport != "" && g.Sport != onlySport {
			continue
		}
		out.Games = append(out.Games, s.sportsGameJSON(a, g, refs, prefs.SportsTeams, marks, now))
	}
	if withFinals {
		finals, err := s.sportsFinals(ctx, a, prefs.SportsTeams, hidden, evs, marks, now)
		if err != nil {
			if ctx.Err() == nil {
				s.internalError(w, r, err)
			}
			return
		}
		out.Finals = []SportsGame{}
		for _, g := range finals {
			if onlySport != "" && g.Sport != onlySport {
				continue
			}
			out.Finals = append(out.Finals, g)
		}
	}
	for _, sp := range sports.Sports {
		if seenSport[sp] {
			out.Sports = append(out.Sports, sp)
		}
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// sportsFinals finds the games over in the last sportsFinalsHours: those
// on a's channels whose airings have all ended, with the scores source's
// result where it has one, and followed teams' finished games from evs.
// Most recent first, at most maxFinals.
func (s *Service) sportsFinals(ctx context.Context, a *access, teams []FollowedTeam, hidden map[string]bool, evs []sports.Event, marks *guideMarks, now time.Time) ([]SportsGame, error) {
	from := now.Add(-sportsFinalsHours * time.Hour)
	games, refs, _, err := s.sportsGames(ctx, a, from, now, hidden)
	if err != nil {
		return nil, err
	}
	var extra []sports.Event
	if len(evs) > 0 {
		extra = sports.Attach(games, evs)
	}
	for _, e := range extra {
		if e.State == sports.StatePost && e.Start.After(from) && followedAny(teams, e.Teams[0].Name, e.Teams[1].Name) {
			ev := e
			games = append(games, &sports.Game{ID: "e" + strings.ReplaceAll(e.Ref, "/", "-"), Sport: e.Sport, League: e.Label,
				Teams: [2]string{e.Teams[0].Name, e.Teams[1].Name}, Home: true, Start: e.Start, Stop: e.Start.Add(3 * time.Hour), Event: &ev})
		}
	}
	var over []*sports.Game
	for _, g := range games {
		// Over: the source says so, or, with no source, every airing has
		// ended. A game a channel still shows is in the main list.
		if g.State(now) != sports.StatePost || anyAiringNow(g, now) {
			continue
		}
		over = append(over, g)
	}
	slices.SortStableFunc(over, func(x, y *sports.Game) int {
		if c := y.Start.Compare(x.Start); c != 0 {
			return c
		}
		return cmp.Compare(x.ID, y.ID)
	})
	out := []SportsGame{}
	for _, g := range over {
		if len(out) == maxFinals {
			break
		}
		sg := s.sportsGameJSON(a, g, refs, teams, marks, now)
		sg.ID = "f" + sg.ID // never the same ID as a game in the main list
		out = append(out, sg)
	}
	return out, nil
}

func anyAiringNow(g *sports.Game, now time.Time) bool {
	for _, a := range g.Airings {
		if !now.Before(a.Program.Start) && now.Before(a.Program.Stop) {
			return true
		}
	}
	return false
}

// followedAny reports whether one of names is a followed team.
func followedAny(teams []FollowedTeam, names ...string) bool {
	for _, n := range names {
		if followed(teams, n, nil) {
			return true
		}
	}
	return false
}

// followed reports whether the team named name (or its source's record,
// if any) is among teams.
func followed(teams []FollowedTeam, name string, et *sports.EventTeam) bool {
	for _, t := range teams {
		if sports.Key(t.Name) == sports.Key(name) || sports.SameTeam(t.Name, name) || (et != nil && et.Is(t.Name)) {
			return true
		}
	}
	return false
}

// abbrOf makes a team's badge letters from its name: the initials of a
// name of several words, else its first three letters.
func abbrOf(name string) string {
	ws := strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	var b strings.Builder
	if len(ws) >= 2 {
		for _, w := range ws {
			if b.Len() == 3 {
				break
			}
			r := []rune(w)[0]
			b.WriteRune(unicode.ToUpper(r))
		}
		return b.String()
	}
	if len(ws) == 1 {
		r := []rune(strings.ToUpper(ws[0]))
		return string(r[:min(3, len(r))])
	}
	return "?"
}

// pictureRank orders channels by their names' picture: 4K/UHD first, then
// FHD/1080, then HD, then the rest.
func pictureRank(name string) int {
	ws := strings.Fields(strings.ToUpper(strings.NewReplacer("|", " ", "-", " ", "(", " ", ")", " ", "[", " ", "]", " ").Replace(name)))
	best := 3
	for _, w := range ws {
		switch w {
		case "4K", "UHD", "2160P":
			best = min(best, 0)
		case "FHD", "1080P", "1080":
			best = min(best, 1)
		case "HD", "720P":
			best = min(best, 2)
		}
	}
	return best
}

func (s *Service) sportsGameJSON(a *access, g *sports.Game, refs []airingRef, teams []FollowedTeam, marks *guideMarks, now time.Time) SportsGame {
	out := SportsGame{ID: g.ID, Sport: g.Sport, League: g.League, Start: g.Start.UTC(), Stop: g.Stop.UTC(),
		State: g.State(now), HomeKnown: g.Home, Channels: []SportsChannel{}}
	for i, name := range g.Teams {
		t := SportsTeam{Name: name, Abbr: abbrOf(name)}
		var et *sports.EventTeam
		if g.Event != nil {
			e := g.Event.Teams[i]
			et = &e
			t.Short, t.Abbr, t.Color, t.Score, t.Winner = e.Short, cmp.Or(e.Abbr, t.Abbr), e.Color, e.Score, e.Winner
			t.Logo = logoPath(e.Logo)
		}
		t.Followed = followed(teams, name, et)
		out.Followed = out.Followed || t.Followed
		out.Teams[i] = t
	}
	if e := g.Event; e != nil {
		out.Scored, out.Event, out.Detail, out.Clock, out.Period = true, e.Ref, e.Detail, e.Clock, e.Period
		out.League = e.Label
		if out.State == sports.StateLive || e.Start.Before(out.Start) || len(g.Airings) == 0 {
			out.Start = e.Start.UTC()
		}
	}
	seen := map[string]bool{}
	for _, air := range g.Airings {
		i, err := strconv.Atoi(air.Channel)
		if err != nil || i < 0 || i >= len(refs) {
			continue
		}
		ref := refs[i]
		if seen[ref.it.Ref] {
			continue
		}
		seen[ref.it.Ref] = true
		ch := SportsChannel{Channel: ref.it, Title: ref.p.Title, Subtitle: ref.p.Subtitle, Start: ref.p.Start.UTC(), Stop: ref.p.Stop.UTC(),
			Live: !now.Before(ref.p.Start) && now.Before(ref.p.Stop), LiveMark: air.Match.Live}
		ch.Catchup = catchupOK(catchupDays(ref.v, ref.e.Item), ref.p, now)
		ch.Recording = marks.mark(ref.v, ref.e.Key.ItemID, ref.p, now)
		out.Channels = append(out.Channels, ch)
	}
	slices.SortStableFunc(out.Channels, func(x, y SportsChannel) int {
		if x.Live != y.Live {
			if x.Live {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(pictureRank(x.Channel.Title), pictureRank(y.Channel.Title)); c != 0 {
			return c
		}
		return cmp.Compare(x.Channel.Number, y.Channel.Number)
	})
	return out
}

// SportsTeamsList is GET /api/v1/sports/teams: the teams in the games on
// the caller's channels over the next week, and in today's and tomorrow's
// games of the scores source's leagues, by sport and name; followed teams
// are marked.
type SportsTeamsList struct {
	Teams []SportsTeamEntry `json:"teams"`
}

// SportsTeamEntry is a team that can be followed.
type SportsTeamEntry struct {
	Name     string `json:"name"`
	Abbr     string `json:"abbr"`
	Color    string `json:"color,omitempty"`
	Logo     string `json:"logo,omitempty"`
	Sport    string `json:"sport"`
	League   string `json:"league,omitempty"`
	Followed bool   `json:"followed,omitempty"`
}

const maxTeamsList = 2000

func (s *Service) sportsTeams(w http.ResponseWriter, r *http.Request) {
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	prefs, err := s.preferences(ctx, s.st.R, a.profileID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	set, err := s.sportsSettings(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	now := time.Now()
	games, _, _, err := s.sportsGames(ctx, a, now, now.Add(sportsTeamsHours*time.Hour), nil)
	if err != nil {
		if ctx.Err() == nil {
			s.internalError(w, r, err)
		}
		return
	}
	var evs []sports.Event
	if set.ScoresSource == scoresESPN && len(set.Leagues) > 0 {
		evs, _ = s.scoresProvider().Events(ctx, set.Leagues, now)
		for _, e := range sports.Attach(games, evs) {
			ev := e
			games = append(games, &sports.Game{Sport: e.Sport, League: e.Label, Teams: [2]string{e.Teams[0].Name, e.Teams[1].Name}, Event: &ev})
		}
	}
	byKey := map[string]int{}
	out := SportsTeamsList{Teams: []SportsTeamEntry{}}
	for _, g := range games {
		for i, name := range g.Teams {
			k := sports.Key(name)
			if k == "" {
				continue
			}
			t := SportsTeamEntry{Name: name, Abbr: abbrOf(name), Sport: g.Sport, League: g.League}
			var et *sports.EventTeam
			if g.Event != nil {
				e := g.Event.Teams[i]
				et = &e
				t.Abbr, t.Color, t.League = cmp.Or(e.Abbr, t.Abbr), e.Color, g.Event.Label
				t.Logo = logoPath(e.Logo)
			}
			t.Followed = followed(prefs.SportsTeams, name, et)
			if j, dup := byKey[k]; dup {
				// A source's record wins over the guide's.
				if et != nil && out.Teams[j].Color == "" {
					out.Teams[j] = t
				}
				continue
			}
			if len(out.Teams) == maxTeamsList {
				continue
			}
			byKey[k] = len(out.Teams)
			out.Teams = append(out.Teams, t)
		}
	}
	// Followed teams no game shows stay listed, so they can be unfollowed.
	for _, f := range prefs.SportsTeams {
		if slices.ContainsFunc(out.Teams, func(t SportsTeamEntry) bool { return t.Followed && followed([]FollowedTeam{f}, t.Name, nil) }) {
			continue
		}
		byKey[sports.Key(f.Name)] = len(out.Teams)
		out.Teams = append(out.Teams, SportsTeamEntry{Name: f.Name, Abbr: cmp.Or(f.Abbr, abbrOf(f.Name)), Color: f.Color,
			Sport: cmp.Or(f.Sport, sports.Other), Followed: true})
	}
	slices.SortStableFunc(out.Teams, func(x, y SportsTeamEntry) int {
		if c := cmp.Compare(slices.Index(sports.Sports, x.Sport), slices.Index(sports.Sports, y.Sport)); c != 0 {
			return c
		}
		return cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
	})
	httpapi.JSON(w, http.StatusOK, out)
}

// SportsStats is GET /api/v1/sports/stats?event=<ref>: up to four quick
// stats, away then home; none before the game starts.
type SportsStats struct {
	Event string        `json:"event"`
	Stats []sports.Stat `json:"stats"`
}

func (s *Service) sportsStats(w http.ResponseWriter, r *http.Request) {
	ref := r.URL.Query().Get("event")
	set, err := s.sportsSettings(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	league, _, _ := strings.Cut(ref, "/")
	if set.ScoresSource != scoresESPN || !slices.Contains(set.Leagues, league) {
		notFound(w)
		return
	}
	stats, err := s.scoresProvider().Stats(r.Context(), ref)
	if err != nil {
		if err.Error() == "unknown event" {
			notFound(w)
			return
		}
		httpapi.Error(w, http.StatusBadGateway, "scores_unavailable", "the scores source can't be read just now")
		return
	}
	httpapi.JSON(w, http.StatusOK, SportsStats{Event: ref, Stats: stats})
}

// registerSports adds the sports endpoints.
func (s *Service) registerSports(user, admin func(string, http.HandlerFunc)) {
	user("GET /api/v1/sports", s.sportsView)
	user("GET /api/v1/sports/teams", s.sportsTeams)
	user("GET /api/v1/sports/stats", s.sportsStats)
	user("GET /api/v1/sports/logos/{dir}/{file}", s.sportsLogo)
	admin("GET /api/v1/admin/settings/sports", s.getSportsSettings)
	admin("PUT /api/v1/admin/settings/sports", s.putSportsSettings)
}
