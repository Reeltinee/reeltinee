package m3u

import (
	"net/url"
	"strings"
)

// redact strips userinfo, query and fragment from a URL so it is safe to
// include in logs and error messages. Playlist URLs often embed credentials
// in the userinfo or query. If the URL does not parse, a best-effort manual
// strip is applied instead.
func redact(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return redactFallback(raw)
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	return u.String()
}

func redactFallback(raw string) string {
	if i := strings.Index(raw, "#"); i >= 0 {
		raw = raw[:i]
	}
	if i := strings.Index(raw, "?"); i >= 0 {
		raw = raw[:i]
	}
	if i := strings.Index(raw, "://"); i >= 0 {
		rest := raw[i+3:]
		if j := strings.Index(rest, "@"); j >= 0 {
			raw = raw[:i+3] + rest[j+1:]
		}
	}
	return raw
}
