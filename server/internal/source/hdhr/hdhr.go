// Package hdhr is the source adapter for HDHomeRun network tuners.
//
// An HDHomeRun exposes its device description at /discover.json and its
// channel lineup at /lineup.json. The lineup gives each channel a guide
// number, name and (usually) a stream URL; channels marked DRM are skipped.
// A stream URL from the lineup is used only when it points at the configured
// device, so a stale or foreign URL can never make the server read somewhere
// else.
//
// The optional XMLTV guide is matched to the lineup by channel number (the
// XMLTV <lcn> or a numeric display-name), then, when name_match is on, by a
// normalised channel name. The parsed lineup and guide are cached for a
// short time, like the M3U adapter's.
package hdhr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/source/xmltv"
)

const (
	// Kind is the adapter's name in the sources table.
	Kind = "hdhr"
	// lineupTTL is how long discover+lineup are reused before refetching.
	lineupTTL = 10 * time.Minute
	// guideTTL is how long a parsed guide is reused before refetching.
	guideTTL = time.Hour
	// lineupMax caps discover.json and lineup.json at 4 MiB.
	lineupMax = 4 << 20
	// guideMax caps a guide body at 256 MiB uncompressed.
	guideMax = 256 << 20
	// requestTimeout bounds each metadata request, never a stream.
	requestTimeout = 30 * time.Second
	// streamPort is where HDHomeRun serves live MPEG-TS when the lineup's
	// own URL is unusable.
	streamPort = "5004"
)

// guideNumberRE is the only shape a channel number may have: an item ID and
// fallback stream URL both embed it.
var guideNumberRE = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

// errTooLarge is returned when a JSON body exceeds its size cap.
var errTooLarge = errors.New("body too large")

// settings is the adapter's own JSON from the sources table.
type settings struct {
	URL      string `json:"url"`
	GuideURL string `json:"guide_url"`
	// NameMatch enables the fallback match on normalised channel names.
	NameMatch bool `json:"name_match"`
}

// Source is one HDHomeRun tuner.
type Source struct {
	id        string
	base      string // scheme://host[:port][/path], no trailing slash
	host      string // the configured device's host name
	guideURL  string
	nameMatch bool
	http      *http.Client
	policy    source.URLPolicy
	now       func() time.Time

	mu       sync.Mutex
	channels []channel
	lineupAt time.Time
	tuners   int // discover.json's TunerCount, from the last lineup fetch

	guideMu sync.Mutex
	guide   xmltv.Guide
	guideAt time.Time

	fetchMu    sync.Mutex // serializes discover/lineup fetches
	guideFetch sync.Mutex // serializes guide fetches
}

// discover is /discover.json. Only LineupURL is used for playback, but the
// identity fields are decoded so a malformed device response fails early.
type discover struct {
	DeviceID     string `json:"DeviceID"`
	FriendlyName string `json:"FriendlyName"`
	ModelNumber  string `json:"ModelNumber"`
	TunerCount   int    `json:"TunerCount"`
	LineupURL    string `json:"LineupURL"`
}

// lineupChannel is one entry in /lineup.json.
type lineupChannel struct {
	GuideNumber string `json:"GuideNumber"`
	GuideName   string `json:"GuideName"`
	URL         string `json:"URL"`
	HD          int    `json:"HD"`
	DRM         int    `json:"DRM"`
	Favorite    int    `json:"Favorite"`
	VideoCodec  string `json:"VideoCodec"`
	AudioCodec  string `json:"AudioCodec"`
}

// channel is a validated lineup entry.
type channel struct {
	number string // GuideNumber, matching guideNumberRE
	name   string // GuideName
	url    string // raw lineup URL, possibly for another host
	hd     bool
	epgID  string // XMLTV channel ID, when a guide is configured and matched
}

func init() {
	source.Register(Kind, newSource)
}

