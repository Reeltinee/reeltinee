package api

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/source"
)

type recordingInfo struct {
	channels  map[catalog.ItemKey]source.Item
	positions map[source.Ref]source.Position
}

func (x recRow) channelKey(a *access) catalog.ItemKey {
	return catalog.ItemKey{SourceID: x.SourceID, ViewKey: a.sources[x.SourceID].scope.ViewKey, ItemID: x.ChannelItem}
}
func (x recRow) recordingRef() source.Ref {
	return source.Ref{Source: x.SourceID, Item: source.RecordingItem(x.UpstreamID)}
}

// Missing metadata must not hide the recording itself.
func (s *Service) recordingInfo(ctx context.Context, a *access, list []recRow) recordingInfo {
	info := s.recordingChannels(ctx, a, list)
	info.loadPositions(ctx, s, a, list)
	return info
}

func (s *Service) recordingChannels(ctx context.Context, a *access, list []recRow) recordingInfo {
	keys := map[catalog.ItemKey]bool{}
	for _, x := range list {
		if _, ok := a.sources[x.SourceID]; ok {
			keys[x.channelKey(a)] = true
		}
	}
	channels, err := s.cat.ChannelLabels(ctx, a.catalog, keys)
	if err != nil && ctx.Err() == nil {
		s.log.Warn("DVR: channel labels", "err", err)
	}
	return recordingInfo{channels: channels}
}

func (info *recordingInfo) loadPositions(ctx context.Context, s *Service, a *access, list []recRow) {
	var refs []source.Ref
	for _, x := range list {
		if watchable(x) {
			refs = append(refs, x.recordingRef())
		}
	}
	positions, err := s.watch.Positions(ctx, a.profileID, refs)
	if err != nil && ctx.Err() == nil {
		s.log.Warn("DVR: positions", "err", err)
	}
	info.positions = positions
}

// A source's pending intervals include private airings when counting slots.
// The titles and owners of those airings never enter this index.
type recordingTimes struct {
	starts, stops         []time.Time
	busyStarts, busyStops []time.Time
}

func (t *recordingTimes) prepare(limit int) {
	slices.SortFunc(t.starts, time.Time.Compare)
	slices.SortFunc(t.stops, time.Time.Compare)
	if limit <= 0 {
		return
	}
	// At the (i+limit+1)th start, the limit is exceeded until at
	// least i+1 recordings have stopped. Both arrays stay sorted.
	for i, start := range t.starts[min(limit, len(t.starts)):] {
		if end := t.stops[i]; end.After(start) {
			t.busyStarts = append(t.busyStarts, start)
			t.busyStops = append(t.busyStops, end)
		}
	}
}

// Count intervals starting before x ends, less those ending by its start.
func countDuring(starts, stops []time.Time, x recRow) int {
	return sort.Search(len(starts), func(i int) bool { return !starts[i].Before(x.Stop) }) -
		sort.Search(len(stops), func(i int) bool { return stops[i].After(x.Start) })
}

func (s *Service) homeRecordings(ctx context.Context, d *dvrView) ([]recRow, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT `+recCols+recFrom+`
 WHERE r.state IN ('completed','stopped','interrupted')
 ORDER BY r.programme_start DESC,r.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []recRow
	for len(list) < homeRow && rows.Next() {
		x, err := scanRec(rows)
		if err != nil {
			return nil, err
		}
		if d.sees(x.SourceID, x.ChannelItem, x.UserID, x.HouseholdID, x.Shared) {
			list = append(list, x)
		}
	}
	return list, rows.Err()
}
