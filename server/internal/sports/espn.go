package sports

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Event states, as clients see them.
const (
	StatePre  = "pre"
	StateLive = "live"
	StatePost = "post"
)

// Event is one game as a scores source knows it.
type Event struct {
	// Ref names the event to the source: "<league>/<id>".
	Ref    string
	League string // the league's key, e.g. "nfl"
	Label  string // the league's name, e.g. "NFL"
	Sport  string
	Start  time.Time
	// State is StatePre, StateLive or StatePost; Detail the source's
	// short status ("Q3 4:12", "Halftime", "Final/OT"); Clock and Period
	// the game clock, when it runs.
	State, Detail string
	Clock         string
	Period        int
	// Teams are the away team, then the home team.
	Teams [2]EventTeam
}

// EventTeam is a team in an event, with its score as the source shows it.
type EventTeam struct {
	ID       string
	Name     string // "Green Bay Packers"
	Short    string // "Packers"
	Abbr     string // "GB"
	Location string // "Green Bay"
	Nickname string // "Packers"
	Color    string // "#203731", or ""
	Logo     string // the logo's LogoKey ("nfl/gb"), or ""
	Score    string // "" before the game
	Winner   bool
}

// names is every name a guide might call t by, longest first.
func (t EventTeam) names() []string {
	out := []string{t.Name, t.Location + " " + t.Nickname, t.Short, t.Nickname, t.Location, t.Abbr}
	out = slices.DeleteFunc(out, func(s string) bool { return strings.TrimSpace(s) == "" })
	return slices.Compact(out)
}

// Is reports whether a guide's name for a team names t.
func (t EventTeam) Is(name string) bool {
	k := Key(name)
	for _, n := range t.names() {
		if Key(n) == k {
			return true
		}
		// The location alone ("Green Bay") or a short name ("Man City")
		// is matched only whole, above: two of a city's teams share it.
		if n == t.Name || n == t.Short {
			if SameTeam(n, name) {
				return true
			}
		}
	}
	return false
}

// matches reports whether teams, in either order, are e's two teams.
func (e Event) matches(teams [2]string) bool {
	a, h := e.Teams[0], e.Teams[1]
	return (a.Is(teams[0]) && h.Is(teams[1])) || (a.Is(teams[1]) && h.Is(teams[0]))
}

// Stat is one quick stat of a game for both teams: Away and Home as the
// source shows them, and AwayShare the away team's part of a bar drawn
// between them (0 to 1; 0.5 when the values can't be compared).
type Stat struct {
	Label     string  `json:"label"`
	Away      string  `json:"away"`
	Home      string  `json:"home"`
	AwayShare float64 `json:"away_share"`
}

// League is a league a scores source can be asked for.
type League struct {
	Key   string `json:"key"`   // "nfl"
	Name  string `json:"name"`  // "NFL"
	Sport string `json:"sport"` // Football
	path  string // ESPN's "<sport>/<league>"
	query string // extra scoreboard parameters
}

// Leagues are those ESPN's scoreboards are read for, in the order the
// admin's list shows them. DefaultLeagues is what turning scores on picks.
var Leagues = []League{
	{Key: "nfl", Name: "NFL", Sport: Football, path: "football/nfl"},
	{Key: "college-football", Name: "College football", Sport: Football, path: "football/college-football", query: "groups=80&limit=400"},
	{Key: "nba", Name: "NBA", Sport: Basketball, path: "basketball/nba"},
	{Key: "wnba", Name: "WNBA", Sport: Basketball, path: "basketball/wnba"},
	{Key: "mens-college-basketball", Name: "Men's college basketball", Sport: Basketball, path: "basketball/mens-college-basketball", query: "groups=50&limit=400"},
	{Key: "womens-college-basketball", Name: "Women's college basketball", Sport: Basketball, path: "basketball/womens-college-basketball", query: "groups=50&limit=400"},
	{Key: "nhl", Name: "NHL", Sport: Hockey, path: "hockey/nhl"},
	{Key: "mlb", Name: "MLB", Sport: Baseball, path: "baseball/mlb"},
	{Key: "mls", Name: "MLS", Sport: Soccer, path: "soccer/usa.1"},
	{Key: "nwsl", Name: "NWSL", Sport: Soccer, path: "soccer/usa.nwsl"},
	{Key: "premier-league", Name: "Premier League", Sport: Soccer, path: "soccer/eng.1"},
	{Key: "la-liga", Name: "LaLiga", Sport: Soccer, path: "soccer/esp.1"},
	{Key: "bundesliga", Name: "Bundesliga", Sport: Soccer, path: "soccer/ger.1"},
	{Key: "serie-a", Name: "Serie A", Sport: Soccer, path: "soccer/ita.1"},
	{Key: "ligue-1", Name: "Ligue 1", Sport: Soccer, path: "soccer/fra.1"},
	{Key: "liga-mx", Name: "Liga MX", Sport: Soccer, path: "soccer/mex.1"},
	{Key: "champions-league", Name: "Champions League", Sport: Soccer, path: "soccer/uefa.champions"},
}

