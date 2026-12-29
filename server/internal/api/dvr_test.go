//go:build unix

package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/source/dispatcharr/dispatcharrtest"
	_ "github.com/reeltinee/reeltinee/internal/source/xtream"
)

// dvrFixture is a playback fixture with an Xtream source on a fake
// Dispatcharr whose DVR Reeltinee records with.
type dvrFixture struct {
	*fixture
	d                 *dispatcharrtest.Server
	src               string
	root, ann, bob    string
	rootID, annID     string
	news, sports      source.Ref
	now               time.Time
	earlier, onNow    time.Time
	evening, tomorrow time.Time
	game              time.Time
}

func newDVRFixture(t *testing.T, opts ...func(*dispatcharrtest.Server)) *dvrFixture {
	t.Helper()
	x := &dvrFixture{fixture: newFixture(t, 0), now: time.Now().Truncate(time.Minute)}
	x.earlier, x.onNow = x.now.Add(-2*time.Hour), x.now.Add(-30*time.Minute)
	x.evening, x.tomorrow, x.game = x.now.Add(time.Hour), x.now.Add(25*time.Hour), x.now.Add(70*time.Minute)
	x.d = dispatcharrtest.New([]dispatcharrtest.Channel{
		{ID: 7, UUID: "u-7", Name: "News", Number: 1, EPGID: "news.us"},
		{ID: 8, UUID: "u-8", Name: "Sports", Number: 2, EPGID: "sports.us"},
	}, []dispatcharrtest.Programme{
		{EPGID: "news.us", Start: x.earlier, Stop: x.earlier.Add(time.Hour), Title: "Morning"},
		{EPGID: "news.us", Start: x.onNow, Stop: x.onNow.Add(time.Hour), Title: "Now Show"},
		{EPGID: "news.us", Start: x.evening, Stop: x.evening.Add(time.Hour), Title: "Evening", Subtitle: "Part 1", Description: "The day's news."},
		{EPGID: "news.us", Start: x.tomorrow, Stop: x.tomorrow.Add(time.Hour), Title: "Evening", Subtitle: "Part 2"},
		{EPGID: "sports.us", Start: x.game, Stop: x.game.Add(time.Hour), Title: "Game"},
	})
	t.Cleanup(x.d.Close)
	for _, o := range opts {
		o(x.d)
	}
	x.rootID, x.root = x.user("root", true)
	x.annID, x.ann = x.user("ann", false)
	_, x.bob = x.user("bob", false)
	w := x.do("POST", "/api/v1/admin/sources", x.root, map[string]any{"kind": "xtream", "name": "Dispatcharr",
		"config": map[string]any{"url": x.d.URL, "username": dispatcharrtest.User, "password": dispatcharrtest.Pass,
			"dvr_api_key": dispatcharrtest.Key}, "allow_hosts": []string{"127.0.0.1"}})
	expect(t, w, http.StatusCreated, "")
	x.src = decode[Source](t, w).ID
	if body := x.do("GET", "/api/v1/admin/sources/"+x.src, x.root, nil).Body.String(); strings.Contains(body, dispatcharrtest.Key) {
		t.Fatalf("the DVR key shows: %s", body)
	}
	x.index()
	x.news, x.sports = source.Ref{Source: x.src, Item: "live:7"}, source.Ref{Source: x.src, Item: "live:8"}
	return x
}

func (x *dvrFixture) record(tok string, ch source.Ref, start time.Time, extra map[string]any) *ScheduleResult {
	x.t.Helper()
	body := map[string]any{"channel": ch.String(), "start": start.UTC().Format(time.RFC3339)}
	for k, v := range extra {
		body[k] = v
	}
	w := x.do("POST", "/api/v1/recordings", tok, body)
	if w.Code != http.StatusCreated && w.Code != http.StatusOK {
		x.t.Fatalf("record: %d %s", w.Code, w.Body.String())
	}
	out := decode[ScheduleResult](x.t, w)
	return &out
}

func (x *dvrFixture) list(tok, state string) []Recording {
	x.t.Helper()
	w := x.do("GET", "/api/v1/recordings?state="+state, tok, nil)
	expect(x.t, w, http.StatusOK, "")
	return decode[RecordingList](x.t, w).Recordings
}

