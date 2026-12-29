// Package m3u is the source adapter for IPTV M3U playlists and their
// optional XMLTV guide.
//
// An M3U playlist lists channels, each an #EXTINF line with attributes
// (tvg-id, tvg-name, tvg-logo, tvg-chno, group-title, catchup, ...) followed
// by optional #EXTVLCOPT/#KODIPROP lines and the stream URL. The playlist is
// fetched from the configured URL and cached for a short time; the guide, when
// configured, is streamed from its URL token-by-token and cached for an hour.
package m3u

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/source/dispatcharr"
)

const (
	// playlistTTL is how long a parsed playlist is reused before refetching.
	playlistTTL = 10 * time.Minute
	// guideTTL is how long a parsed guide is reused before refetching.
	guideTTL = time.Hour
	// playlistMax caps a playlist body at 64 MiB.
	playlistMax = 64 << 20
	// guideMax caps a guide body at 256 MiB uncompressed.
	guideMax = 256 << 20
)

// errTooLarge is returned when a body exceeds its size cap.
var errTooLarge = errors.New("body too large")

// settings is the adapter's own JSON from the sources table.
type settings struct {
	URL       string `json:"url"`
	EPGURL    string `json:"epg_url"`
	UserAgent string `json:"user_agent"`
	dispatcharr.Settings
}

// Source is one M3U playlist source.
type Source struct {
	id        string
	name      string
	url       string
	epgURL    string
	userAgent string
	http      *http.Client
	now       func() time.Time

	mu         sync.Mutex
	channels   []channel
	playlistAt time.Time
	detected   string // url-tvg / x-tvg-url found in the playlist

	guideMu sync.Mutex
	progs   []source.Programme
	guideAt time.Time
	guideTo string // URL the cached guide was fetched from

	policy source.URLPolicy

	fetchMu    sync.Mutex // serializes playlist fetches
	guideFetch sync.Mutex // serializes guide fetches

	// DVR records channels when the settings name a Dispatcharr API key
	// (the playlist is Dispatcharr's M3U output).
	dispatcharr.DVR
}

func init() {
	source.Register("m3u", newSource)
}

func newSource(c source.Config) (source.Source, error) {
	var st settings
	if err := json.Unmarshal(c.Settings, &st); err != nil {
		return nil, fmt.Errorf("m3u: settings: %w", err)
	}
	if strings.TrimSpace(st.URL) == "" {
		return nil, errors.New("m3u: settings.url is required")
	}
	if err := checkHTTPURL(st.URL); err != nil {
		return nil, fmt.Errorf("m3u: settings.url: %w", err)
	}
	if st.EPGURL != "" {
		if err := checkHTTPURL(st.EPGURL); err != nil {
			return nil, fmt.Errorf("m3u: settings.epg_url: %w", err)
		}
	}
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = source.DefaultHTTPClient()
	}
	src := &Source{
		id:        c.ID,
		name:      c.Name,
		url:       st.URL,
		epgURL:    st.EPGURL,
		userAgent: st.UserAgent,
		http:      httpClient,
		policy:    c.URLPolicy,
		now:       time.Now,
	}
	rec, err := st.Settings.Build(st.URL, st.UserAgent, httpClient, m3uChannels{src})
	if err != nil {
		return nil, fmt.Errorf("m3u: %w", err)
	}
	src.Rec = rec
	return src, nil
}

// m3uChannels maps a channel to Dispatcharr's by its stream URL, which
// in Dispatcharr's M3U output names the channel's uuid
// (/proxy/ts/stream/<uuid>) or, for Xtream-style URLs, its ID.
type m3uChannels struct{ s *Source }

