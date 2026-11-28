package jellyfin

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"

	"github.com/reeltinee/reeltinee/internal/source"
)

var _ source.Segmenter = (*Source)(nil)

// Segments says where the item's intro, recap, preview and credits are,
// as far as the server knows: Jellyfin's media segments (10.10+, filled
// in by a segment provider such as the Intro Skipper plugin), or Emby's
// intro and credits chapter markers. An item with none, or a server too
// old to have them, has none and no error.
func (s *Source) Segments(ctx context.Context, v source.Viewer, itemID string) ([]source.Segment, error) {
	id, err := s.c.itemID(itemID)
	if err != nil {
		return nil, err
	}
	segs, err := s.c.flavor.segments(ctx, s.c, v, id)
	if errors.Is(err, source.ErrNotFound) {
		// Jellyfin before 10.10 has no /MediaSegments: a 404, as for an
		// item it doesn't know. Either way there is nothing to skip.
		return nil, nil
	}
	return segs, err
}

// segmentDTO is Jellyfin's MediaSegmentDto, in a MediaSegmentDtoQueryResult.
type segmentDTO struct {
	Type       string `json:"Type"` // MediaSegmentType: Unknown, Commercial, Preview, Recap, Outro, Intro
	StartTicks int64  `json:"StartTicks"`
	EndTicks   int64  `json:"EndTicks"`
}

// segmentKinds maps the MediaSegmentTypes a player offers to skip;
// Commercial and Unknown are left out.
var segmentKinds = map[string]source.SegmentKind{
	"Intro":   source.SegmentIntro,
	"Recap":   source.SegmentRecap,
	"Preview": source.SegmentPreview,
	"Outro":   source.SegmentCredits,
}

// jellyfinSegments reads GET /MediaSegments/{id} (Jellyfin 10.10+).
func jellyfinSegments(ctx context.Context, c *client, v source.Viewer, item string) ([]source.Segment, error) {
	var res struct {
		Items []segmentDTO `json:"Items"`
	}
	q := url.Values{"includeSegmentTypes": {"Intro", "Outro", "Recap", "Preview"}}
	if err := c.call(ctx, http.MethodGet, epSegments, v, item, q, nil, &res); err != nil {
		return nil, err
	}
	var out []source.Segment
	for _, d := range res.Items {
		k, ok := segmentKinds[d.Type]
		if !ok || d.StartTicks < 0 || d.EndTicks <= d.StartTicks {
			continue
		}
		out = append(out, source.Segment{Kind: k, Start: fromTicks(d.StartTicks), End: fromTicks(d.EndTicks)})
	}
	return out, nil
}

// chapterDTO is Emby's ChapterInfo. MarkerType is Chapter, IntroStart,
// IntroEnd or CreditsStart (Emby 4.7+).
type chapterDTO struct {
	StartPositionTicks int64  `json:"StartPositionTicks"`
	MarkerType         string `json:"MarkerType"`
}

// embySegments reads the item's chapters (GET /Users/{u}/Items/{id}
// returns them with the rest of the item) for Emby's markers: the intro
// runs from IntroStart to IntroEnd, the credits from CreditsStart to the
// end.
func embySegments(ctx context.Context, c *client, v source.Viewer, item string) ([]source.Segment, error) {
	var d struct {
		RunTimeTicks int64        `json:"RunTimeTicks"`
		Chapters     []chapterDTO `json:"Chapters"`
	}
	q := url.Values{"Fields": {"Chapters"}}
	if err := c.call(ctx, http.MethodGet, epItem, v, item, q, nil, &d); err != nil {
		return nil, err
	}
	at := func(marker string) (int64, bool) {
		i := slices.IndexFunc(d.Chapters, func(ch chapterDTO) bool { return ch.MarkerType == marker })
		if i < 0 {
			return 0, false
		}
		return d.Chapters[i].StartPositionTicks, true
	}
	var out []source.Segment
	start, ok1 := at("IntroStart")
	end, ok2 := at("IntroEnd")
	if ok1 && ok2 && start >= 0 && end > start {
		out = append(out, source.Segment{Kind: source.SegmentIntro, Start: fromTicks(start), End: fromTicks(end)})
	}
	if credits, ok := at("CreditsStart"); ok && credits > 0 && d.RunTimeTicks > credits {
		out = append(out, source.Segment{Kind: source.SegmentCredits, Start: fromTicks(credits), End: fromTicks(d.RunTimeTicks)})
	}
	return out, nil
}