func (x *dvrFixture) settings(body map[string]any) {
	x.t.Helper()
	expect(x.t, x.do("PUT", "/api/v1/admin/settings/dvr", x.root, body), http.StatusOK, "")
}

func (x *dvrFixture) sync() { x.svc.syncDVRNow(context.Background()) }

func (x *dvrFixture) guideNews(tok string) GuideChannel { return x.guideNewsFrom(tok, x.earlier) }

// guideNewsFrom is News in the guide's 24 hours from from.
func (x *dvrFixture) guideNewsFrom(tok string, from time.Time) GuideChannel {
	x.t.Helper()
	q := url.Values{"from": {strconv.FormatInt(from.Unix(), 10)}, "to": {strconv.FormatInt(from.Add(24*time.Hour).Unix(), 10)}}
	w := x.do("GET", "/api/v1/guide?"+q.Encode(), tok, nil)
	expect(x.t, w, http.StatusOK, "")
	for _, c := range decode[Guide](x.t, w).Channels {
		if c.Channel.Ref == x.news.String() {
			return c
		}
	}
	x.t.Fatalf("no News in the guide: %s", w.Body.String())
	return GuideChannel{}
}

// Recording a guide program: scheduled in Dispatcharr with the padding,
// marked in the guide, shared with the household, deleted only by its
// owner or an admin; once finished it plays, is in Home, and expires.
func TestDVRRecordAndPlay(t *testing.T) {
	x := newDVRFixture(t)
	info := decode[DVRInfo](t, x.do("GET", "/api/v1/dvr", x.ann, nil))
	if !info.Enabled || !info.CanRecord || !info.Series || info.Visibility != "shared" || info.RetentionDays != 14 ||
		info.PaddingBeforeMin != 1 || info.PaddingAfterMin != 2 {
		t.Fatalf("dvr %+v", info)
	}
	if g := x.guideNews(x.ann); !g.Recordable {
		t.Fatalf("News not recordable: %+v", g)
	}

	res := x.record(x.ann, x.news, x.evening, nil)
	r := res.Recording
	if r == nil || r.State != "scheduled" || !r.Mine || !r.CanDelete || !r.Shared || r.Title != "Evening" ||
		r.Subtitle != "Part 1" || r.ChannelName != "News" || !r.Start.Equal(x.evening.Add(-time.Minute)) ||
		!r.Stop.Equal(x.evening.Add(62*time.Minute)) || r.Item != "" || len(res.Warnings) != 0 {
		t.Fatalf("recording %+v", res)
	}
	// The household and the profile that made it (server/docs/profiles.md).
	if n := x.count(`SELECT count(*) FROM recordings WHERE id = ? AND household_id = user_id AND profile_id = user_id`, r.ID); n != 1 {
		t.Errorf("the recording has no household or profile")
	}
	ups := x.d.Recordings()
	if len(ups) != 1 || ups[0].Channel != 7 || !ups[0].Start.Equal(x.evening.Add(-time.Minute)) {
		t.Fatalf("dispatcharr %+v", ups)
	}
	// The same airing again is the same recording.
	if again := x.record(x.bob, x.news, x.evening, nil); again.Recording.ID != r.ID || len(x.d.Recordings()) != 1 {
		t.Fatalf("again %+v", again)
	}
	// The guide marks it, for everyone it is shared with.
	var mark *ProgrammeRecording
	for _, p := range x.guideNews(x.bob).Programmes {
		if p.Start.Equal(x.evening) {
			mark = p.Recording
		}
	}
	if mark == nil || mark.ID != r.ID || mark.State != "scheduled" {
		t.Fatalf("guide mark %+v", mark)
	}
	// Bob sees it but can't delete it.
	bl := x.list(x.bob, "scheduled")
	if len(bl) != 1 || bl[0].Mine || bl[0].CanDelete || bl[0].Owner == nil || bl[0].Owner.Username != "ann" {
		t.Fatalf("bob's list %+v", bl)
	}
	expect(t, x.do("DELETE", "/api/v1/recordings/"+r.ID, x.bob, nil), http.StatusForbidden, "forbidden")

	// Errors.
	for _, c := range []struct {
		ch     source.Ref
		start  time.Time
		status int
		code   string
	}{
		{x.news, x.earlier, http.StatusConflict, "programme_ended"},
		{x.news, x.evening.Add(time.Minute), http.StatusNotFound, "programme_not_found"},
		{source.Ref{Source: x.src, Item: "live:99"}, x.evening, http.StatusNotFound, ""},
	} {
		w := x.do("POST", "/api/v1/recordings", x.ann, map[string]any{"channel": c.ch.String(), "start": c.start.UTC().Format(time.RFC3339)})
		expect(t, w, c.status, c.code)
	}

	// It records, then finishes.
	x.d.SetStatus(1, "recording", 100)
	x.sync()
	if l := x.list(x.ann, "scheduled"); len(l) != 1 || l[0].State != "recording" {
		t.Fatalf("recording %+v", l)
	}
	x.d.SetStatus(1, "completed", 5000)
	x.sync()
	fin := x.list(x.ann, "finished")
	if len(fin) != 1 || fin[0].Item == "" || fin[0].Bytes != 5000 || fin[0].FinishedAt == nil || fin[0].ExpiresAt == nil ||
		fin[0].ExpiresAt.Sub(*fin[0].FinishedAt) != 14*24*time.Hour {
		t.Fatalf("finished %+v", fin)
	}
	item := fin[0].Item
	det := decode[Detail](t, x.do("GET", "/api/v1/items/"+item, x.bob, nil))
	if det.Kind != "recording" || det.Title != "Evening" || det.Parent != x.news.String() {
		t.Fatalf("detail %+v", det)
	}
	home := decode[Home](t, x.do("GET", "/api/v1/home", x.bob, nil))
	if home.Rows[2].ID != "recordings" || len(home.Rows[2].Items) != 1 || home.Rows[2].Items[0].Ref != item {
		t.Fatalf("home %+v", home.Rows[2])
	}
	ref, _ := source.ParseRef(item)
	tk := x.play(x.bob, ref, "safari")
	if tk.ID == "" {
		t.Fatalf("ticket %+v", tk)
	}
	// Made private, ann's recording is no longer bob's to watch: his play
	// ends at the recheck the settings change asks for.
	x.svc.recheck(context.Background(), true)
	if x.svc.plays.get(tk.ID) == nil {
		t.Fatal("bob's play ended while he still sees the recording")
	}
	x.settings(map[string]any{"visibility": "private"})
	x.svc.recheck(context.Background(), true)
	if x.svc.plays.get(tk.ID) != nil {
		t.Fatal("bob still plays a recording he no longer sees")
	}
	x.settings(map[string]any{"visibility": nil})

	// Fifteen days later it has expired: gone from Dispatcharr and Reeltinee.
	x.exec(`UPDATE recordings SET finished_at = ? WHERE id = ?`, time.Now().Add(-15*24*time.Hour).Unix(), r.ID)
	x.sync()
	if len(x.d.Recordings()) != 0 || len(x.list(x.ann, "all")) != 0 {
		t.Fatalf("not expired: %+v", x.d.Recordings())
	}
	expect(t, x.do("GET", "/api/v1/items/"+item, x.ann, nil), http.StatusNotFound, "")
}

