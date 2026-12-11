// Package sports finds games in a TV guide and, when the server's admin has
// turned a scores source on, adds each game's score, clock and quick stats.
//
// A guide says nothing structured about sport: a game is a program whose
// title or episode title names two teams ("Chicago Bears at Green Bay
// Packers", "NBA: Lakers vs. Celtics", "Arsenal v Chelsea"). Parse reads
// that; Group puts the programs that show the same game on different
// channels together; a Provider's events are matched to those games by
// team names and start time.
package sports

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Sports a game can be filed under. "other" is a matchup whose sport the
// guide doesn't say.
const (
	Football   = "football"
	Basketball = "basketball"
	Hockey     = "hockey"
	Baseball   = "baseball"
	Soccer     = "soccer"
	Other      = "other"
)

// Sports is every sport, in the order filters show them.
var Sports = []string{Football, Basketball, Hockey, Baseball, Soccer, Other}

// Program is the part of a guide entry Parse reads.
type Program struct {
	Title, Subtitle string
	Categories      []string
	Start, Stop     time.Time
}

// Matchup is what Parse found in one program: the sport, a league or event
// label from the guide ("NFL Football", "Premier League"), and the two
// teams as the guide names them. Home is true when the guide says which
// team is at home ("A at B", "A @ B"): Teams[1] is then the home team.
type Matchup struct {
	Sport  string
	League string
	Teams  [2]string
	Home   bool
	// Live is true when the guide marks the program as live.
	Live bool
}

var (
	// separators between the two teams, most specific first. " - " is left
	// out: it separates a show's name from its episode far more often.
	atSep = regexp.MustCompile(`(?i)\s+(?:at|@)\s+`)
	vsSep = regexp.MustCompile(`(?i)\s+(?:vs\.?|versus|v\.?)\s+`)
	// noise trimmed off a team's name: anything in brackets, and a
	// trailing "- Week 14", "| ...", ", Game 3", "(Live)".
	bracketed = regexp.MustCompile(`\s*[\(\[\{][^\)\]\}]*[\)\]\}]`)
	trailing  = regexp.MustCompile(`\s*(?:[-–—|:,]|\bin\b|\bfrom\b).*$`)
	livePfx   = regexp.MustCompile(`(?i)^\s*(?:live|en vivo|ao vivo)\s*[:\-–—!|]?\s*`)
	liveWord  = regexp.MustCompile(`(?i)\blive\b`)
	// programs that are about a game, not the game.
	notAGame = regexp.MustCompile(`(?i)\b(?:highlights?|preview|pre-?game|post-?game|pre-?match|post-?match|` +
		`countdown|recap|replay|classics?|encore|rewind|re-?air|analysis|magazine|reaction|talk|tonight show|` +
		`press conference|draft|mock|fantasy|condensed|best of|in 60|mic'?d up|all access|hard knocks|inside the|` +
		`the herd|first take|sportscenter|show|podcast|weekly|review|round-?up|roundup|extra)\b`)
)

// sportWords are what names a sport in a title or category, by sport. A
// league name both names the sport and is the league.
var sportWords = []struct {
	sport string
	words []string
}{
	{Football, []string{"nfl", "ncaaf", "college football", "american football", "cfl", "xfl", "ufl", "football americano", "nfl football", "fbs", "fcs"}},
	{Basketball, []string{"nba", "wnba", "ncaab", "ncaam", "ncaaw", "basketball", "baloncesto", "euroleague"}},
	{Hockey, []string{"nhl", "hockey", "khl", "ahl", "ohl", "whl"}},
	{Baseball, []string{"mlb", "baseball", "béisbol", "beisbol", "npb", "kbo"}},
	{Soccer, []string{"soccer", "premier league", "epl", "mls", "nwsl", "la liga", "laliga", "bundesliga", "serie a",
		"ligue 1", "champions league", "europa league", "conference league", "uefa", "fa cup", "efl", "carabao",
		"liga mx", "eredivisie", "copa", "concacaf", "fifa", "world cup", "fútbol", "futbol", "calcio", "spl",
		"scottish premiership", "championship"}},
}

// Parse reads a program as a game. ok is false for a program that doesn't
// name two teams, or that is about a game rather than the game.
func Parse(p Program) (m Matchup, ok bool) {
	if p.Stop.Sub(p.Start) < 40*time.Minute || p.Stop.Sub(p.Start) > 8*time.Hour {
		return m, false
	}
	title, sub := clean(p.Title), clean(p.Subtitle)
	if notAGame.MatchString(title) || notAGame.MatchString(sub) {
		return m, false
	}
	m.Live = livePfx.MatchString(p.Title) || liveWord.MatchString(p.Subtitle) || hasCategory(p.Categories, "live")
	title, sub = livePfx.ReplaceAllString(title, ""), livePfx.ReplaceAllString(sub, "")
	var bareFootball bool
	m.Sport, bareFootball = sportOf(title+" | "+sub, p.Categories)

	// The matchup is in the episode title ("NFL Football" / "Bears at
	// Packers"), after a label in the title ("NBA: Lakers vs. Celtics"), or
	// is the whole title.
	type cand struct{ text, league string }
	var cands []cand
	if sub != "" {
		cands = append(cands, cand{sub, title})
	}
	if label, rest, found := strings.Cut(title, ":"); found {
		cands = append(cands, cand{strings.TrimSpace(rest), strings.TrimSpace(label)})
	}
	cands = append(cands, cand{title, ""})
	for _, c := range cands {
		a, b, home, found := split(c.text)
		if !found {
			continue
		}
		// A sport-less matchup counts only when the guide calls it sport.
		if m.Sport == "" && !hasCategory(p.Categories, "sport") && !hasCategory(p.Categories, "sports") {
			return m, false
		}
		if m.Sport == "" {
			m.Sport = Other
		}
		// "v" between the teams is how British and European guides write
		// a football (soccer) match.
		if m.Sport == Other && vsSep.MatchString(c.text) && strings.Contains(strings.ToLower(c.text), " v ") {
			m.Sport = Soccer
		}
		// A bare "football" with "A at B" is American: soccer writes "v".
		if bareFootball && home {
			m.Sport = Football
		}
		m.Teams, m.Home, m.League = [2]string{a, b}, home, leagueLabel(c.league, m.Sport)
		return m, true
	}
	return m, false
}

