package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/lineup"
	"github.com/reeltinee/reeltinee/internal/source"
)

// settle waits for the guide manager's fetches and matching, and the
// sources' guide fetches.
func settle(e *env) {
	e.svc.gm.fetchWG.Wait()
	e.svc.gm.matchWG.Wait()
	e.svc.guides.fetchWG.Wait()
}

func xmltvAt(now time.Time) string {
	f := func(t time.Time) string { return t.UTC().Format("20060102150405 +0000") }
	return fmt.Sprintf(`<?xml version="1.0"?>
<tv>
  <channel id="SportsOne.alt"><display-name>ESPN</display-name><icon src="/logos/espn.png"/></channel>
  <channel id="FoxNewsChannel.alt"><display-name>Fox News Channel</display-name></channel>
  <programme channel="SportsOne.alt" start="%s" stop="%s"><title>Game Night</title></programme>
  <programme channel="FoxNewsChannel.alt" start="%s" stop="%s"><title>Evening Report</title></programme>
</tv>`, f(now), f(now.Add(time.Hour)), f(now), f(now.Add(time.Hour)))
}

// guideFor is the viewer guide's programs by channel title.
func viewerGuide(t *testing.T, e *env, tok string) map[string][]Programme {
	t.Helper()
	w := e.do("GET", "/api/v1/guide?from="+fmt.Sprint(time.Now().Add(-time.Hour).Unix())+"&to="+fmt.Sprint(time.Now().Add(3*time.Hour).Unix()), tok, nil)
	expect(t, w, http.StatusOK, "")
	out := map[string][]Programme{}
	for _, c := range decode[Guide](t, w).Channels {
		out[c.Channel.Title] = c.Programmes
	}
	return out
}