// Who may record, who sees what, quotas and overlap limits follow the
// settings.
func TestDVRSettingsApply(t *testing.T) {
	x := newDVRFixture(t)

	x.settings(map[string]any{"visibility": "private"})
	r := x.record(x.ann, x.news, x.evening, nil).Recording
	if r.Shared {
		t.Fatalf("private recording shared: %+v", r)
	}
	if l := x.list(x.bob, "all"); len(l) != 0 {
		t.Fatalf("bob sees a private recording: %+v", l)
	}
	expect(t, x.do("GET", "/api/v1/recordings/"+r.ID, x.bob, nil), http.StatusNotFound, "")
	if l := x.list(x.root, "all"); len(l) != 1 || !l[0].CanDelete {
		t.Fatalf("admin's list %+v", l)
	}

	// per_recording: the recording chooses.
	x.settings(map[string]any{"visibility": "per_recording"})
	if l := x.list(x.bob, "all"); len(l) != 0 {
		t.Fatalf("per_recording kept the private choice: %+v", l)
	}

	// Admins only, then per user.
	x.settings(map[string]any{"record": "admins"})
	expect(t, x.do("POST", "/api/v1/recordings", x.bob, map[string]any{"channel": x.sports.String(),
		"start": x.game.UTC().Format(time.RFC3339)}), http.StatusForbidden, "record_forbidden")
	if info := decode[DVRInfo](t, x.do("GET", "/api/v1/dvr", x.bob, nil)); info.CanRecord {
		t.Fatalf("bob can record: %+v", info)
	}
	x.settings(map[string]any{"record": "per_user"})
	expect(t, x.do("PUT", "/api/v1/admin/dvr/users/"+x.annID, x.root, map[string]any{"may_record": true}), http.StatusNoContent, "")
	users := decode[DVRUserList](t, x.do("GET", "/api/v1/admin/dvr/users", x.root, nil))
	allowed := map[string]bool{}
	for _, u := range users.Users {
		allowed[u.Username] = u.MayRecord
	}
	if !allowed["ann"] || allowed["bob"] {
		t.Fatalf("users %+v", users)
	}

	// Overlaps: a limit of one refuses a second recording at the same time.
	x.settings(map[string]any{"max_concurrent": 1})
	expect(t, x.do("POST", "/api/v1/recordings", x.ann, map[string]any{"channel": x.sports.String(),
		"start": x.game.UTC().Format(time.RFC3339)}), http.StatusConflict, "recording_conflict")
	x.settings(map[string]any{"max_concurrent": 3})
	res := x.record(x.ann, x.sports, x.game, map[string]any{"shared": true})
	if len(res.Warnings) != 1 || res.Warnings[0].Code != "overlap" || res.Recording.Overlaps != 1 || !res.Recording.Shared {
		t.Fatalf("overlap warning %+v", res)
	}

	// Quota: ann has two scheduled now.
	x.settings(map[string]any{"quota_recordings": 2})
	expect(t, x.do("POST", "/api/v1/recordings", x.ann, map[string]any{"channel": x.news.String(),
		"start": x.tomorrow.UTC().Format(time.RFC3339)}), http.StatusConflict, "quota_exceeded")

	// Off: nothing can be recorded, and the guide offers nothing.
	x.settings(map[string]any{"enabled": false})
	expect(t, x.do("POST", "/api/v1/recordings", x.ann, map[string]any{"channel": x.news.String(),
		"start": x.tomorrow.UTC().Format(time.RFC3339)}), http.StatusConflict, "dvr_disabled")
	if g := x.guideNews(x.ann); g.Recordable {
		t.Fatal("recordable while off")
	}
	body := decode[DVRSettingsBody](t, x.do("GET", "/api/v1/admin/settings/dvr", x.root, nil))
	if body.Active || len(body.Recorders) != 1 || body.Recordings != 2 || len(body.Overridden) != 5 {
		t.Fatalf("settings body %+v", body)
	}
	// Bad values change nothing.
	expect(t, x.do("PUT", "/api/v1/admin/settings/dvr", x.root, map[string]any{"visibility": "everyone"}), http.StatusBadRequest, "")
	expect(t, x.do("PUT", "/api/v1/admin/settings/dvr", x.root, map[string]any{"nope": 1}), http.StatusBadRequest, "")
	// Reset.
	x.settings(map[string]any{"enabled": nil, "record": nil, "visibility": nil, "max_concurrent": nil, "quota_recordings": nil})
	if body := decode[DVRSettingsBody](t, x.do("GET", "/api/v1/admin/settings/dvr", x.root, nil)); len(body.Overridden) != 0 || !body.Active {
		t.Fatalf("after reset %+v", body)
	}
}

