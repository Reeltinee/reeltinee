package aiostreams

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// manifestDTO is an addon's manifest.json, the part Reeltinee reads.
type manifestDTO struct {
	Catalogs []catalogDTO `json:"catalogs"`
}

// empty reports a manifest with no catalogs, which isn't cached.
func (m *manifestDTO) empty() bool { return len(m.Catalogs) == 0 }

// catalogDTO is one of a manifest's catalogs.
type catalogDTO struct {
	Type  string     `json:"type"`
	ID    string     `json:"id"`
	Name  string     `json:"name"`
	Extra []extraDTO `json:"extra"`
	// ExtraSupported and ExtraRequired are the older form of Extra.
	ExtraSupported []string `json:"extraSupported"`
	ExtraRequired  []string `json:"extraRequired"`
}

type extraDTO struct {
	Name       string   `json:"name"`
	IsRequired bool     `json:"isRequired"`
	Options    []string `json:"options"`
}

// kind is the catalog's kind, or "" for a type Reeltinee doesn't read.
func (c catalogDTO) kind() source.ItemKind { return kindOf(c.Type) }

func kindOf(typ string) source.ItemKind {
	switch typ {
	case typeMovie:
		return source.KindMovie
	case typeSeries:
		return source.KindSeries
	}
	return ""
}

// searchable reports whether the catalog takes a search extra.
func (c catalogDTO) searchable() bool {
	return slices.ContainsFunc(c.Extra, func(e extraDTO) bool { return e.Name == "search" }) ||
		slices.Contains(c.ExtraSupported, "search")
}

// needsExtra reports whether the catalog can't be read without an extra
// (a search-only catalog).
func (c catalogDTO) needsExtra() bool {
	return slices.ContainsFunc(c.Extra, func(e extraDTO) bool { return e.IsRequired }) || len(c.ExtraRequired) > 0
}

// extra is the catalog's extra of that name, and whether it takes one
// (in either form; the older form lists no options).
func (c catalogDTO) extra(name string) (extraDTO, bool) {
	if i := slices.IndexFunc(c.Extra, func(e extraDTO) bool { return e.Name == name }); i >= 0 {
		return c.Extra[i], true
	}
	if slices.Contains(c.ExtraSupported, name) || slices.Contains(c.ExtraRequired, name) {
		return extraDTO{Name: name, IsRequired: slices.Contains(c.ExtraRequired, name)}, true
	}
	return extraDTO{}, false
}

// needsOnly reports whether name is the only extra the catalog can't be
// read without, if it needs any.
func (c catalogDTO) needsOnly(name string) bool {
	for _, e := range c.Extra {
		if e.IsRequired && e.Name != name {
			return false
		}
	}
	return !slices.ContainsFunc(c.ExtraRequired, func(n string) bool { return n != name })
}

func (c catalogDTO) title() string { return firstNonEmpty(strings.TrimSpace(c.Name), c.ID) }

// catalogResponse is a catalog's answer.
type catalogResponse struct {
	Metas []metaDTO `json:"metas"`
}

// empty reports a catalog answer with no metas, which isn't cached.
func (r *catalogResponse) empty() bool { return len(r.Metas) == 0 }

// metaResponse is a meta's answer.
type metaResponse struct {
	Meta *metaDTO `json:"meta"`
}

// metaDTO is a film or series: a catalog's preview of one, or the full
// meta.
type metaDTO struct {
	ID          string     `json:"id"`
	Type        string     `json:"type"`
	Name        string     `json:"name"`
	Poster      string     `json:"poster"`
	Background  string     `json:"background"`
	Logo        string     `json:"logo"`
	ReleaseInfo flexString `json:"releaseInfo"`
	Year        flexString `json:"year"`
	// Released is when the film or series came out, an ISO timestamp
	// ("2026-12-12T00:00:00.000Z").
	Released    string     `json:"released"`
	IMDbRating  flexString `json:"imdbRating"`
	Genres      []string   `json:"genres"`
	Genre       []string   `json:"genre"`
	Description string     `json:"description"`
	Runtime     flexString `json:"runtime"`
	Cast        []string   `json:"cast"`
	Director    []string   `json:"director"`
	Trailers    []struct {
		Source string `json:"source"`
		Type   string `json:"type"`
	} `json:"trailers"`
	IMDbID string     `json:"imdb_id"`
	TMDbID flexString `json:"moviedb_id"`
	Videos []videoDTO `json:"videos"`
}