// DefaultLeagues are the leagues read when the admin turns scores on
// without choosing.
var DefaultLeagues = []string{"nfl", "college-football", "nba", "nhl", "mlb", "mls", "premier-league", "champions-league"}

// LeagueByKey finds a league.
func LeagueByKey(key string) (League, bool) {
	i := slices.IndexFunc(Leagues, func(l League) bool { return l.Key == key })
	if i < 0 {
		return League{}, false
	}
	return Leagues[i], true
}

// ESPN reads ESPN's public scoreboards (site.api.espn.com): free, with no
// key or account, but unofficial and undocumented, so it may change or go
// away. Each league's scoreboard is cached: refreshed after liveTTL while
// one of its games is on or about to start, idleTTL otherwise.
type ESPN struct {
	// Base is the API's root; tests point it elsewhere.
	Base   string
	Client *http.Client

	// Fallbacks are the leagues' own feeds, by league key, read for a
	// league when its ESPN scoreboard can't be read; NewESPN sets them.
	Fallbacks map[string]Feed

	mu     sync.Mutex
	boards map[string]*board
	stats  map[string]*statsEntry
}

const (
	liveTTL     = 30 * time.Second
	idleTTL     = 5 * time.Minute
	failBackoff = time.Minute
	// fetchWait is how long a request waits for a league's first fetch.
	fetchWait   = 4 * time.Second
	maxBody     = 8 << 20
	maxStatsAge = 30 * time.Second
)

type board struct {
	events   []Event
	at       time.Time
	failedAt time.Time
	loading  chan struct{}
	// source is the ID of what the events came from: "espn" or a
	// fallback feed's; lastErr is the last read's failure, if any.
	source  string
	lastErr string
}

// SourceESPN names ESPN in a LeagueStatus.
const SourceESPN = "espn"

// LeagueStatus is how a league's scores were last read: from Source
// ("espn", or a fallback feed's ID such as "nhle"), named SourceName, at
// ReadAt; Error is the last read's failure (ESPN's, when a fallback took
// over), "" when it went well.
type LeagueStatus struct {
	League     string     `json:"league"`
	Source     string     `json:"source,omitempty"`
	SourceName string     `json:"source_name,omitempty"`
	ReadAt     *time.Time `json:"read_at,omitempty"`
	Error      string     `json:"error,omitempty"`
}

// Status is how each of leagues was last read, in their order; a league not
// read yet has no source.
func (p *ESPN) Status(leagues []string) []LeagueStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []LeagueStatus{}
	for _, k := range leagues {
		st := LeagueStatus{League: k}
		if b := p.boards[k]; b != nil {
			st.Error = b.lastErr
			if !b.at.IsZero() {
				at := b.at.UTC()
				st.ReadAt, st.Source, st.SourceName = &at, b.source, "ESPN"
				if f := p.Fallbacks[k]; f != nil && b.source == f.ID() {
					st.SourceName = f.Name()
				}
			}
		}
		out = append(out, st)
	}
	return out
}

type statsEntry struct {
	stats []Stat
	at    time.Time
}

