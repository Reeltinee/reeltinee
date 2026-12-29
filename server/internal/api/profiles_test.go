//go:build unix

package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
)

// profileOf is login uid's default profile and its household.
func (e *env) profileOf(uid string) (profile, household string) {
	e.t.Helper()
	if err := e.st.R.QueryRow(`SELECT default_profile_id, household_id FROM household_logins WHERE user_id = ?`, uid).
		Scan(&profile, &household); err != nil {
		e.t.Fatal(err)
	}
	return profile, household
}

// kidsProfile adds a kids profile to household with limits.
func (e *env) kidsProfile(household, name string, limits auth.KidsLimits) string {
	e.t.Helper()
	pid := id.New()
	b, _ := json.Marshal(limits)
	e.exec(`INSERT INTO profiles (id, household_id, name, kind, kids_limits, created_at) VALUES (?, ?, ?, 'kids', ?, ?)`,
		pid, household, name, string(b), time.Now().Unix())
	return pid
}

// profileSession is an access token for a new session of login uid on
// profile.
func (e *env) profileSession(uid, profile string) string {
	e.t.Helper()
	sid, tok := id.New(), id.Token(32)
	now := time.Now().Unix()
	e.exec(`INSERT INTO sessions (id, user_id, method, created_at, last_seen_at, expires_at, last_auth_at, active_profile_id)
		VALUES (?, ?, 'password', ?, ?, ?, ?, ?)`, sid, uid, now, now, now+3600, now, profile)
	h := sha256.Sum256([]byte(tok))
	e.exec(`INSERT INTO access_tokens (hash, session_id, expires_at) VALUES (?, ?, ?)`, h[:], sid, now+3600)
	return tok
}

func TestProfilesKidsLimitsFollowTheProfile(t *testing.T) {
	e := newKidsEnv(t)
	allFilms := e.films(e.adult)
	kidFilms := e.films(e.kid) // group policy, profiles off
	if slices.Equal(allFilms, kidFilms) {
		t.Fatalf("the fixture's kid isn't limited: %v", kidFilms)
	}
	_, adultHH := e.profileOf(e.adultID)
	limits := auth.KidsLimits{MaxAge: 10, AllowUnrated: false, LiveCategories: []string{"Kids TV"}}
	mia := e.profileSession(e.adultID, e.kidsProfile(adultHH, "Mia", limits))

	e.svc.profiles = true
	// The kids profile has the limits the group gave the kid...
	if got := e.films(mia); !slices.Equal(got, kidFilms) {
		t.Errorf("kids profile films %v, want %v", got, kidFilms)
	}
	if got := e.channels(mia); !slices.Equal(got, []string{"Cartoon Channel"}) {
		t.Errorf("kids profile channels %v", got)
	}
	// ...and group kids limits no longer apply.
	if got := e.films(e.kid); !slices.Equal(got, allFilms) {
		t.Errorf("with profiles on, the group-limited login sees %v, want %v", got, allFilms)
	}
	// An admin's login on a kids profile is limited too.
	_, rootHH := e.profileOf(e.rootID)
	rootKid := e.profileSession(e.rootID, e.kidsProfile(rootHH, "Kid", limits))
	if got := e.films(rootKid); !slices.Equal(got, kidFilms) {
		t.Errorf("admin login's kids profile films %v, want %v", got, kidFilms)
	}
	if got := e.films(e.root); !slices.Equal(got, allFilms) {
		t.Errorf("admin's own profile films %v", got)
	}
}

func TestProfilesHouseholdSources(t *testing.T) {
	e := newKidsEnv(t)
	_, adultHH := e.profileOf(e.adultID)
	expect(t, e.do("GET", "/api/v1/admin/households", e.root, nil), http.StatusOK, "")
	expect(t, e.do("PUT", "/api/v1/admin/households/"+adultHH+"/sources", e.root, map[string]any{"sources": nil}), http.StatusNotFound, "profiles_off")
	e.svc.profiles = true
	w := e.do("GET", "/api/v1/admin/households", e.root, nil)
	expect(t, w, http.StatusOK, "")
	list := decode[AdminHouseholdList](t, w)
	i := slices.IndexFunc(list.Items, func(h AdminHousehold) bool { return h.ID == adultHH })
	if i < 0 || list.Items[i].Sources != nil || len(list.Items[i].Logins) != 1 || list.Items[i].Logins[0].ID != e.adultID {
		t.Fatalf("households %+v", list.Items)
	}
	expect(t, e.do("GET", "/api/v1/admin/households", e.adult, nil), http.StatusForbidden, "")
	if len(e.films(e.adult)) == 0 {
		t.Fatal("no films before narrowing")
	}
	put := func(body any) *http.Response {
		return e.do("PUT", "/api/v1/admin/households/"+adultHH+"/sources", e.root, body).Result()
	}
	if r := put(map[string]any{"sources": []string{"nope"}}); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown source: %d", r.StatusCode)
	}
	if r := put(map[string]any{"sources": []string{}}); r.StatusCode != http.StatusNoContent {
		t.Fatalf("narrow: %d", r.StatusCode)
	}
	if got := e.films(e.adult); len(got) != 0 {
		t.Errorf("narrowed to none, sees %v", got)
	}
	if got := e.films(e.tiny); len(got) == 0 {
		t.Error("another household lost its films")
	}
	if r := put(map[string]any{"sources": []string{e.src}}); r.StatusCode != http.StatusNoContent {
		t.Fatalf("narrow to one: %d", r.StatusCode)
	}
	if len(e.films(e.adult)) == 0 {
		t.Error("narrowed to the source, sees nothing")
	}
	if r := put(map[string]any{"sources": nil}); r.StatusCode != http.StatusNoContent {
		t.Fatalf("widen: %d", r.StatusCode)
	}
	expect(t, e.do("PUT", "/api/v1/admin/households/nope/sources", e.root, map[string]any{"sources": nil}), http.StatusNotFound, "")
}

