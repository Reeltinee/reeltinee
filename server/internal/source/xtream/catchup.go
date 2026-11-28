package xtream

import (
	"context"
	"encoding/json"
	"math"
	"time"

	// Embed the IANA time-zone database: the distroless runtime image ships
	// no system zoneinfo, so time.LoadLocation needs this to resolve names.
	_ "time/tzdata"
)

const (
	// maxArchiveDays caps how many days of archive an upstream may report,
	// matching the old client.
	maxArchiveDays = 14
	// tzCacheTTL is how long the upstream time zone is cached.
	tzCacheTTL = 6 * time.Hour
	// maxCatchupMinutes caps an archive request.
	maxCatchupMinutes = 12 * 60
)

// archiveDays reports the days of archive a live channel keeps (0 = none).
// Xtream flags archives with tv_archive=1 and their length in days with
// tv_archive_duration.
func archiveDays(tvArchive, tvArchiveDuration jsonNumber) int {
	if tvArchive.Int() != 1 {
		return 0
	}
	days := tvArchiveDuration.Int()
	if days < 0 {
		return 0
	}
	if days > maxArchiveDays {
		return maxArchiveDays
	}
	return days
}

// canPlay reports whether a program starting at start is still within the
// channel's archive at now.
func canPlay(days int, start, now time.Time) bool {
	if days <= 0 {
		return false
	}
	window := now.AddDate(0, 0, -days)
	return start.Compare(window) >= 0 && start.Before(now)
}

// catchupMinutes rounds a program length up to whole minutes, clamped to
// [1, maxCatchupMinutes].
func catchupMinutes(length time.Duration) int {
	minutes := int(math.Ceil(length.Minutes()))
	if minutes < 1 {
		minutes = 1
	}
	if minutes > maxCatchupMinutes {
		minutes = maxCatchupMinutes
	}
	return minutes
}

// cacheLiveArchives refreshes the per-channel archive map from a full
// get_live_streams response.
func (x *Xtream) cacheLiveArchives(streams []liveStream) {
	x.liveMu.Lock()
	x.live = make(map[string]int, len(streams))
	for _, s := range streams {
		if id := s.StreamID.String(); id != "" {
			x.live[id] = archiveDays(s.TvArchive, s.TvArchiveDuration)
		}
	}
	x.liveMu.Unlock()
}

// archiveDaysFor returns the cached archive length for a channel, fetching
// get_live_streams once if the channel was not seen during List.
func (x *Xtream) archiveDaysFor(ctx context.Context, id string) int {
	x.liveMu.RLock()
	days, ok := x.live[id]
	x.liveMu.RUnlock()
	if ok {
		return days
	}
	var streams []liveStream
	if err := x.api(ctx, "get_live_streams", nil, &streams); err != nil {
		return 0
	}
	x.liveMu.Lock()
	if x.live == nil {
		x.live = make(map[string]int, len(streams))
	}
	for _, s := range streams {
		if sid := s.StreamID.String(); sid != "" {
			x.live[sid] = archiveDays(s.TvArchive, s.TvArchiveDuration)
		}
	}
	days, ok = x.live[id]
	x.liveMu.Unlock()
	if !ok {
		return 0
	}
	return days
}

// serverTimezone returns the upstream server's time zone, cached for
// tzCacheTTL. Unknown or missing names fall back to UTC and are cached;
// transient fetch failures also use UTC but are not cached.
func (x *Xtream) serverTimezone(ctx context.Context) *time.Location {
	now := time.Now()
	x.tzMu.Lock()
	if x.tzLoc != nil && now.Sub(x.tzAt) < tzCacheTTL {
		loc := x.tzLoc
		x.tzMu.Unlock()
		return loc
	}
	x.tzMu.Unlock()

	name, err := x.fetchTimezone(ctx)
	if err != nil {
		return time.UTC
	}
	loc := time.UTC
	if name != "" {
		if l, err := time.LoadLocation(name); err == nil {
			loc = l
		}
	}
	x.tzMu.Lock()
	x.tzLoc = loc
	x.tzAt = now
	x.tzMu.Unlock()
	return loc
}

// fetchTimezone reads server_info.timezone from the player_api.php root call.
func (x *Xtream) fetchTimezone(ctx context.Context) (string, error) {
	body, status, err := x.get(ctx, x.apiURL("", nil))
	if err != nil {
		return "", err
	}
	if err := statusErr(status); err != nil {
		return "", err
	}
	if err := authError(body); err != nil {
		return "", err
	}
	var probe struct {
		ServerInfo struct {
			Timezone string `json:"timezone"`
		} `json:"server_info"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return "", err
	}
	return probe.ServerInfo.Timezone, nil
}
