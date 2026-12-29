package api

import (
	"context"
	"time"

	"github.com/reeltinee/reeltinee/internal/skiptimes"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Skip markers from community databases.
//
// Where an item's source has no intro, recap, credits or preview marker
// (Jellyfin hasn't scanned it, or it is a streamed title), the server asks
// the community skip-time databases (internal/skiptimes) by the title's
// IMDb ID and runtime, and the ticket carries what they know with the
// database's name and the credit its license asks for. Players show the
// button as for the source's own markers; auto-skip stays with the
// source's own intros (autoskip.go). Players never ask the databases
// themselves. REELTINEE_COMMUNITY_SKIP_TIMES=false turns this off.

// communityWait bounds the wait for the databases' answer within a play.
// A slower answer is kept for the next play of the title.
var communityWait = 2 * time.Second

// communitySegments asks the databases about ref, by its title's IDs.
func (s *Service) communitySegments(ctx context.Context, a *access, v visible, ref source.Ref, viewer source.Viewer, detail func() source.Detail) []skiptimes.Segment {
	q, ok := s.titleQuery(ctx, a, v, ref, viewer, detail)
	if !ok || q.IMDb == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, communityWait)
	defer cancel()
	return s.skipTimes.Lookup(ctx, skiptimes.Query{IMDb: q.IMDb, Season: q.Season, Episode: q.Episode, Runtime: detail().Runtime})
}

// withCommunity adds to own the community markers of the kinds own has
// none of, cut to the duration (0 if unknown).
func withCommunity(own []Segment, community []skiptimes.Segment, duration time.Duration) []Segment {
	if len(community) == 0 {
		return own
	}
	have := map[string]bool{}
	for _, sg := range own {
		have[sg.Type] = true
	}
	var add []source.Segment
	credit := map[source.SegmentKind]string{}
	for _, c := range community {
		if have[string(c.Kind)] {
			continue
		}
		add = append(add, c.Segment)
		credit[c.Kind] = c.Credit
	}
	if len(add) == 0 {
		return own
	}
	extra := segmentsJSON(add, duration)
	for i := range extra {
		extra[i].Credit = credit[source.SegmentKind(extra[i].Type)]
		extra[i].CreditText = skiptimes.Credits[extra[i].Credit]
	}
	out := append(append([]Segment(nil), own...), extra...)
	sortSegmentsByStart(out)
	return out
}

func sortSegmentsByStart(s []Segment) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j].StartMs < s[j-1].StartMs; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
