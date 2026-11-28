package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/reeltinee/reeltinee/internal/catalog"
)

// Source settings hold secrets (an Xtream password, a Jellyfin API key, a
// playlist URL with a token in its query). They are write-only: responses
// carry a redacted copy, and an update that leaves a secret out or sends
// back the redacted form keeps the stored value.
//
// The adapters don't declare which settings are secret, so it is decided
// by name, for every adapter alike:
//
//   - a key named like a credential (password, secret, token, key, api_key,
//     or ending in one of those) is replaced by Redacted when set;
//   - a URL setting (a key "url" or ending in "_url") keeps its scheme,
//     host and path, with any user information, every query value and
//     credential-like path segments (Xtream's /live/USER/PASS/, long
//     opaque tokens) replaced by Redacted.
//
// Secrets are only kept for the place they were entered for: an update
// that changes where the source's requests go (a URL setting's scheme,
// host or port, or allow_hosts) must send them again (secrets_required).

// Redacted stands in for a secret in responses; sending it back in an
// update keeps the stored value.
const Redacted = "********"

func isSecretKey(k string) bool {
	k = strings.ToLower(k)
	for _, w := range []string{"password", "passwd", "secret", "token", "key", "apikey", "credential", "credentials"} {
		if k == w || strings.HasSuffix(k, "_"+w) || strings.HasSuffix(k, "-"+w) {
			return true
		}
	}
	return k == "pass" || strings.HasSuffix(k, "apikey") || strings.HasSuffix(k, "password")
}

func isURLKey(k string) bool {
	k = strings.ToLower(k)
	return k == "url" || strings.HasSuffix(k, "_url")
}

// redactURL hides a URL's user information, query values and the path
// segments that look like credentials (see catalog.RedactPath).
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		// Unparseable: show nothing that might be a credential.
		return Redacted
	}
	if u.User != nil {
		u.User = url.User(Redacted)
	}
	if u.RawQuery != "" {
		q := u.Query()
		keys := make([]string, 0, len(q))
		for k := range q {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		for i, k := range keys {
			if i > 0 {
				b.WriteByte('&')
			}
			b.WriteString(url.QueryEscape(k) + "=" + Redacted)
		}
		u.RawQuery = b.String()
	}
	if p := u.EscapedPath(); p != "" {
		if r := catalog.RedactPath(p, Redacted); r != p {
			if dec, err := url.PathUnescape(r); err == nil {
				u.Path, u.RawPath = dec, r
			} else {
				return Redacted
			}
		}
	}
	u.Fragment, u.RawFragment = "", ""
	return u.String()
}

// decodeObject reads a JSON object, keeping numbers exact.
func decodeObject(raw []byte) (map[string]any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var m map[string]any
	if err := d.Decode(&m); err != nil || m == nil {
		return nil, &userError{"config must be a JSON object"}
	}
	if d.More() {
		return nil, &userError{"config must be a single JSON object"}
	}
	return m, nil
}

// redactConfig returns a copy of a stored config fit for a response, and
// the keys of the secrets that are set (URLs included when part of them
// is hidden).
func redactConfig(raw string) (map[string]any, []string) {
	m, err := decodeObject([]byte(raw))
	if err != nil {
		return map[string]any{}, nil
	}
	var set []string
	out := redactValue(m, "", &set).(map[string]any)
	sort.Strings(set)
	return out, set
}

func redactValue(v any, path string, set *[]string) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			p := k
			if path != "" {
				p = path + "." + k
			}
			out[k] = redactField(k, x, p, set)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = redactValue(x, path, set)
		}
		return out
	}
	return v
}

func redactField(k string, v any, path string, set *[]string) any {
	switch {
	case isSecretKey(k):
		if v == nil || v == "" {
			return v
		}
		*set = append(*set, path)
		return Redacted
	case isURLKey(k):
		if s, ok := v.(string); ok && s != "" {
			r := redactURL(s)
			if r != s {
				*set = append(*set, path)
			}
			return r
		}
	}
	return redactValue(v, path, set)
}

