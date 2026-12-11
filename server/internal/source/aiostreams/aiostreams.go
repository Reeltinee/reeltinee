// Package aiostreams is the AIOStreams source: films and series read
// straight from an AIOStreams instance through the Stremio addon protocol,
// rather than through a media server's plugin (Jellyfin's Gelato).
//
// AIOStreams's catalogs (TMDB's trending and popular lists, and whatever
// its other addons offer) are unbounded, so nothing is indexed: titles are
// found by search (source.Searcher) and on Home (source.Sheller), described
// on demand (source.Detailer, source.SeriesReader) and played from the
// first stream AIOStreams ranks (source.Player). The source is shared:
// Reeltinee keeps watch state itself.
//
// # The manifest URL
//
// An addon's manifest URL (https://host/stremio/<uuid>/<config>/manifest.json)
// carries the instance's encrypted configuration, debrid keys included, so
// it is never stored. The settings name an environment variable that holds
// it, manifest_url_env, which must match REELTINEE_AIOSTREAMS_[A-Z0-9_]+; it is
// read each time the source makes a request, so the variable can change
// without rebuilding the source. A variable that is unset or empty makes
// every call fail with source.ErrUnavailable, never a crash. Neither the URL
// nor anything built from it (the base, catalog, meta and stream URLs) is
// put into an error or a log: errors name the resource asked for instead.
//
// # Item IDs
//
// Stremio IDs are an IMDb ID ("tt0113277"), or an addon's prefix and its
// own ID ("tmdb:949", "kitsu:1"); an episode's is its series' and its
// numbers ("tt0903747:1:2"). Reeltinee's IDs carry the Stremio type besides,
// which every request names:
//
//	movie:<id>                 a film
//	series:<id>                a series
//	season:<series id>/<n>     a season (n = season number)
//	episode:<series id>/<id>   an episode (id = the video's own ID)
//
// Stremio IDs are path segments of the protocol's URLs, so they hold no
// slash.
package aiostreams

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Kind is the adapter's name in the sources table.
const Kind = "aiostreams"

func init() {
	source.Register(Kind, func(c source.Config) (source.Source, error) { return New(c) })
}

// EnvPattern is what manifest_url_env must match.
var EnvPattern = regexp.MustCompile(`^REELTINEE_AIOSTREAMS_[A-Z0-9_]+$`)

// Settings is the source's JSON in the sources table.
type Settings struct {
	// ManifestURLEnv names the environment variable holding the addon's
	// manifest URL.
	ManifestURLEnv string `json:"manifest_url_env"`
}

// Validate checks the settings and returns them cleaned up.
func (s Settings) Validate() (Settings, error) {
	s.ManifestURLEnv = strings.TrimSpace(s.ManifestURLEnv)
	// A source saved before the rename from Klieg names a KLIEG_AIOSTREAMS_
	// variable; the server adopts those as REELTINEE_ (config.AdoptLegacyEnv),
	// so read the new name. Remove after 0.30.
	if rest, ok := strings.CutPrefix(s.ManifestURLEnv, "KLIEG_AIOSTREAMS_"); ok {
		s.ManifestURLEnv = "REELTINEE_AIOSTREAMS_" + rest
	}
	if s.ManifestURLEnv == "" {
		return s, errors.New("aiostreams: manifest_url_env is required: the name of an environment variable holding the manifest URL")
	}
	if !EnvPattern.MatchString(s.ManifestURLEnv) {
		return s, errors.New("aiostreams: manifest_url_env must be an environment variable name matching REELTINEE_AIOSTREAMS_[A-Z0-9_]+")
	}
	return s, nil
}

// Source is a configured AIOStreams instance.
type Source struct {
	id     string
	env    string
	c      *client
	policy source.URLPolicy
}

var (
	_ source.Detailer     = (*Source)(nil)
	_ source.SeriesReader = (*Source)(nil)
	_ source.Player       = (*Source)(nil)
	_ source.Searcher     = (*Source)(nil)
	_ source.Sheller      = (*Source)(nil)
	_ source.Discoverer   = (*Source)(nil)
)

