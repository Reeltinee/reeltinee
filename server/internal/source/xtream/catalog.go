package xtream

import (
	"strconv"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// defaultExt is used when a provider omits container_extension, matching the
// old Python client's fallback.
const defaultExt = "mkv"

// category is one entry from get_*_categories.
type category struct {
	CategoryID   jsonString `json:"category_id"`
	CategoryName string     `json:"category_name"`
}

// liveStream is one row from get_live_streams.
type liveStream struct {
	Num               jsonNumber `json:"num"`
	Name              string     `json:"name"`
	StreamID          jsonString `json:"stream_id"`
	StreamIcon        string     `json:"stream_icon"`
	EPGChannelID      jsonString `json:"epg_channel_id"`
	Added             jsonNumber `json:"added"`
	CategoryID        jsonString `json:"category_id"`
	Rating            jsonNumber `json:"rating"`
	Genre             string     `json:"genre"`
	Year              jsonNumber `json:"year"`
	TMDB              jsonString `json:"tmdb"`
	TMDBID            jsonString `json:"tmdb_id"`
	TvArchive         jsonNumber `json:"tv_archive"`
	TvArchiveDuration jsonNumber `json:"tv_archive_duration"`
}

func (s liveStream) item() (source.Item, bool) {
	id := s.StreamID.String()
	if !digits(id) {
		return source.Item{}, false
	}
	return source.Item{
		ID:          "live:" + id,
		Kind:        source.KindChannel,
		Title:       strings.TrimSpace(s.Name),
		Year:        yearOf(s.Name, s.Year),
		Category:    s.CategoryID.String(),
		Number:      s.Num.Float(),
		Image:       s.StreamIcon,
		Rating:      s.Rating.Float(),
		Added:       unixTime(s.Added),
		EPGID:       s.EPGChannelID.String(),
		ProviderIDs: tmdbIDs(s.TMDB, s.TMDBID),
		Genres:      splitGenres(s.Genre),
		CatchupDays: archiveDays(s.TvArchive, s.TvArchiveDuration),
	}, true
}

// vodStream is one row from get_vod_streams.
type vodStream struct {
	Num                jsonNumber `json:"num"`
	Name               string     `json:"name"`
	StreamID           jsonString `json:"stream_id"`
	StreamIcon         string     `json:"stream_icon"`
	Cover              string     `json:"cover"`
	Added              jsonNumber `json:"added"`
	CategoryID         jsonString `json:"category_id"`
	Rating             jsonNumber `json:"rating"`
	Genre              string     `json:"genre"`
	Year               jsonNumber `json:"year"`
	TMDB               jsonString `json:"tmdb"`
	TMDBID             jsonString `json:"tmdb_id"`
	ContainerExtension string     `json:"container_extension"`
}

func (s vodStream) item() (source.Item, bool) {
	id := s.StreamID.String()
	if !digits(id) {
		return source.Item{}, false
	}
	return source.Item{
		ID:          "movie:" + id + "." + extOf(s.ContainerExtension),
		Kind:        source.KindMovie,
		Title:       strings.TrimSpace(s.Name),
		Year:        yearOf(s.Name, s.Year),
		Category:    s.CategoryID.String(),
		Number:      s.Num.Float(),
		Image:       firstNonEmpty(s.StreamIcon, s.Cover),
		Rating:      s.Rating.Float(),
		Added:       unixTime(s.Added),
		ProviderIDs: tmdbIDs(s.TMDB, s.TMDBID),
		Genres:      splitGenres(s.Genre),
	}, true
}

// seriesEntry is one row from get_series.
type seriesEntry struct {
	Num          jsonNumber `json:"num"`
	Name         string     `json:"name"`
	SeriesID     jsonString `json:"series_id"`
	Cover        string     `json:"cover"`
	StreamIcon   string     `json:"stream_icon"`
	Added        jsonNumber `json:"added"`
	LastModified jsonNumber `json:"last_modified"`
	CategoryID   jsonString `json:"category_id"`
	Rating       jsonNumber `json:"rating"`
	Genre        string     `json:"genre"`
	Year         jsonNumber `json:"year"`
	ReleaseDate  string     `json:"releaseDate"`
	TMDB         jsonString `json:"tmdb"`
	TMDBID       jsonString `json:"tmdb_id"`
}

func (s seriesEntry) item() (source.Item, bool) {
	id := s.SeriesID.String()
	if !digits(id) {
		return source.Item{}, false
	}
	added := s.Added
	if added <= 0 {
		added = s.LastModified
	}
	return source.Item{
		ID:          "series:" + id,
		Kind:        source.KindSeries,
		Title:       strings.TrimSpace(s.Name),
		Year:        seriesYear(s.Name, s.Year, s.ReleaseDate),
		Category:    s.CategoryID.String(),
		Number:      s.Num.Float(),
		Image:       firstNonEmpty(s.Cover, s.StreamIcon),
		Rating:      s.Rating.Float(),
		Added:       unixTime(added),
		ProviderIDs: tmdbIDs(s.TMDB, s.TMDBID),
		Genres:      splitGenres(s.Genre),
	}, true
}

// yearOf returns the year from the "year" field, or a trailing "(YYYY)" in
// the name when the field is absent.
func yearOf(name string, y jsonNumber) int {
	if n := y.Int(); n > 0 {
		return n
	}
	return trailingYear(name)
}

// seriesYear also falls back to the first four digits of releaseDate.
func seriesYear(name string, y jsonNumber, releaseDate string) int {
	if n := yearOf(name, y); n > 0 {
		return n
	}
	return yearFromDate(releaseDate)
}

// trailingYear parses a trailing "(YYYY)" from a title.
func trailingYear(name string) int {
	name = strings.TrimSpace(name)
	if len(name) < 6 || name[len(name)-1] != ')' {
		return 0
	}
	open := len(name) - 6 // index of '(' in a trailing "(YYYY)"
	if open < 0 || name[open] != '(' {
		return 0
	}
	y, err := strconv.Atoi(name[open+1 : len(name)-1])
	if err != nil {
		return 0
	}
	return y
}

// yearFromDate parses the leading "YYYY" of a date string.
func yearFromDate(s string) int {
	s = strings.TrimSpace(s)
	if len(s) < 4 {
		return 0
	}
	y, err := strconv.Atoi(s[:4])
	if err != nil {
		return 0
	}
	return y
}

// unixTime converts an Xtream "added" unix timestamp (seconds) to a time.Time.
func unixTime(n jsonNumber) time.Time {
	if n.Int64() <= 0 {
		return time.Time{}
	}
	return time.Unix(n.Int64(), 0)
}

// tmdbIDs returns a ProviderIDs map with the tmdb id when one is present.
func tmdbIDs(a, b jsonString) source.ProviderIDs {
	v := a.String()
	if v == "" {
		v = b.String()
	}
	if v == "" {
		return nil
	}
	return source.ProviderIDs{"tmdb": v}
}

// splitGenres splits a comma-separated genre string.
func splitGenres(g string) []string {
	var out []string
	for _, part := range strings.Split(g, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// extOf normalizes a container_extension to a safe form, defaulting to mkv
// when the provider's value is absent or does not match [a-z0-9]{1,5}.
func extOf(e string) string {
	e = strings.ToLower(strings.TrimSpace(e))
	e = strings.TrimPrefix(e, ".")
	if !validExt(e) {
		return defaultExt
	}
	return e
}

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