// A series rule goes to Dispatcharr, which schedules its airings; Reeltinee
// adopts them for the rule's owner, and removing the rule drops the
// upcoming ones.
func TestDVRSeries(t *testing.T) {
	x := newDVRFixture(t)
	res := x.record(x.ann, x.news, x.evening, map[string]any{"series": "all", "keep_last": 1})
	if res.Series == nil || res.Series.Title != "Evening" || res.Series.Recordings != 2 || res.Series.KeepLast != 1 {
		t.Fatalf("series %+v", res)
	}
	if r := x.d.Rules(); len(r) != 1 || r[0].Mode != "all" || r[0].ChannelID != 7 {
		t.Fatalf("rules %+v", r)
	}
	l := x.list(x.ann, "scheduled")
	if len(l) != 2 || l[0].Series != res.Series.ID || !l[0].Mine || l[0].Subtitle != "Part 1" || l[1].Subtitle != "Part 2" {
		t.Fatalf("adopted %+v", l)
	}
	// The guide marks both airings.
	marks := 0
	for _, from := range []time.Time{x.now, x.now.Add(24 * time.Hour)} {
		for _, p := range x.guideNewsFrom(x.bob, from).Programmes {
			if p.Recording != nil && p.Recording.Series == res.Series.ID && p.Start.After(from) {
				marks++
			}
		}
	}
	if marks != 2 {
		t.Fatalf("%d airings marked", marks)
	}
	if s := decode[RecordingSeriesList](t, x.do("GET", "/api/v1/recording-series", x.bob, nil)); len(s.Series) != 1 || s.Series[0].CanDelete {
		t.Fatalf("bob's series %+v", s)
	}

	// keep_last 1: of two finished episodes, the older goes; days don't apply.
	x.d.SetStatus(1, "completed", 10)
	x.d.SetStatus(2, "completed", 10)
	x.sync()
	fin := x.list(x.ann, "finished")
	if len(fin) != 1 || fin[0].Subtitle != "Part 2" || fin[0].ExpiresAt != nil {
		t.Fatalf("keep_last %+v", fin)
	}

	expect(t, x.do("DELETE", "/api/v1/recording-series/"+res.Series.ID, x.bob, nil), http.StatusForbidden, "forbidden")
	expect(t, x.do("DELETE", "/api/v1/recording-series/"+res.Series.ID, x.ann, nil), http.StatusNoContent, "")
	if len(x.d.Rules()) != 0 {
		t.Fatalf("rule left %+v", x.d.Rules())
	}
	// Series off: refused.
	x.settings(map[string]any{"series": false})
	expect(t, x.do("POST", "/api/v1/recordings", x.ann, map[string]any{"channel": x.news.String(),
		"start": x.evening.UTC().Format(time.RFC3339), "series": "new"}), http.StatusForbidden, "series_forbidden")
}

