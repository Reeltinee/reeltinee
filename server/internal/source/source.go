// Package source is the contract between Reeltinee and the places its video
// comes from: IPTV providers (Xtream, M3U, HDHomeRun), media servers
// (Jellyfin, Emby, Plex) and Stremio addons (AIOStreams).
//
// An adapter implements Source and, for each capability it declares, the
// matching interface below. The core asks only for what was declared.
package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Capability is something a source can do.
type Capability string

const (
	Live      Capability = "live"      // channels; Lister.Channels, Player.Open
	Guide     Capability = "guide"     // GuideReader
	Catchup   Capability = "catchup"   // CatchupPlayer
	Movies    Capability = "movies"    // Lister.Movies, Detailer
	Series    Capability = "series"    // Lister.Series, Detailer, SeriesReader
	Play      Capability = "play"      // Player
	Progress  Capability = "progress"  // ProgressTracker
	Favorites Capability = "favorites" // FavoriteTracker
)

// Identity says whose account a source is read as.
type Identity int

const (
	// Shared: one set of credentials for everyone. Reeltinee keeps watch state.
	Shared Identity = iota
	// PerUser: each Reeltinee user is their own account on the source, whose
	// permissions apply; watch state goes back to the source.
	PerUser
)

// Source is a configured source.
type Source interface {
	// ID is the source's ID in Reeltinee's database.
	ID() string
	// Kind is the adapter, e.g. "xtream" or "jellyfin".
	Kind() string
	Identity() Identity
	Capabilities() []Capability
}

// Has reports whether s declares c.
func Has(s Source, c Capability) bool { return slices.Contains(s.Capabilities(), c) }

// Viewer is who a request is made for. For a PerUser source Account is
// their account on it (from source_accounts); an adapter must make every
// call as that account and never fall back to a wider one. For a Shared
// source Account is empty.
type Viewer struct {
	UserID  string
	Account string
}

// Kind of item.
type ItemKind string

const (
	KindChannel ItemKind = "channel"
	KindMovie   ItemKind = "movie"
	KindSeries  ItemKind = "series"
	KindSeason  ItemKind = "season"
	KindEpisode ItemKind = "episode"
)

// Item is one entry in a source's catalog, as the index stores it.
// ID is the source's own ID for it; the API wraps it in an opaque Ref.
type Item struct {
	ID       string
	Kind     ItemKind
	Title    string
	Year     int
	Category string // the source's category or library ID
	// Number is a channel number, or an episode's number in its season.
	Number float64
	// Image is the poster or logo URL as the source gives it; the server
	// fetches it (with credentials if needed), never the browser.
	Image  string
	Rating float64
	// Ratings are the item's scores at review sites, as the source knows
	// them (Jellyfin's critic rating, Plex's rating images).
	Ratings Ratings
	Genres  []string
	Added   time.Time
	// Released is when a film or series came out (or comes out), as far
	// as the source knows; zero when it doesn't. AIOStreams's metas give
	// it.
	Released    time.Time
	ProviderIDs ProviderIDs
	// ParentID is a season's series, or an episode's season.
	ParentID string
	// SeriesID, SeriesTitle and Season are an episode's series and season
	// number, when the source says (Jellyfin, Emby and AIOStreams do): so a row that
	// mixes films and episodes can name the show.
	SeriesID    string
	SeriesTitle string
	Season      float64
	// EPGID links a channel to guide programs.
	EPGID string
	// CatchupDays is how many days back a channel's archive reaches, for
	// a source that declares Catchup (0: no archive). A program that
	// started within it, and has ended, can be played with
	// CatchupPlayer.OpenCatchup.
	CatchupDays int
	// Remote is true for a film or episode whose media is not a file the
	// source holds but a stream it relays from elsewhere (a plugin's item,
	// such as Gelato's), as far as the source can tell when listing. A
	// local copy of the same title is listed before it (see
	// catalog.Access).
	Remote bool
	// ContentRating is the age rating the source gives a film or series
	// ("PG-13", "TV-MA", "DE-12"), as it writes it; empty when it gives
	// none. An episode or season without its own may be read as its
	// series' (see catalog.ContentAge for what the server makes of it).
	ContentRating string
}

// Unreleased reports whether it is yet to come out at now: its release
// date is after now, or, with no release date known, its year is after
// now's. Reeltinee keeps such titles off the rows of things to watch and
// lists them as coming soon (see ComingSoonShelf).
func Unreleased(it Item, now time.Time) bool {
	if !it.Released.IsZero() {
		return it.Released.After(now)
	}
	return it.Year > now.Year()
}

// CompareRelease orders titles soonest out first: those with a release
// date by it, then those with only a year by that, then those with
// neither (equal, so a stable sort keeps their order).
func CompareRelease(a, b Item) int {
	known := func(it Item) int {
		switch {
		case !it.Released.IsZero():
			return 0
		case it.Year > 0:
			return 1
		}
		return 2
	}
	if ka, kb := known(a), known(b); ka != kb {
		return ka - kb
	}
	if c := a.Released.Compare(b.Released); c != 0 {
		return c
	}
	return a.Year - b.Year
}

