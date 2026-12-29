// Package xmltv parses the XMLTV guide format shared by the live-TV source
// adapters.
//
// A guide is streamed one element at a time, so a 100+ MB feed is never held
// in memory as a document tree. Channel records are kept so an adapter can
// map its own channel numbers and names to XMLTV channel IDs; programs are
// decoded straight into source.Programme values.
package xmltv

import (
	"bufio"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reeltinee/reeltinee/internal/source"
)

// ErrTooLarge is returned by CappedReader when its body exceeds its cap.
var ErrTooLarge = errors.New("body too large")

// Channel is one <channel> element.
type Channel struct {
	ID    string
	Names []string // display-name values
	LCNs  []string // lcn values
	// Icon is the channel's logo (<icon src>), an absolute http(s) URL, or
	// "".
	Icon string
}

// Guide is a parsed XMLTV feed.
type Guide struct {
	Channels   []Channel
	Programmes []source.Programme
}

// Bound repeated values while decoding each element, before appending.
type repeated[T any] []T

func (v *repeated[T]) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	if len(*v) >= 128 {
		return d.Skip()
	}
	var item T
	if err := d.DecodeElement(&item, &start); err != nil {
		return err
	}
	*v = append(*v, item)
	return nil
}

type icon struct {
	Src string `xml:"src,attr"`
}

// xmlChannel is one <channel> element. Names and LCNs are optional and may
// repeat.
type xmlChannel struct {
	ID    string           `xml:"id,attr"`
	Names repeated[string] `xml:"display-name"`
	LCNs  repeated[string] `xml:"lcn"`
	Icons repeated[icon]   `xml:"icon"`
}

// xmlProgramme is one <programme> element.
type xmlProgramme struct {
	Start       string           `xml:"start,attr"`
	Stop        string           `xml:"stop,attr"`
	Channel     string           `xml:"channel,attr"`
	Title       string           `xml:"title"`
	Sub         string           `xml:"sub-title"`
	Desc        string           `xml:"desc"`
	Cats        repeated[string] `xml:"category"`
	Icons       repeated[icon]   `xml:"icon"`
	Date        string           `xml:"date"`
	EpisodeNums repeated[string] `xml:"episode-num"`
}

const (
	// MaxDescription caps a program's description, in bytes.
	MaxDescription = 2 << 10
	// MaxIcon caps a program icon's URL, in bytes; a longer one is
	// dropped.
	MaxIcon = 2 << 10
	// MaxProgrammes caps the programs kept from one guide; the rest are
	// dropped.
	MaxProgrammes = 100_000
	// Horizon is how far either side of now Around keeps programs: the
	// API serves a week back (catch-up) and a week ahead.
	Horizon = 7*24*time.Hour + time.Hour
)

// Options bound what Parse keeps.
type Options struct {
	// From and To keep only programs overlapping [From, To); zero for
	// no bound.
	From, To time.Time
	// BaseURL is the URL the guide was read from: a relative <icon src>
	// (as some guide generators, Teamarr among them, write) is resolved
	// against it. Without it a relative icon is dropped. Its user
	// information, query and fragment are never carried into an icon.
	BaseURL string
}

// Around keeps the programs within Horizon of now.
func Around(now time.Time) Options {
	return Options{From: now.Add(-Horizon), To: now.Add(Horizon)}
}

// Parse streams r with an encoding/xml Decoder, returning its channels and
// every <programme> element. Programs with unparseable or backwards times
// are skipped.
func Parse(r io.Reader) (Guide, error) { return ParseWith(r, Options{}) }