// Reeltinee follows Dispatcharr: a recording deleted there is forgotten, one
// made in Dispatcharr's own UI is left alone, a recorder that is down
// changes nothing, and comskip is asked for once.
func TestDVRSync(t *testing.T) {
	x := newDVRFixture(t)
	x.settings(map[string]any{"commercial_skip": "recorder"})
	a := x.record(x.ann, x.news, x.evening, nil).Recording
	b := x.record(x.ann, x.sports, x.game, nil).Recording
	other := x.d.Add(7, x.tomorrow, x.tomorrow.Add(time.Hour), map[string]any{"status": "scheduled"})

	x.d.SetDown(true)
	x.sync()
	if l := x.list(x.ann, "all"); len(l) != 2 {
		t.Fatalf("down: %+v", l)
	}
	expect(t, x.do("DELETE", "/api/v1/recordings/"+a.ID, x.ann, nil), http.StatusBadGateway, "source_unavailable")
	x.d.SetDown(false)

	x.d.Remove(2)
	x.d.SetStatus(1, "completed", 10)
	x.sync()
	x.sync()
	l := x.list(x.ann, "all")
	if len(l) != 1 || l[0].ID != a.ID || l[0].State != "completed" {
		t.Fatalf("after sync %+v (b %s)", l, b.ID)
	}
	if c := x.d.Comskipped(); len(c) != 1 || c[0] != 1 {
		t.Fatalf("comskip %v", c)
	}
	// Ann deletes hers; Dispatcharr's own recording stays.
	expect(t, x.do("DELETE", "/api/v1/recordings/"+a.ID, x.ann, nil), http.StatusNoContent, "")
	if ups := x.d.Recordings(); len(ups) != 1 || ups[0].ID != other {
		t.Fatalf("dispatcharr %+v", ups)
	}
	// Refusals carry Dispatcharr's reason.
	x.d.Refuse("No space left.")
	w := x.do("POST", "/api/v1/recordings", x.ann, map[string]any{"channel": x.news.String(), "start": x.tomorrow.UTC().Format(time.RFC3339)})
	expect(t, w, http.StatusConflict, "recorder_refused")
}

