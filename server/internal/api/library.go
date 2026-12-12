package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/lineup"
	"github.com/reeltinee/reeltinee/internal/source"
)

// SourceBrief names the source an item is from.
type SourceBrief struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Item is an item in a list or a search. Ref, Category and Parent are
// opaque refs; Image is a path on this server (GET /api/v1/images/...).
type Item struct {
	Ref      string  `json:"ref"`
	Kind     string  `json:"kind"`
	Title    string  `json:"title"`
	Year     int     `json:"year,omitempty"`
	Category string  `json:"category,omitempty"`
	Number   float64 `json:"number,omitempty"`
	Image    string  `json:"image,omitempty"`
	Rating   float64 `json:"rating,omitempty"`
	// Ratings are review-site scores: those the source gives, and those
	// fetched from MDBList when the server has a key.
	Ratings *Ratings   `json:"ratings,omitempty"`
	Genres  []string   `json:"genres,omitempty"`
	Added   *time.Time `json:"added,omitempty"`
	// Released is the day a film or series came out or comes out
	// (YYYY-MM-DD), when its source says: AIOStreams's titles. One after
	// today is yet to come out (see source.Unreleased).
	Released    string            `json:"released,omitempty"`
	ProviderIDs map[string]string `json:"provider_ids,omitempty"`
	Parent      string            `json:"parent,omitempty"`
	// Series, SeriesTitle and Season name an episode's series and season
	// where the source says (Home's continue_watching and up_next among
	// them), so an episode can be shown as its show's.
	Series      string      `json:"series,omitempty"`
	SeriesTitle string      `json:"series_title,omitempty"`
	Season      float64     `json:"season,omitempty"`
	Source      SourceBrief `json:"source"`
	// AlsoIn are the other copies of this film or series the caller may
	// see, in preference order.
	AlsoIn []Copy `json:"also_in,omitempty"`
	// Now is a channel's program on now, in search results.
	Now *Programme `json:"now,omitempty"`
	// Catchup is a channel's archive, if its source keeps one: its past
	// programs can be played (see catchup.go).
	Catchup *Catchup `json:"catchup,omitempty"`
	// Owned is set in "More like this" (GET /items/{ref}/similar) and in
	// search (GET /search): true for an item from one of the caller's
	// media libraries, false for one only streamed or from IPTV, as
	// HomeItem's Owned is on Home.
	Owned *bool `json:"owned,omitempty"`
	// Streams is set for a film or episode a media library relays from
	// elsewhere rather than holds (a STRM file, such as the Discover
	// catalog's), and for a series or season whose episodes all are: it
	// plays from a stream that takes a few seconds longer to start, and
	// "Keep in the library" asks for a copy of a film or series
	// (Detail.Keep).
	Streams bool `json:"streams,omitempty"`
	// Downloadable is set on a film or episode the caller may save for
	// offline (POST /api/v1/downloads): one from their own library,
	// downloads on and allowed for them (see downloads.go). Item detail
	// and episode lists set it.
	Downloadable bool `json:"downloadable,omitempty"`
}

// Copy is another copy of an item.
type Copy struct {
	Ref    string      `json:"ref"`
	Source SourceBrief `json:"source"`
}

// Person is someone in an item's cast or crew: an actor with the
// character they play, or a director. Image is a path on this server
// (GET /api/v1/images/...).
type Person struct {
	Name  string `json:"name"`
	Role  string `json:"role,omitempty"`
	Kind  string `json:"kind"`
	Image string `json:"image,omitempty"`
}

// Detail is GET /api/v1/items/{ref}. Partial is true when the source
// couldn't be asked for the details and only the index's copy is shown.
type Detail struct {
	Item
	Overview  string   `json:"overview,omitempty"`
	Directors []string `json:"directors,omitempty"`
	Cast      []string `json:"cast,omitempty"`
	// People are the cast and directors with their roles and photos;
	// Cast and Directors remain for older clients.
	People         []Person `json:"people,omitempty"`
	RuntimeSeconds int64    `json:"runtime_seconds,omitempty"`
	Backdrop       string   `json:"backdrop,omitempty"`
	// Logo is the title's logo artwork (transparent), through the image
	// proxy; from Jellyfin and AIOStreams, a season's or episode's is its
	// series'.
	Logo string `json:"logo,omitempty"`
	// Network is the series' network or the film's studio.
	Network string `json:"network,omitempty"`
	// SeasonCount is a series' number of numbered seasons (no specials);
	// EndYear the year it
	// ended (absent while it runs or when the source doesn't say).
	SeasonCount int `json:"season_count,omitempty"`
	EndYear     int `json:"end_year,omitempty"`
	// Trailer is the item's trailer on YouTube, a watch URL; players
	// show it in YouTube's privacy-enhanced embed.
	Trailer string `json:"trailer,omitempty"`
	// LocalTrailers are trailer files the source holds, played as items.
	LocalTrailers []LocalTrailer `json:"local_trailers,omitempty"`
	ResumeSeconds int64          `json:"resume_seconds,omitempty"`
	Played        bool           `json:"played,omitempty"`
	Favorite      bool           `json:"favorite,omitempty"`
	Partial       bool           `json:"partial,omitempty"`
	// Keep: the title plays from a stream and the user may ask for it to
	// be kept in the library (see keep.go).
	Keep bool `json:"keep,omitempty"`
	// ReportIssue offers problem reporting through Seerr (see keep_issue.go).
	ReportIssue bool `json:"report_issue,omitempty"`
	// SubtitleSearch offers searching for and downloading subtitles
	// through the item's media server (Jellyfin; see subtitles.go).
	SubtitleSearch bool `json:"subtitle_search,omitempty"`
}