// ProviderIDs are an item's IDs at metadata providers, keyed by lowercase
// provider name: "tmdb", "imdb", "tvdb".
type ProviderIDs map[string]string

// Ratings are an item's scores at review sites; 0 is unknown. IMDb and
// TMDb are out of 10, the Rotten Tomatoes scores percentages.
type Ratings struct {
	IMDb       float64
	RTCritic   int // the Tomatometer
	RTAudience int // the Popcornmeter
	TMDb       float64
}

// IsZero reports whether no score is known.
func (r Ratings) IsZero() bool { return r == Ratings{} }

// Or returns r with each unknown score taken from o.
func (r Ratings) Or(o Ratings) Ratings {
	if r.IMDb == 0 {
		r.IMDb = o.IMDb
	}
	if r.RTCritic == 0 {
		r.RTCritic = o.RTCritic
	}
	if r.RTAudience == 0 {
		r.RTAudience = o.RTAudience
	}
	if r.TMDb == 0 {
		r.TMDb = o.TMDb
	}
	return r
}

// Trailer is a trailer file a media server holds for an item (Jellyfin's
// and Emby's local trailers, Plex's trailer extras). ID is an item ID
// the source's Player opens like any other.
type Trailer struct {
	ID       string
	Title    string
	Duration time.Duration
}

// Category is a group of items: an IPTV category or a media-server library.
type Category struct {
	ID   string
	Kind ItemKind // what it holds
	Name string
}

// Person is someone who worked on an item, as a media server lists them:
// an actor with the character they play, or a director.
type Person struct {
	Name string
	// Role is the character an actor plays, "" if unknown.
	Role string
	// Kind is "actor" or "director".
	Kind string
	// Image is a source's image URL like Backdrop, "" if none.
	Image string
}

// Detail is the full description of one item.
type Detail struct {
	Item
	Overview  string
	Directors []string
	Cast      []string
	// People are the item's cast and directors in the source's order,
	// with each one's role and photo. Cast and Directors stay for older
	// clients that read only names.
	People  []Person
	Runtime time.Duration
	// OriginalLanguage is the language the item was made in (an ISO 639
	// code), if the source knows it.
	OriginalLanguage string
	Backdrop         string
	// Logo is the title's logo artwork (a transparent wordmark), a
	// source's image URL like Backdrop; for a season or episode, its
	// series'. "" if the source has none.
	Logo string
	// Network is the network or studio that made a series or film, as
	// the source names it (Jellyfin's first Studio, Plex's studio).
	Network string
	// SeasonCount is how many seasons a series has, 0 if unknown.
	SeasonCount int
	// EndYear is the year a series ended, 0 while it runs or if unknown.
	EndYear int
	// Trailer is a link to the item's trailer on the web (a YouTube
	// URL), as the source names it.
	Trailer string
	// LocalTrailers are the trailer files the source holds for the item.
	LocalTrailers []Trailer
	// Resume, Played and Favorite are the viewer's state, for sources that
	// keep it.
	Resume   time.Duration
	Played   bool
	Favorite bool
}

// NumberedSeasons counts the seasons that have a number above zero, leaving
// out specials (season 0), which media servers count among a series'
// children.
func NumberedSeasons(seasons []Item) int {
	n := 0
	for _, s := range seasons {
		if s.Number > 0 {
			n++
		}
	}
	return n
}

// Catalog is everything a Lister returns for one viewer.
type Catalog struct {
	Categories []Category
	Items      []Item
}

// Lister lists a catalog. kinds says which of channels, movies and series
// are wanted (the indexer asks only for declared capabilities).
type Lister interface {
	List(ctx context.Context, v Viewer, kinds []ItemKind) (Catalog, error)
}

// ItemMover is a source whose item IDs changed once (a new scheme): what
// people stored under an item's old ID (favorites, recordings, lineup
// edits) belongs to its new ID. MovedItems names the scheme and maps old
// IDs to new ones from what the source lists now; the catalog moves them
// once per source and scheme, before it writes the listing.
type ItemMover interface {
	MovedItems(ctx context.Context) (scheme string, moves map[string]string, err error)
}

// Detailer describes one item as the viewer may see it. It returns
// ErrNotFound when the item doesn't exist or the viewer may not see it.
type Detailer interface {
	Detail(ctx context.Context, v Viewer, itemID string) (Detail, error)
}

// SeriesReader lists a series' seasons and a season's episodes.
type SeriesReader interface {
	Seasons(ctx context.Context, v Viewer, seriesID string) ([]Item, error)
	Episodes(ctx context.Context, v Viewer, seriesID, seasonID string) ([]Item, error)
}

