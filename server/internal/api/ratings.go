package api

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/ratings"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Ratings are an item's review-site scores, each absent when unknown:
// IMDb and TMDb out of 10, the Rotten Tomatoes critic (Tomatometer) and
// audience scores as percentages.
type Ratings struct {
	IMDb       float64 `json:"imdb,omitempty"`
	RTCritic   int     `json:"rt_critic,omitempty"`
	RTAudience int     `json:"rt_audience,omitempty"`
	TMDb       float64 `json:"tmdb,omitempty"`
}

func ratingsJSON(r source.Ratings) *Ratings {
	if r.IsZero() {
		return nil
	}
	return &Ratings{IMDb: r.IMDb, RTCritic: r.RTCritic, RTAudience: r.RTAudience, TMDb: r.TMDb}
}

func (r *Ratings) source() source.Ratings {
	if r == nil {
		return source.Ratings{}
	}
	return source.Ratings{IMDb: r.IMDb, RTCritic: r.RTCritic, RTAudience: r.RTAudience, TMDb: r.TMDb}
}

// LocalTrailer is a trailer file the item's source holds: Ref plays it
// with POST /api/v1/playback (trailer: true keeps it out of watch state).
type LocalTrailer struct {
	Ref             string `json:"ref"`
	Title           string `json:"title,omitempty"`
	DurationSeconds int64  `json:"duration_seconds,omitempty"`
}

func localTrailersJSON(v visible, ts []source.Trailer) []LocalTrailer {
	var out []LocalTrailer
	for _, t := range ts {
		out = append(out, LocalTrailer{
			Ref:             source.Ref{Source: v.id, Item: t.ID}.String(),
			Title:           t.Title,
			DurationSeconds: int64(t.Duration / time.Second),
		})
	}
	return out
}

// rate adds the scores kept from MDBList to items, over those their
// sources gave; with want, titles with none kept are asked for (an item
// someone opened). Scores are a nicety: a failed read leaves the items as
// they are.
func (s *Service) rate(ctx context.Context, want bool, items ...*Item) {
	if s.ratings == nil || len(items) == 0 {
		return
	}
	keys := make([]ratings.Key, len(items))
	var ask []ratings.Key
	for i, it := range items {
		if k, ok := ratings.KeyFor(source.ItemKind(it.Kind), it.ProviderIDs); ok {
			keys[i] = k
			ask = append(ask, k)
		}
	}
	if len(ask) == 0 {
		return
	}
	got, err := s.ratings.Lookup(ctx, ask)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("ratings: lookup failed", "err", err)
		}
		return
	}
	var missing []ratings.Key
	for i, it := range items {
		if keys[i].Provider == "" {
			continue
		}
		r, ok := got[keys[i].String()]
		if !ok {
			missing = append(missing, keys[i])
			continue
		}
		it.Ratings = ratingsJSON(r.Or(it.Ratings.source()))
	}
	if want {
		s.ratings.Want(missing...)
	}
}

// rateList is rate for a list of items.
func (s *Service) rateList(ctx context.Context, items []Item) {
	ptrs := make([]*Item, len(items))
	for i := range items {
		ptrs[i] = &items[i]
	}
	s.rate(ctx, false, ptrs...)
}

// youtubeIDRe is a YouTube video ID.
var youtubeIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

// youtubeID reads the video ID from a trailer link a source gives: a
// YouTube watch, short, embed or youtu.be URL, or a bare ID (as Xtream
// providers give them). Anything else is "".
func youtubeID(raw string) string {
	raw = strings.TrimSpace(raw)
	if youtubeIDRe.MatchString(raw) {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	host = strings.TrimPrefix(host, "m.")
	var id string
	switch host {
	case "youtu.be":
		id, _, _ = strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	case "youtube.com", "youtube-nocookie.com", "music.youtube.com":
		switch {
		case u.Path == "/watch":
			id = u.Query().Get("v")
		case strings.HasPrefix(u.Path, "/embed/"), strings.HasPrefix(u.Path, "/shorts/"), strings.HasPrefix(u.Path, "/v/"):
			parts := strings.SplitN(strings.TrimPrefix(u.Path, "/"), "/", 3)
			if len(parts) >= 2 {
				id = parts[1]
			}
		}
	}
	if !youtubeIDRe.MatchString(id) {
		return ""
	}
	return id
}

// trailerURL is the item's trailer as a YouTube watch URL, or "" when the
// source names none, or names one that isn't on YouTube (Reeltinee plays web
// trailers only in YouTube's player).
func trailerURL(raw string) string {
	if id := youtubeID(raw); id != "" {
		return "https://www.youtube.com/watch?v=" + id
	}
	return ""
}