// Page is a page of a list: Next is the cursor for the next page, empty
// on the last.
type Page struct {
	Items []Item `json:"items"`
	Next  string `json:"next,omitempty"`
}

// Items is a search result or a season or episode list.
type Items struct {
	Items []Item `json:"items"`
	// Incomplete is set on a search when a source hadn't answered in
	// time, or answered without some of its results (AIOStreams with a
	// catalog failing): its search goes on, and the same search asked
	// again in a few seconds includes what it found (sourcesearch.go).
	Incomplete bool `json:"incomplete,omitempty"`
	// More, on a search, lists the kinds asked for that have more
	// results than these: asked for alone with a higher limit, they find
	// more. A search's limit is shared by its kinds, so a full page alone
	// doesn't say which. On an incomplete search it also lists the kinds
	// the unfinished source serves, which may have more (searchMore).
	More []string `json:"more,omitempty"`
}

// CategoryJSON is a category; ID is an opaque ref to pass as ?category=.
type CategoryJSON struct {
	ID     string      `json:"id"`
	Kind   string      `json:"kind"`
	Name   string      `json:"name"`
	Items  int         `json:"items"`
	Source SourceBrief `json:"source"`
	// Hidden is whether the person hid this channel category from their
	// guide; only with ?all=true (hidden ones are left out otherwise).
	Hidden *bool `json:"hidden,omitempty"`
}

// CategoryList is GET /api/v1/categories.
type CategoryList struct {
	Categories []CategoryJSON `json:"categories"`
}

// GenreJSON is a genre in GET /api/v1/genres.
type GenreJSON struct {
	Name  string `json:"name"`
	Items int    `json:"items"`
}

// GenreList is GET /api/v1/genres.
type GenreList struct {
	Genres []GenreJSON `json:"genres"`
}

// maxGenres bounds GET /api/v1/genres.
const maxGenres = 50

// maxChildren bounds a season or episode list from a source.
const maxChildren = 2000

func brief(v visible) SourceBrief { return SourceBrief{ID: v.id, Name: v.name, Kind: v.kind} }

// peopleJSON turns a source's people into the API's, with each photo
// through the image proxy as an item's artwork is.
func (s *Service) peopleJSON(v visible, ps []source.Person) []Person {
	var out []Person
	for _, p := range ps {
		out = append(out, Person{
			Name:  p.Name,
			Role:  p.Role,
			Kind:  p.Kind,
			Image: s.img.path(v.id, p.Image),
		})
	}
	return out
}

func (s *Service) itemJSON(v visible, it source.Item) Item {
	out := Item{
		Ref:     source.Ref{Source: v.id, Item: it.ID}.String(),
		Kind:    string(it.Kind),
		Title:   it.Title,
		Year:    it.Year,
		Number:  it.Number,
		Rating:  it.Rating,
		Ratings: ratingsJSON(it.Ratings),
		Genres:  it.Genres,
		Source:  brief(v),
		Image:   s.img.path(v.id, it.Image),
		Streams: it.Remote && source.IsLibrary(v.src),
	}
	if it.Category != "" {
		out.Category = source.Ref{Source: v.id, Item: it.Category}.String()
	}
	if !it.Added.IsZero() {
		t := it.Added.UTC()
		out.Added = &t
	}
	if !it.Released.IsZero() {
		out.Released = it.Released.UTC().Format(time.DateOnly)
	}
	if len(it.ProviderIDs) > 0 {
		out.ProviderIDs = it.ProviderIDs
	}
	if it.ParentID != "" {
		out.Parent = source.Ref{Source: v.id, Item: it.ParentID}.String()
	}
	if it.Kind == source.KindEpisode {
		out.SeriesTitle, out.Season = it.SeriesTitle, it.Season
		if it.SeriesID != "" {
			out.Series = source.Ref{Source: v.id, Item: it.SeriesID}.String()
		}
	}
	if days := catchupDays(v, it); days > 0 {
		out.Catchup = &Catchup{Days: days}
	}
	return out
}

