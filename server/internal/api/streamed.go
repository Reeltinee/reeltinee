package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Streamed copies of owned films and episodes.
//
// A film or episode from a library source (source.IsLibrary) is offered,
// beside its own versions, the streams a source that finds titles by ID
// (source.StreamFinder: AIOStreams) has of it, for the viewer to pick and
// for the player to fall back on when the owned file won't play. They
// are matched on the owned item's exact IMDb or TMDB ID only (an
// episode's series' ID and its season and episode numbers), never on its
// title and year: AIOStreams lists one film under several TMDB records.
//
// The ticket's versions list them after every owned version, marked
// streamed, at most maxStreamed: AIOStreams's best by its own order.
// They are asked for in the background while the owned copy is opened,
// for at most streamedWait from the request's start; a slow or failing
// AIOStreams only leaves them out (with a log line), never delaying or
// failing the owned play. A streamed version plays when the request
// names it (the viewer's pick, or the player's fallback once its retries
// of the owned copy are spent), when every owned version failed to open
// or probe on the server and the viewer named none, or, with the server's
// prefer_streamed setting (off by default), when the owned copy would need
// a video conversion and a streamed one plays without (prefer.go: the
// ticket then waits for the search, until streamedWait at most). With
// that setting off, Reeltinee never chooses one itself while an owned version
// may play.
//
// A streamed version's ID is
//
//	streamed:<source id>:<title key>:<stream id>
//
// e.g. "streamed:k3x...:imdb-tt0113277:1a2b3c4d5e6f": the source that
// finds it, the title (source.StreamQuery.Key) and the source's own
// stream ID, which names the stream whatever place the source lists it
// at, so a client may keep it from one ticket to the next.
// A request naming one is checked against the item it is made for: the
// key must be the owned item's, and the source one the caller sees.

const (
	streamedPrefix = "streamed:"
	// maxStreamed bounds the streamed versions a ticket lists, and
	// maxStreamedFound those asked for: the server may prefer one past
	// the first maxStreamed (a smaller one in low data mode), which the
	// ticket then lists too.
	maxStreamed      = 3
	maxStreamedFound = 10
	// streamedLabel starts a streamed version's label.
	streamedLabel = "Streamed"
	// streamedKept is how long a title's streamed versions are kept for
	// the next ticket (a track switch, a retry); opening one asks again.
	streamedKept    = 2 * time.Minute
	streamedKeptMax = 128
	// streamedGone is how long a streamed version its source no longer
	// lists when it is opened is left out of the title's list: a search
	// may still list it (AIOStreams answers from its own cache), and the
	// menu would offer a copy that answers 404.
	streamedGone = 30 * time.Minute
)

// streamedWait bounds the search for streamed versions, from the
// request's start; streamedGrace is the most a ticket waits for it once
// the owned copy is ready to play (a ticket that falls back on one waits
// until streamedWait).
var (
	streamedWait  = 4 * time.Second
	streamedGrace = time.Second
)

// streamedVersion is a stream of the item at a StreamFinder.
type streamedVersion struct {
	src    visible
	finder source.StreamFinder
	q      source.StreamQuery
	// vid is the source's ID for it, id the ticket's.
	vid, id string
	label   string
	// meta is what the source said of it when it was found (its name,
	// its size): what prefer.go chooses one by. Empty for one a request
	// names.
	meta source.Version
}

func streamedID(srcID string, q source.StreamQuery, vid string) string {
	return streamedPrefix + srcID + ":" + q.Key() + ":" + vid
}