// videoDTO is one of a series' episodes.
type videoDTO struct {
	ID          string     `json:"id"`
	Season      flexInt    `json:"season"`
	Episode     flexInt    `json:"episode"`
	Number      flexInt    `json:"number"`
	Title       string     `json:"title"`
	Name        string     `json:"name"`
	Released    string     `json:"released"`
	Thumbnail   string     `json:"thumbnail"`
	Overview    string     `json:"overview"`
	Description string     `json:"description"`
	Rating      flexString `json:"rating"`
}

var yearIn = regexp.MustCompile(`\b(1[89][0-9]{2}|2[0-9]{3})\b`)

// item is the film or series m previews, as kind (the catalog's, when m
// names no type Reeltinee reads); ok is false when it is neither.
func (m metaDTO) item(kind source.ItemKind) (source.Item, bool) {
	if k := kindOf(m.Type); k != "" {
		kind = k
	}
	if kind == "" || !validStremio(m.ID) {
		return source.Item{}, false
	}
	it := source.Item{
		Kind:        kind,
		Title:       firstNonEmpty(strings.TrimSpace(m.Name), m.ID),
		Image:       m.Poster,
		Genres:      uniqueGenres(m.Genres, m.Genre),
		ProviderIDs: providerIDs(m.ID, m.IMDbID, string(m.TMDbID)),
	}
	if kind == source.KindMovie {
		it.ID, it.Remote = movieItemID(m.ID), true
	} else {
		it.ID = seriesItemID(m.ID)
	}
	if y := yearIn.FindString(firstNonEmpty(string(m.Year), string(m.ReleaseInfo))); y != "" {
		it.Year, _ = strconv.Atoi(y)
	}
	if t, ok := released(m.Released); ok {
		it.Released = t
		if it.Year == 0 {
			it.Year = t.Year()
		}
	}
	if r, err := strconv.ParseFloat(strings.TrimSpace(string(m.IMDbRating)), 64); err == nil && r > 0 && r <= 10 {
		it.Rating, it.Ratings.IMDb = r, r
	}
	return it, true
}

