package api

import (
	"net/http"
	"slices"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Custom groups and favorites lists are categories viewers see across
// sources; duplicates merge into one channel with backups.
func TestLineupViewerGroupsAndDuplicates(t *testing.T) {
	e, admin, ann, src := lineupEnv(t)
	src2 := e.source(admin, "fakeguide", "tv2", map[string]any{"url": "http://192.0.2.2"})
	setCatalog("tv2", "", source.Catalog{
		Categories: []source.Category{{ID: "n", Kind: source.KindChannel, Name: "News"}},
		Items: []source.Item{
			{ID: "a", Kind: source.KindChannel, Category: "n", Title: "NEWSLINE", Number: 5, EPGID: "newsline.us"},
			{ID: "b", Kind: source.KindChannel, Category: "n", Title: "Harbor News", Number: 6},
		},
	})
	e.index()
	ref := func(s, id string) string { return source.Ref{Source: s, Item: id}.String() }

	// Untouched: no lineup categories.
	w := e.do("GET", "/api/v1/categories?kind=channel", ann, nil)
	for _, c := range decode[CategoryList](t, w).Categories {
		if c.Source.ID == lineupSource {
			t.Fatalf("a lineup category with nothing set: %+v", c)
		}
	}

	// A custom group across both sources, and a list.
	w = e.do("POST", "/api/v1/admin/channel-groups", admin, map[string]any{"name": "Newsroom"})
	expect(t, w, http.StatusCreated, "")
	g := decode[ChannelGroup](t, w)
	expect(t, e.do("POST", "/api/v1/admin/channels/bulk", admin, map[string]any{"refs": []string{ref(src, "1"), ref(src2, "b")},
		"set": map[string]any{"group": g.ID}}), http.StatusOK, "")
	w = e.do("POST", "/api/v1/admin/channel-groups", admin, map[string]any{"kind": "list", "name": "Evening"})
	l := decode[ChannelGroup](t, w)
	expect(t, e.do("PUT", "/api/v1/admin/channel-groups/"+l.ID+"/channels", admin, map[string]any{"channels": []map[string]any{
		{"ref": ref(src2, "b"), "name": "Harbor"}, {"ref": ref(src, "3")}}}), http.StatusOK, "")

	w = e.do("GET", "/api/v1/categories?kind=channel", ann, nil)
	cats := decode[CategoryList](t, w).Categories
	if len(cats) < 2 || cats[0].Name != "Newsroom" || cats[0].Items != 2 || cats[1].Name != "Evening" || cats[1].Items != 2 {
		t.Fatalf("categories %+v", cats)
	}
	for _, c := range cats[2:] {
		if c.Name == "Newsroom" {
			t.Errorf("the group listed per source too: %+v", c)
		}
	}
	w = e.do("GET", "/api/v1/channels?category="+cats[0].ID, ann, nil)
	expect(t, w, http.StatusOK, "")
	got := titles(decode[Page](t, w).Items)
	slices.Sort(got)
	if !slices.Equal(got, []string{"Harbor News", "US| NEWSLINE HD"}) {
		t.Errorf("group channels %v", got)
	}
	w = e.do("GET", "/api/v1/channels?category="+cats[1].ID, ann, nil)
	if got := titles(decode[Page](t, w).Items); !slices.Equal(got, []string{"Harbor", "US| ESPN HD"}) {
		t.Errorf("list channels, in order %v", got)
	}
	w = e.do("GET", "/api/v1/guide?category="+cats[1].ID, ann, nil)
	expect(t, w, http.StatusOK, "")
	if g := decode[Guide](t, w); len(g.Channels) != 2 || g.Channels[0].Channel.Title != "Harbor" {
		t.Errorf("list guide %+v", g.Channels)
	}

	// Duplicates by name, across sources; merging hides the other and makes it a backup.
	w = e.do("GET", "/api/v1/admin/channels/duplicates", admin, nil)
	expect(t, w, http.StatusOK, "")
	d := decode[DuplicateList](t, w).Groups
	if len(d) != 1 || len(d[0].Channels) != 2 {
		t.Fatalf("duplicates %+v", d)
	}
	_ = d
	expect(t, e.do("POST", "/api/v1/admin/channels/duplicates/merge", admin, map[string]any{"keep": ref(src, "1"), "others": []string{ref(src, "1")}}),
		http.StatusBadRequest, "bad_request")
	expect(t, e.do("POST", "/api/v1/admin/channels/duplicates/merge", admin, map[string]any{"keep": ref(src, "1"), "others": []string{ref(src2, "a")}}),
		http.StatusOK, "")
	w = e.do("GET", "/api/v1/admin/channels/"+ref(src, "1"), admin, nil)
	if ch := decode[AdminChannel](t, w); len(ch.Backups) != 1 || ch.Backups[0].Ref != ref(src2, "a") {
		t.Errorf("backups %+v", ch.Backups)
	}
	expect(t, e.do("GET", "/api/v1/items/"+ref(src2, "a"), ann, nil), http.StatusNotFound, "")

	// Backups set directly.
	w = e.do("PUT", "/api/v1/admin/channels/"+ref(src, "3")+"/backups", admin, map[string]any{"refs": []string{ref(src2, "b"), ref(src, "2")}})
	expect(t, w, http.StatusOK, "")
	if ch := decode[AdminChannel](t, w); len(ch.Backups) != 2 || ch.Backups[0].Ref != ref(src2, "b") {
		t.Errorf("set backups %+v", ch.Backups)
	}
	expect(t, e.do("PUT", "/api/v1/admin/channels/"+ref(src, "3")+"/backups", admin, map[string]any{"refs": []string{ref(src, "3")}}), http.StatusBadRequest, "bad_request")
}
