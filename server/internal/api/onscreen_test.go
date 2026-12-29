//go:build unix

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/source"
)

// fakeOnScreen is fakeVersions that knows who is on screen in "single"
// (its only version); "broken" fails, the rest have no result.
type fakeOnScreen struct{ *fakeVersions }

func init() {
	source.Register("fakeonscreen", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakeonscreen", source.Shared, source.Play)
		if err != nil {
			return nil, err
		}
		return &fakeOnScreen{&fakeVersions{fake: s.(*fake)}}, nil
	})
}

func (f *fakeOnScreen) OffersOnScreen() bool { return true }

func (f *fakeOnScreen) OnScreen(_ context.Context, v source.Viewer, itemID, versionID string) (source.OnScreen, error) {
	switch {
	case itemID == "single" && versionID == "" && v.UserID != "":
		return source.OnScreen{
			Preview: true,
			People: []source.Person{{Name: "Cary Grant", Role: "Peter Joshua", Kind: "actor", Image: f.url + "/cary.jpg"},
				{Name: "Audrey Hepburn", Kind: "actor"}},
			Scenes: []source.Scene{{Start: 1500 * time.Millisecond, End: 29029 * time.Millisecond, People: []int{1, 0}}},
		}, nil
	case itemID == "broken":
		return source.OnScreen{}, source.ErrUnavailable
	}
	return source.OnScreen{}, source.ErrNotFound
}

func TestOnScreen(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	src := f.playSource(admin, "fakeonscreen", "films")
	play := func(item string) (Ticket, string) {
		t.Helper()
		tk := f.play(ann, source.Ref{Source: src, Item: item}, "chrome")
		return tk, "/api/v1/playback/" + tk.ID + "/on-screen"
	}

	tk, path := play("single")
	if !tk.OnScreen {
		t.Error("the ticket doesn't say on_screen")
	}
	w := f.do("GET", path, ann, nil)
	expect(t, w, http.StatusOK, "")
	var got OnScreen
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Preview || len(got.People) != 2 || got.People[0].Name != "Cary Grant" || got.People[0].Role != "Peter Joshua" ||
		!strings.HasPrefix(got.People[0].Image, "/api/v1/images/") || got.People[1].Image != "" {
		t.Errorf("people %+v", got.People)
	}
	if len(got.Scenes) != 1 || got.Scenes[0].StartMs != 1500 || got.Scenes[0].EndMs != 29029 || len(got.Scenes[0].People) != 2 || got.Scenes[0].People[0] != 1 {
		t.Errorf("scenes %+v", got.Scenes)
	}

	// Only the ticket's own user may ask.
	expect(t, f.do("GET", path, "", nil), http.StatusUnauthorized, "")
	expect(t, f.do("GET", path, bob, nil), http.StatusGone, "ticket_gone")

	// No result is an empty answer; a source that fails is a 502.
	const empty = `{"people":[],"scenes":[]}`
	_, path = play("plain")
	if w := f.do("GET", path, ann, nil); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != empty {
		t.Errorf("no result: %d %s", w.Code, w.Body)
	}
	_, path = play("broken")
	expect(t, f.do("GET", path, ann, nil), http.StatusBadGateway, "source_unavailable")

	// A source that never knows isn't offered, and answers empty.
	plain := f.playSource(admin, "fakeplay", "others")
	tk = f.play(ann, source.Ref{Source: plain, Item: "ep"}, "chrome")
	if tk.OnScreen {
		t.Error("fakeplay: on_screen")
	}
	if w := f.do("GET", "/api/v1/playback/"+tk.ID+"/on-screen", ann, nil); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != empty {
		t.Errorf("fakeplay: %d %s", w.Code, w.Body)
	}
}

