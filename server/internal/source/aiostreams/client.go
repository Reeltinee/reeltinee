package aiostreams

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

const (
	// maxBody caps any one response but a catalog search's, and is the
	// largest kept in the cache.
	maxBody = 8 << 20
	// maxSearchBody caps a catalog search's response. A TMDB search
	// catalog's answer to a short word ("man") can run past maxBody; one
	// that does is used but not cached (the search that asked keeps its
	// results, sourcesearch.go).
	maxSearchBody = 32 << 20
	// cacheMax bounds the cached responses.
	cacheMax = 500
)

// client makes the source's requests to the addon. Every request reads
// the manifest URL from the environment afresh; errors name the request
// (the resource and its IDs), never its URL.
type client struct {
	env  string
	http *http.Client
	now  func() time.Time

	mu    sync.Mutex
	cache map[string]cached
	// flights are the cacheable requests under way, by URL: another
	// asking for the same waits for that one's answer instead (Home asks
	// for the manifest and the plain catalog pages from several rows at
	// once).
	flights map[string]*flight
}

// flight is a request under way; body and err are set once done is closed.
type flight struct {
	done chan struct{}
	body []byte
	err  error
}

// cached is a response kept until a time.
type cached struct {
	body  []byte
	until time.Time
}

func newClient(env string, hc *http.Client) *client {
	return &client{env: env, http: hc, now: time.Now, cache: map[string]cached{}, flights: map[string]*flight{}}
}

