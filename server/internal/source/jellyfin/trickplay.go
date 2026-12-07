package jellyfin

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

var _ source.Trickplayer = (*Source)(nil)

// minTrickplayWidth is the width of thumbnail a seek bar preview wants at
// least: the smallest size from here up is chosen, so the sheets stay
// small to fetch; a server with only smaller sizes gives its largest.
const minTrickplayWidth = 240

// trickplayDTO is Jellyfin's TrickplayInfoDto (10.9+). BaseItemDto's
// Trickplay is {mediaSourceId: {width: TrickplayInfoDto}} and is returned
// only when the request's fields include Trickplay.
type trickplayDTO struct {
	Width          int `json:"Width"`
	Height         int `json:"Height"`
	TileWidth      int `json:"TileWidth"`
	TileHeight     int `json:"TileHeight"`
	ThumbnailCount int `json:"ThumbnailCount"`
	Interval       int `json:"Interval"` // milliseconds
}

// maxTrickplaySheets bounds the sheets of one version, as a guard against
// a server whose numbers would make a player ask for a flood.
const maxTrickplaySheets = 2000

// pickTrickplay chooses the sizes a seek bar preview uses from a
// version's: the smallest width of at least minTrickplayWidth, else the
// largest below it. A size whose numbers can't be used is skipped. The
// map's key is the width as text; the DTO's own Width wins when it has one.
func pickTrickplay(sizes map[string]trickplayDTO) (source.Trickplay, bool) {
	var best source.Trickplay
	found := false
	for key, d := range sizes {
		if d.Width <= 0 {
			if w, err := strconv.Atoi(key); err == nil {
				d.Width = w
			}
		}
		t := source.Trickplay{
			Width: d.Width, Height: d.Height, TileWidth: d.TileWidth, TileHeight: d.TileHeight,
			Count: d.ThumbnailCount, Interval: time.Duration(d.Interval) * time.Millisecond,
		}
		if n := t.Sheets(); t.Width <= 0 || t.Height <= 0 || t.Interval <= 0 || n == 0 || n > maxTrickplaySheets {
			continue
		}
		switch {
		case !found:
		case best.Width >= minTrickplayWidth && t.Width < minTrickplayWidth:
			continue
		case best.Width >= minTrickplayWidth && t.Width >= minTrickplayWidth && t.Width >= best.Width:
			continue
		case best.Width < minTrickplayWidth && t.Width < minTrickplayWidth && t.Width <= best.Width:
			continue
		}
		best, found = t, true
	}
	return best, found
}

// Trickplay reads the item as the viewer with Fields=Trickplay and gives
// each version's sheets at the size pickTrickplay chooses, under
// the key Jellyfin gives and its normalized form. Emby has none.
func (s *Source) Trickplay(ctx context.Context, v source.Viewer, itemID string) (map[string]source.Trickplay, error) {
	if !s.c.flavor.trickplay {
		return nil, nil
	}
	id, err := s.c.itemID(itemID)
	if err != nil {
		return nil, err
	}
	type withTrickplay struct {
		Trickplay map[string]map[string]trickplayDTO `json:"Trickplay"`
	}
	// The item query honors fields=Trickplay; the one-item endpoint
	// (/Items/{id}) answers without it on some servers (seen on Jellyfin
	// 12.4), so it is only the fallback.
	var res struct {
		Items []withTrickplay `json:"Items"`
	}
	q := url.Values{"ids": {id}, "fields": {"Trickplay"}, "enableImages": {"false"}, "enableUserData": {"false"}}
	if err := s.c.call(ctx, http.MethodGet, epItems, v, "", q, nil, &res); err != nil {
		return nil, err
	}
	var d withTrickplay
	if len(res.Items) > 0 {
		d = res.Items[0]
	}
	if len(d.Trickplay) == 0 {
		if err := s.c.call(ctx, http.MethodGet, epItem, v, id, url.Values{"fields": {"Trickplay"}}, nil, &d); err != nil {
			return nil, err
		}
	}
	var out map[string]source.Trickplay
	for version, sizes := range d.Trickplay {
		if t, ok := pickTrickplay(sizes); ok {
			if out == nil {
				out = map[string]source.Trickplay{}
			}
			out[version] = t
			// Versions are named by the form OpenVersion takes, which
			// the server writes the same way; the normal form covers
			// a dashed one.
			if n, ok := s.c.flavor.id(version); ok {
				out[n] = t
			}
		}
	}
	return out, nil
}

// TrickplaySheet is GET /Videos/{item}/Trickplay/{width}/{index}.jpg with
// mediaSourceId; the key goes in the header, never the URL. Jellyfin
// finds the version's own item by mediaSourceId and checks the key's user
// may see it.
func (s *Source) TrickplaySheet(itemID, versionID string, width, index int) (string, http.Header, error) {
	if !s.c.flavor.trickplay {
		return "", nil, fmt.Errorf("%s: no trickplay: %w", s.c.flavor.name, source.ErrNotFound)
	}
	id, err := s.c.itemID(itemID)
	if err != nil {
		return "", nil, err
	}
	ver, ok := s.c.flavor.id(versionID)
	if !ok || width <= 0 || index < 0 {
		return "", nil, fmt.Errorf("%s: trickplay sheet: %w", s.c.flavor.name, source.ErrNotFound)
	}
	h := http.Header{}
	s.c.setAuth(h)
	u := s.c.base + "/Videos/" + id + "/Trickplay/" + strconv.Itoa(width) + "/" + strconv.Itoa(index) + ".jpg?" +
		url.Values{"mediaSourceId": {ver}}.Encode()
	return u, h, nil
}
