package lineup

import (
	"errors"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }

func ch(src, id, title string, num float64, group, epg string) Channel {
	return Channel{Key: Key{src, id}, Title: title, Number: num, Category: group, GroupName: group, EPGID: epg, Image: "logo"}
}

func TestEmptyConfigIsTheSource(t *testing.T) {
	l, _ := Compile(Config{})
	in := ch("x", "1", "US| NEWSLINE HD", 7, "News", "newsline.us")
	r := l.Apply([]Channel{in})[0]
	if r.Hidden || r.Title != in.Title || r.Number != 7 || r.Category != "News" || r.EPGID != "newsline.us" || r.Image != "logo" {
		t.Fatalf("%+v", r)
	}
	if r.SetBy.Name != "source" || r.SetBy.Hidden != "source" {
		t.Errorf("set by %+v", r.SetBy)
	}
}

func TestStripNames(t *testing.T) {
	l, _ := Compile(Config{Strips: []Strip{
		{Text: "US|", Place: "prefix"}, {Text: "HD", Place: "suffix"}, {Text: "FHD", Place: "suffix"},
		{Text: "[backup]", Place: "anywhere"}, {SourceID: "y", Text: "UK:", Place: "prefix"},
	}})
	for _, tc := range []struct{ src, in, want string }{
		{"x", "US| NEWSLINE HD", "NEWSLINE"},
		{"x", "us|  ESPN FHD", "ESPN"},
		{"x", "Fox [BACKUP] News", "Fox News"},
		{"x", "UK: BBC One", "UK: BBC One"},
		{"y", "UK: BBC One", "BBC One"},
		{"x", "HD", "HD"}, // never empties a name
	} {
		if got := l.StripName(tc.src, tc.in); got != tc.want {
			t.Errorf("StripName(%q, %q) = %q, want %q", tc.src, tc.in, got, tc.want)
		}
	}
}

func TestRulesInOrderAndEditsWin(t *testing.T) {
	cfg := Config{
		Defaults: map[string]Default{"x": {Unmatched: "hidden"}},
		Groups:   []Group{{ID: "g", Kind: "group", Name: "Sports"}},
		Rules: []Rule{
			{ID: "a", Enabled: true, Match: Match{All: []Cond{{Field: FieldGroup, Op: OpMatches, Values: []string{"^sports"}}}}, Action: Action{Do: DoShow}},
			{ID: "b", Enabled: true, Match: Match{All: []Cond{{Field: FieldName, Op: OpMatches, Values: []string{"espn"}}}}, Action: Action{Do: DoRename, Find: `^US\| `, Replace: ""}},
			{ID: "c", Enabled: true, Match: Match{All: []Cond{{Field: FieldName, Op: OpMatches, Values: []string{"espn"}}}}, Action: Action{Do: DoRename, Find: ` HD$`, Replace: ""}},
			{ID: "d", Enabled: true, Match: Match{All: []Cond{{Field: FieldName, Op: OpIs, Values: []string{"us| espn 2 hd"}}}}, Action: Action{Do: DoHide}},
			{ID: "e", Enabled: true, Match: Match{All: []Cond{{Field: FieldGroup, Op: OpIs, Values: []string{"Sports"}}}}, Action: Action{Do: DoGroup, Group: "g"}},
			{ID: "off", Enabled: false, Match: Match{All: []Cond{{Field: FieldSource, Op: OpIs, Values: []string{"x"}}}}, Action: Action{Do: DoHide}},
		},
		Edits: map[Key]Edit{{"x", "3"}: {Hidden: ptr(false), Name: ptr("Deuce")}},
	}
	l, err := Compile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	got := l.Apply([]Channel{
		ch("x", "1", "US| ESPN HD", 20, "Sports", "espn"),
		ch("x", "2", "US| NEWSLINE HD", 10, "News", "newsline"),
		ch("x", "3", "US| ESPN 2 HD", 21, "Sports", "espn2"),
	})
	if r := got[0]; r.Hidden || r.Title != "ESPN" || r.Category != GroupCategory("g") || r.SetBy.Name != "rule:c" || r.SetBy.Hidden != "rule:a" {
		t.Errorf("espn %+v", r)
	}
	if r := got[1]; !r.Hidden || r.SetBy.Hidden != "default" {
		t.Errorf("newsline %+v", r)
	}
	if r := got[2]; r.Hidden || r.Title != "Deuce" || r.SetBy.Hidden != "edit" {
		t.Errorf("espn 2 %+v", r)
	}
}

