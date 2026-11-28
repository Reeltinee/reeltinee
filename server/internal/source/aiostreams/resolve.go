package aiostreams

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/reeltinee/reeltinee/internal/source"
)

const (
	// maxStreamTries bounds the streams Open tries before giving up.
	maxStreamTries = 3
	// maxHops bounds the redirects a play link may make.
	maxHops = 5
)

// resolve follows a play link's redirects itself, one hop at a time, and
// returns the URL they end at, with the headers to read it with: the
// addon's, while it stays on the link's own origin, else none (as the
// relay sends a source's headers to no other origin).
//
// Every URL, the link's and each Location (resolved against the URL that
// sent it), passes source.CheckURL under the source's policy (so a private
// host must be in its allow_hosts) before it is requested, and the source's
// client checks the address it connects to. Each hop is a GET for the first
// byte (Range: bytes=0-0), as some debrid hosts refuse HEAD; at most 4 KB
// of its body is read. A 2xx ends it; a 4xx or 5xx, a redirect without a Location,
// more than maxHops redirects or a refused URL fails it. Errors name the
// hop, never a URL.
func (s *Source) resolve(ctx context.Context, raw string, header http.Header) (string, http.Header, error) {
	cur, err := url.Parse(raw)
	if err != nil {
		return "", nil, errors.New("link: not a URL")
	}
	first := cur
	client := *s.c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for hop := 0; ; hop++ {
		step := "link"
		if hop > 0 {
			step = fmt.Sprintf("redirect %d", hop)
		}
		if (cur.Scheme != "http" && cur.Scheme != "https") || cur.Host == "" {
			return "", nil, fmt.Errorf("%s: not an http(s) URL", step)
		}
		if err := source.CheckURL(ctx, cur.String(), s.policy); err != nil {
			return "", nil, fmt.Errorf("%s: refused by the source's URL policy", step)
		}
		h := http.Header(nil)
		if sameOrigin(cur, first) {
			h = header
		}
		status, loc, err := s.hop(ctx, &client, cur, h)
		if err != nil {
			return "", nil, fmt.Errorf("%s: %s", step, err)
		}
		switch {
		case status >= 200 && status < 300:
			return cur.String(), h, nil
		case status >= 300 && status < 400 && status != http.StatusNotModified:
			if loc == "" {
				return "", nil, fmt.Errorf("%s: HTTP %d without a Location", step, status)
			}
			if hop == maxHops {
				return "", nil, fmt.Errorf("more than %d redirects", maxHops)
			}
			next, err := cur.Parse(loc)
			if err != nil {
				return "", nil, fmt.Errorf("%s: a Location that is not a URL", step)
			}
			cur = next
		default:
			return "", nil, fmt.Errorf("%s: HTTP %d", step, status)
		}
	}
}

// hop requests u for its first byte without following a redirect, and
// returns the status and Location.
func (s *Source) hop(ctx context.Context, client *http.Client, u *url.URL, h http.Header) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, "", errors.New("bad request")
	}
	for k, vs := range h {
		req.Header[k] = vs
	}
	req.Header.Set("Range", "bytes=0-0")
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return 0, "", errors.New("timed out")
		}
		return 0, "", errors.New("request failed")
	}
	// A little of the body, so the connection can be reused; never more.
	io.CopyN(io.Discard, resp.Body, 4096)
	resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Location"), nil
}

// sameOrigin reports whether a and b share scheme, host and port.
func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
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