// split finds two team names in s. home is true for "A at B".
func split(s string) (a, b string, home, ok bool) {
	for _, sep := range []*regexp.Regexp{atSep, vsSep} {
		loc := sep.FindStringIndex(s)
		if loc == nil {
			continue
		}
		a, b = team(s[:loc[0]]), team(s[loc[1]:])
		if a == "" || b == "" || strings.EqualFold(a, b) {
			return "", "", false, false
		}
		return a, b, sep == atSep, true
	}
	return "", "", false, false
}

// team tidies one side of a matchup into a team's name, or "" when it
// doesn't look like one.
func team(s string) string {
	s = bracketed.ReplaceAllString(s, "")
	s = trailing.ReplaceAllString(s, "")
	s = strings.Trim(strings.TrimSpace(s), ".!?*'\"")
	// A leading rank: "#5 Ohio State", "(5) Ohio State" (brackets went above).
	s = strings.TrimSpace(strings.TrimLeft(s, "#0123456789 "))
	if s == "" || len(s) > 48 || len(strings.Fields(s)) > 6 {
		return ""
	}
	if !strings.ContainsFunc(s, unicode.IsLetter) {
		return ""
	}
	return s
}

// clean folds whitespace.
func clean(s string) string { return strings.Join(strings.Fields(s), " ") }

func hasCategory(cats []string, word string) bool {
	for _, c := range cats {
		for _, w := range lowerWords(c) {
			if w == word {
				return true
			}
		}
	}
	return false
}

// sportOf names text's sport, from its words or the guide's categories; ""
// when neither says. bare is true when the only clue was the word
// "football".
func sportOf(text string, cats []string) (sport string, bare bool) {
	hay := " " + strings.Join(lowerWords(text+" "+strings.Join(cats, " ")), " ") + " "
	for _, s := range sportWords {
		for _, w := range s.words {
			if strings.Contains(hay, " "+strings.Join(lowerWords(w), " ")+" ") {
				return s.sport, false
			}
		}
	}
	// "Football" alone is soccer in most of the world's guides and American
	// football in North America's; the league words above decide most
	// cases, and a bare "football" is taken as American football only with
	// an American category.
	if strings.Contains(hay, " football ") {
		if strings.Contains(hay, " american ") || strings.Contains(hay, " college ") {
			return Football, false
		}
		return Soccer, true
	}
	return "", false
}

// leagueLabel is what the guide calls the event, or the sport's name.
func leagueLabel(label, sport string) string {
	label = clean(livePfx.ReplaceAllString(label, ""))
	if label != "" && len(label) <= 40 && !strings.ContainsAny(label, "@") {
		return label
	}
	switch sport {
	case Other:
		return "Sports"
	default:
		return strings.ToUpper(sport[:1]) + sport[1:]
	}
}

// Key is s folded for comparison: lower case, accents and punctuation
// gone, words separated by one space.
func Key(s string) string { return strings.Join(lowerWords(s), " ") }

// lowerWords splits s into lower-cased words of letters and digits, with
// accents removed.
func lowerWords(s string) []string {
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return strings.FieldsFunc(b.String(), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
}

// filler words that don't tell two teams apart.
var filler = []string{"fc", "cf", "sc", "afc", "the", "club", "de", "ac", "ss", "us", "cd", "sv", "fk", "bk", "if"}

// teamWords is a team name's distinguishing words.
func teamWords(s string) []string {
	ws := lowerWords(strings.ReplaceAll(s, "&", " and "))
	out := ws[:0:0]
	for _, w := range ws {
		if !slices.Contains(filler, w) {
			out = append(out, w)
		}
	}
	if len(out) == 0 {
		return ws
	}
	return out
}

// SameTeam reports whether names a and b plausibly name the same team: equal,
// or one's words a run at the start or end of the other's ("Packers" and
// "Green Bay Packers", "Man City" never matches "Manchester City" without
// an alias). Short abbreviations only match exactly.
func SameTeam(a, b string) bool {
	wa, wb := teamWords(a), teamWords(b)
	if len(wa) == 0 || len(wb) == 0 {
		return false
	}
	if slices.Equal(wa, wb) {
		return true
	}
	if len(wa) > len(wb) {
		wa, wb = wb, wa
	}
	// One word of 3 letters or fewer (an abbreviation) must match whole.
	if len(wa) == 1 && len(wa[0]) <= 3 {
		return false
	}
	n := len(wa)
	return slices.Equal(wb[:n], wa) || slices.Equal(wb[len(wb)-n:], wa)
}
