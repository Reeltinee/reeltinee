package jellyfin

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/reeltinee/reeltinee/internal/source"
)

const (
	// maxCollections bounds the collections listed, each a request.
	maxCollections = 500
	// collectionWorkers is how many collections are read at once.
	collectionWorkers = 4
)

// WatchedItems lists the IDs of the films and series the viewer has
// played (filters=IsPlayed: a series once every episode is).
func (s *Source) WatchedItems(ctx context.Context, v source.Viewer) ([]string, error) {
	items, err := s.c.items(ctx, epItems, v, "", url.Values{
		"filters":          {"IsPlayed"},
		"recursive":        {"true"},
		"includeItemTypes": {"Movie,Series"},
		"enableUserData":   {"false"},
		"enableImages":     {"false"},
	})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		if _, ok := s.c.flavor.id(it.ID); ok {
			ids = append(ids, it.ID)
		}
	}
	return ids, nil
}

// NextUp is the server's own Next Up list, as the viewer: for each series
// they have played an episode of, the next one they haven't, the series
// played most recently first. Episodes they are partway through are left
// out (enableResumable=false): those are in their resume list.
func (s *Source) NextUp(ctx context.Context, v source.Viewer, limit int) ([]source.NextUp, error) {
	if limit <= 0 {
		return nil, nil
	}
	var res queryResult
	q := url.Values{
		"limit":            {strconv.Itoa(min(limit, pageSize))},
		"fields":           {listFields + ",ParentId"},
		"enableResumable":  {"false"},
		"enableUserData":   {"false"},
		"imageTypeLimit":   {"1"},
		"enableImageTypes": {"Primary"},
	}
	if err := s.c.call(ctx, http.MethodGet, epNextUp, v, "", q, nil, &res); err != nil {
		return nil, err
	}
	out := []source.NextUp{}
	for _, d := range res.Items {
		if d.Type != "Episode" {
			continue
		}
		if _, ok := s.c.flavor.id(d.ID); !ok {
			continue
		}
		n := source.NextUp{Item: s.c.mapItem(d, ""), SeriesTitle: d.SeriesName, Aired: parseTime(d.PremiereDate)}
		if _, ok := s.c.flavor.id(d.SeriesID); ok {
			n.SeriesID = d.SeriesID
		}
		if d.ParentIndexNumber != nil {
			n.Season = float64(*d.ParentIndexNumber)
		}
		out = append(out, n)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

// Collections lists the viewer's collections (BoxSets) with the films and
// series in each, as the viewer may see them: one query for the
// collections, then one for each one's items, a few at a time. One tagged
// source.StreamNowTag is a "Stream now" shelf (Collection.StreamNow); it
// is listed in the server's order (SortName) like the rest. Gelato's
// stubs are left out as when listing a library (see stub); an empty collection is
// not listed. Its backdrop is its own, or else its first listed item's.
func (s *Source) Collections(ctx context.Context, v source.Viewer) ([]source.Collection, error) {
	sets, err := s.c.items(ctx, epItems, v, "", url.Values{
		"recursive":        {"true"},
		"includeItemTypes": {"BoxSet"},
		"fields":           {"Tags,Overview"},
		"sortBy":           {"SortName"},
		"sortOrder":        {"Ascending"},
		"enableUserData":   {"false"},
		"imageTypeLimit":   {"1"},
		"enableImageTypes": {"Primary,Backdrop"},
	})
	if err != nil {
		return nil, err
	}
	valid := pickCollections(sets, func(d itemDTO) bool {
		_, ok := s.c.flavor.id(d.ID)
		return ok && d.Type == "BoxSet"
	}, maxCollections)
	out := make([]source.Collection, len(valid))
	errs := make([]error, len(valid))
	sem := make(chan struct{}, collectionWorkers)
	var wg sync.WaitGroup
	for i, d := range valid {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			items, err := s.c.items(ctx, epItems, v, "", url.Values{
				"parentId":         {d.ID},
				"fields":           {libraryFields},
				"enableUserData":   {"false"},
				"imageTypeLimit":   {"1"},
				"enableImageTypes": {"Primary,Backdrop"},
			})
			if err != nil {
				errs[i] = err
				return
			}
			c := source.Collection{ID: d.ID, Title: d.Name, Overview: d.Overview,
				Image:     s.c.imageURL(d.ID, "Primary", d.ImageTags["Primary"], "maxHeight=600&quality=80"),
				StreamNow: streamNowTagged(d)}
			if len(d.BackdropImageTags) > 0 {
				c.Backdrop = s.c.imageURL(d.ID, "Backdrop", d.BackdropImageTags[0], collectionBackdropSize)
			}
			for _, it := range items {
				k := kinds[it.Type]
				if (k != source.KindMovie && k != source.KindSeries) || s.stub(it) {
					continue
				}
				if _, ok := s.c.flavor.id(it.ID); !ok {
					continue
				}
				c.Items = append(c.Items, s.c.mapItem(it, ""))
				if c.Backdrop == "" && len(it.BackdropImageTags) > 0 {
					c.Backdrop = s.c.imageURL(it.ID, "Backdrop", it.BackdropImageTags[0], collectionBackdropSize)
					c.BackdropItem = c.Items[len(c.Items)-1].ID
				}
			}
			out[i] = c
		})
	}
	wg.Wait()
	list := []source.Collection{}
	for i, c := range out {
		if errs[i] != nil {
			return nil, errs[i]
		}
		if len(c.Items) > 0 {
			list = append(list, c)
		}
	}
	return list, nil
}

// collectionBackdropSize is the size asked for a collection's backdrop,
// the same as for a title's own.
const collectionBackdropSize = "maxWidth=1920&quality=80"

// pickCollections is at most limit of sets that are ok, those tagged as a
// shelf first, in their order either way: a large library's ordinary
// collections never crowd a "Stream now" shelf out.
func pickCollections(sets []itemDTO, ok func(itemDTO) bool, limit int) []itemDTO {
	var tagged, plain []int
	for i, d := range sets {
		switch {
		case !ok(d):
		case streamNowTagged(d):
			tagged = append(tagged, i)
		default:
			plain = append(plain, i)
		}
	}
	keep := append(tagged, plain...)
	keep = keep[:min(len(keep), limit)]
	slices.Sort(keep)
	out := make([]itemDTO, len(keep))
	for n, i := range keep {
		out[n] = sets[i]
	}
	return out
}

// streamNowTagged reports whether d carries source.StreamNowTag, in any case.
func streamNowTagged(d itemDTO) bool {
	return slices.ContainsFunc(d.Tags, func(t string) bool { return strings.EqualFold(t, source.StreamNowTag) })
}