// New builds an AIOStreams source from its configuration. It makes no
// request: the variable may be set later.
func New(cfg source.Config) (*Source, error) {
	var s Settings
	dec := json.NewDecoder(strings.NewReader(string(cfg.Settings)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		// The decoder's message can quote the input, which may hold a URL.
		return nil, errors.New(`aiostreams: settings are {"manifest_url_env": "REELTINEE_AIOSTREAMS_..."}, nothing else: the manifest URL itself goes in that environment variable`)
	}
	s, err := s.Validate()
	if err != nil {
		return nil, err
	}
	hc := cfg.HTTP
	if hc == nil {
		hc = source.DefaultHTTPClient()
	}
	return &Source{id: cfg.ID, env: s.ManifestURLEnv, c: newClient(s.ManifestURLEnv, hc), policy: cfg.URLPolicy}, nil
}

// Endpoints implements source.Endpointer: the manifest URL, read from its
// variable now (it may be set after the source is built).
func (s *Source) Endpoints() []string {
	if u := strings.TrimSpace(os.Getenv(s.env)); u != "" {
		return []string{u}
	}
	return nil
}

func (s *Source) ID() string                { return s.id }
func (s *Source) Kind() string              { return Kind }
func (s *Source) Identity() source.Identity { return source.Shared }
func (s *Source) Capabilities() []source.Capability {
	return []source.Capability{source.Movies, source.Series, source.Play}
}

// Detail describes a film, series, season or episode from the addon's
// meta: a season or episode from its series'.
func (s *Source) Detail(ctx context.Context, _ source.Viewer, itemID string) (source.Detail, error) {
	id, err := parseID(itemID)
	if err != nil {
		return source.Detail{}, err
	}
	m, err := s.c.meta(ctx, id.stremioType(), id.stremio)
	if err != nil {
		return source.Detail{}, err
	}
	switch id.kind {
	case source.KindMovie, source.KindSeries:
		return m.detail(id.kind), nil
	case source.KindSeason:
		for _, se := range m.seasons() {
			if se.Number == float64(id.season) {
				return source.Detail{Item: se, Backdrop: m.Background, Logo: m.Logo}, nil
			}
		}
	case source.KindEpisode:
		for _, v := range m.Videos {
			if v.ID == id.video {
				ep := v.item(id.stremio, m.Name)
				return source.Detail{Item: ep, Overview: firstNonEmpty(v.Overview, v.Description), Backdrop: m.Background, Logo: m.Logo}, nil
			}
		}
	}
	return source.Detail{}, fmt.Errorf("aiostreams: %s: %w", id.kind, source.ErrNotFound)
}

// Seasons lists a series' seasons, from the videos its meta lists; the
// specials (season 0) go last.
func (s *Source) Seasons(ctx context.Context, _ source.Viewer, seriesID string) ([]source.Item, error) {
	id, err := parseID(seriesID)
	if err != nil {
		return nil, err
	}
	if id.kind != source.KindSeries {
		return nil, fmt.Errorf("aiostreams: not a series: %w", source.ErrNotFound)
	}
	m, err := s.c.meta(ctx, typeSeries, id.stremio)
	if err != nil {
		return nil, err
	}
	return m.seasons(), nil
}

// Episodes lists a season's episodes in order.
func (s *Source) Episodes(ctx context.Context, _ source.Viewer, seriesID, seasonID string) ([]source.Item, error) {
	sid, err := parseID(seasonID)
	if err != nil {
		return nil, err
	}
	if sid.kind != source.KindSeason || (seriesID != "" && seriesID != seriesItemID(sid.stremio)) {
		return nil, fmt.Errorf("aiostreams: not a season of this series: %w", source.ErrNotFound)
	}
	m, err := s.c.meta(ctx, typeSeries, sid.stremio)
	if err != nil {
		return nil, err
	}
	return m.episodes(sid.stremio, sid.season), nil
}

// Open plays the first stream AIOStreams lists for a film or episode that
// has an http(s) URL and opens, in AIOStreams's own order (its ranking of
// quality and cache state); torrent-only entries (an infoHash and no URL)
// are skipped, as Reeltinee has no torrent client. A play link is usually
// AIOStreams's own URL redirecting to a debrid service's CDN, so its
// redirects are followed here (see resolve) and the Stream is the URL they
// end at; a stream whose link fails is passed over for the next, up to
// maxStreamTries. The stream is marked Remote: the CDN may not answer
// range requests, FFmpeg reads it as one stream, and the relay keeps to
// its origin. A proxy header the addon names
// (behaviorHints.proxyHeaders.request) goes with it while the URL stays on
// the link's own origin.
func (s *Source) Open(ctx context.Context, _ source.Viewer, itemID string) (source.Stream, error) {
	id, err := parseID(itemID)
	if err != nil {
		return source.Stream{}, err
	}
	if id.kind != source.KindMovie && id.kind != source.KindEpisode {
		return source.Stream{}, fmt.Errorf("aiostreams: a %s can't be played: %w", id.kind, source.ErrNotFound)
	}
	typ, sid := s.streamID(ctx, id)
	streams, err := s.c.streams(ctx, typ, sid)
	if err != nil {
		return source.Stream{}, err
	}
	var errs []error
	for _, st := range streams {
		if !st.playable() {
			continue
		}
		if len(errs) == maxStreamTries {
			break
		}
		final, header, err := s.resolve(ctx, st.URL, st.header())
		if err != nil {
			if ctx.Err() != nil {
				return source.Stream{}, err
			}
			errs = append(errs, fmt.Errorf("stream %d: %w", len(errs)+1, err))
			continue
		}
		return source.Stream{URL: final, Header: header, DirectOK: false, Remote: true}, nil
	}
	if len(errs) > 0 {
		return source.Stream{}, fmt.Errorf("aiostreams: no stream of this %s opened: %w: %w", id.kind, errors.Join(errs...), source.ErrUnavailable)
	}
	return source.Stream{}, fmt.Errorf("aiostreams: no stream with a URL for this %s: %w", id.kind, source.ErrNotFound)
}

// streamID is the Stremio type and ID a film's or episode's streams are
// asked for by: by IMDb ID wherever one is known, as AIOStreams resolves
// those itself, while a "tmdb:" ID needs a TMDB token AIOStreams may not
// have (it then lists one error stream, with no URL). An item
// keyed by another ID is looked up in its meta (cached), which names its
// IMDb ID; an episode is then "<imdb>:<season>:<episode>". The item's own
// ID is kept when the meta names no IMDb ID or can't be read.
func (s *Source) streamID(ctx context.Context, id itemID) (typ, sid string) {
	typ, sid = typeMovie, id.stremio
	if id.kind == source.KindEpisode {
		typ, sid = typeSeries, id.video
	}
	if imdbID.MatchString(id.stremio) {
		return typ, sid
	}
	m, err := s.c.meta(ctx, typ, id.stremio)
	if err != nil || !imdbID.MatchString(m.IMDbID) {
		return typ, sid
	}
	if id.kind == source.KindMovie {
		return typ, m.IMDbID
	}
	for _, v := range m.Videos {
		if v.ID == id.video && v.Season >= 0 && v.Episode > 0 {
			return typ, m.IMDbID + ":" + strconv.Itoa(int(v.Season)) + ":" + strconv.Itoa(int(v.Episode))
		}
	}
	return typ, sid
}

// Search asks every film and series catalog that supports search, at once,
// and merges their results by rank (each catalog's first, then each one's
// second...), once each, up to limit. A catalog that fails is left out
// unless all do; then the results come with source.ErrPartial (a cold
// film catalog could time out while the series one answered).
func (s *Source) Search(ctx context.Context, _ source.Viewer, query string, limit int) ([]source.Item, error) {
	query = strings.TrimSpace(query)
	if query == "" || limit <= 0 {
		return nil, nil
	}
	man, err := s.c.manifest(ctx)
	if err != nil {
		return nil, err
	}
	var cats []catalogDTO
	for _, c := range man.Catalogs {
		if c.kind() != "" && c.searchable() {
			cats = append(cats, c)
		}
	}
	lists, err := s.catalogs(ctx, cats, query)
	if err != nil && !errors.Is(err, source.ErrPartial) {
		return nil, err
	}
	return merge(lists, limit), err
}

// Shelves are Home's rows from AIOStreams: its film and series catalogs
// whose ID names trending, else its first film and first series catalog,
// in the manifest's order, each up to limit items. A catalog that fails is
// left out unless all do.
//
// Titles yet to come out (source.Unreleased) are kept off those shelves
// and listed last instead, on one source.ComingSoonShelf of up to
// comingSoonMax, soonest first, those with no date last. They come from
// the same catalogs, so the shelf costs no request of its own.
func (s *Source) Shelves(ctx context.Context, _ source.Viewer, limit int) ([]source.Shelf, error) {
	man, err := s.c.manifest(ctx)
	if err != nil {
		return nil, err
	}
	cats := shelfCatalogs(man.Catalogs)
	if len(cats) == 0 {
		return nil, nil
	}
	lists, err := s.catalogs(ctx, cats, "")
	if err != nil && !errors.Is(err, source.ErrPartial) {
		return nil, err
	}
	now := s.c.now()
	var soon []source.Item
	for i, l := range lists {
		var out []source.Item
		for _, it := range l {
			if source.Unreleased(it, now) {
				soon = append(soon, it)
			} else {
				out = append(out, it)
			}
		}
		lists[i] = out
	}
	var out []source.Shelf
	seen := map[string]bool{}
	// Catalogs sharing a name ("Trending" for films and for series) are
	// told apart by kind, so Home has no two rows of the same title.
	names := map[string]int{}
	for i, c := range cats {
		if len(lists[i]) > 0 {
			names[c.title()]++
		}
	}
	for i, c := range cats {
		if len(lists[i]) == 0 {
			continue
		}
		id := shelfID(c)
		for n := 2; seen[id]; n++ {
			id = fmt.Sprintf("%s_%d", shelfID(c), n)
		}
		seen[id] = true
		title := c.title()
		if names[title] > 1 {
			title = shelfTitle(title, c.kind())
		}
		out = append(out, source.Shelf{ID: id, Title: title, Kind: c.kind(), Items: lists[i][:min(limit, len(lists[i]))]})
	}
	if soon = comingSoon(soon); len(soon) > 0 {
		out = append(out, source.Shelf{ID: source.ComingSoonShelf, Title: "Coming soon", Items: soon})
	}
	return out, nil
}

// comingSoonMax bounds the coming soon shelf.
const comingSoonMax = 20

// comingSoon is items once each, soonest first: those with a release
// date by it, then those with only a year by that, then the rest, in
// their order; up to comingSoonMax.
func comingSoon(items []source.Item) []source.Item {
	seen := map[string]bool{}
	items = slices.DeleteFunc(slices.Clone(items), func(it source.Item) bool {
		dup := seen[it.ID]
		seen[it.ID] = true
		return dup
	})
	slices.SortStableFunc(items, source.CompareRelease)
	return items[:min(len(items), comingSoonMax)]
}

// shelfTitle names a catalog by its kind too: "Trending movies".
func shelfTitle(name string, kind source.ItemKind) string {
	switch kind {
	case source.KindMovie:
		return name + " movies"
	case source.KindSeries:
		return name + " shows"
	}
	return name
}

// discoverReads bounds the catalogs Discover reads, each one request (by
// genre or year) or two (a plain page and the next).
const discoverReads = 3

// Discover reads up to discoverReads of the manifest's catalogs of q's
// kind at once, and merges them by rank (as Search does), up to limit. The
// catalogs that can be asked for q's genre, or for its year (a by-year
// catalog, whose genre options are years), go first and are asked for
// it; others are read plain, their first page and, if they take skip, the
// next. A catalog that needs an extra it can't be given (a search-only
// one) is passed over, and one that fails is left out unless all do.
func (s *Source) Discover(ctx context.Context, _ source.Viewer, q source.Discovery, limit int) ([]source.Item, error) {
	if limit <= 0 {
		return nil, nil
	}
	man, err := s.c.manifest(ctx)
	if err != nil {
		return nil, err
	}
	reads := discoverPlan(man.Catalogs, q)
	if len(reads) == 0 {
		return nil, nil
	}
	lists := make([][]source.Item, len(reads))
	errs := make([]error, len(reads))
	var wg sync.WaitGroup
	for i, r := range reads {
		wg.Go(func() { lists[i], errs[i] = s.discoverRead(ctx, r) })
	}
	wg.Wait()
	failed := 0
	for _, err := range errs {
		if err != nil {
			failed++
		}
	}
	if failed == len(reads) {
		return nil, errors.Join(errs...)
	}
	return merge(lists, limit), nil
}

// discoverRead is one catalog Discover reads, and the genre to ask it for
// ("" to read it plain).
type discoverRead struct {
	cat   catalogDTO
	genre string
}

// discoverPlan is what Discover reads for q: the catalogs that take its
// hint first, then the plain ones, in the manifest's order, at most
// discoverReads.
func discoverPlan(all []catalogDTO, q source.Discovery) []discoverRead {
	var hinted, plain []discoverRead
	for _, c := range all {
		if c.kind() != q.Kind || c.kind() == "" {
			continue
		}
		if g := genreFor(c, q); g != "" && c.needsOnly("genre") {
			hinted = append(hinted, discoverRead{c, g})
		} else if !c.needsExtra() {
			plain = append(plain, discoverRead{cat: c})
		}
	}
	out := slices.Concat(hinted, plain)
	return out[:min(len(out), discoverReads)]
}

// genreFor is the genre option to ask c for q by: the option naming q's
// genre (see source.SameGenre), or, in a catalog whose options are years,
// q's year. A catalog that takes a genre but lists no options is asked
// for q's genre as it is. "" when c can't be asked for either.
func genreFor(c catalogDTO, q source.Discovery) string {
	e, ok := c.extra("genre")
	if !ok {
		return ""
	}
	if len(e.Options) == 0 {
		return q.Genre
	}
	if years := !slices.ContainsFunc(e.Options, func(o string) bool { return !yearOption.MatchString(o) }); years {
		if y := strconv.Itoa(q.Year); q.Year > 0 && slices.Contains(e.Options, y) {
			return y
		}
		return ""
	}
	if q.Genre == "" {
		return ""
	}
	if i := slices.IndexFunc(e.Options, func(o string) bool { return source.SameGenre(o, q.Genre) }); i >= 0 {
		return e.Options[i]
	}
	return ""
}

var yearOption = regexp.MustCompile(`^\s*\d{4}\s*$`)

// discoverRead reads r: by its genre, else its first page and, if the
// catalog takes skip, the next (which, failing, only leaves it out).
func (s *Source) discoverRead(ctx context.Context, r discoverRead) ([]source.Item, error) {
	if r.genre != "" {
		items, _, err := s.c.page(ctx, r.cat, []extraArg{{"genre", r.genre}})
		return items, err
	}
	items, n, err := s.c.page(ctx, r.cat, nil)
	if _, skip := r.cat.extra("skip"); err != nil || n == 0 || !skip {
		return items, err
	}
	if more, _, err := s.c.page(ctx, r.cat, []extraArg{{"skip", strconv.Itoa(n)}}); err == nil {
		items = append(items, more...)
	}
	return items, nil
}

// catalogs reads cats at once (searched for query, unless it is empty),
// each catalog's items at its index. It fails only when every one does;
// when some do, the others' items come with source.ErrPartial.
func (s *Source) catalogs(ctx context.Context, cats []catalogDTO, query string) ([][]source.Item, error) {
	lists := make([][]source.Item, len(cats))
	errs := make([]error, len(cats))
	var wg sync.WaitGroup
	for i, c := range cats {
		wg.Go(func() { lists[i], errs[i] = s.c.catalog(ctx, c, query) })
	}
	wg.Wait()
	failed := 0
	for _, err := range errs {
		if err != nil {
			failed++
		}
	}
	if failed > 0 && failed == len(cats) {
		return nil, errors.Join(errs...)
	}
	if failed > 0 {
		return lists, fmt.Errorf("%w: %w", source.ErrPartial, errors.Join(errs...))
	}
	return lists, nil
}

// merge interleaves lists by rank, each item once, up to limit.
func merge(lists [][]source.Item, limit int) []source.Item {
	var out []source.Item
	seen := map[string]bool{}
	for rank := 0; len(out) < limit; rank++ {
		more := false
		for _, l := range lists {
			if rank >= len(l) {
				continue
			}
			more = true
			if it := l[rank]; !seen[it.ID] && len(out) < limit {
				seen[it.ID] = true
				out = append(out, it)
			}
		}
		if !more {
			break
		}
	}
	return out
}

// shelfCatalogs are the catalogs Shelves lists: the film and series ones
// whose ID names trending, else the first of each kind. A catalog that
// needs an extra (a search-only one) can't be read plain and is skipped.
func shelfCatalogs(all []catalogDTO) []catalogDTO {
	var plain, trending []catalogDTO
	for _, c := range all {
		if c.kind() == "" || c.needsExtra() {
			continue
		}
		plain = append(plain, c)
		if strings.Contains(strings.ToLower(c.ID), "trending") {
			trending = append(trending, c)
		}
	}
	if len(trending) > 0 {
		return trending
	}
	var out []catalogDTO
	for _, kind := range []source.ItemKind{source.KindMovie, source.KindSeries} {
		for _, c := range plain {
			if c.kind() == kind {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

// hashPrefix is the instance hash AIOStreams puts before the catalog IDs
// of the addons it wraps ("<hash>.tmdb.trending").
var hashPrefix = regexp.MustCompile(`^[0-9a-fA-F]{6,}\.`)

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// shelfID is a stable slug for a catalog: its kind and its ID less
// AIOStreams's hash prefix, e.g. "movie_tmdb_trending". The kind keeps a
// film and a series catalog of the same ID apart.
func shelfID(c catalogDTO) string {
	id := hashPrefix.ReplaceAllString(c.ID, "")
	slug := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(id), "_"), "_")
	if slug == "" {
		slug = "catalog"
	}
	return string(c.kind()) + "_" + slug
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// cacheTTL is how long the manifest, a catalog or a meta is kept.
const cacheTTL = 5 * time.Minute

// requestTimeout bounds each request to the addon but a stream list or
// a catalog search.
var requestTimeout = 6 * time.Second

// searchTimeout bounds a catalog's search. AIOStreams' TMDB search
// catalogs answer a cold search (a word not searched lately) only once
// they have paged through TMDB, which took longer than requestTimeout: the
// search came back without that catalog's films and series ("man" found 7
// films, then 44 once warm). A search that gives up sooner (a source's
// share of a search, sourcesearch.go) leaves the request running, so a
// longer bound costs no member a wait.
var searchTimeout = 18 * time.Second

// streamsTimeout bounds a request for a film's or episode's streams,
// which AIOStreams answers only once it has asked each of its own addons
// and debrid services: a cold one can take longer than requestTimeout,
// and a play that gives up then fails outright.
const streamsTimeout = 15 * time.Second

// headerOK reports whether a proxy header can go into a request as is.
func headerOK(k, v string) bool {
	return k != "" && http.CanonicalHeaderKey(k) != "Host" && !strings.ContainsAny(k+v, "\r\n\x00")
}