// NewESPN is an ESPN reader with a client that gives up after 10 seconds.
func NewESPN() *ESPN {
	return &ESPN{Base: "https://site.api.espn.com/apis/site/v2/sports", Client: &http.Client{Timeout: 10 * time.Second},
		Fallbacks: map[string]Feed{"nhl": NewNHL(), "mlb": NewMLB()}}
}

// Events returns today's and tomorrow's events (by UTC, from six hours
// back) of the leagues named, from cache where fresh. A league that can't
// be read is left out, its error joined to err; what is cached is still
// used.
func (p *ESPN) Events(ctx context.Context, leagues []string, now time.Time) ([]Event, error) {
	type res struct {
		evs []Event
		err error
	}
	out := make([]res, len(leagues))
	var wg sync.WaitGroup
	for i, key := range leagues {
		l, ok := LeagueByKey(key)
		if !ok {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i].evs, out[i].err = p.board(ctx, l, now)
		}()
	}
	wg.Wait()
	var evs []Event
	var errs []error
	for _, r := range out {
		evs = append(evs, r.evs...)
		if r.err != nil {
			errs = append(errs, r.err)
		}
	}
	return evs, errors.Join(errs...)
}

// board returns l's events, fetching them if the cache is stale.
func (p *ESPN) board(ctx context.Context, l League, now time.Time) ([]Event, error) {
	p.mu.Lock()
	if p.boards == nil {
		p.boards = map[string]*board{}
	}
	b := p.boards[l.Key]
	if b == nil {
		b = &board{}
		p.boards[l.Key] = b
	}
	stale := b.at.IsZero() || time.Since(b.at) >= ttl(b.events, now)
	if stale && b.loading == nil && time.Since(b.failedAt) >= failBackoff {
		b.loading = make(chan struct{})
		go p.fetchBoard(b, l, now)
	}
	evs, loading, failed, have := b.events, b.loading, b.failedAt.After(b.at), !b.at.IsZero()
	p.mu.Unlock()
	if have || loading == nil {
		if failed {
			return evs, fmt.Errorf("%s: the last read failed", l.Name)
		}
		return evs, nil
	}
	t := time.NewTimer(fetchWait)
	defer t.Stop()
	select {
	case <-loading:
	case <-t.C:
	case <-ctx.Done():
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if b.at.IsZero() {
		return nil, fmt.Errorf("%s: not read yet", l.Name)
	}
	return b.events, nil
}

// ttl is how long a scoreboard holding evs stays fresh.
func ttl(evs []Event, now time.Time) time.Duration {
	for _, e := range evs {
		if e.State == StateLive || (e.State == StatePre && e.Start.Sub(now) < 15*time.Minute && now.Sub(e.Start) < 6*time.Hour) {
			return liveTTL
		}
	}
	return idleTTL
}

func (p *ESPN) fetchBoard(b *board, l League, now time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	evs, source, err := p.read(ctx, l, now)
	p.mu.Lock()
	defer p.mu.Unlock()
	if evs != nil {
		b.events, b.at, b.source = evs, time.Now(), source
	} else {
		b.failedAt = time.Now()
	}
	b.lastErr = ""
	if err != nil {
		b.lastErr = err.Error()
	}
	close(b.loading)
	b.loading = nil
}

// read reads l's events from ESPN and, when ESPN fails for a day or more,
// from l's own feed if it has one. Source names where evs came from; err is
// ESPN's failure, joined to the feed's when that failed too. Evs is nil
// only when nothing could be read.
func (p *ESPN) read(ctx context.Context, l League, now time.Time) ([]Event, string, error) {
	evs, err := p.readDays(ctx, l, now)
	if err == nil {
		return evs, SourceESPN, nil
	}
	f := p.Fallbacks[l.Key]
	if f == nil {
		slog.Warn("sports: scores source read failed", "league", l.Key, "err", err)
		return evs, SourceESPN, err
	}
	slog.Warn("sports: ESPN read failed, falling back to the league's own feed", "league", l.Key, "feed", f.ID(), "err", err)
	fevs, ferr := f.Events(ctx, l, now)
	if ferr == nil {
		return fevs, f.ID(), fmt.Errorf("ESPN: %w", err)
	}
	slog.Warn("sports: the league's own feed failed too", "league", l.Key, "feed", f.ID(), "err", ferr)
	return evs, SourceESPN, fmt.Errorf("ESPN: %w; %s: %w", err, f.Name(), ferr)
}

// boardDays are the UTC days a scoreboard read covers: from six hours back
// to 30 hours on, oldest first.
func boardDays(now time.Time) []string {
	from, to := now.Add(-6*time.Hour).UTC(), now.Add(30*time.Hour).UTC()
	var days []string
	for d := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC); !d.After(to); d = d.AddDate(0, 0, 1) {
		days = append(days, d.Format("20060102"))
	}
	return days
}