// released reads a meta's release date: an ISO timestamp, or a bare
// date; ok is false for anything else (or nothing).
func released(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", time.DateOnly} {
		if t, err := time.Parse(layout, s); err == nil && t.Year() > 1800 {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

var minutes = regexp.MustCompile(`^\s*([0-9]+)\s*(m|min|mins|minutes)?\s*$`)

// detail is the full description of the film or series m is.
func (m metaDTO) detail(kind source.ItemKind) source.Detail {
	it, _ := m.item(kind)
	d := source.Detail{Item: it, Overview: m.Description, Cast: m.Cast, Directors: m.Director, Backdrop: m.Background, Logo: m.Logo}
	if sm := minutes.FindStringSubmatch(string(m.Runtime)); sm != nil {
		n, _ := strconv.Atoi(sm[1])
		d.Runtime = time.Duration(n) * time.Minute
	}
	for _, t := range m.Trailers {
		if t.Source != "" && (t.Type == "" || strings.EqualFold(t.Type, "Trailer")) {
			d.Trailer = "https://www.youtube.com/watch?v=" + url.QueryEscape(t.Source)
			break
		}
	}
	if kind == source.KindSeries {
		d.SeasonCount = source.NumberedSeasons(m.seasons())
		d.EndYear = endYear(string(m.ReleaseInfo), it.Year)
	}
	return d
}

// yearSpan is a series' releaseInfo once it has ended: "2008–2013", with an
// en dash (Cinemeta) or a hyphen (the TMDB addon), or any other dash. A running series is
// "2018–" or a bare year, and has no end year.
var yearSpan = regexp.MustCompile(`^[\s\x{a0}]*((?:19|20)[0-9]{2})[\s\x{a0}]*[-\x{2010}-\x{2015}\x{2212}][\s\x{a0}]*((?:19|20)[0-9]{2})[\s\x{a0}]*$`)

// endYear is the year a series ended, from its releaseInfo, or 0. An end
// before the start (start is the item's year, if known) is no end year.
func endYear(releaseInfo string, start int) int {
	sm := yearSpan.FindStringSubmatch(releaseInfo)
	if sm == nil {
		return 0
	}
	from, _ := strconv.Atoi(sm[1])
	to, _ := strconv.Atoi(sm[2])
	if to < from || (start > 0 && to < start) {
		return 0
	}
	return to
}

// uniqueGenres joins a meta's genres and genre lists (addons send either,
// AIOStreams often both, with the same names), keeping the first of each
// name (source.SameGenre: case and "Sci-Fi" spellings aside).
func uniqueGenres(lists ...[]string) []string {
	var out []string
	for _, l := range lists {
		for _, g := range l {
			g = strings.TrimSpace(g)
			if g != "" && !slices.ContainsFunc(out, func(o string) bool { return source.SameGenre(o, g) }) {
				out = append(out, g)
			}
		}
	}
	return out
}

// seasons are the seasons m's videos fall in, in order, the specials
// (season 0) last.
func (m metaDTO) seasons() []source.Item {
	var nums []int
	for _, v := range m.Videos {
		if n := int(v.Season); n >= 0 && !slices.Contains(nums, n) {
			nums = append(nums, n)
		}
	}
	slices.SortFunc(nums, func(a, b int) int {
		if (a == 0) != (b == 0) {
			if a == 0 {
				return 1
			}
			return -1
		}
		return a - b
	})
	out := make([]source.Item, 0, len(nums))
	for _, n := range nums {
		title := "Season " + strconv.Itoa(n)
		if n == 0 {
			title = "Specials"
		}
		out = append(out, source.Item{ID: seasonItemID(m.ID, n), Kind: source.KindSeason, Title: title,
			Number: float64(n), Image: m.Poster, ParentID: seriesItemID(m.ID)})
	}
	return out
}

// episodes are season's episodes of series m, in order.
func (m metaDTO) episodes(series string, season int) []source.Item {
	var vs []videoDTO
	for _, v := range m.Videos {
		if int(v.Season) == season && validStremio(v.ID) {
			vs = append(vs, v)
		}
	}
	slices.SortStableFunc(vs, func(a, b videoDTO) int { return a.number() - b.number() })
	out := make([]source.Item, 0, len(vs))
	for _, v := range vs {
		out = append(out, v.item(series, m.Name))
	}
	return out
}

func (v videoDTO) number() int {
	if v.Episode > 0 {
		return int(v.Episode)
	}
	return int(v.Number)
}

// item is the episode v of series.
// item is the episode, naming its series (seriesTitle, the series meta's
// name) and season, so Continue Watching can say which show it is from.
func (v videoDTO) item(series, seriesTitle string) source.Item {
	it := source.Item{
		ID:       episodeItemID(series, v.ID),
		Kind:     source.KindEpisode,
		Title:    firstNonEmpty(strings.TrimSpace(v.Title), strings.TrimSpace(v.Name), "Episode "+strconv.Itoa(v.number())),
		Number:   float64(v.number()),
		Image:    v.Thumbnail,
		ParentID: seasonItemID(series, int(v.Season)),
		Remote:   true,

		SeriesID:    seriesItemID(series),
		SeriesTitle: strings.TrimSpace(seriesTitle),
		Season:      float64(v.Season),
	}
	if t, err := time.Parse(time.RFC3339, v.Released); err == nil {
		it.Year = t.Year()
	}
	return it
}

// streamResponse is a stream request's answer.
type streamResponse struct {
	Streams []streamDTO `json:"streams"`
}

// streamDTO is one of an item's streams.
type streamDTO struct {
	URL         string `json:"url"`
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	InfoHash    string `json:"infoHash"`
	// FileIdx is the file's place in the torrent InfoHash names, which
	// addons send as a number (sometimes as a string, or null): kept as
	// sent, it only goes into the stream's key (found.go).
	FileIdx       json.RawMessage `json:"fileIdx"`
	BehaviorHints struct {
		// Filename is the file's name, which AIOStreams sets for most
		// debrid and usenet streams.
		Filename     string `json:"filename"`
		ProxyHeaders struct {
			Request map[string]string `json:"request"`
		} `json:"proxyHeaders"`
		// VideoSize is the file's size in bytes, which AIOStreams sets
		// for most debrid and usenet streams (Stremio's behaviorHints).
		VideoSize flexSize `json:"videoSize"`
	} `json:"behaviorHints"`
}

// flexSize is a size in bytes that addons send as a number or a string;
// 0 when it is neither, or negative.
type flexSize int64

func (f *flexSize) UnmarshalJSON(b []byte) error {
	b = bytes.Trim(bytes.TrimSpace(b), `"`)
	n, err := strconv.ParseFloat(string(b), 64)
	if err != nil || n < 0 || n > 1<<50 {
		*f = 0
		return nil
	}
	*f = flexSize(n)
	return nil
}

// sizeText finds a size such as "💾 14.2 GB" or "4.37 GiB" in what an
// addon says of a stream.
var sizeText = regexp.MustCompile(`(?i)(\d+(?:[.,]\d+)?)\s*(TB|TiB|GB|GiB|MB|MiB)\b`)

// size is the stream's file size in bytes: behaviorHints.videoSize, or
// else the first size its title or description gives; 0 if neither says.
func (s streamDTO) size() int64 {
	if s.BehaviorHints.VideoSize > 0 {
		return int64(s.BehaviorHints.VideoSize)
	}
	for _, text := range []string{s.Description, s.Title, s.Name} {
		m := sizeText.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		n, err := strconv.ParseFloat(strings.Replace(m[1], ",", ".", 1), 64)
		if err != nil || n <= 0 {
			continue
		}
		mult := map[string]float64{"tb": 1e12, "tib": 1 << 40, "gb": 1e9, "gib": 1 << 30, "mb": 1e6, "mib": 1 << 20}[strings.ToLower(m[2])]
		return int64(n * mult)
	}
	return 0
}

// playable reports whether Reeltinee can read the stream: an http(s) URL.
// A torrent (infoHash only), a YouTube ID or an external link is not.
func (s streamDTO) playable() bool {
	u, err := url.Parse(s.URL)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// header is the request headers the addon asks for the stream.
func (s streamDTO) header() http.Header {
	var h http.Header
	for k, v := range s.BehaviorHints.ProxyHeaders.Request {
		if headerOK(k, v) {
			if h == nil {
				h = http.Header{}
			}
			h.Set(k, v)
		}
	}
	return h
}

// flexString is a JSON string that addons sometimes send as a number.
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch {
	case len(b) > 0 && b[0] == '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexString(s)
	case len(b) > 0 && (b[0] == '-' || (b[0] >= '0' && b[0] <= '9')):
		*f = flexString(b)
	default:
		*f = ""
	}
	return nil
}

// flexInt is a JSON number that addons sometimes send as a string.
type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	var s flexString
	if err := s.UnmarshalJSON(b); err != nil {
		return err
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(string(s)), 64)
	if err != nil {
		*f = 0
		return nil
	}
	*f = flexInt(n)
	return nil
}