// Now and next marks what is recording on that channel, and only there.
func TestDVRNowMarks(t *testing.T) {
	x := newDVRFixture(t)
	evening := x.record(x.ann, x.news, x.evening, nil).Recording
	x.record(x.ann, x.sports, x.game, nil)
	now := func(ch source.Ref) NowNext {
		w := x.do("GET", "/api/v1/channels/"+ch.String()+"/now", x.ann, nil)
		expect(t, w, http.StatusOK, "")
		return decode[NowNext](t, w)
	}
	n := now(x.news)
	if !n.Recordable || n.Next == nil || n.Next.Recording == nil || n.Next.Recording.ID != evening.ID {
		t.Fatalf("news: %+v", n.Next)
	}
	if n.Now != nil && n.Now.Recording != nil {
		t.Fatalf("news now marked: %+v", n.Now.Recording)
	}
}

// A stale list syncs first; ?stored=1 answers from what is stored, so a
// player's look for a recording under way never waits on the recorder.
func TestDVRListStoredSkipsSync(t *testing.T) {
	x := newDVRFixture(t)
	a := x.record(x.ann, x.news, x.evening, nil).Recording
	x.sync()
	x.d.SetStatus(1, "completed", 10)
	x.svc.dvr.mu.Lock()
	x.svc.dvr.last = time.Time{}
	x.svc.dvr.mu.Unlock()
	if l := x.list(x.ann, "all&stored=1"); len(l) != 1 || l[0].ID != a.ID || l[0].State != "scheduled" {
		t.Fatalf("stored: %+v", l)
	}
	if l := x.list(x.ann, "all"); len(l) != 1 || l[0].State != "completed" {
		t.Fatalf("synced: %+v", l)
	}
}

// Another user's private recordings and series rules aren't named to a
// user who doesn't see them: not by an overlap warning, a conflict, or a
// duplicate series request.
func TestDVRPrivateNotDisclosed(t *testing.T) {
	x := newDVRFixture(t)
	x.settings(map[string]any{"visibility": "private"})
	ann := x.record(x.ann, x.news, x.evening, map[string]any{"series": "all"})
	if ann.Series == nil {
		t.Fatalf("no series: %+v", ann)
	}

	// The same series from bob: refused, without ann's rule.
	w := x.do("POST", "/api/v1/recordings", x.bob, map[string]any{"channel": x.news.String(),
		"start": x.evening.UTC().Format(time.RFC3339), "series": "all"})
	expect(t, w, http.StatusConflict, "series_exists")
	if b := w.Body.String(); strings.Contains(b, ann.Series.ID) || strings.Contains(b, "ann") {
		t.Errorf("bob learns of ann's rule: %s", b)
	}

	// A conflict with ann's airing at the same time: counted, not named.
	x.settings(map[string]any{"max_concurrent": 1})
	w = x.do("POST", "/api/v1/recordings", x.bob, map[string]any{"channel": x.sports.String(),
		"start": x.game.UTC().Format(time.RFC3339)})
	expect(t, w, http.StatusConflict, "recording_conflict")
	if b := w.Body.String(); strings.Contains(b, "Evening") || !strings.Contains(b, "1 private recording") {
		t.Errorf("conflict: %s", b)
	}

	// An overlap warning: likewise, and no IDs.
	x.settings(map[string]any{"max_concurrent": nil})
	res := x.record(x.bob, x.sports, x.game, nil)
	if len(res.Warnings) != 1 || len(res.Warnings[0].Recordings) != 0 ||
		strings.Contains(res.Warnings[0].Message, "Evening") || !strings.Contains(res.Warnings[0].Message, "1 private recording") {
		t.Errorf("bob's warning %+v", res.Warnings)
	}
}

