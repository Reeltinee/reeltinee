// Package xtream is the Reeltinee source adapter for Xtream Codes IPTV
// providers. It exposes the provider's live channels, movies and series as a
// catalog, their details, and play URLs.
//
// Xtream sends the same JSON field sometimes as a number, sometimes as a
// string, and sometimes as null, so every field is decoded through the
// tolerant jsonNumber and jsonString types.
//
// # Item IDs
//
// The Xtream API numbers channels, movies and series in three separate
// namespaces (each starts at 1), so a bare provider ID cannot identify an
// item on its own. Every ID therefore carries its kind, and movies and
// episodes fold in the container extension that the play URL needs:
//
//	live:<stream_id>          a channel
//	movie:<stream_id>.<ext>   a movie (ext = container_extension, or "mkv")
//	series:<series_id>        a series
//	season:<series_id>:<n>    a season (n = season_number)
//	episode:<episode_id>.<ext> an episode (ext = container_extension, or "mkv")
//
// The extension rides in the movie and episode IDs because Xtream keeps it
// per item while source.Item has no field for it; encoding it lets Open build
// the correct URL with no extra round-trip and no cache.
package xtream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/source/dispatcharr"
)

func init() { source.Register("xtream", newSource) }

// Xtream is a configured Xtream Codes source.
type Xtream struct {
	id      string
	base    string // base URL, no trailing slash
	user    string
	pass    string
	ua      string
	liveExt string // extension for live streams: "ts" or "m3u8"
	http    *http.Client

	// live caches each channel's archive length (days), keyed by the raw
	// stream_id. It is refreshed by List and lazily filled by OpenCatchup.
	liveMu sync.RWMutex
	live   map[string]int

	// tz caches the upstream server's time zone for catchup timestamps.
	tzMu  sync.Mutex
	tzLoc *time.Location
	tzAt  time.Time

	guide guideCache

	// DVR records channels when the settings name a Dispatcharr API key
	// (the provider is Dispatcharr's Xtream output, whose stream_id is
	// Dispatcharr's channel ID).
	dispatcharr.DVR
}

// settings is the adapter's JSON from the sources table.
type settings struct {
	URL           string `json:"url"`
	Username      string `json:"username"`
	Password      string `json:"password"`
	UserAgent     string `json:"user_agent"`
	LiveExtension string `json:"live_extension"`
	dispatcharr.Settings
}

