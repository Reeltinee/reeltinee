// Package lineup works out what each live channel looks like to viewers:
// its source's values, then the channel-name editor, the source's default,
// the rules in order, and finally the channel's own edit, which always wins.
// It is pure: the catalog loads the stored configuration and the source's
// channels, calls Apply, and writes the result (see catalog/lineup.go), and
// the admin API calls it to preview a rule.
//
// With an empty Config, Apply returns every channel exactly as its source
// sent it.
package lineup

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Key is a channel's identity: its source and the source's own item ID.
type Key struct {
	SourceID string
	ItemID   string
}

// Channel is a channel as its source sent it.
type Channel struct {
	Key
	Title    string
	Number   float64
	Category string // the source's group ID
	// GroupName is the source group's name, which group conditions match.
	GroupName string
	Image     string
	EPGID     string
}

// Result is a channel as viewers see it.
type Result struct {
	Key
	Hidden bool
	Title  string
	Number float64
	// Category is the catalog category: the source's group ID, or
	// GroupCategory(id) for a custom group.
	Category string
	// Group is the custom group's ID, or "".
	Group string
	Image string
	// EPGID is the key the guide looks the channel's programs up by: the
	// source's own EPG ID when nothing changes it, else a GuideKey.
	EPGID string
	// Guide is where the channel's programs come from: GuideID is "" for
	// the source's own guide, and Method says how it was chosen.
	GuideID, GuideChannel, GuideMethod string
	OffsetMin                          int
	PlaceholderMin                     int
	// Waiting is true while a new channel waits for an admin's review.
	Waiting bool
	// SetBy says what decided each field: "source", "default", "review",
	// "strip", "rule:<id>", "group:<id>", "guide" or "edit".
	SetBy SetBy
}

// SetBy names what decided each of a Result's fields.
type SetBy struct {
	Name        string `json:"name"`
	Number      string `json:"number"`
	Group       string `json:"group"`
	Image       string `json:"image"`
	Hidden      string `json:"hidden"`
	Guide       string `json:"guide"`
	Offset      string `json:"offset"`
	Placeholder string `json:"placeholder"`
}

// Condition fields and operators.
const (
	FieldSource = "source"
	FieldGroup  = "group"
	FieldName   = "name"

	OpIs         = "is"
	OpIsNot      = "is_not"
	OpMatches    = "matches"
	OpNotMatches = "not_matches"
)

// Actions.
const (
	DoShow        = "show"
	DoHide        = "hide"
	DoGroup       = "group"
	DoRename      = "rename"
	DoOffset      = "offset"
	DoPlaceholder = "placeholder"
)

// Rule is one rule: when every condition holds, do the action.
type Rule struct {
	ID      string
	Enabled bool
	Match   Match
	Action  Action
}

// Match is a rule's conditions, all of which must hold.
type Match struct {
	All []Cond `json:"all"`
}

// Cond is one condition. Values are alternatives: "is" holds when the
// field equals one of them (case-insensitively), "matches" when one of
// them, a regular expression, matches it.
type Cond struct {
	Field  string   `json:"field"`
	Op     string   `json:"op"`
	Values []string `json:"values"`
}

// Action is what a rule does.
type Action struct {
	Do string `json:"do"`
	// Group is a custom group's ID, for DoGroup.
	Group string `json:"group,omitempty"`
	// Find, a regular expression, and Replace ($1 and so on allowed), for
	// DoRename.
	Find    string `json:"find,omitempty"`
	Replace string `json:"replace,omitempty"`
	// Minutes for DoOffset (-720 to 720) and DoPlaceholder (0, 30, 60, 120,
	// 180).
	Minutes int `json:"minutes,omitempty"`
}

// Edit is an admin's edit of one channel. A nil field is not edited.
type Edit struct {
	Name        *string
	Number      *float64
	Group       *string
	Image       *string
	Hidden      *bool
	GuideMode   *string // "auto", "own", "manual", "none"
	GuideID     *string
	GuideChan   *string
	OffsetMin   *int
	Placeholder *int
}

