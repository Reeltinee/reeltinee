package aiostreams

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Stremio's types for the kinds Reeltinee reads.
const (
	typeMovie  = "movie"
	typeSeries = "series"
)

// itemID is one of Reeltinee's IDs for an AIOStreams item, decoded (see the
// package documentation).
type itemID struct {
	kind source.ItemKind
	// stremio is the film's or the series' Stremio ID.
	stremio string
	// season is a season's number; video an episode's Stremio ID.
	season int
	video  string
}

// stremioType is the type the film's or series' meta is asked for as.
func (id itemID) stremioType() string {
	if id.kind == source.KindMovie {
		return typeMovie
	}
	return typeSeries
}

func movieItemID(id string) string  { return "movie:" + id }
func seriesItemID(id string) string { return "series:" + id }
func seasonItemID(series string, n int) string {
	return "season:" + series + "/" + strconv.Itoa(n)
}
func episodeItemID(series, video string) string { return "episode:" + series + "/" + video }

// parseID decodes one of Reeltinee's IDs; anything else is ErrNotFound.
func parseID(raw string) (itemID, error) {
	bad := fmt.Errorf("aiostreams: malformed item ID: %w", source.ErrNotFound)
	kind, rest, ok := strings.Cut(raw, ":")
	if !ok || rest == "" {
		return itemID{}, bad
	}
	switch kind {
	case "movie", "series":
		if !validStremio(rest) {
			return itemID{}, bad
		}
		return itemID{kind: source.ItemKind(kind), stremio: rest}, nil
	case "season":
		series, n, ok := strings.Cut(rest, "/")
		num, err := strconv.Atoi(n)
		if !ok || err != nil || num < 0 || !validStremio(series) {
			return itemID{}, bad
		}
		return itemID{kind: source.KindSeason, stremio: series, season: num}, nil
	case "episode":
		series, video, ok := strings.Cut(rest, "/")
		if !ok || !validStremio(series) || !validStremio(video) {
			return itemID{}, bad
		}
		return itemID{kind: source.KindEpisode, stremio: series, video: video}, nil
	}
	return itemID{}, bad
}

// validStremio reports whether s can be a Stremio ID: a path segment of
// the protocol's URLs.
func validStremio(s string) bool {
	return s != "" && len(s) <= 512 && !strings.ContainsAny(s, "/?#\\\x00\r\n")
}

var (
	imdbID = regexp.MustCompile(`^tt[0-9]+$`)
	tmdbID = regexp.MustCompile(`^tmdb:([0-9]+)$`)
)

// providerIDs reads the IMDb or TMDB ID out of a Stremio ID ("tt0113277",
// "tmdb:949"), and adds the ones a meta names besides.
func providerIDs(id, imdb, tmdb string) source.ProviderIDs {
	out := source.ProviderIDs{}
	if imdbID.MatchString(id) {
		out["imdb"] = id
	}
	if m := tmdbID.FindStringSubmatch(id); m != nil {
		out["tmdb"] = m[1]
	}
	if out["imdb"] == "" && imdbID.MatchString(imdb) {
		out["imdb"] = imdb
	}
	if out["tmdb"] == "" && tmdb != "" && strings.Trim(tmdb, "0123456789") == "" {
		out["tmdb"] = tmdb
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
