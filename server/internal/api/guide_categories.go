package api

// A person's order of the guide's channel categories, and which they hid.
//
// The categories come from the sources and the admin's custom groups, so they
// change: the preference keeps what the person sent, and GET
// /api/v1/categories applies it to today's list. A category the saved list
// doesn't name keeps its default place next to its neighbors, the same rule
// as the Home rows (resolveHomeRows).

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/reeltinee/reeltinee/internal/source"
)

// CategoryPref is one of a person's guide categories: its ref, as GET
// /api/v1/categories?kind=channel gives it, and whether they hid it.
type CategoryPref struct {
	ID     string `json:"id"`
	Hidden bool   `json:"hidden"`
}

// maxGuideCategories bounds the guide_categories preference.
const maxGuideCategories = 2000

// checkGuideCategories is in with repeats dropped, or the error for the client.
func checkGuideCategories(in []CategoryPref) ([]CategoryPref, error) {
	if len(in) > maxGuideCategories {
		return nil, &userError{fmt.Sprintf("guide_categories takes at most %d categories", maxGuideCategories)}
	}
	seen := make(map[string]bool, len(in))
	out := make([]CategoryPref, 0, len(in))
	for _, c := range in {
		if c.ID == "" || len(c.ID) > maxPrefString {
			return nil, &userError{fmt.Sprintf("guide_categories: each id is 1 to %d bytes", maxPrefString)}
		}
		if !seen[c.ID] {
			seen[c.ID] = true
			out = append(out, c)
		}
	}
	return out, nil
}

// resolveOrder is every id of def once: first those saved names, in the
// saved order, each missing one placed after the nearest id before it in def
// that is already placed (or, with none, before the nearest one after it).
// Saved ids def doesn't have are dropped.
func resolveOrder(def []string, saved []string) []string {
	known := make(map[string]bool, len(def))
	for _, id := range def {
		known[id] = true
	}
	out := make([]string, 0, len(def))
	placed := make(map[string]bool, len(def))
	for _, id := range saved {
		if known[id] && !placed[id] {
			placed[id] = true
			out = append(out, id)
		}
	}
	index := func(id string) int {
		for i, x := range out {
			if x == id {
				return i
			}
		}
		return -1
	}
	for i, id := range def {
		if placed[id] {
			continue
		}
		at := -1
		for j := i - 1; j >= 0 && at < 0; j-- {
			if placed[def[j]] {
				at = index(def[j]) + 1
			}
		}
		for j := i + 1; j < len(def) && at < 0; j++ {
			if placed[def[j]] {
				at = index(def[j])
			}
		}
		if at < 0 {
			at = len(out)
		}
		out = append(out, "")
		copy(out[at+1:], out[at:])
		out[at] = id
		placed[id] = true
	}
	return out
}

// arrangeCategories applies saved to the channel categories in cats, which
// are in their default order: they take the person's order, in the slots the
// channel categories had (other kinds stay where they are). With all, every
// channel category stays and says whether it is hidden; without, hidden ones
// are left out.
func arrangeCategories(cats []CategoryJSON, saved []CategoryPref, all bool) []CategoryJSON {
	if len(saved) == 0 && !all {
		return cats
	}
	hidden := make(map[string]bool, len(saved))
	savedIDs := make([]string, len(saved))
	for i, c := range saved {
		savedIDs[i] = c.ID
		hidden[c.ID] = c.Hidden
	}
	var def []string
	byID := make(map[string]CategoryJSON)
	for _, c := range cats {
		if c.Kind == string(source.KindChannel) {
			if _, dup := byID[c.ID]; !dup {
				def = append(def, c.ID)
			}
			byID[c.ID] = c
		}
	}
	order := resolveOrder(def, savedIDs)
	out := make([]CategoryJSON, 0, len(cats))
	next := 0
	for _, c := range cats {
		if c.Kind != string(source.KindChannel) {
			out = append(out, c)
			continue
		}
		if next >= len(order) {
			continue // a repeated id: placed once
		}
		for next < len(order) {
			pick := byID[order[next]]
			next++
			h := hidden[pick.ID]
			if all {
				pick.Hidden = &h
				out = append(out, pick)
				break
			}
			if !h {
				out = append(out, pick)
				break
			}
		}
	}
	return out
}

// categoriesAll reads GET /api/v1/categories' all parameter.
func categoriesAll(r *http.Request) (bool, bool) {
	v := r.URL.Query().Get("all")
	if v == "" {
		return false, true
	}
	b, err := strconv.ParseBool(v)
	return b, err == nil
}
