package plex

import (
	"encoding/json"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// The server's JSON (Accept: application/json), as far as Reeltinee reads it.
// Every answer is a MediaContainer holding Directory entries (library
// sections) or Metadata entries (items).

type container struct {
	MediaContainer struct {
		TotalSize int         `json:"totalSize"`
		Directory []directory `json:"Directory"`
		Metadata  []metadata  `json:"Metadata"`
	} `json:"MediaContainer"`
}

type directory struct {
	Key   string `json:"key"`
	Type  string `json:"type"` // movie, show, artist, photo
	Title string `json:"title"`
}

type tag struct {
	Tag string `json:"tag"`
}

type metadata struct {
	RatingKey      string  `json:"ratingKey"`
	Type           string  `json:"type"` // movie, show, season, episode
	Title          string  `json:"title"`
	GUID           string  `json:"guid"` // the item's own agent GUID
	Year           int     `json:"year"`
	Index          *int    `json:"index"`
	Summary        string  `json:"summary"`
	Rating         float64 `json:"rating"`
	AudienceRating float64 `json:"audienceRating"`
	// RatingImage and AudienceRatingImage say whose scores Rating and
	// AudienceRating are: "rottentomatoes://image.rating.ripe",
	// "imdb://image.rating", "themoviedb://image.rating".
	RatingImage         string `json:"ratingImage"`
	AudienceRatingImage string `json:"audienceRatingImage"`
	// ExtraType is an extra's kind (1 a trailer), Subtype its name
	// ("trailer"), for the clips in Extras.
	ExtraType        int    `json:"extraType"`
	Subtype          string `json:"subtype"`
	Duration         int64  `json:"duration"` // milliseconds
	AddedAt          int64  `json:"addedAt"`  // Unix seconds
	Thumb            string `json:"thumb"`
	Art              string `json:"art"`
	ParentThumb      string `json:"parentThumb"`
	ParentArt        string `json:"parentArt"`
	GrandparentThumb string `json:"grandparentThumb"`
	GrandparentArt   string `json:"grandparentArt"`
	// Studio is the show's network or the film's studio.
	Studio string `json:"studio"`
	// ChildCount is a show's season count.
	ChildCount int `json:"childCount"`
	// Image lists the item's artwork by type ("coverPoster",
	// "background", "clearLogo"), on Plex Media Server 1.40 and later.
	Image []struct {
		Type string `json:"type"`
		URL  string `json:"url"`
	} `json:"Image"`
	ParentRatingKey      string `json:"parentRatingKey"`
	GrandparentRatingKey string `json:"grandparentRatingKey"`
	Guids                []struct {
		ID string `json:"id"` // "imdb://tt0113277", "tmdb://949", "tvdb://79126"
	} `json:"Guid"`
	Genre    []tag   `json:"Genre"`
	Director []tag   `json:"Director"`
	Role     []tag   `json:"Role"`
	Media    []media `json:"Media"`
	// Marker is the item's intro and credits markers, with includeMarkers=1.
	Marker []marker `json:"Marker"`
	// Extras are the item's trailers, interviews and the like, with
	// includeExtras=1.
	Extras *struct {
		Metadata []metadata `json:"Metadata"`
	} `json:"Extras"`
}

// marker is a stretch Plex's analysis found: offsets in milliseconds, type
// "intro", "credits" or "commercial".
type marker struct {
	Type            string `json:"type"`
	StartTimeOffset int64  `json:"startTimeOffset"`
	EndTimeOffset   int64  `json:"endTimeOffset"`
}

type media struct {
	ID        json.Number `json:"id"`
	Duration  int64       `json:"duration"`
	Container string      `json:"container"`
	Bitrate   int64       `json:"bitrate"` // kbit/s
	Width     int         `json:"width"`
	Height    int         `json:"height"`
	// VideoCodec and AudioCodec are the first streams', in Plex's names
	// ("h264", "hevc"; "dca" is DTS).
	VideoCodec    string `json:"videoCodec"`
	VideoProfile  string `json:"videoProfile"`
	AudioCodec    string `json:"audioCodec"`
	AudioChannels int    `json:"audioChannels"`
	Part          []part `json:"Part"`
}

type part struct {
	Key       string   `json:"key"` // /library/parts/{id}/{ts}/file.mkv
	Duration  int64    `json:"duration"`
	Container string   `json:"container"`
	Size      int64    `json:"size"`
	Stream    []stream `json:"Stream"`
}

// stream is one of a part's streams, as /library/metadata/{id} lists
// them.
type stream struct {
	StreamType        int     `json:"streamType"` // 1 video, 2 audio, 3 subtitle
	Codec             string  `json:"codec"`
	Profile           string  `json:"profile"`
	Level             float64 `json:"level"`
	BitDepth          int     `json:"bitDepth"`
	Bitrate           int64   `json:"bitrate"` // kbit/s
	Width             int     `json:"width"`
	Height            int     `json:"height"`
	ChromaSubsampling string  `json:"chromaSubsampling"` // "4:2:0"
	ColorTrc          string  `json:"colorTrc"`          // smpte2084, arib-std-b67
	DOVIPresent       bool    `json:"DOVIPresent"`
	DOVIProfile       int     `json:"DOVIProfile"`
	ScanType          string  `json:"scanType"` // progressive, interlaced
	Channels          int     `json:"channels"`
	SamplingRate      int     `json:"samplingRate"`
	LanguageCode      string  `json:"languageCode"` // ISO 639-2: "eng"
	Title             string  `json:"title"`
	Default           bool    `json:"default"`
	Forced            bool    `json:"forced"`
	// Key is set for a subtitle in a file of its own (sidecar SRT), which
	// isn't in the part's stream.
	Key string `json:"key"`
}

// versionID is the Media's ID, or its place in the list if it has none.
func (md media) versionID(i int) string {
	if md.ID != "" {
		return md.ID.String()
	}
	return "#" + strconv.Itoa(i)
}

// version describes a Media as a source.Version, from its first part's
// streams, or from the Media's own summary if the part lists none.
func (md media) version(i int, itemDuration int64) source.Version {
	v := source.Version{
		ID:        md.versionID(i),
		Container: containerName(md.Container),
		Bitrate:   max(md.Bitrate, 0) * 1000,
	}
	dur := md.Duration
	if len(md.Part) > 0 {
		p := md.Part[0]
		v.Container = containerName(firstNonEmpty(p.Container, md.Container))
		v.Size = max(p.Size, 0)
		dur = firstNonZero(md.Duration, p.Duration)
		for _, st := range p.Stream {
			switch {
			case st.StreamType == 1 && v.Video == nil:
				v.Video = st.video()
			case st.StreamType == 2:
				v.Audio = append(v.Audio, source.VersionAudio{
					Codec: strings.ToLower(st.Codec), Profile: st.Profile, Channels: st.Channels,
					SampleRate: st.SamplingRate, Language: strings.ToLower(st.LanguageCode), Title: st.Title,
					Default: st.Default, Bitrate: st.Bitrate * 1000,
				})
			case st.StreamType == 3 && st.Key == "":
				v.Subtitles = append(v.Subtitles, source.VersionSubtitle{
					Codec: strings.ToLower(st.Codec), Language: strings.ToLower(st.LanguageCode), Title: st.Title,
					Forced: st.Forced, Default: st.Default,
				})
			}
		}
	}
	v.Duration = ms(firstNonZero(dur, itemDuration))
	if v.Video == nil && md.VideoCodec != "" {
		v.Video = &source.VersionVideo{Codec: strings.ToLower(md.VideoCodec), Profile: md.VideoProfile, Width: md.Width, Height: md.Height}
	}
	if len(v.Audio) == 0 && md.AudioCodec != "" {
		v.Audio = []source.VersionAudio{{Codec: strings.ToLower(md.AudioCodec), Channels: md.AudioChannels, Default: true}}
	}
	return v
}

func (st stream) video() *source.VersionVideo {
	v := &source.VersionVideo{
		Codec: strings.ToLower(st.Codec), Profile: st.Profile, BitDepth: st.BitDepth,
		Width: st.Width, Height: st.Height, Bitrate: st.Bitrate * 1000,
		Interlaced: strings.EqualFold(st.ScanType, "interlaced"), DolbyVision: st.DOVIPresent,
	}
	switch lvl := int(st.Level); {
	case lvl <= 0:
	case v.Codec == "hevc" && lvl > 70:
		v.Level = lvl / 3 // general_level_idc is thirty times the level
	default:
		v.Level = lvl
	}
	switch st.ChromaSubsampling {
	case "":
	case "4:2:0":
		v.PixFmt = "yuv420p"
		if st.BitDepth > 8 {
			v.PixFmt += strconv.Itoa(st.BitDepth) + "le"
		}
	default:
		// 4:2:2, 4:4:4: named so that it isn't taken for 4:2:0.
		v.PixFmt = "yuv" + strings.ReplaceAll(st.ChromaSubsampling, ":", "") + "p"
	}
	switch strings.ToLower(st.ColorTrc) {
	case "smpte2084":
		v.HDR = "hdr10"
	case "arib-std-b67":
		v.HDR = "hlg"
	default:
		if st.DOVIPresent {
			v.HDR = "dovi"
		}
	}
	return v
}

var kinds = map[string]source.ItemKind{
	"movie":   source.KindMovie,
	"show":    source.KindSeries,
	"season":  source.KindSeason,
	"episode": source.KindEpisode,
}

// providerIDs reads an item's provider IDs in Reeltinee's form (lowercase
// "imdb", "tmdb", "tvdb", the ID as text), as Jellyfin's are, so copies
// merge across sources. The new Plex agents list them in Guid; items
// matched by the legacy agents have only their own guid,
// com.plexapp.agents.imdb://tt0113277?lang=en and the like.
func providerIDs(m metadata) source.ProviderIDs {
	var out source.ProviderIDs
	set := func(k, v string) {
		if v == "" {
			return
		}
		if out == nil {
			out = source.ProviderIDs{}
		}
		if _, ok := out[k]; !ok {
			out[k] = v
		}
	}
	for _, g := range m.Guids {
		scheme, id, ok := strings.Cut(g.ID, "://")
		if !ok {
			continue
		}
		switch strings.ToLower(scheme) {
		case "imdb", "tmdb", "tvdb":
			set(strings.ToLower(scheme), id)
		}
	}
	if agent, rest, ok := strings.Cut(m.GUID, "://"); ok {
		rest, _, _ = strings.Cut(rest, "?")
		switch agent {
		case "com.plexapp.agents.imdb":
			set("imdb", rest)
		case "com.plexapp.agents.themoviedb":
			set("tmdb", rest)
		case "com.plexapp.agents.thetvdb":
			// A show's own ID; a season's or episode's adds /S/E.
			if m.Type == "show" && !strings.Contains(rest, "/") {
				set("tvdb", rest)
			}
		}
	}
	return out
}

func (c *client) mapItem(m metadata, category string) source.Item {
	it := source.Item{
		ID:          m.RatingKey,
		Kind:        kinds[m.Type],
		Title:       m.Title,
		Year:        m.Year,
		Category:    category,
		Rating:      m.AudienceRating,
		ProviderIDs: providerIDs(m),
	}
	if it.Rating == 0 {
		it.Rating = m.Rating
	}
	it.Ratings = ratings(m)
	for _, g := range m.Genre {
		if g.Tag != "" {
			it.Genres = append(it.Genres, g.Tag)
		}
	}
	if m.AddedAt > 0 {
		it.Added = time.Unix(m.AddedAt, 0).UTC()
	}
	if m.Index != nil {
		it.Number = float64(*m.Index)
	}
	thumb := m.Thumb
	switch it.Kind {
	case source.KindSeason:
		it.ParentID = m.ParentRatingKey
		thumb = firstNonEmpty(m.Thumb, m.ParentThumb)
	case source.KindEpisode:
		it.ParentID = m.ParentRatingKey
		thumb = firstNonEmpty(m.Thumb, m.GrandparentThumb)
	}
	if !validKey(it.ParentID) {
		it.ParentID = ""
	}
	it.Image = c.imageURL(thumb, 400, 600)
	return it
}

// ratings reads the scores Plex shows, by whose they are: its rating
// and audience rating each carry an image naming Rotten Tomatoes, IMDb
// or TMDb. Rotten Tomatoes scores come out of 10 (9.2 for 92%).
// Untested against a real server: this follows Plex's API as clients
// read it.
func ratings(m metadata) source.Ratings {
	var r source.Ratings
	set := func(img string, v float64, audience bool) {
		if v <= 0 || v > 10 {
			return
		}
		scheme, _, _ := strings.Cut(strings.ToLower(img), "://")
		switch scheme {
		case "rottentomatoes":
			pct := int(math.Round(v * 10))
			if audience {
				r.RTAudience = pct
			} else {
				r.RTCritic = pct
			}
		case "imdb":
			r.IMDb = v
		case "themoviedb":
			r.TMDb = v
		}
	}
	set(m.RatingImage, m.Rating, false)
	set(m.AudienceRatingImage, m.AudienceRating, true)
	return r
}

// trailerExtra is extraType 1: a trailer.
const trailerExtra = 1

// maxTrailers bounds the trailers listed for one item.
const maxTrailers = 10

// trailers lists an item's trailer extras that are files on the server
// (a "Movie-trailer.mkv" beside the film): those Plex streams from its
// own online service (Plex Pass) have no part on the server and are left
// out. Untested against a real server.
func trailers(m metadata) []source.Trailer {
	if m.Extras == nil {
		return nil
	}
	var out []source.Trailer
	for _, x := range m.Extras.Metadata {
		if x.ExtraType != trailerExtra && !strings.EqualFold(x.Subtype, "trailer") {
			continue
		}
		if !validKey(x.RatingKey) || !hasLocalPart(x) {
			continue
		}
		out = append(out, source.Trailer{ID: x.RatingKey, Title: x.Title, Duration: ms(x.Duration)})
		if len(out) == maxTrailers {
			break
		}
	}
	return out
}

// hasLocalPart reports whether one of m's media is a file on the server.
func hasLocalPart(m metadata) bool {
	for _, md := range m.Media {
		for _, p := range md.Part {
			if validPartKey(p.Key) {
				return true
			}
		}
	}
	return false
}

func (c *client) mapDetail(m metadata) source.Detail {
	det := source.Detail{
		Item:     c.mapItem(m, ""),
		Overview: m.Summary,
		Runtime:  ms(m.Duration),
		Backdrop: c.imageURL(firstNonEmpty(m.Art, m.ParentArt, m.GrandparentArt), 1920, 1080),
	}
	for _, im := range m.Image {
		if im.Type == "clearLogo" {
			// PNG, so the logo keeps its transparency.
			if u := c.imageURL(im.URL, 800, 310); u != "" {
				det.Logo = u + "&format=png"
			}
			break
		}
	}
	det.Network = strings.TrimSpace(m.Studio)
	if m.Type == "show" {
		det.SeasonCount = max(m.ChildCount, 0)
	}
	for _, d := range m.Director {
		det.Directors = append(det.Directors, d.Tag)
	}
	for _, r := range m.Role {
		det.Cast = append(det.Cast, r.Tag)
	}
	det.LocalTrailers = trailers(m)
	return det
}

// imageURL is an image's URL on the server, scaled by Plex's photo
// transcoder, without the token (see ImageHeader). thumb is the item's
// thumb or art path, /library/metadata/{id}/thumb/{ts}; its timestamp
// makes the URL change when the image does. Anything else (a remote URL a
// plugin put there) is dropped.
func (c *client) imageURL(thumb string, w, h int) string {
	if !strings.HasPrefix(thumb, "/library/metadata/") || strings.Contains(thumb, "..") {
		return ""
	}
	q := url.Values{
		"url":     {thumb},
		"width":   {strconv.Itoa(w)},
		"height":  {strconv.Itoa(h)},
		"minSize": {"1"},
		"upscale": {"0"},
	}
	return c.base + "/photo/:/transcode?" + q.Encode()
}

// ms converts Plex's milliseconds to a duration.
func ms(n int64) time.Duration { return time.Duration(n) * time.Millisecond }

// containerName turns a container ("mkv", or a list such as "mov,mp4")
// into one lowercase name.
func containerName(s string) string {
	s, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(s)), ",")
	return s
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func firstNonZero(ns ...int64) int64 {
	for _, n := range ns {
		if n > 0 {
			return n
		}
	}
	return 0
}
