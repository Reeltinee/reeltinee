package xtream

import "strings"

// Item IDs encode the kind (channels, movies, series and episodes live in
// separate namespaces) and, for movies and episodes, the container
// extension. See the package doc for the full scheme.
//
// Every component is validated before it is used in a URL: stream, series
// and episode IDs must be ASCII digits, and extensions must match
// [a-z0-9]{1,5}, so no ID can smuggle path separators or other junk into a
// play URL.

// shortID truncates an item ID for error messages so a hostile or malformed
// ID cannot bloat a log line.
func shortID(s string) string {
	const max = 64
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// digits reports whether s is a canonical nonnegative decimal integer.
func digits(s string) bool {
	if s == "" || len(s) > 1 && s[0] == '0' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// validExt reports whether ext is a safe container extension: lowercase
// alphanumeric, 1-5 characters.
func validExt(ext string) bool {
	if len(ext) < 1 || len(ext) > 5 {
		return false
	}
	for i := 0; i < len(ext); i++ {
		c := ext[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// channelID parses "live:<digits>".
func channelID(id string) (string, bool) {
	s, ok := strings.CutPrefix(id, "live:")
	if !ok || !digits(s) {
		return "", false
	}
	return s, true
}

// seriesID parses "series:<digits>".
func seriesID(id string) (string, bool) {
	s, ok := strings.CutPrefix(id, "series:")
	if !ok || !digits(s) {
		return "", false
	}
	return s, true
}

// movieParts parses "movie:<digits>.<ext>".
func movieParts(id string) (streamID, ext string, ok bool) {
	rest, ok := strings.CutPrefix(id, "movie:")
	if !ok {
		return "", "", false
	}
	streamID, ext, ok = strings.Cut(rest, ".")
	if !ok || !digits(streamID) || !validExt(ext) {
		return "", "", false
	}
	return streamID, ext, true
}

// episodeParts parses "episode:<digits>.<ext>".
func episodeParts(id string) (streamID, ext string, ok bool) {
	rest, ok := strings.CutPrefix(id, "episode:")
	if !ok {
		return "", "", false
	}
	streamID, ext, ok = strings.Cut(rest, ".")
	if !ok || !digits(streamID) || !validExt(ext) {
		return "", "", false
	}
	return streamID, ext, true
}

// seasonParts parses "season:<digits>:<digits>".
func seasonParts(id string) (seriesID, seasonNum string, ok bool) {
	rest, ok := strings.CutPrefix(id, "season:")
	if !ok {
		return "", "", false
	}
	seriesID, seasonNum, ok = strings.Cut(rest, ":")
	if !ok || !digits(seriesID) || !digits(seasonNum) {
		return "", "", false
	}
	return seriesID, seasonNum, true
}
