package sports

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"time"
)

// Airing is one channel's program showing a game.
type Airing struct {
	// Channel is the caller's key for the channel; Sports doesn't read it.
	Channel string
	Program Program
	Match   Matchup
}

// Game is one game: every airing of it, and its event from a scores
// source if one matched.
type Game struct {
	ID      string
	Sport   string
	League  string
	Teams   [2]string
	Home    bool
	Start   time.Time // the earliest airing's start, or the event's
	Stop    time.Time // the latest airing's end
	Live    bool      // some guide marks it live
	Airings []Airing
	Event   *Event
}

// startSlack is how far apart two channels' programs of one game may start
// (a pregame show folded into the program, a regional feed joining late).
const startSlack = 3 * time.Hour

// Group puts airings of the same game together: the same two teams (in any
// order, by SameTeam) starting within startSlack. Games come out by start,
// and each game's airings in the order given.
func Group(airings []Airing) []*Game {
	slices.SortStableFunc(airings, func(a, b Airing) int { return a.Program.Start.Compare(b.Program.Start) })
	var games []*Game
	for _, a := range airings {
		var g *Game
		for i := len(games) - 1; i >= 0; i-- {
			c := games[i]
			if a.Program.Start.Sub(c.Start) > startSlack {
				break
			}
			if sameMatchup(c.Teams, a.Match.Teams) && compatible(c.Sport, a.Match.Sport) {
				g = c
				break
			}
		}
		if g == nil {
			g = &Game{Sport: a.Match.Sport, League: a.Match.League, Teams: a.Match.Teams, Home: a.Match.Home,
				Start: a.Program.Start, Stop: a.Program.Stop}
			games = append(games, g)
		} else {
			// The fuller names and a known home side win.
			if !g.Home && a.Match.Home {
				g.Teams, g.Home = orderLike(a.Match.Teams, g.Teams), true
			}
			if g.Sport == Other && a.Match.Sport != Other {
				g.Sport, g.League = a.Match.Sport, a.Match.League
			}
			g.Stop = later(g.Stop, a.Program.Stop)
		}
		g.Live = g.Live || a.Match.Live
		g.Airings = append(g.Airings, a)
	}
	for _, g := range games {
		g.ID = gameID(g)
	}
	return games
}

// sameMatchup reports whether a and b are the same two teams.
func sameMatchup(a, b [2]string) bool {
	return (SameTeam(a[0], b[0]) && SameTeam(a[1], b[1])) || (SameTeam(a[0], b[1]) && SameTeam(a[1], b[0]))
}

// compatible reports whether sports a and b can be the same game's: the
// same, one unknown, or the two a guide calls "football".
func compatible(a, b string) bool {
	return a == b || a == Other || b == Other || (a == Football && b == Soccer) || (a == Soccer && b == Football)
}

// orderLike is names, the longer of each pair, in the order of order.
func orderLike(order, names [2]string) [2]string {
	pick := func(x string) string {
		for _, n := range names {
			if SameTeam(x, n) && len(n) > len(x) {
				return n
			}
		}
		return x
	}
	return [2]string{pick(order[0]), pick(order[1])}
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// gameID is stable for a game across requests while its guide entries
// stay: its teams (folded, sorted) and the hour it starts.
func gameID(g *Game) string {
	ks := []string{Key(g.Teams[0]), Key(g.Teams[1])}
	slices.Sort(ks)
	h := sha256.Sum256([]byte(ks[0] + "\x00" + ks[1] + "\x00" + g.Start.UTC().Truncate(time.Hour).Format(time.RFC3339)))
	return "g" + hex.EncodeToString(h[:8])
}

// Attach matches each game to an event of events: the same two teams (by
// the event's names for them) with the event starting within startSlack of
// the game. A matched game takes the event's names and home side. Events
// left unmatched are returned, for games no channel shows.
func Attach(games []*Game, events []Event) (unmatched []Event) {
	used := make([]bool, len(events))
	for _, g := range games {
		best, bestGap := -1, startSlack+time.Second
		for i, e := range events {
			if used[i] || !compatible(g.Sport, e.Sport) {
				continue
			}
			gap := e.Start.Sub(g.Start).Abs()
			if gap > startSlack || gap >= bestGap {
				continue
			}
			if e.matches(g.Teams) {
				best, bestGap = i, gap
			}
		}
		if best < 0 {
			continue
		}
		used[best] = true
		e := events[best]
		g.Event = &e
		g.Sport = e.Sport
		g.Teams, g.Home = [2]string{e.Teams[0].Name, e.Teams[1].Name}, true
	}
	for i, e := range events {
		if !used[i] {
			unmatched = append(unmatched, e)
		}
	}
	return unmatched
}

// ByStart orders games: live first, then by start, then by ID.
func ByStart(now time.Time) func(a, b *Game) int {
	return func(a, b *Game) int {
		la, lb := a.LiveAt(now), b.LiveAt(now)
		if la != lb {
			if la {
				return -1
			}
			return 1
		}
		if c := a.Start.Compare(b.Start); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	}
}

// State is "live", "pre" or "post": the event's if a scores source has
// one, or else whether a guide airing is on at now.
func (g *Game) State(now time.Time) string {
	if g.Event != nil && g.Event.State != "" {
		return g.Event.State
	}
	switch {
	case now.Before(g.Start):
		return StatePre
	case now.Before(g.Stop):
		return StateLive
	default:
		return StatePost
	}
}

// LiveAt reports whether g is being played (or shown) at now.
func (g *Game) LiveAt(now time.Time) bool { return g.State(now) == StateLive }