// base is the addon's base URL: the manifest URL, from the environment,
// less /manifest.json.
func (c *client) base() (string, error) {
	raw := strings.TrimSpace(os.Getenv(c.env))
	if raw == "" {
		return "", fmt.Errorf("aiostreams: %s is not set: %w", c.env, source.ErrUnavailable)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || !strings.HasSuffix(u.Path, "/manifest.json") {
		return "", fmt.Errorf("aiostreams: %s is not an http(s) URL ending in /manifest.json: %w", c.env, source.ErrUnavailable)
	}
	return strings.TrimSuffix(raw, "/manifest.json"), nil
}

// manifest reads the addon's manifest.
func (c *client) manifest(ctx context.Context) (manifestDTO, error) {
	var m manifestDTO
	err := c.get(ctx, "manifest", "/manifest.json", true, &m)
	return m, err
}

// catalog reads one catalog, searched for query unless it is empty, as
// items.
func (c *client) catalog(ctx context.Context, cat catalogDTO, query string) ([]source.Item, error) {
	var extra []extraArg
	if query != "" {
		extra = []extraArg{{"search", query}}
	}
	items, _, err := c.page(ctx, cat, extra)
	return items, err
}

// extraArg is one of a catalog request's extras: genre=Drama, skip=100.
type extraArg struct{ name, value string }

// page reads one page of a catalog with extra, as items, and n, how many
// the addon listed (some may not be items).
func (c *client) page(ctx context.Context, cat catalogDTO, extra []extraArg) (items []source.Item, n int, err error) {
	path := "/catalog/" + url.PathEscape(cat.Type) + "/" + url.PathEscape(cat.ID)
	op := "catalog " + cat.Type + "/" + cat.ID
	if len(extra) > 0 {
		args := make([]string, len(extra))
		for i, e := range extra {
			args[i] = e.name + "=" + extraEscaper.Replace(url.PathEscape(e.value))
			op += " " + e.name
		}
		path += "/" + strings.Join(args, "&")
	}
	lim := limits{requestTimeout, maxBody}
	if slices.ContainsFunc(extra, func(e extraArg) bool { return e.name == "search" }) {
		lim = limits{searchTimeout, maxSearchBody}
	}
	var res catalogResponse
	if err := c.getWithin(ctx, op, path+".json", lim, &res); err != nil {
		return nil, 0, err
	}
	items = make([]source.Item, 0, len(res.Metas))
	for _, m := range res.Metas {
		if it, ok := m.item(cat.kind()); ok {
			items = append(items, it)
		}
	}
	return items, len(res.Metas), nil
}

// extraEscaper escapes what separates extras, which a path segment keeps.
var extraEscaper = strings.NewReplacer("&", "%26", "=", "%3D")

// meta reads a film's or series' full meta; ErrNotFound when the addon
// has none.
func (c *client) meta(ctx context.Context, typ, id string) (metaDTO, error) {
	var res metaResponse
	if err := c.get(ctx, "meta "+typ, "/meta/"+typ+"/"+url.PathEscape(id)+".json", true, &res); err != nil {
		return metaDTO{}, err
	}
	if res.Meta == nil || res.Meta.ID == "" {
		return metaDTO{}, fmt.Errorf("aiostreams: meta %s: none: %w", typ, source.ErrNotFound)
	}
	if res.Meta.ID != id {
		// An addon may answer for an ID under another of its own (an IMDb
		// ID for a TMDB one); the item stays the one asked for.
		if res.Meta.IMDbID == "" && imdbID.MatchString(res.Meta.ID) {
			res.Meta.IMDbID = res.Meta.ID
		}
		res.Meta.ID = id
	}
	return *res.Meta, nil
}

// streams lists a film's or episode's streams, in the addon's order.
// They are never cached: play links can expire.
func (c *client) streams(ctx context.Context, typ, id string) ([]streamDTO, error) {
	var res streamResponse
	err := c.get(ctx, "streams "+typ, "/stream/"+typ+"/"+url.PathEscape(id)+".json", false, &res)
	return res.Streams, err
}

// get requests base+path and decodes the answer into out, from the cache
// when keep is set and the answer is fresh there (or shared with the same
// request under way). op names the request in errors.
//
// A kept request runs on its own, for up to requestTimeout (a catalog
// search: searchTimeout, getWithin), whether or not its callers wait that
// long: a search that gives up first (a source's share of a search is
// shorter than requestTimeout) still leaves the answer cached for the next
// (unless it is over maxBody: fly). A cold start's first manifest read
// could otherwise be cut short by every search until something more
// patient (Home) read it.
func (c *client) get(ctx context.Context, op, path string, keep bool, out any) error {
	if !keep {
		return c.getWithin(ctx, op, path, limits{}, out)
	}
	return c.getWithin(ctx, op, path, limits{requestTimeout, maxBody}, out)
}

// limits bound a kept request: how long it may take, and how large its
// answer may be.
type limits struct {
	timeout time.Duration
	max     int
}

// getWithin is get, kept within lim; a zero lim is a request not kept.
func (c *client) getWithin(ctx context.Context, op, path string, lim limits, out any) error {
	keep := lim != limits{}
	op = "aiostreams: " + op
	base, err := c.base()
	if err != nil {
		return err
	}
	key := base + path
	if !keep {
		b, err := c.fetch(ctx, op, base, key, limits{streamsTimeout, maxBody})
		if err != nil {
			return err
		}
		return decode(op, b, out)
	}
	if b, ok := c.cached(key); ok {
		return decode(op, b, out)
	}
	c.mu.Lock()
	f, ok := c.flights[key]
	if !ok {
		f = &flight{done: make(chan struct{})}
		c.flights[key] = f
		go c.fly(context.WithoutCancel(ctx), op, base, key, lim, reflect.TypeOf(out).Elem(), f)
	}
	c.mu.Unlock()
	select {
	case <-f.done:
	case <-ctx.Done():
		return fmt.Errorf("%s: %s: %w", op, scrub(ctx.Err(), base), source.ErrUnavailable)
	}
	if f.err != nil {
		return f.err
	}
	return decode(op, f.body, out)
}

// fly makes the kept request f for key, and caches its answer if it
// decodes as typ and isn't empty: an addon still warming up answers with
// no catalogs or no metas, and asking again soon may find more. An answer
// over maxBody (a catalog search's may be) isn't cached either.
func (c *client) fly(ctx context.Context, op, base, key string, lim limits, typ reflect.Type, f *flight) {
	f.body, f.err = c.fetch(ctx, op, base, key, lim)
	if f.err == nil && len(f.body) <= maxBody {
		v := reflect.New(typ).Interface()
		if f.err = decode(op, f.body, v); f.err == nil {
			if e, ok := v.(interface{ empty() bool }); !ok || !e.empty() {
				c.put(key, f.body)
			}
		}
	}
	c.mu.Lock()
	delete(c.flights, key)
	c.mu.Unlock()
	close(f.done)
}

// fetch requests key (base and a path), for up to lim.timeout, and reads
// the answer, of up to lim.max bytes.
func (c *client) fetch(ctx context.Context, op, base, key string, lim limits) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, lim.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, key, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: bad request: %w", op, source.ErrUnavailable)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %s: %w", op, scrub(err, base), source.ErrUnavailable)
	}
	defer resp.Body.Close()
	switch s := resp.StatusCode; {
	case s >= 200 && s < 300:
	case s == http.StatusNotFound:
		return nil, fmt.Errorf("%s: HTTP %d: %w", op, s, source.ErrNotFound)
	default:
		return nil, fmt.Errorf("%s: HTTP %d: %w", op, s, source.ErrUnavailable)
	}
	if resp.ContentLength > int64(lim.max) {
		return nil, fmt.Errorf("%s: response over %d bytes: %w", op, lim.max, source.ErrUnavailable)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, int64(lim.max)+1))
	if err != nil {
		return nil, fmt.Errorf("%s: reading response: %s: %w", op, scrub(err, base), source.ErrUnavailable)
	}
	if len(b) > lim.max {
		return nil, fmt.Errorf("%s: response over %d bytes: %w", op, lim.max, source.ErrUnavailable)
	}
	if !source.JSONWithinLimit(b, 100_000) {
		return nil, fmt.Errorf("%s: too many response entries: %w", op, source.ErrUnavailable)
	}
	return b, nil
}

func decode(op string, b []byte, out any) error {
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("%s: decoding response: %w", op, source.ErrUnavailable)
	}
	return nil
}

// scrub is err's message with no trace of the addon's URL: a *url.Error
// quotes the request's, and anything else that might is cut back to its
// cause. A deadline reads as a timeout.
func scrub(err error, base string) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timed out"
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	msg := err.Error()
	if u, perr := url.Parse(base); perr == nil && u.Path != "" && u.Path != "/" {
		if strings.Contains(msg, u.Path) || strings.Contains(msg, u.EscapedPath()) {
			return "request failed"
		}
	}
	if strings.Contains(msg, base) {
		return "request failed"
	}
	return msg
}

func (c *client) cached(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.cache[key]
	if !ok || c.now().After(e.until) {
		return nil, false
	}
	return e.body, true
}

func (c *client) put(key string, b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if len(c.cache) >= cacheMax {
		for k, e := range c.cache {
			if now.After(e.until) {
				delete(c.cache, k)
			}
		}
		if len(c.cache) >= cacheMax {
			clear(c.cache)
		}
	}
	c.cache[key] = cached{body: b, until: now.Add(cacheTTL)}
}
