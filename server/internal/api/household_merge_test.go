//go:build unix

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

// mergeEnv is an invented family with a login each: the adult, a partner
// and the kid, whose group makes theirs a kids profile. The admin, "tiny"
// and "both" are other households.
type mergeEnv struct {
	*kidsEnv
	partnerID, partner string
}

func newMergeEnv(t *testing.T) *mergeEnv {
	t.Helper()
	e := &mergeEnv{kidsEnv: newKidsEnv(t)}
	e.partnerID, e.partner = e.user("partner", false)
	return e
}

// on switches profiles on, as the first start with them does.
func (e *mergeEnv) on() {
	e.t.Helper()
	e.svc.profiles = true
	if _, err := e.svc.CopyKidsLimits(context.Background()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *mergeEnv) pin(uid string) { e.exec(`UPDATE profiles SET pin_hash = 'x' WHERE id = ?`, uid) }

// family is the request that merges it into the adult's household.
func (e *mergeEnv) family(more ...any) map[string]any {
	m := map[string]any{"household_id": e.adultID, "merge_ids": []string{e.partnerID, e.kidID}}
	for i := 0; i+1 < len(more); i += 2 {
		m[more[i].(string)] = more[i+1]
	}
	return m
}

func (e *mergeEnv) preview(body map[string]any) MergePreview {
	e.t.Helper()
	w := e.do("POST", "/api/v1/admin/households/merge/preview", e.root, body)
	expect(e.t, w, http.StatusOK, "")
	return decode[MergePreview](e.t, w)
}

func (e *mergeEnv) merge(body map[string]any, digest string) *httptest.ResponseRecorder {
	e.t.Helper()
	body["digest"] = digest
	return e.do("POST", "/api/v1/admin/households/merge", e.root, body)
}

func codes(notes []MergeNote) []string {
	out := []string{}
	for _, n := range notes {
		out = append(out, n.Code)
	}
	return out
}

// recording adds one of login uid's.
func (e *mergeEnv) recording(rid, uid string, shared bool, state string) {
	e.t.Helper()
	e.exec(`INSERT INTO recordings (id, source_id, upstream_id, channel_item, user_id, household_id, profile_id, shared, title,
		programme_start, programme_stop, start, stop, state, created_at) VALUES (?, ?, ?, 'live-kids', ?, ?, ?, ?, ?, 1, 2, 1, 2, ?, 1)`,
		rid, e.src, "up-"+rid, uid, uid, uid, shared, "Title "+rid, state)
}

// everything is each table's rows that a merge must leave alone but for
// the household they name.
func (e *mergeEnv) everything() map[string][]string {
	e.t.Helper()
	out := map[string][]string{}
	for name, q := range map[string]string{
		"history":   `SELECT profile_id || '/' || item_id || '/' || position_ms || '/' || played FROM watch_state ORDER BY 1`,
		"favorites": `SELECT profile_id || '/' || item_id FROM favorites ORDER BY 1`,
		"channels":  `SELECT profile_id || '/' || item_id || '/' || count FROM live_views ORDER BY 1`,
		"prefs":     `SELECT profile_id || '/' || value FROM user_preferences ORDER BY 1`,
		"downloads": `SELECT id || '/' || profile_id || '/' || user_id FROM downloads ORDER BY 1`,
		"notices":   `SELECT id || '/' || profile_id FROM notifications ORDER BY 1`,
		"profiles":  `SELECT id || '/' || name || '/' || kind || '/' || COALESCE(pin_hash, '') || '/' || COALESCE(kids_limits, '') FROM profiles ORDER BY 1`,
		"defaults":  `SELECT user_id || '/' || default_profile_id FROM household_logins ORDER BY 1`,
		"users":     `SELECT id || '/' || username FROM users ORDER BY id`,
		"recs":      `SELECT id || '/' || COALESCE(user_id, '') || '/' || COALESCE(profile_id, '') || '/' || state FROM recordings ORDER BY 1`,
		"rules":     `SELECT id || '/' || COALESCE(user_id, '') || '/' || COALESCE(profile_id, '') FROM recording_series ORDER BY 1`,
	} {
		rows, err := e.st.R.Query(q)
		if err != nil {
			e.t.Fatalf("%s: %v", name, err)
		}
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				e.t.Fatal(err)
			}
			out[name] = append(out[name], v)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			e.t.Fatal(err)
		}
	}
	return out
}

