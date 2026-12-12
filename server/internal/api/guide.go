package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// The guide.
//
// GET /api/v1/guide lists the caller's channels a page at a time, in
// channel-number order like GET /channels, each with its programs in a
// window; GET /api/v1/channels/{ref}/now gives one channel's current and
// next program. Programs come from each source's GuideReader, matched
// to channels by EPG ID (case-insensitive). A guide can be tens of
// megabytes of XMLTV, so it is never read per request: each source's (and
// for a per-user source, each account's) programs are fetched once for
// the whole span the API serves, indexed by EPG ID, and refetched in the
// background after guideRefresh while requests keep using the old copy. A
// request waits at most guideWait for a source's first fetch; past that,
// or while a source's guide can't be read (retried after guideRetry), the
// response is marked incomplete and its channels have what is cached, if
// anything.

const (
	// guidePast and guideAhead bound the windows the API serves: catch-up
	// reaches back a week, and guides rarely reach further ahead.
	guidePast  = 7 * 24 * time.Hour
	guideAhead = 7 * 24 * time.Hour
	// guideMaxWindow bounds one request's window.
	guideMaxWindow = 24 * time.Hour
	// guideRefresh is how old a source's cached guide gets before it is
	// fetched again (in the background).
	guideRefresh = 15 * time.Minute
	// guideRetry is how long after a failed fetch the next is tried,
	// doubling with each failure in a row up to guideRetryMax.
	guideRetry    = time.Minute
	guideRetryMax = 30 * time.Minute
	// guideWait bounds a request's wait for a source's first fetch.
	guideWait = 20 * time.Second
	// guideFetchTimeout bounds one fetch (a large XMLTV download and parse).
	guideFetchTimeout = 5 * time.Minute
	// maxProgramme is the longest program a window lookup looks back for.
	maxProgramme = 24 * time.Hour
	// guideMaxPerChannel caps one channel's programs in a response;
	// guideMaxProgrammes caps a source's guide (the rest are dropped).
	guideMaxPerChannel = 200
	guideMaxProgrammes = 100_000
	// guideMaxDescription caps a program's description, in bytes.
	guideMaxDescription = 2 << 10
)

// guideCache holds each (source, view)'s parsed guide.
type guideCache struct {
	mu      sync.Mutex
	entries map[catalog.Scope]*guideEntry
	// fetchWG counts background fetches, for tests.
	fetchWG sync.WaitGroup
}

type guideEntry struct {
	src source.Source // the instance fetched; a reload makes a new one
	// Under guideCache.mu:
	progs    guideIndex
	at       time.Time     // last successful fetch
	failedAt time.Time     // last failed fetch
	failures int           // failed fetches in a row
	loading  chan struct{} // non-nil while a fetch runs; closed when it ends
	took     time.Duration // how long the last successful fetch took
}

// guideIndex is programs by lower-cased EPG ID, each sorted by start.
type guideIndex map[string][]source.Programme

// newGuideIndex indexes the programs in [from, to), at most
// guideMaxProgrammes of them, their descriptions cut to
// guideMaxDescription: a source's guide is held once, here, and bounded
// whatever the source sends.
func newGuideIndex(progs []source.Programme, from, to time.Time) guideIndex {
	idx := guideIndex{}
	n := 0
	for _, p := range progs {
		k := strings.ToLower(strings.TrimSpace(p.EPGID))
		if k == "" || !p.Stop.After(from) || !p.Start.Before(to) {
			continue
		}
		if n++; n > guideMaxProgrammes {
			break
		}
		if len(p.Description) > guideMaxDescription {
			p.Description = strings.ToValidUTF8(p.Description[:guideMaxDescription], "")
		}
		idx[k] = append(idx[k], p)
	}
	for _, ps := range idx {
		slices.SortStableFunc(ps, func(a, b source.Programme) int { return a.Start.Compare(b.Start) })
	}
	return idx
}

// window returns epgID's programs overlapping [from, to), the first
// guideMaxPerChannel of them.
func (g guideIndex) window(epgID string, from, to time.Time) []source.Programme {
	ps := g[strings.ToLower(strings.TrimSpace(epgID))]
	if len(ps) == 0 {
		return nil
	}
	lo := sort.Search(len(ps), func(i int) bool { return ps[i].Start.After(from.Add(-maxProgramme)) })
	var out []source.Programme
	for _, p := range ps[lo:] {
		if !p.Start.Before(to) {
			break
		}
		if p.Stop.After(from) {
			if len(out) == guideMaxPerChannel {
				break
			}
			out = append(out, p)
		}
	}
	return out
}