// mergeConfig is the config to store when an admin sends next over the
// stored prev: prev with next's settings over it, so a setting next leaves
// out is kept and one sent as null is removed. A secret sent as Redacted
// keeps prev's value, as one left out does, and is cleared by sending "" or
// null; a URL sent exactly as its redacted form keeps prev's URL. carried
// says whether any stored secret, or a URL's hidden part, was kept.
func mergeConfig(prev, next map[string]any) (out map[string]any, carried bool) {
	out = make(map[string]any, len(prev)+len(next))
	for k, old := range prev {
		v, sent := next[k]
		if sent && v == nil {
			continue
		}
		out[k] = old
		switch {
		case isSecretKey(k):
			if !sent || v == Redacted {
				carried = carried || old != nil && old != ""
				continue
			}
		case isURLKey(k):
			if s, ok := old.(string); ok && (!sent || v == redactURL(s)) {
				carried = carried || redactURL(s) != s
				continue
			}
		default:
			po, ok1 := old.(map[string]any)
			no, ok2 := v.(map[string]any)
			if ok1 && (!sent || ok2) {
				// Left out, it is kept whole, with what it holds.
				m, c := mergeConfig(po, no)
				out[k], carried = m, carried || c
				continue
			}
		}
		if sent {
			out[k] = v
		}
	}
	for k, v := range next {
		if _, had := prev[k]; !had && v != nil {
			out[k] = v
		}
	}
	return out, carried
}

// eachURL calls fn with the path and value of every non-empty URL
// setting in m, nested ones included.
func eachURL(m map[string]any, fn func(path, raw string)) {
	var walk func(v any, path string)
	walk = func(v any, path string) {
		switch t := v.(type) {
		case map[string]any:
			for k, x := range t {
				p := k
				if path != "" {
					p = path + "." + k
				}
				if s, ok := x.(string); ok && isURLKey(k) {
					if s != "" {
						fn(p, s)
					}
					continue
				}
				walk(x, p)
			}
		case []any:
			for i, x := range t {
				walk(x, path+"["+strconv.Itoa(i)+"]")
			}
		}
	}
	walk(m, "")
}

// origins maps each URL setting to where it sends requests: scheme, host
// and port.
func origins(m map[string]any) map[string]string {
	out := map[string]string{}
	eachURL(m, func(path, raw string) {
		u, err := url.Parse(raw)
		if err != nil {
			out[path] = "\x00" + raw
			return
		}
		out[path] = strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Hostname()) + ":" + urlPort(u)
	})
	return out
}

// errSecretsRequired refuses an update that would send stored secrets
// somewhere new.
var errSecretsRequired = &requestError{code: "secrets_required",
	msg: "this change sends the source's requests somewhere new (a URL's scheme, host or port, or allow_hosts); re-enter its secrets (passwords, keys, tokens and URLs with credentials) instead of leaving them out or sending " + Redacted}

// checkCarry refuses to carry stored secrets over to a config whose URL
// origins or allow_hosts changed: that would let whoever can edit the
// source point the stored credentials at a server of their choosing.
func checkCarry(prev, next map[string]any, prevHosts, nextHosts []string, carried bool) error {
	if !carried {
		return nil
	}
	a, b := slices.Clone(prevHosts), slices.Clone(nextHosts)
	slices.Sort(a)
	slices.Sort(b)
	if !slices.Equal(a, b) || !maps.Equal(origins(prev), origins(next)) {
		return errSecretsRequired
	}
	return nil
}

// hasRedacted reports whether a config still holds a placeholder, which
// would mean a secret that was never stored.
func hasRedacted(v any) bool {
	switch t := v.(type) {
	case string:
		return strings.Contains(t, Redacted)
	case map[string]any:
		for _, x := range t {
			if hasRedacted(x) {
				return true
			}
		}
	case []any:
		for _, x := range t {
			if hasRedacted(x) {
				return true
			}
		}
	}
	return false
}

