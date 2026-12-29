// Package plex is the Plex Media Server source: movie and TV libraries read
// with the server owner's token.
//
// Plex gives each Plex Home or managed user their own token only through
// plex.tv (the account service), not through the server, so Reeltinee doesn't
// map Reeltinee users to Plex users. The source is source.Shared: every request
// is made as the owner, every Reeltinee user who may see the source sees the
// owner's libraries, and watch state (resume points, played marks,
// favorites) is Reeltinee's own, kept in its watch store as for IPTV sources.
// Nothing is written back to Plex: no scrobble, no timeline, no rating, so
// one Reeltinee user's viewing never marks the owner's (or anyone's) Plex items
// watched. The source is still a source.Library, so its films and series
// win over IPTV copies.
//
// The token travels only in the X-Plex-Token request header (API requests,
// Stream.Header and ImageHeader), never in a URL, an error or a log, and
// never in an image URL: those are stored in the index and sealed into
// image refs, and the image route asks ImageHeader for the token when it
// fetches one.
//
// Playback reads the original file (Media/Part key) through Reeltinee's relay;
// Plex's own transcoder is not used, as Reeltinee remuxes and transcodes
// itself. Images do go through Plex's photo transcoder, which scales a
// poster down to the size Reeltinee shows.
package plex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Kind is the adapter's name in the sources table.
const Kind = "plex"

func init() {
	source.Register(Kind, func(c source.Config) (source.Source, error) { return New(c) })
}

// Settings is the source's JSON in the sources table.
type Settings struct {
	// URL is the server's base URL, e.g. http://plex.local:32400.
	URL string `json:"url"`
	// Token is the server owner's X-Plex-Token.
	Token string `json:"token"`
}

// Validate checks the settings and returns them cleaned up.
func (s Settings) Validate() (Settings, error) {
	s.URL = strings.TrimRight(strings.TrimSpace(s.URL), "/")
	s.Token = strings.TrimSpace(s.Token)
	if s.URL == "" {
		return s, errors.New("plex: url is required")
	}
	u, err := url.Parse(s.URL)
	if err != nil {
		return s, errors.New("plex: url is not a URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return s, errors.New("plex: url must be http or https")
	}
	if u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return s, errors.New("plex: url must be a base URL: scheme, host, port and optional path only")
	}
	if s.Token == "" {
		return s, errors.New("plex: token is required")
	}
	// The token goes in a header: printable ASCII, no spaces.
	for _, r := range s.Token {
		if r <= ' ' || r == 0x7f || r > 0x7e {
			return s, errors.New("plex: token has characters a token can't have")
		}
	}
	return s, nil
}

// Source is a configured Plex Media Server.
type Source struct {
	id string
	c  *client
}

var (
	_ source.Lister          = (*Source)(nil)
	_ source.Detailer        = (*Source)(nil)
	_ source.SeriesReader    = (*Source)(nil)
	_ source.Player          = (*Source)(nil)
	_ source.Library         = (*Source)(nil)
	_ source.Segmenter       = (*Source)(nil)
	_ source.ImageAuthorizer = (*Source)(nil)
	_ source.Recommender     = (*Source)(nil)
)

// New builds a Plex source from its configuration.
func New(cfg source.Config) (*Source, error) {
	var s Settings
	dec := json.NewDecoder(strings.NewReader(string(cfg.Settings)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		// The decoder's message can quote the input, which holds the token.
		return nil, errors.New(`plex: settings are not {"url": ..., "token": ...}`)
	}
	s, err := s.Validate()
	if err != nil {
		return nil, err
	}
	hc := cfg.HTTP
	if hc == nil {
		hc = source.DefaultHTTPClient()
	}
	base, _ := url.Parse(s.URL)
	return &Source{id: cfg.ID, c: &client{
		base:     s.URL,
		baseURL:  base,
		token:    s.Token,
		clientID: clientID(cfg.ID, s.URL),
		version:  clientVersion(),
		http:     hc,
	}}, nil
}

// clientID is stable per source, so the server's device list shows one
// Reeltinee entry per source rather than one per restart.
func clientID(sourceID, base string) string {
	seed := sourceID
	if seed == "" {
		seed = base
	}
	// The name before the rename: the source knows this device by this ID.
	sum := sha256.Sum256([]byte("klieg-source:" + seed))
	return "klieg-" + hex.EncodeToString(sum[:8])
}

// clientVersion is Reeltinee's module version when built from a tag, else "dev".
func clientVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		v := strings.TrimPrefix(bi.Main.Version, "v")
		if v != "" && strings.Trim(v, "0123456789.") == "" {
			return v
		}
	}
	return "dev"
}