// Programme is one guide entry.
type Programme struct {
	EPGID       string
	Start, Stop time.Time
	Title       string
	Subtitle    string
	Description string
	Categories  []string
	// Icon is the program's artwork from the guide (XMLTV <icon src>),
	// an absolute http(s) URL, or "" for none. It is a source's image URL
	// like Item.Image: the API hands it to clients only through its image
	// proxy.
	Icon string
	// Year is the year the guide gives (XMLTV <date>), 0 if none.
	Year int
	// Episode is true when the guide marks the program as an episode of
	// a series (an XMLTV <episode-num> or <sub-title>).
	Episode bool
	// Placeholder is true for a block the lineup made up for a channel
	// whose guide has nothing (named after the channel): it can't be
	// recorded or played from an archive, and search doesn't match it.
	Placeholder bool
}

// GuideReader returns programs overlapping [from, to).
type GuideReader interface {
	Guide(ctx context.Context, v Viewer, from, to time.Time) ([]Programme, error)
}

// Stream is where to read an item. It stays on the server: the URL and
// Header may carry credentials and are never sent to a device unless
// DirectOK says the device may read the URL itself.
type Stream struct {
	URL    string
	Header http.Header
	// Container is the format if known ("mkv", "mp4", "ts", "hls").
	Container string
	// Duration is zero for live streams or when unknown.
	Duration time.Duration
	// Live is true for channels: no seeking, no end.
	Live bool
	// Sequential is true when FFmpeg and ffprobe must read URL once from
	// its start and never seek it with another request (-seekable 0),
	// whatever its answer's Accept-Ranges and Content-Length say: a
	// catch-up archive, which a provider answers as a whole file of the
	// window asked for. A probe of a seekable one reads its end for the
	// duration and its start again, several opens that can take a second or
	// more each, and the reopen can take the
	// read the relay holds for FFmpeg.
	Sequential bool
	// DirectOK is true when a device may read URL directly (no secret in it).
	DirectOK bool
	// Remote is true when URL is the source relaying a stream it fetches
	// from somewhere else (a Jellyfin item from a plugin such as Gelato,
	// whose media is a URL on another host). Such a stream may not answer
	// range requests, and only the source's own origin may be read for it:
	// Reeltinee never plays it direct, never follows it off that origin
	// (redirect or playlist), and reads it with FFmpeg as one sequential
	// stream.
	Remote bool
	// FoundID, from StreamFinder.OpenFound, is the stream's version ID as
	// FindStreams lists it now, when the ID it was asked for is another
	// form of it (an older one): the ticket lists this one. Empty when it
	// is the same.
	FoundID string
	// VersionID is the version opened, when the source has versions and
	// knows: also of an item's only one, which is opened without naming it.
	VersionID string
	// Client, when set, is what URL (and every URL its playlist names) is
	// read through instead of the source's own client: a recording in
	// object storage, whose reads are signed (recorder.OpenRecording).
	// Such a stream is never handed to a device.
	Client *http.Client
}

// Player opens an item. The returned URL must pass CheckURL before
// anything reads it.
type Player interface {
	Open(ctx context.Context, v Viewer, itemID string) (Stream, error)
}

// Version is one of an item's media versions (a media server's media
// sources: the same film as a 2160p HEVC remux and a 1080p H.264 encode,
// say), described as the source reports it without probing. Any field
// may be empty: a plugin's version (Gelato's) often names little more
// than itself. Codec names are the source's own; the core normalizes
// them (playback.MediaFromVersion).
type Version struct {
	// ID is what OpenVersion takes: Jellyfin's mediaSourceId, Plex's
	// Media id.
	ID string
	// Name is the source's name for the version, if it has one.
	Name      string
	Container string
	// Size in bytes and Bitrate in bits per second, 0 if unknown.
	Size     int64
	Bitrate  int64
	Duration time.Duration
	// Remote is a version the source relays from another host (see
	// Stream.Remote).
	Remote bool
	// Video is the main video stream; nil if the source doesn't say.
	Video     *VersionVideo
	Audio     []VersionAudio
	Subtitles []VersionSubtitle
}

// VersionVideo is a version's video stream.
type VersionVideo struct {
	Codec   string // "h264", "hevc", "av1"...
	Profile string // "High", "Main 10"
	// Level is ten times the codec level for H.264 and HEVC (51 is 5.1);
	// 0 if unknown.
	Level    int
	PixFmt   string
	BitDepth int
	Width    int
	Height   int
	// HDR is "", "hdr10" (PQ, including HDR10+ and Dolby Vision with an
	// HDR10 base layer), "hlg", or "dovi" (Dolby Vision with no HDR10 or
	// HLG base layer). DolbyVision is set whenever Dolby Vision is
	// present.
	HDR         string
	DolbyVision bool
	Interlaced  bool
	Bitrate     int64
}