// newSource builds an Xtream source from its configuration, validating the
// settings. It never echoes the password (or a URL that might carry one).
func newSource(c source.Config) (source.Source, error) {
	var s settings
	if len(c.Settings) > 0 {
		if err := json.Unmarshal(c.Settings, &s); err != nil {
			return nil, fmt.Errorf("xtream: settings: %w", err)
		}
	}
	u, err := url.Parse(strings.TrimSpace(s.URL))
	switch {
	case err != nil:
		return nil, fmt.Errorf("xtream: url: %w", err)
	case (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
		return nil, errors.New("xtream: url must be an http(s)://host URL")
	}
	if strings.TrimSpace(s.Username) == "" {
		return nil, errors.New("xtream: username is required")
	}
	if s.Password == "" {
		return nil, errors.New("xtream: password is required")
	}
	ext := strings.TrimSpace(s.LiveExtension)
	if ext == "" {
		ext = "ts"
	}
	if ext != "ts" && ext != "m3u8" {
		return nil, errors.New(`xtream: live_extension must be "ts" or "m3u8"`)
	}
	if c.HTTP == nil {
		c.HTTP = source.DefaultHTTPClient()
	}
	x := &Xtream{
		id:      c.ID,
		base:    strings.TrimRight(strings.TrimSpace(s.URL), "/"),
		user:    s.Username,
		pass:    s.Password,
		ua:      s.UserAgent,
		liveExt: ext,
		http:    c.HTTP,
	}
	rec, err := s.Settings.Build(x.base, s.UserAgent, c.HTTP, xtreamChannels{})
	if err != nil {
		return nil, fmt.Errorf("xtream: %w", err)
	}
	x.Rec = rec
	return x, nil
}

// xtreamChannels maps live:<stream_id> to Dispatcharr's channel ID, which
// Dispatcharr's Xtream output uses as the stream_id.
type xtreamChannels struct{}

func (xtreamChannels) ToRecorder(_ context.Context, _ *dispatcharr.Client, itemID string) (int, error) {
	id, ok := channelID(itemID)
	if ok {
		if n, err := strconv.Atoi(id); err == nil && n > 0 {
			return n, nil
		}
	}
	return 0, fmt.Errorf("xtream: channel %s: %w", shortID(itemID), source.ErrNotFound)
}

func (xtreamChannels) FromRecorder(_ context.Context, _ *dispatcharr.Client, id int) string {
	return "live:" + strconv.Itoa(id)
}

// ID implements source.Source.
func (x *Xtream) ID() string { return x.id }

// Kind implements source.Source.
func (x *Xtream) Kind() string { return "xtream" }

// Identity implements source.Source.
func (x *Xtream) Identity() source.Identity { return source.Shared }

// Capabilities implements source.Source.
func (x *Xtream) Capabilities() []source.Capability {
	caps := []source.Capability{source.Live, source.Guide, source.Catchup, source.Movies, source.Series, source.Play}
	if x.DVR.Enabled() {
		caps = append(caps, source.Record)
	}
	return caps
}

// List implements source.Lister, returning the categories and items for the
// requested kinds.
func (x *Xtream) List(ctx context.Context, _ source.Viewer, kinds []source.ItemKind) (source.Catalog, error) {
	var cat source.Catalog
	for _, k := range kinds {
		cats, items, err := x.listKind(ctx, k)
		if err != nil {
			return source.Catalog{}, err
		}
		cat.Categories = append(cat.Categories, cats...)
		cat.Items = append(cat.Items, items...)
	}
	return cat, nil
}

func (x *Xtream) listKind(ctx context.Context, k source.ItemKind) ([]source.Category, []source.Item, error) {
	switch k {
	case source.KindChannel:
		return x.listLive(ctx)
	case source.KindMovie:
		return x.listMovies(ctx)
	case source.KindSeries:
		return x.listSeries(ctx)
	}
	return nil, nil, nil
}

func (x *Xtream) listLive(ctx context.Context) ([]source.Category, []source.Item, error) {
	var cats []category
	if err := x.api(ctx, "get_live_categories", nil, &cats); err != nil {
		return nil, nil, err
	}
	var streams []liveStream
	if err := x.api(ctx, "get_live_streams", nil, &streams); err != nil {
		return nil, nil, err
	}
	x.cacheLiveArchives(streams)
	categories := make([]source.Category, 0, len(cats))
	for _, c := range cats {
		if c.CategoryID == "" {
			continue
		}
		categories = append(categories, source.Category{ID: c.CategoryID.String(), Kind: source.KindChannel, Name: c.CategoryName})
	}
	items := make([]source.Item, 0, len(streams))
	for _, s := range streams {
		if it, ok := s.item(); ok {
			items = append(items, it)
		}
	}
	return categories, items, nil
}

func (x *Xtream) listMovies(ctx context.Context) ([]source.Category, []source.Item, error) {
	var cats []category
	if err := x.api(ctx, "get_vod_categories", nil, &cats); err != nil {
		return nil, nil, err
	}
	var streams []vodStream
	if err := x.api(ctx, "get_vod_streams", nil, &streams); err != nil {
		return nil, nil, err
	}
	categories := make([]source.Category, 0, len(cats))
	for _, c := range cats {
		if c.CategoryID == "" {
			continue
		}
		categories = append(categories, source.Category{ID: c.CategoryID.String(), Kind: source.KindMovie, Name: c.CategoryName})
	}
	items := make([]source.Item, 0, len(streams))
	for _, s := range streams {
		if it, ok := s.item(); ok {
			items = append(items, it)
		}
	}
	return categories, items, nil
}

func (x *Xtream) listSeries(ctx context.Context) ([]source.Category, []source.Item, error) {
	var cats []category
	if err := x.api(ctx, "get_series_categories", nil, &cats); err != nil {
		return nil, nil, err
	}
	var series []seriesEntry
	if err := x.api(ctx, "get_series", nil, &series); err != nil {
		return nil, nil, err
	}
	categories := make([]source.Category, 0, len(cats))
	for _, c := range cats {
		if c.CategoryID == "" {
			continue
		}
		categories = append(categories, source.Category{ID: c.CategoryID.String(), Kind: source.KindSeries, Name: c.CategoryName})
	}
	items := make([]source.Item, 0, len(series))
	for _, s := range series {
		if it, ok := s.item(); ok {
			items = append(items, it)
		}
	}
	return categories, items, nil
}
