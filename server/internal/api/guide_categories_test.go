package api

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestResolveOrder(t *testing.T) {
	def := []string{"a", "b", "c", "d"}
	cases := []struct {
		saved, want []string
	}{
		{nil, def},
		{[]string{"c", "a"}, []string{"c", "d", "a", "b"}},
		{[]string{"d", "gone", "d", "b"}, []string{"d", "a", "b", "c"}},
		{[]string{"b"}, []string{"a", "b", "c", "d"}},
	}
	for _, c := range cases {
		if got := resolveOrder(def, c.saved); !reflect.DeepEqual(got, c.want) {
			t.Errorf("resolveOrder(%v) = %v, want %v", c.saved, got, c.want)
		}
	}
}

func TestArrangeCategoriesKeepsOtherKinds(t *testing.T) {
	ch := func(id string) CategoryJSON { return CategoryJSON{ID: id, Kind: "channel", Name: id} }
	cats := []CategoryJSON{ch("a"), {ID: "m", Kind: "movie"}, ch("b"), ch("c")}
	got := arrangeCategories(cats, []CategoryPref{{ID: "c"}, {ID: "a", Hidden: true}}, false)
	var ids []string
	for _, c := range got {
		ids = append(ids, c.ID)
	}
	if want := []string{"c", "m", "b"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("arranged %v, want %v", ids, want)
	}
	all := arrangeCategories(cats, nil, true)
	if len(all) != 4 || all[0].Hidden == nil || *all[0].Hidden || all[1].Hidden != nil {
		t.Errorf("all %+v", all)
	}
}

// Each person's order and hiding of the guide's categories applies to their
// GET /categories only, and ?all=true lists the hidden ones for the editor.
func TestGuideCategoriesPreference(t *testing.T) {
	e, _, ann, _ := lineupEnv(t)
	_, bob := e.user("bob", false)
	cats := func(tok, q string) []CategoryJSON {
		w := e.do("GET", "/api/v1/categories?kind=channel"+q, tok, nil)
		expect(t, w, http.StatusOK, "")
		return decode[CategoryList](t, w).Categories
	}
	def := cats(ann, "")
	if len(def) < 2 {
		t.Fatalf("need two channel categories, got %+v", def)
	}
	for _, c := range def {
		if c.Hidden != nil {
			t.Fatalf("hidden without all: %+v", c)
		}
	}
	first, last := def[0], def[len(def)-1]

	body := `{"guide_categories": [{"id":"` + last.ID + `"},{"id":"` + first.ID + `","hidden":true},{"id":"` + last.ID + `"}]}`
	w := e.do("PATCH", "/api/v1/me/preferences", ann, body)
	expect(t, w, http.StatusOK, "")
	if p := decode[Preferences](t, w); len(p.GuideCategories) != 2 || p.GuideCategories[0].ID != last.ID || !p.GuideCategories[1].Hidden {
		t.Errorf("saved %+v", p.GuideCategories)
	}

	got := cats(ann, "")
	if len(got) != len(def)-1 || got[0].ID != last.ID {
		t.Errorf("ann's categories %+v", got)
	}
	for _, c := range got {
		if c.ID == first.ID {
			t.Errorf("hidden category listed: %+v", c)
		}
	}
	all := cats(ann, "&all=true")
	if len(all) != len(def) || all[0].ID != last.ID || all[0].Hidden == nil || *all[0].Hidden {
		t.Errorf("all %+v", all)
	}
	hid := 0
	for _, c := range all {
		if c.Hidden != nil && *c.Hidden {
			hid++
			if c.ID != first.ID {
				t.Errorf("wrong one hidden: %+v", c)
			}
		}
	}
	if hid != 1 {
		t.Errorf("%d hidden in all, want 1", hid)
	}
	if got := cats(bob, ""); !reflect.DeepEqual(got, def) {
		t.Errorf("bob sees ann's order: %+v", got)
	}

	expect(t, e.do("GET", "/api/v1/categories?kind=channel&all=maybe", ann, nil), http.StatusBadRequest, "bad_request")
	expect(t, e.do("PATCH", "/api/v1/me/preferences", ann, `{"guide_categories": "news"}`), http.StatusBadRequest, "bad_request")
	expect(t, e.do("PATCH", "/api/v1/me/preferences", ann, `{"guide_categories": [{"id":""}]}`), http.StatusBadRequest, "bad_request")
	long := `{"guide_categories": [{"id":"` + strings.Repeat("x", maxPrefString+1) + `"}]}`
	expect(t, e.do("PATCH", "/api/v1/me/preferences", ann, long), http.StatusBadRequest, "bad_request")

	w = e.do("PATCH", "/api/v1/me/preferences", ann, `{"guide_categories": null}`)
	expect(t, w, http.StatusOK, "")
	if !strings.Contains(w.Body.String(), `"guide_categories":[]`) {
		t.Errorf("reset: %s", w.Body.String())
	}
	if got := cats(ann, ""); !reflect.DeepEqual(got, def) {
		t.Errorf("after reset %+v", got)
	}
}
