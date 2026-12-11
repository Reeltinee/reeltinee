package sports

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Leagues' own feeds, read for a league when ESPN's scoreboard fails.
// Each is free, with no key or account, and published by the
// league for personal, non-commercial use, which is what a household's
// Reeltinee server makes of it; neither publishes a rate limit, and each
// is read at most as often as ESPN's scoreboard is (once a board, every
// 30 seconds while a game is on, 5 minutes otherwise). NBA's own
// scoreboard (cdn.nba.com) is left out: it serves today's games alone, and
// its CDN refuses clients that aren't browsers.
//
// Their events' refs carry the feed's name ("nhl/nhle.2026020496"), so
// GET /api/v1/sports/stats knows not to ask ESPN for them.

// A Feed reads one league's events from that league's own public feed.
type Feed interface {
	// ID names the feed in refs and the admin's status: "nhle".
	ID() string
	// Name is how the admin page names it: "NHL's own feed".
	Name() string
	// Events are l's events from six hours back to 30 hours on.
	Events(ctx context.Context, l League, now time.Time) ([]Event, error)
}

// boardSpan is the time a board covers: from the start of the UTC day six
// hours back to the end of the UTC day 30 hours on, as ESPN's days do.
func boardSpan(now time.Time) (from, to time.Time) {
	f, t := now.Add(-6*time.Hour).UTC(), now.Add(30*time.Hour).UTC()
	from = time.Date(f.Year(), f.Month(), f.Day(), 0, 0, 0, 0, time.UTC)
	to = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
	return from, to
}

// getJSON reads u's JSON into into.
func getJSON(ctx context.Context, client *http.Client, u string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Reeltinee (sports view)")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("answered %s", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(into)
}

