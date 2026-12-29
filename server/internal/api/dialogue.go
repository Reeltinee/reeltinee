package api

// Dialogue search (REELTINEE_DIALOGUE_SEARCH): a member types a line they
// remember and Search answers with the film or episode and the moment,
// which plays from there. No model guesses anything: the lines are the
// titles' own subtitles, indexed for full text search.
//
// The indexer runs on the leading server. It walks the films and episodes
// of every library source that can convert subtitles (source.TextSubtitler:
// Jellyfin), newest first, reads one text subtitle of each as WebVTT and
// stores its cues (catalog/dialogue.go). It asks the media server for at
// most one item every dialogueItemEvery, plus one episode list every
// dialogueListEvery while it walks a source's series, so a first pass over
// a big library takes hours by design. Every call is made as a viewer of
// the source: a shared source's own configured account, and for a per-user
// source the account of the first view (a mapped account) whose catalog
// holds the title. Media the source streams from elsewhere (a .strm file,
// a plugin's item such as Gelato's) is never read: Jellyfin would fetch
// the whole stream to find a subtitle in it.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/dialogue"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// CapabilityDialogueSearch is what GET /api/v1/server lists while dialogue
// search is on, so apps show its results only then.
const CapabilityDialogueSearch = "dialogue_search"

// The indexer's pace, variables for tests.
var (
	// dialogueItemEvery: at most one film or episode read every this; each
	// is two or three requests to the media server, one of which may have
	// it extract a subtitle from the video file.
	dialogueItemEvery = 3 * time.Second
	// dialogueListEvery: at most one series' episode list asked every this.
	dialogueListEvery = 2 * time.Second
	// dialoguePassEvery: how long the indexer rests after a pass that
	// found nothing left to do, before it walks the catalog again.
	dialoguePassEvery = 6 * time.Hour
	// dialogueStartDelay gives the catalog and sources a moment after a
	// start.
	dialogueStartDelay = 2 * time.Minute
	// dialogueRetry is when an item whose read failed is tried again.
	dialogueRetry = 24 * time.Hour
	// dialogueLogEvery: progress is logged once per this many items read.
	dialogueLogEvery = 100
)

// dialogueState is the indexer's.
type dialogueState struct {
	on bool
}

// RunDialogue indexes dialogue until ctx ends, while dialogue search is
// on. Only the leading server runs it.
func (s *Service) RunDialogue(ctx context.Context) {
	if !s.dlg.on {
		return
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(dialogueStartDelay):
	}
	for {
		s.dialoguePass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(dialoguePassEvery):
		}
	}
}

// dialogueTarget is one film or episode to look at.
type dialogueTarget struct {
	item   catalog.DialogueItem
	viewer source.Viewer
	remote bool
}

// dialoguePass walks every library source once, indexing what is new,
// changed or due a retry, and forgetting what the catalog no longer has.
func (s *Service) dialoguePass(ctx context.Context) {
	views, err := s.accountViews(ctx)
	if err != nil {
		s.log.Warn("dialogue search: accounts", "err", err)
		return
	}
	// The indexer's own clock: at most one request of each kind every so
	// often, whichever source it goes to.
	pace := &dialoguePace{}
	for _, l := range s.reg.snapshot() {
		if ctx.Err() != nil {
			return
		}
		ts, ok := l.src.(source.TextSubtitler)
		if !ok || !source.IsLibrary(l.src) {
			continue
		}
		if err := s.dialogueSource(ctx, l, ts, views[l.id], pace); err != nil && ctx.Err() == nil {
			s.log.Warn("dialogue search: source", "source", l.id, "err", err)
		}
	}
}

// dialoguePace spaces the indexer's requests.
type dialoguePace struct {
	lastItem, lastList time.Time
}

func (p *dialoguePace) wait(ctx context.Context, last *time.Time, every time.Duration) bool {
	if d := time.Until(last.Add(every)); d > 0 {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
		}
	}
	*last = time.Now()
	return ctx.Err() == nil
}