// ParseWith is Parse keeping only the programs o allows, at most
// MaxProgrammes of them, each description cut to MaxDescription bytes, so
// a feed's size doesn't decide how much memory its parse takes.
func ParseWith(r io.Reader, o Options) (Guide, error) {
	return parseLimited(r, o, 200_000)
}
func parseLimited(r io.Reader, o Options, limit int) (Guide, error) {
	dec := newDecoder(r)
	base := iconBase(o.BaseURL)
	var out Guide
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return Guide{}, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "channel":
			if len(out.Channels) >= limit {
				return Guide{}, errors.New("xmltv: too many channels")
			}
			var xc xmlChannel
			if err := dec.DecodeElement(&xc, &se); err != nil {
				return Guide{}, err
			}
			id := strings.TrimSpace(xc.ID)
			if id == "" {
				continue
			}
			ch := Channel{ID: id, Names: trimStrings(xc.Names), LCNs: trimStrings(xc.LCNs)}
			for _, ic := range xc.Icons {
				if ch.Icon = resolveIcon(ic.Src, base); ch.Icon != "" {
					break
				}
			}
			out.Channels = append(out.Channels, ch)
		case "programme":
			var xp xmlProgramme
			if err := dec.DecodeElement(&xp, &se); err != nil {
				return Guide{}, err
			}
			start, err := ParseTime(xp.Start)
			if err != nil {
				continue
			}
			stop, err := ParseTime(xp.Stop)
			if err != nil {
				continue
			}
			if !stop.After(start) || (!o.From.IsZero() && !stop.After(o.From)) ||
				(!o.To.IsZero() && !start.Before(o.To)) || len(out.Programmes) >= MaxProgrammes {
				continue
			}
			out.Programmes = append(out.Programmes, source.Programme{
				EPGID:       strings.TrimSpace(xp.Channel),
				Start:       start,
				Stop:        stop,
				Title:       strings.TrimSpace(xp.Title),
				Subtitle:    strings.TrimSpace(xp.Sub),
				Description: truncate(strings.TrimSpace(xp.Desc), MaxDescription),
				Categories:  trimStrings(xp.Cats),
				Icon:        firstIcon(xp, base),
				Year:        dateYear(xp.Date),
				Episode:     len(xp.EpisodeNums) > 0 || strings.TrimSpace(xp.Sub) != "",
			})
		}
	}
}

// iconBase is raw as a base for relative icons: an absolute http(s) URL
// without user information, query or fragment, or nil.
func iconBase(raw string) *url.URL {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil
	}
	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
	return u
}

// firstIcon is the first of xp's icons that is, or resolves against base
// to, an absolute http(s) URL without user information, at most MaxIcon
// bytes; "" if none is.
func firstIcon(xp xmlProgramme, base *url.URL) string {
	for _, ic := range xp.Icons {
		if s := resolveIcon(ic.Src, base); s != "" {
			return s
		}
	}
	return ""
}

func resolveIcon(src string, base *url.URL) string {
	src = strings.TrimSpace(src)
	if src == "" || len(src) > MaxIcon {
		return ""
	}
	u, err := url.Parse(src)
	if err != nil {
		return ""
	}
	if !u.IsAbs() {
		if base == nil {
			return ""
		}
		u = base.ResolveReference(u)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	if s := u.String(); len(s) <= MaxIcon {
		return s
	}
	return ""
}

// dateYear is the year an XMLTV <date> ("2019", "20190415", ...) starts
// with, or 0.
func dateYear(s string) int {
	s = strings.TrimSpace(s)
	if len(s) < 4 {
		return 0
	}
	y, err := strconv.Atoi(s[:4])
	if err != nil || y < 1870 || y > 2200 {
		return 0
	}
	return y
}

// truncate cuts s to at most n bytes, at a character boundary.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func trimStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ParseTime parses XMLTV times like "20261106120000 +0100",
// "20261106120000+0100", "20261106120000 +01:00" or "20261106120000Z".
// A time with no offset is treated as UTC.
func ParseTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, errors.New("empty XMLTV time")
	}
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, ":", "")
	if strings.HasSuffix(s, "Z") {
		s = s[:len(s)-1] + "+0000"
	}
	if len(s) < 14 {
		return time.Time{}, fmt.Errorf("bad XMLTV time %q", s)
	}
	t, err := time.Parse("20060102150405", s[:14])
	if err != nil {
		return time.Time{}, err
	}
	if len(s) == 14 {
		return t.UTC(), nil
	}
	off := s[14:]
	sign := 1
	switch off[0] {
	case '-':
		sign = -1
		off = off[1:]
	case '+':
		off = off[1:]
	default:
		return t.UTC(), nil
	}
	hh, mm := 0, 0
	if len(off) >= 2 {
		hh, _ = strconv.Atoi(off[:2])
	}
	if len(off) >= 4 {
		mm, _ = strconv.Atoi(off[2:4])
	}
	loc := time.FixedZone("", sign*(hh*3600+mm*60))
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, loc), nil
}

