package xtream

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Open implements source.Player, building the play URL for a channel, movie
// or series episode from its item ID.
func (x *Xtream) Open(_ context.Context, _ source.Viewer, itemID string) (source.Stream, error) {
	switch {
	case strings.HasPrefix(itemID, "live:"):
		id, ok := channelID(itemID)
		if !ok {
			return source.Stream{}, fmt.Errorf("%w: %s", source.ErrNotFound, shortID(itemID))
		}
		return x.stream("live", id, x.liveExt, true), nil
	case strings.HasPrefix(itemID, "movie:"):
		id, ext, ok := movieParts(itemID)
		if !ok {
			return source.Stream{}, fmt.Errorf("%w: %s", source.ErrNotFound, shortID(itemID))
		}
		return x.stream("movie", id, ext, false), nil
	case strings.HasPrefix(itemID, "episode:"):
		id, ext, ok := episodeParts(itemID)
		if !ok {
			return source.Stream{}, fmt.Errorf("%w: %s", source.ErrNotFound, shortID(itemID))
		}
		return x.stream("series", id, ext, false), nil
	case strings.HasPrefix(itemID, "series:"), strings.HasPrefix(itemID, "season:"):
		return source.Stream{}, fmt.Errorf("%w: series and seasons are listed, not played directly", source.ErrNotFound)
	default:
		return source.Stream{}, fmt.Errorf("%w: %s", source.ErrNotFound, shortID(itemID))
	}
}

// OpenCatchup implements source.CatchupPlayer, building a timeshift URL for
// a past program on a channel. The start time is formatted in the upstream
// server's time zone (archives are addressed in that zone).
func (x *Xtream) OpenCatchup(ctx context.Context, _ source.Viewer, itemID string, start time.Time, length time.Duration) (source.Stream, error) {
	id, ok := channelID(itemID)
	if !ok {
		return source.Stream{}, fmt.Errorf("%w: %s", source.ErrNotFound, shortID(itemID))
	}
	if !canPlay(x.archiveDaysFor(ctx, id), start, time.Now()) {
		return source.Stream{}, fmt.Errorf("%w: program not in the channel archive", source.ErrNotFound)
	}
	tz := x.serverTimezone(ctx)
	minutes := catchupMinutes(length)
	u := x.timeshiftURL(id, start, minutes, tz)
	return x.withUA(source.Stream{URL: u, Container: "ts", Duration: min(length, time.Duration(minutes)*time.Minute),
		Live: false, DirectOK: false}), nil
}

// stream builds a play URL for one item. Credentials are URL-encoded path
// segments, so the stream stays on the server (DirectOK false).
func (x *Xtream) stream(kind, id, ext string, live bool) source.Stream {
	if ext == "" {
		ext = defaultExt
	}
	u := x.base + "/" + kind + "/" + url.PathEscape(x.user) + "/" + url.PathEscape(x.pass) + "/" + id + "." + ext
	return x.withUA(source.Stream{
		URL:       u,
		Container: container(ext),
		Live:      live,
		DirectOK:  false,
	})
}

// timeshiftURL builds an archive URL whose start is expressed in tz.
func (x *Xtream) timeshiftURL(id string, start time.Time, minutes int, tz *time.Location) string {
	stamp := start.In(tz).Format("2006-01-02:15-04")
	return x.base + "/timeshift/" + url.PathEscape(x.user) + "/" + url.PathEscape(x.pass) + "/" +
		strconv.Itoa(minutes) + "/" + stamp + "/" + id + ".ts"
}

// withUA sets the User-Agent header when one is configured.
func (x *Xtream) withUA(s source.Stream) source.Stream {
	if x.ua != "" {
		s.Header = http.Header{"User-Agent": {x.ua}}
	}
	return s
}

// container maps a container extension to the format name a Stream carries.
func container(ext string) string {
	switch ext {
	case "m3u8", "hls":
		return "hls"
	default:
		return ext
	}
}
