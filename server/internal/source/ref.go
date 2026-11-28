package source

import (
	"encoding/base64"
	"errors"
	"strings"
)

// Ref names an item across all sources: the source's ID and the source's
// own ID for the item. The API shows it only encoded, as an opaque string.
type Ref struct {
	Source string
	Item   string
}

var errBadRef = errors.New("malformed item reference")

// String encodes the ref for the API.
func (r Ref) String() string {
	return base64.RawURLEncoding.EncodeToString([]byte(r.Source + "\x00" + r.Item))
}

// ParseRef decodes a ref from the API.
func ParseRef(s string) (Ref, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return Ref{}, errBadRef
	}
	src, item, ok := strings.Cut(string(b), "\x00")
	if !ok || src == "" || item == "" {
		return Ref{}, errBadRef
	}
	return Ref{src, item}, nil
}
