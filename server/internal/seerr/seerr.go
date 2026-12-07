//go:build seerr

// Package seerr asks Seerr (Overseerr/Jellyseerr) to keep a streamed film
// or series in the library, as the signed-in member, and says where that
// request stands.
//
// Reeltinee never holds Seerr's own API key. It talks to a proxy the operator
// runs in front of Seerr, which answers a narrow subset of Seerr's v1 API:
//
//	GET  /api/v1/movie/{tmdb}   GET /api/v1/tv/{tmdb}   POST /api/v1/request
//
// Every call carries Reeltinee's credential for the proxy (X-Api-Key, read
// from a file each time so it can be rotated, never logged) and the
// member it is made for (X-Reeltinee-User-Subject: their OIDC subject;
// X-Reeltinee-User-Email; X-Reeltinee-User-Name). The proxy maps the member to
// their own Seerr user and makes the request as them, so Seerr's per-user
// auto-approve and quotas apply; it answers 403 for a member who has no
// Seerr user. Reeltinee sends no user ID of its own.
//
// Nothing here deletes or changes a request: deleting a request purges
// its files. Without a URL and a credential file the
// integration is off (New returns nil) and nothing is asked.
package seerr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// requestTimeout bounds each call to the proxy.
	requestTimeout = 5 * time.Second
	// keepFor is how long a title's state is kept for one member; a
	// request made through Reeltinee forgets it at once.
	keepFor = time.Minute
	// maxKept bounds the states kept.
	maxKept = 512
	// maxBody caps one answer; a title's details are tens of kilobytes.
	maxBody = 4 << 20
	// assumeReleased: a film with no digital or physical release date
	// whose first release is older than this is taken to be out.
	assumeReleased = 120 * 24 * time.Hour
)

// Kind is what a title is at Seerr.
type Kind string

const (
	Movie Kind = "movie"
	TV    Kind = "tv"
)

// State is where a title stands for keeping.
type State string

const (
	// None: nobody has asked for it; the member may.
	None State = "none"
	// Requested: asked for and on its way (waiting for approval or
	// being fetched).
	Requested State = "requested"
	// Waiting: asked for, but it has no release to fetch yet.
	Waiting State = "waiting"
	// Partial: some of a series is in the library; the member may ask
	// for the rest.
	Partial State = "partial"
	// Available: in the library.
	Available State = "available"
	// Blocked: Seerr refuses requests for it.
	Blocked State = "blocked"
)

// Status is a title's state; Release is when the release it waits for is
// expected, zero when unknown or not waiting.
type Status struct {
	State   State
	Release time.Time
	// HasMedia: Seerr holds a media entry for the title (it was asked
	// for or found in the library), so a problem can be reported on it.
	HasMedia bool
}

// Member is who a request is made for: a member signed in through Pocket
// ID.
type Member struct {
	Subject, Email, Username string
}

var (
	// ErrNoAccount: the member has no Seerr user (or may not request).
	ErrNoAccount = errors.New("seerr: no account for this member")
	// ErrUnavailable: the proxy or Seerr is down, slow or answered
	// something unexpected.
	ErrUnavailable = errors.New("seerr: unavailable")
	// ErrNotFound: Seerr doesn't know the title.
	ErrNotFound = errors.New("seerr: title not found")
	// ErrQuota: the member's Seerr request limit is spent (the proxy's
	// 429).
	ErrQuota = errors.New("seerr: request limit reached")
)

// Options configure a Client.
type Options struct {
	// URL is the proxy's base URL; TokenFile holds Reeltinee's credential
	// for it.
	URL, TokenFile string
	// HTTP is the client to call with; one with requestTimeout and no
	// redirects if nil.
	HTTP *http.Client
	// Now is the clock; time.Now if nil.
	Now func() time.Time
}

// Client talks to the proxy.
type Client struct {
	base      *url.URL
	tokenFile string
	http      *http.Client
	now       func() time.Time

	mu   sync.Mutex
	kept map[key]kept
}

type key struct {
	subject string
	kind    Kind
	tmdb    int
}

type kept struct {
	st Status
	at time.Time
}

