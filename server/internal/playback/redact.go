package playback

import (
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/reeltinee/reeltinee/internal/source"
)

// redacted replaces anything a log line must not show.
const redacted = "***"

// minSecretLen is the shortest secret replaced wherever it appears in
// text. Shorter ones (a two-letter password) would blank out ordinary
// words; they are still removed as whole URL path segments.
const minSecretLen = 4

// minTokenLen is the shortest part of a header value treated as a secret
// on its own.
const minTokenLen = 16

// Redactor removes credentials from URLs, FFmpeg argument lists and
// FFmpeg's own messages before they are logged or kept for diagnostics.
//
// It always strips a URL's userinfo and query string and the values of
// -headers. Told the secrets a stream carries (an Xtream username and
// password, a token), it also blanks any URL path segment equal to one,
// which is how Xtream puts them in the path (/movie/<user>/<pass>/1.mkv),
// and any occurrence of one in free text.
type Redactor struct {
	secrets []string
}

// NewRedactor returns a redactor for s: its header values (other than
// User-Agent), the userinfo and query values of its URL, and extra are
// treated as secrets.
func NewRedactor(s source.Stream, extra ...string) *Redactor {
	r := &Redactor{}
	for k, vs := range s.Header {
		if strings.EqualFold(k, "User-Agent") {
			continue
		}
		for _, v := range vs {
			r.add(v)
			// MediaBrowser Token="abc…", Bearer abc…: the token alone too.
			// Only long parts, so words such as "Client" stay readable.
			for _, f := range strings.FieldsFunc(v, func(c rune) bool { return c == ' ' || c == ',' || c == '"' || c == '=' }) {
				if len(f) >= minTokenLen {
					r.add(f)
				}
			}
		}
	}
	if u, err := url.Parse(s.URL); err == nil {
		if u.User != nil {
			r.add(u.User.Username())
			if p, ok := u.User.Password(); ok {
				r.add(p)
			}
		}
		for _, vs := range u.Query() {
			for _, v := range vs {
				r.add(v)
			}
		}
	}
	for _, e := range extra {
		r.add(e)
	}
	// Longest first, so a secret that contains another is replaced whole.
	slices.SortFunc(r.secrets, func(a, b string) int { return len(b) - len(a) })
	return r
}

func (r *Redactor) add(s string) {
	s = strings.TrimSpace(s)
	if s == "" || slices.Contains(r.secrets, s) {
		return
	}
	r.secrets = append(r.secrets, s)
}

// URL returns raw without userinfo or query, with secret path segments
// and any other secret blanked. Something that doesn't parse as a URL is
// blanked whole.
func (r *Redactor) URL(raw string) string { return r.secretsOut(r.structural(raw)) }

var urlPattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s'"<>]+`)

// Text redacts every URL in s and every secret of minSecretLen or more
// characters. FFmpeg names its input in error messages, so stderr goes
// through this before it is logged or kept.
func (r *Redactor) Text(s string) string {
	s = urlPattern.ReplaceAllStringFunc(s, func(u string) string {
		// A trailing colon is FFmpeg's "url: message" punctuation.
		trail := ""
		for len(u) > 0 && strings.ContainsRune(":,.;)", rune(u[len(u)-1])) {
			trail = u[len(u)-1:] + trail
			u = u[:len(u)-1]
		}
		return r.structural(u) + trail
	})
	return r.secretsOut(s)
}

// structural removes userinfo, query and secret path segments.
func (r *Redactor) structural(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return redacted
	}
	if u.Opaque != "" {
		return u.Scheme + ":" + redacted
	}
	out := u.Scheme + "://"
	if u.User != nil {
		out += redacted + "@"
	}
	out += u.Host
	if strings.HasPrefix(u.Path, "/relay/") {
		return out + "/relay/" + redacted
	}
	segs := strings.Split(u.EscapedPath(), "/")
	for i, seg := range segs {
		if seg == "" {
			continue
		}
		plain, err := url.PathUnescape(seg)
		if err != nil || slices.Contains(r.secrets, plain) {
			segs[i] = redacted
		}
	}
	out += strings.Join(segs, "/")
	if u.RawQuery != "" || u.ForceQuery {
		out += "?" + redacted
	}
	return out
}

func (r *Redactor) secretsOut(s string) string {
	for _, sec := range r.secrets {
		if len(sec) >= minSecretLen {
			s = strings.ReplaceAll(s, sec, redacted)
		}
	}
	return s
}

// Args returns a copy of an FFmpeg argument list fit for a log: the value
// after -headers is blanked and every other argument goes through Text.
func (r *Redactor) Args(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if i > 0 && args[i-1] == "-headers" {
			out[i] = redacted
			continue
		}
		out[i] = r.Text(a)
	}
	return out
}
