// Package dialogue turns a subtitle into the lines dialogue search keeps:
// it reads WebVTT (what a media server converts any text subtitle to),
// takes the markup out of each cue, and picks which of an item's
// subtitles to read. It does no I/O; api/dialogue.go fetches and stores,
// catalog/dialogue.go searches.
package dialogue

import (
	"bufio"
	"bytes"
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/language"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Cue is one line as stored: when it is spoken, in milliseconds from the
// start, and its words without markup.
type Cue struct {
	StartMS, EndMS int64
	Text           string
}

// Bounds on what one subtitle may add: a feature film has 1,000 to 2,000
// cues, so these only stop a broken or hostile file.
const (
	MaxCues    = 20000
	maxCueText = 400
)

// Parse reads a WebVTT file into cleaned cues, in start order, dropping
// those with nothing left to search (sound effects, music notes) and
// merging a cue into the one before when it repeats it back to back (ASS
// files converted to WebVTT often split one line into several cues).
// SubRip's comma before the milliseconds is accepted too.
func Parse(b []byte) []Cue {
	var out []Cue
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var (
		in         bool
		start, end int64
		lines      []string
	)
	flush := func() {
		if in {
			add(&out, start, end, Clean(strings.Join(lines, "\n")))
		}
		in, lines = false, lines[:0]
	}
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		if in {
			lines = append(lines, line)
			continue
		}
		if s, e, ok := timing(line); ok {
			in, start, end = true, s, e
		}
		// Anything else outside a cue is a header, a cue's identifier, or
		// a NOTE, STYLE or REGION block, none of them spoken.
	}
	flush()
	return out
}

// add appends a cleaned cue to out, or extends the last one when it
// says the same and follows it closely.
func add(out *[]Cue, start, end int64, text string) {
	if text == "" || len(*out) >= MaxCues {
		return
	}
	if end < start {
		end = start
	}
	if n := len(*out); n > 0 {
		last := &(*out)[n-1]
		if last.Text == text && start-last.EndMS <= 1000 && start >= last.StartMS {
			last.EndMS = max(last.EndMS, end)
			return
		}
	}
	*out = append(*out, Cue{StartMS: start, EndMS: end, Text: text})
}

// timing reads a cue timing line, "00:01:02.500 --> 00:01:04.000" with
// any settings after it; hours are optional.
func timing(line string) (start, end int64, ok bool) {
	a, b, found := strings.Cut(line, "-->")
	if !found {
		return 0, 0, false
	}
	start, ok1 := clock(strings.TrimSpace(a))
	fields := strings.Fields(b)
	if len(fields) == 0 {
		return 0, 0, false
	}
	end, ok2 := clock(fields[0])
	return start, end, ok1 && ok2
}

// clock reads [hh:]mm:ss.ttt (or ss,ttt) as milliseconds.
func clock(s string) (int64, bool) {
	s = strings.Replace(s, ",", ".", 1)
	main, frac, _ := strings.Cut(s, ".")
	parts := strings.Split(main, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	var ms int64
	for _, p := range parts {
		n, err := strconv.ParseInt(p, 10, 64)
		if err != nil || n < 0 {
			return 0, false
		}
		ms = ms*60 + n
	}
	ms *= 1000
	if frac != "" {
		if len(frac) > 3 {
			frac = frac[:3]
		}
		for len(frac) < 3 {
			frac += "0"
		}
		n, err := strconv.ParseInt(frac, 10, 64)
		if err != nil {
			return 0, false
		}
		ms += n
	}
	return ms, true
}

var (
	// tags are WebVTT's and HTML's (<i>, <c.yellow>, <v Ada>, <00:01.000>).
	tags = regexp.MustCompile(`<[^>]*>`)
	// assOverrides are ASS override blocks left in the text ({\an8}, {\i1}).
	assOverrides = regexp.MustCompile(`\{\\[^}]*\}`)
	// sounds are a hearing-impaired track's descriptions: [door slams].
	sounds = regexp.MustCompile(`\[[^\]]*\]`)
	// speakerDash is a line's leading dash naming a change of speaker.
	speakerDash = regexp.MustCompile(`(?m)^\s*[-\x{2010}\x{2011}\x{2013}\x{2014}]+\s*`)
	spaces      = regexp.MustCompile(`\s+`)
)

// quotes are the typographic quotes and apostrophes a subtitle uses, as
// people type them.
var quotes = strings.NewReplacer(
	"\u2018", "'", "\u2019", "'", "\u201a", "'", "\u201b", "'", "\u2032", "'", "`", "'",
	"\u201c", `"`, "\u201d", `"`, "\u201e", `"`, "\u201f", `"`, "\u2033", `"`,
	"\u2026", "...", `\N`, " ", `\n`, " ", `\h`, " ",
)

// Clean is a cue's text as stored: markup, sound descriptions and music
// notes out, speaker dashes off, quotes straight, one line. It is "" when
// no letter or digit is left.
func Clean(s string) string {
	s = tags.ReplaceAllString(s, "")
	s = assOverrides.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = quotes.Replace(s)
	s = sounds.ReplaceAllString(s, " ")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\u266a' || r == '\u266b' || r == '\u266c' || r == '\u2669':
			return ' '
		case r == '\u00a0' || r == '\t':
			return ' '
		case unicode.Is(unicode.Cf, r), unicode.IsControl(r) && r != '\n':
			// Direction marks and other invisible characters.
			return -1
		}
		return r
	}, s)
	s = speakerDash.ReplaceAllString(s, "")
	s = strings.TrimSpace(spaces.ReplaceAllString(s, " "))
	if !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) {
		return ""
	}
	if len(s) > maxCueText {
		cut := maxCueText
		for cut > 0 && !utfStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return s
}