// TestHouseholdMerge merges the family: everyone keeps everything that is
// theirs, their recordings are the household's, and their sign-ins, and no
// one else's, end.
func TestHouseholdMerge(t *testing.T) {
	e := newMergeEnv(t)
	e.on()
	e.pin(e.adultID)
	for i, uid := range []string{e.adultID, e.partnerID, e.kidID} {
		e.exec(`INSERT INTO watch_state (profile_id, source_id, item_id, position_ms, duration_ms, played, updated_at) VALUES (?, ?, 'bambi', ?, 9000, 0, 1)`, uid, e.src, 1000+i)
		e.exec(`INSERT INTO favorites (profile_id, source_id, item_id, created_at) VALUES (?, ?, 'bambi', 1)`, uid, e.src)
		e.exec(`INSERT INTO live_views (profile_id, source_id, item_id, count, last_at) VALUES (?, ?, 'live-kids', ?, 1)`, uid, e.src, i+1)
		e.exec(`INSERT INTO user_preferences (profile_id, value) VALUES (?, '{"clock":"24"}')`, uid)
		e.exec(`INSERT INTO notifications (id, profile_id, kind, dedup, title, created_at) VALUES (?, ?, 'k', 'd', 't', 1)`, "n"+uid, uid)
		e.exec(`INSERT INTO downloads (id, profile_id, user_id, item_ref, source_id, kind, height, state, created_at, updated_at, expires_at)
			VALUES (?, ?, ?, 'r', ?, 'movie', 720, 'ready', 1, 1, 99999999999)`, "d"+uid, uid, uid, e.src)
	}
	// Each recording is seen as it was made, not by everyone.
	e.exec(`INSERT INTO settings (key, value) VALUES ('dvr', '{"visibility":"per_recording"}') ON CONFLICT (key) DO UPDATE SET value = excluded.value`)
	e.recording("mine", e.adultID, true, "recorded")
	e.recording("secret", e.partnerID, false, "recording")
	e.recording("theirs", e.rootID, false, "recorded")
	e.exec(`INSERT INTO recording_series (id, source_id, channel_item, epg_id, title, user_id, household_id, profile_id, created_at)
		VALUES ('rule', ?, 'live-kids', 'epg', 'Show', ?, ?, ?, 1)`, e.src, e.partnerID, e.partnerID, e.partnerID)
	// The partner's TV, a pairing they approved, and their phone's pushes.
	now := time.Now().Unix()
	e.exec(`INSERT INTO sessions (id, user_id, method, device_name, device_kind, created_at, last_seen_at, expires_at, last_auth_at)
		VALUES ('tv', ?, 'pairing', 'Living room', 'tv', ?, ?, ?, ?)`, e.partnerID, now, now, now+3600, now)
	e.exec(`INSERT INTO pairings (id, code_hash, secret_hash, status, user_id, created_at, expires_at) VALUES ('p1', ?, ?, 'approved', ?, ?, ?)`,
		[]byte("c"), []byte("s"), e.partnerID, now, now+600)
	for tok, uid := range map[string]string{"push-partner": e.partnerID, "push-root": e.rootID} {
		e.exec(`INSERT INTO push_devices (token, user_id, platform, sandbox, created_at, seen_at) VALUES (?, ?, 'ios', 0, 1, 1)`, tok, uid)
	}

	p := e.preview(e.family("name", "The invented family"))
	if !p.CanMerge || !p.ProfilesOn || len(p.Profiles) != 3 || len(p.Logins) != 3 || p.Household.Name != "The invented family" || p.Household.Sources != nil {
		t.Fatalf("preview %+v", p)
	}
	for _, m := range p.Profiles {
		if m.History != 1 || m.Favorites != 1 || m.FromHouseholdID != m.ID || !slices.Equal(m.LoginIDs, []string{m.ID}) {
			t.Errorf("profile %+v", m)
		}
		if kid := m.ID == e.kidID; kid != (m.Kind == "kids") || kid != (m.KidsLimits != nil) {
			t.Errorf("profile kind %+v", m)
		}
	}
	if r := p.Recordings; r.Total != 2 || r.Series != 1 || r.InProgress != 1 || len(r.Items) != 2 || len(r.Rules) != 1 || r.Rules[0].FromHouseholdID != e.partnerID {
		t.Errorf("recordings %+v", r)
	}
	if x := p.Ends; x.Sessions != 4 || x.Paired != 1 || x.Pairings != 1 || x.PushDevices != 1 || x.OwnSession {
		t.Errorf("ends %+v", x)
	}
	if c := codes(p.Warnings); !slices.Contains(c, "grown_up_without_pin") || !slices.Contains(c, "recording_in_progress") {
		t.Errorf("warnings %v", c)
	}
	before := e.everything()
	if n := e.count(`SELECT count(*) FROM households`); n != 6 {
		t.Fatalf("the preview left %d households", n)
	}

	w := e.merge(e.family("name", "The invented family"), p.Digest)
	expect(t, w, http.StatusOK, "")
	res := decode[HouseholdMergeResult](t, w)
	if res.SessionsEnded != 4 || res.SignedOut || res.Household.Name != "The invented family" || res.Household.Profiles != 3 || len(res.Household.Logins) != 3 {
		t.Errorf("result %+v", res)
	}
	after := e.everything()
	for name := range before {
		if !slices.Equal(before[name], after[name]) {
			t.Errorf("%s changed:\n%v\n%v", name, before[name], after[name])
		}
	}
	if n := e.count(`SELECT count(*) FROM households WHERE id IN (?, ?)`, e.partnerID, e.kidID); n != 0 {
		t.Errorf("%d joined households left", n)
	}
	for q, want := range map[string]int{
		`SELECT count(*) FROM profiles WHERE household_id = ?`:         3,
		`SELECT count(*) FROM household_logins WHERE household_id = ?`: 3,
		`SELECT count(*) FROM recordings WHERE household_id = ?`:       2,
		`SELECT count(*) FROM recording_series WHERE household_id = ?`: 1,
		`SELECT count(*) FROM household_merges WHERE household_id = ?`: 1,
	} {
		if n := e.count(q, e.adultID); n != want {
			t.Errorf("%s: %d, want %d", q, n, want)
		}
	}
	for _, tok := range []string{e.adult, e.partner, e.kid} {
		expect(t, e.do("GET", "/api/v1/home", tok, nil), http.StatusUnauthorized, "")
	}
	expect(t, e.do("GET", "/api/v1/home", e.tiny, nil), http.StatusOK, "")
	if e.count(`SELECT count(*) FROM pairings`) != 0 || e.count(`SELECT count(*) FROM push_devices`) != 1 {
		t.Error("a joined login's pairing or push registration is left, or another's went")
	}

	// Signed in again, the adult sees the partner's recording and an outsider doesn't.
	lists := func(tok, rid string) bool {
		return strings.Contains(e.do("GET", "/api/v1/recordings/"+rid, tok, nil).Body.String(), "Title "+rid)
	}
	list, err := e.svc.queryRecs(context.Background(), `WHERE r.id = 'secret'`)
	if err != nil || len(list) != 1 || list[0].HouseholdID != e.adultID || list[0].State != source.RecordingActive {
		t.Errorf("the recording in progress: %+v %v", list, err)
	}
	adult := e.profileSession(e.adultID, e.adultID)
	if !lists(adult, "secret") {
		t.Error("the household's recording isn't the adult's to see")
	}
	if lists(adult, "theirs") {
		t.Error("another household's private recording shows")
	}
	// The kid's limits hold on their own login and under a parent's.
	for _, uid := range []string{e.kidID, e.adultID} {
		if got := e.films(e.profileSession(uid, e.kidID)); slices.Contains(got, "Grim Film") || !slices.Contains(got, "Bambi") {
			t.Errorf("the kids profile sees %v", got)
		}
	}
	// A login that goes leaves the household standing.
	expect(t, e.do("DELETE", "/api/v1/admin/users/"+e.partnerID, e.root, nil), http.StatusNoContent, "")
	if n := e.count(`SELECT count(*) FROM profiles WHERE household_id = ?`, e.adultID); n != 3 {
		t.Errorf("%d profiles after a login went", n)
	}

	var rec mergeRecord
	var raw string
	if err := e.st.R.QueryRow(`SELECT record FROM household_merges`).Scan(&raw); err != nil || json.Unmarshal([]byte(raw), &rec) != nil {
		t.Fatalf("record %q %v", raw, err)
	}
	if len(rec.Joined) != 2 || rec.Joined[0].ID == rec.Joined[1].ID || rec.KeptWas.ID != e.adultID || rec.KeptWas.Name != "adult" {
		t.Errorf("record %+v", rec)
	}
	for _, j := range rec.Joined {
		if j.Logins[j.ID] != j.ID || !slices.Equal(j.Profiles, []string{j.ID}) || (j.ID == e.partnerID) != slices.Equal(j.Recordings, []string{"secret"}) {
			t.Errorf("joined %+v", j)
		}
	}
}