// dialogueSource indexes one source.
func (s *Service) dialogueSource(ctx context.Context, l *loaded, ts source.TextSubtitler, accounts []catalog.View, pace *dialoguePace) error {
	viewerOf := func(viewKeys []string) (source.Viewer, bool) {
		if l.src.Identity() != source.PerUser {
			return source.Viewer{}, true
		}
		// A per-user source is read as the first account whose view
		// holds the title: its permissions let it see it.
		for _, k := range viewKeys {
			if i := slices.IndexFunc(accounts, func(v catalog.View) bool { return v.Key == k }); i >= 0 {
				return accounts[i].Viewer, true
			}
		}
		return source.Viewer{}, false
	}
	titles, err := s.cat.DialogueTitles(ctx, l.id)
	if err != nil {
		return err
	}
	states, err := s.cat.DialogueStates(ctx, l.id)
	if err != nil {
		return err
	}
	sr, series := l.src.(source.SeriesReader)
	var targets []dialogueTarget
	unlisted := map[string]bool{}
	for _, t := range titles {
		v, ok := viewerOf(t.ViewKeys)
		if !ok {
			// No enabled account to read it as now: what it has stays.
			unlisted[t.ItemID] = true
			continue
		}
		switch t.Kind {
		case source.KindMovie:
			targets = append(targets, dialogueTarget{viewer: v, remote: t.Remote, item: catalog.DialogueItem{
				SourceID: l.id, ItemID: t.ItemID, Kind: source.KindMovie, CatalogItem: t.ItemID,
				Title: t.Title, Image: t.Image, Added: t.Added, Stamp: dialogueStamp(t.Title, t.Added, t.Remote, 0, 0),
			}})
		case source.KindSeries:
			// A series whose episodes are all streamed has nothing to read.
			if !series || t.Remote {
				continue
			}
			if !pace.wait(ctx, &pace.lastList, dialogueListEvery) {
				return ctx.Err()
			}
			eps, err := s.dialogueEpisodes(ctx, sr, v, t.ItemID, pace)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				// Its episodes keep what they have until a pass lists them.
				s.log.Debug("dialogue search: episodes", "source", l.id, "err", err)
				unlisted[t.ItemID] = true
				continue
			}
			for _, e := range eps {
				if e.Kind != source.KindEpisode || e.ID == "" {
					continue
				}
				season, number := int(e.Season), int(e.Number)
				targets = append(targets, dialogueTarget{viewer: v, remote: e.Remote, item: catalog.DialogueItem{
					SourceID: l.id, ItemID: e.ID, Kind: source.KindEpisode, CatalogItem: t.ItemID,
					Title: e.Title, SeriesTitle: firstNonEmptyString(e.SeriesTitle, t.Title), Season: season, Episode: number,
					Image: e.Image, Added: e.Added, ContentRating: e.ContentRating, Stamp: dialogueStamp(e.Title, e.Added, e.Remote, season, number) + "|rating:" + e.ContentRating,
				}})
			}
		}
	}
	// Newest first, films and episodes together.
	slices.SortStableFunc(targets, func(a, b dialogueTarget) int { return b.item.Added.Compare(a.item.Added) })

	keep := make(map[string]bool, len(targets))
	for _, t := range targets {
		keep[t.item.ItemID] = true
	}
	for id, st := range states {
		if unlisted[st.CatalogItem] || unlisted[id] {
			keep[id] = true
		}
	}
	if n, err := s.cat.ForgetDialogue(ctx, l.id, keep); err != nil {
		return err
	} else if n > 0 {
		s.log.Info("dialogue search: forgot titles gone from the catalog", "source", l.id, "items", n)
	}

	read := 0
	now := time.Now()
	for _, t := range targets {
		st, had := states[t.item.ItemID]
		if had && st.Stamp == t.item.Stamp && (st.Status != catalog.DialogueFailed || now.Before(st.RetryAt)) {
			continue
		}
		var res catalog.DialogueResult
		if t.remote {
			// Never asked of the server: see the file's comment.
			res = catalog.DialogueResult{Status: catalog.DialogueNone, Index: -1}
		} else {
			if !pace.wait(ctx, &pace.lastItem, dialogueItemEvery) {
				return ctx.Err()
			}
			res = s.readDialogue(ctx, ts, t)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			read++
			if read%dialogueLogEvery == 0 {
				titles, lines, _, _ := s.cat.DialogueCounts(ctx)
				s.log.Info("dialogue search: indexing", "source", l.id, "read", read, "titles", titles, "lines", lines)
			}
		}
		if err := s.cat.SaveDialogue(ctx, t.item, res); err != nil {
			return err
		}
	}
	if read > 0 {
		titles, lines, _, _ := s.cat.DialogueCounts(ctx)
		s.log.Info("dialogue search: source done", "source", l.id, "read", read, "titles", titles, "lines", lines)
	}
	return nil
}

// dialogueEpisodes lists every episode of a series: in one request where
// the source lists a whole series for an empty season (Jellyfin and Emby
// do), else season by season.
func (s *Service) dialogueEpisodes(ctx context.Context, sr source.SeriesReader, v source.Viewer, seriesID string, pace *dialoguePace) ([]source.Item, error) {
	eps, err := sr.Episodes(ctx, v, seriesID, "")
	if err == nil || !errors.Is(err, source.ErrNotFound) {
		return eps, err
	}
	if !pace.wait(ctx, &pace.lastList, dialogueListEvery) {
		return nil, ctx.Err()
	}
	seasons, err := sr.Seasons(ctx, v, seriesID)
	if err != nil {
		return nil, err
	}
	eps = nil
	for _, sn := range seasons {
		if !pace.wait(ctx, &pace.lastList, dialogueListEvery) {
			return nil, ctx.Err()
		}
		got, err := sr.Episodes(ctx, v, seriesID, sn.ID)
		if err != nil {
			return nil, err
		}
		eps = append(eps, got...)
	}
	return eps, nil
}