// parseStreamedID splits a streamed version ID; ok is false for any other.
func parseStreamedID(raw string) (srcID, key, vid string, ok bool) {
	rest, found := strings.CutPrefix(raw, streamedPrefix)
	parts := strings.Split(rest, ":")
	if !found || len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

// isStreamedID reports whether a version ID names a streamed version.
func isStreamedID(id string) bool { return strings.HasPrefix(id, streamedPrefix) }

// streamedVersionLabel describes a streamed version by its picture only:
// "Streamed · 2160p HEVC HDR10" from what its name says, "Streamed ·
// 1080p" when the name gives only the height, or else "Streamed" alone,
// which listedStreamed numbers ("Streamed · Copy 2"). A stream's own name
// never reaches the label: it often carries the service, cache or indexer
// tags of whatever found it, which a viewer has no use for.
func streamedVersionLabel(v source.Version) string {
	// Release names are dotted ("The.Martian.2015.2160p.HDR.x265").
	words := releaseWords.Replace(v.Name)
	if vv := playback.VideoFromName(words); vv != nil {
		return streamedLabel + " · " + playback.VersionLabel(source.Version{ID: v.ID, Video: vv})
	}
	if h := heightFromName(words); h != "" {
		return streamedLabel + " · " + h
	}
	return streamedLabel
}

// heightFromName finds a picture height a name gives without a codec
// ("1080p", "4K"), as VideoFromName reads it, or "".
func heightFromName(name string) string {
	for _, w := range strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}) {
		switch w {
		case "2160p", "4k", "uhd":
			return "2160p"
		case "1080p", "720p", "576p", "480p":
			return w
		}
	}
	return ""
}

// releaseWords splits a release name's dotted words, keeping the codec
// names that have a dot.
var releaseWords = strings.NewReplacer("h.264", "h264", "H.264", "h264", "h.265", "h265", "H.265", "h265", ".", " ", "_", " ")

// streamedQuery is the title the owned item ref is at StreamFinders, by
// its exact provider IDs: a film's from the index (or else its source's
// detail), an episode's series' and its numbers. ok is false for an item
// that has none, or isn't a film or an episode of a library source.
func (s *Service) streamedQuery(ctx context.Context, a *access, v visible, ref source.Ref, viewer source.Viewer, detail func() source.Detail) (source.StreamQuery, bool) {
	if !source.IsLibrary(v.src) {
		return source.StreamQuery{}, false
	}
	return s.titleQuery(ctx, a, v, ref, viewer, detail)
}

// titleQuery is the title ref is, by its exact provider IDs, from any
// source that knows them: a film's from the index (or else its source's
// detail), an episode's series' and its numbers. ok is false for an item
// that has none, or isn't a film or an episode.
func (s *Service) titleQuery(ctx context.Context, a *access, v visible, ref source.Ref, viewer source.Viewer, detail func() source.Detail) (source.StreamQuery, bool) {
	idsOf := func(itemID string, d func() (source.Detail, error)) source.ProviderIDs {
		e, err := s.cat.Get(ctx, a.catalog, catalog.ItemKey{SourceID: v.id, ViewKey: v.scope.ViewKey, ItemID: itemID})
		if err == nil && len(e.ProviderIDs) > 0 {
			return e.ProviderIDs
		}
		if dd, err := d(); err == nil {
			return dd.ProviderIDs
		}
		return nil
	}
	query := func(kind source.ItemKind, ids source.ProviderIDs, season, episode int) (source.StreamQuery, bool) {
		q := source.StreamQuery{Kind: kind, IMDb: ids["imdb"], TMDB: ids["tmdb"], Season: season, Episode: episode}
		return q, q.Valid()
	}
	e, err := s.cat.Get(ctx, a.catalog, catalog.ItemKey{SourceID: v.id, ViewKey: v.scope.ViewKey, ItemID: ref.Item})
	if err == nil && e.Kind != source.KindMovie && e.Kind != source.KindEpisode {
		return source.StreamQuery{}, false
	}
	if err == nil && e.Kind == source.KindMovie {
		if q, ok := query(source.KindMovie, e.ProviderIDs, 0, 0); ok {
			return q, true
		}
	}
	d := detail()
	switch d.Kind {
	case source.KindMovie:
		ids := d.ProviderIDs
		if len(ids) == 0 && err == nil {
			ids = e.ProviderIDs
		}
		return query(source.KindMovie, ids, 0, 0)
	case source.KindEpisode:
		det, ok := v.src.(source.Detailer)
		if !ok || d.ParentID == "" || d.Number < 1 {
			return source.StreamQuery{}, false
		}
		season, err := det.Detail(ctx, viewer, d.ParentID)
		if err != nil || season.Kind != source.KindSeason || season.ParentID == "" || season.Number < 1 {
			// Specials (season 0) are numbered differently from one
			// provider to the next.
			return source.StreamQuery{}, false
		}
		ids := idsOf(season.ParentID, func() (source.Detail, error) { return det.Detail(ctx, viewer, season.ParentID) })
		return query(source.KindEpisode, ids, int(season.Number), int(d.Number))
	}
	return source.StreamQuery{}, false
}

