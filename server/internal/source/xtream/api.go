package xtream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/reeltinee/reeltinee/internal/source"
)

// maxResponse caps how much of a provider response the adapter reads.
// Catalogs can be large, but 256 MiB is far beyond any real Xtream payload.
const maxResponse = 256 << 20

// errAuth reports that the provider rejected the credentials. It is returned
// on its own, not wrapped as ErrUnavailable, so callers can show a clear
// "authentication failed" message.
var errAuth = errors.New("xtream: authentication failed")

// jsonNumber decodes a JSON number that providers also send as a numeric
// string or null. Absent, null, empty and non-numeric values decode to 0 so
// one bad field never rejects a whole catalog.
type jsonNumber float64

func (n *jsonNumber) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" || s == `""` {
		*n = 0
		return nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		*n = 0
		return nil
	}
	*n = jsonNumber(f)
	return nil
}

// Float returns the number as a float64.
func (n jsonNumber) Float() float64 { return float64(n) }

// Int returns the number truncated to an int.
func (n jsonNumber) Int() int { return int(n) }

// Int64 returns the number truncated to an int64.
func (n jsonNumber) Int64() int64 { return int64(n) }

// jsonString decodes a JSON string, a bare number, or null into a string.
// Xtream providers return IDs as numbers or strings inconsistently.
type jsonString string

func (s *jsonString) UnmarshalJSON(b []byte) error {
	raw := strings.TrimSpace(string(b))
	if raw == "null" {
		*s = ""
		return nil
	}
	if len(raw) >= 2 && raw[0] == '"' {
		var str string
		if err := json.Unmarshal(b, &str); err != nil {
			return err
		}
		*s = jsonString(str)
		return nil
	}
	*s = jsonString(raw)
	return nil
}

// String returns the value as a string.
func (s jsonString) String() string { return string(s) }

// apiURL builds a player_api.php URL with the credentials and action.
func (x *Xtream) apiURL(action string, extra url.Values) string {
	q := url.Values{}
	q.Set("username", x.user)
	q.Set("password", x.pass)
	if action != "" {
		q.Set("action", action)
	}
	for k, vs := range extra {
		for _, v := range vs {
			q.Add(k, v)
		}
	}
	return x.base + "/player_api.php?" + q.Encode()
}

// get fetches a URL and returns the (size-capped) body and HTTP status.
// Transport failures wrap source.ErrUnavailable with credentials redacted.
func (x *Xtream) get(ctx context.Context, rawurl string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("xtream: %w: %s", source.ErrUnavailable, redact(err.Error(), x.user, x.pass))
	}
	if x.ua != "" {
		req.Header.Set("User-Agent", x.ua)
	}
	resp, err := x.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("xtream: %w: %s", source.ErrUnavailable, redact(err.Error(), x.user, x.pass))
	}
	defer resp.Body.Close()
	body, tooLarge, err := readBody(resp.Body, maxResponse)
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("xtream: %w: %s", source.ErrUnavailable, redact(err.Error(), x.user, x.pass))
	}
	if tooLarge {
		return nil, resp.StatusCode, fmt.Errorf("xtream: %w: response too large", source.ErrUnavailable)
	}
	if resp.StatusCode == http.StatusOK && !source.JSONWithinLimit(body, 500_000) {
		return nil, resp.StatusCode, fmt.Errorf("xtream: too many response entries: %w", source.ErrUnavailable)
	}
	return body, resp.StatusCode, nil
}

// readBody reads up to limit bytes from r. tooLarge reports that the body
// exceeded the limit (rather than silently truncating it).
func readBody(r io.Reader, limit int64) (body []byte, tooLarge bool, err error) {
	lr := &io.LimitedReader{R: r, N: limit + 1}
	body, err = io.ReadAll(lr)
	if err != nil {
		return nil, false, err
	}
	return body, lr.N <= 0, nil
}

// api fetches one action and decodes the JSON response into out, mapping
// transport, HTTP and auth failures to the source error convention.
func (x *Xtream) api(ctx context.Context, action string, extra url.Values, out any) error {
	body, status, err := x.get(ctx, x.apiURL(action, extra))
	if err != nil {
		return err
	}
	if err := statusErr(status); err != nil {
		return err
	}
	if err := authError(body); err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("xtream: %w: invalid JSON: %v", source.ErrUnavailable, err)
	}
	return nil
}

// statusErr maps an HTTP status to an adapter error.
func statusErr(status int) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return errAuth
	case status == http.StatusNotFound:
		return source.ErrNotFound
	case status >= 500:
		return fmt.Errorf("xtream: %w: HTTP %d", source.ErrUnavailable, status)
	case status != http.StatusOK:
		return fmt.Errorf("xtream: HTTP %d", status)
	}
	return nil
}

// authError detects Xtream's JSON auth-failure shape,
// {"user_info": {"auth": 0, ...}}, which some providers return with HTTP 200.
func authError(body []byte) error {
	var probe struct {
		UserInfo struct {
			Auth json.RawMessage `json:"auth"`
		} `json:"user_info"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return nil
	}
	if len(probe.UserInfo.Auth) == 0 {
		return nil
	}
	var n jsonNumber
	if err := json.Unmarshal(probe.UserInfo.Auth, &n); err != nil {
		return nil
	}
	if n.Int() == 0 {
		return errAuth
	}
	return nil
}

// emptyJSON reports whether a body carries no data at all.
func emptyJSON(b []byte) bool {
	switch strings.TrimSpace(string(b)) {
	case "", "null", "[]", "{}":
		return true
	}
	return false
}

// redact replaces the account's username and password, raw and URL-encoded,
// with "***" so a string can be logged or returned in an error without
// leaking credentials.
func redact(s, user, pass string) string {
	for _, secret := range []string{
		user, pass,
		url.PathEscape(user), url.PathEscape(pass),
		url.QueryEscape(user), url.QueryEscape(pass),
	} {
		if secret == "" {
			continue
		}
		s = strings.ReplaceAll(s, secret, "***")
	}
	return s
}