// Guide modes.
const (
	GuideAuto   = "auto"
	GuideOwn    = "own"
	GuideManual = "manual"
	GuideNone   = "none"
)

// Group is a custom group or favorites list.
type Group struct {
	ID         string
	Kind       string // "group" or "list"
	Name       string
	Position   int
	NumberFrom *float64
}

// Default is a source's setting for what no rule decides.
type Default struct {
	Unmatched string // "shown" or "hidden"
	HoldNew   bool
	Logos     string // "source", "guide", "guide_if_missing"
}

// Strip is one channel-name editor entry.
type Strip struct {
	SourceID string // "" for every source
	Text     string
	Place    string // "prefix", "suffix", "anywhere"
}

// Match is the matcher's choice of guide for a channel.
type GuideMatch struct {
	GuideID   string
	ChannelID string
	Method    string
	// Icon is the guide channel's logo, an absolute URL or "".
	Icon string
}

// Guide is an XMLTV guide's lineup settings.
type Guide struct {
	ID        string
	SourceID  string // set for a source's own guide
	OffsetMin int
	Enabled   bool
}

// Config is the whole stored lineup configuration.
type Config struct {
	Defaults map[string]Default
	Rules    []Rule
	Groups   []Group
	Strips   []Strip
	Edits    map[Key]Edit
	Matches  map[Key]GuideMatch
	Guides   []Guide
	// Waiting holds the channels waiting for review.
	Waiting map[Key]bool
	// PlaceholderMin is the default placeholder for channels no guide
	// matches (0: none).
	PlaceholderMin int
	// Icons holds guide channels' logos by guide ID and channel ID, for a
	// manual guide choice.
	Icons map[[2]string]string
}

// Lineup is a compiled Config.
type Lineup struct {
	cfg    Config
	rules  []compiledRule
	groups map[string]Group
	guides map[string]Guide
	own    map[string]Guide // a source's own guide, by source ID
	strips []compiledStrip
}

type compiledStrip struct {
	Strip
	re *regexp.Regexp // for "anywhere"
}

type compiledRule struct {
	Rule
	conds []compiledCond
	find  *regexp.Regexp
}

type compiledCond struct {
	Cond
	res []*regexp.Regexp
}

// Errors Compile and Validate return.
var (
	ErrBadPattern = errors.New("lineup: bad pattern")
	ErrBadRule    = errors.New("lineup: bad rule")
)

// Limits.
const (
	MaxPattern   = 500
	maxRepeat    = 100
	MaxName      = 200
	MaxRules     = 200
	MaxGroups    = 200
	MaxStrips    = 200
	MaxOffsetMin = 720
)

// GroupCategory is the catalog category of a custom group.
func GroupCategory(id string) string { return "lineup:" + id }

// GroupFromCategory is the custom group ID a catalog category names, if it
// names one.
func GroupFromCategory(cat string) (string, bool) { return strings.CutPrefix(cat, "lineup:") }

// CompilePattern compiles an admin's regular expression: RE2 of at most
// MaxPattern bytes, refused when a repeat count is over 100. Matching is
// case-insensitive.
func CompilePattern(p string) (*regexp.Regexp, error) {
	if p == "" || len(p) > MaxPattern {
		return nil, fmt.Errorf("%w: a pattern is 1 to %d bytes", ErrBadPattern, MaxPattern)
	}
	re, err := syntax.Parse(p, syntax.Perl)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadPattern, err)
	}
	if bigRepeat(re) {
		return nil, fmt.Errorf("%w: repeat counts are at most %d", ErrBadPattern, maxRepeat)
	}
	c, err := regexp.Compile("(?i)" + p)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadPattern, err)
	}
	return c, nil
}

func bigRepeat(re *syntax.Regexp) bool {
	if re.Op == syntax.OpRepeat && (re.Max > maxRepeat || re.Min > maxRepeat) {
		return true
	}
	for _, s := range re.Sub {
		if bigRepeat(s) {
			return true
		}
	}
	return false
}