func TestPatternLimits(t *testing.T) {
	for _, p := range []string{"", "a{101}", "(", strings.Repeat("a", 501)} {
		if _, err := CompilePattern(p); !errors.Is(err, ErrBadPattern) {
			t.Errorf("CompilePattern(%.20q) = %v", p, err)
		}
	}
	if re, err := CompilePattern("^us\\|"); err != nil || !re.MatchString("US| NEWSLINE") {
		t.Errorf("case-insensitive: %v", err)
	}
	if err := ValidateRule(Rule{Match: Match{All: []Cond{{Field: FieldName, Op: OpIs, Values: []string{"x"}}}}, Action: Action{Do: DoGroup, Group: "nope"}}, map[string]bool{}); !errors.Is(err, ErrBadRule) {
		t.Errorf("a rule naming a missing group: %v", err)
	}
}

func TestGuideKeys(t *testing.T) {
	for _, k := range []GuideKey{
		{Guide: "g1", Channel: "ESPN.us"},
		{Channel: "newsline.us", OffsetMin: -60},
		{Channel: "", PlaceholderMin: 60, Name: "Local & Co"},
		{Guide: "g", Channel: "a&b=c", OffsetMin: 30, PlaceholderMin: 120, Name: "X"},
	} {
		s := k.String()
		got, ok := ParseGuideKey(s)
		if !ok || got != k {
			t.Errorf("round trip %+v -> %q -> %+v", k, s, got)
		}
	}
	if s := (GuideKey{Channel: "newsline.us"}).String(); s != "newsline.us" {
		t.Errorf("plain key %q", s)
	}
	if SourceEPGID("rt:c=newsline.us&o=60") != "newsline.us" || SourceEPGID("rt:c=x&g=g") != "" || SourceEPGID("newsline.us") != "newsline.us" {
		t.Error("SourceEPGID")
	}
}

func TestGuideChoice(t *testing.T) {
	cfg := Config{
		Guides:  []Guide{{ID: "own-x", SourceID: "x", OffsetMin: 0, Enabled: true}, {ID: "g", OffsetMin: 60, Enabled: true}, {ID: "off", Enabled: false}},
		Matches: map[Key]GuideMatch{{"x", "1"}: {GuideID: "g", ChannelID: "A", Method: "name", Icon: "gicon"}},
		Edits: map[Key]Edit{
			{"x", "2"}: {GuideMode: ptr(GuideManual), GuideID: ptr("g"), GuideChan: ptr("B"), OffsetMin: ptr(-30)},
			{"x", "3"}: {GuideMode: ptr(GuideNone), Placeholder: ptr(60)},
			{"x", "4"}: {GuideMode: ptr(GuideManual), GuideID: ptr("own-x"), GuideChan: ptr("ignored")},
		},
		Defaults: map[string]Default{"x": {Logos: "guide_if_missing"}},
	}
	l, _ := Compile(cfg)
	got := l.Apply([]Channel{ch("x", "1", "One", 1, "", "one"), ch("x", "2", "Two", 2, "", "two"), ch("x", "3", "Three", 3, "", "three"), ch("x", "4", "Four", 4, "", "four")})
	if r := got[0]; r.EPGID != (GuideKey{Guide: "g", Channel: "A", OffsetMin: 60}).String() || r.GuideMethod != "name" || r.Image != "logo" {
		t.Errorf("matched %+v", r)
	}
	if r := got[1]; r.EPGID != (GuideKey{Guide: "g", Channel: "B", OffsetMin: 30}).String() {
		t.Errorf("manual with offset %+v", r)
	}
	if r := got[2]; r.EPGID != (GuideKey{PlaceholderMin: 60, Name: "Three"}).String() || r.GuideMethod != "none" {
		t.Errorf("none with placeholder %+v", r)
	}
	if r := got[3]; r.EPGID != "four" || r.GuideID != "" {
		t.Errorf("own guide picked by hand %+v", r)
	}
}

func TestNormNameAndSimilarity(t *testing.T) {
	for in, want := range map[string]string{
		"US| ESPN 2 HD":   "espn 2",
		"UK: Sky Sports+": "sky sports plus",
		"A&E FHD":         "a and e",
		"HD":              "hd",
	} {
		if got := NormName(in); got != want {
			t.Errorf("NormName(%q) = %q, want %q", in, got, want)
		}
	}
	if s := Similarity("espn 2", "espn 2"); s != 100 {
		t.Errorf("same %d", s)
	}
	if hi, lo := Similarity("fox news channel", "fox news"), Similarity("fox news", "cartoon network"); hi < 60 || lo > 30 || hi <= lo {
		t.Errorf("similar %d, different %d", hi, lo)
	}
}