// TestHouseholdMergeOwnSession: an admin merging their own household is
// told they are signed out.
func TestHouseholdMergeOwnSession(t *testing.T) {
	e := newMergeEnv(t)
	e.on()
	body := map[string]any{"household_id": e.rootID, "merge_ids": []string{e.partnerID}}
	p := e.preview(body)
	if !p.Ends.OwnSession {
		t.Error("the preview doesn't say the admin is signed out")
	}
	w := e.merge(body, p.Digest)
	expect(t, w, http.StatusOK, "")
	if !decode[HouseholdMergeResult](t, w).SignedOut {
		t.Error("the answer doesn't say so")
	}
	expect(t, e.do("GET", "/api/v1/admin/households", e.root, nil), http.StatusUnauthorized, "")
}

// TestHouseholdMergePreviewOff: before profiles are on, the preview shows
// what group policy will give, writes nothing, and nothing merges.
func TestHouseholdMergePreviewOff(t *testing.T) {
	e := newMergeEnv(t)
	other := e.playSource(e.root, "fakeplay", "kidslib")
	e.group("one", map[string]any{"sources": []string{e.src}}, e.partnerID)
	e.pin(e.adultID)
	e.recording("hidden", e.partnerID, false, "recorded")
	dump := func() string {
		return fmt.Sprint(e.everything(), e.count(`SELECT count(*) FROM households WHERE sources IS NOT NULL`), e.count(`SELECT count(*) FROM sessions`))
	}
	was := dump()
	p := e.preview(e.family())
	if p.ProfilesOn || !p.CanMerge {
		t.Errorf("preview %+v", p)
	}
	i := slices.IndexFunc(p.Profiles, func(m MergeProfile) bool { return m.ID == e.kidID })
	if m := p.Profiles[i]; m.Kind != "kids" || m.KidsLimits == nil || m.KidsLimits.MaxAge != 10 {
		t.Errorf("the kid's profile %+v", m)
	}
	if s := p.Household.Sources; s == nil || !slices.Equal(*s, []string{e.src}) {
		t.Errorf("sources %v, want what every one may see", s)
	}
	for _, l := range p.Logins {
		lost := 1
		if l.ID == e.partnerID {
			lost = 0
		}
		if len(l.SourcesGained) != 0 || len(l.SourcesLost) != lost || lost == 1 && l.SourcesLost[0].ID != other {
			t.Errorf("%s gains %v loses %v", l.Username, l.SourcesGained, l.SourcesLost)
		}
	}
	set, err := e.svc.dvrSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := 1
	if (&dvrView{set: set}).shared(false) {
		want = 0 // everyone sees every recording already
	}
	if p.Recordings.Private != want || p.Recordings.NewlyVisible != want {
		t.Errorf("recordings %+v", p.Recordings)
	}
	if now := dump(); now != was {
		t.Errorf("the preview changed something:\n%s\n%s", was, now)
	}
	expect(t, e.merge(e.family(), p.Digest), http.StatusNotFound, "profiles_off")
	expect(t, e.do("POST", "/api/v1/admin/households/merge/preview", e.adult, e.family()), http.StatusForbidden, "")

	// Switched on, the same request is asked about again, and gives the same.
	e.on()
	q := e.preview(e.family())
	if q.Digest == p.Digest || q.Household.Sources == nil || !slices.Equal(*q.Household.Sources, *p.Household.Sources) {
		t.Errorf("on: %+v", q.Household)
	}
	expect(t, e.merge(e.family(), p.Digest), http.StatusConflict, "preview_changed")
}

