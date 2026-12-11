package catalog

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Dedup groups.
//
// Copies of one film or series in different sources share a dedup_key,
// computed at index time over every film and series in the index:
//
//  1. Provider IDs, in the order TMDB, IMDb, TVDB: two copies match on the
//     first provider both have an ID for. Groups grow transitively (a copy
//     with TMDB and IMDb IDs joins one with only the IMDb ID and one with
//     only the TMDB ID), but never so that a group would hold two different
//     IDs for the provider that decides.
//  2. A copy with no provider IDs falls back to its title and year,
//     normalized as titleKey does; it joins the group whose copies have that
//     title key when there is exactly one such group, and is not merged when
//     there are several (an unsure match). Without a known year there is no
//     title key and no merge.
//
// Groups are global, not per caller, so a page can tell from the row alone
// whether a better copy might exist (dup); which copy wins is decided per
// query, from the caller's scopes, preference and progress.

var (
	countryPrefix = regexp.MustCompile(`^[A-Z]{2,3}\s*[-|:]\s*`)
	trailingYear  = regexp.MustCompile(`\((\d{4})\)\s*$`)
	nonAlnum      = regexp.MustCompile(`[^0-9a-z]+`)
	leadArticle   = regexp.MustCompile(`^(the|a|an)\s+`)
)

// titleYear strips an "XX - " country prefix and a trailing "(YYYY)" from
// a title, returning the rest and the year found (0 if none).
func titleYear(title string) (string, int) {
	t := countryPrefix.ReplaceAllString(title, "")
	if m := trailingYear.FindStringSubmatchIndex(t); m != nil {
		y, _ := strconv.Atoi(t[m[2]:m[3]])
		return t[:m[0]], y
	}
	return t, 0
}

// titleKey is a title and year compared ignoring case, punctuation, an "XX -"
// country prefix and a trailing "(YYYY)", as the Python server's _title_key.
// The year is the item's, else the one in the title; with neither, ok is
// false and the title never matches anything.
func titleKey(title string, year int) (key string, ok bool) {
	t, y := titleYear(title)
	if year == 0 {
		year = y
	}
	norm := strings.TrimSpace(nonAlnum.ReplaceAllString(strings.ToLower(t), " "))
	if year == 0 || norm == "" {
		return "", false
	}
	return norm + "|" + strconv.Itoa(year), true
}

// MatchTitle is a title as the guide's artwork match compares it, and the
// year in it: lowercase, without an "XX - " country prefix, a trailing
// "(YYYY)", apostrophes or a leading "The", every other run of
// punctuation and spaces one space. Different titles that normalize alike
// match; nothing else does (no fuzzy matching).
func MatchTitle(title string) (norm string, year int) {
	t, year := titleYear(title)
	t = strings.NewReplacer("'", "", "\u2019", "").Replace(strings.ToLower(t))
	t = strings.TrimSpace(nonAlnum.ReplaceAllString(t, " "))
	return strings.TrimPrefix(t, "the "), year
}

// sortTitle is the title as lists sort it: lowercase, without a country
// prefix or a leading article.
func sortTitle(title string) string {
	t := strings.ToLower(strings.TrimSpace(countryPrefix.ReplaceAllString(title, "")))
	return leadArticle.ReplaceAllString(t, "")
}

// providers are the provider IDs that match copies, in priority order.
var providers = [...]string{"tmdb", "imdb", "tvdb"}

// normalizeID cleans a provider ID; "", "0" and "none" mean none.
func normalizeID(provider, v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if provider != "imdb" {
		v = strings.TrimLeft(v, "0")
	}
	switch v {
	case "", "0", "none", "null":
		return ""
	}
	return v
}

// member is one copy taking part in grouping.
type member struct {
	key  ItemKey
	kind source.ItemKind
	ids  [len(providers)]string
	// title is titleKey's result, "" if none.
	title string
}

// keySep separates the parts of an item's own dedup_key. Not NUL, which
// Postgres text can't hold; db copy turns an older key's NULs into it.
const keySep = "\x1f"

func (m *member) hasIDs() bool { return m.ids != [len(providers)]string{} }

