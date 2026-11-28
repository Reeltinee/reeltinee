package xtream

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// vodInfo is the get_vod_info response.
type vodInfo struct {
	Info      *vodInfoDetail `json:"info"`
	MovieData *movieData     `json:"movie_data"`
}

type vodInfoDetail struct {
	Name           string     `json:"name"`
	CoverBig       string     `json:"cover_big"`
	MovieImage     string     `json:"movie_image"`
	Releasedate    string     `json:"releasedate"`
	Duration       string     `json:"duration"`
	DurationSecs   jsonNumber `json:"duration_secs"`
	Director       string     `json:"director"`
	Actors         string     `json:"actors"`
	Cast           string     `json:"cast"`
	Plot           string     `json:"plot"`
	Description    string     `json:"description"`
	Genre          string     `json:"genre"`
	Rating         jsonNumber `json:"rating"`
	TMDB           jsonString `json:"tmdb"`
	TMDBID         jsonString `json:"tmdb_id"`
	Year           jsonNumber `json:"year"`
	Backdrop       stringList `json:"backdrop_path"`
	YoutubeTrailer string     `json:"youtube_trailer"`
}

type movieData struct {
	StreamID           jsonString `json:"stream_id"`
	Name               string     `json:"name"`
	ContainerExtension string     `json:"container_extension"`
}

// seriesInfo is the get_series_info response.
type seriesInfo struct {
	Info     *seriesInfoDetail    `json:"info"`
	Seasons  []season             `json:"seasons"`
	Episodes map[string][]episode `json:"episodes"`
}

type seriesInfoDetail struct {
	Name           string     `json:"name"`
	Cover          string     `json:"cover"`
	CoverBig       string     `json:"cover_big"`
	Plot           string     `json:"plot"`
	Description    string     `json:"description"`
	Cast           string     `json:"cast"`
	Director       string     `json:"director"`
	Genre          string     `json:"genre"`
	ReleaseDate    string     `json:"releaseDate"`
	Rating         jsonNumber `json:"rating"`
	Rating5Based   jsonNumber `json:"rating_5based"`
	TMDB           jsonString `json:"tmdb"`
	TMDBID         jsonString `json:"tmdb_id"`
	EpisodeRunTime jsonNumber `json:"episode_run_time"`
	Backdrop       stringList `json:"backdrop_path"`
	YoutubeTrailer string     `json:"youtube_trailer"`
	Year           jsonNumber `json:"year"`
}

type season struct {
	ID           jsonString `json:"id"`
	Name         string     `json:"name"`
	Cover        string     `json:"cover"`
	CoverBig     string     `json:"cover_big"`
	SeasonNumber jsonNumber `json:"season_number"`
	EpisodeCount jsonNumber `json:"episode_count"`
}

type episode struct {
	ID                 jsonString `json:"id"`
	EpisodeNum         jsonNumber `json:"episode_num"`
	Title              string     `json:"title"`
	ContainerExtension string     `json:"container_extension"`
	Added              jsonNumber `json:"added"`
	Rating             jsonNumber `json:"rating"`
}

// stringList decodes a JSON array of strings, a single string, or TMDB-style
// objects with a "backdrop_path" field; it never fails, so a cosmetic field
// cannot reject a detail response.
type stringList []string

func (l *stringList) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*l = nil
		return nil
	}
	if s[0] == '[' {
		var strs []string
		if err := json.Unmarshal(b, &strs); err == nil {
			*l = strs
			return nil
		}
		var objs []struct {
			Path string `json:"backdrop_path"`
		}
		if err := json.Unmarshal(b, &objs); err == nil {
			out := make([]string, 0, len(objs))
			for _, o := range objs {
				out = append(out, o.Path)
			}
			*l = out
		}
		return nil
	}
	var one string
	_ = json.Unmarshal(b, &one)
	*l = []string{one}
	return nil
}

// Detail implements source.Detailer for movies and series.
func (x *Xtream) Detail(ctx context.Context, _ source.Viewer, itemID string) (source.Detail, error) {
	switch {
	case strings.HasPrefix(itemID, "movie:"):
		id, _, ok := movieParts(itemID)
		if !ok {
			return source.Detail{}, fmt.Errorf("%w: %s", source.ErrNotFound, shortID(itemID))
		}
		return x.movieDetail(ctx, itemID, id)
	case strings.HasPrefix(itemID, "series:"):
		id, ok := seriesID(itemID)
		if !ok {
			return source.Detail{}, fmt.Errorf("%w: %s", source.ErrNotFound, shortID(itemID))
		}
		return x.seriesDetail(ctx, itemID, id)
	default:
		return source.Detail{}, fmt.Errorf("%w: %s", source.ErrNotFound, shortID(itemID))
	}
}

