package jellyfin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// ErrKeyRejected: the server refused Reeltinee's API key (HTTP 401). It is
// returned together with source.ErrUnavailable, so callers that only know
// the source contract treat it as the source failing.
var ErrKeyRejected = errors.New("api key rejected")

const (
	// ticksPerSecond: Jellyfin (and Emby) count time in 100 ns ticks.
	ticksPerSecond = 10_000_000
	// maxBody caps any one API response. A page of 500 items with the
	// fields we ask for is well under a megabyte.
	maxBody = 32 << 20
	// requestTimeout bounds each API call (never a stream: streams are
	// read by FFmpeg, not by this client).
	requestTimeout = 30 * time.Second
	// pageSize is how many items one /Items request asks for.
	pageSize = 500
	// maxPages stops a server that keeps answering full pages.
	maxPages = 2000
)

// ticks converts a duration to ticks, and fromTicks back.
func ticks(d time.Duration) int64     { return int64(d / (time.Second / ticksPerSecond)) }
func fromTicks(t int64) time.Duration { return time.Duration(t) * (time.Second / ticksPerSecond) }

// endpoint is an API operation, independent of where a flavor puts it.
type endpoint int

const (
	epViews         endpoint = iota // the user's libraries
	epItems                         // an item query
	epItem                          // one item, with the user's data
	epSeasons                       // a series' seasons
	epEpisodes                      // a series' episodes
	epPlaybackInfo                  // an item's media sources
	epUserData                      // the user's data for an item (write)
	epPlayed                        // the user's played mark (mark played or unplayed)
	epFavorite                      // mark (POST) or unmark (DELETE) a favorite
	epStream                        // the original file, for FFmpeg
	epSegments                      // an item's media segments; Jellyfin only
	epSimilar                       // items like an item
	epLocalTrailers                 // an item's trailer files
	epNextUp                        // the next episode of each series the user watches
	epXRay                          // who is on screen in a media source; the X-Ray plugin's, Jellyfin only
)

// flavor is what differs between Jellyfin and Emby (which Jellyfin forked
// from); emby.go has Emby's, with the API facts behind it. They differ in:
//
//   - user scoping: Emby puts the user in the path (/Users/{u}/Views,
//     /Users/{u}/Items, /Users/{u}/Items/{id}, /Users/{u}/FavoriteItems/{id});
//     Jellyfin 10.9+ takes userId as a query parameter on the same
//     operations (/UserViews, /Items, /Items/{id}, /UserFavoriteItems/{id});
//   - item IDs: Jellyfin's are GUIDs; Emby's have been decimal numbers
//     since 3.6 (users are still GUIDs);
//   - writing progress: Jellyfin has POST /UserItems/{id}/UserData with
//     optional fields; Emby marks played with /Users/{u}/PlayedItems/{id}
//     and its UserData write takes the whole UserItemDataDto. Both take
//     DELETE on their PlayedItems endpoint to clear the played mark
//     (Jellyfin 10.9+ has /UserPlayedItems/{id}?userId=);
//   - the key: both take the MediaBrowser Authorization header; Emby
//     documents X-Emby-Token for API keys, so it gets that too;
//   - streaming: Emby documents PlaySessionId as required on /Videos;
//   - segments: Jellyfin 10.10+ has GET /MediaSegments/{id}; Emby keeps
//     intro and credits markers among an item's chapters.
//
// Item DTOs (BaseItemDto, UserItemDataDto, PlaybackInfoResponse) share names.
type flavor struct {
	name string // the source kind, and the prefix of errors: "jellyfin"
	// path places the user and item for an operation. item is already
	// validated and normalized; user is a validated user ID.
	path func(ep endpoint, user, item string) (string, url.Values)
	// id checks a user or item ID and returns it in the form paths use.
	id func(string) (string, bool)
	// progress writes the viewer's place in an item: played, or at ticks.
	progress func(ctx context.Context, c *client, v source.Viewer, item string, played bool, at int64, idle bool, watched string) error
	// segments reads where an item's intro, recap and credits are.
	segments func(ctx context.Context, c *client, v source.Viewer, item string) ([]source.Segment, error)
	// trickplay: the server makes trickplay thumbnails (Jellyfin 10.9+).
	trickplay bool
	// xray: the server can have the X-Ray plugin (onscreen.go).
	xray bool
	// tokenHeader, if set, carries the key too, beside Authorization.
	tokenHeader string
	// playSession puts PlaybackInfo's PlaySessionId on stream URLs.
	playSession bool
}