func newSource(c source.Config) (source.Source, error) {
	var st settings
	if len(c.Settings) > 0 {
		if err := json.Unmarshal(c.Settings, &st); err != nil {
			return nil, fmt.Errorf("hdhr: settings: %w", err)
		}
	}
	base, host, err := checkBaseURL(st.URL)
	if err != nil {
		return nil, fmt.Errorf("hdhr: settings.url: %w", err)
	}
	st.GuideURL = strings.TrimSpace(st.GuideURL)
	if st.GuideURL != "" {
		if err := checkHTTPURL(st.GuideURL); err != nil {
			return nil, fmt.Errorf("hdhr: settings.guide_url: %w", err)
		}
	}
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = source.DefaultHTTPClient()
	}
	return &Source{
		id:        c.ID,
		base:      base,
		host:      host,
		guideURL:  st.GuideURL,
		nameMatch: st.NameMatch,
		http:      httpClient,
		policy:    c.URLPolicy,
		now:       time.Now,
	}, nil
}

// Endpoints implements source.Endpointer: the device's stream port, which
// lineup URLs use, so a device on the LAN is reachable there as well as at
// its settings' URL.
func (s *Source) Endpoints() []string {
	u, err := url.Parse(s.base)
	if err != nil || u.Hostname() == "" {
		return nil
	}
	return []string{u.Scheme + "://" + net.JoinHostPort(u.Hostname(), streamPort) + "/"}
}

func (s *Source) ID() string                { return s.id }
func (s *Source) Kind() string              { return Kind }
func (s *Source) Identity() source.Identity { return source.Shared }

// Capabilities reports live channels, plus guide when guide_url is set.
func (s *Source) Capabilities() []source.Capability {
	caps := []source.Capability{source.Live}
	if s.guideURL != "" {
		caps = append(caps, source.Guide)
	}
	return caps
}

// MaxStreams implements source.StreamLimiter: the device's tuner count,
// as of the last lineup read (0 before one, or if it gives none).
func (s *Source) MaxStreams() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tuners
}

// List returns the tuner's non-DRM channels. With a guide configured, each
// item carries the XMLTV channel ID the guide was matched to.
func (s *Source) List(ctx context.Context, _ source.Viewer, kinds []source.ItemKind) (source.Catalog, error) {
	if !slices.Contains(kinds, source.KindChannel) {
		return source.Catalog{}, nil
	}
	chs, err := s.getLineup(ctx)
	if err != nil {
		return source.Catalog{}, err
	}
	if s.guideURL != "" {
		g, err := s.getGuide(ctx)
		if err != nil {
			return source.Catalog{}, err
		}
		chs = mapGuide(chs, g, s.nameMatch)
	}
	var cat source.Catalog
	seenCat := make(map[string]bool)
	seenItem := make(map[string]bool)
	for _, ch := range chs {
		if seenItem[ch.number] {
			continue
		}
		seenItem[ch.number] = true
		number, err := strconv.ParseFloat(ch.number, 64)
		if err != nil {
			continue
		}
		c := categoryFor(ch.hd)
		if !seenCat[c.ID] {
			seenCat[c.ID] = true
			cat.Categories = append(cat.Categories, c)
		}
		cat.Items = append(cat.Items, source.Item{
			ID:       channelID(ch.number),
			Kind:     source.KindChannel,
			Title:    ch.name,
			Category: c.ID,
			Number:   number,
			EPGID:    ch.epgID,
		})
	}
	return cat, nil
}