// Through the real Jellyfin adapter: the plugin answers Reeltinee's API key
// for any title, so a viewer Jellyfin refuses the title must get nothing,
// at the start and after losing it in mid-play, and the plugin isn't asked.
func TestOnScreenJellyfinRights(t *testing.T) {
	const film, other = "a1000000000000000000000000000001", "a1000000000000000000000000000002"
	const bobJF = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	var asked atomic.Int64
	var withdrawn, replaced atomic.Bool
	jf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), `Token="`+jfKey+`"`) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		answer := func(v any) { json.NewEncoder(w).Encode(v) }
		mayOpen := r.URL.Query().Get("userId") == jfUser && !withdrawn.Load()
		file := film
		if replaced.Load() {
			file = other
		}
		files := []map[string]any{{"Id": file, "Protocol": "File", "Container": "mp4"}}
		switch p := r.URL.Path; {
		case p == "/XRay/Items/"+film, p == "/XRay/Items/"+other:
			asked.Add(1)
			w.Write([]byte(`{"Preview":false,"People":[{"Name":"Not Seen"},{"Name":"Audrey Hepburn","Role":"Regina Lampert"}],"Scenes":[{"Start":2,"End":3.5,"People":[1]}]}`))
		case p == "/UserViews", p == "/Items":
			answer(map[string]any{"Items": []any{}})
		case p == "/Items/"+film && mayOpen:
			answer(map[string]any{"Id": film, "Name": "Charade", "Type": "Movie", "MediaSources": files, "People": []map[string]any{
				{"Name": "Stanley Donen", "Type": "Director"}, {"Name": "Cary Grant", "Role": "Peter Joshua", "Type": "Actor"}}})
		case p == "/Items/"+film+"/PlaybackInfo" && mayOpen:
			answer(map[string]any{"MediaSources": files})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(jf.Close)

	f := newFixture(t, 0)
	_, root := f.user("root", true)
	annID, ann := f.user("ann", false)
	bobID, bob := f.user("bob", false)
	w := f.do("POST", "/api/v1/admin/sources", root, map[string]any{"kind": "jellyfin", "name": "Jellyfin",
		"config": map[string]any{"url": jf.URL, "api_key": jfKey}, "allow_hosts": []string{"127.0.0.1"}})
	expect(t, w, http.StatusCreated, "")
	src := decode[Source](t, w).ID
	for user, account := range map[string]string{annID: jfUser, bobID: bobJF} {
		expect(t, f.do("PUT", "/api/v1/admin/sources/"+src+"/accounts/"+user, root, map[string]any{"account_id": account}), http.StatusOK, "")
	}

	// Bob can't open the film: no ticket, so nothing to ask with.
	ref := source.Ref{Source: src, Item: film}
	expect(t, f.do("POST", "/api/v1/playback", bob, map[string]any{"item": ref.String(), "profile": "chrome"}), http.StatusNotFound, "not_found")

	tk := f.play(ann, ref, "chrome")
	path := "/api/v1/playback/" + tk.ID + "/on-screen"
	expect(t, f.do("GET", path, bob, nil), http.StatusGone, "ticket_gone")
	if n := asked.Load(); n != 0 {
		t.Fatalf("the plugin was asked %d times before anyone who may see the film", n)
	}
	w = f.do("GET", path, ann, nil)
	expect(t, w, http.StatusOK, "")
	if got := decode[OnScreen](t, w); !tk.OnScreen || len(got.People) != 1 || got.People[0].Name != "Audrey Hepburn" ||
		len(got.Scenes) != 1 || got.Scenes[0].StartMs != 2000 || got.Scenes[0].EndMs != 3500 || got.Scenes[0].People[0] != 0 {
		t.Errorf("on_screen %v, %+v", tk.OnScreen, got)
	}

	// A kids profile of Ann's login gets nothing with her play's id.
	_, household := f.profileOf(annID)
	mia := f.profileSession(annID, f.kidsProfile(household, "Mia", auth.KidsLimits{MaxAge: 6}))
	w = f.do("GET", path, mia, nil)
	expect(t, w, http.StatusOK, "")
	if got := decode[OnScreen](t, w); len(got.People) != 0 || len(got.Scenes) != 0 || got.Cast != nil || asked.Load() != 1 {
		t.Errorf("another profile: %+v, plugin asked %d times", got, asked.Load())
	}

	// Another file took the film's place: its times aren't this play's.
	replaced.Store(true)
	w = f.do("GET", path, ann, nil)
	expect(t, w, http.StatusOK, "")
	if got := decode[OnScreen](t, w); len(got.Scenes) != 0 || len(got.Cast) != 1 || got.Cast[0].Name != "Cary Grant" || asked.Load() != 1 {
		t.Errorf("after the file was replaced: %+v, plugin asked %d times", got, asked.Load())
	}
	replaced.Store(false)

	withdrawn.Store(true)
	w = f.do("GET", path, ann, nil)
	expect(t, w, http.StatusOK, "")
	if got := decode[OnScreen](t, w); len(got.People) != 0 || len(got.Scenes) != 0 || got.Cast != nil || asked.Load() != 1 {
		t.Errorf("after losing the film: %+v, plugin asked %d times", got, asked.Load())
	}
}