func (m m3uChannels) ToRecorder(ctx context.Context, c *dispatcharr.Client, itemID string) (int, error) {
	chs, _, err := m.s.getPlaylist(ctx)
	if err != nil {
		return 0, err
	}
	for _, ch := range chs {
		if ch.id != itemID {
			continue
		}
		id, uuid, ok := dispatcharr.ChannelFromStreamURL(ch.url)
		switch {
		case !ok:
			return 0, fmt.Errorf("m3u: channel %q is not one of Dispatcharr's: %w", itemID, source.ErrNotFound)
		case id > 0:
			return id, nil
		}
		return c.ChannelByUUID(ctx, uuid)
	}
	return 0, fmt.Errorf("m3u: channel %q: %w", itemID, source.ErrNotFound)
}

func (m m3uChannels) FromRecorder(ctx context.Context, c *dispatcharr.Client, id int) string {
	chs, _, err := m.s.getPlaylist(ctx)
	if err != nil {
		return ""
	}
	var uuid string
	for _, ch := range chs {
		cid, cu, ok := dispatcharr.ChannelFromStreamURL(ch.url)
		if !ok {
			continue
		}
		if cid == id {
			return ch.id
		}
		if cu != "" {
			if uuid == "" {
				if uuid = c.ChannelUUID(ctx, id); uuid == "" {
					return ""
				}
			}
			if strings.EqualFold(cu, uuid) {
				return ch.id
			}
		}
	}
	return ""
}

// idScheme names the stream-ID scheme for source.ItemMover.
const idScheme = "m3u-stream-id"

// MovedItems implements source.ItemMover: channels' IDs from before
// stream IDs (a unique tvg-id, else the URL hash) to their IDs now, by
// the current playlist.
func (s *Source) MovedItems(ctx context.Context) (string, map[string]string, error) {
	chs, _, err := s.getPlaylist(ctx)
	if err != nil {
		return "", nil, err
	}
	return idScheme, movedIDs(chs), nil
}

func (s *Source) ID() string                { return s.id }
func (s *Source) Kind() string              { return "m3u" }
func (s *Source) Identity() source.Identity { return source.Shared }

// Capabilities reports live and play. Guide is reported when a guide URL is
// known: from settings.epg_url immediately, or from the playlist's
// url-tvg/x-tvg-url once the playlist has been parsed. Catchup is reported
// once the playlist has been parsed and some channel declares a catchup
// attribute.
func (s *Source) Capabilities() []source.Capability {
	caps := []source.Capability{source.Live, source.Play}
	if s.effectiveEPGURL() != "" {
		caps = append(caps, source.Guide)
	}
	if s.hasCatchup() {
		caps = append(caps, source.Catchup)
	}
	if s.DVR.Enabled() {
		caps = append(caps, source.Record)
	}
	return caps
}

// effectiveEPGURL returns the guide URL: settings.epg_url when set, otherwise
// the url-tvg/x-tvg-url found in the last parsed playlist.
func (s *Source) effectiveEPGURL() string {
	if s.epgURL != "" {
		return s.epgURL
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.detected
}

func (s *Source) hasCatchup() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ch := range s.channels {
		if ch.catchupType != "" {
			return true
		}
	}
	return false
}

// List returns the channels and their group-title categories.
func (s *Source) List(ctx context.Context, _ source.Viewer, kinds []source.ItemKind) (source.Catalog, error) {
	if !slices.Contains(kinds, source.KindChannel) {
		return source.Catalog{}, nil
	}
	chs, _, err := s.getPlaylist(ctx)
	if err != nil {
		return source.Catalog{}, err
	}
	var cat source.Catalog
	seen := make(map[string]bool)
	for _, ch := range chs {
		cid := categoryID(ch.group)
		if !seen[cid] {
			seen[cid] = true
			cat.Categories = append(cat.Categories, source.Category{
				ID: cid, Kind: source.KindChannel, Name: ch.group,
			})
		}
		cat.Items = append(cat.Items, source.Item{
			ID:       ch.id,
			Kind:     source.KindChannel,
			Title:    ch.name,
			Category: cid,
			Number:   ch.chno,
			Image:    ch.logo,
			EPGID:    ch.epgID,

			CatchupDays: ch.archiveDays(),
		})
	}
	return cat, nil
}