// guideFor returns v's guide for userID's view of it. complete is false
// when the source has a guide that isn't (fully) at hand: still loading
// past guideWait, or its last fetch failed. A source without a guide has
// an empty, complete one.
func (s *Service) guideFor(ctx context.Context, v visible, userID string) (idx guideIndex, complete bool) {
	return s.guideWithin(ctx, v, userID, guideWait)
}

// guideWithin is guideFor waiting at most wait for a first fetch; with
// wait 0 it answers from what is cached, starting a fetch if one is due.
func (s *Service) guideWithin(ctx context.Context, v visible, userID string, wait time.Duration) (idx guideIndex, complete bool) {
	base, at, complete := s.ownGuide(ctx, v, userID, wait)
	return s.resolved(ctx, v, base, at), complete
}

// ownGuide is guideWithin for the source's own guide alone, with when it
// was fetched.
func (s *Service) ownGuide(ctx context.Context, v visible, userID string, wait time.Duration) (idx guideIndex, at time.Time, complete bool) {
	gr, ok := v.src.(source.GuideReader)
	if !ok || !source.Has(v.src, source.Guide) {
		return nil, time.Time{}, true
	}
	c := &s.guides
	key := v.scope
	now := time.Now()
	refresh := s.ownRefresh(v.id)
	c.mu.Lock()
	e := c.entries[key]
	if e == nil || e.src != v.src {
		e = &guideEntry{src: v.src}
		c.entries[key] = e
	}
	fresh := !e.at.IsZero() && now.Sub(e.at) < refresh
	if !fresh && e.loading == nil && now.Sub(e.failedAt) >= retryAfter(e.failures) {
		e.loading = make(chan struct{})
		c.fetchWG.Add(1)
		go s.fetchGuide(e, gr, v, v.viewer(userID))
	}
	idx, loading, failed, at := e.progs, e.loading, e.failedAt.After(e.at), e.at
	c.mu.Unlock()
	if idx != nil || loading == nil {
		// Fresh, stale while being refreshed, or failed: use what is here.
		return idx, at, idx != nil || !failed
	}
	if wait <= 0 {
		return nil, at, false
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-loading:
	case <-t.C:
	case <-ctx.Done():
	}
	c.mu.Lock()
	idx, ok, at = e.progs, e.progs != nil && e.loading == nil, e.at
	c.mu.Unlock()
	return idx, at, ok
}

// fetchGuide reads a source's guide for the span the API serves and
// installs its index.
func (s *Service) fetchGuide(e *guideEntry, gr source.GuideReader, v visible, viewer source.Viewer) {
	c := &s.guides
	defer c.fetchWG.Done()
	ctx, cancel := context.WithTimeout(context.Background(), guideFetchTimeout)
	defer cancel()
	now := time.Now()
	from, to := now.Add(-guidePast-time.Hour), now.Add(guideAhead+time.Hour)
	started := time.Now()
	progs, err := gr.Guide(ctx, viewer, from, to)
	took := time.Since(started)
	var idx guideIndex
	if err == nil {
		idx = newGuideIndex(progs, from, to)
	} else {
		s.log.Warn("guide: fetch failed", "source", v.id, "err", redactText(err.Error()))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		e.progs, e.at, e.failures, e.took = idx, time.Now(), 0, took
	} else {
		e.failedAt = time.Now()
		e.failures++
	}
	close(e.loading)
	e.loading = nil
	// Drop the guides of sources no longer loaded (or rebuilt).
	for k, o := range c.entries {
		if l := s.reg.get(k.SourceID); l == nil || l.src != o.src {
			if o.loading == nil {
				delete(c.entries, k)
			}
		}
	}
}

// retryAfter is how long after the last of failures failed fetches in a
// row the next is tried: guideRetry, doubling, up to guideRetryMax.
func retryAfter(failures int) time.Duration {
	d := guideRetry
	for i := 1; i < failures && d < guideRetryMax; i++ {
		d *= 2
	}
	return min(d, guideRetryMax)
}

// onNow returns epgID's program on at now, if any.
func (g guideIndex) onNow(epgID string, now time.Time) (source.Programme, bool) {
	return airing(g[strings.ToLower(strings.TrimSpace(epgID))], now)
}