func TestHouseholdMergeSources(t *testing.T) {
	e := newMergeEnv(t)
	e.on()
	e.pin(e.adultID)
	e.exec(`UPDATE households SET sources = '["gone"]' WHERE id = ?`, e.partnerID)
	e.exec(`UPDATE households SET sources = ? WHERE id = ?`, `["`+e.src+`"]`, e.kidID)
	p := e.preview(e.family())
	if p.CanMerge || !slices.Equal(codes(p.Blockers), []string{"sources_empty"}) {
		t.Fatalf("nothing in common: %v", codes(p.Blockers))
	}
	expect(t, e.merge(e.family(), p.Digest), http.StatusConflict, "merge_blocked")
	for _, tc := range []struct {
		sources any
		want    string
	}{{"all", ""}, {[]string{e.src}, `["` + e.src + `"]`}, {[]string{}, `[]`}} {
		p := e.preview(e.family("sources", tc.sources))
		if got, _ := sourcesJSON(p.Household.Sources).(string); !p.CanMerge || got != tc.want {
			t.Errorf("%v: %v %q", tc.sources, codes(p.Blockers), got)
		}
	}
	p = e.preview(e.family("sources", "all"))
	expect(t, e.merge(e.family("sources", []string{e.src}), p.Digest), http.StatusConflict, "preview_changed")
	expect(t, e.merge(e.family("sources", []string{e.src}), e.preview(e.family("sources", []string{e.src})).Digest), http.StatusOK, "")
	if v := e.householdSources(e.partnerID); v != `["`+e.src+`"]` {
		t.Errorf("stored sources %s", v)
	}
}