var jellyfinFlavor = flavor{
	name:      "jellyfin",
	id:        normID,
	progress:  jellyfinProgress,
	segments:  jellyfinSegments,
	trickplay: true,
	xray:      true,
	path: func(ep endpoint, user, item string) (string, url.Values) {
		q := url.Values{}
		if user != "" {
			q.Set("userId", user)
		}
		switch ep {
		case epViews:
			return "/UserViews", q
		case epItems:
			return "/Items", q
		case epItem:
			return "/Items/" + item, q
		case epSeasons:
			return "/Shows/" + item + "/Seasons", q
		case epEpisodes:
			return "/Shows/" + item + "/Episodes", q
		case epPlaybackInfo:
			return "/Items/" + item + "/PlaybackInfo", q
		case epUserData:
			return "/UserItems/" + item + "/UserData", q
		case epPlayed:
			// Jellyfin 10.9+'s played endpoint; the legacy
			// /Users/{userId}/PlayedItems/{id} says the same.
			return "/UserPlayedItems/" + item, q
		case epFavorite:
			return "/UserFavoriteItems/" + item, q
		case epStream:
			// Authorized by the key in the header; the user was checked
			// by PlaybackInfo just before.
			return "/Videos/" + item + "/stream", url.Values{}
		case epSegments:
			// The spec names no userId here; Jellyfin ignores it, and it
			// keeps the request scoped like the rest.
			return "/MediaSegments/" + item, q
		case epSimilar:
			return "/Items/" + item + "/Similar", q
		case epLocalTrailers:
			return "/Items/" + item + "/LocalTrailers", q
		case epNextUp:
			return "/Shows/NextUp", q
		case epXRay:
			// The plugin takes no userId: it goes by the key, which it
			// treats as an admin. OnScreen checks the viewer first.
			return "/XRay/Items/" + item, url.Values{}
		}
		panic("jellyfin: unknown endpoint")
	},
}

// client talks to one server with one API key, always as a given user.
type client struct {
	flavor   flavor
	base     string // scheme://host[:port][/prefix], no trailing slash
	key      string
	deviceID string
	version  string
	http     *http.Client
}

// authorization is the header value that carries the key. It goes only in
// request headers and Stream.Header, never in a URL, error or log.
func (c *client) authorization() string {
	return fmt.Sprintf(`MediaBrowser Client="Reeltinee", Device="Reeltinee Server", DeviceId=%q, Version=%q, Token=%q`,
		c.deviceID, c.version, c.key)
}

// setAuth puts the key's headers on h.
func (c *client) setAuth(h http.Header) {
	h.Set("Authorization", c.authorization())
	if c.flavor.tokenHeader != "" {
		h.Set(c.flavor.tokenHeader, c.key)
	}
}

// normID checks a server item ID (32 hex digits, or a dashed GUID) and
// returns it as 32 lowercase hex digits. Anything else is not an item: it
// would otherwise land in a request path.
func normID(id string) (string, bool) {
	switch len(id) {
	case 32:
	case 36:
		for _, i := range []int{8, 13, 18, 23} {
			if id[i] != '-' {
				return "", false
			}
		}
		id = id[:8] + id[9:13] + id[14:18] + id[19:23] + id[24:]
	default:
		return "", false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
			return "", false
		}
	}
	return strings.ToLower(id), true
}

// user returns the viewer's validated server user ID.
func (c *client) user(v source.Viewer) (string, error) {
	if v.Account == "" {
		return "", fmt.Errorf("%s: %w", c.flavor.name, source.ErrNoAccount)
	}
	u, ok := c.flavor.id(v.Account)
	if !ok {
		return "", fmt.Errorf("%s: account is not a user ID: %w", c.flavor.name, source.ErrNoAccount)
	}
	return u, nil
}