func (x *Xtream) movieDetail(ctx context.Context, itemID, id string) (source.Detail, error) {
	body, status, err := x.get(ctx, x.apiURL("get_vod_info", url.Values{"vod_id": {id}}))
	if err != nil {
		return source.Detail{}, err
	}
	if err := statusErr(status); err != nil {
		return source.Detail{}, err
	}
	if err := authError(body); err != nil {
		return source.Detail{}, err
	}
	if emptyJSON(body) {
		return source.Detail{}, fmt.Errorf("%w: movie %s", source.ErrNotFound, id)
	}
	var vod vodInfo
	if err := json.Unmarshal(body, &vod); err != nil {
		return source.Detail{}, fmt.Errorf("xtream: %w: invalid JSON: %v", source.ErrUnavailable, err)
	}
	if vod.Info == nil {
		return source.Detail{}, fmt.Errorf("%w: movie %s", source.ErrNotFound, id)
	}
	return buildMovieDetail(itemID, vod), nil
}

func (x *Xtream) seriesDetail(ctx context.Context, itemID, id string) (source.Detail, error) {
	si, err := x.fetchSeriesInfo(ctx, id)
	if err != nil {
		return source.Detail{}, err
	}
	return buildSeriesDetail(itemID, si), nil
}

// Seasons implements source.SeriesReader.
func (x *Xtream) Seasons(ctx context.Context, _ source.Viewer, itemID string) ([]source.Item, error) {
	raw, ok := seriesID(itemID)
	if !ok {
		return nil, fmt.Errorf("%w: %s", source.ErrNotFound, shortID(itemID))
	}
	si, err := x.fetchSeriesInfo(ctx, raw)
	if err != nil {
		return nil, err
	}
	items := make([]source.Item, 0, len(si.Seasons))
	for _, s := range si.Seasons {
		if it, ok := s.item(raw); ok {
			items = append(items, it)
		}
	}
	return items, nil
}

// Episodes implements source.SeriesReader.
func (x *Xtream) Episodes(ctx context.Context, _ source.Viewer, seriesItemID, seasonItemID string) ([]source.Item, error) {
	rawSeries, ok := seriesID(seriesItemID)
	if !ok {
		return nil, fmt.Errorf("%w: %s", source.ErrNotFound, shortID(seriesItemID))
	}
	_, seasonNum, ok := seasonParts(seasonItemID)
	if !ok {
		return nil, fmt.Errorf("%w: %s", source.ErrNotFound, shortID(seasonItemID))
	}
	si, err := x.fetchSeriesInfo(ctx, rawSeries)
	if err != nil {
		return nil, err
	}
	eps := si.Episodes[seasonNum]
	items := make([]source.Item, 0, len(eps))
	for _, e := range eps {
		if it, ok := e.item(seasonItemID); ok {
			items = append(items, it)
		}
	}
	return items, nil
}

// fetchSeriesInfo fetches get_series_info and maps empty or unknown
// responses to source.ErrNotFound.
func (x *Xtream) fetchSeriesInfo(ctx context.Context, rawID string) (seriesInfo, error) {
	body, status, err := x.get(ctx, x.apiURL("get_series_info", url.Values{"series_id": {rawID}}))
	if err != nil {
		return seriesInfo{}, err
	}
	if err := statusErr(status); err != nil {
		return seriesInfo{}, err
	}
	if err := authError(body); err != nil {
		return seriesInfo{}, err
	}
	if emptyJSON(body) {
		return seriesInfo{}, fmt.Errorf("%w: series %s", source.ErrNotFound, rawID)
	}
	var si seriesInfo
	if err := json.Unmarshal(body, &si); err != nil {
		return seriesInfo{}, fmt.Errorf("xtream: %w: invalid JSON: %v", source.ErrUnavailable, err)
	}
	if si.Info == nil && len(si.Seasons) == 0 && len(si.Episodes) == 0 {
		return seriesInfo{}, fmt.Errorf("%w: series %s", source.ErrNotFound, rawID)
	}
	return si, nil
}

