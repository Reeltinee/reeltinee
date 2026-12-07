package api

import (
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// lineupEnv is an env with one channel source, "tv", indexed.
func lineupEnv(t *testing.T) (e *env, admin, viewer, src string) {
	e = newEnv(t)
	_, admin = e.user("root", true)
	_, viewer = e.user("ann", false)
	src = e.source(admin, "fakeguide", "tv", map[string]any{"url": "http://192.0.2.1"})
	setCatalog("tv", "", source.Catalog{
		Categories: []source.Category{{ID: "news", Kind: source.KindChannel, Name: "US| NEWS"}, {ID: "sport", Kind: source.KindChannel, Name: "US| SPORTS"}},
		Items: []source.Item{
			{ID: "1", Kind: source.KindChannel, Category: "news", Title: "US| NEWSLINE HD", Number: 10, EPGID: "newsline.us"},
			{ID: "2", Kind: source.KindChannel, Category: "news", Title: "US| FOX NEWS FHD", Number: 11, EPGID: "fox.us"},
			{ID: "3", Kind: source.KindChannel, Category: "sport", Title: "US| ESPN HD", Number: 20, EPGID: "espn.us"},
		},
	})
	e.index()
	return e, admin, viewer, src
}

func viewerChannels(t *testing.T, e *env, tok string) []string {
	t.Helper()
	w := e.do("GET", "/api/v1/channels", tok, nil)
	expect(t, w, http.StatusOK, "")
	// Sorted: these tests check which channels show, not the list's order.
	got := titles(decode[Page](t, w).Items)
	slices.Sort(got)
	return got
}

func TestLineupAdminChannels(t *testing.T) {
	e, admin, ann, src := lineupEnv(t)
	ref := func(id string) string { return source.Ref{Source: src, Item: id}.String() }

	expect(t, e.do("GET", "/api/v1/admin/channels", ann, nil), http.StatusForbidden, "")
	w := e.do("GET", "/api/v1/admin/channels", admin, nil)
	expect(t, w, http.StatusOK, "")
	list := decode[AdminChannelList](t, w)
	if list.Total != 3 || list.Counts["shown"] != 3 || list.Channels[0].Effective.Name != "US| NEWSLINE HD" || list.Channels[0].SetBy.Name != "source" {
		t.Fatalf("list %+v", list)
	}

	// Rename and hide; viewers see it at once.
	w = e.do("PATCH", "/api/v1/admin/channels/"+ref("1"), admin, map[string]any{"name": "NEWSLINE", "number": 1})
	expect(t, w, http.StatusOK, "")
	ch := decode[AdminChannel](t, w)
	if ch.Effective.Name != "NEWSLINE" || ch.SetBy.Name != "edit" || ch.Edit == nil || ch.Edit.Version != 1 || ch.SourceValues.Name != "US| NEWSLINE HD" {
		t.Fatalf("after rename %+v", ch)
	}
	expect(t, e.do("PATCH", "/api/v1/admin/channels/"+ref("2"), admin, map[string]any{"hidden": true}), http.StatusOK, "")
	if got := viewerChannels(t, e, ann); !slices.Equal(got, []string{"NEWSLINE", "US| ESPN HD"}) {
		t.Fatalf("viewer sees %v", got)
	}
	expect(t, e.do("GET", "/api/v1/items/"+ref("2"), ann, nil), http.StatusNotFound, "")

	// A stale version is refused; null clears a field.
	expect(t, e.do("PATCH", "/api/v1/admin/channels/"+ref("1"), admin, map[string]any{"name": "X", "version": 7}), http.StatusConflict, "conflict")
	w = e.do("PATCH", "/api/v1/admin/channels/"+ref("1"), admin, map[string]any{"name": nil, "version": 1})
	expect(t, w, http.StatusOK, "")
	if ch := decode[AdminChannel](t, w); ch.Effective.Name != "US| NEWSLINE HD" || ch.Effective.Number != 1 {
		t.Errorf("after clearing the name %+v", ch.Effective)
	}
	expect(t, e.do("PATCH", "/api/v1/admin/channels/"+ref("1"), admin, map[string]any{"placeholder_min": 45}), http.StatusBadRequest, "bad_request")
	expect(t, e.do("PATCH", "/api/v1/admin/channels/"+ref("nope"), admin, map[string]any{"name": "X"}), http.StatusNotFound, "")

	// Undo every edit.
	expect(t, e.do("DELETE", "/api/v1/admin/channels/"+ref("1")+"/edit", admin, nil), http.StatusNoContent, "")
	expect(t, e.do("DELETE", "/api/v1/admin/channels/"+ref("2")+"/edit", admin, nil), http.StatusNoContent, "")
	if got := viewerChannels(t, e, ann); len(got) != 3 {
		t.Errorf("after undo %v", got)
	}

	// Bulk: number every news channel from 100, then hide them by filter.
	w = e.do("POST", "/api/v1/admin/channels/bulk", admin, map[string]any{"filter": map[string]any{"group": source.Ref{Source: src, Item: "news"}.String()}, "number_from": 100})
	expect(t, w, http.StatusOK, "")
	if n := decode[BulkResult](t, w).Changed; n != 2 {
		t.Errorf("bulk changed %d", n)
	}
	w = e.do("GET", "/api/v1/admin/channels?state=edited&sort=number", admin, nil)
	if l := decode[AdminChannelList](t, w); l.Total != 2 || l.Channels[0].Effective.Number != 100 || l.Channels[1].Effective.Number != 101 {
		t.Errorf("numbered %+v", l.Channels)
	}
	expect(t, e.do("POST", "/api/v1/admin/channels/bulk", admin, map[string]any{"refs": []string{ref("1")}, "set": map[string]any{"hidden": true}}), http.StatusOK, "")
	if got := viewerChannels(t, e, ann); len(got) != 2 {
		t.Errorf("after bulk hide %v", got)
	}
	expect(t, e.do("POST", "/api/v1/admin/channels/bulk", admin, map[string]any{"refs": []string{ref("1")}}), http.StatusBadRequest, "bad_request")

	// A placeholder is not "no guide": the two filters never share a channel.
	total := func(state string) int {
		return decode[AdminChannelList](t, e.do("GET", "/api/v1/admin/channels?state="+state, admin, nil)).Total
	}
	expect(t, e.do("PATCH", "/api/v1/admin/channels/"+ref("3"), admin, map[string]any{"guide_mode": "none"}), http.StatusOK, "")
	noGuide, placeholder := total("no_guide"), total("placeholder")
	expect(t, e.do("PATCH", "/api/v1/admin/channels/"+ref("3"), admin, map[string]any{"placeholder_min": 30, "version": 1}), http.StatusOK, "")
	if total("placeholder") != placeholder+1 || total("no_guide") != noGuide-1 {
		t.Errorf("no guide %d then %d, placeholders %d then %d", noGuide, total("no_guide"), placeholder, total("placeholder"))
	}
}

func TestLineupRulesGroupsAndDefaults(t *testing.T) {
	e, admin, ann, src := lineupEnv(t)

	// A custom group, and a rule moving sports into it.
	w := e.do("POST", "/api/v1/admin/channel-groups", admin, map[string]any{"name": "Sports", "number_from": 500})
	expect(t, w, http.StatusCreated, "")
	g := decode[ChannelGroup](t, w)
	expect(t, e.do("POST", "/api/v1/admin/channel-groups", admin, map[string]any{"name": "Sports"}), http.StatusConflict, "exists")

	bad := map[string]any{"match": map[string]any{"all": []map[string]any{{"field": "name", "op": "matches", "values": []string{"a{500}"}}}}, "action": map[string]any{"do": "hide"}}
	expect(t, e.do("POST", "/api/v1/admin/channel-rules", admin, bad), http.StatusBadRequest, "bad_pattern")

	rule := map[string]any{"match": map[string]any{"all": []map[string]any{{"field": "group", "op": "matches", "values": []string{"sports"}}}},
		"action": map[string]any{"do": "group", "group": g.ID}}
	w = e.do("POST", "/api/v1/admin/channel-rules/preview", admin, rule)
	expect(t, w, http.StatusOK, "")
	if p := decode[RulePreview](t, w); p.Channels != 1 || p.Groups != 1 || len(p.Sample) != 1 || p.Sample[0].Effective.Group == nil || p.Sample[0].Effective.Group.Name != "Sports" {
		t.Fatalf("preview %+v", p)
	}
	w = e.do("POST", "/api/v1/admin/channel-rules", admin, rule)
	expect(t, w, http.StatusCreated, "")
	r1 := decode[ChannelRule](t, w)

	// The custom group is a category ahead of the source's.
	w = e.do("GET", "/api/v1/categories?kind=channel", ann, nil)
	expect(t, w, http.StatusOK, "")
	var names []string
	for _, c := range decode[CategoryList](t, w).Categories {
		names = append(names, c.Name)
	}
	if !slices.Equal(names, []string{"Sports", "US| NEWS"}) {
		t.Errorf("categories %v", names)
	}

	// The channel-name editor.
	w = e.do("PUT", "/api/v1/admin/channel-names", admin, map[string]any{"strips": []map[string]any{
		{"enabled": true, "text": "US|", "place": "prefix"}, {"enabled": true, "text": "HD", "place": "suffix"}, {"enabled": true, "text": "FHD", "place": "suffix"}}})
	expect(t, w, http.StatusOK, "")
	if v := decode[NameStripsView](t, w); len(v.Strips) != 3 || len(v.Suggested) == 0 || len(v.Sample) != 3 {
		t.Errorf("names %+v", v)
	}
	if got := viewerChannels(t, e, ann); !slices.Equal(got, []string{"ESPN", "FOX NEWS", "NEWSLINE"}) {
		t.Errorf("stripped names %v", got)
	}

	// The source starts hidden; a rule shows news. Rule order matters.
	w = e.do("PUT", "/api/v1/admin/channel-defaults/"+src, admin, map[string]any{"unmatched": "hidden", "hold_new": false, "logos": "source"})
	expect(t, w, http.StatusOK, "")
	if got := viewerChannels(t, e, ann); len(got) != 0 {
		t.Errorf("hidden by default, still see %v", got)
	}
	show := map[string]any{"match": map[string]any{"all": []map[string]any{{"field": "group", "op": "is", "values": []string{"US| NEWS"}}}}, "action": map[string]any{"do": "show"}}
	w = e.do("POST", "/api/v1/admin/channel-rules", admin, show)
	expect(t, w, http.StatusCreated, "")
	r2 := decode[ChannelRule](t, w)
	if got := viewerChannels(t, e, ann); !slices.Equal(got, []string{"FOX NEWS", "NEWSLINE"}) {
		t.Errorf("news shown %v", got)
	}
	expect(t, e.do("PUT", "/api/v1/admin/channel-rules/order", admin, map[string]any{"ids": []string{r2.ID}}), http.StatusBadRequest, "bad_request")
	w = e.do("PUT", "/api/v1/admin/channel-rules/order", admin, map[string]any{"ids": []string{r2.ID, r1.ID}})
	expect(t, w, http.StatusOK, "")
	if l := decode[ChannelRuleList](t, w); l.Rules[0].ID != r2.ID || l.Rules[0].Matched != 2 {
		t.Errorf("reordered %+v", l.Rules)
	}
	expect(t, e.do("PATCH", "/api/v1/admin/channel-rules/"+r2.ID, admin, map[string]any{"enabled": false, "version": 99}), http.StatusConflict, "conflict")
	expect(t, e.do("DELETE", "/api/v1/admin/channel-rules/"+r2.ID, admin, nil), http.StatusNoContent, "")
	if got := viewerChannels(t, e, ann); len(got) != 0 {
		t.Errorf("after deleting the show rule %v", got)
	}

	// Source groups say what decides them.
	w = e.do("GET", "/api/v1/admin/channel-groups/source?source="+src, admin, nil)
	expect(t, w, http.StatusOK, "")
	if l := decode[SourceGroupList](t, w); len(l.Groups) != 2 || l.Groups[0].DecidedBy != "default" || l.Groups[0].Shown != 0 {
		t.Errorf("source groups %+v", l.Groups)
	}
}

func TestLineupFavoritesLists(t *testing.T) {
	e, admin, _, src := lineupEnv(t)
	ref := func(id string) string { return source.Ref{Source: src, Item: id}.String() }
	w := e.do("POST", "/api/v1/admin/channel-groups", admin, map[string]any{"kind": "list", "name": "Evening"})
	expect(t, w, http.StatusCreated, "")
	l := decode[ChannelGroup](t, w)
	w = e.do("PUT", "/api/v1/admin/channel-groups/"+l.ID+"/channels", admin, map[string]any{"channels": []map[string]any{
		{"ref": ref("3"), "name": "The Game"}, {"ref": ref("1")}}})
	expect(t, w, http.StatusOK, "")
	got := decode[ListChannels](t, w).Channels
	if len(got) != 2 || got[0].Name != "The Game" || got[0].Channel != "US| ESPN HD" || got[1].Name != "" {
		t.Fatalf("list %+v", got)
	}
	expect(t, e.do("PUT", "/api/v1/admin/channel-groups/"+l.ID+"/channels", admin, map[string]any{"channels": []map[string]any{{"ref": ref("1")}, {"ref": ref("1")}}}),
		http.StatusBadRequest, "bad_request")
	// A list can't be a rule's group.
	rule := map[string]any{"match": map[string]any{"all": []map[string]any{{"field": "name", "op": "is", "values": []string{"x"}}}}, "action": map[string]any{"do": "group", "group": l.ID}}
	expect(t, e.do("POST", "/api/v1/admin/channel-rules", admin, rule), http.StatusBadRequest, "bad_request")
}

// A lineup where every channel is shown and unedited still sends every
// state's count, 0 for the empty ones; the channels page formats each.
func TestLineupCountsSendEveryState(t *testing.T) {
	e, admin, _, _ := lineupEnv(t)
	type counts struct {
		Counts map[string]*int `json:"counts"`
	}
	check := func(path string, keys []string) map[string]*int {
		t.Helper()
		w := e.do("GET", path, admin, nil)
		expect(t, w, http.StatusOK, "")
		got := decode[counts](t, w).Counts
		for _, k := range keys {
			if got[k] == nil {
				t.Errorf("%s: counts has no %q: %v", path, k, slices.Sorted(maps.Keys(got)))
			}
		}
		return got
	}
	c := check("/api/v1/admin/channels", append([]string{"all"}, channelStates...))
	for _, k := range []string{"hidden", "edited", "review", "lost"} {
		if c[k] != nil && *c[k] != 0 {
			t.Errorf("channels: %s is %d, want 0", k, *c[k])
		}
	}
	if *c["all"] != 3 || *c["shown"] != 3 {
		t.Errorf("channels: all %d, shown %d", *c["all"], *c["shown"])
	}
	// A filter that matches nothing still sends every key.
	check("/api/v1/admin/channels?q=nothing-matches-this", append([]string{"all"}, channelStates...))
	h := check("/api/v1/admin/guide/health", healthCounts)
	for _, k := range []string{"edits", "lost", "waiting"} {
		if h[k] != nil && *h[k] != 0 {
			t.Errorf("health: %s is %d, want 0", k, *h[k])
		}
	}
}