// VersionAudio is one of a version's audio streams, in stream order.
type VersionAudio struct {
	Codec      string
	Profile    string
	Channels   int
	SampleRate int
	// Language is ISO 639-2 ("eng") as the source tags it; "" if untagged.
	Language string
	Title    string
	Default  bool
	Bitrate  int64
}

// VersionSubtitle is one of a version's embedded subtitle streams, in
// stream order (external subtitle files are left out: they are not in
// the version's stream).
type VersionSubtitle struct {
	Codec    string
	Language string
	Title    string
	Forced   bool
	Default  bool
}

// Versioner is implemented by a source whose items can have several
// versions (Jellyfin's and Emby's media sources, Plex's Media). Versions
// lists them in the source's order, the one Player.Open plays first;
// OpenVersion opens one of them as Open would. OpenVersion returns
// ErrNotFound for an ID Versions doesn't list.
type Versioner interface {
	Versions(ctx context.Context, v Viewer, itemID string) ([]Version, error)
	OpenVersion(ctx context.Context, v Viewer, itemID, versionID string) (Stream, error)
}

// StreamQuery names a film or an episode by its exact IDs at metadata
// providers, for a source that finds streams of any title (StreamFinder):
// a film's IMDb or TMDB ID, or an episode's series' and its season and
// episode numbers. Titles and years are never part of it: two records of
// one title (the same name and year under two TMDB IDs) are two titles.
type StreamQuery struct {
	Kind ItemKind // KindMovie or KindEpisode
	// IMDb is an IMDb ID ("tt0113277"); TMDB a TMDB ID ("949"). The IMDb
	// ID is asked for when both are known.
	IMDb, TMDB string
	// Season and Episode are an episode's numbers (the season > 0).
	Season, Episode int
}

// Valid reports whether q names a title: a film or an episode with an
// IMDb or TMDB ID of the right form, and an episode's numbers.
func (q StreamQuery) Valid() bool {
	if q.imdb() == "" && q.tmdb() == "" {
		return false
	}
	switch q.Kind {
	case KindMovie:
		return true
	case KindEpisode:
		return q.Season > 0 && q.Episode > 0
	}
	return false
}

func (q StreamQuery) imdb() string {
	id := strings.TrimSpace(q.IMDb)
	if len(id) < 3 || len(id) > 20 || !strings.HasPrefix(id, "tt") || strings.Trim(id[2:], "0123456789") != "" {
		return ""
	}
	return id
}

func (q StreamQuery) tmdb() string {
	id := strings.TrimSpace(q.TMDB)
	if id == "" || len(id) > 20 || strings.Trim(id, "0123456789") != "" {
		return ""
	}
	return id
}

// ID is the provider and ID asked for: ("imdb", "tt0113277"), or
// ("tmdb", "949") when there is no IMDb ID; empty when q is not Valid.
func (q StreamQuery) ID() (provider, id string) {
	if !q.Valid() {
		return "", ""
	}
	if id := q.imdb(); id != "" {
		return "imdb", id
	}
	return "tmdb", q.tmdb()
}

// Key names q in a version ID: "imdb-tt0113277", "tmdb-949", an
// episode's "imdb-tt0903747-s1e2"; "" when q is not Valid. It holds
// only letters, digits and hyphens.
func (q StreamQuery) Key() string {
	p, id := q.ID()
	if p == "" {
		return ""
	}
	if q.Kind == KindEpisode {
		return fmt.Sprintf("%s-%s-s%de%d", p, id, q.Season, q.Episode)
	}
	return p + "-" + id
}

// StreamFinder is implemented by a source that finds streams of a title
// by its provider IDs rather than listing it (AIOStreams). FindStreams
// lists at most limit streams of q that Reeltinee can read, best first by the
// source's own order, as versions whose IDs OpenFound takes; Name says
// what the source says of each (its release name), and each is Remote.
// None found is no error. OpenFound opens one of them, as Player.Open
// would; it returns ErrNotFound for an ID FindStreams no longer lists.
type StreamFinder interface {
	FindStreams(ctx context.Context, v Viewer, q StreamQuery, limit int) ([]Version, error)
	OpenFound(ctx context.Context, v Viewer, q StreamQuery, versionID string) (Stream, error)
}

// SegmentKind is what a stretch of an item is.
type SegmentKind string

const (
	SegmentIntro   SegmentKind = "intro"   // the opening titles
	SegmentRecap   SegmentKind = "recap"   // "previously on"
	SegmentPreview SegmentKind = "preview" // a look at the next episode
	SegmentCredits SegmentKind = "credits" // the end credits
)

// Segment is a stretch of an item that a player can offer to skip, in
// the item's own time from its start.
type Segment struct {
	Kind       SegmentKind
	Start, End time.Duration
}

// Segmenter is implemented by a source that knows where an item's intro,
// recap or credits are (Jellyfin's media segments, Emby's chapter
// markers). An item it knows none for, or a server too old to say,
// returns none and no error; segments are a nicety, so callers ignore
// errors too.
type Segmenter interface {
	Segments(ctx context.Context, v Viewer, itemID string) ([]Segment, error)
}