// natural is a member's own candidate for its group's key.
func (m *member) natural() string {
	for p, v := range m.ids {
		if v != "" {
			return providers[p] + ":" + v
		}
	}
	if m.title != "" {
		return "title:" + m.title
	}
	return "item:" + m.key.SourceID + keySep + m.key.ViewKey + keySep + m.key.ItemID
}

// assignment is a member's dedup_key and whether its group has company.
type assignment struct {
	key string
	dup bool
}

// group assigns every member a dedup key. Members are grouped per kind; the
// result is the same whatever order they arrive in.
func group(ms []*member) map[ItemKey]assignment {
	sort.Slice(ms, func(i, j int) bool { return lessKey(ms[i].key, ms[j].key) })
	byKind := map[source.ItemKind][]*member{}
	for _, m := range ms {
		byKind[m.kind] = append(byKind[m.kind], m)
	}
	out := make(map[ItemKey]assignment, len(ms))
	for kind, ms := range byKind {
		groupKind(kind, ms, out)
	}
	return out
}

func lessKey(a, b ItemKey) bool {
	if a.SourceID != b.SourceID {
		return a.SourceID < b.SourceID
	}
	if a.ViewKey != b.ViewKey {
		return a.ViewKey < b.ViewKey
	}
	return a.ItemID < b.ItemID
}

// unionFind is a disjoint-set forest whose roots carry their group's
// deciding IDs: the first ID seen for each provider.
type unionFind struct {
	parent []int
	ids    [][len(providers)]string
}

func newUnionFind(ms []*member) *unionFind {
	u := &unionFind{parent: make([]int, len(ms)), ids: make([][len(providers)]string, len(ms))}
	for i, m := range ms {
		u.parent[i] = i
		u.ids[i] = m.ids
	}
	return u
}

func (u *unionFind) find(i int) int {
	for u.parent[i] != i {
		u.parent[i] = u.parent[u.parent[i]]
		i = u.parent[i]
	}
	return i
}

// union joins a's and b's groups unless the first provider both groups have
// an ID for disagrees. The lower root stays root, so results don't depend
// on the order of calls beyond the members' sorted order.
func (u *unionFind) union(a, b int) {
	a, b = u.find(a), u.find(b)
	if a == b {
		return
	}
	for p := range providers {
		x, y := u.ids[a][p], u.ids[b][p]
		if x != "" && y != "" {
			if x != y {
				return
			}
			break
		}
	}
	if b < a {
		a, b = b, a
	}
	u.parent[b] = a
	for p := range providers {
		if u.ids[a][p] == "" {
			u.ids[a][p] = u.ids[b][p]
		}
	}
}

func groupKind(kind source.ItemKind, ms []*member, out map[ItemKey]assignment) {
	u := newUnionFind(ms)
	// 1. Provider IDs, highest priority first.
	for p := range providers {
		first := map[string]int{}
		for i, m := range ms {
			v := m.ids[p]
			if v == "" {
				continue
			}
			if f, ok := first[v]; ok {
				u.union(f, i)
			} else {
				first[v] = i
			}
		}
	}
	// 2. Title and year, for copies without provider IDs.
	type titled struct {
		groups map[int]bool // roots of copies with IDs and this title
		bare   []int        // copies without IDs
	}
	byTitle := map[string]*titled{}
	for i, m := range ms {
		if m.title == "" {
			continue
		}
		t := byTitle[m.title]
		if t == nil {
			t = &titled{groups: map[int]bool{}}
			byTitle[m.title] = t
		}
		if m.hasIDs() {
			t.groups[u.find(i)] = true
		} else {
			t.bare = append(t.bare, i)
		}
	}
	for _, t := range byTitle {
		if len(t.bare) == 0 {
			continue
		}
		for _, i := range t.bare[1:] {
			u.union(t.bare[0], i)
		}
		if len(t.groups) == 1 {
			for root := range t.groups {
				u.union(root, t.bare[0])
			}
		}
	}
	// 3. Name each group after its smallest natural key.
	name := map[int]string{}
	size := map[int]int{}
	for i, m := range ms {
		r := u.find(i)
		size[r]++
		if n := m.natural(); name[r] == "" || n < name[r] {
			name[r] = n
		}
	}
	for i, m := range ms {
		r := u.find(i)
		out[m.key] = assignment{key: string(kind) + ":" + name[r], dup: size[r] > 1}
	}
}