// TestHouseholdMergeAdminsKids: a kids profile on an admin's login is held
// to the household's sources, though the admin isn't, and the preview names
// it when a merge changes them.
func TestHouseholdMergeAdminsKids(t *testing.T) {
	e := newMergeEnv(t)
	e.on()
	e.pin(e.rootID)
	mia := e.kidsProfile(e.rootID, "Mia", auth.KidsLimits{MaxAge: 18, AllowUnrated: true})
	if got := e.films(e.profileSession(e.rootID, mia)); len(got) == 0 {
		t.Fatal("no films before")
	}
	e.exec(`UPDATE households SET sources = '["gone"]' WHERE id = ?`, e.partnerID)
	body := map[string]any{"household_id": e.rootID, "merge_ids": []string{e.partnerID}, "sources": []string{}}
	p := e.preview(body)
	i := slices.IndexFunc(p.Warnings, func(n MergeNote) bool { return n.Code == "sources_change" })
	if i < 0 || !slices.Equal(p.Warnings[i].ProfileIDs, []string{mia}) || len(p.Warnings[i].LoginIDs) != 0 {
		t.Errorf("warnings %+v", p.Warnings)
	}
	expect(t, e.merge(body, p.Digest), http.StatusOK, "")
	if got := e.films(e.profileSession(e.rootID, mia)); len(got) != 0 {
		t.Errorf("the admin's kids profile sees %v", got)
	}
	if got := e.films(e.profileSession(e.rootID, e.rootID)); len(got) == 0 {
		t.Error("the admin sees nothing")
	}
}

