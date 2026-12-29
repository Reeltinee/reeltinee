// Package jellyfin is the Jellyfin and Emby sources: movies and series read
// as each Reeltinee user's own user on the server.
//
// Reeltinee holds one API key per source and, per Reeltinee user, a Jellyfin user
// ID (source.Viewer.Account, from source_accounts). Every request carries
// that user ID, so Jellyfin applies the user's own library access, parental
// limits, resume points and played state. Nothing is read library-wide
// under the key: a viewer without an account gets source.ErrNoAccount
// before any request is made.
//
// The key travels only in the Authorization header (requests and
// Stream.Header), never in a URL, an error or a log.
//
// Items from plugins such as Gelato look like ordinary items and play
// through Jellyfin like any other, though their media is a URL elsewhere
// that only Jellyfin reads; see Open. Such plugins also answer the
// server's search, which Search runs live.
//
// Most of the work is in an unexported client parametrized by a flavor, so
// the Emby source (emby.go) reuses it; see flavor for the differences.
package jellyfin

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
	"sync/atomic"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Kind is the adapter's name in the sources table.
const Kind = "jellyfin"

func init() {
	source.Register(Kind, func(c source.Config) (source.Source, error) { return New(c) })
}

// Settings is the source's JSON in the sources table.
type Settings struct {
	// URL is the server's base URL, e.g. http://jellyfin.lan:8096.
	URL string `json:"url"`
	// APIKey is a Jellyfin API key (Dashboard, API Keys), or an Emby one
	// (Dashboard, Advanced, Security).
	APIKey string `json:"api_key"`
	// SSOProvider and SSOIssuer, both or neither (Jellyfin only): the SSO
	// plugin's OpenID provider name and the issuer it signs people in
	// with, Reeltinee's own OIDC issuer. With them, an OIDC sign-in by
	// someone with no account here is given the Jellyfin user the plugin
	// links to their subject (sso.go). The key must be
	// an administrator's.
	SSOProvider string `json:"sso_provider,omitempty"`
	SSOIssuer   string `json:"sso_issuer,omitempty"`
}

// Validate checks Jellyfin settings and returns them cleaned up.
func (s Settings) Validate() (Settings, error) { return s.validate(Kind) }

// validate checks the settings of a source of the given kind.
func (s Settings) validate(kind string) (Settings, error) {
	s.URL = strings.TrimRight(strings.TrimSpace(s.URL), "/")
	s.APIKey = strings.TrimSpace(s.APIKey)
	if s.URL == "" {
		return s, errors.New(kind + ": url is required")
	}
	u, err := url.Parse(s.URL)
	if err != nil {
		return s, errors.New(kind + ": url is not a URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return s, errors.New(kind + ": url must be http or https")
	}
	if u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return s, errors.New(kind + ": url must be a base URL: scheme, host, port and optional path only")
	}
	if s.APIKey == "" {
		return s, errors.New(kind + ": api_key is required")
	}
	s.SSOProvider = strings.TrimSpace(s.SSOProvider)
	s.SSOIssuer = strings.TrimSpace(s.SSOIssuer)
	if err := s.validateSSO(kind); err != nil {
		return s, err
	}
	// The key goes inside a quoted header parameter.
	for _, r := range s.APIKey {
		if r <= ' ' || r == '"' || r == '\\' || r == 0x7f || r > 0x7e {
			return s, errors.New(kind + ": api_key has characters an API key can't have")
		}
	}
	return s, nil
}

// Source is a configured Jellyfin or Emby server.
type Source struct {
	id string
	c  *client
	// sso is the SSO plugin's provider and issuer; empty when not set.
	sso ssoLink
	// dropStubs is set while the server has an AIOStreams source (see
	// SetPeerKinds and stub).
	dropStubs atomic.Bool
}

// aiostreamsKind is the AIOStreams adapter's kind (aiostreams.Kind).
const aiostreamsKind = "aiostreams"

// SetPeerKinds notes whether the server reads AIOStreams directly. Only
// then are Gelato's stubs left out: they repeat that source's titles (and
// a search's saved stubs would fill Recently added). Without an
// AIOStreams source they are the only way to those titles, so they stay.
func (s *Source) SetPeerKinds(kinds []string) {
	s.dropStubs.Store(slices.Contains(kinds, aiostreamsKind))
}