// ValidateRule checks a rule without compiling it into a lineup; groups
// lists the custom groups' IDs (nil to skip that check).
func ValidateRule(r Rule, groups map[string]bool) error {
	_, err := compileRule(r, groups)
	return err
}

func compileRule(r Rule, groups map[string]bool) (compiledRule, error) {
	cr := compiledRule{Rule: r}
	if len(r.Match.All) < 1 || len(r.Match.All) > 3 {
		return cr, fmt.Errorf("%w: a rule has 1 to 3 conditions", ErrBadRule)
	}
	for _, c := range r.Match.All {
		switch c.Field {
		case FieldSource, FieldGroup, FieldName:
		default:
			return cr, fmt.Errorf("%w: unknown field %q", ErrBadRule, c.Field)
		}
		if len(c.Values) < 1 || len(c.Values) > 50 {
			return cr, fmt.Errorf("%w: a condition has 1 to 50 values", ErrBadRule)
		}
		cc := compiledCond{Cond: c}
		switch c.Op {
		case OpIs, OpIsNot:
		case OpMatches, OpNotMatches:
			for _, v := range c.Values {
				re, err := CompilePattern(v)
				if err != nil {
					return cr, err
				}
				cc.res = append(cc.res, re)
			}
		default:
			return cr, fmt.Errorf("%w: unknown operator %q", ErrBadRule, c.Op)
		}
		cr.conds = append(cr.conds, cc)
	}
	a := r.Action
	switch a.Do {
	case DoShow, DoHide:
	case DoGroup:
		if a.Group == "" || groups != nil && !groups[a.Group] {
			return cr, fmt.Errorf("%w: no such group", ErrBadRule)
		}
	case DoRename:
		re, err := CompilePattern(a.Find)
		if err != nil {
			return cr, err
		}
		if len(a.Replace) > MaxName {
			return cr, fmt.Errorf("%w: a replacement is at most %d bytes", ErrBadRule, MaxName)
		}
		cr.find = re
	case DoOffset:
		if a.Minutes < -MaxOffsetMin || a.Minutes > MaxOffsetMin {
			return cr, fmt.Errorf("%w: an offset is -720 to 720 minutes", ErrBadRule)
		}
	case DoPlaceholder:
		if !ValidPlaceholder(a.Minutes) {
			return cr, fmt.Errorf("%w: placeholders are 0, 30, 60, 120 or 180 minutes", ErrBadRule)
		}
	default:
		return cr, fmt.Errorf("%w: unknown action %q", ErrBadRule, a.Do)
	}
	return cr, nil
}

// ValidPlaceholder reports whether m is a placeholder length.
func ValidPlaceholder(m int) bool {
	switch m {
	case 0, 30, 60, 120, 180:
		return true
	}
	return false
}

// Compile checks and compiles cfg. A rule that no longer compiles (a group
// it names was deleted) is skipped rather than failing the lineup.
func Compile(cfg Config) (*Lineup, error) {
	l := &Lineup{cfg: cfg, groups: map[string]Group{}, guides: map[string]Guide{}, own: map[string]Guide{}}
	ids := map[string]bool{}
	for _, g := range cfg.Groups {
		l.groups[g.ID] = g
		if g.Kind != "list" {
			ids[g.ID] = true
		}
	}
	for _, g := range cfg.Guides {
		l.guides[g.ID] = g
		if g.SourceID != "" {
			l.own[g.SourceID] = g
		}
	}
	for _, r := range cfg.Rules {
		if !r.Enabled {
			continue
		}
		cr, err := compileRule(r, ids)
		if err != nil {
			continue
		}
		l.rules = append(l.rules, cr)
	}
	for _, s := range cfg.Strips {
		if s.Text != "" {
			cs := compiledStrip{Strip: s}
			if s.Place == "anywhere" {
				cs.re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(s.Text))
			}
			l.strips = append(l.strips, cs)
		}
	}
	return l, nil
}