func TestLineupGuides(t *testing.T) {
	e, admin, ann, src := lineupEnv(t)
	ref := func(id string) string { return source.Ref{Source: src, Item: id}.String() }
	ctx := context.Background()
	now := time.Now().Truncate(time.Hour)
	fakeMu.Lock()
	fakeGuides["tv"] = []source.Programme{{EPGID: "newsline.us", Title: "Morning News", Start: now, Stop: now.Add(time.Hour)}}
	fakeMu.Unlock()
	t.Cleanup(func() { settle(e) })

	// The source's own guide is read; ESPN and Fox have nothing.
	g := viewerGuide(t, e, ann)
	settle(e)
	g = viewerGuide(t, e, ann)
	if got := progTitles(g["US| NEWSLINE HD"]); !slices.Equal(got, []string{"Morning News"}) || len(g["US| ESPN HD"]) != 0 {
		t.Fatalf("own guide %v", g)
	}

	// Add a guide by URL.
	var hits int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Write([]byte(xmltvAt(now)))
	}))
	defer up.Close()
	e.dns.set("guide.test", "127.0.0.1")
	gurl := "http://guide.test:" + port(t, up.URL) + "/guide.xml?token=secret"
	expect(t, e.do("POST", "/api/v1/admin/guide-sources", admin, map[string]any{"name": "Alt", "url": "http://localhost:1/x.xml"}), http.StatusBadRequest, "bad_request")
	w := e.do("POST", "/api/v1/admin/guide-sources", admin, map[string]any{"name": "Alt", "url": gurl, "allow_hosts": []string{"guide.test"}})
	expect(t, w, http.StatusCreated, "")
	alt := decode[GuideSource](t, w)
	if strings.Contains(alt.URL, "secret") || alt.State != "never" {
		t.Errorf("created %+v", alt)
	}
	e.svc.fetchDueGuides(ctx)
	settle(e)
	if err := e.svc.runMatch(ctx); err != nil {
		t.Fatal(err)
	}
	settle(e)

	w = e.do("GET", "/api/v1/admin/guide-sources", admin, nil)
	expect(t, w, http.StatusOK, "")
	gs := decode[GuideSourceList](t, w).Guides
	if len(gs) != 2 || gs[0].SourceID != src || gs[0].State != "ok" || gs[1].ID != alt.ID || gs[1].State != "ok" || gs[1].Channels != 2 || gs[1].Programs != 2 || gs[1].ChannelsUsed != 1 {
		t.Fatalf("guide sources %+v", gs)
	}
	own := gs[0]
	expect(t, e.do("DELETE", "/api/v1/admin/guide-sources/"+own.ID, admin, nil), http.StatusConflict, "own_guide")

	// ESPN matched by name, and its programs come from the new guide.
	g = viewerGuide(t, e, ann)
	if got := progTitles(g["US| ESPN HD"]); !slices.Equal(got, []string{"Game Night"}) {
		t.Fatalf("matched guide %v", got)
	}
	w = e.do("GET", "/api/v1/admin/channels/"+ref("3"), admin, nil)
	expect(t, w, http.StatusOK, "")
	if ch := decode[AdminChannel](t, w); ch.Guide.Method != "name" || ch.Now == nil || ch.Now.Title != "Game Night" ||
		!strings.Contains(ch.Guide.Icon, "/images/") {
		t.Errorf("admin channel %+v now %+v", ch.Guide, ch.Now)
	}

	// A dismissed suggestion stays off the list when the matcher suggests
	// it again; another guide channel for the same channel shows.
	suggest := func(ch string) {
		t.Helper()
		if _, err := e.svc.st.W.ExecContext(ctx, `INSERT INTO guide_suggestions (source_id, item_id, guide_id, channel_id, score)
			VALUES (?, ?, ?, ?, 70) ON CONFLICT (source_id, item_id) DO UPDATE SET guide_id = excluded.guide_id, channel_id = excluded.channel_id`,
			src, "2", alt.ID, ch); err != nil {
			t.Fatal(err)
		}
	}
	suggestions := func() []GuideSuggestion {
		t.Helper()
		w := e.do("GET", "/api/v1/admin/guide/suggestions", admin, nil)
		expect(t, w, http.StatusOK, "")
		return decode[GuideSuggestionList](t, w).Suggestions
	}
	before := len(suggestions())
	suggest("FoxNewsChannel.alt")
	if sug := suggestions(); len(sug) != before+1 {
		t.Fatalf("seeded suggestion missing: %+v", sug)
	}
	expect(t, e.do("POST", "/api/v1/admin/guide/suggestions/dismiss", admin, map[string]any{}), http.StatusBadRequest, "bad_request")
	expect(t, e.do("POST", "/api/v1/admin/guide/suggestions/dismiss", ann, map[string]any{"refs": []string{ref("2")}}), http.StatusForbidden, "")
	w = e.do("POST", "/api/v1/admin/guide/suggestions/dismiss", admin, map[string]any{"refs": []string{ref("2"), ref("nope")}})
	expect(t, w, http.StatusOK, "")
	if n := decode[BulkResult](t, w).Changed; n != 1 {
		t.Errorf("dismissed %d, want 1", n)
	}
	if err := e.svc.runMatch(ctx); err != nil {
		t.Fatal(err)
	}
	settle(e)
	suggest("FoxNewsChannel.alt")
	for _, x := range suggestions() {
		if x.Ref == ref("2") {
			t.Fatalf("dismissed suggestion listed again: %+v", x)
		}
	}
	w = e.do("POST", "/api/v1/admin/guide/suggestions/accept", admin, map[string]any{"refs": []string{ref("2")}})
	if n := decode[BulkResult](t, w).Changed; n != 0 {
		t.Errorf("accepted a dismissed suggestion: %d", n)
	}
	suggest("SportsOne.alt")
	if sug := suggestions(); !slices.ContainsFunc(sug, func(x GuideSuggestion) bool { return x.Ref == ref("2") && x.ChannelID == "SportsOne.alt" }) {
		t.Errorf("a different suggestion is hidden too: %+v", sug)
	}
	// Leave the matcher's own suggestions for what follows.
	for _, q := range []string{`DELETE FROM guide_suggestion_dismissals`, `DELETE FROM guide_suggestions`} {
		if _, err := e.svc.st.W.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.svc.runMatch(ctx); err != nil {
		t.Fatal(err)
	}
	settle(e)

	// Fox's similar name is a suggestion, accepted by hand.
	if sim := lineup.Similarity("fox news", "fox news channel"); sim >= matchFuzzyMin {
		w = e.do("GET", "/api/v1/admin/guide/suggestions", admin, nil)
		expect(t, w, http.StatusOK, "")
		sug := decode[GuideSuggestionList](t, w).Suggestions
		if len(sug) != 1 || sug[0].Ref != ref("2") || sug[0].ChannelID != "FoxNewsChannel.alt" {
			t.Fatalf("suggestions %+v", sug)
		}
		w = e.do("POST", "/api/v1/admin/guide/suggestions/accept", admin, map[string]any{"refs": []string{ref("2")}})
		expect(t, w, http.StatusOK, "")
		if got := progTitles(viewerGuide(t, e, ann)["US| FOX NEWS FHD"]); !slices.Equal(got, []string{"Evening Report"}) {
			t.Errorf("accepted suggestion %v", got)
		}
	}

	// Candidates for ESPN: the same name first.
	w = e.do("GET", "/api/v1/admin/channels/"+ref("3")+"/guide-candidates", admin, nil)
	expect(t, w, http.StatusOK, "")
	if c := decode[GuideCandidates](t, w).Candidates; len(c) == 0 || c[0].ChannelID != "SportsOne.alt" || !slices.Contains(c[0].Why, "same_name") || c[0].Now == nil {
		t.Errorf("candidates %+v", c)
	}
	w = e.do("GET", "/api/v1/admin/guide-sources/"+alt.ID+"/channels?q=fox", admin, nil)
	if c := decode[GuideSourceChannelList](t, w).Channels; len(c) != 1 || c[0].ChannelID != "FoxNewsChannel.alt" {
		t.Errorf("guide channels %+v", c)
	}

	// An offset moves ESPN's programs an hour later.
	expect(t, e.do("PATCH", "/api/v1/admin/channels/"+ref("3"), admin, map[string]any{"offset_min": 60}), http.StatusOK, "")
	ps := viewerGuide(t, e, ann)["US| ESPN HD"]
	if len(ps) != 1 || !ps[0].Start.Equal(now.Add(time.Hour)) {
		t.Errorf("offset %+v", ps)
	}

	// No guide, with placeholders named after the channel.
	expect(t, e.do("PATCH", "/api/v1/admin/channels/"+ref("1"), admin, map[string]any{"guide_mode": "none", "placeholder_min": 60}), http.StatusOK, "")
	ps = viewerGuide(t, e, ann)["US| NEWSLINE HD"]
	if len(ps) < 3 || !ps[0].Placeholder || ps[0].Title != "US| NEWSLINE HD" || ps[0].Stop.Sub(ps[0].Start) != time.Hour {
		t.Errorf("placeholders %+v", ps)
	}

	// Program fixes apply to every guide's titles.
	w = e.do("PUT", "/api/v1/admin/program-fixes", admin, map[string]any{"fixes": []map[string]any{
		{"enabled": true, "field": "title", "find": " Night$", "replace": " Evening", "regex": true}}})
	expect(t, w, http.StatusOK, "")
	if fx := decode[ProgramFixes](t, w); len(fx.Fixes) != 1 || len(fx.Sample) != 1 || fx.Sample[0].After != "Game Evening" {
		t.Errorf("fixes %+v", fx)
	}
	if got := progTitles(viewerGuide(t, e, ann)["US| ESPN HD"]); !slices.Equal(got, []string{"Game Evening"}) {
		t.Errorf("fixed %v", got)
	}
	expect(t, e.do("PUT", "/api/v1/admin/program-fixes", admin, map[string]any{"fixes": []map[string]any{
		{"enabled": true, "field": "title", "find": "(", "regex": true}}}), http.StatusBadRequest, "bad_pattern")

	// Health counts.
	w = e.do("GET", "/api/v1/admin/guide/health", admin, nil)
	expect(t, w, http.StatusOK, "")
	h := decode[GuideHealth](t, w)
	if h.Counts["shown"] != 3 || h.Counts["placeholder"] != 1 || len(h.Guides) != 2 {
		t.Errorf("health %+v", h.Counts)
	}

	// A failing guide shows on the health page; the last copy stays in use.
	up.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusInternalServerError) })
	expect(t, e.do("POST", "/api/v1/admin/guide-sources/"+alt.ID+"/refresh", admin, nil), http.StatusAccepted, "")
	e.svc.fetchDueGuides(ctx)
	settle(e)
	w = e.do("GET", "/api/v1/admin/guide/health", admin, nil)
	h = decode[GuideHealth](t, w)
	if len(h.Issues) == 0 || h.Issues[0].Kind != "guide_failing" || h.Issues[0].GuideID != alt.ID {
		t.Errorf("issues %+v", h.Issues)
	}
	if got := progTitles(viewerGuide(t, e, ann)["US| ESPN HD"]); len(got) != 1 {
		t.Errorf("after a failed refresh %v", got)
	}
	w = e.do("GET", "/api/v1/admin/guide-sources/"+alt.ID+"/runs", admin, nil)
	if runs := decode[GuideRunList](t, w).Runs; len(runs) != 2 || runs[0].OK || !runs[1].OK {
		t.Errorf("runs %+v", runs)
	}

	// Deleting the guide drops its programs.
	expect(t, e.do("DELETE", "/api/v1/admin/guide-sources/"+alt.ID, admin, nil), http.StatusNoContent, "")
	settle(e)
	if got := viewerGuide(t, e, ann)["US| ESPN HD"]; len(got) != 0 {
		t.Errorf("after delete %v", got)
	}
	_ = hits
}

// An extra guide reaches a private address only where its own URL points:
// its server's redirect into the LAN is refused, as a source's is.
func TestExtraGuideRedirectStaysOffLAN(t *testing.T) {
	e := newEnv(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://lan.test:8080/admin", http.StatusFound)
	}))
	defer up.Close()
	e.dns.set("guide.test", "127.0.0.1")
	e.dns.set("lan.test", "10.0.0.9")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _, err := e.svc.readXMLTV(ctx, "http://guide.test:"+port(t, up.URL)+"/guide.xml", []string{"guide.test"})
	if err == nil || !strings.Contains(err.Error(), "private address") {
		t.Fatalf("redirect into the LAN: %v", err)
	}
}