// Stopping a recording in progress keeps what was recorded: only its owner
// or an admin may, only while it records, and it then plays as "stopped".
func TestDVRStopKeeps(t *testing.T) {
	x := newDVRFixture(t)
	if info := decode[DVRInfo](t, x.do("GET", "/api/v1/dvr", x.ann, nil)); !info.Stop {
		t.Fatalf("dvr doesn't offer stop: %+v", info)
	}
	r := x.record(x.ann, x.news, x.evening, nil).Recording
	// Not started yet.
	expect(t, x.do("POST", "/api/v1/recordings/"+r.ID+"/stop", x.ann, nil), http.StatusConflict, "not_recording")
	up := x.d.Recordings()[0].ID
	x.d.SetStatus(up, "recording", 4096)
	x.sync()
	expect(t, x.do("POST", "/api/v1/recordings/"+r.ID+"/stop", x.bob, nil), http.StatusForbidden, "")
	w := x.do("POST", "/api/v1/recordings/"+r.ID+"/stop", x.ann, nil)
	expect(t, w, http.StatusOK, "")
	if got := decode[Recording](t, w); got.State != "stopped" || got.Item == "" {
		t.Fatalf("after stop %+v", got)
	}
	if ups := x.d.Recordings(); len(ups) != 1 || ups[0].Props["status"] != "stopped" {
		t.Fatalf("dispatcharr after stop %+v", ups)
	}
	if !slices.Contains(x.d.Requests(), fmt.Sprintf("POST /api/channels/recordings/%d/stop/", up)) {
		t.Fatalf("no stop sent: %v", x.d.Requests())
	}
	if list := x.list(x.ann, "finished"); len(list) != 1 || list[0].ID != r.ID {
		t.Fatalf("finished %+v", list)
	}
	// Over now.
	expect(t, x.do("POST", "/api/v1/recordings/"+r.ID+"/stop", x.root, nil), http.StatusConflict, "not_recording")
}

// A series rule sent to Dispatcharr's DVR carries the tvg_id of the EPG data
// its channel is mapped to, which Dispatcharr can resolve, not the guide ID
// its Xtream output sends (the channel's number); removing it removes that.
func TestDVRSeriesNumbered(t *testing.T) {
	x := newDVRFixture(t, func(d *dispatcharrtest.Server) { d.Numbered = true })
	res := x.record(x.ann, x.news, x.evening, map[string]any{"series": "all"})
	if res.Series == nil {
		t.Fatalf("series %+v", res)
	}
	if r := x.d.Rules(); len(r) != 1 || r[0].TVGID != "news.us" || r[0].ChannelID != 7 {
		t.Fatalf("rules %+v", r)
	}
	if ups := x.d.Recordings(); len(ups) != 2 {
		t.Fatalf("the rule scheduled %d airings: %+v", len(ups), ups)
	}
	expect(t, x.do("DELETE", "/api/v1/recording-series/"+res.Series.ID, x.ann, nil), http.StatusNoContent, "")
	if len(x.d.Rules()) != 0 {
		t.Fatalf("rule left %+v", x.d.Rules())
	}
}

// TestDVRRecordingNotesItsProfile: a recording notes the profile that
// scheduled it, not its login's default, and its Ready-for-you item goes
// to that profile.
func TestDVRRecordingNotesItsProfile(t *testing.T) {
	x := newDVRFixture(t)
	x.svc.profiles = true
	var hh string
	if err := x.st.R.QueryRow(`SELECT household_id FROM household_logins WHERE user_id = ?`, x.annID).Scan(&hh); err != nil {
		t.Fatal(err)
	}
	alex := id.New()
	x.exec(`INSERT INTO profiles (id, household_id, name, created_at) VALUES (?, ?, 'Alex', ?)`, alex, hh, time.Now().Unix())
	r := x.record(x.profileSession(x.annID, alex), x.news, x.evening, nil).Recording
	if r == nil {
		t.Fatal("not scheduled")
	}
	if n := x.count(`SELECT count(*) FROM recordings WHERE id = ? AND profile_id = ?`, r.ID, alex); n != 1 {
		t.Fatal("the recording doesn't note the profile that scheduled it")
	}
	recs, err := x.svc.queryRecs(context.Background(), `WHERE r.id = ?`, r.ID)
	if err != nil || len(recs) != 1 {
		t.Fatalf("%v %v", recs, err)
	}
	x.svc.notifyRecording(context.Background(), recs[0], source.RecordingCompleted)
	if n := x.count(`SELECT count(*) FROM notifications WHERE profile_id = ? AND kind = ?`, alex, notifyRecording); n != 1 {
		t.Error("the finished recording's item didn't reach the profile that scheduled it")
	}
	if n := x.count(`SELECT count(*) FROM notifications WHERE profile_id = ?`, x.annID); n != 0 {
		t.Error("the finished recording's item went to the login's default profile")
	}
}