// New makes a client; nil (and no error) when the URL or the credential
// file is unset, which turns the integration off.
func New(o Options) (*Client, error) {
	if o.URL == "" || o.TokenFile == "" {
		return nil, nil
	}
	u, err := url.Parse(strings.TrimRight(o.URL, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" {
		return nil, errors.New("seerr: the URL must be http(s)://host[/path], without credentials or a query")
	}
	c := &Client{base: u, tokenFile: o.TokenFile, http: o.HTTP, now: o.Now, kept: map[key]kept{}}
	if c.http == nil {
		c.http = &http.Client{
			Timeout: requestTimeout,
			// The credential is a header: never follow it elsewhere.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	if c.now == nil {
		c.now = time.Now
	}
	return c, nil
}

// Status is where the title stands for the member.
func (c *Client) Status(ctx context.Context, m Member, kind Kind, tmdb int) (Status, error) {
	k := key{m.Subject, kind, tmdb}
	c.mu.Lock()
	if e, ok := c.kept[k]; ok && c.now().Sub(e.at) < keepFor {
		c.mu.Unlock()
		return e.st, nil
	}
	c.mu.Unlock()
	st, err := c.fetch(ctx, m, kind, tmdb)
	if err != nil {
		return Status{}, err
	}
	c.mu.Lock()
	if len(c.kept) >= maxKept {
		now := c.now()
		for kk, e := range c.kept {
			if now.Sub(e.at) >= keepFor || len(c.kept) >= maxKept {
				delete(c.kept, kk)
			}
		}
	}
	c.kept[k] = kept{st, c.now()}
	c.mu.Unlock()
	return st, nil
}

// Request asks Seerr to keep the title, as the member (a series: every
// season), and returns where it then stands. A title already asked for or
// in the library is left as it is.
func (c *Client) Request(ctx context.Context, m Member, kind Kind, tmdb int) (Status, error) {
	c.forget(m, kind, tmdb)
	st, err := c.Status(ctx, m, kind, tmdb)
	if err != nil {
		return Status{}, err
	}
	if st.State != None && st.State != Partial {
		return st, nil
	}
	body := map[string]any{"mediaType": string(kind), "mediaId": tmdb}
	if kind == TV {
		body["seasons"] = "all"
	}
	err = c.call(ctx, m, http.MethodPost, "/api/v1/request", body, nil)
	// 409: someone asked for it meanwhile.
	var se statusError
	if err != nil && !(errors.As(err, &se) && se == http.StatusConflict) {
		return Status{}, err
	}
	c.forget(m, kind, tmdb)
	return c.Status(ctx, m, kind, tmdb)
}

// ReportIssue finds the title's Seerr media ID and reports a problem as the member.
func (c *Client) ReportIssue(ctx context.Context, m Member, kind Kind, tmdb, issueType int, message string) error {
	var d details
	if err := c.title(ctx, m, kind, tmdb, &d); err != nil {
		return err
	}
	if d.MediaInfo == nil || d.MediaInfo.ID <= 0 {
		return ErrNotFound
	}
	return c.call(ctx, m, http.MethodPost, "/api/v1/issue", map[string]any{
		"issueType": issueType, "message": message, "mediaId": d.MediaInfo.ID,
	}, nil)
}

func (c *Client) forget(m Member, kind Kind, tmdb int) {
	c.mu.Lock()
	delete(c.kept, key{m.Subject, kind, tmdb})
	c.mu.Unlock()
}

// details is what Reeltinee reads of Seerr's movie and tv details.
type details struct {
	ReleaseDate  string `json:"releaseDate"`
	FirstAirDate string `json:"firstAirDate"`
	Releases     struct {
		Results []struct {
			Dates []struct {
				Type int    `json:"type"`
				Date string `json:"release_date"`
			} `json:"release_dates"`
		} `json:"results"`
	} `json:"releases"`
	MediaInfo *struct {
		ID     int `json:"id"`
		Status int `json:"status"`
	} `json:"mediaInfo"`
	// Proxy is the proxy's own reading of the title's state, which
	// knows whether a download is running: preferred when present. Its
	// field name is part of the proxy's answer.
	Proxy *struct {
		Status string `json:"status"`
	} `json:"homelab"`
}

// proxyStates maps the proxy's statuses. "waiting for a release" is a
// request approved with no download running (often a title whose only
// releases the profile refuses); "not released yet" one not out.
var proxyStates = map[string]State{
	"available":             Available,
	"partly available":      Partial,
	"downloading":           Requested,
	"requested":             Requested,
	"waiting for a release": Waiting,
	"not released yet":      Waiting,
	"not requested":         None,
}

// Seerr's media statuses.
const (
	statusUnknown    = 1
	statusPending    = 2
	statusProcessing = 3
	statusPartial    = 4
	statusAvailable  = 5
	statusBlocked    = 6 // Jellyseerr's blacklist
	statusDeleted    = 7
)

func (c *Client) fetch(ctx context.Context, m Member, kind Kind, tmdb int) (Status, error) {
	var d details
	if err := c.title(ctx, m, kind, tmdb, &d); err != nil {
		return Status{}, err
	}
	st := stateOf(d, kind, c.now())
	st.HasMedia = d.MediaInfo != nil && d.MediaInfo.ID > 0
	return st, nil
}

func (c *Client) title(ctx context.Context, m Member, kind Kind, tmdb int, d *details) error {
	err := c.call(ctx, m, http.MethodGet, "/api/v1/"+string(kind)+"/"+strconv.Itoa(tmdb), nil, d)
	var se statusError
	if errors.As(err, &se) && se == http.StatusNotFound {
		return ErrNotFound
	}
	return err
}

func stateOf(d details, kind Kind, now time.Time) Status {
	if d.Proxy != nil {
		if st, ok := proxyStates[d.Proxy.Status]; ok {
			out := Status{State: st}
			if st == Waiting {
				out.Release, _ = awaitedRelease(d, kind, now)
			}
			return out
		}
	}
	status := statusUnknown
	if d.MediaInfo != nil {
		status = d.MediaInfo.Status
	}
	switch status {
	case statusAvailable:
		return Status{State: Available}
	case statusPartial:
		return Status{State: Partial}
	case statusBlocked:
		return Status{State: Blocked}
	case statusPending, statusProcessing:
		if rel, waiting := awaitedRelease(d, kind, now); waiting {
			return Status{State: Waiting, Release: rel}
		}
		return Status{State: Requested}
	default: // unknown, deleted, or anything newer
		return Status{State: None}
	}
}

// awaitedRelease says whether the title has no release to fetch yet, and
// when the next one is expected (zero if unknown). A film counts as out
// once it has a digital (4) or physical (5) release, or, with neither
// listed, once its first release is assumeReleased old; a series once
// its first episode has aired.
func awaitedRelease(d details, kind Kind, now time.Time) (time.Time, bool) {
	if kind == TV {
		first, ok := day(d.FirstAirDate)
		if ok && !first.After(now) {
			return time.Time{}, false
		}
		return first, true
	}
	var next time.Time
	listed := false
	for _, r := range d.Releases.Results {
		for _, rd := range r.Dates {
			if rd.Type != 4 && rd.Type != 5 {
				continue
			}
			t, err := time.Parse(time.RFC3339, rd.Date)
			if err != nil {
				continue
			}
			listed = true
			if !t.After(now) {
				return time.Time{}, false
			}
			if next.IsZero() || t.Before(next) {
				next = t
			}
		}
	}
	if !listed {
		if first, ok := day(d.ReleaseDate); ok && now.Sub(first) >= assumeReleased {
			return time.Time{}, false
		}
	}
	return next, true
}

func day(s string) (time.Time, bool) {
	t, err := time.Parse(time.DateOnly, s)
	return t, err == nil
}

// statusError is a proxy answer that isn't 2xx.
type statusError int

func (e statusError) Error() string { return "seerr: status " + strconv.Itoa(int(e)) }

func (c *Client) token() (string, error) {
	b, err := os.ReadFile(c.tokenFile)
	if err != nil {
		// The path only: never the file's contents.
		return "", fmt.Errorf("%w: reading the credential file: %v", ErrUnavailable, errors.Unwrap(err))
	}
	t := strings.TrimSpace(string(b))
	if t == "" || strings.ContainsAny(t, "\r\n") {
		return "", fmt.Errorf("%w: the credential file is empty or has several lines", ErrUnavailable)
	}
	return t, nil
}

func (c *Client) call(ctx context.Context, m Member, method, path string, body, out any) error {
	if m.Subject == "" {
		return ErrNoAccount
	}
	tok, err := c.token()
	if err != nil {
		return err
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	u := *c.base
	u.Path += path
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Api-Key", tok)
	req.Header.Set("X-Reeltinee-User-Subject", m.Subject)
	if m.Email != "" {
		req.Header.Set("X-Reeltinee-User-Email", m.Email)
	}
	if m.Username != "" {
		req.Header.Set("X-Reeltinee-User-Name", m.Username)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// Not err itself: a url.Error names the URL (no secret, but
		// keep logs to what's needed).
		if ctx.Err() != nil {
			return fmt.Errorf("%w: %s %s timed out", ErrUnavailable, method, path)
		}
		return fmt.Errorf("%w: %s %s failed", ErrUnavailable, method, path)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusForbidden:
		// The proxy's answer for a member with no Seerr user (a 401 is
		// Reeltinee's own credential, an operator's problem: unavailable).
		return ErrNoAccount
	case resp.StatusCode == http.StatusTooManyRequests:
		return ErrQuota
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusConflict:
		return statusError(resp.StatusCode)
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return fmt.Errorf("%w: %s %s answered %d", ErrUnavailable, method, path, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(out); err != nil {
		return fmt.Errorf("%w: %s %s: unreadable answer", ErrUnavailable, method, path)
	}
	return nil
}
