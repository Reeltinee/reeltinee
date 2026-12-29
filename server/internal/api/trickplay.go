package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Trickplay: the preview thumbnails a seek bar shows. A source that makes
// them (Jellyfin 10.9+) describes the sheets of the version playing in the
// ticket's trickplay, and the sheets themselves come through
// GET /api/v1/playback/{id}/trickplay/{index}.jpg, which only the ticket's
// own user may read. They are fetched as images are (serveImage: the
// source's image guard, its size limit, the cache and its headers), with
// the source's credentials, which stay on the server.

// Trickplay is a ticket's preview thumbnails: Count thumbnails of Width by
// Height pixels, one every IntervalMs from the start of the item, on
// Sheets sheets of TileWidth across and TileHeight down, in order (the
// thumbnail at time t is number floor(t / IntervalMs)). The player's own
// time 0 is start_offset_ms into the item; the thumbnails are in item time.
type Trickplay struct {
	Width      int `json:"width"`
	Height     int `json:"height"`
	TileWidth  int `json:"tile_width"`
	TileHeight int `json:"tile_height"`
	Count      int `json:"count"`
	IntervalMs int `json:"interval_ms"`
	Sheets     int `json:"sheets"`
}

func trickplayJSON(t *source.Trickplay) *Trickplay {
	if t == nil {
		return nil
	}
	return &Trickplay{Width: t.Width, Height: t.Height, TileWidth: t.TileWidth, TileHeight: t.TileHeight,
		Count: t.Count, IntervalMs: int(t.Interval.Milliseconds()), Sheets: t.Sheets()}
}

// trickplayWait bounds asking a source for an item's sheets: like
// segments, they are a nicety and ask while the item is opened and probed.
var trickplayWait = 5 * time.Second

// trickplayOf asks the item's source, in the background, for the sheets
// of each of its versions. The returned function waits for the answer and
// gives those of the version, nil for a source without trickplay, one that
// fails or is slow, or a version with none. exact refuses the fallback to
// the sheets of an item's only version listed under another ID: a
// streamed copy borrows only the sheets of the version it matched.
func (s *Service) trickplayOf(r *http.Request, v visible, ref source.Ref, viewer source.Viewer) func(version string, exact bool) *source.Trickplay {
	tp, ok := v.src.(source.Trickplayer)
	if !ok {
		return func(string, bool) *source.Trickplay { return nil }
	}
	ctx, cancel := context.WithTimeout(r.Context(), trickplayWait)
	done := make(chan map[string]source.Trickplay, 1)
	go func() {
		defer cancel()
		m, err := tp.Trickplay(ctx, viewer, ref.Item)
		if err != nil && r.Context().Err() == nil {
			s.log.Info("playback: no trickplay", "source", v.id, "item", ref.String(), "err", redactText(err.Error()))
		}
		done <- m
	}()
	return func(version string, exact bool) *source.Trickplay {
		m := <-done
		if t, ok := m[version]; ok && version != "" && t.Sheets() > 0 {
			return &t
		}
		if exact {
			return nil
		}
		// A server that names the version differently from the one
		// playing: an item with sheets for one version only (each
		// version may be listed under two spellings of its ID) uses
		// those.
		var only *source.Trickplay
		for _, t := range m {
			t := t
			if only != nil && *only != t {
				only = nil
				break
			}
			only = &t
		}
		if only != nil && only.Sheets() > 0 {
			return only
		}
		if len(m) > 0 {
			s.log.Info("playback: trickplay for other versions only", "item", ref.String(), "version", version, "versions", len(m))
		}
		return nil
	}
}

// trickplaySheet serves GET /api/v1/playback/{id}/trickplay/{name}, name
// being "{index}.jpg": one sheet of the ticket's version. Another user's
// ticket is 410 ticket_gone (ownTicket); a ticket without sheets and an
// index past the last are 404.
func (s *Service) trickplaySheet(w http.ResponseWriter, r *http.Request) {
	t, ok := s.ownTicket(w, r)
	if !ok {
		return
	}
	if !s.mediaAllowed(w, r, t) {
		return
	}
	idx, ok := strings.CutSuffix(r.PathValue("name"), ".jpg")
	index, err := strconv.Atoi(idx)
	if !ok || err != nil || index < 0 || t.trickplay == nil || index >= t.trickplay.Sheets() {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such trickplay sheet")
		return
	}
	if t.thumbs != nil {
		// A streamed copy's, which the server makes (streamed_trickplay.go).
		s.streamedSheet(w, r, t, index)
		return
	}
	tp, isTP := t.src.src.(source.Trickplayer)
	if !isTP {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such trickplay sheet")
		return
	}
	raw, hdr, err := tp.TrickplaySheet(t.ref.Item, t.trickplayVersion, t.trickplay.Width, index)
	if err != nil {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such trickplay sheet")
		return
	}
	t.touch()
	g, client := t.src.net.images()
	s.serveImage(w, r, t.userID, t.src.id, raw, g, client, hdr)
}