// readDays reads l's scoreboard one day at a time (ESPN answers a range of
// days, "dates=A-B", with a 400 since December 2026), in parallel, and joins
// the events, each once. Evs is nil only when no day could be read; err
// names the days that failed.
func (p *ESPN) readDays(ctx context.Context, l League, now time.Time) ([]Event, error) {
	days := boardDays(now)
	got := make([][]Event, len(days))
	errs := make([]error, len(days))
	var wg sync.WaitGroup
	for i, day := range days {
		wg.Add(1)
		go func() {
			defer wg.Done()
			q := "dates=" + day
			if l.query != "" {
				q += "&" + l.query
			}
			var raw espnBoard
			if err := p.get(ctx, p.Base+"/"+l.path+"/scoreboard?"+q, &raw); err != nil {
				errs[i] = fmt.Errorf("%s: %w", day, err)
				return
			}
			got[i] = raw.events(l)
		}()
	}
	wg.Wait()
	var evs []Event
	seen := map[string]bool{}
	read := false
	for i := range days {
		if errs[i] != nil {
			continue
		}
		read = true
		for _, e := range got[i] {
			if !seen[e.Ref] {
				seen[e.Ref] = true
				evs = append(evs, e)
			}
		}
	}
	err := errors.Join(errs...)
	if !read {
		return nil, err
	}
	if evs == nil {
		evs = []Event{}
	}
	return evs, err
}

func (p *ESPN) get(ctx context.Context, u string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Reeltinee (sports view)")
	resp, err := p.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("scores source answered %s", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(into)
}

// Stats returns up to four quick stats of the event ref ("<league>/<id>")
// for both teams, cached for maxStatsAge. A game not under way yet has
// none.
func (p *ESPN) Stats(ctx context.Context, ref string) ([]Stat, error) {
	key, id, ok := strings.Cut(ref, "/")
	l, known := LeagueByKey(key)
	if feed, num, fromFeed := strings.Cut(id, "."); fromFeed && known {
		// A league's own feed's event: no quick stats from those yet.
		if f := p.Fallbacks[key]; f != nil && f.ID() == feed && num != "" && strings.Trim(num, "0123456789") == "" {
			return []Stat{}, nil
		}
		return nil, errors.New("unknown event")
	}
	if !ok || !known || id == "" || strings.Trim(id, "0123456789") != "" || len(id) > 20 {
		return nil, errors.New("unknown event")
	}
	p.mu.Lock()
	if p.stats == nil {
		p.stats = map[string]*statsEntry{}
	}
	if e := p.stats[ref]; e != nil && time.Since(e.at) < maxStatsAge {
		p.mu.Unlock()
		return e.stats, nil
	}
	p.mu.Unlock()
	var raw espnSummary
	if err := p.get(ctx, p.Base+"/"+l.path+"/summary?event="+url.QueryEscape(id), &raw); err != nil {
		return nil, err
	}
	stats := raw.stats(l.Sport)
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.stats) > 500 {
		clear(p.stats)
	}
	p.stats[ref] = &statsEntry{stats: stats, at: time.Now()}
	return stats, nil
}

// ESPN's JSON, the parts read.

type espnTeam struct {
	ID               string `json:"id"`
	Location         string `json:"location"`
	Name             string `json:"name"`
	Abbreviation     string `json:"abbreviation"`
	DisplayName      string `json:"displayName"`
	ShortDisplayName string `json:"shortDisplayName"`
	Color            string `json:"color"`
	Logo             string `json:"logo"`
}