func (c compiledCond) holds(ch Channel) bool {
	var v string
	switch c.Field {
	case FieldSource:
		v = ch.SourceID
	case FieldGroup:
		v = ch.GroupName
	case FieldName:
		v = ch.Title
	}
	any := false
	switch c.Op {
	case OpIs, OpIsNot:
		for _, want := range c.Values {
			if strings.EqualFold(strings.TrimSpace(want), strings.TrimSpace(v)) {
				any = true
				break
			}
		}
	default:
		for _, re := range c.res {
			if re.MatchString(v) {
				any = true
				break
			}
		}
	}
	if c.Op == OpIsNot || c.Op == OpNotMatches {
		return !any
	}
	return any
}

// Matches reports whether rule r's conditions hold for ch.
func (r compiledRule) matches(ch Channel) bool {
	for _, c := range r.conds {
		if !c.holds(ch) {
			return false
		}
	}
	return true
}

// StripName applies the channel-name editor to a source's name.
func (l *Lineup) StripName(sourceID, name string) string {
	out := name
	for _, s := range l.strips {
		if s.SourceID != "" && s.SourceID != sourceID {
			continue
		}
		out = stripOne(out, s)
	}
	out = strings.TrimSpace(out)
	if out == "" {
		return name
	}
	return out
}

func stripOne(name string, s compiledStrip) string {
	switch s.Place {
	case "prefix":
		t := strings.TrimLeftFunc(name, unicode.IsSpace)
		if len(t) >= len(s.Text) && strings.EqualFold(t[:len(s.Text)], s.Text) && boundary(lastRune(s.Text), firstRune(t[len(s.Text):])) {
			return strings.TrimLeftFunc(t[len(s.Text):], unicode.IsSpace)
		}
	case "suffix":
		t := strings.TrimRightFunc(name, unicode.IsSpace)
		if len(t) >= len(s.Text) && strings.EqualFold(t[len(t)-len(s.Text):], s.Text) && boundary(lastRune(t[:len(t)-len(s.Text)]), firstRune(s.Text)) {
			return strings.TrimRightFunc(t[:len(t)-len(s.Text)], unicode.IsSpace)
		}
	case "anywhere":
		return strings.Join(strings.Fields(s.re.ReplaceAllString(name, " ")), " ")
	}
	return name
}

// Apply works out every channel's Result. It takes all channels at once
// because a custom group's numbering spans sources. The results are in
// the order of chs.
func (l *Lineup) Apply(chs []Channel) []Result {
	out := make([]Result, len(chs))
	for i, ch := range chs {
		out[i] = l.one(ch)
	}
	l.number(chs, out)
	return out
}