// streamFinders are the sources the caller sees that find titles by ID
// and play, other than v, in source order.
func streamFinders(a *access, v visible) []visible {
	var out []visible
	for _, x := range a.sortedSources() {
		if _, ok := x.src.(source.StreamFinder); ok && x.id != v.id && source.Has(x.src, source.Play) {
			out = append(out, x)
		}
	}
	return out
}

// streamedCache keeps titles' streamed versions for streamedKept.
type streamedCache struct {
	mu sync.Mutex
	m  map[string]streamedEntry
	// gone is when each version, by goneKey, failed to open as no longer
	// listed (see streamedGone).
	gone map[string]time.Time
}

type streamedEntry struct {
	at   time.Time
	list []source.Version
}

func (c *streamedCache) get(key string, now time.Time) ([]source.Version, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || now.Sub(e.at) > streamedKept {
		return nil, false
	}
	return e.list, true
}

func (c *streamedCache) put(key string, list []source.Version, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]streamedEntry{}
	}
	if len(c.m) >= streamedKeptMax {
		for k, e := range c.m {
			if now.Sub(e.at) > streamedKept || len(c.m) >= streamedKeptMax {
				delete(c.m, k)
			}
		}
	}
	c.m[key] = streamedEntry{at: now, list: list}
}

func goneKey(key, vid string) string { return key + "|" + vid }

// forget leaves version vid out of key's list for streamedGone.
func (c *streamedCache) forget(key, vid string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gone == nil {
		c.gone = map[string]time.Time{}
	}
	for k, at := range c.gone {
		if now.Sub(at) > streamedGone {
			delete(c.gone, k)
		}
	}
	if len(c.gone) < streamedKeptMax*maxStreamedFound {
		c.gone[goneKey(key, vid)] = now
	}
}

// isGone says whether version vid of key failed to open within streamedGone.
func (c *streamedCache) isGone(key, vid string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	at, ok := c.gone[goneKey(key, vid)]
	return ok && now.Sub(at) <= streamedGone
}

// findStreamed lists the item's streamed versions, at most maxStreamedFound,
// from the caller's StreamFinders in order; nil when it has none, or on
// failure (logged).
func (s *Service) findStreamed(ctx context.Context, a *access, v visible, ref source.Ref, viewer source.Viewer, detail func() source.Detail) []streamedVersion {
	finders := streamFinders(a, v)
	if len(finders) == 0 {
		return nil
	}
	q, ok := s.streamedQuery(ctx, a, v, ref, viewer, detail)
	if !ok {
		return nil
	}
	var out []streamedVersion
	for _, x := range finders {
		f := x.src.(source.StreamFinder)
		key := x.id + "|" + q.Key()
		list, ok := s.streamed.get(key, time.Now())
		if !ok {
			var err error
			list, err = f.FindStreams(ctx, x.viewer(a.userID), q, maxStreamedFound)
			if err != nil {
				why := redactText(err.Error())
				if ctx.Err() != nil {
					why = "they took longer than " + streamedWait.String()
				}
				s.log.Warn("playback: streamed versions left out", "source", x.id, "item", ref.String(), "title", q.Key(), "why", why)
				continue
			}
			s.streamed.put(key, list, time.Now())
		}
		for _, sv := range list {
			if len(out) == maxStreamedFound {
				break
			}
			if s.streamed.isGone(key, sv.ID, time.Now()) {
				continue
			}
			out = append(out, streamedVersion{src: x, finder: f, q: q, vid: sv.ID, id: streamedID(x.id, q, sv.ID), label: streamedVersionLabel(sv), meta: sv})
		}
	}
	if len(out) > 0 {
		s.log.Info("playback: streamed versions", "item", ref.String(), "title", q.Key(), "count", len(out))
	}
	return out
}