func (s *Service) entryJSON(a *access, e catalog.Entry) (Item, bool) {
	v, ok := a.sources[e.Key.SourceID]
	if !ok {
		return Item{}, false
	}
	out := s.itemJSON(v, e.Item)
	for _, k := range e.AlsoIn {
		if ov, ok := a.sources[k.SourceID]; ok {
			out.AlsoIn = append(out.AlsoIn, Copy{Ref: k.Ref().String(), Source: brief(ov)})
		}
	}
	return out, true
}

func (s *Service) entriesJSON(a *access, es []catalog.Entry) []Item {
	out := make([]Item, 0, len(es))
	for _, e := range es {
		if it, ok := s.entryJSON(a, e); ok {
			out = append(out, it)
		}
	}
	return out
}

var sorts = map[string]catalog.Sort{
	"title": catalog.SortTitle, "added": catalog.SortAdded, "year": catalog.SortYear,
	"rating": catalog.SortRating, "number": catalog.SortNumber,
}

// limitParam reads ?limit=, 0 when absent; on failure it has answered.
func limitParam(w http.ResponseWriter, r *http.Request, maxLimit int) (int, bool) {
	q := r.URL.Query().Get("limit")
	if q == "" {
		return 0, true
	}
	n, err := strconv.Atoi(q)
	if err != nil || n < 1 || n > maxLimit {
		badRequest(w, "limit must be 1 to %d", maxLimit)
		return 0, false
	}
	return n, true
}

func (s *Service) listHandler(kind source.ItemKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, ok := s.access(w, r)
		if !ok {
			return
		}
		q := r.URL.Query()
		o := catalog.ListOptions{Access: a.catalog, Cursor: q.Get("cursor")}
		lineupItem := "" // a custom group's or favorites list's category
		if len(o.Cursor) > 2048 {
			httpapi.Error(w, http.StatusBadRequest, "bad_cursor", "invalid cursor")
			return
		}
		if v := q.Get("sort"); v != "" {
			srt, ok := sorts[v]
			if !ok {
				badRequest(w, "sort must be title, added, year, rating or number")
				return
			}
			o.Sort = srt
		}
		if o.Limit, ok = limitParam(w, r, 500); !ok {
			return
		}
		if c := q.Get("category"); c != "" {
			ref, err := source.ParseRef(c)
			if err != nil {
				badRequest(w, "invalid category")
				return
			}
			if ref.Source == lineupSource && kind == source.KindChannel {
				lineupItem = ref.Item
			} else if _, ok := a.sources[ref.Source]; !ok {
				// A category of a source the caller can't see is empty.
				httpapi.JSON(w, http.StatusOK, Page{Items: []Item{}})
				return
			} else {
				o.Category = catalog.CategoryRef{SourceID: ref.Source, ID: ref.Item}
			}
		}
		if o.Genre = q.Get("genre"); len(o.Genre) > 200 {
			badRequest(w, "genre is too long")
			return
		}
		if d := q.Get("decade"); d != "" {
			if o.YearFrom, o.YearTo, ok = decadeYears(d); !ok {
				badRequest(w, "decade is a decade's first year (1990), or 0 or older for before %d", catalog.OlderBefore)
				return
			}
		}
		switch q.Get("unwatched") {
		case "", "false":
		case "true":
			watched, err := s.watchedRefs(r.Context(), a, false)
			if err != nil {
				s.internalError(w, r, err)
				return
			}
			o.Exclude = watched
		default:
			badRequest(w, "unwatched is true or false")
			return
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
			p, err = s.cat.List(r.Context(), kind, o)
		}
		if errors.Is(err, catalog.ErrBadCursor) {
			httpapi.Error(w, http.StatusBadRequest, "bad_cursor", "invalid cursor, or made for another sort")
			return
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		items := s.entriesJSON(a, p.Items)
		s.rateList(r.Context(), items)
		httpapi.JSON(w, http.StatusOK, Page{Items: items, Next: p.Next})
	}
}

// decadeYears reads ?decade=: a decade's first year (1990), or 0 or
// "older" for every year before catalog.OlderBefore.
func decadeYears(d string) (from, to int, ok bool) {
	if d == "older" || d == "0" {
		return 1, catalog.OlderBefore - 1, true
	}
	n, err := strconv.Atoi(d)
	if err != nil || n < catalog.OlderBefore || n > 9990 || n%10 != 0 {
		return 0, 0, false
	}
	return n, n + 9, true
}

