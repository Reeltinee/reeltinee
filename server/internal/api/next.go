package api

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// NextEpisode is GET /api/v1/items/{ref}/next: the episode to play after
// an episode, the next in its season or else the first of the next
// season, with that season's number. Item is absent when there is none:
// the last episode, an item that isn't an episode, or a source that
// can't say where an episode belongs.
type NextEpisode struct {
	Item   *Item   `json:"item,omitempty"`
	Season float64 `json:"season,omitempty"`
}

// maxSeasonSkip bounds the empty seasons looked past for the next
// episode, each a request to the source.
const maxSeasonSkip = 3

// nextEpisode is GET /api/v1/items/{ref}/next; see episodeAfter.
func (s *Service) nextEpisode(w http.ResponseWriter, r *http.Request) {
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	ref, v, ok := s.refFor(w, r, a, "ref")
	if !ok {
		return
	}
	ctx, cancel := sourceCtx(r)
	defer cancel()
	next, found, err := s.episodeAfter(ctx, a, v, ref.Item)
	if err != nil {
		s.sourceError(w, r, v, err)
		return
	}
	// Rated above the profile, though its series is not: as writeChildren,
	// it isn't shown.
	if !found || (a.restricted() && strings.TrimSpace(next.Item.ContentRating) != "" && !a.catalog.Kids.AllowsRating(next.Item.ContentRating)) {
		httpapi.JSON(w, http.StatusOK, NextEpisode{})
		return
	}
	s.writeNext(w, v, next.Item, next.Season)
}

// episodeAfter finds the episode after itemID on v through the source's
// own lists: the episode's season (its Detail's parent), the season's
// series (the season's parent), the series' seasons in the source's
// order, and their episodes. Specials (season 0) are not where a numbered
// season leads on to. found is false when there is none: the last
// episode, an item that isn't an episode, or a source that can't say
// where an episode belongs. The answer's SeriesID is set; its
// SeriesTitle is not.
func (s *Service) episodeAfter(ctx context.Context, a *access, v visible, itemID string) (next source.NextUp, found bool, err error) {
	det, isDetailer := v.src.(source.Detailer)
	sr, isSeries := v.src.(source.SeriesReader)
	if !isDetailer || !isSeries {
		return next, false, nil
	}
	viewer := v.viewer(a.userID)
	ep, err := det.Detail(ctx, viewer, itemID)
	if err != nil {
		return next, false, err
	}
	if ep.Kind != source.KindEpisode || ep.ParentID == "" {
		return next, false, nil
	}
	season, err := det.Detail(ctx, viewer, ep.ParentID)
	if err != nil {
		return next, false, err
	}
	seriesID := season.ParentID
	if season.Kind != source.KindSeason || seriesID == "" {
		return next, false, nil
	}
	seasons, err := sr.Seasons(ctx, viewer, seriesID)
	if err != nil {
		return next, false, err
	}
	at := slices.IndexFunc(seasons, func(it source.Item) bool { return sameID(it.ID, ep.ParentID) })
	if at < 0 {
		// Jellyfin can list a series' seasons as merged ones whose IDs no
		// episode records (one show in several folders): the season with
		// the same number stands in.
		at = slices.IndexFunc(seasons, func(it source.Item) bool { return it.Number == season.Number })
	}
	if at < 0 {
		return next, false, nil
	}
	eps, err := sr.Episodes(ctx, viewer, seriesID, seasons[at].ID)
	if err != nil {
		return next, false, err
	}
	i := slices.IndexFunc(eps, func(it source.Item) bool { return sameID(it.ID, itemID) })
	if i < 0 && ep.Number > 0 {
		i = slices.IndexFunc(eps, func(it source.Item) bool { return it.Number == ep.Number })
	}
	if i < 0 {
		return next, false, nil
	}
	if i+1 < len(eps) {
		return source.NextUp{Item: eps[i+1], SeriesID: seriesID, Season: seasons[at].Number}, true, nil
	}
	tried := 0
	for _, sn := range seasons[at+1:] {
		if seasons[at].Number > 0 && sn.Number == 0 {
			continue
		}
		if tried++; tried > maxSeasonSkip {
			break
		}
		eps, err := sr.Episodes(ctx, viewer, seriesID, sn.ID)
		if err != nil {
			return next, false, err
		}
		if len(eps) > 0 {
			return source.NextUp{Item: eps[0], SeriesID: seriesID, Season: sn.Number}, true, nil
		}
	}
	return next, false, nil
}

func (s *Service) writeNext(w http.ResponseWriter, v visible, it source.Item, season float64) {
	out := s.itemJSON(v, it)
	httpapi.JSON(w, http.StatusOK, NextEpisode{Item: &out, Season: season})
}

// sameID compares two of a source's item IDs, which a media server may
// write with or without a GUID's dashes, in either case.
func sameID(a, b string) bool {
	return strings.EqualFold(strings.ReplaceAll(a, "-", ""), strings.ReplaceAll(b, "-", ""))
}