// Open returns a channel's live MPEG-TS stream. The lineup URL is used only
// when its host is the configured device; otherwise the stream is built from
// the tuner's usual port. The resulting URL is checked before it is handed
// out.
func (s *Source) Open(ctx context.Context, _ source.Viewer, itemID string) (source.Stream, error) {
	number, ok := channelNumber(itemID)
	if !ok {
		return source.Stream{}, fmt.Errorf("hdhr: channel %q: %w", itemID, source.ErrNotFound)
	}
	chs, err := s.getLineup(ctx)
	if err != nil {
		return source.Stream{}, err
	}
	for _, ch := range chs {
		if ch.number != number {
			continue
		}
		u := s.streamURL(ch)
		if err := source.CheckURL(ctx, u, s.policy); err != nil {
			// The CheckURL error can quote the URL, which may carry a
			// token; keep it out of the adapter's error.
			return source.Stream{}, fmt.Errorf("hdhr: channel %q: stream URL is not allowed", number)
		}
		return source.Stream{
			URL:       u,
			Container: "mpegts",
			Live:      true,
			DirectOK:  directOK(u),
		}, nil
	}
	return source.Stream{}, fmt.Errorf("hdhr: channel %q: %w", itemID, source.ErrNotFound)
}

// channelID is the item ID for a guide number.
func channelID(number string) string { return "ch:" + number }

// channelNumber validates an item ID and returns its guide number.
func channelNumber(itemID string) (string, bool) {
	number, ok := strings.CutPrefix(itemID, "ch:")
	if !ok || !guideNumberRE.MatchString(number) {
		return "", false
	}
	return number, true
}

// categoryFor groups a channel as OTA, with its HD/SD marking.
func categoryFor(hd bool) source.Category {
	if hd {
		return source.Category{ID: "antenna-hd", Kind: source.KindChannel, Name: "Antenna HD"}
	}
	return source.Category{ID: "antenna-sd", Kind: source.KindChannel, Name: "Antenna SD"}
}

// streamURL picks the lineup URL when it belongs to the configured device,
// else builds HDHomeRun's standard live URL on port 5004.
func (s *Source) streamURL(ch channel) string {
	if ch.url != "" {
		if u, err := url.Parse(ch.url); err == nil && strings.EqualFold(u.Hostname(), s.host) {
			return ch.url
		}
	}
	return "http://" + net.JoinHostPort(s.host, streamPort) + "/auto/v" + ch.number
}

// getLineup returns the validated lineup, fetching it on first use or once it
// is older than lineupTTL. One goroutine fetches at a time; others wait and
// then reuse the result.
func (s *Source) getLineup(ctx context.Context) ([]channel, error) {
	if chs, ok := s.cachedLineup(); ok {
		return chs, nil
	}
	s.fetchMu.Lock()
	defer s.fetchMu.Unlock()
	if chs, ok := s.cachedLineup(); ok {
		return chs, nil
	}
	chs, tuners, err := s.fetchLineup(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.channels = chs
	s.lineupAt = s.now()
	s.tuners = tuners
	s.mu.Unlock()
	return chs, nil
}

func (s *Source) cachedLineup() ([]channel, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fresh(s.lineupAt, lineupTTL) {
		return s.channels, true
	}
	return nil, false
}

// fetchLineup reads discover.json and then the lineup it names. It also
// returns the device's tuner count (0 if it gives none).
func (s *Source) fetchLineup(ctx context.Context) ([]channel, int, error) {
	d, err := s.fetchDiscover(ctx)
	if err != nil {
		return nil, 0, err
	}
	lineupURL := s.resolveLineupURL(d.LineupURL)
	body, err := s.getBody(ctx, "lineup", lineupURL, lineupMax)
	if err != nil {
		return nil, 0, err
	}
	var entries []lineupChannel
	if err := json.Unmarshal(body, &entries); err != nil {
		return nil, 0, fmt.Errorf("hdhr: lineup: invalid JSON: %w", source.ErrUnavailable)
	}
	chs := make([]channel, 0, len(entries))
	for _, e := range entries {
		if e.DRM == 1 {
			continue
		}
		number := strings.TrimSpace(e.GuideNumber)
		if !guideNumberRE.MatchString(number) {
			continue
		}
		chs = append(chs, channel{
			number: number,
			name:   strings.TrimSpace(e.GuideName),
			url:    strings.TrimSpace(e.URL),
			hd:     e.HD != 0,
		})
	}
	return chs, max(d.TunerCount, 0), nil
}

func (s *Source) fetchDiscover(ctx context.Context) (discover, error) {
	body, err := s.getBody(ctx, "discover", s.base+"/discover.json", lineupMax)
	if err != nil {
		return discover{}, err
	}
	var d discover
	if err := json.Unmarshal(body, &d); err != nil {
		return discover{}, fmt.Errorf("hdhr: discover: invalid JSON: %w", source.ErrUnavailable)
	}
	return d, nil
}

// resolveLineupURL makes a relative LineupURL absolute against the configured
// base. Like a stream URL, it is followed only to the configured device;
// anything else falls back to the usual /lineup.json.
func (s *Source) resolveLineupURL(raw string) string {
	fallback := s.base + "/lineup.json"
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fallback
	}
	base, err := url.Parse(s.base + "/")
	if err != nil {
		return fallback
	}
	// Checked once resolved: a reference such as //host/x names another
	// host without being absolute.
	r := base.ResolveReference(u)
	if (r.Scheme != "http" && r.Scheme != "https") || r.User != nil || !strings.EqualFold(r.Hostname(), s.host) {
		return fallback
	}
	return r.String()
}

