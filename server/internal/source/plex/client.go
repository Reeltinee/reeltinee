package plex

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

// ErrTokenRejected: the server refused Reeltinee's token (HTTP 401). It is
// returned together with source.ErrUnavailable, so callers that only know
// the source contract treat it as the source failing.
var ErrTokenRejected = errors.New("token rejected")

const (
	// maxBody caps any one API response. A page of 500 items with their
	// Guid and Genre lists is a few hundred kilobytes.
	maxBody = 32 << 20
	// requestTimeout bounds each API call (never a stream: streams are
	// read by FFmpeg through the relay, not by this client).
	requestTimeout = 30 * time.Second
	// pageSize is how many items one container request asks for.
	pageSize = 500
	// maxPages stops a server that keeps answering full pages.
	maxPages = 2000
)

// client talks to one server with one token.
type client struct {
	base     string // scheme://host[:port][/prefix], no trailing slash
	baseURL  *url.URL
	token    string
	clientID string
	version  string
	http     *http.Client
}

// setAuth puts the token and Reeltinee's client headers on h. The token goes
// only in request headers and Stream.Header, never in a URL, error or log.
func (c *client) setAuth(h http.Header) {
	h.Set("X-Plex-Token", c.token)
	h.Set("X-Plex-Client-Identifier", c.clientID)
	h.Set("X-Plex-Product", "Reeltinee")
	h.Set("X-Plex-Version", c.version)
	h.Set("X-Plex-Device-Name", "Reeltinee Server")
}

// onServer reports whether u is on this server: its scheme, host and port,
// under its base path, at the image transcoder or in the library.
func (c *client) onServer(u *url.URL) bool {
	b := c.baseURL
	if !strings.EqualFold(u.Scheme, b.Scheme) || !strings.EqualFold(u.Hostname(), b.Hostname()) || port(u) != port(b) {
		return false
	}
	p := strings.TrimPrefix(u.Path, strings.TrimRight(b.Path, "/"))
	return p == "/photo/:/transcode" || strings.HasPrefix(p, "/library/metadata/")
}

func port(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

// validKey checks a ratingKey or section key: Plex's are decimal numbers.
// Anything else is not an item: it would otherwise land in a request path.
func validKey(k string) bool {
	if n := len(k); n == 0 || n > 19 {
		return false
	}
	for i := 0; i < len(k); i++ {
		if k[i] < '0' || k[i] > '9' {
			return false
		}
	}
	return true
}

// validPartKey checks a Media Part key, /library/parts/{id}/{ts}/file.ext
// (the file name part varies by server version), before it becomes a
// stream URL on the server.
func validPartKey(k string) bool {
	rest, ok := strings.CutPrefix(k, "/library/parts/")
	if !ok || len(k) > 512 {
		return false
	}
	id, _, _ := strings.Cut(rest, "/")
	if !validKey(id) {
		return false
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || c == '/' || c == '.' || c == '-' || c == '_') {
			return false
		}
	}
	return !strings.Contains(rest, "..") && !strings.Contains(rest, "//")
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// get makes one API request; out receives the JSON response.
func (c *client) get(ctx context.Context, path string, q url.Values, out any) error {
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	op := "plex GET " + path // for errors: no query, no token

	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	c.setAuth(req.Header)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		// *url.Error repeats the URL; it holds no token, but keep the
		// message to the operation and the cause.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("%s: %w: %w", op, err, source.ErrUnavailable)
	}
	defer resp.Body.Close()

	switch s := resp.StatusCode; {
	case s >= 200 && s < 300:
	case s == http.StatusUnauthorized:
		return fmt.Errorf("%s: %w: %w", op, ErrTokenRejected, source.ErrUnavailable)
	case s == http.StatusNotFound, s == http.StatusBadRequest, s == http.StatusForbidden:
		return fmt.Errorf("%s: HTTP %d: %w", op, s, source.ErrNotFound)
	case s >= 500 || s == http.StatusTooManyRequests:
		return fmt.Errorf("%s: HTTP %d: %w", op, s, source.ErrUnavailable)
	default:
		return fmt.Errorf("%s: HTTP %d", op, s)
	}

	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return fmt.Errorf("%s: reading response: %w: %w", op, err, source.ErrUnavailable)
	}
	if len(b) > maxBody {
		return fmt.Errorf("%s: response over %d bytes: %w", op, maxBody, source.ErrUnavailable)
	}
	if out == nil || len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		// Without Accept: application/json honoured (a proxy in front, a
		// very old server) the answer is XML.
		return fmt.Errorf("%s: decoding response: %w: %w", op, err, source.ErrUnavailable)
	}
	return nil
}

// paged reads a container page by page and returns every item.
func (c *client) paged(ctx context.Context, path string, q url.Values) ([]metadata, error) {
	var all []metadata
	seen := map[string]bool{}
	for page, start := 0, 0; page < maxPages; page++ {
		pq := url.Values{}
		for k, vs := range q {
			pq[k] = vs
		}
		pq.Set("X-Plex-Container-Start", strconv.Itoa(start))
		pq.Set("X-Plex-Container-Size", strconv.Itoa(pageSize))
		var res container
		if err := c.get(ctx, path, pq, &res); err != nil {
			return nil, err
		}
		got := res.MediaContainer.Metadata
		for _, m := range got {
			// Paging over a changing library can repeat an item.
			if !seen[m.RatingKey] {
				seen[m.RatingKey] = true
				all = append(all, m)
			}
		}
		start += len(got)
		total := res.MediaContainer.TotalSize
		if len(got) < pageSize || (total > 0 && start >= total) {
			return all, nil
		}
	}
	return nil, fmt.Errorf("plex: more than %d pages: %w", maxPages, source.ErrUnavailable)
}