func utfStart(b byte) bool { return b&0xC0 != 0x80 }

// Words are a query's words as the index splits text: runs of letters and
// digits, so "that's" is "that" and "s" there as here. At most 12.
func Words(q string) []string {
	w := strings.FieldsFunc(quotes.Replace(q), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	if len(w) > 12 {
		w = w[:12]
	}
	return w
}

// Searchable reports whether q is worth searching lines for: at least 3
// characters, 2 of them letters. A shorter query would match most lines.
func Searchable(q string) bool {
	q = strings.TrimSpace(q)
	letters := 0
	for _, r := range q {
		if unicode.IsLetter(r) {
			letters++
		}
	}
	return len([]rune(q)) >= 3 && letters >= 2 && len(Words(q)) > 0
}

// textFormats are the subtitle formats that hold text, as servers name
// their codecs. Picture subtitles (PGS, VobSub, DVB) are not read.
var textFormats = map[string]bool{
	"srt": true, "subrip": true, "ass": true, "ssa": true, "vtt": true, "webvtt": true,
	"mov_text": true, "ttml": true, "text": true,
}

// Pick chooses the subtitle dialogue search reads from an item's set: the
// viewer's languages are unknown, so English, else the item's original
// language, else the one the source marks default, else the first. Only
// text formats count, and never one forced (it holds only the lines in
// another language, or signs). Among equals an external file wins, as the
// server reads it without opening the video, then a default one. ok is
// false when none will do, or when the set is Remote.
func Pick(set source.TextSubtitleSet) (source.TextSubtitle, bool) {
	if set.Remote {
		return source.TextSubtitle{}, false
	}
	var usable []source.TextSubtitle
	for _, s := range set.Subtitles {
		if textFormats[strings.ToLower(s.Format)] && !s.Forced && !strings.Contains(strings.ToLower(s.Title), "forced") {
			usable = append(usable, s)
		}
	}
	if len(usable) == 0 {
		return source.TextSubtitle{}, false
	}
	best := func(match func(source.TextSubtitle) bool) (source.TextSubtitle, bool) {
		var got source.TextSubtitle
		found := false
		for _, s := range usable {
			if !match(s) {
				continue
			}
			if !found || better(s, got) {
				got, found = s, true
			}
		}
		return got, found
	}
	if s, ok := best(func(s source.TextSubtitle) bool { return SameLanguage(s.Language, "en") }); ok {
		return s, true
	}
	if set.OriginalLanguage != "" {
		if s, ok := best(func(s source.TextSubtitle) bool { return SameLanguage(s.Language, set.OriginalLanguage) }); ok {
			return s, true
		}
	}
	if s, ok := best(func(s source.TextSubtitle) bool { return s.Default }); ok {
		return s, true
	}
	return usable[0], true
}

// better orders subtitles of one language: an external file, then the
// default, then the earlier stream.
func better(a, b source.TextSubtitle) bool {
	if a.External != b.External {
		return a.External
	}
	if a.Default != b.Default {
		return a.Default
	}
	return a.Index < b.Index
}

// SameLanguage reports whether two ISO 639 codes (two or three letters,
// "eng" or "en", "fre" or "fra" or "fr") name one language.
func SameLanguage(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ta, err1 := language.Parse(a)
	tb, err2 := language.Parse(b)
	if err1 != nil || err2 != nil {
		return strings.EqualFold(a, b)
	}
	ba, _ := ta.Base()
	bb, _ := tb.Base()
	return ba == bb
}