func TestPeakAndGuide(t *testing.T) {
	x := newDVRFixture(t)
	x.settings(map[string]any{"max_concurrent": 3})
	first := x.record(x.ann, x.news, x.evening, nil).Recording.ID
	second := x.record(x.ann, x.news, x.tomorrow, nil).Recording.ID
	middle := x.record(x.ann, x.sports, x.game, nil).Recording.ID
	x.settings(map[string]any{"max_concurrent": 2})
	ctx := t.Context()
	a, err := x.svc.accessFor(ctx, x.annID, false)
	if err != nil {
		t.Fatal(err)
	}
	d, err := x.svc.dvrViewFor(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	start := x.evening.Unix()
	x.exec("UPDATE recordings SET start=?,stop=? WHERE id=?", start, start+3600, first)
	x.exec("UPDATE recordings SET start=?,stop=? WHERE id=?", start, start+7200, middle)
	for _, triple := range []bool{false, true} {
		pivot := start + 3600
		if triple {
			pivot--
		}
		x.exec("UPDATE recordings SET start=?,stop=? WHERE id=?", pivot, start+7200, second)
		list, err := x.svc.visibleRecs(ctx, d, nil)
		if err != nil || len(list) != 3 {
			t.Fatalf("list %d: %v", len(list), err)
		}
		for _, r := range list {
			if r.ID == middle && (r.Conflict != triple || r.Overlaps != 2) {
				t.Errorf("triple=%t, conflict=%t overlaps=%d", triple, r.Conflict, r.Overlaps)
			}
		}
	}
	idx := guideIndex{"news.us": {{Title: "Long", Start: x.evening, Stop: x.evening.Add(2 * time.Hour)}, {Title: "Update", Start: x.evening.Add(time.Hour), Stop: x.evening.Add(90 * time.Minute)}}}
	for minute, want := range map[int]string{45: "Long", 75: "Update", 100: "Long"} {
		nn, ok, err := x.svc.nowNext(ctx, a, x.news, a.sources[x.src], idx, true, x.evening.Add(time.Duration(minute)*time.Minute))
		if err != nil || !ok || nn.Now == nil || nn.Now.Title != want {
			t.Errorf("at %d got %+v, want %s: %v", minute, nn.Now, want, err)
		}
	}
}

func TestRecordingHistoryBatch(t *testing.T) {
	x := newDVRFixture(t)
	ctx := t.Context()
	a, err := x.svc.accessFor(ctx, x.annID, false)
	if err != nil {
		t.Fatal(err)
	}
	d, err := x.svc.dvrViewFor(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= homeRow+2; i++ {
		start := x.now.Add(time.Duration(i) * time.Minute)
		key := strconv.Itoa(i)
		r := recRow{ID: key, UpstreamID: key, SourceID: x.src, UserID: x.annID, ChannelItem: x.news.Item, Title: key, State: source.RecordingCompleted, Start: start, Stop: start.Add(time.Hour), ProgStart: start, ProgStop: start.Add(time.Hour), CreatedAt: start}
		if i == 0 {
			r.State = source.RecordingScheduled
		}
		if err := x.svc.insertRec(ctx, r); err != nil {
			t.Fatal(err)
		}
		ref := source.Ref{Source: x.src, Item: source.RecordingItem(key)}
		if err := x.svc.watch.Put(ctx, a.profileID, ref, source.Position{At: time.Duration(i) * time.Second, Duration: time.Hour}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := x.svc.visibleRecs(ctx, d, nil)
	if err != nil || len(list) != homeRow+3 || list[0].ID != "0" {
		t.Fatalf("list %d: %v", len(list), err)
	}
	for i, r := range list[1:] {
		if r.Overlaps != 0 || r.PositionMs != int64(homeRow+2-i)*1000 || r.ChannelName != "News" {
			t.Fatalf("row %d: %d overlaps, %d ms, %q", i, r.Overlaps, r.PositionMs, r.ChannelName)
		}
	}
	row, err := x.svc.recordingsRow(ctx, a)
	if err != nil || len(row) != homeRow {
		t.Fatalf("home row %d: %v", len(row), err)
	}
	for i, r := range row {
		if r.Ref != list[i+1].Item || r.PositionMs != list[i+1].PositionMs || r.Parent != x.news.String() {
			t.Fatalf("home row %d mismatch", i)
		}
	}
}