func parseKinds(raw string) ([]source.ItemKind, error) {
	if raw == "" {
		return nil, nil
	}
	var out []source.ItemKind
	for _, k := range strings.Split(raw, ",") {
		switch source.ItemKind(k) {
		case source.KindChannel, source.KindMovie, source.KindSeries:
			out = append(out, source.ItemKind(k))
		default:
			return nil, &userError{"kinds are channel, movie and series"}
		}
	}
	return out, nil
}

func (s *Service) search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || utf8.RuneCountInString(q) > 200 {
		badRequest(w, "q must be 1 to 200 characters")
		return
	}
	kinds, err := parseKinds(r.URL.Query().Get("kinds"))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	limit, ok := limitParam(w, r, 100)
	if !ok {
		return
	}
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	if limit == 0 {
		limit = 20
	}
	asked := kinds
	if len(asked) == 0 {
		asked = []source.ItemKind{source.KindChannel, source.KindMovie, source.KindSeries}
	}
	// One kind is asked for one more than limit: whether it came tells
	// whether that kind has more.
	ask := limit
	if len(asked) == 1 {
		ask = limit + 1
	}
	// The sources' own searches run beside the index's, each for at most
	// sourceSearchTimeout.
	live := s.startSourceSearch(r.Context(), a, q, kinds)
	// Live channels' guides, for channels whose program on now matches q.
	// Guides are only read as cached (a search never waits for a source's
	// guide), so on a cold start they appear once the guide has loaded.
	guides := map[string]guideIndex{}
	if slices.Contains(asked, source.KindChannel) {
		for id, v := range a.sources {
			if idx, _ := s.guideWithin(r.Context(), v, a.userID, 0); len(idx) > 0 {
				guides[id] = idx
			}
		}
	}
	now := time.Now()
	out, err := s.searchItems(r.Context(), a, live, q, kinds, ask, guides, now)
	if err != nil {
		live.cancel()
		s.internalError(w, r, err)
		return
	}
	more, err := s.searchMore(r.Context(), a, live, q, asked, out, limit, guides, now)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out = out[:min(len(out), limit)]
	markOwned(a, out)
	s.rateList(r.Context(), out)
	httpapi.JSON(w, http.StatusOK, Items{Items: out, More: more, Incomplete: live.late})
}

// searchMore says which of the asked kinds have results beyond those in
// out, the first limit of which are shown. A search's limit is shared by
// its kinds, so a full page doesn't mean each kind has more ("a" filled
// 50 with live channels, movies and series, and all its 15 movies were
// among them): each kind shown n times when the page is full is asked
// again alone, for n+1. Out holds one more than limit when one kind was
// asked.
//
// A kind a source hadn't finished searching (it was late, or answered
// without some of its catalogs: live.lateKinds) is listed too, whatever
// was found: a cold AIOStreams search found 7 films for "man" with no
// "more", and 44 once warm. Asked for alone ("Show more"), it may find
// the rest.
func (s *Service) searchMore(ctx context.Context, a *access, live *sourceSearch, q string, asked []source.ItemKind,
	out []Item, limit int, guides map[string]guideIndex, now time.Time) ([]string, error) {
	more, err := s.searchMoreFound(ctx, a, live, q, asked, out, limit, guides, now)
	if err != nil {
		return nil, err
	}
	live.wait()
	for _, k := range asked {
		if slices.Contains(live.lateKinds, k) && !slices.Contains(more, string(k)) {
			more = append(more, string(k))
		}
	}
	// In the order asked.
	slices.SortStableFunc(more, func(x, y string) int {
		return cmp.Compare(slices.Index(asked, source.ItemKind(x)), slices.Index(asked, source.ItemKind(y)))
	})
	return more, nil
}

// searchMoreFound says which of the asked kinds were found beyond those
// in out (searchMore).
func (s *Service) searchMoreFound(ctx context.Context, a *access, live *sourceSearch, q string, asked []source.ItemKind,
	out []Item, limit int, guides map[string]guideIndex, now time.Time) ([]string, error) {
	if len(asked) == 1 {
		if len(out) > limit {
			return []string{string(asked[0])}, nil
		}
		return nil, nil
	}
	if len(out) < limit {
		return nil, nil
	}
	shown := map[string]int{}
	for _, it := range out[:limit] {
		shown[it.Kind]++
	}
	var more []string
	for _, k := range asked {
		n := shown[string(k)]
		got, err := s.searchItems(ctx, a, live, q, []source.ItemKind{k}, n+1, guides, now)
		if err != nil {
			return nil, err
		}
		if len(got) > n {
			more = append(more, string(k))
		}
	}
	return more, nil
}

