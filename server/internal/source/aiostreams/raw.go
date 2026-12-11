package aiostreams

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Redacted stands in, in a raw meta, for anything that would show the
// manifest URL: the base URL, its path, or one of the path's segments
// (AIOStreams's UUID and encrypted configuration).
const Redacted = "[redacted]"

// RawMeta is the addon's answer to the meta request for itemID (a season's
// or an episode's is its series'), as the addon sent it ({"meta": {...}}),
// fresh rather than cached, with every trace of the manifest URL redacted.
// It is for admins checking which keys the addon sends; the
// source reads only those metaDTO names.
func (s *Source) RawMeta(ctx context.Context, itemID string) (json.RawMessage, error) {
	id, err := parseID(itemID)
	if err != nil {
		return nil, err
	}
	base, err := s.c.base()
	if err != nil {
		return nil, err
	}
	typ := id.stremioType()
	op := "aiostreams: raw meta " + typ
	body, err := s.c.fetch(ctx, op, base, base+"/meta/"+typ+"/"+url.PathEscape(id.stremio)+".json", limits{requestTimeout, maxBody})
	if err != nil {
		return nil, err
	}
	// Numbers as sent, not as float64s.
	var v any
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return nil, fmt.Errorf("%s: decoding response: %w", op, source.ErrUnavailable)
	}
	if m, ok := v.(map[string]any); !ok || m["meta"] == nil {
		return nil, fmt.Errorf("aiostreams: raw meta %s: none: %w", typ, source.ErrNotFound)
	}
	b, err := json.Marshal(redact(v, secrets(base)))
	if err != nil {
		return nil, fmt.Errorf("aiostreams: raw meta %s: encoding: %w", typ, source.ErrUnavailable)
	}
	return b, nil
}

// secrets are the strings a raw meta must not show for base: base itself
// and its path, plain and escaped, and each of the path's segments long
// enough to be a UUID's or a configuration's, longest first so a whole is
// replaced before its parts.
func secrets(base string) []string {
	out := []string{base, url.QueryEscape(base)}
	if u, err := url.Parse(base); err == nil {
		p := strings.Trim(u.Path, "/")
		if p != "" {
			out = append(out, u.Path, u.EscapedPath(), url.QueryEscape(u.Path))
		}
		for seg := range strings.SplitSeq(p, "/") {
			if len(seg) >= 8 {
				out = append(out, seg, url.QueryEscape(seg))
				if un, err := url.PathUnescape(seg); err == nil {
					out = append(out, un)
				}
			}
		}
	}
	out = slices.DeleteFunc(out, func(s string) bool { return s == "" })
	slices.SortFunc(out, func(a, b string) int { return len(b) - len(a) })
	return slices.Compact(out)
}

// redact is v, decoded JSON, with every secret in its strings and object
// keys replaced by Redacted.
func redact(v any, secrets []string) any {
	str := func(s string) string {
		for _, x := range secrets {
			s = strings.ReplaceAll(s, x, Redacted)
		}
		return s
	}
	switch t := v.(type) {
	case string:
		return str(t)
	case []any:
		for i, e := range t {
			t[i] = redact(e, secrets)
		}
		return t
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[str(k)] = redact(e, secrets)
		}
		return out
	}
	return v
}