// airing returns the program in ps (sorted by start) on at now: the
// last to start by now, if it hasn't ended.
func airing(ps []source.Programme, now time.Time) (source.Programme, bool) {
	i := sort.Search(len(ps), func(i int) bool { return ps[i].Start.After(now) })
	for j := i - 1; j >= 0 && j >= i-4; j-- {
		// A guide's overlaps: look a few back for one still running.
		if ps[j].Stop.After(now) {
			return ps[j], true
		}
	}
	return source.Programme{}, false
}

// airingMatching returns the (lower-cased) EPG IDs whose program on at
// now has every word of words as a word prefix of its title, as search
// matches titles, sorted, at most max of them.
func (g guideIndex) airingMatching(words []string, now time.Time, max int) []string {
	var out []string
	for k, ps := range g {
		if p, ok := airing(ps, now); ok && !p.Placeholder && titleMatches(p.Title, words) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	if len(out) > max {
		out = out[:max]
	}
	return out
}

// searchWords splits a search into lower-cased words, as the catalog's
// search does.
func searchWords(q string) []string {
	ws := lowerWords(q)
	if len(ws) > 8 {
		ws = ws[:8]
	}
	return ws
}

func lowerWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
}

// titleMatches reports whether every word is a prefix of a word of title.
func titleMatches(title string, words []string) bool {
	if len(words) == 0 {
		return false
	}
	tw := lowerWords(title)
	for _, w := range words {
		if !slices.ContainsFunc(tw, func(t string) bool { return strings.HasPrefix(t, w) }) {
			return false
		}
	}
	return true
}

// Programme is one guide entry. Catchup is true when it can be played
// from the channel's archive (see catchup.go).
type Programme struct {
	Start       time.Time `json:"start"`
	Stop        time.Time `json:"stop"`
	Title       string    `json:"title"`
	Subtitle    string    `json:"subtitle,omitempty"`
	Description string    `json:"description,omitempty"`
	Categories  []string  `json:"categories,omitempty"`
	Catchup     bool      `json:"catchup,omitempty"`
	// StartOver: the program is on now and can be played from its start
	// from the channel's archive (catchup.go's Start over).
	StartOver bool `json:"start_over,omitempty"`
	// Placeholder: an admin's stand-in block for a channel with no
	// guide, named after the channel; it can't be recorded or played back.
	Placeholder bool `json:"placeholder,omitempty"`
	// Image is the program's artwork (its guide icon, or the poster of
	// the film or series it matches) and Backdrop wide artwork (the
	// match's backdrop), both image API paths, absent when there is none:
	// a client then shows the channel's image. See liveart.go.
	Image    string `json:"image,omitempty"`
	Backdrop string `json:"backdrop,omitempty"`
	// Recording is the caller's view of a recording of this airing (see
	// dvr.go), absent when there is none.
	Recording *ProgrammeRecording `json:"recording,omitempty"`
}

// programmeJSON describes p, a program on a channel of v's.
func (s *Service) programmeJSON(a *access, v visible, p source.Programme) Programme {
	out := Programme{Start: p.Start.UTC(), Stop: p.Stop.UTC(), Title: p.Title, Subtitle: p.Subtitle,
		Description: p.Description, Categories: p.Categories, Placeholder: p.Placeholder}
	if p.Placeholder {
		return out
	}
	out.Image, out.Backdrop = s.programmeArt(a, v, p)
	return out
}

// GuideChannel is a channel and its programs in the window, by start.
type GuideChannel struct {
	Channel    Item        `json:"channel"`
	Programmes []Programme `json:"programmes"`
	// Recordable: the caller may record this channel's programs
	// (POST /api/v1/recordings).
	Recordable bool `json:"recordable,omitempty"`
}

// Guide is GET /api/v1/guide. Next is the cursor for the next page of
// channels; Incomplete means some source's guide is still loading or
// couldn't be read, so ask again shortly.
type Guide struct {
	From       time.Time      `json:"from"`
	To         time.Time      `json:"to"`
	Channels   []GuideChannel `json:"channels"`
	Next       string         `json:"next,omitempty"`
	Incomplete bool           `json:"incomplete,omitempty"`
}

// NowNext is GET /api/v1/channels/{ref}/now: the program on now and the
// one after it, each null if the guide has none.
type NowNext struct {
	Channel    Item       `json:"channel"`
	Now        *Programme `json:"now"`
	Next       *Programme `json:"next"`
	Incomplete bool       `json:"incomplete,omitempty"`
	// Recordable: as GuideChannel's.
	Recordable bool `json:"recordable,omitempty"`
}