func (l *Lineup) one(ch Channel) Result {
	r := Result{Key: ch.Key, Title: ch.Title, Number: ch.Number, Category: ch.Category, Image: ch.Image,
		SetBy: SetBy{Name: "source", Number: "source", Group: "source", Image: "source", Hidden: "source",
			Guide: "source", Offset: "source", Placeholder: "source"}}
	def := l.cfg.Defaults[ch.SourceID]
	if def.Unmatched == "hidden" {
		r.Hidden, r.SetBy.Hidden = true, "default"
	}
	if def.HoldNew && l.cfg.Waiting[ch.Key] {
		r.Hidden, r.SetBy.Hidden = true, "review"
	}
	r.Waiting = l.cfg.Waiting[ch.Key]
	if s := l.StripName(ch.SourceID, ch.Title); s != ch.Title {
		r.Title, r.SetBy.Name = s, "strip"
	}
	offset, offsetBy := 0, ""
	placeholder := l.cfg.PlaceholderMin
	if placeholder > 0 {
		r.SetBy.Placeholder = "default"
	}
	for _, cr := range l.rules {
		if !cr.matches(ch) {
			continue
		}
		by := "rule:" + cr.ID
		switch cr.Action.Do {
		case DoShow:
			if r.SetBy.Hidden != "review" {
				r.Hidden, r.SetBy.Hidden = false, by
			}
		case DoHide:
			r.Hidden, r.SetBy.Hidden = true, by
		case DoGroup:
			r.Group, r.SetBy.Group = cr.Action.Group, by
		case DoRename:
			if n := strings.TrimSpace(cr.find.ReplaceAllString(r.Title, cr.Action.Replace)); n != "" {
				r.Title, r.SetBy.Name = truncate(n, MaxName), by
			}
		case DoOffset:
			offset, offsetBy = cr.Action.Minutes, by
		case DoPlaceholder:
			placeholder, r.SetBy.Placeholder = cr.Action.Minutes, by
		}
	}
	e, edited := l.cfg.Edits[ch.Key]
	if edited {
		if e.Name != nil {
			r.Title, r.SetBy.Name = *e.Name, "edit"
		}
		if e.Hidden != nil {
			r.Hidden, r.SetBy.Hidden = *e.Hidden, "edit"
		}
		if e.Group != nil {
			if _, ok := l.groups[*e.Group]; ok || *e.Group == "" {
				r.Group, r.SetBy.Group = *e.Group, "edit"
			}
		}
		if e.OffsetMin != nil {
			offset, offsetBy = *e.OffsetMin, "edit"
		}
		if e.Placeholder != nil {
			placeholder, r.SetBy.Placeholder = *e.Placeholder, "edit"
		}
	}
	if g, ok := l.groups[r.Group]; r.Group != "" && (!ok || g.Kind == "list") {
		r.Group, r.SetBy.Group = "", "source"
	}
	if r.Group != "" {
		r.Category = GroupCategory(r.Group)
	}
	// The guide: the edit's choice, else the matcher's, else the source's own.
	mode := GuideAuto
	if edited && e.GuideMode != nil {
		mode = *e.GuideMode
	}
	var icon string
	switch mode {
	case GuideNone:
		r.GuideMethod, r.SetBy.Guide = "none", "edit"
	case GuideManual:
		if e.GuideID != nil && e.GuideChan != nil {
			r.GuideID, r.GuideChannel, r.GuideMethod, r.SetBy.Guide = *e.GuideID, *e.GuideChan, "manual", "edit"
			icon = l.cfg.Icons[[2]string{*e.GuideID, *e.GuideChan}]
		}
	case GuideOwn:
		r.GuideChannel, r.GuideMethod, r.SetBy.Guide = ch.EPGID, "own", "edit"
	default:
		if m, ok := l.cfg.Matches[ch.Key]; ok && m.GuideID != "" {
			r.GuideID, r.GuideChannel, r.GuideMethod, r.SetBy.Guide = m.GuideID, m.ChannelID, m.Method, "guide"
			icon = m.Icon
		} else {
			r.GuideChannel, r.GuideMethod = ch.EPGID, "own"
		}
	}
	if r.GuideMethod == "" {
		// A manual choice whose guide was deleted.
		r.GuideChannel, r.GuideMethod = ch.EPGID, "own"
	}
	if r.GuideID != "" {
		if g, ok := l.guides[r.GuideID]; !ok || g.SourceID == ch.SourceID {
			// The source's own guide chosen by hand is "own", by the
			// channel's own EPG ID (which a source may change under the
			// same channel); a guide that is gone falls back to it too.
			r.GuideID, r.GuideChannel, r.GuideMethod = "", ch.EPGID, "own"
		}
	}
	guideOffset := 0
	if r.GuideMethod != "none" {
		var g Guide
		var ok bool
		if r.GuideID != "" {
			g, ok = l.guides[r.GuideID]
		} else {
			g, ok = l.own[ch.SourceID]
		}
		if ok {
			if !g.Enabled {
				r.GuideID, r.GuideChannel, r.GuideMethod = "", "", "none"
				if r.SetBy.Guide == "source" {
					r.SetBy.Guide = "guide"
				}
			} else {
				guideOffset = g.OffsetMin
			}
		}
	}
	if r.GuideMethod == "none" {
		r.GuideChannel = ""
	}
	r.OffsetMin = guideOffset + offset
	if offsetBy != "" {
		r.SetBy.Offset = offsetBy
	} else if guideOffset != 0 {
		r.SetBy.Offset = "guide"
	}
	r.PlaceholderMin = placeholder
	r.EPGID = GuideKey{Guide: r.GuideID, Channel: r.GuideChannel, OffsetMin: r.OffsetMin,
		PlaceholderMin: placeholder, Name: r.Title}.String()
	// Logos: the edit's, else a guide's where the source prefers one.
	switch def.Logos {
	case "guide":
		if icon != "" {
			r.Image, r.SetBy.Image = icon, "guide"
		}
	case "guide_if_missing":
		if icon != "" && ch.Image == "" {
			r.Image, r.SetBy.Image = icon, "guide"
		}
	}
	if edited && e.Image != nil {
		r.Image, r.SetBy.Image = *e.Image, "edit"
	}
	if edited && e.Number != nil {
		r.Number, r.SetBy.Number = *e.Number, "edit"
	}
	return r
}