// itemID validates an item ID for a path; an invalid one is not found.
func (c *client) itemID(id string) (string, error) {
	n, ok := c.flavor.id(id)
	if !ok {
		return "", fmt.Errorf("%s: item %q: %w", c.flavor.name, truncate(id, 64), source.ErrNotFound)
	}
	return n, nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// call makes one API request as the viewer. Every request is scoped to the
// viewer's user: without an account, nothing is sent. extra is merged into
// the query; body, if not nil, is sent as JSON; out, if not nil, receives
// the JSON response.
func (c *client) call(ctx context.Context, method string, ep endpoint, v source.Viewer, item string, extra url.Values, body, out any) error {
	user, err := c.user(v)
	if err != nil {
		return err
	}
	path, q := c.flavor.path(ep, user, item)
	for k, vs := range extra {
		q[k] = vs
	}
	return c.do(ctx, method, path, q, body, out)
}

// do makes one request to path on the server with Reeltinee's key. call is
// the way for anything a viewer sees; do alone is for the few admin calls
// that act for no viewer (the SSO plugin's lookup, sso.go).
func (c *client) do(ctx context.Context, method, path string, q url.Values, body, out any) error {
	b, err := c.raw(ctx, method, path, q, body, maxBody)
	if err != nil {
		return err
	}
	if out == nil || len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("%s: decoding response: %w: %w", c.flavor.name+" "+method+" "+path, err, source.ErrUnavailable)
	}
	return nil
}

// raw is do without decoding: it returns the response body, at most limit
// bytes (more is an error).
func (c *client) raw(ctx context.Context, method, path string, q url.Values, body any, limit int) ([]byte, error) {
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	op := c.flavor.name + " " + method + " " + path // for errors: no query, no key

	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		rd = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	c.setAuth(req.Header)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// *url.Error repeats the URL; it holds no key, but keep the
		// message to the operation and the cause.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("%s: %w: %w", op, err, source.ErrUnavailable)
	}
	defer resp.Body.Close()

	switch s := resp.StatusCode; {
	case s >= 200 && s < 300:
	case s == http.StatusUnauthorized:
		return nil, fmt.Errorf("%s: %w: %w", op, ErrKeyRejected, source.ErrUnavailable)
	case s == http.StatusNotFound, s == http.StatusBadRequest, s == http.StatusForbidden:
		// Jellyfin answers 404 for an item the user may not see, 400 for
		// an ID it can't parse and 403 for a library the user lacks.
		return nil, fmt.Errorf("%s: HTTP %d: %w", op, s, source.ErrNotFound)
	case s >= 500 || s == http.StatusTooManyRequests:
		return nil, fmt.Errorf("%s: HTTP %d: %w", op, s, source.ErrUnavailable)
	default:
		return nil, fmt.Errorf("%s: HTTP %d", op, s)
	}

	b, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("%s: reading response: %w: %w", op, err, source.ErrUnavailable)
	}
	if len(b) > limit {
		return nil, fmt.Errorf("%s: response over %d bytes: %w", op, limit, source.ErrUnavailable)
	}
	return b, nil
}

// items runs an item query page by page and returns every item.
func (c *client) items(ctx context.Context, ep endpoint, v source.Viewer, item string, q url.Values) ([]itemDTO, error) {
	var all []itemDTO
	seen := map[string]bool{}
	for page, start := 0, 0; page < maxPages; page++ {
		pq := url.Values{}
		for k, vs := range q {
			pq[k] = vs
		}
		pq.Set("startIndex", strconv.Itoa(start))
		pq.Set("limit", strconv.Itoa(pageSize))
		var res queryResult
		if err := c.call(ctx, http.MethodGet, ep, v, item, pq, nil, &res); err != nil {
			return nil, err
		}
		for _, it := range res.Items {
			// Paging over a changing library can repeat an item.
			if !seen[it.ID] {
				seen[it.ID] = true
				all = append(all, it)
			}
		}
		start += len(res.Items)
		if len(res.Items) < pageSize || (res.TotalRecordCount > 0 && start >= res.TotalRecordCount) {
			return all, nil
		}
	}
	return nil, fmt.Errorf("%s: more than %d pages: %w", c.flavor.name, maxPages, source.ErrUnavailable)
}