// Trickplay describes the thumbnail sheets a source holds for one version
// of an item: Count thumbnails of Width by Height pixels, one every
// Interval, laid out TileWidth across and TileHeight down on each sheet,
// in order. The last sheet may hold fewer.
type Trickplay struct {
	Width, Height         int
	TileWidth, TileHeight int
	Count                 int
	Interval              time.Duration
}

// Sheets is how many sheets hold the thumbnails; 0 for a description
// that can't be used.
func (t Trickplay) Sheets() int {
	per := t.TileWidth * t.TileHeight
	if per <= 0 || t.Count <= 0 {
		return 0
	}
	return (t.Count + per - 1) / per
}

// Trickplayer is implemented by a source that makes preview thumbnails of
// a video's time line (Jellyfin 10.9+'s trickplay), for a seek bar to show.
type Trickplayer interface {
	// Trickplay describes the sheets of each of the item's versions, by
	// the version ID OpenVersion takes, at one size: a player shows a
	// small preview. A version without sheets is left out, as is an
	// item of a server that has none.
	Trickplay(ctx context.Context, v Viewer, itemID string) (map[string]Trickplay, error)
	// TrickplaySheet is the request for one sheet (counting from 0) of a
	// version, at the width Trickplay named: a JPEG. The Header carries
	// the source's credentials, which never leave the server.
	TrickplaySheet(itemID, versionID string, width, index int) (url string, h http.Header, err error)
}

// OnScreen says who is on screen when in one version of an item: People,
// and the Scenes that name them by their place in it.
type OnScreen struct {
	// Preview is a rough first result the source will replace.
	Preview bool
	People  []Person
	Scenes  []Scene
}

// Scene is a stretch of an item, from Start up to but not including End in
// the version's own time, with the people in it (indexes into
// OnScreen.People, leading roles first).
type Scene struct {
	Start, End time.Duration
	People     []int
}

// OnScreener is implemented by a source that can know who is on screen in
// a film or episode (Jellyfin with the X-Ray plugin).
type OnScreener interface {
	// OffersOnScreen is false for a source of a kind that never knows
	// (Emby, which shares Jellyfin's adapter); true promises nothing.
	OffersOnScreen() bool
	// OnScreen gives a version's scenes, by the ID OpenVersion takes, or ""
	// for the only version of an item. It returns ErrNotFound when the
	// viewer may not play the item, the version isn't one of the item's for
	// them, or the source has no result for it.
	OnScreen(ctx context.Context, v Viewer, itemID, versionID string) (OnScreen, error)
}

// ExternalSubtitle is a text subtitle a media server keeps beside a
// version's video file (a downloaded or uploaded .srt, say), which isn't
// among the streams inside the file. Index is the server's own number for
// it, what ExternalSubtitleVTT takes; it never equals an embedded stream's.
type ExternalSubtitle struct {
	Index    int
	Language string // ISO 639 code as the server has it, lowercase; may be empty
	Title    string
	Format   string // srt, ass, ssa, vtt...
	Forced   bool
	Default  bool
}

// ExternalSubtitler is implemented by a media server whose external
// subtitle files Reeltinee can serve to a player as WebVTT, as the viewer:
// versionID names a Version ("" for the first). Reeltinee reads the file
// itself, so the server's URL and key never reach a client.
type ExternalSubtitler interface {
	ExternalSubtitles(ctx context.Context, v Viewer, itemID, versionID string) ([]ExternalSubtitle, error)
	// ExternalSubtitleVTT returns the subtitle with the given index as
	// WebVTT, when the version lists it for the viewer, else ErrNotFound.
	ExternalSubtitleVTT(ctx context.Context, v Viewer, itemID, versionID string, index int) ([]byte, error)
}

// TextSubtitle is one of the subtitle streams of an item's version, inside
// the file or beside it (External), as a TextSubtitler lists it: picture
// formats (PGS, VobSub) included, so a caller can tell them apart by
// Format and leave them out. Index is the server's own number for it.
type TextSubtitle struct {
	Index    int
	Language string // ISO 639 code as the server has it, lowercase; may be empty
	Title    string
	Format   string // the codec, lowercase: subrip, ass, webvtt, mov_text, pgssub...
	Forced   bool
	Default  bool
	External bool
}

// TextSubtitleSet is what a TextSubtitler lists of an item: its first
// version's subtitle streams, and what says which to read.
type TextSubtitleSet struct {
	// VersionID names the version they belong to, what TextSubtitleVTT
	// takes.
	VersionID string
	// Remote is set when the version is media the source relays from
	// another host (see Stream.Remote). Nothing may be read from it: the
	// server would have to fetch the whole stream to find a subtitle in
	// it.
	Remote bool
	// OriginalLanguage is the item's (or, for an episode, its own when the
	// source keeps one), an ISO 639 code; "" if unknown.
	OriginalLanguage string
	Subtitles        []TextSubtitle
}