// checkConfigURLs runs every URL setting through the source's guard.
func checkConfigURLs(ctx context.Context, m map[string]any, g *guard) error {
	var err error
	eachURL(m, func(path, raw string) {
		if err == nil {
			if e := g.checkURL(ctx, raw, false); e != nil {
				err = &userError{"config." + path + ": " + redactText(e.Error())}
			}
		}
	})
	return err
}

// Settings that name an environment variable.
//
// A secret too dangerous to store, such as AIOStreams's manifest URL (its
// path carries the instance's debrid keys), stays in the server's
// environment: the settings name the variable in a key ending in _env
// (manifest_url_env), and the adapter reads it when it makes a request.
// Responses show the name and whether the variable is set now (env_set),
// never its value. A source of a kind in envOnly may hold no URL at all, so
// one pasted into its settings by mistake is refused, not stored.

// envOnly are the kinds whose settings hold no URL, with the setting that
// names the variable to put it in instead and the prefix that name takes.
var envOnly = map[string]struct{ setting, prefix string }{
	"aiostreams": {"manifest_url_env", "REELTINEE_AIOSTREAMS_"},
}

// envName is a variable whose being set a response may show: Reeltinee's own.
// Adapters narrow it further (AIOStreams: REELTINEE_AIOSTREAMS_...).
var envName = regexp.MustCompile(`^REELTINEE_[A-Z0-9_]+$`)

func isEnvKey(k string) bool { return strings.HasSuffix(strings.ToLower(k), "_env") }

// envSet says, for each top-level setting that names one of Reeltinee's
// environment variables, whether the variable is set and not empty; nil
// when there is none.
func envSet(raw string) map[string]bool {
	m, err := decodeObject([]byte(raw))
	if err != nil {
		return nil
	}
	var out map[string]bool
	for k, v := range m {
		name, ok := v.(string)
		if rest, legacy := strings.CutPrefix(name, "KLIEG_"); ok && legacy {
			name = "REELTINEE_" + rest // saved before the rename; see config.AdoptLegacyEnv
		}
		if !ok || !isEnvKey(k) || !envName.MatchString(name) {
			continue
		}
		if out == nil {
			out = map[string]bool{}
		}
		out[k] = strings.TrimSpace(os.Getenv(name)) != ""
	}
	return out
}

// checkEnvOnly refuses a URL anywhere in the settings of a kind in
// envOnly: under a URL key, or as any string value with a scheme. The
// answer names the setting, never the value.
func checkEnvOnly(kind string, m map[string]any) error {
	rule, ok := envOnly[kind]
	if !ok {
		return nil
	}
	var found string
	var walk func(v any, path, key string)
	walk = func(v any, path, key string) {
		switch t := v.(type) {
		case map[string]any:
			for k, x := range t {
				p := k
				if path != "" {
					p = path + "." + k
				}
				walk(x, p, k)
			}
		case []any:
			for i, x := range t {
				walk(x, path+"["+strconv.Itoa(i)+"]", key)
			}
		case string:
			if found == "" && (isURLKey(key) || strings.Contains(t, "://")) {
				found = path
			}
		}
	}
	walk(m, "", "")
	if found == "" {
		return nil
	}
	return &userError{"config." + found + ": this source stores no URL, as its URL carries credentials; put the URL in an environment variable on the server named " +
		rule.prefix + "..., and set " + rule.setting + " to the variable's name"}
}

var errConfigTooLarge = &userError{"config is too large"}

// maxConfig bounds a source's stored settings.
const maxConfig = 64 << 10

// encodeConfig is the stored form of a config.
func encodeConfig(m map[string]any) (string, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return "", errors.New("config: " + err.Error())
	}
	if len(b) > maxConfig {
		return "", errConfigTooLarge
	}
	return string(b), nil
}