// number gives channels in a custom group with a numbering range, and no
// number of their own, the group's next free numbers: in the source's
// number order, then name, then ID, skipping numbers edits pin.
func (l *Lineup) number(chs []Channel, out []Result) {
	pinned := map[float64]bool{}
	byGroup := map[string][]int{}
	for i, r := range out {
		if r.SetBy.Number == "edit" {
			pinned[r.Number] = true
			continue
		}
		if r.Group != "" && !r.Hidden {
			if g := l.groups[r.Group]; g.NumberFrom != nil {
				byGroup[r.Group] = append(byGroup[r.Group], i)
			}
		}
	}
	for gid, idx := range byGroup {
		slices.SortFunc(idx, func(a, b int) int {
			return cmp.Or(cmp.Compare(chs[a].Number, chs[b].Number),
				strings.Compare(strings.ToLower(out[a].Title), strings.ToLower(out[b].Title)),
				strings.Compare(chs[a].SourceID, chs[b].SourceID),
				strings.Compare(chs[a].ItemID, chs[b].ItemID))
		})
		n := *l.groups[gid].NumberFrom
		for _, i := range idx {
			for pinned[n] {
				n++
			}
			out[i].Number, out[i].SetBy.Number = n, "group:"+gid
			n++
		}
	}
}

// boundary reports whether a cut between runes a and b doesn't split a
// word: "HD" is a suffix of "ESPN HD" but not of "ESPN FHD".
func boundary(a, b rune) bool {
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }
	return a == 0 || b == 0 || !word(a) || !word(b)
}

func firstRune(s string) rune {
	r, _ := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError {
		return 0
	}
	return r
}

