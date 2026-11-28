package m3u

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// channel is one entry parsed from an M3U playlist.
type channel struct {
	id      string  // stable item ID (unique tvg-id, else a hash of the URL)
	epgID   string  // tvg-id, falling back to tvg-name
	tvgID   string  // raw tvg-id
	tvgName string  // raw tvg-name
	name    string  // display name after the comma in #EXTINF
	logo    string  // tvg-logo
	chno    float64 // tvg-chno
	group   string  // group-title

	url       string // stream URL
	userAgent string
	referer   string

	catchupType   string  // catchup: default, append, shift or flussonic
	catchupSource string  // catchup-source
	catchupDays   int     // catchup-days
	catchupShift  float64 // catchup-shift, in hours

	kodi map[string]string // #KODIPROP key/value pairs (parsed, unused)
}

var nonAlnumRE = regexp.MustCompile(`[^a-z0-9]+`)

// shortHash is a stable short hash used for IDs when the playlist has no
// suitable tvg-id.
func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:12]
}

// categoryID turns a group-title into a stable category ID: a slug of the
// name, or a hash when the slug would be empty (e.g. non-ASCII names).
func categoryID(name string) string {
	slug := strings.Trim(nonAlnumRE.ReplaceAllString(strings.ToLower(name), "_"), "_")
	if slug == "" {
		return shortHash(name)
	}
	return slug
}

// parseM3U parses M3U playlist content, returning the channels (in playlist
// order) and any url-tvg/x-tvg-url guide URL from the #EXTM3U line.
func parseM3U(body []byte) ([]channel, string) {
	text := strings.TrimPrefix(string(body), "\ufeff")
	var (
		chs     []channel
		epgURL  string
		pending *channel
		kodi    map[string]string
	)
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "#EXTM3U"):
			a := parseAttrs(strings.TrimPrefix(line, "#EXTM3U"))
			if u := a["url-tvg"]; u != "" {
				epgURL = u
			} else if u := a["x-tvg-url"]; u != "" {
				epgURL = u
			}
		case strings.HasPrefix(line, "#EXTINF:"):
			ch := parseExtinf(line)
			pending = &ch
			kodi = make(map[string]string)
		case strings.HasPrefix(line, "#EXTVLCOPT:"):
			if pending != nil {
				parseExtvlcopt(line, pending)
			}
		case strings.HasPrefix(line, "#KODIPROP:"):
			if pending != nil {
				parseKodiprop(line, kodi)
			}
		case strings.HasPrefix(line, "#"):
			// Other directives and comments.
		default:
			if pending != nil {
				pending.url = line
				pending.kodi = kodi
				chs = append(chs, *pending)
				pending = nil
				kodi = nil
			}
		}
	}
	assignIDs(chs)
	return chs, epgURL
}

// parseExtinf parses one #EXTINF line.
func parseExtinf(line string) channel {
	var ch channel
	rest := strings.TrimPrefix(line, "#EXTINF:")
	attrsPart, name := splitExtinf(rest)
	ch.name = strings.TrimSpace(name)
	if ch.name == "" {
		ch.name = "Unknown"
	}
	a := parseAttrs(attrsPart)
	ch.tvgID = a["tvg-id"]
	ch.tvgName = a["tvg-name"]
	ch.logo = a["tvg-logo"]
	ch.chno, _ = strconv.ParseFloat(a["tvg-chno"], 64)
	ch.group = a["group-title"]
	if ch.group == "" {
		ch.group = "Uncategorized"
	}
	ch.catchupType = strings.ToLower(strings.TrimSpace(a["catchup"]))
	ch.catchupSource = a["catchup-source"]
	ch.catchupDays, _ = strconv.Atoi(a["catchup-days"])
	if ch.catchupDays < 0 {
		ch.catchupDays = 0
	}
	ch.catchupShift, _ = strconv.ParseFloat(a["catchup-shift"], 64)
	ch.epgID = ch.tvgID
	if ch.epgID == "" {
		ch.epgID = ch.tvgName
	}
	return ch
}

// splitExtinf splits an #EXTINF value at the first comma that is not inside a
// quoted attribute value, so titles (and quoted attribute values) may contain
// commas.
func splitExtinf(rest string) (attrs, name string) {
	inQuote := false
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '"':
			inQuote = !inQuote
		case ',':
			if !inQuote {
				return rest[:i], rest[i+1:]
			}
		}
	}
	return rest, ""
}

// parseAttrs parses space-separated key="value" (or key=value) attributes.
func parseAttrs(s string) map[string]string {
	out := make(map[string]string)
	for i := 0; i < len(s); {
		for i < len(s) && !attrNameByte(s[i]) {
			i++
		}
		start := i
		for i < len(s) && attrNameByte(s[i]) {
			i++
		}
		if start == i {
			break
		}
		name := s[start:i]
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) || s[i] != '=' {
			continue
		}
		i++
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i < len(s) && s[i] == '"' {
			i++
			vs := i
			for i < len(s) && s[i] != '"' {
				i++
			}
			out[name] = s[vs:i]
			if i < len(s) {
				i++
			}
		} else {
			vs := i
			for i < len(s) && s[i] != ' ' && s[i] != '\t' {
				i++
			}
			out[name] = s[vs:i]
		}
	}
	return out
}