func TestProfilesKidsRefusals(t *testing.T) {
	e := newKidsEnv(t)
	_, adultHH := e.profileOf(e.adultID)
	mia := e.profileSession(e.adultID, e.kidsProfile(adultHH, "Mia", auth.KidsLimits{MaxAge: 10}))
	refused := []struct{ method, path string }{
		{"POST", "/api/v1/recordings"},
		{"DELETE", "/api/v1/recordings/x"},
		{"POST", "/api/v1/recordings/x/stop"},
		{"DELETE", "/api/v1/recording-series/x"},
		{"POST", "/api/v1/diagnostics/logs"},
	}
	if keepBuilt {
		refused = append(refused, struct{ method, path string }{"POST", "/api/v1/items/" + e.bambi.String() + "/issue"},
			struct{ method, path string }{"POST", "/api/v1/items/" + e.bambi.String() + "/keep"},
			struct{ method, path string }{"POST", "/api/v1/tmdb/movie/1/keep"})
	}
	// Off: today's answers, never kids_profile.
	for _, r := range refused {
		if w := e.do(r.method, r.path, mia, map[string]any{}); w.Code == http.StatusForbidden && errCode(w) == "kids_profile" {
			t.Errorf("%s %s with profiles off: kids_profile", r.method, r.path)
		}
	}
	e.svc.profiles = true
	for _, r := range refused {
		expect(t, e.do(r.method, r.path, mia, map[string]any{}), http.StatusForbidden, "kids_profile")
	}
	// A grown-up isn't refused.
	if w := e.do("DELETE", "/api/v1/recordings/x", e.adult, nil); errCode(w) == "kids_profile" {
		t.Error("a grown-up got kids_profile")
	}
}

func TestProfilesUpstreamStateOnlyForTheDefault(t *testing.T) {
	e := newKidsEnv(t)
	adultProfile, adultHH := e.profileOf(e.adultID)
	alex := id.New()
	e.exec(`INSERT INTO profiles (id, household_id, name, created_at) VALUES (?, ?, 'Alex', ?)`, alex, adultHH, time.Now().Unix())
	e.svc.profiles = true
	ctx := context.Background()
	for _, tc := range []struct {
		profile string
		local   bool
	}{{adultProfile, false}, {alex, true}} {
		a, err := e.svc.accessForProfile(ctx, e.adultID, tc.profile, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range a.sources {
			if v.localState != tc.local {
				t.Errorf("profile %s: localState %v, want %v", tc.profile, v.localState, tc.local)
			}
		}
	}
}

func TestProfilesHouseholdRecordings(t *testing.T) {
	e := newKidsEnv(t)
	adultProfile, adultHH := e.profileOf(e.adultID)
	// A second login joins the adult's household (as a merge will).
	partner, _ := e.user("partner", false)
	e.exec(`UPDATE household_logins SET household_id = ?, default_profile_id = ? WHERE user_id = ?`, adultHH, adultProfile, partner)
	ctx := context.Background()
	view := func(profiles bool) *dvrView {
		e.svc.profiles = profiles
		a, err := e.svc.accessForProfile(ctx, e.adultID, adultProfile, false)
		if err != nil {
			t.Fatal(err)
		}
		d, err := e.svc.dvrViewFor(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	_, tinyHH := e.profileOf(e.tinyLogin())
	if d := view(false); d.mayDelete(partner, adultHH) {
		t.Error("profiles off: may delete another login's recording")
	}
	d := view(true)
	if !d.mayDelete(partner, adultHH) || !d.mayDelete(e.adultID, adultHH) || d.mayDelete(e.tinyLogin(), tinyHH) {
		t.Error("profiles on: a grown-up deletes the household's recordings and no other's")
	}
	if !d.sees(e.src, "live-kids", partner, adultHH, false) {
		t.Error("profiles on: a household recording isn't listed")
	}
	// The recording stays the household's once the login that made it is gone.
	e.exec(`INSERT INTO recordings (id, source_id, upstream_id, channel_item, user_id, household_id, shared, title, programme_start,
		programme_stop, start, stop, state, created_at) VALUES ('gone', ?, 'u-gone', 'live-kids', ?, ?, 0, 'Kept', 1, 2, 1, 2, 'recorded', 1)`,
		e.src, partner, adultHH)
	e.exec(`DELETE FROM users WHERE id = ?`, partner)
	list, err := e.svc.queryRecs(ctx, `WHERE r.id = 'gone'`)
	if err != nil || len(list) != 1 {
		t.Fatalf("recordings %v %v", list, err)
	}
	x := list[0]
	if x.UserID != "" || !d.sees(x.SourceID, x.ChannelItem, x.UserID, x.HouseholdID, x.Shared) || !d.mayDelete(x.UserID, x.HouseholdID) {
		t.Errorf("a removed login's recording isn't the household's: %+v", x)
	}
	if view(false).mayDelete(x.UserID, x.HouseholdID) {
		t.Error("profiles off: a recording with no owner may be deleted")
	}
}

// tinyLogin is the id of the login "tiny".
func (e *kidsEnv) tinyLogin() (id string) {
	e.t.Helper()
	if err := e.st.R.QueryRow(`SELECT id FROM users WHERE username = 'tiny'`).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// errCode is a JSON error answer's code.
func errCode(w *httptest.ResponseRecorder) string {
	var b httpapi.ErrorBody
	_ = json.Unmarshal(w.Body.Bytes(), &b)
	return b.Error.Code
}
