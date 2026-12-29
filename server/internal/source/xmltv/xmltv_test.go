package xmltv

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func programme(start time.Time, desc string) string {
	const f = "20060102150405 -0700"
	return fmt.Sprintf(`<programme start="%s" stop="%s" channel="c"><title>T</title><desc>%s</desc></programme>`,
		start.Format(f), start.Add(time.Hour).Format(f), desc)
}

// A parse keeps only the window, bounded descriptions and at most
// MaxProgrammes, however large the feed.
func TestParseWithBounds(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	var b strings.Builder
	b.WriteString("<tv>")
	b.WriteString(programme(now.Add(-8*24*time.Hour), "old"))
	b.WriteString(programme(now, strings.Repeat("ü", MaxDescription)))
	b.WriteString(programme(now.Add(8*24*time.Hour), "far"))
	b.WriteString("</tv>")
	g, err := ParseWith(strings.NewReader(b.String()), Around(now))
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Programmes) != 1 {
		t.Fatalf("%d programs kept, want 1", len(g.Programmes))
	}
	d := g.Programmes[0].Description
	if len(d) > MaxDescription || len(d) < MaxDescription-1 || !strings.HasPrefix(strings.Repeat("ü", MaxDescription), d) {
		t.Errorf("description of %d bytes, cut mid-character or not at all", len(d))
	}
	all, err := Parse(strings.NewReader(b.String()))
	if err != nil || len(all.Programmes) != 3 {
		t.Errorf("Parse kept %d programs, %v", len(all.Programmes), err)
	}

	b.Reset()
	b.WriteString("<tv>")
	for range MaxProgrammes + 5 {
		b.WriteString(programme(now, ""))
	}
	b.WriteString("</tv>")
	g, err = Parse(strings.NewReader(b.String()))
	if err != nil || len(g.Programmes) != MaxProgrammes {
		t.Errorf("kept %d programs, want %d (%v)", len(g.Programmes), MaxProgrammes, err)
	}
}

// Guides as providers write them: bare ampersands, HTML entities and
// single-byte encodings.
func TestParseLenient(t *testing.T) {
	for name, tc := range map[string]struct{ doc, want string }{
		"bare ampersand": {`<tv><channel id="c"><display-name>A&E</display-name></channel></tv>`, "A&E"},
		"html entity":    {`<tv><channel id="c"><display-name>Caf&eacute; &amp; Co</display-name></channel></tv>`, "Café & Co"},
		"latin-1": {"<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?>\n<tv><channel id=\"c\"><display-name>Caf\xe9</display-name></channel></tv>",
			"Café"},
		"windows-1252": {"<?xml version=\"1.0\" encoding=\"windows-1252\"?>\n<tv><channel id=\"c\"><display-name>\x93Caf\xe9\x94 \x80</display-name></channel></tv>",
			"“Café” €"},
	} {
		g, err := Parse(strings.NewReader(tc.doc))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(g.Channels) != 1 || len(g.Channels[0].Names) != 1 || g.Channels[0].Names[0] != tc.want {
			t.Fatalf("%s: %+v", name, g.Channels)
		}
	}
	if _, err := Parse(strings.NewReader("<?xml version=\"1.0\" encoding=\"EBCDIC\"?><tv/>")); err == nil {
		t.Fatal("an unknown encoding parsed")
	}
}

// A program's icon is kept when absolute, resolved against the guide's
// URL when relative (never carrying the URL's credentials), and dropped
// when relative with no URL to resolve it against or not http(s); its
// date gives a year, and an episode number or sub-title marks an episode.
func TestParseIcon(t *testing.T) {
	const doc = `<tv>
<programme start="20261106120000 +0000" stop="20261106130000 +0000" channel="c"><title>Abs</title>
	<icon src=" https://dtil.tmsimg.com/assets/p1.jpg "/><date>2019</date></programme>
<programme start="20261106130000 +0000" stop="20261106140000 +0000" channel="c"><title>Rel</title>
	<icon src="images/p2.png?w=300"/><episode-num system="xmltv_ns">0.1.</episode-num><date>20240415</date></programme>
<programme start="20261106140000 +0000" stop="20261106150000 +0000" channel="c"><title>Root</title>
	<icon src="/art/p3.png"/><sub-title>Pilot</sub-title></programme>
<programme start="20261106150000 +0000" stop="20261106160000 +0000" channel="c"><title>Bad</title>
	<icon src="javascript:alert(1)"/><icon src="https://u:pw@cdn.example/x.png"/><icon src="//cdn.tvpassport.com/p4.jpg"/></programme>
<programme start="20261106160000 +0000" stop="20261106170000 +0000" channel="c"><title>None</title><date>soon</date></programme>
</tv>`
	g, err := ParseWith(strings.NewReader(doc), Options{BaseURL: "http://user:pass@epg.example:8080/teamarr/xmltv.php?username=u&password=p#x"})
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		icon    string
		year    int
		episode bool
	}{
		{"https://dtil.tmsimg.com/assets/p1.jpg", 2019, false},
		{"http://epg.example:8080/teamarr/images/p2.png?w=300", 2024, true},
		{"http://epg.example:8080/art/p3.png", 0, true},
		{"http://cdn.tvpassport.com/p4.jpg", 0, false},
		{"", 0, false},
	}
	if len(g.Programmes) != len(want) {
		t.Fatalf("%d programs", len(g.Programmes))
	}
	for i, w := range want {
		p := g.Programmes[i]
		if p.Icon != w.icon || p.Year != w.year || p.Episode != w.episode {
			t.Errorf("%s: icon %q year %d episode %v, want %+v", p.Title, p.Icon, p.Year, p.Episode, w)
		}
	}

	// Without the guide's URL a relative icon is dropped; absolute ones stay.
	g, err = Parse(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if g.Programmes[0].Icon == "" || g.Programmes[1].Icon != "" || g.Programmes[2].Icon != "" || g.Programmes[3].Icon != "" {
		t.Errorf("icons without a base: %q %q %q %q", g.Programmes[0].Icon, g.Programmes[1].Icon, g.Programmes[2].Icon, g.Programmes[3].Icon)
	}
}

func TestCategoryLimit(t *testing.T) {
	g, err := Parse(strings.NewReader(`<tv><programme start="20251225000000 +0000" stop="20251225010000 +0000">` + strings.Repeat("<category>TV</category>", 129) + "</programme></tv>"))
	if err != nil || len(g.Programmes) != 1 || len(g.Programmes[0].Categories) != 128 {
		t.Fatalf("categories not truncated: %v", err)
	}
}

func TestChannelLimit(t *testing.T) {
	if _, err := parseLimited(strings.NewReader(`<tv><channel id="A"/><channel id="B"/></tv>`), Options{}, 1); err == nil {
		t.Fatal("accepted second channel")
	}
}