func (s *Source) ID() string                { return s.id }
func (s *Source) Kind() string              { return Kind }
func (s *Source) Identity() source.Identity { return source.Shared }
func (s *Source) Library() bool             { return true }
func (s *Source) Capabilities() []source.Capability {
	return []source.Capability{source.Movies, source.Series, source.Play}
}

// List returns the server's movie and show libraries as categories and
// their movies and shows as items.
func (s *Source) List(ctx context.Context, _ source.Viewer, want []source.ItemKind) (source.Catalog, error) {
	var secs container
	if err := s.c.get(ctx, "/library/sections", nil, &secs); err != nil {
		return source.Catalog{}, err
	}
	var cat source.Catalog
	for _, d := range secs.MediaContainer.Directory {
		var kind source.ItemKind
		var typ string
		switch d.Type {
		case "movie":
			kind, typ = source.KindMovie, "1"
		case "show":
			kind, typ = source.KindSeries, "2"
		default:
			continue // music, photos
		}
		if !slices.Contains(want, kind) || !validKey(d.Key) {
			continue
		}
		items, err := s.c.paged(ctx, "/library/sections/"+d.Key+"/all", url.Values{"type": {typ}, "includeGuids": {"1"}})
		if err != nil {
			return source.Catalog{}, err
		}
		cat.Categories = append(cat.Categories, source.Category{ID: d.Key, Kind: kind, Name: d.Title})
		for _, m := range items {
			if kinds[m.Type] == kind && validKey(m.RatingKey) {
				cat.Items = append(cat.Items, s.c.mapItem(m, d.Key))
			}
		}
	}
	return cat, nil
}

// metadata reads one item, with q added to the request.
func (s *Source) metadata(ctx context.Context, itemID string, q url.Values) (metadata, error) {
	return s.metadataOf(ctx, itemID, q, false)
}

// metadataOf is metadata, also taking a trailer clip when clips says so.
func (s *Source) metadataOf(ctx context.Context, itemID string, q url.Values, clips bool) (metadata, error) {
	if !validKey(itemID) {
		return metadata{}, fmt.Errorf("plex: item %q: %w", truncate(itemID, 64), source.ErrNotFound)
	}
	var res container
	if err := s.c.get(ctx, "/library/metadata/"+itemID, q, &res); err != nil {
		return metadata{}, err
	}
	for _, m := range res.MediaContainer.Metadata {
		if m.RatingKey != itemID {
			continue
		}
		if clips && m.Type == "clip" {
			return m, nil
		}
		if _, ok := kinds[m.Type]; !ok {
			// A track, a photo, a clip: not something Reeltinee shows.
			return metadata{}, fmt.Errorf("plex: item is a %s: %w", truncate(m.Type, 32), source.ErrNotFound)
		}
		return m, nil
	}
	return metadata{}, fmt.Errorf("plex: item not in response: %w", source.ErrNotFound)
}

// markerKinds maps the marker types a player offers to skip; commercial
// is left out.
var markerKinds = map[string]source.SegmentKind{
	"intro":   source.SegmentIntro,
	"credits": source.SegmentCredits,
}