// searchItems finds up to limit items of kinds (every kind if none)
// matching q: the index's, live channels numbered q or whose program on now
// (in guides) matches it, each with what's on, and then the sources' own
// results (live) the index doesn't hold.
func (s *Service) searchItems(ctx context.Context, a *access, live *sourceSearch, q string, kinds []source.ItemKind,
	limit int, guides map[string]guideIndex, now time.Time) ([]Item, error) {
	es, err := s.cat.Search(ctx, q, a.catalog, kinds, limit)
	if err != nil {
		return nil, err
	}
	if len(kinds) > 0 && !slices.Contains(kinds, source.KindChannel) {
		return s.mergeSourceSearch(ctx, a, live, s.entriesJSON(a, es), kinds, limit), nil
	}
	if es, err = s.liveMatches(ctx, a, q, es, guides, now, limit); err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(es))
	for _, e := range es {
		it, ok := s.entryJSON(a, e)
		if !ok {
			continue
		}
		if e.Kind == source.KindChannel && e.EPGID != "" {
			if p, ok := guides[e.Key.SourceID].onNow(e.EPGID, now); ok {
				v := a.sources[e.Key.SourceID]
				pj := s.programmeJSON(a, v, p)
				pj.StartOver = startOverOn(catchupDays(v, e.Item), p, now)
				it.Now = &pj
			}
		}
		out = append(out, it)
	}
	return s.mergeSourceSearch(ctx, a, live, out, kinds, limit), nil
}

// searchAiringMax bounds the EPG IDs one source contributes to a search
// by what's on now.
const searchAiringMax = 200

// liveMatches adds to a search's matches es the caller's channels numbered
// q, first, and those whose program on now (in guides, by source ID)
// matches q, last: each item once, at most limit in all.
func (s *Service) liveMatches(ctx context.Context, a *access, q string, es []catalog.Entry, guides map[string]guideIndex, now time.Time, limit int) ([]catalog.Entry, error) {
	var numbered, airing []catalog.Entry
	if n, ok := channelNumber(q); ok {
		var err error
		if numbered, err = s.cat.ChannelsNumbered(ctx, a.catalog, n, limit); err != nil {
			return nil, err
		}
	}
	if words := searchWords(q); len(words) > 0 {
		epg := map[catalog.Scope][]string{}
		for id, idx := range guides {
			if ids := idx.airingMatching(words, now, searchAiringMax); len(ids) > 0 {
				epg[a.sources[id].scope] = ids
			}
		}
		if len(epg) > 0 {
			var err error
			if airing, err = s.cat.ChannelsByEPG(ctx, a.catalog, epg, limit); err != nil {
				return nil, err
			}
		}
	}
	if len(numbered) == 0 && len(airing) == 0 {
		return es, nil
	}
	seen := map[catalog.ItemKey]bool{}
	out := make([]catalog.Entry, 0, len(numbered)+len(es)+len(airing))
	for _, list := range [][]catalog.Entry{numbered, es, airing} {
		for _, e := range list {
			if !seen[e.Key] {
				seen[e.Key] = true
				out = append(out, e)
			}
		}
	}
	return out[:min(len(out), limit)], nil
}

// channelNumber reads a search for a channel number: digits, with at most
// one point ("101", "4.1").
func channelNumber(q string) (float64, bool) {
	if q == "" || len(q) > 12 || strings.Count(q, ".") > 1 || strings.Trim(q, "0123456789.") != "" ||
		strings.HasPrefix(q, ".") || strings.HasSuffix(q, ".") {
		return 0, false
	}
	n, err := strconv.ParseFloat(q, 64)
	return n, err == nil && n > 0
}