type espnBoard struct {
	Events []struct {
		ID           string `json:"id"`
		Date         string `json:"date"`
		Competitions []struct {
			Date        string `json:"date"`
			Competitors []struct {
				HomeAway string          `json:"homeAway"`
				Score    json.RawMessage `json:"score"`
				Winner   bool            `json:"winner"`
				Team     espnTeam        `json:"team"`
			} `json:"competitors"`
			Status espnStatus `json:"status"`
		} `json:"competitions"`
		Status espnStatus `json:"status"`
	} `json:"events"`
}

type espnStatus struct {
	DisplayClock string `json:"displayClock"`
	Period       int    `json:"period"`
	Type         struct {
		State       string `json:"state"`
		Completed   bool   `json:"completed"`
		Detail      string `json:"detail"`
		ShortDetail string `json:"shortDetail"`
	} `json:"type"`
}

var hexColor = regexp.MustCompile(`^[0-9a-fA-F]{6}$`)

func (b espnBoard) events(l League) []Event {
	var out []Event
	for _, ev := range b.Events {
		if len(ev.Competitions) == 0 || len(ev.Competitions[0].Competitors) != 2 || ev.ID == "" {
			continue
		}
		c := ev.Competitions[0]
		start, err := espnTime(ev.Date)
		if err != nil {
			if start, err = espnTime(c.Date); err != nil {
				continue
			}
		}
		st := c.Status
		if st.Type.State == "" {
			st = ev.Status
		}
		e := Event{Ref: l.Key + "/" + ev.ID, League: l.Key, Label: l.Name, Sport: l.Sport, Start: start,
			Detail: st.Type.ShortDetail, Period: st.Period}
		switch st.Type.State {
		case "in":
			e.State, e.Clock = StateLive, st.DisplayClock
		case "post":
			e.State = StatePost
		default:
			e.State = StatePre
			e.Detail = "" // ESPN's start time is in US Eastern; clients show their own
		}
		ok := true
		for _, cp := range c.Competitors {
			t := EventTeam{ID: cp.Team.ID, Name: cp.Team.DisplayName, Short: cp.Team.ShortDisplayName,
				Abbr: cp.Team.Abbreviation, Location: cp.Team.Location, Nickname: cp.Team.Name, Winner: cp.Winner,
				Logo: LogoKey(cp.Team.Logo)}
			if hexColor.MatchString(cp.Team.Color) {
				t.Color = "#" + strings.ToLower(cp.Team.Color)
			}
			if e.State != StatePre {
				t.Score = scoreText(cp.Score)
			}
			if t.Name == "" {
				ok = false
			}
			switch cp.HomeAway {
			case "home":
				e.Teams[1] = t
			case "away":
				e.Teams[0] = t
			default:
				ok = false
			}
		}
		if ok && e.Teams[0].Name != "" && e.Teams[1].Name != "" {
			out = append(out, e)
		}
	}
	return out
}

// scoreText reads a score given as a string or a number.
func scoreText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return ""
}

func espnTime(s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04Z07:00", "2006-01-02T15:04Z"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("bad time %q", s)
}

type espnStat struct {
	Name         string     `json:"name"`
	Label        string     `json:"label"`
	DisplayValue string     `json:"displayValue"`
	Stats        []espnStat `json:"stats"`
}

type espnSummary struct {
	Boxscore struct {
		Teams []struct {
			HomeAway   string     `json:"homeAway"`
			Statistics []espnStat `json:"statistics"`
		} `json:"teams"`
	} `json:"boxscore"`
}

// preferredStats are the stats shown for a sport, in order, by ESPN's
// names; a sport's own list falls back to whatever ESPN sends first.
var preferredStats = map[string][]string{
	Football:   {"totalYards", "possessionTime", "turnovers", "thirdDownEff"},
	Basketball: {"fieldGoalPct", "threePointFieldGoalPct", "totalRebounds", "turnovers"},
	Hockey:     {"shotsTotal", "shots", "powerPlayGoals", "faceoffPercent", "faceoffsWon", "hits", "blockedShots"},
	Baseball:   {"hits", "errors", "strikeouts", "homeRuns", "walks"},
	Soccer:     {"possessionPct", "totalShots", "shotsOnTarget", "wonCorners", "foulsCommitted"},
}