// TextSubtitler is implemented by a media server that converts an item's
// text subtitles, embedded or external, to WebVTT for Reeltinee to read
// itself (dialogue search). Both calls are made as the viewer.
// TextSubtitleVTT returns ErrNotFound for a subtitle that isn't one of
// the version's text subtitles, or a version that is Remote.
type TextSubtitler interface {
	TextSubtitles(ctx context.Context, v Viewer, itemID string) (TextSubtitleSet, error)
	TextSubtitleVTT(ctx context.Context, v Viewer, itemID, versionID string, index int) ([]byte, error)
}

// RemoteSubtitle is a subtitle a media server's subtitle provider offers
// for an item: ID is the server's own and is what DownloadSubtitle takes.
type RemoteSubtitle struct {
	ID        string
	Name      string
	Provider  string
	Format    string
	Downloads int
	// HashMatch is true when the provider matched the video file's hash,
	// the surest sign that the subtitle's timing fits this copy.
	HashMatch bool
}

// SubtitleSearcher is implemented by a media server that searches
// subtitle providers for an item and adds a chosen subtitle to it
// (Jellyfin with a provider plugin such as OpenSubtitles). Both calls are
// made as the viewer, whose permissions apply. language is an ISO 639-2
// or 639-3 code ("eng"). A server with no provider answers an empty list.
type SubtitleSearcher interface {
	SearchSubtitles(ctx context.Context, v Viewer, itemID, language string) ([]RemoteSubtitle, error)
	DownloadSubtitle(ctx context.Context, v Viewer, itemID, subtitleID string) error
}

// StreamLimiter is implemented by a source that can play only so many
// streams at once, such as a tuner with a few tuners. Reeltinee starts no
// more live sessions on it than MaxStreams; 0 means unknown (the source's
// own refusal is the limit).
type StreamLimiter interface {
	MaxStreams() int
}

// CatchupPlayer opens a past program on a channel: the stream begins at
// start and lasts length, is finite (Live false) and plays from its
// beginning. It returns ErrNotFound when start isn't in the channel's
// archive.
type CatchupPlayer interface {
	OpenCatchup(ctx context.Context, v Viewer, channelID string, start time.Time, length time.Duration) (Stream, error)
}

// Searcher is implemented by a source that can search its own catalog
// live, as the viewer. Its results can include items the index doesn't
// hold (a plugin's, such as Gelato's, that exist only in the source's
// search); Reeltinee merges them with the index's matches. Each Item must be
// one the source's Detailer and Player accept. Search should return
// quickly: the caller bounds it with a short deadline.
type Searcher interface {
	Search(ctx context.Context, v Viewer, query string, limit int) ([]Item, error)
}

// Shelf is a ranked list of films or series a source offers for Home, such
// as a "Trending movies" catalog. ID is stable across calls and unique
// among the source's shelves; Items are best first, each one the source's
// Detailer and Player accept, and may be items the index doesn't hold.
type Shelf struct {
	ID, Title string
	Kind      ItemKind
	Items     []Item
}

// ComingSoonShelf is the ID of the shelf of titles yet to come out
// (source.Unreleased), soonest first, which a Sheller lists after its
// others instead of in them. The API gathers every source's into one
// "coming_soon" row.
const ComingSoonShelf = "coming_soon"

// Sheller is a source that offers Home shelves, best first, each up to
// limit items (AIOStreams's trending catalogs). As with Searcher, the
// caller bounds it with a short deadline.
type Sheller interface {
	Shelves(ctx context.Context, v Viewer, limit int) ([]Shelf, error)
}

// Discovery is what a Discoverer is asked for: films or series (Kind),
// preferably of Genre, or from Year, when set. Genre and Year are only
// hints for choosing what to read: the caller filters what comes back
// itself (by years, genres and rating, say).
type Discovery struct {
	Kind  ItemKind
	Genre string
	Year  int
}

// Discoverer is a source that can offer titles it isn't indexed for, to
// fill a themed row on Home (AIOStreams's catalogs, read by genre). It
// returns up to limit items, best first, each one the source's Detailer
// and Player accept. As with Sheller, the caller bounds it with a short
// deadline.
type Discoverer interface {
	Discover(ctx context.Context, v Viewer, q Discovery, limit int) ([]Item, error)
}

// SameGenre reports whether a and b name the same genre: alike but for
// case, or one of the few names sources spell differently ("Sci-Fi" and
// "Science Fiction").
func SameGenre(a, b string) bool {
	return genreKey(a) == genreKey(b)
}

func genreKey(g string) string {
	g = strings.ToLower(strings.TrimSpace(g))
	switch g {
	case "sci-fi", "scifi", "sci fi":
		return "science fiction"
	}
	return g
}