func TestHouseholdMergeRefusals(t *testing.T) {
	e := newMergeEnv(t)
	e.on()
	const path = "/api/v1/admin/households/merge/preview"
	for name, body := range map[string]map[string]any{
		"none joining":   {"household_id": e.adultID, "merge_ids": []string{}},
		"itself":         {"household_id": e.adultID, "merge_ids": []string{e.adultID}},
		"twice":          {"household_id": e.adultID, "merge_ids": []string{e.kidID, e.kidID}},
		"unknown source": e.family("sources", []string{"nope"}),
		"bad sources":    e.family("sources", "some"),
	} {
		if w := e.do("POST", path, e.root, body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	expect(t, e.do("POST", path, e.root, map[string]any{"household_id": e.adultID, "merge_ids": []string{"nope"}}), http.StatusNotFound, "not_found")
	expect(t, e.do("POST", "/api/v1/admin/households/merge", e.root, e.family()), http.StatusBadRequest, "bad_request")

	// A kids profile and no grown-up with a PIN; then a PIN, set after the
	// preview; then no grown-up at all; then too many.
	p := e.preview(e.family())
	if p.CanMerge || !slices.Equal(codes(p.Blockers), []string{"grown_up_pin_needed"}) {
		t.Errorf("no PIN: %v", codes(p.Blockers))
	}
	e.pin(e.partnerID)
	expect(t, e.merge(e.family(), p.Digest), http.StatusConflict, "preview_changed")
	kids := map[string]any{"household_id": e.kidID, "merge_ids": []string{e.tinyLogin()}}
	if p := e.preview(kids); !slices.Equal(codes(p.Blockers), []string{"grown_up_needed"}) {
		t.Errorf("only kids: %v", codes(p.Blockers))
	}
	for i := range auth.MaxProfilesPerHousehold - 2 {
		e.kidsProfile(e.partnerID, fmt.Sprint("K", i), auth.KidsLimits{})
	}
	if p := e.preview(e.family()); !slices.Equal(codes(p.Blockers), []string{"profile_limit"}) {
		t.Errorf("13 profiles: %v", codes(p.Blockers))
	}
	if n := e.count(`SELECT count(*) FROM households`); n != 6 {
		t.Errorf("%d households after refusals", n)
	}
}

// TestHouseholdMergeStalePreview: anything the preview showed that the
// admin would decide on differently makes them look again.
func TestHouseholdMergeStalePreview(t *testing.T) {
	e := newMergeEnv(t)
	e.on()
	e.pin(e.adultID)
	perUser := e.playSource(e.root, "fakeplayuser", "stalelib")
	e.exec(`UPDATE households SET sources = ? WHERE id = ?`, `["`+e.src+`"]`, e.kidID)
	e.recording("r1", e.partnerID, true, "recorded")
	e.exec(`INSERT INTO recording_series (id, source_id, channel_item, epg_id, title, user_id, household_id, profile_id, created_at)
		VALUES ('rule', ?, 'live-kids', 'epg', 'Show', ?, ?, ?, 1)`, e.src, e.partnerID, e.partnerID, e.partnerID)
	was := e.preview(e.family())
	if again := e.preview(e.family()); again.Digest != was.Digest {
		t.Fatal("two previews of the same thing differ")
	}
	for _, step := range []struct {
		name string
		do   func()
	}{
		{"an account mapped on a source the login loses", func() {
			expect(t, e.do("PUT", "/api/v1/admin/sources/"+perUser+"/accounts/"+e.partnerID, e.root, map[string]any{"account_id": "jf-ann"}), http.StatusOK, "")
		}},
		{"a login's display name", func() { e.exec(`UPDATE users SET display_name = 'Someone else' WHERE id = ?`, e.partnerID) }},
		{"a recording's title", func() { e.exec(`UPDATE recordings SET title = 'Other' WHERE id = 'r1'`) }},
		{"a rule's title", func() { e.exec(`UPDATE recording_series SET title = 'Other' WHERE id = 'rule'`) }},
		{"who sees recordings", func() {
			e.exec(`INSERT INTO settings (key, value) VALUES ('dvr', '{"visibility":"private"}') ON CONFLICT (key) DO UPDATE SET value = excluded.value`)
		}},
	} {
		step.do()
		expect(t, e.merge(e.family(), was.Digest), http.StatusConflict, "preview_changed")
		now := e.preview(e.family())
		if now.Digest == was.Digest {
			t.Errorf("%s: the digest didn't change", step.name)
		}
		was = now
	}
	expect(t, e.merge(e.family(), was.Digest), http.StatusOK, "")
}

// TestHouseholdMergeHoldsProfiles: a profile being added on another server
// is either in the merge or refused, never deleted with the household it
// was added to.
func TestHouseholdMergeHoldsProfiles(t *testing.T) {
	if !storetest.Postgres() {
		t.Skip("needs " + storetest.Env)
	}
	e := newMergeEnv(t)
	e.on()
	e.pin(e.adultID)
	p := e.preview(e.family())
	tx, err := e.st.W.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO profiles (id, household_id, name) VALUES ('late', ?, 'Late')`, e.partnerID); err != nil {
		t.Fatal(err)
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- e.merge(e.family(), p.Digest) }()
	select {
	case w := <-done:
		t.Fatalf("the merge didn't wait: %d %s", w.Code, w.Body)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	expect(t, <-done, http.StatusConflict, "preview_changed")
	if n := e.count(`SELECT count(*) FROM profiles WHERE id = 'late'`); n != 1 {
		t.Error("the new profile is gone")
	}
}

// TestProfilesSameFilm: two profiles on one login keep their own position,
// favorites and subtitle choice on the same film of a source that keeps
// such things itself, and only the login's default writes to it.
func TestProfilesSameFilm(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	annID, _ := f.user("ann", false)
	const lib = "samefilm"
	src := f.playSource(admin, "fakeplayuser", lib)
	expect(t, f.do("PUT", "/api/v1/admin/sources/"+src+"/accounts/"+annID, admin, map[string]any{"account_id": "jf-ann"}), http.StatusOK, "")
	f.svc.profiles = true
	f.exec(`INSERT INTO profiles (id, household_id, name) VALUES ('sam', ?, 'Sam')`, annID)
	ann, sam := f.profileSession(annID, annID), f.profileSession(annID, "sam")
	film := source.Ref{Source: src, Item: "m1"}
	ctx := context.Background()
	stop := func(tok string, ms int64) {
		t.Helper()
		tk := f.play(tok, film, "chrome")
		expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, tok, map[string]any{"position_ms": ms}), http.StatusNoContent, "")
	}
	upstream := func() (last time.Duration, n int, favs []string) {
		r := reports(lib)
		if len(r) > 0 {
			last = r[len(r)-1].At
		}
		fakeMu.Lock()
		defer fakeMu.Unlock()
		return last, len(r), slices.Clone(fakeFavs[lib+"/jf-ann"])
	}
	stop(ann, 20000)
	at, n, _ := upstream()
	if at != 20*time.Second {
		t.Fatalf("ann's position at the source %v", at)
	}
	stop(sam, 50000)
	expect(t, f.do("PUT", "/api/v1/items/"+film.String()+"/favorite", sam, nil), http.StatusNoContent, "")
	if at, m, favs := upstream(); at != 20*time.Second || m != n || len(favs) != 0 {
		t.Errorf("Sam wrote to Ann's account: %v, %d reports for %d, favorites %v", at, m, n, favs)
	}
	if p, err := f.svc.watch.Get(ctx, "sam", film); err != nil || p.At != 50*time.Second {
		t.Errorf("Sam's position %+v %v", p, err)
	}
	if favs, _ := f.svc.watch.Favorites(ctx, "sam"); len(favs) != 1 {
		t.Errorf("Sam's favorites %v", favs)
	}
	if p, _ := f.svc.watch.Get(ctx, annID, film); p.At != 0 {
		t.Errorf("Ann's position is in Reeltinee too: %+v", p)
	}
	for tok, lang := range map[string]string{ann: "en", sam: "es"} {
		expect(t, f.do("PATCH", "/api/v1/me/preferences", tok, map[string]any{"subtitles": "on", "subtitle_language": lang}), http.StatusOK, "")
	}
	for tok, lang := range map[string]string{ann: "en", sam: "es"} {
		if got := decode[Preferences](t, f.do("GET", "/api/v1/me/preferences", tok, nil)).SubtitleLanguage; got != lang {
			t.Errorf("subtitle language %q, want %q", got, lang)
		}
	}
}
