package jellyfin

import (
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// The server's JSON, as far as Reeltinee reads it. Names are Jellyfin 12's
// (BaseItemDto, UserItemDataDto, PlaybackInfoResponse, MediaSourceInfo,
// UpdateUserItemDataDto), which Emby shares.

type queryResult struct {
	Items            []itemDTO `json:"Items"`
	TotalRecordCount int       `json:"TotalRecordCount"`
}

type itemDTO struct {
	ID              string            `json:"Id"`
	Name            string            `json:"Name"`
	Type            string            `json:"Type"`
	CollectionType  string            `json:"CollectionType"`
	ProviderIDs     map[string]string `json:"ProviderIds"`
	DateCreated     string            `json:"DateCreated"`
	ProductionYear  int               `json:"ProductionYear"`
	CommunityRating float64           `json:"CommunityRating"`
	// CriticRating is the Rotten Tomatoes Tomatometer (0 to 100), which
	// the server's OMDb metadata fetcher writes.
	CriticRating float64  `json:"CriticRating"`
	Genres       []string `json:"Genres"`
	// Tags is asked for only when listing collections (see
	// source.StreamNowTag).
	Tags                    []string          `json:"Tags"`
	ImageTags               map[string]string `json:"ImageTags"`
	BackdropImageTags       []string          `json:"BackdropImageTags"`
	ParentBackdropItemID    string            `json:"ParentBackdropItemId"`
	ParentBackdropImageTags []string          `json:"ParentBackdropImageTags"`
	// ParentLogoItemID and ParentLogoImageTag are an episode's or
	// season's series logo.
	ParentLogoItemID   string `json:"ParentLogoItemId"`
	ParentLogoImageTag string `json:"ParentLogoImageTag"`
	// Studios are the series' networks or the film's studios.
	Studios []struct {
		Name string `json:"Name"`
	} `json:"Studios"`
	// ChildCount is a series' season count on a single item's answer.
	ChildCount int `json:"ChildCount"`
	// Status is a series' "Continuing" or "Ended"; EndDate is when it
	// ended.
	Status            string      `json:"Status"`
	EndDate           string      `json:"EndDate"`
	Overview          string      `json:"Overview"`
	People            []personDTO `json:"People"`
	RunTimeTicks      int64       `json:"RunTimeTicks"`
	OriginalLanguage  string      `json:"OriginalLanguage"`
	IndexNumber       *int        `json:"IndexNumber"`
	ParentIndexNumber *int        `json:"ParentIndexNumber"`
	SeriesName        string      `json:"SeriesName"`
	PremiereDate      string      `json:"PremiereDate"`
	ParentID          string      `json:"ParentId"`
	SeasonID          string      `json:"SeasonId"`
	SeriesID          string      `json:"SeriesId"`
	RemoteTrailers    []struct {
		URL string `json:"Url"`
	} `json:"RemoteTrailers"`
	// LocalTrailerCount is how many trailer files the server holds for
	// the item (GET .../LocalTrailers lists them).
	LocalTrailerCount int          `json:"LocalTrailerCount"`
	UserData          *userDataDTO `json:"UserData"`
	// LocationType is FileSystem, Remote, Virtual or Offline.
	LocationType string `json:"LocationType"`
	// Path is asked for only when listing, to tell a plugin's item from a
	// file (see remoteItem), and is never kept, logged or sent on: a
	// plugin's can be a URL with the provider's credentials in it.
	Path string `json:"Path"`
	// OfficialRating is the age rating as the metadata writes it ("PG-13",
	// "TV-MA", "DE-12"); empty for none.
	OfficialRating string `json:"OfficialRating"`
	// MediaSources come with a single item's answer (GET /Items/{id}):
	// its versions and their streams, as PlaybackInfo lists them, without
	// starting anything (textsubs.go reads them).
	MediaSources []mediaSource `json:"MediaSources"`
}

type personDTO struct {
	ID   string `json:"Id"`
	Name string `json:"Name"`
	Type string `json:"Type"` // PersonKind: "Actor", "Director", ...
	// Role is the character an actor plays; empty when unknown.
	Role string `json:"Role"`
	// PrimaryImageTag is the tag of the person's photo, if the server has
	// one.
	PrimaryImageTag string `json:"PrimaryImageTag"`
}

type userDataDTO struct {
	PlaybackPositionTicks int64  `json:"PlaybackPositionTicks"`
	Played                bool   `json:"Played"`
	IsFavorite            bool   `json:"IsFavorite"`
	LastPlayedDate        string `json:"LastPlayedDate"`
}

// updateUserData is UpdateUserItemDataDto: the server changes only the
// fields that are present, so absent ones stay as they are.
type updateUserData struct {
	PlaybackPositionTicks *int64 `json:"PlaybackPositionTicks,omitempty"`
	Played                *bool  `json:"Played,omitempty"`
	// LastPlayedDate orders the viewer's resume list (Resuming), which
	// Home's Continue watching row shows newest first. A position alone
	// doesn't change it, so a film played now kept its old place in the
	// row.
	LastPlayedDate *string `json:"LastPlayedDate,omitempty"`
}

// lastPlayedNow is LastPlayedDate for a progress written now.
var lastPlayedNow = func() string { return time.Now().UTC().Format(time.RFC3339Nano) }

type playbackInfoRequest struct {
	UserID string `json:"UserId"`
}

type playbackInfo struct {
	MediaSources  []mediaSource `json:"MediaSources"`
	PlaySessionID string        `json:"PlaySessionId"`
	ErrorCode     string        `json:"ErrorCode"` // PlaybackErrorCode: NotAllowed, NoCompatibleStream, RateLimitExceeded
}

type mediaSource struct {
	ID       string `json:"Id"`
	Protocol string `json:"Protocol"` // MediaProtocol: File, Http, ...
	// IsRemote is set for a source whose Path is a URL Jellyfin fetches
	// (Gelato's AIOStreams and Stremio items). The Path itself is never
	// read: Reeltinee can't reach it, and it can carry the provider's
	// credentials.
	IsRemote     bool          `json:"IsRemote"`
	Container    string        `json:"Container"`
	RunTimeTicks int64         `json:"RunTimeTicks"`
	Name         string        `json:"Name"`
	Size         int64         `json:"Size"`
	Bitrate      int64         `json:"Bitrate"`
	MediaStreams []mediaStream `json:"MediaStreams"`
}

// mediaStream is MediaStream, the server's own probe of one stream.
type mediaStream struct {
	// Index is the stream's number in the server's list, embedded streams
	// first; it is what the subtitle stream route takes.
	Index    int     `json:"Index"`
	Type     string  `json:"Type"` // Video, Audio, Subtitle, EmbeddedImage...
	Codec    string  `json:"Codec"`
	Profile  string  `json:"Profile"`
	Level    float64 `json:"Level"`
	Height   int     `json:"Height"`
	Width    int     `json:"Width"`
	BitDepth int     `json:"BitDepth"`
	BitRate  int64   `json:"BitRate"`
	// PixelFormat, e.g. "yuv420p10le".
	PixelFormat string `json:"PixelFormat"`
	// VideoRange is SDR or HDR; VideoRangeType (Jellyfin 10.9+) says
	// which: HDR10, HDR10Plus, HLG, DOVI, DOVIWithHDR10, DOVIWithHLG,
	// DOVIWithSDR... Emby has neither, but ColorTransfer (smpte2084,
	// arib-std-b67) and ExtendedVideoType (Hdr10, Hdr10Plus,
	// DolbyVision...).
	VideoRange        string `json:"VideoRange"`
	VideoRangeType    string `json:"VideoRangeType"`
	ColorTransfer     string `json:"ColorTransfer"`
	ExtendedVideoType string `json:"ExtendedVideoType"`
	IsInterlaced      bool   `json:"IsInterlaced"`
	Channels          int    `json:"Channels"`
	SampleRate        int    `json:"SampleRate"`
	Language          string `json:"Language"`
	Title             string `json:"Title"`
	IsDefault         bool   `json:"IsDefault"`
	IsForced          bool   `json:"IsForced"`
	IsExternal        bool   `json:"IsExternal"`
}

// version describes ms as a source.Version.
func (ms mediaSource) version(fallbackID string) source.Version {
	v := source.Version{
		ID:        firstNonEmpty(ms.ID, fallbackID),
		Name:      ms.Name,
		Container: container(ms.Container),
		Size:      max(ms.Size, 0),
		Bitrate:   max(ms.Bitrate, 0),
		Duration:  fromTicks(ms.RunTimeTicks),
		Remote:    ms.remote(),
	}
	for _, st := range ms.MediaStreams {
		switch {
		case st.Type == "Video" && v.Video == nil:
			v.Video = st.video()
		case st.Type == "Audio" && !st.IsExternal:
			v.Audio = append(v.Audio, source.VersionAudio{
				Codec: strings.ToLower(st.Codec), Profile: st.Profile, Channels: st.Channels,
				SampleRate: st.SampleRate, Language: strings.ToLower(st.Language), Title: st.Title,
				Default: st.IsDefault, Bitrate: st.BitRate,
			})
		case st.Type == "Subtitle" && !st.IsExternal:
			v.Subtitles = append(v.Subtitles, source.VersionSubtitle{
				Codec: strings.ToLower(st.Codec), Language: strings.ToLower(st.Language), Title: st.Title,
				Forced: st.IsForced, Default: st.IsDefault,
			})
		}
	}
	return v
}

func (st mediaStream) video() *source.VersionVideo {
	v := &source.VersionVideo{
		Codec: strings.ToLower(st.Codec), Profile: st.Profile, PixFmt: st.PixelFormat,
		BitDepth: st.BitDepth, Width: st.Width, Height: st.Height, Interlaced: st.IsInterlaced,
		Bitrate: st.BitRate,
	}
	// The server keeps ffprobe's level: H.264's is ten times the level,
	// HEVC's thirty times (general_level_idc).
	switch lvl := int(st.Level); {
	case lvl <= 0:
	case v.Codec == "hevc" && lvl > 70:
		v.Level = lvl / 3
	default:
		v.Level = lvl
	}
	rt := strings.ToLower(st.VideoRangeType)
	ext := strings.ToLower(st.ExtendedVideoType)
	v.DolbyVision = strings.HasPrefix(rt, "dovi") || strings.Contains(ext, "dolbyvision") || strings.Contains(ext, "dovi")
	switch {
	case rt == "hdr10" || rt == "hdr10plus" || rt == "doviwithhdr10" || rt == "doviwithhdr10plus" || rt == "doviwithel" || rt == "doviwithelhdr10plus":
		v.HDR = "hdr10"
	case rt == "hlg" || rt == "doviwithhlg":
		v.HDR = "hlg"
	case rt == "dovi":
		v.HDR = "dovi"
	case rt == "sdr" || rt == "doviwithsdr":
	case strings.EqualFold(st.ColorTransfer, "smpte2084"):
		v.HDR = "hdr10"
	case strings.EqualFold(st.ColorTransfer, "arib-std-b67"):
		v.HDR = "hlg"
	case strings.Contains(ext, "hdr10"):
		v.HDR = "hdr10"
	case strings.Contains(ext, "hlg"):
		v.HDR = "hlg"
	case v.DolbyVision:
		v.HDR = "dovi"
	case strings.EqualFold(st.VideoRange, "HDR"):
		v.HDR = "hdr10"
	}
	return v
}

// remote reports whether Jellyfin plays ms by fetching a URL elsewhere
// rather than reading a file of its own (a STRM file's container is strm).
func (ms mediaSource) remote() bool {
	return ms.IsRemote || (ms.Protocol != "" && !strings.EqualFold(ms.Protocol, "File")) ||
		strings.EqualFold(ms.Container, "strm")
}

// listFields are the ItemFields a catalog needs beyond the defaults.
// ProductionYear, CommunityRating and CriticRating are always returned
// (they are not ItemFields values, so they aren't asked for).
const listFields = "ProviderIds,DateCreated,Genres,OfficialRating"

// libraryFields are listFields and what remoteItem reads, for listing a
// library.
const libraryFields = listFields + ",Path"

// remoteItem reports whether d's media is a stream the server fetches from
// elsewhere rather than a file of its own: an item the server marks
// Remote, or one whose path is a URL or a .strm file (which holds a URL),
// as plugins such as Gelato make them. Only list results carry the path,
// so elsewhere this sees LocationType alone.
func remoteItem(d itemDTO) bool {
	if strings.EqualFold(d.LocationType, "Remote") {
		return true
	}
	p := strings.ToLower(d.Path)
	return strings.Contains(p, "://") || strings.HasSuffix(p, ".strm")
}

// standIn reports whether d is a search stand-in the server marks Remote
// (Gelato's, for a title no library holds). Its ID is ephemeral: the
// server answers 404 for it even right after the search, so it can't be
// opened. A Gelato .strm item that is in a library opens and isn't one.
func standIn(d itemDTO) bool {
	return strings.EqualFold(d.LocationType, "Remote")
}

// gelato reports whether d is a Gelato stub (a gelato:// path, in its
// "Gelato Movies" and "Gelato Shows" libraries): a title from AIOStreams,
// imported from a catalog or saved by a search. Where the server also has
// an AIOStreams source, which reads the same titles directly, these are
// left out wherever the path is known (see Source.stub).
func gelato(d itemDTO) bool {
	return strings.HasPrefix(strings.ToLower(d.Path), "gelato://")
}

var kinds = map[string]source.ItemKind{
	"Movie":   source.KindMovie,
	"Series":  source.KindSeries,
	"Season":  source.KindSeason,
	"Episode": source.KindEpisode,
}

// providerKeys maps the server's provider names to Reeltinee's lowercase ones;
// other providers (TmdbCollection, TvRage, ...) are dropped.
var providerKeys = map[string]string{"tmdb": "tmdb", "imdb": "imdb", "tvdb": "tvdb"}

func (c *client) mapItem(d itemDTO, category string) source.Item {
	it := source.Item{
		ID:       d.ID,
		Kind:     kinds[d.Type],
		Title:    d.Name,
		Year:     d.ProductionYear,
		Category: category,
		Image:    c.imageURL(d.ID, "Primary", d.ImageTags["Primary"], "maxHeight=600&quality=80"),
		Rating:   d.CommunityRating,
		Genres:   d.Genres,
		Added:    parseTime(d.DateCreated),
		Remote:   remoteItem(d),

		ContentRating: strings.TrimSpace(d.OfficialRating),
	}
	if r := d.CriticRating; r > 0 && r <= 100 {
		it.Ratings.RTCritic = int(math.Round(r))
	}
	for k, v := range d.ProviderIDs {
		if key, ok := providerKeys[strings.ToLower(k)]; ok && v != "" {
			if it.ProviderIDs == nil {
				it.ProviderIDs = source.ProviderIDs{}
			}
			it.ProviderIDs[key] = v
		}
	}
	if d.IndexNumber != nil {
		it.Number = float64(*d.IndexNumber)
	}
	switch it.Kind {
	case source.KindSeason:
		it.ParentID = firstNonEmpty(d.SeriesID, d.ParentID)
	case source.KindEpisode:
		it.ParentID = firstNonEmpty(d.SeasonID, d.ParentID)
		it.SeriesID, it.SeriesTitle = d.SeriesID, d.SeriesName
		if d.ParentIndexNumber != nil {
			it.Season = float64(*d.ParentIndexNumber)
		}
	}
	return it
}

// originalLanguage is the first of the languages Jellyfin gives an item
// (TMDb's ISO 639-1 codes, comma-separated when a film has several).
func originalLanguage(s string) string {
	first, _, _ := strings.Cut(s, ",")
	return strings.TrimSpace(first)
}

func (c *client) mapDetail(d itemDTO) source.Detail {
	det := source.Detail{
		Item:     c.mapItem(d, ""),
		Overview: d.Overview,
		Runtime:  fromTicks(d.RunTimeTicks),

		OriginalLanguage: originalLanguage(d.OriginalLanguage),
	}
	for _, p := range d.People {
		var kind string
		switch p.Type {
		case "Director":
			det.Directors = append(det.Directors, p.Name)
			kind = "director"
		case "Actor":
			det.Cast = append(det.Cast, p.Name)
			kind = "actor"
		default:
			continue
		}
		person := source.Person{Name: p.Name, Kind: kind}
		if kind == "actor" {
			person.Role = p.Role
		}
		// The photo is a nicety: a person without a valid ID or tag keeps
		// none.
		if id, ok := c.flavor.id(p.ID); ok {
			person.Image = c.imageURL(id, "Primary", p.PrimaryImageTag, "maxHeight=300&quality=80")
		}
		det.People = append(det.People, person)
	}
	switch {
	case len(d.BackdropImageTags) > 0:
		det.Backdrop = c.imageURL(d.ID, "Backdrop", d.BackdropImageTags[0], "maxWidth=1920&quality=80")
	case d.ParentBackdropItemID != "" && len(d.ParentBackdropImageTags) > 0:
		// An episode or season shows its series' backdrop.
		if id, ok := c.flavor.id(d.ParentBackdropItemID); ok {
			det.Backdrop = c.imageURL(id, "Backdrop", d.ParentBackdropImageTags[0], "maxWidth=1920&quality=80")
		}
	}
	switch {
	case d.ImageTags["Logo"] != "":
		det.Logo = c.imageURL(d.ID, "Logo", d.ImageTags["Logo"], "maxWidth=800&quality=90")
	case d.ParentLogoItemID != "" && d.ParentLogoImageTag != "":
		if id, ok := c.flavor.id(d.ParentLogoItemID); ok {
			det.Logo = c.imageURL(id, "Logo", d.ParentLogoImageTag, "maxWidth=800&quality=90")
		}
	}
	for _, st := range d.Studios {
		if n := strings.TrimSpace(st.Name); n != "" {
			det.Network = n
			break
		}
	}
	if d.Type == "Series" {
		det.SeasonCount = max(d.ChildCount, 0)
		if d.Status == "Ended" {
			if t := parseTime(d.EndDate); !t.IsZero() {
				det.EndYear = t.Year()
			}
		}
	}
	for _, t := range d.RemoteTrailers {
		if t.URL != "" {
			det.Trailer = t.URL
			break
		}
	}

	if d.UserData != nil {
		det.Resume = fromTicks(d.UserData.PlaybackPositionTicks)
		det.Played = d.UserData.Played
		det.Favorite = d.UserData.IsFavorite
	}
	return det
}

// imageURL is an image's URL on the server, without the key: Jellyfin
// serves images to anyone, and Reeltinee's server is what fetches them. The
// tag makes the URL change when the image does. Sizes carry quality=80:
// Jellyfin's default made a 400x600 poster 185 kB, three times as much.
func (c *client) imageURL(itemID, imageType, tag, size string) string {
	if tag == "" || itemID == "" {
		return ""
	}
	return c.base + "/Items/" + url.PathEscape(itemID) + "/Images/" + imageType + "?tag=" + url.QueryEscape(tag) + "&" + size
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	// Some servers omit the zone; their times are UTC.
	if t, err := time.Parse("2006-01-02T15:04:05.999999999", s); err == nil {
		return t
	}
	return time.Time{}
}

// container turns a MediaSourceInfo container ("mkv", or a list such as
// "mov,mp4,m4a") into one lowercase name.
func container(s string) string {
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