// readDialogue reads one item's subtitle: which to read, then the file.
func (s *Service) readDialogue(ctx context.Context, ts source.TextSubtitler, t dialogueTarget) catalog.DialogueResult {
	failed := func(err error) catalog.DialogueResult {
		s.log.Debug("dialogue search: read", "source", t.item.SourceID, "err", err)
		return catalog.DialogueResult{Status: catalog.DialogueFailed, Index: -1, RetryAt: time.Now().Add(dialogueRetry)}
	}
	set, err := ts.TextSubtitles(ctx, t.viewer, t.item.ItemID)
	if err != nil {
		return failed(err)
	}
	sub, ok := dialogue.Pick(set)
	if !ok {
		return catalog.DialogueResult{Status: catalog.DialogueNone, Index: -1, VersionID: set.VersionID}
	}
	b, err := ts.TextSubtitleVTT(ctx, t.viewer, t.item.ItemID, set.VersionID, sub.Index)
	if err != nil {
		return failed(err)
	}
	cues := dialogue.Parse(b)
	if len(cues) == 0 {
		return catalog.DialogueResult{Status: catalog.DialogueNone, Index: -1, VersionID: set.VersionID}
	}
	return catalog.DialogueResult{Status: catalog.DialogueIndexed, VersionID: set.VersionID, Language: sub.Language,
		Index: sub.Index, Cues: cues}
}

// dialogueStamp is what the catalog says of an item that, changed, has it
// read again: a new file is added again, a stream may become a file. The
// title and numbers are what search shows of an episode.
func dialogueStamp(title string, added time.Time, remote bool, season, episode int) string {
	return fmt.Sprintf("%d|%t|%d|%d|%s", added.Unix(), remote, season, episode, title)
}

func firstNonEmptyString(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// DialogueHit is one line in GET /api/v1/search/dialogue.
type DialogueHit struct {
	// Item is the film or episode (an episode with its series, season and
	// number), as other lists give it.
	Item    Item  `json:"item"`
	StartMS int64 `json:"start_ms"`
	EndMS   int64 `json:"end_ms"`
	// Line is the line found; Before and After are those either side of
	// it, empty at either end.
	Line   string `json:"line"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	// Phrase is true when the line has the words as typed, in that order.
	Phrase bool `json:"phrase"`
}

// DialogueHits is GET /api/v1/search/dialogue's answer.
type DialogueHits struct {
	Hits []DialogueHit `json:"hits"`
}

// searchDialogue is GET /api/v1/search/dialogue?q=&limit=: lines of the
// films and episodes the caller may see that hold every word of q.
func (s *Service) searchDialogue(w http.ResponseWriter, r *http.Request) {
	if !s.dlg.on {
		httpapi.Error(w, http.StatusNotFound, "dialogue_search_off", "dialogue search is off on this server")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(q) > 200 || !dialogue.Searchable(q) {
		badRequest(w, "q must be 3 to 200 characters, 2 of them letters")
		return
	}
	limit, ok := limitParam(w, r, catalog.MaxDialogueHits)
	if !ok {
		return
	}
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	hits, err := s.cat.SearchDialogue(r.Context(), q, a.catalog, limit)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := DialogueHits{Hits: make([]DialogueHit, 0, len(hits))}
	for _, h := range hits {
		v, ok := a.sources[h.SourceID]
		if !ok {
			continue
		}
		it := source.Item{ID: h.ItemID, Kind: h.Kind, Title: h.Title, Image: h.Image}
		if h.Kind == source.KindEpisode {
			it.Number, it.Season, it.SeriesID, it.SeriesTitle = float64(h.Episode), float64(h.Season), h.SeriesID, h.SeriesTitle
		}
		out.Hits = append(out.Hits, DialogueHit{Item: s.itemJSON(v, it), StartMS: h.StartMS, EndMS: h.EndMS,
			Line: h.Text, Before: h.Before, After: h.After, Phrase: h.Phrase})
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// DialogueStatus is the admin's view of dialogue search (GET
// /api/v1/admin/server's dialogue_search): whether it is on, how many
// films and episodes have lines indexed and how many lines, and how many
// items the indexer has looked at in all (with no usable subtitle, or
// streamed, among them).
type DialogueStatus struct {
	On     bool  `json:"on"`
	Titles int64 `json:"titles"`
	Lines  int64 `json:"lines"`
	Seen   int64 `json:"seen"`
}

func (s *Service) dialogueStatus(ctx context.Context) (DialogueStatus, error) {
	st := DialogueStatus{On: s.dlg.on}
	var err error
	st.Titles, st.Lines, st.Seen, err = s.cat.DialogueCounts(ctx)
	return st, err
}
