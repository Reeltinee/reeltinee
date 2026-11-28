package jellyfin

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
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
// collections, then one for each one's items, a few at a time. Gelato's
// stubs are left out as when listing a library (see stub); an empty collection is
// not listed.
func (s *Source) Collections(ctx context.Context, v source.Viewer) ([]source.Collection, error) {
	sets, err := s.c.items(ctx, epItems, v, "", url.Values{
		"recursive":        {"true"},
		"includeItemTypes": {"BoxSet"},
		"sortBy":           {"SortName"},
		"sortOrder":        {"Ascending"},
		"enableUserData":   {"false"},
		"imageTypeLimit":   {"1"},
		"enableImageTypes": {"Primary"},
	})
	if err != nil {
		return nil, err
	}
	var valid []itemDTO
	for _, d := range sets {
		if _, ok := s.c.flavor.id(d.ID); ok && d.Type == "BoxSet" {
			valid = append(valid, d)
		}
		if len(valid) == maxCollections {
			break
		}
	}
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
				"enableImageTypes": {"Primary"},
			})
			if err != nil {
				errs[i] = err
				return
			}
			c := source.Collection{ID: d.ID, Title: d.Name,
				Image: s.c.imageURL(d.ID, "Primary", d.ImageTags["Primary"], "maxHeight=600&quality=80")}
			for _, it := range items {
				k := kinds[it.Type]
				if (k != source.KindMovie && k != source.KindSeries) || s.stub(it) {
					continue
				}
				if _, ok := s.c.flavor.id(it.ID); !ok {
					continue
				}
				c.Items = append(c.Items, s.c.mapItem(it, ""))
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
