package api

import (
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// A viewer's subtitle searches and downloads each ask the media server's
// subtitle providers, which are outside services with their own limits:
// a burst of subtitleBurst, then one more every subtitleEvery (10 a
// minute), across searching and downloading.
const (
	subtitleBurst = 10
	subtitleEvery = 6 * time.Second
	// maxSubtitleID bounds a provider's subtitle ID, which the adapter puts in a path.
	maxSubtitleID = 512
)

// subtitleLanguage is an ISO 639-2 or 639-3 code ("eng").
var subtitleLanguage = regexp.MustCompile(`^[A-Za-z]{2,3}$`)

// SubtitleResult is one subtitle a media server's provider offers: no
// more of the provider's own fields than a person needs to choose.
type SubtitleResult struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Provider  string `json:"provider,omitempty"`
	Format    string `json:"format,omitempty"`
	Downloads int    `json:"downloads,omitempty"`
	// HashMatch: the provider matched this video file's hash.
	HashMatch bool `json:"hash_match,omitempty"`
}

// SubtitleResults is GET /api/v1/items/{ref}/subtitles/search. An empty
// list can mean the media server has no subtitle provider plugin.
type SubtitleResults struct {
	Subtitles []SubtitleResult `json:"subtitles"`
}

// subtitleSearcher returns the source's subtitle search, for a source
// that has it: Jellyfin, not Emby (whose adapter says so itself).
func subtitleSearcher(src source.Source) (source.SubtitleSearcher, bool) {
	ss, ok := src.(source.SubtitleSearcher)
	if !ok {
		return nil, false
	}
	if c, ok := src.(interface{ SubtitleSearch() bool }); ok && !c.SubtitleSearch() {
		return nil, false
	}
	return ss, true
}

// subtitlesOffered is Detail.SubtitleSearch: the item is a film or episode
// of a source whose server can search subtitle providers, and the viewer
// has an account there (the search is made as them).
func subtitlesOffered(v visible, kind source.ItemKind) bool {
	if kind != source.KindMovie && kind != source.KindEpisode {
		return false
	}
	if _, ok := subtitleSearcher(v.src); !ok {
		return false
	}
	return v.src.Identity() != source.PerUser || v.account != ""
}

// subtitleTarget finds the item's source and its subtitle search; on
// failure it has answered (404 for an item the caller can't see, 404
// "subtitle_search_unavailable" for a source that can't search, 429 when
// the caller is over their limit).
func (s *Service) subtitleTarget(w http.ResponseWriter, r *http.Request) (source.SubtitleSearcher, source.Ref, visible, *access, bool) {
	a, ok := s.access(w, r)
	if !ok {
		return nil, source.Ref{}, visible{}, nil, false
	}
	ref, v, ok := s.refFor(w, r, a, "ref")
	if !ok {
		return nil, ref, v, nil, false
	}
	ss, ok := subtitleSearcher(v.src)
	if !ok {
		httpapi.Error(w, http.StatusNotFound, "subtitle_search_unavailable", "this item's source can't search for subtitles")
		return nil, ref, v, nil, false
	}
	return ss, ref, v, a, true
}

// searchSubtitles is GET /api/v1/items/{ref}/subtitles/search?language=eng.
func (s *Service) searchSubtitles(w http.ResponseWriter, r *http.Request) {
	ss, ref, v, a, ok := s.subtitleTarget(w, r)
	if !ok {
		return
	}
	lang := r.URL.Query().Get("language")
	if !subtitleLanguage.MatchString(lang) {
		badRequest(w, "language must be an ISO 639-2 or 639-3 code such as eng")
		return
	}
	ctx, cancel := sourceCtx(r)
	defer cancel()
	list, err := ss.SearchSubtitles(ctx, v.viewer(a.userID), ref.Item, strings.ToLower(lang))
	if err != nil {
		s.sourceError(w, r, v, err)
		return
	}
	out := SubtitleResults{Subtitles: make([]SubtitleResult, 0, len(list))}
	for _, x := range list {
		out.Subtitles = append(out.Subtitles, SubtitleResult{ID: x.ID, Name: x.Name, Provider: x.Provider,
			Format: x.Format, Downloads: x.Downloads, HashMatch: x.HashMatch})
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// downloadSubtitle is POST /api/v1/items/{ref}/subtitles/{id}: the media
// server downloads the subtitle and keeps it with the item, 204.
func (s *Service) downloadSubtitle(w http.ResponseWriter, r *http.Request) {
	ss, ref, v, a, ok := s.subtitleTarget(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if id == "" || len(id) > maxSubtitleID || strings.IndexFunc(id, unicode.IsControl) >= 0 {
		badRequest(w, "not a subtitle ID")
		return
	}
	ctx, cancel := sourceCtx(r)
	defer cancel()
	if err := ss.DownloadSubtitle(ctx, v.viewer(a.userID), ref.Item, id); err != nil {
		s.sourceError(w, r, v, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