// getBody fetches a metadata URL and caps its body at max bytes.
func (s *Source) getBody(ctx context.Context, op, rawURL string, max int64) ([]byte, error) {
	resp, cancel, err := s.do(ctx, op, rawURL)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer resp.Body.Close()
	body, err := readCapped(resp.Body, max)
	if err != nil {
		if errors.Is(err, errTooLarge) {
			return nil, fmt.Errorf("hdhr: %s response over %d bytes: %w", op, max, source.ErrUnavailable)
		}
		return nil, fmt.Errorf("hdhr: reading %s: %w: %w", op, err, source.ErrUnavailable)
	}
	return body, nil
}

// do performs one GET with the configured client and a per-request timeout.
// Network and HTTP error responses wrap source.ErrUnavailable; the URL is
// kept out of errors because a lineup or guide URL may carry a token.
func (s *Source) do(ctx context.Context, op, rawURL string) (*http.Response, context.CancelFunc, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		cancel()
		return nil, nil, fmt.Errorf("hdhr: %s: %w", op, source.ErrUnavailable)
	}
	req.Header.Set("User-Agent", "reeltinee")
	resp, err := s.http.Do(req)
	if err != nil {
		cancel()
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, nil, fmt.Errorf("hdhr: %s: %w: %w", op, err, source.ErrUnavailable)
	}
	if resp.StatusCode >= 400 {
		resp.Body.Close()
		cancel()
		return nil, nil, fmt.Errorf("hdhr: %s: HTTP %d: %w", op, resp.StatusCode, source.ErrUnavailable)
	}
	return resp, cancel, nil
}

// checkBaseURL validates the configured tuner URL and returns it without a
// trailing slash, plus its host name.
func checkBaseURL(raw string) (base, host string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", errors.New("url is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", errors.New("url is not a URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", "", errors.New("url must be http or https")
	}
	if u.Host == "" {
		return "", "", errors.New("url has no host")
	}
	if u.User != nil {
		return "", "", errors.New("url must not carry credentials")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", "", errors.New("url must be a base URL: no query or fragment")
	}
	return strings.TrimRight(raw, "/"), u.Hostname(), nil
}

// checkHTTPURL reports whether raw is an http(s) URL with a host.
func checkHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("must be an http or https URL")
	}
	if u.Host == "" {
		return errors.New("URL has no host")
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

// fresh reports whether at is within ttl of the adapter's clock.
func (s *Source) fresh(at time.Time, ttl time.Duration) bool {
	return !at.IsZero() && s.now().Sub(at) < ttl
}
