package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Who is on screen: a source that knows (Jellyfin with the X-Ray plugin)
// is asked when a player asks, once per ticket, so a play never waits for
// it. The ticket's on_screen says whether asking makes sense. The source
// is asked as the ticket's user and for the version playing only; for a
// streamed copy, the owned version as long as it (streamedTrickplayVersion).
// Without a result the title's cast stands in.

// OnScreen is GET /api/v1/playback/{id}/on-screen: the people, and the
// scenes that name them by their place in People. Both are empty when the
// source has no result; Cast is then the title's leading actors, who may
// or may not be on screen.
type OnScreen struct {
	// Preview is a rough first result: ask again at the title's next play.
	Preview bool     `json:"preview,omitempty"`
	People  []Person `json:"people"`
	Scenes  []Scene  `json:"scenes"`
	Cast    []Person `json:"cast,omitempty"`
}

// Scene is a stretch of the item, StartMs up to but not including EndMs in
// item positions, and who is in it, leading roles first.
type Scene struct {
	StartMs int64 `json:"start_ms"`
	EndMs   int64 `json:"end_ms"`
	People  []int `json:"people"`
}

// maxOnScreenCast is how many of a title's actors stand in for a result.
const maxOnScreenCast = 12

// onScreenWait bounds asking the source; a variable for tests.
var onScreenWait = 10 * time.Second

// offersOnScreen reports whether v is a source that may know.
func offersOnScreen(v visible) bool {
	o, ok := v.src.(source.OnScreener)
	return ok && o.OffersOnScreen()
}

func (s *Service) onScreen(w http.ResponseWriter, r *http.Request) {
	t, ok := s.ownTicket(w, r)
	if !ok || !s.mediaAllowed(w, r, t) {
		return
	}
	out := OnScreen{People: []Person{}, Scenes: []Scene{}}
	o, ok := t.src.src.(source.OnScreener)
	// Another profile of the login may not be allowed the title.
	if !ok || !t.onScreen || t.profileID != currentProfile(r) {
		httpapi.JSON(w, http.StatusOK, out)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), onScreenWait)
	defer cancel()
	viewer := t.src.viewer(t.userID)
	var res source.OnScreen
	var err error
	if !t.castOnly {
		res, err = o.OnScreen(ctx, viewer, t.ref.Item, t.onScreenVersion)
	}
	var cast []source.Person
	if det, ok := t.src.src.(source.Detailer); ok && len(res.Scenes) == 0 && (err == nil || errors.Is(err, source.ErrNotFound)) {
		// Read as the viewer, now: one who lost the title gets no cast either.
		var d source.Detail
		if d, err = det.Detail(ctx, viewer, t.ref.Item); err == nil {
			cast = leadingActors(d.People)
		}
	}
	switch {
	case r.Context().Err() != nil:
		return // the caller went away
	case errors.Is(err, source.ErrNotFound), errors.Is(err, source.ErrNoAccount):
		// Not this viewer's to see, or gone: the same to a player as no result.
	case err != nil:
		s.log.Info("playback: who is on screen not read", "source", t.src.id, "item", t.ref.String(), "err", redactText(err.Error()))
		httpapi.Error(w, http.StatusBadGateway, "source_unavailable", "the source couldn't be reached; try again later")
		return
	case len(res.Scenes) > 0:
		out.Preview = res.Preview
		out.People = s.peopleJSON(t.src, res.People)
		for _, sc := range res.Scenes {
			out.Scenes = append(out.Scenes, Scene{StartMs: sc.Start.Milliseconds(), EndMs: sc.End.Milliseconds(), People: sc.People})
		}
	default:
		out.Cast = s.peopleJSON(t.src, cast)
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// leadingActors is the first maxOnScreenCast actors of ps.
func leadingActors(ps []source.Person) []source.Person {
	var out []source.Person
	for _, p := range ps {
		if p.Kind == "actor" && p.Name != "" && len(out) < maxOnScreenCast {
			out = append(out, p)
		}
	}
	return out
}