// ordinal is "1st", "2nd", "3rd", "4th"...
func ordinal(n int) string {
	suffix := "th"
	if n%100 < 11 || n%100 > 13 {
		switch n % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return strconv.Itoa(n) + suffix
}

// setWinner marks the team ahead in a finished game.
func setWinner(e *Event) {
	a, err1 := strconv.Atoi(e.Teams[0].Score)
	h, err2 := strconv.Atoi(e.Teams[1].Score)
	if e.State != StatePost || err1 != nil || err2 != nil || a == h {
		return
	}
	e.Teams[0].Winner, e.Teams[1].Winner = a > h, h > a
}

func scoreOf(n *int) string {
	if n == nil {
		return ""
	}
	return strconv.Itoa(*n)
}

// NHL reads the NHL's schedule (api-web.nhle.com), which gives a week of
// games with their scores in one request.
type NHL struct {
	Base   string // "https://api-web.nhle.com"; tests point it elsewhere
	Client *http.Client
}

// NewNHL is an NHL reader with a client that gives up after 10 seconds.
func NewNHL() *NHL {
	return &NHL{Base: "https://api-web.nhle.com", Client: &http.Client{Timeout: 10 * time.Second}}
}

func (*NHL) ID() string   { return "nhle" }
func (*NHL) Name() string { return "NHL's own feed" }

type nhlName struct {
	Default string `json:"default"`
}

type nhlTeam struct {
	ID         int     `json:"id"`
	CommonName nhlName `json:"commonName"`
	PlaceName  nhlName `json:"placeName"`
	Abbrev     string  `json:"abbrev"`
	Score      *int    `json:"score"`
}

type nhlSchedule struct {
	GameWeek []struct {
		Games []struct {
			ID                int64   `json:"id"`
			StartTimeUTC      string  `json:"startTimeUTC"`
			GameState         string  `json:"gameState"`
			GameScheduleState string  `json:"gameScheduleState"`
			AwayTeam          nhlTeam `json:"awayTeam"`
			HomeTeam          nhlTeam `json:"homeTeam"`
			PeriodDescriptor  struct {
				Number     int    `json:"number"`
				PeriodType string `json:"periodType"`
			} `json:"periodDescriptor"`
			Clock *struct {
				TimeRemaining  string `json:"timeRemaining"`
				InIntermission bool   `json:"inIntermission"`
			} `json:"clock"`
			GameOutcome struct {
				LastPeriodType string `json:"lastPeriodType"`
			} `json:"gameOutcome"`
		} `json:"games"`
	} `json:"gameWeek"`
}

// Events reads the week from the day before the span (the NHL's days are
// local) and keeps the games starting in it.
func (n *NHL) Events(ctx context.Context, l League, now time.Time) ([]Event, error) {
	from, to := boardSpan(now)
	var raw nhlSchedule
	if err := getJSON(ctx, n.Client, n.Base+"/v1/schedule/"+from.AddDate(0, 0, -1).Format("2006-01-02"), &raw); err != nil {
		return nil, err
	}
	out := []Event{}
	for _, d := range raw.GameWeek {
		for _, g := range d.Games {
			start, err := espnTime(g.StartTimeUTC)
			if err != nil || g.ID == 0 || start.Before(from) || !start.Before(to) {
				continue
			}
			e := Event{Ref: l.Key + "/nhle." + strconv.FormatInt(g.ID, 10), League: l.Key, Label: l.Name, Sport: l.Sport,
				Start: start, Period: g.PeriodDescriptor.Number}
			for i, t := range []nhlTeam{g.AwayTeam, g.HomeTeam} {
				place, nick := t.PlaceName.Default, t.CommonName.Default
				e.Teams[i] = EventTeam{ID: strconv.Itoa(t.ID), Name: strings.TrimSpace(place + " " + nick), Short: nick,
					Abbr: t.Abbrev, Location: place, Nickname: nick, Score: scoreOf(t.Score)}
			}
			if nick := e.Teams[0].Nickname; nick == "" || e.Teams[1].Nickname == "" {
				continue
			}
			period := nhlPeriod(g.PeriodDescriptor.Number, g.PeriodDescriptor.PeriodType)
			switch {
			case g.GameScheduleState == "PPD":
				e.State, e.Detail = StatePost, "Postponed"
			case g.GameScheduleState == "CNCL":
				e.State, e.Detail = StatePost, "Canceled"
			case g.GameState == "LIVE" || g.GameState == "CRIT":
				e.State, e.Detail = StateLive, period
				if c := g.Clock; c != nil {
					if c.InIntermission {
						e.Detail = "End of " + period
					} else if c.TimeRemaining != "" {
						e.Clock = strings.TrimPrefix(c.TimeRemaining, "0")
						e.Detail = e.Clock + " - " + period
					}
				}
			case g.GameState == "FINAL" || g.GameState == "OFF":
				e.State, e.Detail = StatePost, "Final"
				if t := g.GameOutcome.LastPeriodType; t == "OT" || t == "SO" {
					e.Detail = "Final/" + t
				}
			default: // FUT, PRE
				e.State, e.Period = StatePre, 0
			}
			if e.State == StatePre || e.Detail == "Postponed" || e.Detail == "Canceled" {
				e.Teams[0].Score, e.Teams[1].Score = "", ""
			}
			setWinner(&e)
			out = append(out, e)
		}
	}
	return out, nil
}

// nhlPeriod names a period as ESPN does: "1st", "OT", "2OT", "SO".
func nhlPeriod(n int, typ string) string {
	switch typ {
	case "SO":
		return "SO"
	case "OT":
		if n <= 4 {
			return "OT"
		}
		return strconv.Itoa(n-3) + "OT"
	}
	if n <= 0 {
		return ""
	}
	return ordinal(n)
}

// MLB reads MLB's Stats API schedule (statsapi.mlb.com) with each game's
// line score: a span of days in one request.
type MLB struct {
	Base   string // "https://statsapi.mlb.com"; tests point it elsewhere
	Client *http.Client
}

// NewMLB is an MLB reader with a client that gives up after 10 seconds.
func NewMLB() *MLB {
	return &MLB{Base: "https://statsapi.mlb.com", Client: &http.Client{Timeout: 10 * time.Second}}
}

func (*MLB) ID() string   { return "mlbam" }
func (*MLB) Name() string { return "MLB's own feed" }

type mlbSide struct {
	Team struct {
		ID            int    `json:"id"`
		Name          string `json:"name"`          // "New York Mets"
		TeamName      string `json:"teamName"`      // "Mets"
		ClubName      string `json:"clubName"`      // "Mets"
		FranchiseName string `json:"franchiseName"` // "New York"
		Abbreviation  string `json:"abbreviation"`  // "NYM"
	} `json:"team"`
	Score    *int `json:"score"`
	IsWinner bool `json:"isWinner"`
}

type mlbSchedule struct {
	Dates []struct {
		Games []struct {
			GamePk   int64  `json:"gamePk"`
			GameDate string `json:"gameDate"`
			Status   struct {
				AbstractGameState string `json:"abstractGameState"` // Preview, Live, Final
				DetailedState     string `json:"detailedState"`
			} `json:"status"`
			Teams struct {
				Away mlbSide `json:"away"`
				Home mlbSide `json:"home"`
			} `json:"teams"`
			ScheduledInnings int `json:"scheduledInnings"`
			Linescore        struct {
				CurrentInning        int    `json:"currentInning"`
				CurrentInningOrdinal string `json:"currentInningOrdinal"`
				InningState          string `json:"inningState"` // Top, Middle, Bottom, End
			} `json:"linescore"`
		} `json:"games"`
	} `json:"dates"`
}

// Events reads the span's days, and the day before (MLB's days are local),
// and keeps the games starting in the span.
func (m *MLB) Events(ctx context.Context, l League, now time.Time) ([]Event, error) {
	from, to := boardSpan(now)
	u := m.Base + "/api/v1/schedule?sportId=1&startDate=" + from.AddDate(0, 0, -1).Format("2006-01-02") +
		"&endDate=" + to.AddDate(0, 0, -1).Format("2006-01-02") + "&hydrate=linescore,team"
	var raw mlbSchedule
	if err := getJSON(ctx, m.Client, u, &raw); err != nil {
		return nil, err
	}
	out := []Event{}
	for _, d := range raw.Dates {
		for _, g := range d.Games {
			start, err := espnTime(g.GameDate)
			if err != nil || g.GamePk == 0 || start.Before(from) || !start.Before(to) {
				continue
			}
			e := Event{Ref: l.Key + "/mlbam." + strconv.FormatInt(g.GamePk, 10), League: l.Key, Label: l.Name, Sport: l.Sport, Start: start}
			for i, s := range []mlbSide{g.Teams.Away, g.Teams.Home} {
				nick := s.Team.ClubName
				if nick == "" {
					nick = s.Team.TeamName
				}
				e.Teams[i] = EventTeam{ID: strconv.Itoa(s.Team.ID), Name: s.Team.Name, Short: nick, Abbr: s.Team.Abbreviation,
					Location: s.Team.FranchiseName, Nickname: nick, Score: scoreOf(s.Score), Winner: s.IsWinner}
			}
			if e.Teams[0].Name == "" || e.Teams[1].Name == "" {
				continue
			}
			ls, detailed := g.Linescore, g.Status.DetailedState
			switch g.Status.AbstractGameState {
			case "Live":
				e.State, e.Period = StateLive, ls.CurrentInning
				half := map[string]string{"Top": "Top", "Middle": "Mid", "Bottom": "Bot", "End": "End"}[ls.InningState]
				switch {
				case strings.HasPrefix(detailed, "Delayed") || strings.HasPrefix(detailed, "Suspended"):
					e.Detail = detailed
				case half != "" && ls.CurrentInningOrdinal != "":
					e.Detail = half + " " + ls.CurrentInningOrdinal
				default:
					e.Detail = detailed
				}
			case "Final":
				e.State, e.Detail = StatePost, "Final"
				switch {
				case detailed == "Postponed" || detailed == "Cancelled" || strings.HasPrefix(detailed, "Suspended"):
					e.Detail = strings.Replace(detailed, "Cancelled", "Canceled", 1)
					e.Teams[0].Score, e.Teams[1].Score = "", ""
					e.Teams[0].Winner, e.Teams[1].Winner = false, false
				case ls.CurrentInning > cmp.Or(g.ScheduledInnings, 9):
					e.Detail = "Final/" + strconv.Itoa(ls.CurrentInning)
				}
			default: // Preview
				e.State = StatePre
				e.Teams[0].Score, e.Teams[1].Score = "", ""
				e.Teams[0].Winner, e.Teams[1].Winner = false, false
			}
			out = append(out, e)
		}
	}
	return out, nil
}