func lastRune(s string) rune {
	r, _ := utf8.DecodeLastRuneInString(s)
	if r == utf8.RuneError {
		return 0
	}
	return r
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// GuideKey is how a channel's effective EPG ID says where its programs come
// from when that isn't simply its source's own guide under its own EPG ID.
// The guide resolves it (api/lineupguide.go).
type GuideKey struct {
	Guide          string // "" for the channel's source's own guide
	Channel        string // the guide's channel ID
	OffsetMin      int
	PlaceholderMin int
	Name           string // the channel's name, for placeholders
}

const keyPrefix = "rt:"

// String encodes k: the plain channel ID when it is the source's own guide
// with no offset and no placeholder, so an untouched lineup keeps its EPG
// IDs.
func (k GuideKey) String() string {
	if k.Guide == "" && k.OffsetMin == 0 && k.PlaceholderMin == 0 && !strings.HasPrefix(k.Channel, keyPrefix) {
		return k.Channel
	}
	v := url.Values{}
	if k.Guide != "" {
		v.Set("g", k.Guide)
	}
	if k.Channel != "" {
		v.Set("c", k.Channel)
	}
	if k.OffsetMin != 0 {
		v.Set("o", strconv.Itoa(k.OffsetMin))
	}
	if k.PlaceholderMin != 0 {
		v.Set("p", strconv.Itoa(k.PlaceholderMin))
		v.Set("n", k.Name)
	}
	return keyPrefix + v.Encode()
}

// ParseGuideKey decodes an effective EPG ID. ok is false for a plain one,
// which is k.Channel with nothing else set.
func ParseGuideKey(s string) (k GuideKey, ok bool) {
	rest, ok := strings.CutPrefix(s, keyPrefix)
	if !ok {
		return GuideKey{Channel: s}, false
	}
	v, err := url.ParseQuery(rest)
	if err != nil {
		return GuideKey{}, true
	}
	k.Guide, k.Channel, k.Name = v.Get("g"), v.Get("c"), v.Get("n")
	k.OffsetMin, _ = strconv.Atoi(v.Get("o"))
	k.PlaceholderMin, _ = strconv.Atoi(v.Get("p"))
	return k, true
}

// SourceEPGID is the channel's own guide ID behind an effective EPG ID, or
// "" when its programs come from another guide or none.
func SourceEPGID(effective string) string {
	k, _ := ParseGuideKey(effective)
	if k.Guide != "" {
		return ""
	}
	return k.Channel
}

// qualityWords are trailing words providers add to names that say nothing
// about which channel it is.
var qualityWords = map[string]bool{"hd": true, "fhd": true, "uhd": true, "sd": true, "4k": true, "hevc": true,
	"h265": true, "1080p": true, "720p": true, "1080": true, "720": true, "50fps": true, "60fps": true, "hdr": true,
	"raw": true, "backup": true}

var countryPrefix = regexp.MustCompile(`^\s*[A-Za-z]{2,3}\s*[|:\-]\s*`)

// NormName is a channel name as matching compares it: lower case, without a
// country prefix ("US| "), punctuation or trailing quality words, and with
// "&" as "and".
func NormName(s string) string {
	s = countryPrefix.ReplaceAllString(s, "")
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, "&", " and ")
	s = strings.ReplaceAll(s, "+", " plus ")
	words := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	for len(words) > 1 && qualityWords[words[len(words)-1]] {
		words = words[:len(words)-1]
	}
	return strings.Join(words, " ")
}

// Similarity scores how alike two normalized names are, 0 to 100: the Dice
// coefficient of their letter pairs, with whole-word agreement weighed in.
func Similarity(a, b string) int {
	if a == "" || b == "" {
		return 0
	}
	if a == b {
		return 100
	}
	pa, pb := bigrams(a), bigrams(b)
	if len(pa) == 0 || len(pb) == 0 {
		return 0
	}
	inter := 0
	for g, n := range pa {
		inter += min(n, pb[g])
	}
	na, nb := 0, 0
	for _, n := range pa {
		na += n
	}
	for _, n := range pb {
		nb += n
	}
	dice := 2 * float64(inter) / float64(na+nb)
	wa, wb := strings.Fields(a), strings.Fields(b)
	common := 0
	for _, w := range wa {
		if slices.Contains(wb, w) {
			common++
		}
	}
	words := float64(common) / float64(max(len(wa), len(wb)))
	return int(math.Round(100 * (0.7*dice + 0.3*words)))
}

func bigrams(s string) map[string]int {
	r := []rune(strings.ReplaceAll(s, " ", ""))
	out := map[string]int{}
	for i := 0; i+1 < len(r); i++ {
		out[string(r[i:i+2])]++
	}
	return out
}

// RuleMatches reports whether rule r's conditions hold for ch, whether or
// not r is in the lineup. A rule that doesn't compile matches nothing.
func (l *Lineup) RuleMatches(r Rule, ch Channel) bool {
	cr, err := compileRule(r, nil)
	return err == nil && cr.matches(ch)
}

// CountMatching counts the channels rule r's conditions hold for.
func (l *Lineup) CountMatching(r Rule, chs []Channel) int {
	cr, err := compileRule(r, nil)
	if err != nil {
		return 0
	}
	n := 0
	for _, ch := range chs {
		if cr.matches(ch) {
			n++
		}
	}
	return n
}