// stub reports whether d is a Gelato stub to leave out of a listing, a
// search, Similar or a collection: one only while the server has an
// AIOStreams source (see SetPeerKinds).
func (s *Source) stub(d itemDTO) bool {
	return s.dropStubs.Load() && gelato(d)
}

var (
	_ source.Lister          = (*Source)(nil)
	_ source.Detailer        = (*Source)(nil)
	_ source.SeriesReader    = (*Source)(nil)
	_ source.Player          = (*Source)(nil)
	_ source.ProgressTracker = (*Source)(nil)
	_ source.Unplayer        = (*Source)(nil)
	_ source.Resumer         = (*Source)(nil)
	_ source.FavoriteTracker = (*Source)(nil)
	_ source.Searcher        = (*Source)(nil)
	_ source.History         = (*Source)(nil)
	_ source.Recommender     = (*Source)(nil)
	_ source.WatchedLister   = (*Source)(nil)
	_ source.NextUpper       = (*Source)(nil)
	_ source.Collectioner    = (*Source)(nil)
	_ source.PeerAware       = (*Source)(nil)
	_ source.SubjectLinker   = (*Source)(nil)
)

// New builds a Jellyfin source from its configuration.
func New(cfg source.Config) (*Source, error) { return newSource(cfg, jellyfinFlavor) }