// Position is a viewer's place in an item.
type Position struct {
	WatchedAt time.Time // original offline play time, zero for an online report
	At        time.Duration
	Duration  time.Duration
	Played    bool
	// Idle, in a position reported (ProgressTracker.ReportProgress), is
	// a play whose place hasn't moved since its last write: a paused
	// player still reporting. A source that orders the viewer's resume
	// list by when each item was last played leaves the item's time as
	// it is, so a paused tab doesn't keep moving its item ahead of one
	// watched since.
	Idle bool
}

// ProgressTracker reads and records watch state at the source.
type ProgressTracker interface {
	Progress(ctx context.Context, v Viewer, itemID string) (Position, error)
	ReportProgress(ctx context.Context, v Viewer, itemID string, p Position) error
}

// Unplayer is implemented by a ProgressTracker that can also clear an
// item's played mark. A tracker without it can mark an item played but
// not unplayed.
type Unplayer interface {
	MarkUnplayed(ctx context.Context, v Viewer, itemID string) error
}

// Resume is an item the viewer is partway through at the source.
// LastPlayed is when they last played it; zero if the source doesn't say.
type Resume struct {
	ItemID     string
	Position   Position
	LastPlayed time.Time
}

// Resumer is implemented by a ProgressTracker that can list the items the
// viewer is partway through, newest first, up to limit.
type Resumer interface {
	Resuming(ctx context.Context, v Viewer, limit int) ([]Resume, error)
}

// Played is an item the viewer played at the source, finished or not.
// SeriesID is an episode's series, if the source says; LastPlayed is when
// they last played it, zero if the source doesn't say.
type Played struct {
	ItemID     string
	SeriesID   string
	LastPlayed time.Time
}

// History is implemented by a ProgressTracker that can list the films and
// episodes the viewer played most recently, finished or partway, newest
// first, up to limit.
type History interface {
	RecentlyPlayed(ctx context.Context, v Viewer, limit int) ([]Played, error)
}

// Recommender is implemented by a source that can suggest films or series
// like one of its own (Jellyfin's and Emby's /Items/{id}/Similar, Plex's
// /library/metadata/{id}/similar), as the viewer may see them, best first,
// up to limit. Only films and series are returned. As with Searcher, a
// suggestion may be an item the index doesn't hold (a plugin's, such as
// Gelato's stand-ins for titles the server doesn't have), which the
// source's Detailer and Player accept. It returns ErrNotFound when the
// item doesn't exist or the viewer may not see it.
type Recommender interface {
	Similar(ctx context.Context, v Viewer, itemID string, limit int) ([]Item, error)
}

// PeerAware is implemented by a source whose listings depend on which
// other kinds of source the server has: Jellyfin's leaves out Gelato's
// stubs only when the server also reads AIOStreams directly. The server
// calls SetPeerKinds with the kinds of every enabled source that built
// (the source's own included) each time it loads its sources, before a
// newly built source is used. Until then the source assumes no peers.
type PeerAware interface {
	SetPeerKinds(kinds []string)
}

// WatchedLister is implemented by a ProgressTracker that can list the
// films and series the viewer has played (a series: every episode of
// it), by ID, as the viewer's own watch state at the source.
type WatchedLister interface {
	WatchedItems(ctx context.Context, v Viewer) ([]string, error)
}

// NextUp is the next episode to watch of a series the viewer has been
// watching: Item is the episode, Season its season's number, and Aired
// when it first aired, zero if unknown.
type NextUp struct {
	Item        Item
	SeriesID    string
	SeriesTitle string
	Season      float64
	Aired       time.Time
}

// NextUpper is implemented by a ProgressTracker that knows the next
// unwatched episode of each series the viewer has played episodes of
// (Jellyfin's and Emby's /Shows/NextUp), the series played most recently
// first, leaving out episodes the viewer is partway through, up to limit.
type NextUpper interface {
	NextUp(ctx context.Context, v Viewer, limit int) ([]NextUp, error)
}

// Collection is a group of films or series a source keeps together, such
// as a franchise (Jellyfin's and Emby's collections, BoxSets). Image is
// its own poster, if it has one; Items are the films and series in it as
// the viewer may see them, in the source's order (Remote marks one whose
// media the source relays from elsewhere rather than holds). Backdrop is
// wide artwork for the collection page's hero band: its own, or else the
// first of its items' that has one, BackdropItem naming that item (empty
// for its own), so a list cut for a kids profile can drop it with the
// item. Overview is its description, if the source keeps one.
type Collection struct {
	ID           string
	Title        string
	Image        string
	Backdrop     string
	BackdropItem string
	Overview     string
	Items        []Item
	// StreamNow marks a collection kept as one of the Library's "Stream
	// now" shelves rather than an ordinary collection: one per source of
	// a streamed catalog such as Discover ("Popular on Netflix"), which
	// the media server tags StreamNowTag.
	StreamNow bool
}

// StreamNowTag is the media server tag (on a Jellyfin BoxSet) that marks a
// collection as a "Stream now" shelf (Collection.StreamNow).
const StreamNowTag = "reeltinee-stream-now"

