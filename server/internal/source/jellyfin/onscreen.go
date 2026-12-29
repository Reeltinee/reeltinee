package jellyfin

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

var _ source.OnScreener = (*Source)(nil)

// Who is on screen, from the X-Ray plugin
// (https://github.com/jobinlawrance/jellyfin-xray): GET /XRay/Items/{id}
// gives the whole timeline of one media source. A server without the
// plugin answers 404, as it does for a title not analyzed yet.

// xrayDTO is the plugin's timeline. Its API may still change before 1.0,
// so what doesn't fit is left out rather than trusted.
type xrayDTO struct {
	Preview bool `json:"Preview"`
	People  []struct {
		ID   string `json:"Id"`
		Name string `json:"Name"`
		Role string `json:"Role"`
	} `json:"People"`
	Scenes []struct {
		Start  *float64 `json:"Start"` // seconds from the start of the file
		End    *float64 `json:"End"`
		People []*int   `json:"People"` // indexes into the timeline's People
	} `json:"Scenes"`
}

// maxSceneEnd is the latest second a scene may end at: longer than any
// file, and far from overflowing a Duration.
const maxSceneEnd = 7 * 24 * 60 * 60

// maxScenePeople is how many people of a scene are kept, the leading ones.
const maxScenePeople = 50

// OffersOnScreen: Emby has no X-Ray plugin.
func (s *Source) OffersOnScreen() bool { return s.c.flavor.xray }

// OnScreen reads the plugin's timeline of one version of the item. The
// plugin would give Reeltinee's API key, an admin to it, any title at all,
// so the viewer's rights are checked here first, as for the stream itself:
// PlaybackInfo as the viewer must let them play the item now, and list the
// version.
func (s *Source) OnScreen(ctx context.Context, v source.Viewer, itemID, versionID string) (source.OnScreen, error) {
	if !s.c.flavor.xray {
		return source.OnScreen{}, fmt.Errorf("%s: no X-Ray: %w", s.c.flavor.name, source.ErrNotFound)
	}
	info, id, err := s.playbackInfo(ctx, v, itemID)
	if err != nil {
		return source.OnScreen{}, err
	}
	i := slices.IndexFunc(info.MediaSources, func(m mediaSource) bool { return firstNonEmpty(m.ID, id) == versionID })
	if versionID == "" && len(info.MediaSources) == 1 {
		i = 0
	}
	if i < 0 {
		return source.OnScreen{}, fmt.Errorf("%s: no media source %q: %w", s.c.flavor.name, truncate(versionID, 64), source.ErrNotFound)
	}
	file, err := s.c.itemID(firstNonEmpty(info.MediaSources[i].ID, id))
	if err != nil {
		return source.OnScreen{}, err
	}
	var x xrayDTO
	if err := s.c.call(ctx, http.MethodGet, epXRay, v, file, nil, nil, &x); err != nil {
		return source.OnScreen{}, err
	}
	// A nicety: the photos stand without the item's tags.
	d, _ := s.item(ctx, v, itemID)
	return s.c.mapOnScreen(x, d.People), nil
}

// mapOnScreen keeps the scenes a player can use, those with a length and
// with at least one person who has a name, and the people in them: the
// plugin lists the whole cast, found or not. cast is the item's own, whose
// photo tags make a person's photo here the same URL as on the title's
// page. For an episode the plugin adds the series' regulars, whom the
// episode's cast can lack: their photo goes without a tag.
func (c *client) mapOnScreen(x xrayDTO, cast []personDTO) source.OnScreen {
	tags := map[string]string{}
	for _, p := range cast {
		if id, ok := c.flavor.id(p.ID); ok && p.PrimaryImageTag != "" {
			tags[id] = p.PrimaryImageTag
		}
	}
	out := source.OnScreen{Preview: x.Preview}
	place := map[int]int{} // in x.People to in out.People
	add := func(n int) int {
		if at, ok := place[n]; ok {
			return at
		}
		p := x.People[n]
		person := source.Person{Name: p.Name, Role: p.Role, Kind: "actor"}
		if id, ok := c.flavor.id(p.ID); ok {
			const size = "maxHeight=300&quality=80"
			if person.Image = c.imageURL(id, "Primary", tags[id], size); person.Image == "" {
				person.Image = c.base + "/Items/" + id + "/Images/Primary?" + size
			}
		}
		place[n] = len(out.People)
		out.People = append(out.People, person)
		return place[n]
	}
	for _, sc := range x.Scenes {
		if sc.Start == nil || sc.End == nil || *sc.Start < 0 || *sc.End <= *sc.Start || *sc.End > maxSceneEnd {
			continue
		}
		scene := source.Scene{Start: seconds(*sc.Start), End: seconds(*sc.End)}
		for _, p := range sc.People {
			if len(scene.People) == maxScenePeople {
				break
			}
			if p == nil {
				continue
			}
			n := *p
			if n < 0 || n >= len(x.People) || x.People[n].Name == "" {
				continue
			}
			if at := add(n); !slices.Contains(scene.People, at) {
				scene.People = append(scene.People, at)
			}
		}
		if len(scene.People) > 0 {
			out.Scenes = append(out.Scenes, scene)
		}
	}
	return out
}

func seconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }
