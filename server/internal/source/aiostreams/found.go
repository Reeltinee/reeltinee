package aiostreams

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Streams of a title another source holds (source.StreamFinder): Reeltinee
// plays AIOStreams's copy of an owned film when the owned file fails, and
// lists it in the player's version menu.
//
// The title is asked for by its exact provider ID, never by name: a film
// as its IMDb ID ("tt0113277"), or as "tmdb:<id>" with only a TMDB ID; an
// episode as its series' ID and its numbers ("tt0903747:1:2"), the
// Stremio form AIOStreams resolves for a series.
//
// A found stream's version ID names the stream itself, never its place
// in AIOStreams's list nor what its name says of it now: both change from
// one ask to the next. It is the first 12 hex digits of the SHA-256 of
// the stream's key (streamKey): its torrent's info hash and file index
// when AIOStreams gives them, else its file name and size, else its URL
// without the query (where a play link carries a per-request token).
// One file at two debrid services has one key: the second and later
// streams with a key already listed get "-2", "-3"... after it, in
// AIOStreams's order. OpenFound asks for the streams again (play links
// expire) and opens the one with the same ID.
//
// An ID of the earlier form, "<n>.<hash>" (its place in AIOStreams's list
// from 1, and the first 8 hex digits of the SHA-256 of its name and
// title), which a client kept from an earlier ticket, still opens: the
// stream with that name and title, else the one at that place, else
// AIOStreams's first, as Reeltinee's own choice would. OpenFound then says
// the stream's ID of today (source.Stream.FoundID), which the ticket
// lists.

var _ source.StreamFinder = (*Source)(nil)

// stremioFor is the Stremio type and ID q is asked for as.
func stremioFor(q source.StreamQuery) (typ, id string, ok bool) {
	p, pid := q.ID()
	switch p {
	case "imdb":
		id = pid
	case "tmdb":
		id = "tmdb:" + pid
	default:
		return "", "", false
	}
	if q.Kind == source.KindEpisode {
		return typeSeries, id + ":" + strconv.Itoa(q.Season) + ":" + strconv.Itoa(q.Episode), true
	}
	return typeMovie, id, true
}

// streamKey is what names a stream whatever AIOStreams says of it or
// where it lists it (see above).
func streamKey(st streamDTO) string {
	if h := strings.ToLower(strings.TrimSpace(st.InfoHash)); h != "" {
		idx := strings.Trim(strings.TrimSpace(string(st.FileIdx)), `"`)
		if idx == "null" {
			idx = ""
		}
		return "btih:" + h + ":" + idx
	}
	if f := st.BehaviorHints.Filename; f != "" {
		return "file:" + f + ":" + strconv.FormatInt(int64(st.BehaviorHints.VideoSize), 10)
	}
	u, err := url.Parse(st.URL)
	if err != nil {
		return "url:" + st.URL
	}
	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
	return "url:" + u.String()
}

// foundIDs are the version IDs of streams, in order; "" for one Reeltinee
// can't read (not playable), which takes no ID.
func foundIDs(streams []streamDTO) []string {
	ids := make([]string, len(streams))
	seen := map[string]int{}
	for i, st := range streams {
		if !st.playable() {
			continue
		}
		sum := sha256.Sum256([]byte(streamKey(st)))
		id := hex.EncodeToString(sum[:6])
		seen[id]++
		if n := seen[id]; n > 1 {
			id += "-" + strconv.Itoa(n)
		}
		ids[i] = id
	}
	return ids
}

// legacyFoundID is a stream's version ID at place n (from 1) in the form
// in older releases: its place and the hash of its name and title.
func legacyFoundID(n int, st streamDTO) string {
	sum := sha256.Sum256([]byte(st.Name + "\n" + st.Title))
	return strconv.Itoa(n) + "." + hex.EncodeToString(sum[:4])
}

// foundName is what AIOStreams says of a stream, on one line: its name
// and title (or, from an addon that sends no title, its description).
func foundName(st streamDTO) string {
	title := st.Title
	if title == "" {
		title = st.Description
	}
	return strings.Join(strings.Fields(st.Name+" "+title), " ")
}

// FindStreams lists the first limit streams of q that have an http(s) URL,
// in AIOStreams's order, each with its size when AIOStreams gives it
// (behaviorHints.videoSize, or a size in its title or description): the
// server estimates a stream's bitrate from it for low data mode.
func (s *Source) FindStreams(ctx context.Context, _ source.Viewer, q source.StreamQuery, limit int) ([]source.Version, error) {
	typ, id, ok := stremioFor(q)
	if !ok || limit <= 0 {
		return nil, nil
	}
	streams, err := s.c.streams(ctx, typ, id)
	if err != nil {
		return nil, err
	}
	var out []source.Version
	for i, id := range foundIDs(streams) {
		if id == "" {
			continue
		}
		st := streams[i]
		out = append(out, source.Version{ID: id, Name: foundName(st), Size: st.size(), Remote: true})
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

// OpenFound opens the stream FindStreams listed as versionID, following
// its redirects as Open does.
func (s *Source) OpenFound(ctx context.Context, _ source.Viewer, q source.StreamQuery, versionID string) (source.Stream, error) {
	typ, id, ok := stremioFor(q)
	legacy := strings.Contains(versionID, ".")
	n := 0
	if legacy {
		ns, _, _ := strings.Cut(versionID, ".")
		var err error
		if n, err = strconv.Atoi(ns); err != nil || n < 1 {
			ok = false
		}
	}
	if !ok || versionID == "" {
		return source.Stream{}, fmt.Errorf("aiostreams: malformed stream ID: %w", source.ErrNotFound)
	}
	streams, err := s.c.streams(ctx, typ, id)
	if err != nil {
		return source.Stream{}, err
	}
	ids := foundIDs(streams)
	pick := slices.Index(ids, versionID)
	if legacy {
		pick = legacyPick(streams, ids, n, versionID)
	}
	if pick < 0 {
		return source.Stream{}, fmt.Errorf("aiostreams: the stream is no longer listed: %w", source.ErrNotFound)
	}
	st := streams[pick]
	final, header, err := s.resolve(ctx, st.URL, st.header())
	if err != nil {
		if ctx.Err() != nil {
			return source.Stream{}, err
		}
		return source.Stream{}, fmt.Errorf("aiostreams: the stream didn't open: %w: %w", err, source.ErrUnavailable)
	}
	out := source.Stream{URL: final, Header: header, Remote: true}
	if ids[pick] != versionID {
		out.FoundID = ids[pick]
	}
	return out, nil
}

// legacyPick is the place in streams of the one an ID of the earlier form
// names (see above): the playable stream with its name and title, else
// the one at its place n, else the first playable one; -1 with none.
func legacyPick(streams []streamDTO, ids []string, n int, versionID string) int {
	for i, st := range streams {
		if ids[i] != "" && legacyFoundID(i+1, st) == versionID {
			return i
		}
	}
	if n <= len(streams) && ids[n-1] != "" {
		return n - 1
	}
	return slices.IndexFunc(ids, func(id string) bool { return id != "" })
}