// Collectioner is implemented by a source that keeps collections, listed
// as the viewer may see them.
type Collectioner interface {
	Collections(ctx context.Context, v Viewer) ([]Collection, error)
}

// FavoriteTracker reads and sets the source's own favorites.
type FavoriteTracker interface {
	Favorites(ctx context.Context, v Viewer) ([]string, error)
	SetFavorite(ctx context.Context, v Viewer, itemID string, favorite bool) error
}

// Library is implemented by a Shared source that is a media server's own
// library rather than IPTV (Plex, read as its owner). Its films and series
// win over IPTV copies as a per-user source's do, and it is re-indexed as
// often. Per-user sources are libraries without saying so; see IsLibrary.
type Library interface {
	Library() bool
}

// IsLibrary reports whether s is a media-server library: a PerUser source,
// or one whose Library method says so.
func IsLibrary(s Source) bool {
	if s.Identity() == PerUser {
		return true
	}
	l, ok := s.(Library)
	return ok && l.Library()
}

// ImageAuthorizer is implemented by a source whose images need its
// credentials (Plex). ImageHeader returns the headers to fetch raw with, an
// image URL the source named in an Item or Detail, or nil when raw is not
// on the source's own server. The server sends them on the first request
// only, and keeps them across a redirect only within the same origin.
type ImageAuthorizer interface {
	ImageHeader(raw string) http.Header
}

// ImageSizer is implemented by a source whose server scales its images
// (Jellyfin's and Emby's maxWidth, Plex's photo transcoder), so a client
// showing a poster 160 pixels wide needn't fetch and decode a 400 pixel
// one. ImageWidth returns raw, an image URL the source named in an Item or
// Detail, asking for it at most width pixels wide; raw itself when the
// image already is no wider or raw isn't on the source's own server.
type ImageSizer interface {
	ImageWidth(raw string, width int) string
}

// SubjectLinker is implemented by a PerUser source that can say which of
// its accounts an OIDC identity (issuer and subject) is linked to, such as
// Jellyfin through its SSO plugin. A sign-in with no account on the source
// is given that one. ErrNotFound means none: no link,
// not set up for that issuer, or a server that can't say.
type SubjectLinker interface {
	LinkedAccount(ctx context.Context, issuer, subject string) (string, error)
}

// Errors adapters return; wrap them with detail (fmt.Errorf("...: %w", ErrNotFound)).
var (
	// ErrNotFound: no such item, or the viewer may not see it. The API
	// never distinguishes the two.
	ErrNotFound = errors.New("not found")
	// ErrUnavailable: the source couldn't be reached or failed; try later.
	ErrUnavailable = errors.New("source unavailable")
	// ErrNoAccount: a PerUser source has no account for this viewer.
	ErrNoAccount = errors.New("no account on this source")
	// ErrPartial comes with results: they are good, but some are missing
	// (one of the source's catalogs failed), so they aren't kept as the
	// whole answer and the response says it is incomplete.
	ErrPartial = errors.New("some of the source's results are missing")
)

// Config is what a factory gets to build a source.
type Config struct {
	ID   string
	Name string
	// Settings is the adapter's own JSON from the sources table.
	Settings json.RawMessage
	// HTTP is the client to use for every request, so timeouts, the user
	// agent and tests are controlled in one place.
	HTTP *http.Client
	// URLPolicy is what CheckURL enforces on URLs the adapter fetches on
	// the source's say-so (a guide URL named inside a playlist, say).
	URLPolicy URLPolicy
}

// Factory builds a source of one kind from its configuration.
type Factory func(Config) (Source, error)

var (
	mu        sync.RWMutex
	factories = map[string]Factory{}
)

// Register makes an adapter available under kind. Adapters call it from init.
func Register(kind string, f Factory) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := factories[kind]; dup {
		panic("source: " + kind + " registered twice")
	}
	factories[kind] = f
}

// New builds a configured source.
func New(kind string, c Config) (Source, error) {
	mu.RLock()
	f, ok := factories[kind]
	mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown source kind %q", kind)
	}
	if c.HTTP == nil {
		c.HTTP = DefaultHTTPClient()
	}
	return f(c)
}

// Kinds lists the registered adapters.
func Kinds() []string {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]string, 0, len(factories))
	for k := range factories {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// DefaultHTTPClient is the client adapters get when none is configured.
// It has no overall timeout because streams are long; callers bound each
// request with a context.
func DefaultHTTPClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 30 * time.Second
	return &http.Client{Transport: t}
}

// Endpointer is a source with endpoint URLs its settings don't hold, such
// as one read from an environment variable or a device's stream port. They
// count, like the URLs in its settings, when the server decides which
// private addresses and ports the source may reach (only those its URLs
// point at). Endpoints may return nothing while the URL isn't known yet.
type Endpointer interface {
	Endpoints() []string
}