func (s season) item(rawSeries string) (source.Item, bool) {
	num := s.SeasonNumber.Int()
	if num <= 0 {
		return source.Item{}, false
	}
	name := strings.TrimSpace(s.Name)
	if name == "" {
		name = fmt.Sprintf("Season %d", num)
	}
	return source.Item{
		ID:       "season:" + rawSeries + ":" + strconv.Itoa(num),
		Kind:     source.KindSeason,
		Title:    name,
		Number:   float64(num),
		Image:    firstNonEmpty(s.Cover, s.CoverBig),
		ParentID: "series:" + rawSeries,
	}, true
}

func (e episode) item(seasonItemID string) (source.Item, bool) {
	id := e.ID.String()
	if !digits(id) {
		return source.Item{}, false
	}
	return source.Item{
		ID:       "episode:" + id + "." + extOf(e.ContainerExtension),
		Kind:     source.KindEpisode,
		Title:    strings.TrimSpace(e.Title),
		Number:   e.EpisodeNum.Float(),
		Rating:   e.Rating.Float(),
		Added:    unixTime(e.Added),
		ParentID: seasonItemID,
	}, true
}

func buildMovieDetail(itemID string, vod vodInfo) source.Detail {
	d := source.Detail{Item: source.Item{ID: itemID, Kind: source.KindMovie}}
	info := vod.Info
	if info == nil {
		return d
	}
	d.Title = strings.TrimSpace(info.Name)
	d.Year = yearOf(info.Name, info.Year)
	if d.Year == 0 {
		d.Year = yearFromDate(info.Releasedate)
	}
	d.Image = firstNonEmpty(info.CoverBig, info.MovieImage)
	d.Rating = info.Rating.Float()
	d.Genres = splitGenres(info.Genre)
	d.ProviderIDs = tmdbIDs(info.TMDB, info.TMDBID)
	d.Overview = firstNonEmpty(info.Plot, info.Description)
	d.Directors = splitGenres(info.Director)
	d.Cast = splitGenres(firstNonEmpty(info.Cast, info.Actors))
	d.Runtime = runtimeOf(info.DurationSecs, info.Duration, 0)
	d.Backdrop = firstBackdrop(info.Backdrop)
	d.Trailer = info.YoutubeTrailer
	return d
}

func buildSeriesDetail(itemID string, si seriesInfo) source.Detail {
	d := source.Detail{Item: source.Item{ID: itemID, Kind: source.KindSeries}}
	info := si.Info
	if info == nil {
		return d
	}
	d.Title = strings.TrimSpace(info.Name)
	d.Year = yearOf(info.Name, info.Year)
	if d.Year == 0 {
		d.Year = yearFromDate(info.ReleaseDate)
	}
	d.Image = firstNonEmpty(info.CoverBig, info.Cover)
	d.Rating = firstNonZero(info.Rating.Float(), info.Rating5Based.Float())
	d.Genres = splitGenres(info.Genre)
	d.ProviderIDs = tmdbIDs(info.TMDB, info.TMDBID)
	d.Overview = firstNonEmpty(info.Plot, info.Description)
	d.Directors = splitGenres(info.Director)
	d.Cast = splitGenres(info.Cast)
	if m := info.EpisodeRunTime.Int64(); m > 0 {
		d.Runtime = time.Duration(m) * time.Minute
	}
	d.Backdrop = firstBackdrop(info.Backdrop)
	d.Trailer = info.YoutubeTrailer
	return d
}

// runtimeOf derives a duration from duration_secs, then a "HH:MM:SS" string,
// then minutes.
func runtimeOf(secs jsonNumber, hms string, minutes jsonNumber) time.Duration {
	if s := secs.Int64(); s > 0 {
		return time.Duration(s) * time.Second
	}
	if d, ok := parseClock(hms); ok {
		return d
	}
	if m := minutes.Int64(); m > 0 {
		return time.Duration(m) * time.Minute
	}
	return 0
}

// parseClock parses "HH:MM:SS", "MM:SS" or "SS" into a duration.
func parseClock(s string) (time.Duration, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	parts := strings.Split(s, ":")
	if len(parts) == 0 || len(parts) > 3 {
		return 0, false
	}
	var total int64
	for _, p := range parts {
		n, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
		if err != nil {
			return 0, false
		}
		total = total*60 + n
	}
	return time.Duration(total) * time.Second, true
}

func firstNonZero(vals ...float64) float64 {
	for _, v := range vals {
		if v != 0 {
			return v
		}
	}
	return 0
}

func firstBackdrop(l stringList) string {
	for _, s := range l {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}