func attrNameByte(b byte) bool {
	return b == '-' ||
		(b >= '0' && b <= '9') ||
		(b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z')
}

func parseExtvlcopt(line string, ch *channel) {
	rest := strings.TrimPrefix(line, "#EXTVLCOPT:")
	key, val, ok := strings.Cut(rest, "=")
	if !ok {
		return
	}
	val = strings.Trim(strings.TrimSpace(val), `"`)
	switch strings.TrimSpace(key) {
	case "http-user-agent":
		ch.userAgent = val
	case "http-referrer":
		ch.referer = val
	}
}

func parseKodiprop(line string, kodi map[string]string) {
	rest := strings.TrimPrefix(line, "#KODIPROP:")
	key, val, ok := strings.Cut(rest, "=")
	if !ok {
		return
	}
	kodi[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(val), `"`)
}

// assignIDs gives each channel a stable ID: its tvg-id when the ID is present
// and unique in the playlist, otherwise a short hash of the stream URL.
func assignIDs(chs []channel) {
	counts := make(map[string]int, len(chs))
	for _, c := range chs {
		if c.tvgID != "" {
			counts[c.tvgID]++
		}
	}
	for i := range chs {
		c := &chs[i]
		if c.tvgID != "" && counts[c.tvgID] == 1 {
			c.id = c.tvgID
		} else {
			c.id = shortHash(c.url)
		}
	}
}

// replayable reports whether the channel's archive can serve a program
// starting at start. A channel with no catchup is never replayable; with
// catchup-days set, start must fall within that many days back from now.
func (ch channel) replayable(start, now time.Time) bool {
	if ch.catchupType == "" {
		return false
	}
	if ch.catchupDays > 0 {
		window := now.Add(-time.Duration(ch.catchupDays) * 24 * time.Hour)
		if start.Before(window) || !start.Before(now) {
			return false
		}
	}
	return true
}

// unstatedCatchupDays is how far back Reeltinee offers the archive of a channel
// that declares catchup without catchup-days: a day, which every archive
// that exists at all keeps.
const unstatedCatchupDays = 1

// archiveDays is how many days back the channel's archive is offered: 0
// for a channel with no catchup, or none Reeltinee can build a URL for.
func (ch channel) archiveDays() int {
	if _, ok := catchupURL(ch, time.Unix(0, 0), time.Unix(1, 0)); !ok {
		return 0
	}
	if ch.catchupDays > 0 {
		return ch.catchupDays
	}
	return unstatedCatchupDays
}

// catchupURL builds the archive URL for a program spanning [start, stop).
//
// The base is catchup-source, or the live URL when absent. If the base
// contains {utc}/{lutc}/{start}/{end}/{from}/{to} placeholders they are
// substituted. Otherwise the parameters are appended per the catchup type:
//
//	default:   ?utc=<start>&lutc=<stop>
//	append:    &utc=<start>&lutc=<stop>
//	shift:     ?utc=<start>&lutc=<stop>, both shifted by catchup-shift hours
//	flussonic: ?from=<start>&to=<stop>
//
// Times are Unix seconds, UTC.
func catchupURL(ch channel, start, stop time.Time) (string, bool) {
	if ch.catchupType == "" {
		return "", false
	}
	base := ch.catchupSource
	if base == "" {
		base = ch.url
	}
	if base == "" {
		return "", false
	}
	su, eu := start.Unix(), stop.Unix()
	if strings.Contains(base, "{") {
		return strings.NewReplacer(
			"{utc}", strconv.FormatInt(su, 10),
			"{lutc}", strconv.FormatInt(eu, 10),
			"{start}", strconv.FormatInt(su, 10),
			"{end}", strconv.FormatInt(eu, 10),
			"{from}", strconv.FormatInt(su, 10),
			"{to}", strconv.FormatInt(eu, 10),
		).Replace(base), true
	}
	s, e := strconv.FormatInt(su, 10), strconv.FormatInt(eu, 10)
	switch ch.catchupType {
	case "flussonic":
		return base + "?from=" + s + "&to=" + e, true
	case "append":
		return base + "&utc=" + s + "&lutc=" + e, true
	case "shift":
		shift := int64(ch.catchupShift * 3600)
		return base + "?utc=" + strconv.FormatInt(su+shift, 10) + "&lutc=" + strconv.FormatInt(eu+shift, 10), true
	default: // "default"
		return base + "?utc=" + s + "&lutc=" + e, true
	}
}