// Open resolves a channel ID from the last parsed playlist (fetching it if
// none is cached) and returns its live stream.
func (s *Source) Open(ctx context.Context, _ source.Viewer, itemID string) (source.Stream, error) {
	chs, _, err := s.getPlaylist(ctx)
	if err != nil {
		return source.Stream{}, err
	}
	for _, ch := range chs {
		if ch.id == itemID {
			return source.Stream{
				URL:      ch.url,
				Header:   s.headers(ch),
				Live:     true,
				DirectOK: directOK(ch.url),
			}, nil
		}
	}
	return source.Stream{}, fmt.Errorf("m3u: channel %q: %w", itemID, source.ErrNotFound)
}

// OpenCatchup opens a past program on a channel that declares catchup. It
// returns source.ErrNotFound when the channel has no catchup (or the requested
// start falls outside the channel's catchup-days archive).
func (s *Source) OpenCatchup(ctx context.Context, _ source.Viewer, channelID string, start time.Time, length time.Duration) (source.Stream, error) {
	chs, _, err := s.getPlaylist(ctx)
	if err != nil {
		return source.Stream{}, err
	}
	for _, ch := range chs {
		if ch.id != channelID {
			continue
		}
		if !ch.replayable(start, s.now()) {
			return source.Stream{}, fmt.Errorf("m3u: channel %q has no catchup for %s: %w", channelID, start.UTC().Format(time.RFC3339), source.ErrNotFound)
		}
		u, ok := catchupURL(ch, start, start.Add(length))
		if !ok {
			return source.Stream{}, fmt.Errorf("m3u: channel %q has no catchup: %w", channelID, source.ErrNotFound)
		}
		return source.Stream{
			URL:      u,
			Header:   s.headers(ch),
			Duration: length,
			Live:     false,
			DirectOK: directOK(u),
		}, nil
	}
	return source.Stream{}, fmt.Errorf("m3u: channel %q: %w", channelID, source.ErrNotFound)
}

// Guide returns programs overlapping [from, to). The guide is fetched once
// and its parse cached for guideTTL; queries filter the cached programs.
func (s *Source) Guide(ctx context.Context, _ source.Viewer, from, to time.Time) ([]source.Programme, error) {
	epgURL := s.effectiveEPGURL()
	if epgURL == "" {
		return nil, errors.New("m3u: no guide URL configured")
	}
	if s.epgURL == "" {
		// The playlist named this URL, not the admin: check it like a stream.
		if err := source.CheckURL(ctx, epgURL, s.policy); err != nil {
			// err can quote the URL, which may hold credentials.
			return nil, errors.New("m3u: the guide URL the playlist names is not allowed")
		}
	}
	progs, err := s.getGuide(ctx, epgURL)
	if err != nil {
		return nil, err
	}
	var out []source.Programme
	for _, p := range progs {
		if p.Stop.After(from) && p.Start.Before(to) {
			out = append(out, p)
		}
	}
	return out, nil
}

// headers returns the headers to send when reading a channel's stream:
// the EXTVLCOPT values take precedence over the configured user agent.
func (s *Source) headers(ch channel) http.Header {
	h := make(http.Header)
	ua := ch.userAgent
	if ua == "" {
		ua = s.userAgent
	}
	if ua != "" {
		h.Set("User-Agent", ua)
	}
	if ch.referer != "" {
		h.Set("Referer", ch.referer)
	}
	return h
}

// getPlaylist returns the parsed playlist, fetching it on first use or once
// it is older than playlistTTL. One goroutine fetches at a time; others wait
// and then reuse the result.
func (s *Source) getPlaylist(ctx context.Context) ([]channel, string, error) {
	if chs, det, ok := s.cachedPlaylist(); ok {
		return chs, det, nil
	}
	s.fetchMu.Lock()
	defer s.fetchMu.Unlock()
	if chs, det, ok := s.cachedPlaylist(); ok {
		return chs, det, nil
	}
	chs, det, err := s.fetchAndParsePlaylist(ctx)
	if err != nil {
		return nil, "", err
	}
	s.mu.Lock()
	s.channels = chs
	s.detected = det
	s.playlistAt = time.Now()
	s.mu.Unlock()
	return chs, det, nil
}