// Segments says where the item's intro and credits are, from the markers
// Plex's analysis found. An item with none, or one Plex doesn't know, has
// none and no error.
func (s *Source) Segments(ctx context.Context, _ source.Viewer, itemID string) ([]source.Segment, error) {
	m, err := s.metadata(ctx, itemID, url.Values{"includeMarkers": {"1"}})
	if errors.Is(err, source.ErrNotFound) {
		// As for an item it doesn't know: nothing to skip.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []source.Segment
	for _, mk := range m.Marker {
		k, ok := markerKinds[mk.Type]
		if !ok || mk.StartTimeOffset < 0 || mk.EndTimeOffset <= mk.StartTimeOffset {
			continue
		}
		out = append(out, source.Segment{Kind: k, Start: ms(mk.StartTimeOffset), End: ms(mk.EndTimeOffset)})
	}
	return out, nil
}

// Detail describes a movie, show, season or episode.
func (s *Source) Detail(ctx context.Context, v source.Viewer, itemID string) (source.Detail, error) {
	m, err := s.metadata(ctx, itemID, url.Values{"includeGuids": {"1"}, "includeExtras": {"1"}})
	if err != nil {
		return source.Detail{}, err
	}
	det := s.c.mapDetail(m)
	if m.Type == "show" {
		// childCount counts specials too; the season list says which are
		// numbered. A nicety: without it the count stands.
		if seasons, err := s.Seasons(ctx, v, itemID); err == nil {
			det.SeasonCount = source.NumberedSeasons(seasons)
		}
	}
	return det, nil
}

// Similar lists the movies or shows Plex finds like itemID: GET
// /library/metadata/{id}/similar, as Plex's API documents it (untested
// against a real server). Plex reads it from the item's own section, so
// every answer is something the index lists too.
func (s *Source) Similar(ctx context.Context, _ source.Viewer, itemID string, limit int) ([]source.Item, error) {
	if limit <= 0 {
		return nil, nil
	}
	if !validKey(itemID) {
		return nil, fmt.Errorf("plex: item %q: %w", truncate(itemID, 64), source.ErrNotFound)
	}
	var res container
	q := url.Values{"count": {strconv.Itoa(limit)}, "includeGuids": {"1"}}
	if err := s.c.get(ctx, "/library/metadata/"+itemID+"/similar", q, &res); err != nil {
		return nil, err
	}
	out := []source.Item{}
	for _, m := range res.MediaContainer.Metadata {
		if k := kinds[m.Type]; (k != source.KindMovie && k != source.KindSeries) || !validKey(m.RatingKey) || m.RatingKey == itemID {
			continue
		}
		out = append(out, s.c.mapItem(m, ""))
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

// children lists an item's children of one type that belong where they
// were asked for: keep says so from their parent keys. Plex answers a
// container path as given, so a season of another show would list that
// show's episodes; they are dropped here.
func (s *Source) children(ctx context.Context, path, typ string, keep func(metadata) bool) ([]source.Item, error) {
	items, err := s.c.paged(ctx, path, url.Values{"includeGuids": {"1"}})
	if err != nil {
		return nil, err
	}
	out := []source.Item{}
	for _, m := range items {
		if m.Type == typ && validKey(m.RatingKey) && keep(m) {
			out = append(out, s.c.mapItem(m, ""))
		}
	}
	return out, nil
}

// under reports whether key, a parent key Plex gave, is want or absent.
func under(key, want string) bool { return key == "" || key == want }

// Seasons lists a show's seasons.
func (s *Source) Seasons(ctx context.Context, _ source.Viewer, seriesID string) ([]source.Item, error) {
	if !validKey(seriesID) {
		return nil, fmt.Errorf("plex: item %q: %w", truncate(seriesID, 64), source.ErrNotFound)
	}
	return s.children(ctx, "/library/metadata/"+seriesID+"/children", "season",
		func(m metadata) bool { return under(m.ParentRatingKey, seriesID) })
}

// Episodes lists a season's episodes, or every episode of the show when
// seasonID is empty.
func (s *Source) Episodes(ctx context.Context, _ source.Viewer, seriesID, seasonID string) ([]source.Item, error) {
	if !validKey(seriesID) {
		return nil, fmt.Errorf("plex: item %q: %w", truncate(seriesID, 64), source.ErrNotFound)
	}
	path := "/library/metadata/" + seriesID + "/allLeaves"
	if seasonID != "" {
		if !validKey(seasonID) {
			return nil, fmt.Errorf("plex: item %q: %w", truncate(seasonID, 64), source.ErrNotFound)
		}
		path = "/library/metadata/" + seasonID + "/children"
	}
	return s.children(ctx, path, "episode", func(m metadata) bool {
		return under(m.GrandparentRatingKey, seriesID) && (seasonID == "" || under(m.ParentRatingKey, seasonID))
	})
}

// Open returns the item's original file: its first media's first part,
// read with the token in a header. Plex's transcoder is not used.
func (s *Source) Open(ctx context.Context, v source.Viewer, itemID string) (source.Stream, error) {
	return s.OpenVersion(ctx, v, itemID, "")
}

// playable reads a movie's, an episode's or a trailer extra's metadata.
func (s *Source) playable(ctx context.Context, itemID string) (metadata, error) {
	m, err := s.metadataOf(ctx, itemID, url.Values{"includeGuids": {"1"}}, true)
	if err != nil {
		return m, err
	}
	if m.Type == "clip" && m.ExtraType != trailerExtra && !strings.EqualFold(m.Subtype, "trailer") {
		return m, fmt.Errorf("plex: a clip that isn't a trailer can't be played: %w", source.ErrNotFound)
	}
	if m.Type != "movie" && m.Type != "episode" && m.Type != "clip" {
		return m, fmt.Errorf("plex: a %s can't be played: %w", m.Type, source.ErrNotFound)
	}
	return m, nil
}

// Versions lists the item's Media (Plex's versions: the files of a movie
// with several), with the streams of each one's first part.
func (s *Source) Versions(ctx context.Context, _ source.Viewer, itemID string) ([]source.Version, error) {
	m, err := s.playable(ctx, itemID)
	if err != nil {
		return nil, err
	}
	var out []source.Version
	for i, md := range m.Media {
		if len(md.Part) == 0 || !validPartKey(md.Part[0].Key) {
			continue
		}
		out = append(out, md.version(i, m.Duration))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("plex: item has no playable file: %w", source.ErrNotFound)
	}
	return out, nil
}

// OpenVersion opens the first part of the Media versionID ("" for the
// first Media with a playable file) as Open does.
func (s *Source) OpenVersion(ctx context.Context, _ source.Viewer, itemID, versionID string) (source.Stream, error) {
	m, err := s.playable(ctx, itemID)
	if err != nil {
		return source.Stream{}, err
	}
	for i, md := range m.Media {
		if versionID != "" && md.versionID(i) != versionID {
			continue
		}
		for _, p := range md.Part {
			if !validPartKey(p.Key) {
				continue
			}
			h := http.Header{}
			s.c.setAuth(h)
			return source.Stream{
				URL:       s.c.base + p.Key,
				Header:    h,
				Container: containerName(firstNonEmpty(p.Container, md.Container)),
				Duration:  ms(firstNonZero(md.Duration, p.Duration, m.Duration)),
				DirectOK:  false, // the file needs the token
			}, nil
		}
		if versionID != "" {
			break
		}
	}
	if versionID != "" {
		return source.Stream{}, fmt.Errorf("plex: no playable version %q: %w", truncate(versionID, 64), source.ErrNotFound)
	}
	return source.Stream{}, fmt.Errorf("plex: item has no playable file: %w", source.ErrNotFound)
}

// ImageHeader gives the token for an image on this server (an image URL
// this source named), and nothing for any other URL.
func (s *Source) ImageHeader(raw string) http.Header {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || !s.c.onServer(u) {
		return nil
	}
	h := http.Header{}
	s.c.setAuth(h)
	return h
}

// ImageWidth asks Plex's photo transcoder for an image of this server at
// most width pixels wide, its height scaled to match so the picture keeps
// its shape (imageURL asks for both, and minSize fills the box).
func (s *Source) ImageWidth(raw string, width int) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || !s.c.onServer(u) || !strings.HasSuffix(u.Path, "/photo/:/transcode") {
		return raw
	}
	q := u.Query()
	w, errW := strconv.Atoi(q.Get("width"))
	h, errH := strconv.Atoi(q.Get("height"))
	if errW != nil || errH != nil || w <= width || width <= 0 {
		return raw
	}
	q.Set("width", strconv.Itoa(width))
	q.Set("height", strconv.Itoa(max(1, h*width/w)))
	u.RawQuery = q.Encode()
	return u.String()
}
