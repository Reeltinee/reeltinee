//go:build unix

package api

import (
	"net/http"
	"testing"
	"time"
)

// A kids profile sees recordings and series rules only on the channels it
// may see (the program's channel category), and records only there.
func TestKidsDVR(t *testing.T) {
	x := newDVRFixture(t)
	r := x.record(x.bob, x.news, x.evening, nil).Recording
	series := x.record(x.bob, x.news, x.tomorrow, map[string]any{"series": "all"})
	x.d.SetStatus(1, "completed", 5000)
	x.sync()
	if len(x.list(x.ann, "all")) == 0 {
		t.Fatal("ann sees no recordings")
	}
	if l := decode[RecordingSeriesList](t, x.do("GET", "/api/v1/recording-series", x.ann, nil)); len(l.Series) != 1 {
		t.Fatalf("ann's series %+v", l)
	}
	var item string
	for _, rec := range x.list(x.bob, "finished") {
		item = rec.Item
	}
	if item == "" {
		t.Fatal("no finished recording to play")
	}

	// The profile lists the channels' category ("TV"), then not.
	gid := decode[Group](t, x.do("POST", "/api/v1/admin/groups", x.root, map[string]any{"name": "kids", "policy": map[string]any{
		"kids": map[string]any{"max_age": 18, "allow_unrated": true, "live_categories": []string{"tv"}}}})).ID
	expect(t, x.do("PUT", "/api/v1/admin/groups/"+gid+"/members/"+x.annID, x.root, nil), http.StatusOK, "")
	if got := x.list(x.ann, "all"); len(got) == 0 {
		t.Error("ann lost her recordings with the channels still allowed")
	}
	expect(t, x.do("GET", "/api/v1/items/"+item, x.ann, nil), http.StatusOK, "")
	if g := x.guideNews(x.ann); !g.Recordable {
		t.Errorf("News not recordable for a kid whose profile lists it: %+v", g)
	}
	x.record(x.ann, x.sports, x.game, nil)

	expect(t, x.do("PATCH", "/api/v1/admin/groups/"+gid, x.root, map[string]any{"policy": map[string]any{
		"kids": map[string]any{"max_age": 18, "allow_unrated": true, "live_categories": []string{"Sports"}}}}), http.StatusOK, "")
	if got := x.list(x.ann, "all"); len(got) != 0 {
		t.Errorf("ann sees recordings on channels her profile doesn't list: %+v", got)
	}
	if l := decode[RecordingSeriesList](t, x.do("GET", "/api/v1/recording-series", x.ann, nil)); len(l.Series) != 0 {
		t.Errorf("ann sees series rules: %+v", l)
	}
	expect(t, x.do("GET", "/api/v1/recordings/"+r.ID, x.ann, nil), http.StatusNotFound, "not_found")
	expect(t, x.do("GET", "/api/v1/items/"+item, x.ann, nil), http.StatusNotFound, "not_found")
	expect(t, x.do("DELETE", "/api/v1/recording-series/"+series.Series.ID, x.ann, nil), http.StatusNotFound, "not_found")
	expect(t, x.do("POST", "/api/v1/playback", x.ann, map[string]any{"item": item, "start_ms": 0, "profile": "chrome"}), http.StatusNotFound, "not_found")
	expect(t, x.do("POST", "/api/v1/recordings", x.ann, map[string]any{"channel": x.news.String(),
		"start": x.evening.UTC().Format(time.RFC3339)}), http.StatusNotFound, "not_found")
	expect(t, x.do("POST", "/api/v1/recordings", x.ann, map[string]any{"channel": x.news.String(),
		"start": x.tomorrow.UTC().Format(time.RFC3339), "series": "all"}), http.StatusNotFound, "not_found")
	{
		home := decode[Home](t, x.do("GET", "/api/v1/home", x.ann, nil))
		for _, row := range home.Rows {
			if row.ID == "recordings" && len(row.Items) != 0 {
				t.Errorf("ann's recordings row %+v", row.Items)
			}
		}
	}
	// Nobody else is affected.
	if got := x.list(x.bob, "all"); len(got) == 0 {
		t.Error("bob lost his recordings")
	}
	expect(t, x.do("GET", "/api/v1/items/"+item, x.root, nil), http.StatusOK, "")
}