// statLabels name stats more briefly than ESPN does.
var statLabels = map[string]string{
	"totalYards": "Total yards", "possessionTime": "Possession", "turnovers": "Turnovers", "thirdDownEff": "3rd down",
	"fieldGoalPct": "Field goals", "threePointFieldGoalPct": "3-pointers", "totalRebounds": "Rebounds",
	"shotsTotal": "Shots", "shots": "Shots", "powerPlayGoals": "Power-play goals", "faceoffPercent": "Faceoffs",
	"faceoffsWon": "Faceoffs won", "hits": "Hits", "blockedShots": "Blocked shots", "errors": "Errors",
	"strikeouts": "Strikeouts", "homeRuns": "Home runs", "walks": "Walks", "possessionPct": "Possession",
	"totalShots": "Shots", "shotsOnTarget": "Shots on target", "wonCorners": "Corners", "foulsCommitted": "Fouls",
}

func flatStats(in []espnStat) []espnStat {
	var out []espnStat
	for _, s := range in {
		if len(s.Stats) > 0 {
			out = append(out, flatStats(s.Stats)...)
		} else if s.Name != "" && s.DisplayValue != "" {
			out = append(out, s)
		}
	}
	return out
}

func (s espnSummary) stats(sport string) []Stat {
	var away, home []espnStat
	for _, t := range s.Boxscore.Teams {
		switch t.HomeAway {
		case "away":
			away = flatStats(t.Statistics)
		case "home":
			home = flatStats(t.Statistics)
		}
	}
	if len(away) == 0 || len(home) == 0 {
		return []Stat{}
	}
	find := func(list []espnStat, name string) (espnStat, bool) {
		i := slices.IndexFunc(list, func(s espnStat) bool { return s.Name == name })
		if i < 0 {
			return espnStat{}, false
		}
		return list[i], true
	}
	out := []Stat{}
	seen := map[string]bool{}
	add := func(name string) {
		if len(out) == 4 || seen[name] {
			return
		}
		a, ok1 := find(away, name)
		h, ok2 := find(home, name)
		if !ok1 || !ok2 {
			return
		}
		label := statLabels[name]
		if label == "" {
			label = a.Label
		}
		if label == "" || seen["label:"+label] {
			return
		}
		seen[name], seen["label:"+label] = true, true
		out = append(out, Stat{Label: label, Away: a.DisplayValue, Home: h.DisplayValue,
			AwayShare: share(a.DisplayValue, h.DisplayValue)})
	}
	for _, n := range preferredStats[sport] {
		add(n)
	}
	for _, a := range away {
		add(a.Name)
	}
	return out
}

// share is a's part of a bar between displayed values a and b: "6-10" is
// read as 6 of 10, "28:36" as seconds, "58%" as 58.
func share(a, b string) float64 {
	x, ok1 := statValue(a)
	y, ok2 := statValue(b)
	if !ok1 || !ok2 || x < 0 || y < 0 || x+y == 0 {
		return 0.5
	}
	return float64(int(x/(x+y)*1000+0.5)) / 1000
}

func statValue(s string) (float64, bool) {
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%"))
	if m, sec, ok := strings.Cut(s, ":"); ok {
		mi, err1 := strconv.Atoi(m)
		si, err2 := strconv.Atoi(sec)
		return float64(mi*60 + si), err1 == nil && err2 == nil
	}
	for _, sep := range []string{"-", "/"} {
		if made, att, ok := strings.Cut(s, sep); ok {
			mv, err1 := strconv.ParseFloat(made, 64)
			av, err2 := strconv.ParseFloat(att, 64)
			if err1 != nil || err2 != nil || av == 0 {
				return 0, err1 == nil && err2 == nil
			}
			return mv / av, true
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil
}