func (s *Source) cachedPlaylist() ([]channel, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fresh(s.playlistAt, playlistTTL) {
		return s.channels, s.detected, true
	}
	return nil, "", false
}

func (s *Source) fetchAndParsePlaylist(ctx context.Context) ([]channel, string, error) {
	resp, err := s.get(ctx, s.url)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	body, err := readCapped(resp.Body, playlistMax)
	if err != nil {
		if errors.Is(err, errTooLarge) {
			return nil, "", fmt.Errorf("m3u: playlist from %s exceeds %d bytes: %w", redact(s.url), playlistMax, source.ErrUnavailable)
		}
		return nil, "", fmt.Errorf("m3u: reading playlist %s: %w", redact(s.url), source.ErrUnavailable)
	}
	chs, epg, ok := parsePlaylist(body, 500_000)
	if !ok {
		return nil, "", fmt.Errorf("m3u: too many channels: %w", source.ErrUnavailable)
	}
	return chs, epg, nil
}

// getGuide returns the parsed guide for epgURL, fetching it on first use or
// once it is older than guideTTL.
func (s *Source) getGuide(ctx context.Context, epgURL string) ([]source.Programme, error) {
	if progs, ok := s.cachedGuide(epgURL); ok {
		return progs, nil
	}
	s.guideFetch.Lock()
	defer s.guideFetch.Unlock()
	if progs, ok := s.cachedGuide(epgURL); ok {
		return progs, nil
	}
	progs, err := s.fetchGuide(ctx, epgURL)
	if err != nil {
		return nil, err
	}
	s.guideMu.Lock()
	s.progs = progs
	s.guideAt = time.Now()
	s.guideTo = epgURL
	s.guideMu.Unlock()
	return progs, nil
}

func (s *Source) cachedGuide(epgURL string) ([]source.Programme, bool) {
	s.guideMu.Lock()
	defer s.guideMu.Unlock()
	if s.guideTo == epgURL && fresh(s.guideAt, guideTTL) {
		return s.progs, true
	}
	return nil, false
}

// get performs a GET for a URL the adapter itself fetches, with the
// configured user agent. Network and HTTP error responses wrap
// source.ErrUnavailable; URLs in errors are redacted.
func (s *Source) get(ctx context.Context, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("m3u: request %s: %w", redact(rawURL), source.ErrUnavailable)
	}
	ua := s.userAgent
	if ua == "" {
		ua = "reeltinee"
	}
	req.Header.Set("User-Agent", ua)
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("m3u: fetch %s: %w", redact(rawURL), source.ErrUnavailable)
	}
	if resp.StatusCode >= 400 {
		resp.Body.Close()
		return nil, fmt.Errorf("m3u: fetch %s: HTTP %d: %w", redact(rawURL), resp.StatusCode, source.ErrUnavailable)
	}
	return resp, nil
}

// checkHTTPURL reports whether raw is an http(s) URL with a host.
func checkHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%q is not a valid URL", redact(raw))
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("want http(s) URL, got %q", redact(raw))
	}
	if u.Host == "" {
		return fmt.Errorf("URL has no host: %q", redact(raw))
	}
	return nil
}

// directOK reports whether a device may read raw directly: the URL must not
// carry userinfo (credentials) or a query string (often a signed token).
func directOK(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.User == nil && u.RawQuery == ""
}

// readCapped reads up to max bytes, returning errTooLarge when exceeded.
func readCapped(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, errTooLarge
	}
	return b, nil
}

func fresh(at time.Time, ttl time.Duration) bool {
	return !at.IsZero() && time.Since(at) < ttl
}
