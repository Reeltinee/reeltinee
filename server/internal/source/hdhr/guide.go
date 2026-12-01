package hdhr

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/source/xmltv"
)

// Guide returns programs overlapping [from, to). The guide is fetched once
// and its parse cached for guideTTL; queries filter the cached programs.
func (s *Source) Guide(ctx context.Context, _ source.Viewer, from, to time.Time) ([]source.Programme, error) {
	if s.guideURL == "" {
		return nil, errors.New("hdhr: no guide URL configured")
	}
	g, err := s.getGuide(ctx)
	if err != nil {
		return nil, err
	}
	var out []source.Programme
	for _, p := range g.Programmes {
		if p.Stop.After(from) && p.Start.Before(to) {
			out = append(out, p)
		}
	}
	return out, nil
}

// getGuide returns the parsed guide, fetching it on first use or once it is
// older than guideTTL.
func (s *Source) getGuide(ctx context.Context) (xmltv.Guide, error) {
	if g, ok := s.cachedGuide(); ok {
		return g, nil
	}
	s.guideFetch.Lock()
	defer s.guideFetch.Unlock()
	if g, ok := s.cachedGuide(); ok {
		return g, nil
	}
	g, err := s.fetchGuide(ctx)
	if err != nil {
		return xmltv.Guide{}, err
	}
	s.guideMu.Lock()
	s.guide = g
	s.guideAt = s.now()
	s.guideMu.Unlock()
	return g, nil
}

func (s *Source) cachedGuide() (xmltv.Guide, bool) {
	s.guideMu.Lock()
	defer s.guideMu.Unlock()
	if s.fresh(s.guideAt, guideTTL) {
		return s.guide, true
	}
	return xmltv.Guide{}, false
}

// fetchGuide fetches the guide at guideURL, transparently handling gzip by
// magic bytes and capping the uncompressed body at guideMax.
func (s *Source) fetchGuide(ctx context.Context) (xmltv.Guide, error) {
	if err := source.CheckURL(ctx, s.guideURL, s.policy); err != nil {
		// The URL is admin-configured, but it can still carry credentials.
		return xmltv.Guide{}, errors.New("hdhr: the guide URL is not allowed")
	}
	resp, cancel, err := s.do(ctx, "guide", s.guideURL)
	if err != nil {
		return xmltv.Guide{}, err
	}
	defer cancel()
	defer resp.Body.Close()

	br := bufio.NewReader(resp.Body)
	var r io.Reader = br
	if xmltv.IsGzip(br) {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return xmltv.Guide{}, fmt.Errorf("hdhr: guide is gzip but unreadable: %w", source.ErrUnavailable)
		}
		defer gz.Close()
		r = gz
	}
	o := xmltv.Around(s.now())
	o.BaseURL = s.guideURL // relative icons resolve against the guide's URL
	g, err := xmltv.ParseWith(xmltv.NewCappedReader(r, guideMax), o)
	if err != nil {
		if errors.Is(err, xmltv.ErrTooLarge) {
			return xmltv.Guide{}, fmt.Errorf("hdhr: guide exceeds %d bytes uncompressed: %w", guideMax, source.ErrUnavailable)
		}
		return xmltv.Guide{}, fmt.Errorf("hdhr: parsing guide: %v: %w", err, source.ErrUnavailable)
	}
	return g, nil
}

// guideLookup maps channel numbers and normalized names to XMLTV channel IDs.
type guideLookup struct {
	numbers map[string][]string
	names   map[string][]string
}

// mapGuide returns a copy of chs with each channel's EPGID set from the
// guide. Channel numbers are tried first; names only when nameMatch is on.
func mapGuide(chs []channel, g xmltv.Guide, nameMatch bool) []channel {
	lookup := newGuideLookup(g)
	out := make([]channel, len(chs))
	copy(out, chs)
	for i := range out {
		out[i].epgID = lookup.find(out[i].number, out[i].name, nameMatch)
	}
	return out
}

func newGuideLookup(g xmltv.Guide) guideLookup {
	l := guideLookup{
		numbers: make(map[string][]string),
		names:   make(map[string][]string),
	}
	for _, ch := range g.Channels {
		for _, lcn := range ch.LCNs {
			l.addNumber(lcn, ch.ID)
		}
		for _, name := range ch.Names {
			for _, number := range numberInNameRE.FindAllString(name, -1) {
				l.addNumber(number, ch.ID)
			}
			l.addName(name, ch.ID)
		}
	}
	return l
}

func (l guideLookup) find(number, name string, nameMatch bool) string {
	if key, ok := numberKey(number); ok {
		if ids := l.numbers[key]; len(ids) > 0 {
			return ids[0]
		}
	}
	if nameMatch {
		if key := normalizeName(name); key != "" {
			if ids := l.names[key]; len(ids) > 0 {
				return ids[0]
			}
		}
	}
	return ""
}

func (l guideLookup) addNumber(raw, id string) {
	if key, ok := numberKey(raw); ok {
		l.numbers[key] = appendUnique(l.numbers[key], id)
	}
}

func (l guideLookup) addName(raw, id string) {
	if key := normalizeName(raw); key != "" {
		l.names[key] = appendUnique(l.names[key], id)
	}
}

// numberKey accepts a plain decimal channel number. Numbers compare exactly
// as written, so 4.1 and 4.10 are different channels.
func numberKey(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if !guideNumberRE.MatchString(raw) {
		return "", false
	}
	return raw, true
}

var (
	numberInNameRE = regexp.MustCompile(`[0-9]+(?:\.[0-9]+)?`)
	nameNoiseRE    = regexp.MustCompile(`[^a-z0-9]+`)
)

// normalizeName compares channel names ignoring case, spacing and
// punctuation, and a trailing HD/SD marker. Splitting first keeps a callsign
// such as "KSD" intact.
func normalizeName(raw string) string {
	parts := nameNoiseRE.Split(strings.ToLower(strings.TrimSpace(raw)), -1)
	for len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	for len(parts) > 0 {
		switch parts[len(parts)-1] {
		case "hd", "sd":
			parts = parts[:len(parts)-1]
		default:
			return strings.Join(parts, "")
		}
	}
	return strings.Join(parts, "")
}

func appendUnique(ids []string, id string) []string {
	if id == "" || slices.Contains(ids, id) {
		return ids
	}
	return append(ids, id)
}
