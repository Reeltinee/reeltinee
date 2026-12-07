package api

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Program artwork.
//
// A guide program's image and backdrop come from the first of:
//
//  1. Its guide icon (XMLTV <icon src>, source.Programme.Icon) as image,
//     with no backdrop.
//  2. A film or series in the index the caller may see whose title matches
//     the program's exactly, as catalog.MatchTitle normalizes titles
//     (case, punctuation, apostrophes, a leading "The", spaces, an "XX -"
//     prefix and a trailing "(YYYY)"): its poster as image and, once
//     fetched, its backdrop. When the guide gives a year (XMLTV <date>) the
//     film or series must have that year. A program the guide marks as an
//     episode (an episode number or sub-title) matches only a series, by
//     its title, and its date is not compared: it is the episode's, not the
//     series'. Nothing is guessed: a title that doesn't normalize to the
//     same string is no match.
//  3. Nothing: clients show the channel's own image (channel.image).
//
// Programs that are rarely a film or series in a library are never
// matched: those with a category with the word news, sport, sports or
// weather, and those whose title has the word news, live, sportscenter or
// weather (artSkipped).
//
// A guide request never waits for any of this. The titles to match are
// read from the index (catalog.Titles) into memory in the background, at
// most every artIndexRefresh, and matched in memory; until the first read
// is done programs simply have no matched art. Each normalized title's
// result (the candidates, or none) is cached for artTTL, at most
// artMaxTitles of them, and the cache is emptied when the titles are read
// again. A backdrop isn't in the index: it is read from the item's source
// (source.Detailer) in the background, at most artFetches at once, and
// served from then on (kept artTTL, artRetry after a failure, at most
// artMaxBackdrops). Every URL goes out through the image proxy, under the
// source that named it, so the caller must be able to see that source,
// and a candidate is used only if its scope is one of the caller's.
//
// AIOStreams isn't asked: it has no index, and a search per title would
// be a remote call per program.

const (
	artIndexRefresh = 15 * time.Minute
	// artIndexMax bounds the titles read from the index; artPerTitle the
	// copies kept for one normalized title.
	artIndexMax = 200_000
	artPerTitle = 8
	artTTL      = 6 * time.Hour
	// artMaxTitles and artMaxBackdrops bound the caches: a full cache
	// drops its expired entries, then, if still full, everything.
	artMaxTitles    = 20_000
	artMaxBackdrops = 5_000
	artRetry        = 10 * time.Minute
	artFetches      = 2
	artFetchTimeout = 10 * time.Second
)

// artCandidate is one film or series a program title can match.
type artCandidate struct {
	key    catalog.ItemKey
	kind   source.ItemKind
	year   int
	image  string
	remote bool
}

type artMatch struct {
	cands []artCandidate // nil: no match
	until time.Time
}

type artBackdrop struct {
	url   string // "" for none
	until time.Time
}

// liveArt matches programs to the index's films and series.
type liveArt struct {
	mu        sync.Mutex
	index     map[string][]artCandidate // by normalized title
	builtAt   time.Time
	building  bool
	matches   map[string]artMatch
	backdrops map[catalog.ItemKey]artBackdrop
	fetching  map[catalog.ItemKey]bool
	// wg counts background work, for tests.
	wg sync.WaitGroup
}

var (
	artSkipCategoryWords = []string{"news", "sport", "sports", "weather"}
	artSkipTitleWords    = []string{"news", "live", "sportscenter", "weather"}
)

// artSkipped reports whether p is never matched: see the package comment.
func artSkipped(p source.Programme) bool {
	for _, c := range p.Categories {
		for _, w := range lowerWords(c) {
			if slices.Contains(artSkipCategoryWords, w) {
				return true
			}
		}
	}
	for _, w := range lowerWords(p.Title) {
		if slices.Contains(artSkipTitleWords, w) {
			return true
		}
	}
	return false
}

// newArtIndex groups titles by normalized title, each group's copies
// local first, then by key, at most artPerTitle of them.
func newArtIndex(ts []catalog.Titled) map[string][]artCandidate {
	idx := map[string][]artCandidate{}
	for _, t := range ts {
		norm, y := catalog.MatchTitle(t.Title)
		if norm == "" {
			continue
		}
		if t.Year != 0 {
			y = t.Year
		}
		idx[norm] = append(idx[norm], artCandidate{key: t.Key, kind: t.Kind, year: y, image: t.Image, remote: t.Remote})
	}
	for k, cs := range idx {
		slices.SortFunc(cs, func(a, b artCandidate) int {
			if a.remote != b.remote {
				if a.remote {
					return 1
				}
				return -1
			}
			return compareKeys(a.key, b.key)
		})
		if len(cs) > artPerTitle {
			idx[k] = slices.Clip(cs[:artPerTitle])
		}
	}
	return idx
}

func compareKeys(a, b catalog.ItemKey) int {
	return cmp.Or(strings.Compare(a.SourceID, b.SourceID), strings.Compare(a.ViewKey, b.ViewKey),
		strings.Compare(a.ItemID, b.ItemID))
}