// streamedSearch is findStreamed under way in the background.
type streamedSearch struct {
	done <-chan []streamedVersion
	// deadline is when it gives up.
	deadline time.Time
	once     sync.Once
	mu       sync.Mutex
	got      []streamedVersion
	over     bool
	// skip are streamed version IDs wait leaves out: ones that failed to
	// open for this request (withoutStreamed).
	skip []string
}

// streamedOf starts findStreamed in the background, for at most
// streamedWait. It runs on after the request has been answered, so what
// it finds is kept (streamedCache) for the next ticket: a retry, after
// the owned copy failed, lists what a slow AIOStreams found too late
// for the first. Nil when the item can't have streamed versions.
func (s *Service) streamedOf(r *http.Request, a *access, v visible, ref source.Ref, viewer source.Viewer, detail func() source.Detail) *streamedSearch {
	if len(streamFinders(a, v)) == 0 || !source.IsLibrary(v.src) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), streamedWait)
	done := make(chan []streamedVersion, 1)
	go func() {
		defer cancel()
		done <- s.findStreamed(ctx, a, v, ref, viewer, detail)
	}()
	return &streamedSearch{done: done, deadline: time.Now().Add(streamedWait)}
}

// wait is what the search found, waiting for it at most limit (and not
// past its deadline); nil if it found none or isn't done by then.
func (x *streamedSearch) wait(limit time.Duration) []streamedVersion {
	if x == nil {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.over {
		return x.kept()
	}
	limit = min(limit, time.Until(x.deadline))
	timer := time.NewTimer(max(limit, 0))
	defer timer.Stop()
	select {
	case x.got = <-x.done:
		x.over = true
	case <-timer.C:
		select {
		case x.got = <-x.done:
			x.over = true
		default:
		}
	}
	return x.kept()
}

// kept is x.got without the versions in x.skip. x.mu is held.
func (x *streamedSearch) kept() []streamedVersion {
	if len(x.skip) == 0 {
		return x.got
	}
	var out []streamedVersion
	for _, sv := range x.got {
		if !slices.Contains(x.skip, sv.id) {
			out = append(out, sv)
		}
	}
	return out
}

// streamedPick is the streamed version a request names, checked against
// the item it is made for; on failure it says why.
func (s *Service) streamedPick(r *http.Request, a *access, v visible, ref source.Ref, viewer source.Viewer, detail func() source.Detail, raw string) (*streamedVersion, *playFail) {
	bad := &playFail{http.StatusBadRequest, "bad_request", "version is not one of this item's"}
	srcID, key, vid, ok := parseStreamedID(raw)
	if !ok {
		return nil, bad
	}
	x, seen := a.sources[srcID]
	if !seen || srcID == v.id {
		return nil, bad
	}
	f, finds := x.src.(source.StreamFinder)
	if !finds || !source.Has(x.src, source.Play) {
		return nil, bad
	}
	ctx, cancel := sourceCtx(r)
	defer cancel()
	q, ok := s.streamedQuery(ctx, a, v, ref, viewer, detail)
	if !ok || q.Key() != key {
		return nil, bad
	}
	return &streamedVersion{src: x, finder: f, q: q, vid: vid, id: raw, label: streamedLabel}, nil
}

// probeStreamed opens a streamed version at its source and probes it as
// any stream. Unless the viewer picked it, one that is not as long as
// the item (wrongLength of runtime) is refused: another title filed
// under the same ID, or an episode numbered differently.
func (s *Service) probeStreamed(r *http.Request, a *access, ref source.Ref, sv *streamedVersion, runtime time.Duration) (probed, *playFail) {
	ctx, cancel := sourceCtx(r)
	stream, err := sv.finder.OpenFound(ctx, sv.src.viewer(a.userID), sv.q, sv.vid)
	cancel()
	switch {
	case r.Context().Err() != nil:
		return probed{}, &playFail{}
	case err != nil:
		s.log.Warn("playback: streamed version failed to open", "source", sv.src.id, "item", ref.String(), "version", sv.id,
			"err", redactText(err.Error()))
		if errors.Is(err, source.ErrNotFound) {
			// No longer listed: later tickets leave it out.
			s.streamed.forget(sv.src.id+"|"+sv.q.Key(), sv.vid, time.Now())
		}
		return probed{}, sourceFail(err)
	}
	if stream.FoundID != "" {
		// The request named the stream by an ID of an earlier form (one
		// a client kept): the ticket names it as the source does now.
		sv.vid, sv.id = stream.FoundID, streamedID(sv.src.id, sv.q, stream.FoundID)
	}
	pr, f := s.probeStreamKeyed(r, sv.src, ref, stream, mediaKey(sv.src.id, ref, sv.id))
	if f != nil {
		if f.status != 0 {
			s.log.Warn("playback: streamed version failed", "source", sv.src.id, "item", ref.String(), "version", sv.id, "error", f.code)
		}
		return probed{}, f
	}
	if wrongLength(pr.media.Duration, runtime) {
		pr.revoke()
		s.log.Warn("playback: streamed version passed over, it is not as long as the item", "source", sv.src.id, "item", ref.String(),
			"version", sv.id, "length", pr.media.Duration.Round(time.Second), "runtime", runtime.Round(time.Second))
		return probed{}, &playFail{http.StatusBadGateway, "source_unavailable", "the streamed copy is not this item"}
	}
	return pr, nil
}

// withStreamed is the ticket's versions: the owned ones (vc's, or the
// item's one, one), then the streamed ones, the one playing (if any)
// selected. Without streamed versions it is vc's list, as before.
func withStreamed(vc *versions, one []source.Version, streamed []streamedVersion, playing *streamedVersion) []MediaVersion {
	if len(streamed) == 0 && playing == nil {
		return vc.list()
	}
	out := vc.list()
	if vc == nil {
		for _, v := range one {
			out = append(out, MediaVersion{ID: v.ID, Label: playback.VersionLabel(v), Selected: playing == nil})
		}
	}
	listed := false
	for _, sv := range listedStreamed(streamed) {
		sel := playing != nil && sv.id == playing.id
		listed = listed || sel
		out = append(out, MediaVersion{ID: sv.id, Label: sv.label, Streamed: true, Selected: sel})
	}
	if playing != nil && !listed {
		out = append(out, MediaVersion{ID: playing.id, Label: playing.label, Streamed: true, Selected: true})
	}
	return out
}

// listedStreamed is the streamed copies a ticket lists: the first
// maxStreamed in AIOStreams's order, one of each file, then sorted by
// resolution, highest first, and by ID, so the menu shows them in the
// same order on every ticket however AIOStreams ordered them this time.
func listedStreamed(streamed []streamedVersion) []streamedVersion {
	var out []streamedVersion
	seen := map[string]bool{}
	for _, sv := range streamed {
		if len(out) == maxStreamed {
			break
		}
		// The same file from another place (at a second debrid service)
		// has its ID with "-2", "-3"... after it: the menu would show two
		// entries alike. It stays the server's to fall back on.
		file, _, _ := strings.Cut(sv.vid, "-")
		if seen[file] {
			continue
		}
		seen[file] = true
		out = append(out, sv)
	}
	class := func(sv streamedVersion) int {
		v := sv.meta
		v.Name = releaseWords.Replace(v.Name)
		m, ok := playback.MediaFromVersion(v)
		if !ok || m.Video == nil {
			return 0
		}
		return playback.ResolutionClass(m.Video.Width, m.Video.Height)
	}
	slices.SortStableFunc(out, func(a, b streamedVersion) int {
		if c := cmp.Compare(class(b), class(a)); c != 0 {
			return c
		}
		return cmp.Compare(a.id, b.id)
	})
	// Copies whose names say nothing of the picture are told apart by number.
	bare := 0
	for _, sv := range out {
		if sv.label == streamedLabel {
			bare++
		}
	}
	if bare > 1 {
		n := 0
		for i := range out {
			if out[i].label == streamedLabel {
				n++
				out[i].label = fmt.Sprintf("%s · Copy %d", streamedLabel, n)
			}
		}
	}
	return out
}
