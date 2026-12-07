package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Kids profile enforcement beyond the catalog's own queries (which leave
// out what catalog.Access.Kids forbids): what is not in the index, and
// what is not an item.
//
// Seasons and episodes are not indexed, so an episode is as allowed as its
// series (or its own rating, if it has one). A title a source lists that
// the index doesn't hold (a stand-in, a streaming source's result) is
// allowed by its own rating, or by the index's copy of it if there is one;
// without any rating it is unrated. Every check that can't be made (a
// source that is down) says no.

// restricted reports whether the user has a kids profile.
func (a *access) restricted() bool { return a.catalog.Kids != nil }

// kidsParentDepth bounds the walk from an episode up to its series.
const kidsParentDepth = 3

// kidsAllows reports whether the user may see the item ref, an item of v:
// always for anyone without a kids profile.
func (s *Service) kidsAllows(ctx context.Context, a *access, v visible, ref source.Ref) bool {
	if !a.restricted() {
		return true
	}
	return s.kidsAllowsItem(ctx, a, v, ref.Item, 0)
}

func (s *Service) kidsAllowsItem(ctx context.Context, a *access, v visible, id string, depth int) bool {
	ok, _ := s.kidsItem(ctx, a, v, id, depth)
	return ok
}

// kidsItem is kidsAllowsItem; gone says the item's source doesn't know it.
func (s *Service) kidsItem(ctx context.Context, a *access, v visible, id string, depth int) (allowed, gone bool) {
	if _, rec := source.RecordingID(id); rec {
		// A recording is allowed by its channel (dvrView.sees); with the
		// store failing, or no such recording, by nobody.
		d, err := s.dvrViewFor(ctx, a)
		if err != nil {
			return false, false
		}
		_, sees, err := s.recordingByItem(ctx, d, source.Ref{Source: v.id, Item: id})
		return err == nil && sees, false
	}
	known, ok, err := s.cat.Allowed(ctx, a.catalog, catalogKey(v, source.Ref{Source: v.id, Item: id}))
	if err != nil {
		return false, false
	}
	if known {
		return ok, false
	}
	// Not indexed: an episode, a season or a stand-in. Ask its source.
	det, isDetailer := v.src.(source.Detailer)
	if !isDetailer || depth >= kidsParentDepth {
		return false, false
	}
	dctx, cancel := context.WithTimeout(ctx, homeSourceTimeout)
	d, err := det.Detail(dctx, v.viewer(a.userID), id)
	cancel()
	if err != nil || d.Kind == source.KindChannel {
		return false, errors.Is(err, source.ErrNotFound)
	}
	if d.Kind == source.KindEpisode || d.Kind == source.KindSeason {
		// An episode or season is as allowed as every title above it (its
		// season, its series) and, if it has one, its own rating: the
		// strictest decides.
		parented, last := false, ""
		for _, parent := range []string{d.ParentID, d.SeriesID} {
			if parent == "" || parent == id || parent == last {
				continue
			}
			ok, gone := s.kidsItem(ctx, a, v, parent, depth+1)
			if gone && parent == d.ParentID && d.SeriesID != "" && d.SeriesID != parent {
				continue // a season the source doesn't list has no rating; its series decides
			}
			parented, last = true, parent
			if !ok {
				return false, false
			}
		}
		if parented {
			return strings.TrimSpace(d.ContentRating) == "" || a.catalog.Kids.AllowsRating(d.ContentRating), false
		}
	}
	d.ID = id
	return s.kidsAllowsSource(ctx, a, v, d.Item), false
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// kidsAllowsSource reports whether the user may see a film or series a
// source offers that isn't indexed for them (a stand-in, a Discover
// result): by its own rating and by that of the index's copy of it, if any
// holds one, even one they can't see: a rating a source leaves out is not
// a reason to show a film the library rates R. With no rating anywhere it
// is unrated. Anyone without a kids profile may see it.
func (s *Service) kidsAllowsSource(ctx context.Context, a *access, v visible, it source.Item) bool {
	k := a.catalog.Kids
	if k == nil {
		return true
	}
	// The index's own row for it, if it holds one, decides.
	if known, ok, err := s.cat.Allowed(ctx, a.catalog, catalogKey(v, source.Ref{Source: v.id, Item: it.ID})); err != nil {
		return false
	} else if known {
		return ok
	}
	if it.Kind != source.KindMovie && it.Kind != source.KindSeries && it.Kind != source.KindEpisode && it.Kind != source.KindSeason {
		return false
	}
	// A rating ContentAge can't read ("NR") says nothing: the index's
	// copy may hold one.
	rated := false
	if age := catalog.ContentAge(it.ContentRating); age != catalog.Unrated {
		if !k.AllowsAge(age) {
			return false
		}
		rated = true
	}
	if len(it.ProviderIDs) > 0 && (it.Kind == source.KindMovie || it.Kind == source.KindSeries) {
		// Every copy the index holds counts, not only the one dedup lists
		// first: one rated R is R.
		all := a.catalog
		all.Kids = nil
		ages, err := s.cat.CopyAges(ctx, all, it.Kind, it.ProviderIDs)
		if err != nil {
			return false
		}
		for _, age := range ages {
			if age == catalog.Unrated {
				continue
			}
			if !k.AllowsAge(age) {
				return false
			}
			rated = true
		}
	}
	return rated || k.AllowUnrated
}

// kidsChannelOK reports whether the user may see the channel: one in a
// category a kids profile lists. Anyone else may see any they can read.
func (s *Service) kidsChannelOK(ctx context.Context, a *access, sourceID, channel string) bool {
	if !a.restricted() {
		return true
	}
	v, ok := a.sources[sourceID]
	if !ok {
		return false
	}
	known, ok, err := s.cat.Allowed(ctx, a.catalog, catalog.ItemKey{SourceID: sourceID, ViewKey: v.scope.ViewKey, ItemID: channel})
	return err == nil && known && ok
}

// kidsCategoryOK reports whether the channel category named name is one a
// kids profile lists (always, for anyone else).
func (a *access) kidsCategoryOK(name string) bool {
	k := a.catalog.Kids
	return k == nil || slices.ContainsFunc(k.LiveCategories, func(n string) bool { return strings.EqualFold(n, name) })
}

// scopeKids names the kids profile for a cache key; "" for none.
func (a *access) scopeKids() string {
	k := a.catalog.Kids
	if k == nil {
		return ""
	}
	live := make([]string, len(k.LiveCategories))
	for i, n := range k.LiveCategories {
		live[i] = strings.ToLower(n)
	}
	slices.Sort(live)
	return fmt.Sprintf("kids:%d:%t:%s", k.MaxAge, k.AllowUnrated, strings.Join(live, "\x02"))
}
