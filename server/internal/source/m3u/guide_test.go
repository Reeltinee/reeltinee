package m3u

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source/xmltv"
)

func TestParseXMLTVTime(t *testing.T) {
	cases := []struct {
		in   string
		want time.Time
	}{
		{"20261106120000 +0100", time.Date(2026, 11, 6, 11, 0, 0, 0, time.UTC)},
		{"20261106120000+0100", time.Date(2026, 11, 6, 11, 0, 0, 0, time.UTC)},
		{"20261106120000 +0530", time.Date(2026, 11, 6, 6, 30, 0, 0, time.UTC)},
		{"20261106120000 -0200", time.Date(2026, 11, 6, 14, 0, 0, 0, time.UTC)},
		{"20261106120000 +01:00", time.Date(2026, 11, 6, 11, 0, 0, 0, time.UTC)},
		{"20261106120000 +01", time.Date(2026, 11, 6, 11, 0, 0, 0, time.UTC)},
		{"20261106120000Z", time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)},
		{"20261106120000", time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)},
	}
	for _, c := range cases {
		got, err := parseXMLTVTime(c.in)
		if err != nil {
			t.Errorf("parseXMLTVTime(%q): %v", c.in, err)
			continue
		}
		if !got.Equal(c.want) {
			t.Errorf("parseXMLTVTime(%q) = %v, want %v", c.in, got, c.want)
		}
	}
	for _, bad := range []string{"", "not a time", "2026110612000"} {
		if _, err := parseXMLTVTime(bad); err == nil {
			t.Errorf("parseXMLTVTime(%q) succeeded, want error", bad)
		}
	}
}

func TestParseGuide(t *testing.T) {
	xml := `<?xml version="1.0" encoding="UTF-8"?>
<tv>
  <channel id="ch1"><display-name>One</display-name></channel>
  <programme start="20261106120000 +0000" stop="20261106130000 +0000" channel="ch1">
    <title lang="en">Show</title>
    <sub-title>Ep 1</sub-title>
    <desc>About it</desc>
    <category>News</category>
    <category>Politics</category>
  </programme>
</tv>`
	progs, err := parseGuide(strings.NewReader(xml), xmltv.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(progs) != 1 {
		t.Fatalf("got %d programmes", len(progs))
	}
	p := progs[0]
	if p.EPGID != "ch1" || p.Title != "Show" || p.Subtitle != "Ep 1" || p.Description != "About it" {
		t.Errorf("programme = %+v", p)
	}
	if len(p.Categories) != 2 || p.Categories[0] != "News" || p.Categories[1] != "Politics" {
		t.Errorf("categories = %v", p.Categories)
	}
	if !p.Start.Equal(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("start = %v", p.Start)
	}
}

func TestParseGuideSkipsBadTimes(t *testing.T) {
	xml := `<tv>
  <programme start="nope" stop="20261106130000 +0000" channel="ch1"><title>Bad</title></programme>
  <programme start="20261106120000 +0000" stop="20261106110000 +0000" channel="ch1"><title>Backwards</title></programme>
  <programme start="20261106120000 +0000" stop="20261106130000 +0000" channel="ch1"><title>Good</title></programme>
</tv>`
	progs, err := parseGuide(strings.NewReader(xml), xmltv.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(progs) != 1 || progs[0].Title != "Good" {
		t.Fatalf("progs = %+v", progs)
	}
}

func TestCappedReader(t *testing.T) {
	// Over the cap errors.
	r := &cappedReader{r: strings.NewReader("hello"), max: 3}
	buf := make([]byte, 10)
	if _, err := r.Read(buf); err != nil {
		t.Fatalf("first read: %v", err)
	}
	if _, err := r.Read(buf); err != errTooLarge {
		t.Fatalf("second read err = %v, want errTooLarge", err)
	}

	// Exactly the cap reads cleanly to EOF (not errTooLarge).
	r = &cappedReader{r: strings.NewReader("abc"), max: 3}
	buf = make([]byte, 10)
	n, err := r.Read(buf)
	if err != nil || n != 3 {
		t.Fatalf("read = %d, %v; want 3, nil", n, err)
	}
	if n, err := r.Read(buf); err != io.EOF || n != 0 {
		t.Fatalf("EOF read = %d, %v; want 0, io.EOF", n, err)
	}
}
