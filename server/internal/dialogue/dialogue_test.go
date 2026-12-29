package dialogue

import (
	"slices"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

func TestParse(t *testing.T) {
	vtt := "WEBVTT\r\nKind: captions\r\n\r\nNOTE a comment\r\nthat spans lines\r\n\r\nSTYLE\r\n::cue { color: yellow }\r\n\r\n" +
		"1\r\n00:00:01.000 --> 00:00:02.500 align:start\r\n<i>That’s what</i>\r\n<c.yellow>she said.</c>\r\n\r\n" +
		"00:03.000 --> 00:04.000\r\n[door slams]\r\n\r\n" +
		"00:04,500 --> 00:05,000\r\n- Ada? {\\an8}\r\n- Sam&amp;June!\r\n\r\n" +
		"00:05.100 --> 00:05.900\r\n- Ada? {\\an8}\r\n- Sam&amp;June!\r\n\r\n" +
		"01:00:00.000 --> 01:00:01.250\r\n♪ la la ♪\r\n\r\n" +
		"not a timing --> line\r\nignored\r\n\r\n" +
		"1:02:03.4 --> 1:02:04.45\r\n“Quoted”… <v June>words</v>"
	got := Parse([]byte(vtt))
	want := []Cue{
		{1000, 2500, "That's what she said."},
		{4500, 5900, "Ada? Sam&June!"},
		{3600000, 3601250, "la la"},
		{3723400, 3724450, `"Quoted"... words`},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"<b>Hello</b>\nthere":       "Hello there",
		"{\\i1}Ada{\\i0}\\Nsays hi": "Ada says hi",
		"♪ ♪":                       "",
		"[MUSIC PLAYING]":           "",
		"— Well, then‎.":            "Well, then.",
		"(laughs) Fine.":            "(laughs) Fine.",
		"&lt;3 &quot;em&quot;":      `<3 "em"`,
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
	long := ""
	for range 300 {
		long += "é "
	}
	if got := Clean(long); len(got) > maxCueText || !utfValid(got) {
		t.Errorf("long cue: %d bytes", len(got))
	}
}

func utfValid(s string) bool {
	for _, r := range s {
		if r == '�' {
			return false
		}
	}
	return true
}

func TestSearchable(t *testing.T) {
	for q, want := range map[string]bool{
		"that's what she said": true, "hey": true, "ok": false, "a1 ": false, "12345": false, "  ab ": false, "Señor": true,
	} {
		if got := Searchable(q); got != want {
			t.Errorf("Searchable(%q) = %v", q, got)
		}
	}
	if got := Words("That’s what—she said!"); !slices.Equal(got, []string{"That", "s", "what", "she", "said"}) {
		t.Errorf("words %q", got)
	}
}

func TestPick(t *testing.T) {
	sub := func(i int, lang, format string, opts ...string) source.TextSubtitle {
		s := source.TextSubtitle{Index: i, Language: lang, Format: format}
		for _, o := range opts {
			switch o {
			case "forced":
				s.Forced = true
			case "default":
				s.Default = true
			case "external":
				s.External = true
			case "title-forced":
				s.Title = "English (Forced)"
			}
		}
		return s
	}
	for _, c := range []struct {
		name string
		set  source.TextSubtitleSet
		want int // -1: none
	}{
		{"English over the default", source.TextSubtitleSet{Subtitles: []source.TextSubtitle{
			sub(2, "spa", "subrip", "default"), sub(3, "eng", "subrip"),
		}}, 3},
		{"picture and forced English skipped", source.TextSubtitleSet{OriginalLanguage: "fr", Subtitles: []source.TextSubtitle{
			sub(2, "eng", "pgssub"), sub(3, "eng", "subrip", "forced"), sub(4, "eng", "ass", "title-forced"),
			sub(5, "fre", "subrip"), sub(6, "ger", "subrip", "default"),
		}}, 5},
		{"external file over embedded", source.TextSubtitleSet{Subtitles: []source.TextSubtitle{
			sub(2, "en", "subrip"), sub(9, "eng", "srt", "external"),
		}}, 9},
		{"mov_text counts", source.TextSubtitleSet{Subtitles: []source.TextSubtitle{sub(2, "eng", "mov_text")}}, 2},
		{"default when no language matches", source.TextSubtitleSet{OriginalLanguage: "ja", Subtitles: []source.TextSubtitle{
			sub(2, "spa", "subrip"), sub(3, "ita", "subrip", "default"),
		}}, 3},
		{"the first otherwise", source.TextSubtitleSet{Subtitles: []source.TextSubtitle{
			sub(2, "", "dvd_subtitle"), sub(3, "", "webvtt"), sub(4, "por", "subrip"),
		}}, 3},
		{"only pictures", source.TextSubtitleSet{Subtitles: []source.TextSubtitle{
			sub(2, "eng", "hdmv_pgs_subtitle"), sub(3, "eng", "dvb_subtitle"),
		}}, -1},
		{"remote media is never read", source.TextSubtitleSet{Remote: true, Subtitles: []source.TextSubtitle{
			sub(2, "eng", "subrip"),
		}}, -1},
		{"nothing", source.TextSubtitleSet{}, -1},
	} {
		got, ok := Pick(c.set)
		if (c.want < 0) == ok || (ok && got.Index != c.want) {
			t.Errorf("%s: %+v %v, want %d", c.name, got, ok, c.want)
		}
	}
	if !SameLanguage("fre", "fr") || !SameLanguage("ger", "deu") || SameLanguage("eng", "") || SameLanguage("en", "es") {
		t.Error("SameLanguage")
	}
}