// CappedReader errors with ErrTooLarge once more than Max bytes have been
// read. Exactly Max bytes is allowed and ends with the underlying EOF.
type CappedReader struct {
	R   io.Reader
	N   int64
	Max int64
}

// NewCappedReader returns a reader that allows at most max bytes from r.
func NewCappedReader(r io.Reader, max int64) *CappedReader {
	return &CappedReader{R: r, Max: max}
}

// Read implements io.Reader.
func (c *CappedReader) Read(p []byte) (int, error) {
	if c.N >= c.Max {
		// Probe one byte to distinguish "exactly max, then EOF" from overflow.
		var b [1]byte
		n, err := c.R.Read(b[:])
		if n == 0 {
			return 0, err
		}
		c.N++
		return 0, ErrTooLarge
	}
	if int64(len(p)) > c.Max-c.N {
		p = p[:c.Max-c.N]
	}
	n, err := c.R.Read(p)
	c.N += int64(n)
	return n, err
}

// IsGzip reports whether br starts with the gzip magic bytes.
func IsGzip(br *bufio.Reader) bool {
	b, err := br.Peek(2)
	return err == nil && len(b) == 2 && b[0] == 0x1f && b[1] == 0x8b
}

// newDecoder reads guides as providers write them: a bare "&" (as in
// "A&E") or an HTML entity such as "&eacute;" is text rather than an
// error, and a Latin-1 or Windows-1252 guide is decoded.
func newDecoder(r io.Reader) *xml.Decoder {
	dec := xml.NewDecoder(r)
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	dec.CharsetReader = charsetReader
	return dec
}

func charsetReader(label string, r io.Reader) (io.Reader, error) {
	switch strings.ToLower(label) {
	case "us-ascii", "ascii":
		return r, nil
	case "iso-8859-1", "iso8859-1", "latin1", "latin-1", "l1":
		return &singleByteReader{r: bufio.NewReader(r)}, nil
	case "windows-1252", "cp1252":
		return &singleByteReader{r: bufio.NewReader(r), high: &cp1252}, nil
	}
	return nil, fmt.Errorf("xmltv: unsupported encoding %q", label)
}

// singleByteReader decodes a single-byte encoding to UTF-8: each byte is
// its own code point (Latin-1), except 0x80 to 0x9F when high maps them.
type singleByteReader struct {
	r       *bufio.Reader
	high    *[32]rune
	pending []byte
}

func (s *singleByteReader) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		if len(s.pending) > 0 {
			c := copy(p[n:], s.pending)
			s.pending = s.pending[c:]
			n += c
			continue
		}
		b, err := s.r.ReadByte()
		if err != nil {
			if n > 0 {
				return n, nil
			}
			return 0, err
		}
		if b < utf8.RuneSelf {
			p[n] = b
			n++
			continue
		}
		c := rune(b)
		if s.high != nil && b >= 0x80 && b <= 0x9f {
			c = s.high[b-0x80]
		}
		s.pending = utf8.AppendRune(nil, c)
	}
	return n, nil
}

// cp1252 is Windows-1252's 0x80 to 0x9F; its five unassigned bytes stay
// as the C1 controls Latin-1 gives them.
var cp1252 = [32]rune{
	'\u20ac', 0x81, '\u201a', '\u0192', '\u201e', '\u2026', '\u2020', '\u2021',
	'\u02c6', '\u2030', '\u0160', '\u2039', '\u0152', 0x8d, '\u017d', 0x8f,
	0x90, '\u2018', '\u2019', '\u201c', '\u201d', '\u2022', '\u2013', '\u2014',
	'\u02dc', '\u2122', '\u0161', '\u203a', '\u0153', 0x9d, '\u017e', '\u0178',
}