func (s *Service) categories(w http.ResponseWriter, r *http.Request) {
	var kind source.ItemKind
	if k := r.URL.Query().Get("kind"); k != "" {
		ks, err := parseKinds(k)
		if err != nil || len(ks) != 1 {
			badRequest(w, "kind is channel, movie or series")
			return
		}
		kind = ks[0]
	}
	all, ok := categoriesAll(r)
	if !ok {
		badRequest(w, "all is true or false")
		return
	}
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	cs, err := s.cat.CategoriesFor(r.Context(), a.catalog, kind)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := CategoryList{Categories: []CategoryJSON{}}
	if kind == "" || kind == source.KindChannel {
		// Custom groups and favorites lists, across sources, first.
		lcs, err := s.lineupCategories(r.Context(), a)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		for _, c := range lcs {
			if a.kidsCategoryOK(c.Name) {
				out.Categories = append(out.Categories, c)
			}
		}
	}
	for _, c := range cs {
		v, ok := a.sources[c.SourceID]
		if !ok || v.scope.ViewKey != c.ViewKey {
			continue
		}
		if _, custom := lineup.GroupFromCategory(c.ID); custom {
			continue // listed once above
		}
		if c.Kind == source.KindChannel && !a.kidsCategoryOK(c.Name) {
			continue
		}
		out.Categories = append(out.Categories, CategoryJSON{
			ID: source.Ref{Source: c.SourceID, Item: c.ID}.String(), Kind: string(c.Kind), Name: c.Name,
			Items: c.Items, Source: brief(v),
		})
	}
	if kind == "" || kind == source.KindChannel {
		// The person's order of the channel categories, and which they hid.
		p, err := s.preferences(r.Context(), s.st.R, currentProfile(r))
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		out.Categories = arrangeCategories(out.Categories, p.GuideCategories, all)
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// genres lists the genres of films or series the caller can see, most
// common first: the Watch page's genre chips and rows.
func (s *Service) genres(w http.ResponseWriter, r *http.Request) {
	ks, err := parseKinds(r.URL.Query().Get("kind"))
	if err != nil || len(ks) != 1 || (ks[0] != source.KindMovie && ks[0] != source.KindSeries) {
		badRequest(w, "kind is movie or series")
		return
	}
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	gs, err := s.cat.Genres(r.Context(), a.catalog, ks[0], maxGenres)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := GenreList{Genres: []GenreJSON{}}
	for _, g := range gs {
		out.Genres = append(out.Genres, GenreJSON{Name: g.Name, Items: g.Items})
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// refFor parses the {name} ref and finds its source among those the caller
// may see. A malformed ref, or one from a hidden source, is 404 alike.
func (s *Service) refFor(w http.ResponseWriter, r *http.Request, a *access, name string) (source.Ref, visible, bool) {
	return s.refIn(r.Context(), w, a, r.PathValue(name))
}

// refIn is refFor for a ref given some other way (a request body). For a
// kids profile an item they may not see is 404 too, on every path that
// takes a ref: detail, seasons, episodes, played, favorite, playback.
func (s *Service) refIn(ctx context.Context, w http.ResponseWriter, a *access, raw string) (source.Ref, visible, bool) {
	ref, v, ok := s.refParse(w, a, raw)
	if ok && !s.kidsAllows(ctx, a, v, ref) {
		notFound(w)
		return ref, visible{}, false
	}
	return ref, v, ok
}

// refSeen is refIn answering nothing: false for a ref the caller can't
// see, as refIn's 404 (several refs in one request).
func (s *Service) refSeen(ctx context.Context, a *access, raw string) (source.Ref, visible, bool) {
	ref, err := source.ParseRef(raw)
	if err != nil || len(ref.Item) > 1024 {
		return ref, visible{}, false
	}
	v, ok := a.sources[ref.Source]
	if !ok || s.channelHidden(v, ref.Item) || !s.kidsAllows(ctx, a, v, ref) {
		return ref, visible{}, false
	}
	return ref, v, true
}

// refParse is refIn without the kids profile's check, for a ref that
// isn't an item (a collection's).
func (s *Service) refParse(w http.ResponseWriter, a *access, raw string) (source.Ref, visible, bool) {
	ref, err := source.ParseRef(raw)
	if err != nil || len(ref.Item) > 1024 {
		notFound(w)
		return ref, visible{}, false
	}
	v, ok := a.sources[ref.Source]
	if !ok || s.channelHidden(v, ref.Item) {
		notFound(w)
		return ref, visible{}, false
	}
	return ref, v, true
}

// channelHidden reports whether item is a channel the lineup hides from
// everyone (lineup.go): its source sent it, but it has no catalog row.
// Hidden means gone on every path that takes a ref, playback included.
func (s *Service) channelHidden(v visible, item string) bool {
	var hidden bool
	err := s.st.R.QueryRowContext(context.Background(), `SELECT EXISTS (SELECT 1 FROM catalog_channel_src
			WHERE source_id = ?1 AND view_key = ?2 AND item_id = ?3)
		AND NOT EXISTS (SELECT 1 FROM catalog_items WHERE source_id = ?1 AND view_key = ?2 AND item_id = ?3)`,
		v.id, v.scope.ViewKey, item).Scan(&hidden)
	return err == nil && hidden
}

// sourceError answers an adapter's error: not found (or no account) is
// 404, anything else 502. The message never carries the adapter's text.
func (s *Service) sourceError(w http.ResponseWriter, r *http.Request, v visible, err error) {
	switch {
	case r.Context().Err() != nil:
		return
	case errors.Is(err, source.ErrNotFound), errors.Is(err, source.ErrNoAccount):
		notFound(w)
	default:
		s.log.Warn("source request failed", "source", v.id, "path", r.URL.Path, "err", redactText(err.Error()))
		httpapi.Error(w, http.StatusBadGateway, "source_unavailable", "the source couldn't be reached; try again later")
	}
}

// ownProgress sets out's resume position and played mark from
// Reeltinee's watch state when the source doesn't keep them itself (a
// shared source such as Xtream, or one set to keep state in Reeltinee):
// that is where playback and Mark played write them (writePosition,
// setPlayed), so the details agree with Continue watching.
func (s *Service) ownProgress(ctx context.Context, a *access, v visible, ref source.Ref, out *Detail) error {
	if _, atSource := tracksProgress(v); atSource {
		return nil
	}
	p, err := s.watch.Get(ctx, a.profileID, ref)
	if err != nil {
		return err
	}
	out.ResumeSeconds, out.Played = int64(p.At/time.Second), p.Played
	return nil
}

// sourceCtx bounds a request to a source.
func sourceCtx(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 30*time.Second)
}

func (s *Service) item(w http.ResponseWriter, r *http.Request) {
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	ref, v, ok := s.refFor(w, r, a, "ref")
	if !ok {
		return
	}
	if _, rec := source.RecordingID(ref.Item); rec {
		s.recordingDetail(w, r, a, ref)
		return
	}
	entry, err := s.cat.Get(r.Context(), a.catalog, catalog.ItemKey{SourceID: v.id, ViewKey: v.scope.ViewKey, ItemID: ref.Item})
	indexed := err == nil
	if err != nil && !errors.Is(err, catalog.ErrNotFound) {
		s.internalError(w, r, err)
		return
	}
	det, isDetailer := v.src.(source.Detailer)
	if !isDetailer {
		if !indexed {
			notFound(w)
			return
		}
		it, _ := s.entryJSON(a, entry)
		out := Detail{Item: it}
		if out.Favorite, err = s.watch.IsFavorite(r.Context(), a.profileID, ref); err != nil {
			s.internalError(w, r, err)
			return
		}
		if err = s.ownProgress(r.Context(), a, v, ref, &out); err != nil {
			s.internalError(w, r, err)
			return
		}
		s.rate(r.Context(), true, &out.Item)
		out.Keep = s.keepOffered(r, a, v, ref, entry.Item)
		out.ReportIssue = s.issueOffered(r, a, v, entry.Item)
		out.SubtitleSearch = subtitlesOffered(v, entry.Kind)
		httpapi.JSON(w, http.StatusOK, out)
		return
	}
	ctx, cancel := sourceCtx(r)
	defer cancel()
	d, err := det.Detail(ctx, v.viewer(a.userID), ref.Item)
	if err != nil {
		// A source that is down still shows what the index knows.
		if indexed && !errors.Is(err, source.ErrNotFound) && !errors.Is(err, source.ErrNoAccount) && r.Context().Err() == nil {
			s.log.Warn("item detail failed", "source", v.id, "err", redactText(err.Error()))
			it, _ := s.entryJSON(a, entry)
			out := Detail{Item: it, Partial: true}
			// A per-user source keeps favorites itself, so there is nothing
			// to read while it is down.
			if _, atSource := tracksFavorites(v); !atSource {
				if out.Favorite, err = s.watch.IsFavorite(r.Context(), a.profileID, ref); err != nil {
					s.internalError(w, r, err)
					return
				}
			}
			if err = s.ownProgress(r.Context(), a, v, ref, &out); err != nil {
				s.internalError(w, r, err)
				return
			}
			s.rate(r.Context(), true, &out.Item)
			out.ReportIssue = s.issueOffered(r, a, v, entry.Item)
			out.SubtitleSearch = subtitlesOffered(v, entry.Kind)
			httpapi.JSON(w, http.StatusOK, out)
			return
		}
		s.sourceError(w, r, v, err)
		return
	}
	d.ID = ref.Item
	out := Detail{
		Item:           s.itemJSON(v, d.Item),
		Overview:       d.Overview,
		Directors:      d.Directors,
		Cast:           d.Cast,
		People:         s.peopleJSON(v, d.People),
		RuntimeSeconds: int64(d.Runtime / time.Second),
		Backdrop:       s.img.path(v.id, d.Backdrop),
		Logo:           s.img.path(v.id, d.Logo),
		Network:        d.Network,
		SeasonCount:    d.SeasonCount,
		EndYear:        d.EndYear,
		Trailer:        trailerURL(d.Trailer),
		LocalTrailers:  localTrailersJSON(v, d.LocalTrailers),
		ResumeSeconds:  int64(d.Resume / time.Second),
		Played:         d.Played,
	}
	if a.restricted() {
		// Trailers are no items of the index or the source's detail: a
		// kids profile can't play one, so it is offered none.
		out.LocalTrailers = nil
	}
	if _, atSource := tracksFavorites(v); atSource {
		out.Favorite = d.Favorite
	} else if out.Favorite, err = s.watch.IsFavorite(r.Context(), a.profileID, ref); err != nil {
		s.internalError(w, r, err)
		return
	}
	if err = s.ownProgress(r.Context(), a, v, ref, &out); err != nil {
		s.internalError(w, r, err)
		return
	}
	if indexed {
		if out.Category == "" && entry.Category != "" {
			out.Category = source.Ref{Source: v.id, Item: entry.Category}.String()
		}
		if e, ok := s.entryJSON(a, entry); ok {
			out.AlsoIn = e.AlsoIn
		}
		if out.Ratings == nil {
			// The source's detail may not carry what the index has
			// (Plex's list does).
			out.Ratings = ratingsJSON(entry.Ratings)
		}
		if len(out.ProviderIDs) == 0 {
			out.ProviderIDs = entry.ProviderIDs
		}
		// Only a listing reads an item's path, so the index knows.
		out.Streams = out.Streams || (entry.Remote && source.IsLibrary(v.src))
	}
	switch d.Kind {
	case source.KindEpisode:
		out.Streams = out.Streams || s.seriesStreams(r.Context(), a, v, d.SeriesID)
	case source.KindSeason:
		out.Streams = out.Streams || s.seriesStreams(r.Context(), a, v, d.ParentID)
	}
	s.rate(r.Context(), true, &out.Item)
	out.Keep = s.keepOffered(r, a, v, ref, source.Item{Kind: d.Kind, ProviderIDs: out.ProviderIDs})
	d.ProviderIDs = out.ProviderIDs
	if indexed && d.ProviderIDs["tmdb"] == "" && entry.ProviderIDs["tmdb"] != "" {
		d.ProviderIDs = entry.ProviderIDs
	}
	out.ReportIssue = s.issueOffered(r, a, v, d.Item)
	out.SubtitleSearch = subtitlesOffered(v, d.Kind)
	out.Downloadable = !out.Streams && downloadableItem(v, d.Item) && s.downloadsOffered(r.Context(), a, v) &&
		s.ownedTitle(r.Context(), a, v, d.Item)
	httpapi.JSON(w, http.StatusOK, out)
}

func (s *Service) seasons(w http.ResponseWriter, r *http.Request) {
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	ref, v, ok := s.refFor(w, r, a, "ref")
	if !ok {
		return
	}
	sr, ok := v.src.(source.SeriesReader)
	if !ok {
		notFound(w)
		return
	}
	ctx, cancel := sourceCtx(r)
	defer cancel()
	items, err := sr.Seasons(ctx, v.viewer(a.userID), ref.Item)
	if err != nil {
		s.sourceError(w, r, v, err)
		return
	}
	s.writeChildren(w, a, v, items, s.seriesStreams(ctx, a, v, ref.Item), false)
}

func (s *Service) episodes(w http.ResponseWriter, r *http.Request) {
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	ref, v, ok := s.refFor(w, r, a, "ref")
	if !ok {
		return
	}
	season, err := source.ParseRef(r.PathValue("season"))
	if err != nil || season.Source != ref.Source || !s.kidsAllows(r.Context(), a, v, season) {
		notFound(w)
		return
	}
	sr, ok := v.src.(source.SeriesReader)
	if !ok {
		notFound(w)
		return
	}
	ctx, cancel := sourceCtx(r)
	defer cancel()
	items, err := sr.Episodes(ctx, v.viewer(a.userID), ref.Item, season.Item)
	if err != nil {
		s.sourceError(w, r, v, err)
		return
	}
	offer := s.downloadsOffered(r.Context(), a, v) && s.indexedOwned(r.Context(), a, v, ref.Item)
	s.writeChildren(w, a, v, items, s.seriesStreams(ctx, a, v, ref.Item), offer)
}

// seriesStreams reports whether the index lists seriesID, of v, as a
// series a media library streams (every episode a STRM file): its seasons
// and episodes are then marked Streams too, whatever the source tells of
// them.
func (s *Service) seriesStreams(ctx context.Context, a *access, v visible, seriesID string) bool {
	if seriesID == "" || !source.IsLibrary(v.src) {
		return false
	}
	e, err := s.cat.Get(ctx, a.catalog, catalogKey(v, source.Ref{Source: v.id, Item: seriesID}))
	return err == nil && e.Remote
}

// writeChildren answers a season or episode list; streams marks them all
// Streams (their series streams), and offer the episodes that may be
// saved for offline (Item.Downloadable).
func (s *Service) writeChildren(w http.ResponseWriter, a *access, v visible, items []source.Item, streams, offer bool) {
	if len(items) > maxChildren {
		items = items[:maxChildren]
	}
	out := Items{Items: make([]Item, 0, len(items))}
	for _, it := range items {
		if a.restricted() && strings.TrimSpace(it.ContentRating) != "" && !a.catalog.Kids.AllowsRating(it.ContentRating) {
			continue // rated above the profile, though its series is not
		}
		j := s.itemJSON(v, it)
		j.Streams = j.Streams || streams
		j.Downloadable = offer && !j.Streams && downloadableItem(v, it)
		out.Items = append(out.Items, j)
	}
	httpapi.JSON(w, http.StatusOK, out)
}