// artCandidates returns the films and series p's title matches, from the
// cache or the in-memory index (nil when nothing does, or the index isn't
// read yet), starting a read of the index when one is due.
func (s *Service) artCandidates(p source.Programme) []artCandidate {
	if artSkipped(p) {
		return nil
	}
	norm, year := catalog.MatchTitle(p.Title)
	if norm == "" {
		return nil
	}
	if p.Year != 0 {
		year = p.Year
	}
	if p.Episode {
		year = 0 // the episode's date, not the series'
	}
	key := norm + "|" + strconv.Itoa(year) + "|" + strconv.FormatBool(p.Episode)
	l := &s.art
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.building && (l.builtAt.IsZero() || now.Sub(l.builtAt) >= artIndexRefresh) {
		l.building = true
		l.wg.Add(1)
		go s.buildArtIndex()
	}
	if l.index == nil {
		return nil
	}
	if m, ok := l.matches[key]; ok && now.Before(m.until) {
		return m.cands
	}
	var cands []artCandidate
	for _, c := range l.index[norm] {
		if p.Episode && c.kind != source.KindSeries {
			continue
		}
		if year != 0 && c.year != year {
			continue
		}
		cands = append(cands, c)
	}
	if l.matches == nil || len(l.matches) >= artMaxTitles {
		l.matches = pruned(l.matches, now, func(m artMatch) time.Time { return m.until }, artMaxTitles)
	}
	l.matches[key] = artMatch{cands: cands, until: now.Add(artTTL)}
	return cands
}

// pruned is m without its expired entries, or empty if that leaves it
// still holding max or more.
func pruned[K comparable, V any](m map[K]V, now time.Time, until func(V) time.Time, max int) map[K]V {
	for k, v := range m {
		if !now.Before(until(v)) {
			delete(m, k)
		}
	}
	if m == nil || len(m) >= max {
		return map[K]V{}
	}
	return m
}

// buildArtIndex reads the index's titles and installs them, emptying the
// match cache.
func (s *Service) buildArtIndex() {
	l := &s.art
	defer l.wg.Done()
	ctx, cancel := context.WithTimeout(context.Background(), guideFetchTimeout)
	defer cancel()
	ts, err := s.cat.Titles(ctx, artIndexMax)
	var idx map[string][]artCandidate
	if err == nil {
		idx = newArtIndex(ts)
	} else {
		s.log.Warn("guide art: reading titles failed", "err", err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.building = false
	l.builtAt = time.Now() // after a failure too: try again at the next refresh
	if err == nil {
		l.index, l.matches = idx, nil
	}
}

// programmeArt is p's image and backdrop as API paths: see the comment at
// the top of this file. v is the source of p's channel.
func (s *Service) programmeArt(a *access, v visible, p source.Programme) (image, backdrop string) {
	if p.Icon != "" {
		return s.img.path(v.id, p.Icon), ""
	}
	if a.restricted() {
		// The artwork is that of a film or series the index holds with
		// the program's title, whatever its rating.
		return "", ""
	}
	for _, c := range s.artCandidates(p) {
		cv, ok := a.sources[c.key.SourceID]
		if !ok || cv.scope != c.key.Scope() {
			continue
		}
		return s.img.path(cv.id, c.image), s.img.path(cv.id, s.artBackdrop(a, cv, c.key))
	}
	return "", ""
}

// artBackdrop is key's backdrop URL if it has been read, else "" and, if
// a fetch slot is free, a read of it is started in the background.
func (s *Service) artBackdrop(a *access, v visible, key catalog.ItemKey) string {
	l := &s.art
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if b, ok := l.backdrops[key]; ok && now.Before(b.until) {
		return b.url
	}
	if l.fetching[key] || len(l.fetching) >= artFetches {
		return ""
	}
	det, ok := v.src.(source.Detailer)
	if !ok {
		l.putBackdrop(key, "", now.Add(artTTL))
		return ""
	}
	if l.fetching == nil {
		l.fetching = map[catalog.ItemKey]bool{}
	}
	l.fetching[key] = true
	l.wg.Add(1)
	go func(viewer source.Viewer) {
		defer l.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), artFetchTimeout)
		defer cancel()
		d, err := det.Detail(ctx, viewer, key.ItemID)
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.fetching, key)
		if err != nil {
			l.putBackdrop(key, "", time.Now().Add(artRetry))
			return
		}
		l.putBackdrop(key, d.Backdrop, time.Now().Add(artTTL))
	}(v.viewer(a.userID))
	return ""
}

// putBackdrop caches key's backdrop until until; l.mu is held.
func (l *liveArt) putBackdrop(key catalog.ItemKey, url string, until time.Time) {
	if l.backdrops == nil || len(l.backdrops) >= artMaxBackdrops {
		l.backdrops = pruned(l.backdrops, time.Now(), func(b artBackdrop) time.Time { return b.until }, artMaxBackdrops)
	}
	l.backdrops[key] = artBackdrop{url: url, until: until}
}