func newSource(cfg source.Config, fl flavor) (*Source, error) {
	var s Settings
	dec := json.NewDecoder(strings.NewReader(string(cfg.Settings)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		// The decoder's message can quote the input, which holds the key.
		return nil, errors.New(fl.name + ": settings are not {\"url\": ..., \"api_key\": ...}")
	}
	s, err := s.validate(fl.name)
	if err != nil {
		return nil, err
	}
	hc := cfg.HTTP
	if hc == nil {
		hc = source.DefaultHTTPClient()
	}
	return &Source{id: cfg.ID, sso: ssoLink{provider: s.SSOProvider, issuer: s.SSOIssuer}, c: &client{
		flavor:   fl,
		base:     s.URL,
		key:      s.APIKey,
		deviceID: deviceID(cfg.ID, s.URL),
		version:  clientVersion(),
		http:     hc,
	}}, nil
}

// deviceID is stable per source, so the server's device list shows one
// Reeltinee entry per source rather than one per restart.
func deviceID(sourceID, base string) string {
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

// ImageWidth asks this server for one of its images at most width pixels
// wide: Jellyfin and Emby scale to maxWidth, keeping the picture's shape
// and the URL's other limits (a poster's maxHeight, its quality).
func (s *Source) ImageWidth(raw string, width int) string {
	rest, ok := strings.CutPrefix(raw, s.c.base+"/Items/")
	if !ok || width <= 0 || !strings.Contains(rest, "/Images/") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return raw
	}
	q := u.Query()
	if mw, err := strconv.Atoi(q.Get("maxWidth")); err == nil && mw <= width {
		return raw
	}
	q.Set("maxWidth", strconv.Itoa(width))
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *Source) ID() string                { return s.id }
func (s *Source) Kind() string              { return s.c.flavor.name }
func (s *Source) Identity() source.Identity { return source.PerUser }
func (s *Source) Capabilities() []source.Capability {
	return []source.Capability{source.Movies, source.Series, source.Play, source.Progress, source.Favorites}
}

// List returns the viewer's movie and TV libraries as categories and their
// movies and series as items.
func (s *Source) List(ctx context.Context, v source.Viewer, want []source.ItemKind) (source.Catalog, error) {
	var views queryResult
	if err := s.c.call(ctx, http.MethodGet, epViews, v, "", nil, nil, &views); err != nil {
		if errors.Is(err, source.ErrNotFound) {
			// The user ID names no user on the server.
			return source.Catalog{}, fmt.Errorf("%s: user not found: %w", s.c.flavor.name, source.ErrNoAccount)
		}
		return source.Catalog{}, err
	}
	var cat source.Catalog
	for _, view := range views.Items {
		var kind source.ItemKind
		var itemType string
		switch view.CollectionType {
		case "movies":
			kind, itemType = source.KindMovie, "Movie"
		case "tvshows":
			kind, itemType = source.KindSeries, "Series"
		default:
			continue
		}
		if !slices.Contains(want, kind) {
			continue
		}
		if _, ok := s.c.flavor.id(view.ID); !ok {
			continue
		}
		items, err := s.c.items(ctx, epItems, v, "", url.Values{
			"parentId":            {view.ID},
			"recursive":           {"true"},
			"includeItemTypes":    {itemType},
			"fields":              {libraryFields},
			"sortBy":              {"SortName"},
			"sortOrder":           {"Ascending"},
			"collapseBoxSetItems": {"false"},
			"enableUserData":      {"false"},
			"imageTypeLimit":      {"1"},
			"enableImageTypes":    {"Primary"},
		})
		if err != nil {
			return source.Catalog{}, err
		}
		var streamed map[string]bool
		if kind == source.KindSeries {
			if streamed, err = s.streamedSeries(ctx, v, view.ID); err != nil {
				return source.Catalog{}, err
			}
		}
		cat.Categories = append(cat.Categories, source.Category{ID: view.ID, Kind: kind, Name: view.Name})
		for _, it := range items {
			if kinds[it.Type] != kind || s.stub(it) {
				continue
			}
			m := s.c.mapItem(it, view.ID)
			if streamed != nil && !m.Remote {
				st, ok := streamed[it.ID]
				if !ok {
					// A streamed library's series with no episode yet
					// has nothing to play.
					continue
				}
				m.Remote = st
			}
			cat.Items = append(cat.Items, m)
		}
	}
	return cat, nil
}

// streamedSeries tells, for a TV library whose episodes are streams the
// server relays (STRM files, as the Discover catalog's are), which of its
// series stream: a series' own path is its folder, so only its episodes
// tell. It maps each series with an episode to whether all of them are
// streams (remoteItem), so a series the household holds even one file of
// is not one. Missing (virtual) episodes don't count.
//
// Listing every episode of every TV library would be costly, so one
// episode is read first: a library whose first episode is a file is
// taken for a library of files, and nil is returned, as it is for one
// with no episode yet. A library mixing files and streams is read as its
// first episode is.
func (s *Source) streamedSeries(ctx context.Context, v source.Viewer, viewID string) (map[string]bool, error) {
	q := url.Values{
		"parentId":             {viewID},
		"recursive":            {"true"},
		"includeItemTypes":     {"Episode"},
		"excludeLocationTypes": {"Virtual"},
		"fields":               {"Path"},
		"sortBy":               {"SortName"},
		"enableUserData":       {"false"},
		"enableImages":         {"false"},
	}
	var first queryResult
	fq := url.Values{"limit": {"1"}}
	for k, vs := range q {
		fq[k] = vs
	}
	if err := s.c.call(ctx, http.MethodGet, epItems, v, "", fq, nil, &first); err != nil {
		return nil, err
	}
	// Missing episodes are asked out, and skipped again here should the
	// server not take the filter: one has no path, so it would read as a
	// file.
	virtual := func(d itemDTO) bool { return strings.EqualFold(d.LocationType, "Virtual") }
	if len(first.Items) == 0 || first.Items[0].Type != "Episode" || virtual(first.Items[0]) || !remoteItem(first.Items[0]) {
		return nil, nil
	}
	eps, err := s.c.items(ctx, epItems, v, "", q)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, d := range eps {
		if d.Type != "Episode" || d.SeriesID == "" || virtual(d) {
			continue
		}
		st, seen := out[d.SeriesID]
		out[d.SeriesID] = remoteItem(d) && (st || !seen)
	}
	return out, nil
}

// item reads one item as the viewer sees it, with their user data.
func (s *Source) item(ctx context.Context, v source.Viewer, itemID string) (itemDTO, error) {
	id, err := s.c.itemID(itemID)
	if err != nil {
		return itemDTO{}, err
	}
	var d itemDTO
	if err := s.c.call(ctx, http.MethodGet, epItem, v, id, nil, nil, &d); err != nil {
		return itemDTO{}, err
	}
	if _, ok := kinds[d.Type]; !ok {
		// A library folder, a song, a book: not something Reeltinee shows.
		return itemDTO{}, fmt.Errorf("%s: item is a %s: %w", s.c.flavor.name, d.Type, source.ErrNotFound)
	}
	return d, nil
}

// Detail describes a movie, series, season or episode.
func (s *Source) Detail(ctx context.Context, v source.Viewer, itemID string) (source.Detail, error) {
	d, err := s.item(ctx, v, itemID)
	if err != nil {
		return source.Detail{}, err
	}
	det := s.c.mapDetail(d)
	if sid, ok := s.c.flavor.id(d.SeriesID); ok && det.OriginalLanguage == "" {
		// Jellyfin keeps an episode's original language on its series. The
		// id goes into a path, so it is checked as every other id is.
		var series itemDTO
		if err := s.c.call(ctx, http.MethodGet, epItem, v, sid, nil, nil, &series); err == nil {
			det.OriginalLanguage = originalLanguage(series.OriginalLanguage)
		}
	}
	if d.Type == "Series" {
		// ChildCount counts specials too; the season list says which are
		// numbered. A nicety: without it the count stands.
		if seasons, err := s.Seasons(ctx, v, itemID); err == nil {
			det.SeasonCount = source.NumberedSeasons(seasons)
		}
	}
	if d.LocalTrailerCount > 0 {
		// A nicety: the detail stands without them.
		det.LocalTrailers, _ = s.localTrailers(ctx, v, d.ID)
	}
	return det, nil
}

// maxTrailers bounds the trailers listed for one item.
const maxTrailers = 10

// localTrailers lists the trailer files the server holds for an item
// (Jellyfin 10.9+ GET /Items/{id}/LocalTrailers, Emby's under the user):
// each is an item of its own, played as any other.
func (s *Source) localTrailers(ctx context.Context, v source.Viewer, itemID string) ([]source.Trailer, error) {
	id, err := s.c.itemID(itemID)
	if err != nil {
		return nil, err
	}
	var list []itemDTO
	if err := s.c.call(ctx, http.MethodGet, epLocalTrailers, v, id, nil, nil, &list); err != nil {
		return nil, err
	}
	var out []source.Trailer
	for _, t := range list {
		if _, ok := s.c.flavor.id(t.ID); !ok {
			continue
		}
		out = append(out, source.Trailer{ID: t.ID, Title: t.Name, Duration: fromTicks(t.RunTimeTicks)})
		if len(out) == maxTrailers {
			break
		}
	}
	return out, nil
}

// Seasons lists a series' seasons.
func (s *Source) Seasons(ctx context.Context, v source.Viewer, seriesID string) ([]source.Item, error) {
	sid, err := s.c.itemID(seriesID)
	if err != nil {
		return nil, err
	}
	var res queryResult
	q := url.Values{"fields": {listFields}, "enableUserData": {"false"}}
	if err := s.c.call(ctx, http.MethodGet, epSeasons, v, sid, q, nil, &res); err != nil {
		return nil, err
	}
	return s.c.children(res.Items, "Season", sid, func(d itemDTO) string { return d.SeriesID }), nil
}

// Episodes lists a season's episodes, or every episode of the series when
// seasonID is empty.
func (s *Source) Episodes(ctx context.Context, v source.Viewer, seriesID, seasonID string) ([]source.Item, error) {
	sid, err := s.c.itemID(seriesID)
	if err != nil {
		return nil, err
	}
	q := url.Values{"fields": {libraryFields + ",ParentId"}, "enableUserData": {"false"}}
	if seasonID != "" {
		ssn, err := s.c.itemID(seasonID)
		if err != nil {
			return nil, err
		}
		q.Set("seasonId", ssn)
	}
	items, err := s.c.items(ctx, epEpisodes, v, sid, q)
	if err != nil {
		return nil, err
	}
	return s.c.children(items, "Episode", sid, func(d itemDTO) string { return d.SeriesID }), nil
}

// children maps items of one type that belong to the series. Jellyfin
// takes seasonId on its word, so a season of another series would list
// that series' episodes; they are dropped here.
func (c *client) children(items []itemDTO, typ, seriesID string, series func(itemDTO) string) []source.Item {
	out := []source.Item{}
	for _, d := range items {
		if d.Type != typ {
			continue
		}
		if sid, ok := c.flavor.id(series(d)); ok && sid != seriesID {
			continue
		}
		out = append(out, c.mapItem(d, ""))
	}
	return out
}

// Open asks Jellyfin, as the viewer, how to play the item, and returns
// Jellyfin's original-file stream for its first media source (see
// OpenVersion for another).
//
// It uses POST /Items/{id}/PlaybackInfo, the form current Jellyfin clients
// use (in 12.x its query parameters other than userId are obsolete in
// favor of the PlaybackInfoDto body); GET only takes userId.
//
// A remote media source (IsRemote, or a Protocol other than File: Gelato
// and other plugins that resolve to URLs on other hosts) is still read
// through Jellyfin's /Videos/{id}/stream?static=true, never at its remote
// Path: Reeltinee's server can reach Jellyfin but not the provider, and the
// provider's URL can carry its own credentials. For such a source Jellyfin
// (10.9 to 12) fetches the Path itself and relays the answer
// (VideosController's static remote stream): no redirect, and range
// requests forwarded only from 10.11. The Stream is marked Remote, so it
// is read by FFmpeg as one stream and never played direct. A remote
// source often has no RunTimeTicks; the item's are used, and the probe
// at play time finds the rest (tracks, and the duration if still
// unknown).
func (s *Source) Open(ctx context.Context, v source.Viewer, itemID string) (source.Stream, error) {
	return s.OpenVersion(ctx, v, itemID, "")
}

// playbackInfo asks Jellyfin, as the viewer, for the item's media
// sources. id is the item's ID as the server takes it.
func (s *Source) playbackInfo(ctx context.Context, v source.Viewer, itemID string) (info playbackInfo, id string, err error) {
	id, err = s.c.itemID(itemID)
	if err != nil {
		return info, "", err
	}
	user, err := s.c.user(v)
	if err != nil {
		return info, "", err
	}
	if err := s.c.call(ctx, http.MethodPost, epPlaybackInfo, v, id, nil, playbackInfoRequest{UserID: user}, &info); err != nil {
		return info, "", err
	}
	switch info.ErrorCode {
	case "":
	case "NotAllowed":
		return info, "", fmt.Errorf("%s: playback not allowed for this user: %w", s.c.flavor.name, source.ErrNotFound)
	default:
		return info, "", fmt.Errorf("%s: playback info: %s", s.c.flavor.name, info.ErrorCode)
	}
	if len(info.MediaSources) == 0 {
		return info, "", fmt.Errorf("%s: item has no media: %w", s.c.flavor.name, source.ErrNotFound)
	}
	return info, id, nil
}

// Versions lists the item's media sources (Jellyfin's "versions": the
// files of a movie with several, or a plugin's streams, such as Gelato's)
// with the streams the server has read from each, from the same
// PlaybackInfo Open uses.
func (s *Source) Versions(ctx context.Context, v source.Viewer, itemID string) ([]source.Version, error) {
	info, id, err := s.playbackInfo(ctx, v, itemID)
	if err != nil {
		return nil, err
	}
	out := make([]source.Version, 0, len(info.MediaSources))
	for _, ms := range info.MediaSources {
		out = append(out, ms.version(id))
	}
	return out, nil
}

// OpenVersion opens the media source versionID of the item ("" for the
// first) as Open does.
func (s *Source) OpenVersion(ctx context.Context, v source.Viewer, itemID, versionID string) (source.Stream, error) {
	info, id, err := s.playbackInfo(ctx, v, itemID)
	if err != nil {
		return source.Stream{}, err
	}
	ms := info.MediaSources[0]
	if versionID != "" {
		i := slices.IndexFunc(info.MediaSources, func(m mediaSource) bool { return firstNonEmpty(m.ID, id) == versionID })
		if i < 0 {
			return source.Stream{}, fmt.Errorf("%s: no media source %q: %w", s.c.flavor.name, truncate(versionID, 64), source.ErrNotFound)
		}
		ms = info.MediaSources[i]
	}
	path, _ := s.c.flavor.path(epStream, "", id)
	q := url.Values{"static": {"true"}, "mediaSourceId": {firstNonEmpty(ms.ID, id)}}
	if s.c.flavor.playSession && info.PlaySessionID != "" {
		q.Set("PlaySessionId", info.PlaySessionID)
	}
	h := http.Header{}
	s.c.setAuth(h)
	st := source.Stream{
		URL:       s.c.base + path + "?" + q.Encode(),
		Header:    h,
		Container: container(ms.Container),
		Duration:  fromTicks(ms.RunTimeTicks),
		DirectOK:  false, // the stream needs the key
		Remote:    ms.remote(),
		VersionID: firstNonEmpty(ms.ID, id),
	}
	if st.Remote {
		// A plugin's container is a guess from its URL, if anything; the
		// probe says what the stream is.
		st.Container = ""
		if st.Duration <= 0 {
			if d, err := s.item(ctx, v, itemID); err == nil {
				st.Duration = fromTicks(d.RunTimeTicks)
			}
		}
	}
	return st, nil
}

// searchTypes are the item types a live search asks for.
const searchTypes = "Movie,Series,Episode"

// Search runs the server's own search as the viewer: GET /Items with
// searchTerm (Emby: /Users/{u}/Items), recursively, for films, series and
// episodes. Plugins that add results to the server's search (Gelato's
// AIOStreams and Stremio catalogs) answer here, so this finds titles the
// libraries Reeltinee lists don't hold yet. Stand-ins the server marks Remote
// are left out (see standIn), and so are Gelato's stubs (see stub).
func (s *Source) Search(ctx context.Context, v source.Viewer, query string, limit int) ([]source.Item, error) {
	query = strings.TrimSpace(query)
	if query == "" || limit <= 0 {
		return nil, nil
	}
	var res queryResult
	q := url.Values{
		"searchTerm":       {query},
		"recursive":        {"true"},
		"includeItemTypes": {searchTypes},
		"limit":            {strconv.Itoa(min(limit, pageSize))},
		"fields":           {libraryFields + ",ParentId"},
		"enableUserData":   {"false"},
		"imageTypeLimit":   {"1"},
		"enableImageTypes": {"Primary"},
	}
	if err := s.c.call(ctx, http.MethodGet, epItems, v, "", q, nil, &res); err != nil {
		return nil, err
	}
	out := []source.Item{}
	for _, d := range res.Items {
		if _, ok := kinds[d.Type]; !ok || d.Type == "Season" || standIn(d) || s.stub(d) {
			continue
		}
		if _, ok := s.c.flavor.id(d.ID); !ok {
			continue
		}
		out = append(out, s.c.mapItem(d, ""))
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

// Progress reads the viewer's place in an item from Jellyfin.
func (s *Source) Progress(ctx context.Context, v source.Viewer, itemID string) (source.Position, error) {
	d, err := s.item(ctx, v, itemID)
	if err != nil {
		return source.Position{}, err
	}
	p := source.Position{Duration: fromTicks(d.RunTimeTicks)}
	if d.UserData != nil {
		p.At = fromTicks(d.UserData.PlaybackPositionTicks)
		p.Played = d.UserData.Played
	}
	return p, nil
}

// Resuming lists the films and episodes the viewer is partway through,
// most recently played first: the server's own resume list.
func (s *Source) Resuming(ctx context.Context, v source.Viewer, limit int) ([]source.Resume, error) {
	if limit <= 0 {
		return nil, nil
	}
	items, err := s.resumeItems(ctx, v, limit)
	if err != nil {
		return nil, err
	}
	out := make([]source.Resume, 0, len(items))
	for _, it := range items {
		r := source.Resume{ItemID: it.ID, Position: source.Position{
			At:       fromTicks(it.UserData.PlaybackPositionTicks),
			Duration: fromTicks(it.RunTimeTicks),
		}}
		if t, err := time.Parse(time.RFC3339Nano, it.UserData.LastPlayedDate); err == nil {
			r.LastPlayed = t
		}
		out = append(out, r)
	}
	return out, nil
}

// resumeItems asks for the viewer's resume list (filters=IsResumable),
// newest first, keeping at most limit items that are partway and not
// played.
func (s *Source) resumeItems(ctx context.Context, v source.Viewer, limit int) ([]itemDTO, error) {
	var res queryResult
	err := s.c.call(ctx, http.MethodGet, epItems, v, "", url.Values{
		"filters":          {"IsResumable"},
		"recursive":        {"true"},
		"includeItemTypes": {"Movie,Episode"},
		"sortBy":           {"DatePlayed"},
		"sortOrder":        {"Descending"},
		"limit":            {strconv.Itoa(limit)},
		"enableUserData":   {"true"},
		"enableImages":     {"false"},
	}, nil, &res)
	if err != nil {
		return nil, err
	}
	out := make([]itemDTO, 0, len(res.Items))
	for _, it := range res.Items {
		if it.UserData == nil || it.UserData.Played || it.UserData.PlaybackPositionTicks <= 0 {
			continue
		}
		out = append(out, it)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

// RecentlyPlayed lists the films and episodes the viewer played last,
// finished or partway, newest first: every film and episode sorted by
// when the viewer last played it (those never played left out), and the
// resume list, since a server can hold a resume point with no play date.
// An item in both counts once; those with no date come last, in the
// server's order.
func (s *Source) RecentlyPlayed(ctx context.Context, v source.Viewer, limit int) ([]source.Played, error) {
	if limit <= 0 {
		return nil, nil
	}
	var res queryResult
	err := s.c.call(ctx, http.MethodGet, epItems, v, "", url.Values{
		"recursive":        {"true"},
		"includeItemTypes": {"Movie,Episode"},
		"sortBy":           {"DatePlayed"},
		"sortOrder":        {"Descending"},
		"limit":            {strconv.Itoa(limit)},
		"enableUserData":   {"true"},
		"enableImages":     {"false"},
	}, nil, &res)
	if err != nil {
		return nil, err
	}
	resume, err := s.resumeItems(ctx, v, limit)
	if err != nil {
		return nil, err
	}
	var played []itemDTO
	for _, it := range res.Items {
		if it.UserData != nil && it.UserData.LastPlayedDate != "" {
			played = append(played, it)
		}
	}
	out := make([]source.Played, 0, len(played)+len(resume))
	seen := map[string]bool{}
	for _, it := range append(played, resume...) {
		if seen[it.ID] {
			continue
		}
		if _, ok := s.c.flavor.id(it.ID); !ok {
			continue
		}
		seen[it.ID] = true
		p := source.Played{ItemID: it.ID}
		if it.Type == "Episode" {
			if _, ok := s.c.flavor.id(it.SeriesID); ok {
				p.SeriesID = it.SeriesID
			}
		}
		if t, err := time.Parse(time.RFC3339Nano, it.UserData.LastPlayedDate); err == nil {
			p.LastPlayed = t
		}
		out = append(out, p)
	}
	// Newest first; those with no date keep their order, last.
	slices.SortStableFunc(out, func(x, y source.Played) int { return y.LastPlayed.Compare(x.LastPlayed) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Similar lists the films and series the server finds like itemID, as the
// viewer: GET /Items/{id}/Similar. With Gelato's RecommendedRemoteTitles
// on, its answer leads with TMDB's recommendations, and titles the
// libraries don't hold come back as stand-ins. Those the server marks
// Remote are left out, as in Search (see standIn), and so are Gelato's
// stubs (see stub).
func (s *Source) Similar(ctx context.Context, v source.Viewer, itemID string, limit int) ([]source.Item, error) {
	if limit <= 0 {
		return nil, nil
	}
	id, err := s.c.itemID(itemID)
	if err != nil {
		return nil, err
	}
	var res queryResult
	q := url.Values{
		"limit":            {strconv.Itoa(min(limit, pageSize))},
		"fields":           {libraryFields},
		"enableUserData":   {"false"},
		"imageTypeLimit":   {"1"},
		"enableImageTypes": {"Primary"},
	}
	if err := s.c.call(ctx, http.MethodGet, epSimilar, v, id, q, nil, &res); err != nil {
		return nil, err
	}
	out := []source.Item{}
	for _, d := range res.Items {
		if k := kinds[d.Type]; (k != source.KindMovie && k != source.KindSeries) || standIn(d) || s.stub(d) {
			continue
		}
		if nid, ok := s.c.flavor.id(d.ID); !ok || nid == id {
			continue
		}
		out = append(out, s.c.mapItem(d, ""))
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

// playedAt is the share of an item after which it counts as played.
const playedAt = 0.95

// ReportProgress saves the viewer's place on the server. Past 95% of the
// duration (or when p.Played) the item is marked played and its resume
// point cleared; otherwise only the position is written, leaving the
// played flag as the server has it. Each write but an idle one
// (p.Idle) stamps the item's LastPlayedDate, which orders Continue
// watching.
func (s *Source) ReportProgress(ctx context.Context, v source.Viewer, itemID string, p source.Position) error {
	id, err := s.c.itemID(itemID)
	if err != nil {
		return err
	}
	at := max(p.At, 0)
	played := p.Played || (p.Duration > 0 && float64(at) >= playedAt*float64(p.Duration))
	var watched string
	if !p.WatchedAt.IsZero() {
		watched = p.WatchedAt.UTC().Format(time.RFC3339Nano)
	}
	return s.c.flavor.progress(ctx, s.c, v, id, played, ticks(at), p.Idle, watched)
}

// MarkUnplayed clears the viewer's played mark. Jellyfin and Emby both
// take DELETE on their PlayedItems endpoint; the flavor supplies the path.
func (s *Source) MarkUnplayed(ctx context.Context, v source.Viewer, itemID string) error {
	id, err := s.c.itemID(itemID)
	if err != nil {
		return err
	}
	return s.c.call(ctx, http.MethodDelete, epPlayed, v, id, nil, nil, nil)
}

// jellyfinProgress writes Jellyfin's UpdateUserItemDataDto, which changes
// only the fields present: an idle write leaves LastPlayedDate out.
func jellyfinProgress(ctx context.Context, c *client, v source.Viewer, item string, played bool, at int64, idle bool, watched string) error {
	var body updateUserData
	if played {
		zero, played := int64(0), true
		body = updateUserData{PlaybackPositionTicks: &zero, Played: &played}
	} else {
		body = updateUserData{PlaybackPositionTicks: &at}
	}
	if !idle {
		if watched == "" {
			watched = lastPlayedNow()
		}
		body.LastPlayedDate = &watched
	}
	return c.call(ctx, http.MethodPost, epUserData, v, item, nil, body, nil)
}

// Favorites lists the IDs of the viewer's favorite movies and series.
func (s *Source) Favorites(ctx context.Context, v source.Viewer) ([]string, error) {
	items, err := s.c.items(ctx, epItems, v, "", url.Values{
		"filters":          {"IsFavorite"},
		"recursive":        {"true"},
		"includeItemTypes": {"Movie,Series"},
		"sortBy":           {"SortName"},
		"enableUserData":   {"false"},
		"enableImages":     {"false"},
	})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	return ids, nil
}

// SetFavorite marks or unmarks an item as one of the viewer's favorites.
func (s *Source) SetFavorite(ctx context.Context, v source.Viewer, itemID string, favorite bool) error {
	id, err := s.c.itemID(itemID)
	if err != nil {
		return err
	}
	method := http.MethodPost
	if !favorite {
		method = http.MethodDelete
	}
	return s.c.call(ctx, method, epFavorite, v, id, nil, nil, nil)
}

// LastPlayed checks an item absent from the bounded recent-history list.
// The boolean distinguishes undated progress from an unwatched item.
func (s *Source) LastPlayed(ctx context.Context, v source.Viewer, id string) (time.Time, bool, error) {
	d, err := s.item(ctx, v, id)
	if err != nil {
		return time.Time{}, false, err
	}
	u := d.UserData
	if u == nil {
		return time.Time{}, false, source.ErrUnavailable
	}
	if u.LastPlayedDate == "" {
		return time.Time{}, u.Played || u.PlaybackPositionTicks != 0, nil
	}
	at, err := time.Parse(time.RFC3339Nano, u.LastPlayedDate)
	return at, true, err
}
