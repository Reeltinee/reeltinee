package jellyfin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/reeltinee/reeltinee/internal/source"
)

// EmbyKind is the Emby adapter's name in the sources table. Its settings
// are Jellyfin's: {"url": ..., "api_key": ...}.
const EmbyKind = "emby"

func init() {
	source.Register(EmbyKind, func(c source.Config) (source.Source, error) { return NewEmby(c) })
}

// NewEmby builds an Emby source from its configuration.
func NewEmby(cfg source.Config) (*Source, error) { return newSource(cfg, embyFlavor) }

// embyFlavor is Emby 4.8+. Paths and parameters are from Emby's OpenAPI
// spec (Emby.SDK, 4.8.11 and 4.10.2): every operation Reeltinee uses is there
// in both. Emby binds query parameters case-insensitively, so the
// camelCase ones the shared code sends work as they do on Jellyfin.
var embyFlavor = flavor{
	name:        EmbyKind,
	id:          embyID,
	progress:    embyProgress,
	segments:    embySegments,
	tokenHeader: "X-Emby-Token", // the API-key header Emby documents
	playSession: true,
	path: func(ep endpoint, user, item string) (string, url.Values) {
		u := "/Users/" + user
		q := url.Values{}
		switch ep {
		case epViews:
			// Marked required in the spec; channels and Live TV aren't
			// libraries Reeltinee lists.
			q.Set("IncludeExternalContent", "false")
			return u + "/Views", q
		case epItems:
			// Emby's form of Jellyfin's collapseBoxSetItems.
			q.Set("GroupItemsIntoCollections", "false")
			return u + "/Items", q
		case epItem:
			return u + "/Items/" + item, q
		case epSeasons:
			q.Set("UserId", user)
			return "/Shows/" + item + "/Seasons", q
		case epEpisodes:
			q.Set("UserId", user)
			return "/Shows/" + item + "/Episodes", q
		case epPlaybackInfo:
			// The spec puts UserId in the POST body (Open sends it there
			// too); the query copy keeps the URL scoped like the rest.
			q.Set("UserId", user)
			return "/Items/" + item + "/PlaybackInfo", q
		case epUserData:
			return u + "/Items/" + item + "/UserData", q
		case epPlayed:
			return u + "/PlayedItems/" + item, q
		case epFavorite:
			return u + "/FavoriteItems/" + item, q
		case epLocalTrailers:
			return u + "/Items/" + item + "/LocalTrailers", q
		case epStream:
			// Authorized by the key in the header; the user was checked
			// by PlaybackInfo just before.
			return "/Videos/" + item + "/stream", url.Values{}
		case epSimilar:
			// The spec's /Items/{Id}/Similar takes the user as UserId.
			q.Set("UserId", user)
			return "/Items/" + item + "/Similar", q
		case epNextUp:
			// The spec's /Shows/NextUp takes the user as UserId.
			q.Set("UserId", user)
			return "/Shows/NextUp", q
		}
		panic("emby: unknown endpoint")
	},
}

// embyID accepts Emby's numeric IDs (items and libraries, since Emby 3.6)
// as they are, and GUIDs (users) as normID does.
func embyID(id string) (string, bool) {
	if n := len(id); n > 0 && n <= 19 {
		for i := 0; i < n; i++ {
			if id[i] < '0' || id[i] > '9' {
				return "", false
			}
		}
		return id, true
	}
	return normID(id)
}

// embyProgress writes the viewer's place in an item on Emby.
//
// Played goes through POST /Users/{u}/PlayedItems/{id}, which also clears
// the resume point and counts the play. A position goes through POST
// /Users/{u}/Items/{id}/UserData, whose body is a whole UserItemDataDto:
// Played and IsFavorite aren't optional there, and Emby doesn't document
// leaving absent fields alone. So the item's user data is read first and
// sent back with only the position changed. (/Sessions/Playing/Stopped
// would record a position only for a session signed in as the user, and
// applies the server's resume thresholds; an API key has no user.)
func embyProgress(ctx context.Context, c *client, v source.Viewer, item string, played bool, at int64, idle bool, watched string) error {
	if played && watched == "" {
		return c.call(ctx, http.MethodPost, epPlayed, v, item, nil, nil, nil)
	}
	var d struct {
		UserData map[string]json.RawMessage `json:"UserData"`
	}
	if err := c.call(ctx, http.MethodGet, epItem, v, item, nil, nil, &d); err != nil {
		return err
	}
	ud := d.UserData
	if ud == nil {
		ud = map[string]json.RawMessage{}
	}
	if played {
		at = 0
		ud["Played"] = json.RawMessage("true")
	}
	t, _ := json.Marshal(at)
	ud["PlaybackPositionTicks"] = t
	// Emby's resume list is ordered by it, as Jellyfin's is
	// (jellyfinProgress); an idle write sends back the one it read.
	if !idle {
		if watched == "" {
			watched = lastPlayedNow()
		}
		now, _ := json.Marshal(watched)
		ud["LastPlayedDate"] = now
	}
	return c.call(ctx, http.MethodPost, epUserData, v, item, nil, ud, nil)
}