// parseGuideTime reads RFC 3339 or Unix seconds.
func parseGuideTime(raw string) (time.Time, error) {
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return time.Unix(n, 0), nil
	}
	return time.Parse(time.RFC3339, raw)
}

// guideWindow reads ?from= and ?to=; on failure it has answered.
func guideWindow(w http.ResponseWriter, r *http.Request, now time.Time) (from, to time.Time, ok bool) {
	q := r.URL.Query()
	var err error
	if v := q.Get("from"); v != "" {
		if from, err = parseGuideTime(v); err != nil {
			badRequest(w, "from must be RFC 3339 or Unix seconds")
			return from, to, false
		}
	}
	if v := q.Get("to"); v != "" {
		if to, err = parseGuideTime(v); err != nil {
			badRequest(w, "to must be RFC 3339 or Unix seconds")
			return from, to, false
		}
	}
	const span = 7 * time.Hour // the default window, an hour back and six ahead
	switch {
	case from.IsZero() && to.IsZero():
		from, to = now.Add(-time.Hour), now.Add(span-time.Hour)
	case to.IsZero():
		to = from.Add(span)
	case from.IsZero():
		from = to.Add(-span)
	}
	switch {
	case !to.After(from):
		badRequest(w, "to must be after from")
	case to.Sub(from) > guideMaxWindow:
		badRequest(w, "the window is at most 24 hours")
	case from.Before(now.Add(-guidePast)) || to.After(now.Add(guideAhead)):
		badRequest(w, "the guide reaches 7 days back and 7 days ahead")
	default:
		return from.UTC(), to.UTC(), true
	}
	return from, to, false
}

func (s *Service) guide(w http.ResponseWriter, r *http.Request) {
	from, to, ok := guideWindow(w, r, time.Now())
	if !ok {
		return
	}
	q := r.URL.Query()
	o := catalog.ListOptions{Cursor: q.Get("cursor"), Limit: 100}
	if len(o.Cursor) > 2048 {
		httpapi.Error(w, http.StatusBadRequest, "bad_cursor", "invalid cursor")
		return
	}
	if n, ok := limitParam(w, r, 500); !ok {
		return
	} else if n > 0 {
		o.Limit = n
	}
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	o.Access = a.catalog
	out := Guide{From: from, To: to, Channels: []GuideChannel{}}
	now := time.Now()
	lineupItem := ""
	if c := q.Get("category"); c != "" {
		ref, err := source.ParseRef(c)
		if err != nil {
			badRequest(w, "invalid category")
			return
		}
		if ref.Source == lineupSource {
			lineupItem = ref.Item
		} else if _, ok := a.sources[ref.Source]; !ok {
			// A category of a source the caller can't see is empty.
			httpapi.JSON(w, http.StatusOK, out)
			return
		} else {
			o.Category = catalog.CategoryRef{SourceID: ref.Source, ID: ref.Item}
		}
	}
	var p catalog.Page
	var err error
	if lineupItem != "" {
		var known bool
		if p, known, err = s.lineupPage(r.Context(), a, o, lineupItem); err == nil && !known {
			badRequest(w, "invalid category")
			return
		}
	} else {
		p, err = s.cat.Channels(r.Context(), o)
	}
	if errors.Is(err, catalog.ErrBadCursor) {
		httpapi.Error(w, http.StatusBadRequest, "bad_cursor", "invalid cursor")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	type got struct {
		idx      guideIndex
		complete bool
	}
	guides := map[string]got{}
	marks, err := s.guideMarksFor(r.Context(), a, from, to)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// Every source's guide fetch starts before any is waited for: two
	// cold sources take as long as the slower, not both.
	started := map[string]bool{}
	for _, e := range p.Items {
		if v, ok := a.sources[e.Key.SourceID]; ok && !started[v.id] {
			started[v.id] = true
			s.ownGuide(r.Context(), v, a.userID, 0)
		}
	}
	for _, e := range p.Items {
		it, ok := s.entryJSON(a, e)
		if !ok {
			continue
		}
		v := a.sources[e.Key.SourceID]
		g, seen := guides[v.id]
		if !seen {
			g.idx, g.complete = s.guideFor(r.Context(), v, a.userID)
			guides[v.id] = g
			out.Incomplete = out.Incomplete || !g.complete
		}
		gc := GuideChannel{Channel: it, Programmes: []Programme{}, Recordable: e.EPGID != "" && marks.recordable(v)}
		days := catchupDays(v, e.Item)
		if e.EPGID != "" {
			for _, pr := range g.idx.window(e.EPGID, from, to) {
				pj := s.programmeJSON(a, v, pr)
				pj.Catchup = catchupOK(days, pr, now)
				pj.StartOver = startOverOn(days, pr, now)
				pj.Recording = marks.mark(v, e.Key.ItemID, pr, now)
				gc.Programmes = append(gc.Programmes, pj)
			}
		}
		out.Channels = append(out.Channels, gc)
	}
	if r.Context().Err() != nil {
		return
	}
	out.Next = p.Next
	httpapi.JSON(w, http.StatusOK, out)
}

func (s *Service) channelNow(w http.ResponseWriter, r *http.Request) {
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	ref, v, ok := s.refFor(w, r, a, "ref")
	if !ok {
		return
	}
	idx, complete := s.guideFor(r.Context(), v, a.userID)
	if r.Context().Err() != nil {
		return
	}
	out, ok, err := s.nowNext(r.Context(), a, ref, v, idx, complete, time.Now())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !ok {
		notFound(w)
		return
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// maxNowNexts is how many channels one GET /api/v1/channels/now may ask about.
const maxNowNexts = 100

// NowNexts is GET /api/v1/channels/now?refs=: each asked channel's
// NowNext by its ref as asked. A ref that isn't a channel the caller can
// see is left out.
type NowNexts struct {
	Channels map[string]NowNext `json:"channels"`
}

// channelsNow answers GET /api/v1/channels/now?refs=a,b,c: several
// channels' now and next in one request (Home's live cards), each source's
// guide read once.
func (s *Service) channelsNow(w http.ResponseWriter, r *http.Request) {
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	var refs []string
	for _, raw := range r.URL.Query()["refs"] {
		for _, ref := range strings.Split(raw, ",") {
			if ref = strings.TrimSpace(ref); ref != "" && !slices.Contains(refs, ref) {
				refs = append(refs, ref)
			}
		}
	}
	if len(refs) > maxNowNexts {
		badRequest(w, "at most %d refs", maxNowNexts)
		return
	}
	type guide struct {
		idx      guideIndex
		complete bool
	}
	guides := map[string]guide{}
	out := NowNexts{Channels: map[string]NowNext{}}
	now := time.Now()
	for _, raw := range refs {
		ref, v, ok := s.refSeen(r.Context(), a, raw)
		if !ok {
			continue
		}
		g, seen := guides[v.id]
		if !seen {
			g.idx, g.complete = s.guideFor(r.Context(), v, a.userID)
			guides[v.id] = g
		}
		if r.Context().Err() != nil {
			return
		}
		nn, ok, err := s.nowNext(r.Context(), a, ref, v, g.idx, g.complete, now)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if ok {
			out.Channels[raw] = nn
		}
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// nowNext is a channel's program on now and the next one, from its
// source's guide idx; false when ref isn't a channel the caller can see.
func (s *Service) nowNext(ctx context.Context, a *access, ref source.Ref, v visible, idx guideIndex, complete bool, now time.Time) (NowNext, bool, error) {
	e, err := s.cat.Get(ctx, a.catalog, catalogKey(v, ref))
	if errors.Is(err, catalog.ErrNotFound) || (err == nil && e.Kind != source.KindChannel) {
		return NowNext{}, false, nil
	}
	if err != nil {
		return NowNext{}, false, err
	}
	it, ok := s.entryJSON(a, e)
	if !ok {
		return NowNext{}, false, nil
	}
	out := NowNext{Channel: it, Incomplete: !complete}
	marks, err := s.channelMarksFor(ctx, a, now, now.Add(guideMaxWindow), v.id, ref.Item)
	if err != nil {
		return NowNext{}, false, err
	}
	out.Recordable = e.EPGID != "" && marks.recordable(v)
	if e.EPGID != "" {
		// Only the two kept are built (art, sealed image refs, marks): the window holds a day.
		days := catchupDays(v, e.Item)
		build := func(pr source.Programme) *Programme {
			pj := s.programmeJSON(a, v, pr)
			pj.StartOver = startOverOn(days, pr, now)
			pj.Recording = marks.mark(v, ref.Item, pr, now)
			return &pj
		}
		for _, pr := range idx.window(e.EPGID, now, now.Add(guideMaxWindow)) {
			if out.Next != nil {
				break
			}
			switch {
			case out.Now == nil && !pr.Start.After(now):
				out.Now = build(pr)
			case pr.Start.After(now):
				out.Next = build(pr)
			}
		}
	}
	return out, true, nil
}
