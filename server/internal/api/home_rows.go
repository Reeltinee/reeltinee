package api

// The Home rows a person can reorder or hide.
//
// The set is the rows the web app's Home shows, in the order it shows them
// when the person has chosen nothing. It is kept here, once, so a preference
// saved by one client means the same on every device, and so a row added in
// a later release has a place to appear in.

const (
	homeRowReadyForYou      = "ready_for_you"
	homeRowContinueWatching = "continue_watching"
	homeRowUnfinishedSeries = "unfinished_series"
	homeRowYourChannels     = "your_channels"
	homeRowSportsNow        = "sports_now"
	homeRowFavorites        = "favorites"
	homeRowTopRated         = "top_rated"
	homeRowNewFilms         = "new_films"
	homeRowNewEpisodes      = "new_episodes"
	// homeRowBecause is where Home shows the "Because you watched" rows
	// (because_you_watched, because_you_watched_2, ...; see recommend.go).
	// Last by default, below the other shelves (owner, 2026-12-08).
	homeRowBecause = "because_you_watched"
	// homeRowTodaysPick is where the web app's Home shows Today's pick, a
	// wide card at the bottom by default (owner, 2026-12-08).
	homeRowTodaysPick = "todays_pick"
	// The Apple TV and iPhone apps' channel and trending rows, after
	// Continue watching by default (owner, 2026-12-10): the channels
	// watched last, the favorite channels as logo tiles, and the sources'
	// trending films and series (Home's trending shelves). Apps that
	// don't draw them leave them out.
	homeRowRecentChannels   = "recent_channels"
	homeRowFavoriteChannels = "favorite_channels"
	homeRowTrendingMovies   = "trending_movies"
	homeRowTrendingShows    = "trending_shows"
)

// defaultHomeRowIDs is the canonical set, in Home's default order.
var defaultHomeRowIDs = []string{
	homeRowContinueWatching,
	homeRowRecentChannels,
	homeRowFavoriteChannels,
	homeRowTrendingMovies,
	homeRowTrendingShows,
	homeRowReadyForYou,
	homeRowUnfinishedSeries,
	homeRowYourChannels,
	homeRowSportsNow,
	homeRowFavorites,
	homeRowTopRated,
	homeRowNewFilms,
	homeRowNewEpisodes,
	homeRowBecause,
	homeRowTodaysPick,
}

// HomeRowPref is one of a person's Home rows: its stable id and whether they
// hid it. Home orders and hides its rows from these, as GET
// /api/v1/me/preferences resolves them.
type HomeRowPref struct {
	ID     string `json:"id"`
	Hidden bool   `json:"hidden"`
}

// knownHomeRow is whether id is in the canonical set.
func knownHomeRow(id string) bool {
	for _, known := range defaultHomeRowIDs {
		if id == known {
			return true
		}
	}
	return false
}

// normalizeHomeRows drops unknown ids and repeats, keeping the order given.
// Unknown ids are not an error: a client from before or after this server may
// name a row this one doesn't have, and the rest of the list still applies.
func normalizeHomeRows(in []HomeRowPref) []HomeRowPref {
	out := make([]HomeRowPref, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, row := range in {
		if !knownHomeRow(row.ID) || seen[row.ID] {
			continue
		}
		seen[row.ID] = true
		out = append(out, row)
	}
	return out
}

// resolveHomeRows is the full order: every known row once, hidden or not.
// Rows the saved list leaves out keep their default position relative to
// their neighbors, so a row added in a later release appears, visible, where
// the default order puts it.
func resolveHomeRows(saved []HomeRowPref) []HomeRowPref {
	out := normalizeHomeRows(saved)
	seen := make(map[string]bool, len(out))
	for _, row := range out {
		seen[row.ID] = true
	}
	for i, id := range defaultHomeRowIDs {
		if seen[id] {
			continue
		}
		// The missing row goes after the nearest default row before it that
		// is already there; with none, before the nearest one after it. A
		// saved order that moved those neighbors around is kept as it is.
		at := -1
		for j := i - 1; j >= 0; j-- {
			if seen[defaultHomeRowIDs[j]] {
				at = homeRowIndex(out, defaultHomeRowIDs[j]) + 1
				break
			}
		}
		if at < 0 {
			for j := i + 1; j < len(defaultHomeRowIDs); j++ {
				if seen[defaultHomeRowIDs[j]] {
					at = homeRowIndex(out, defaultHomeRowIDs[j])
					break
				}
			}
		}
		if at < 0 {
			at = len(out)
		}
		out = append(out, HomeRowPref{})
		copy(out[at+1:], out[at:])
		out[at] = HomeRowPref{ID: id}
		seen[id] = true
	}
	return out
}

// homeRowHidden is whether rows (a resolved list) hide row id.
func homeRowHidden(rows []HomeRowPref, id string) bool {
	i := homeRowIndex(rows, id)
	return i >= 0 && rows[i].Hidden
}

// homeRowIndex is row id's place in rows.
func homeRowIndex(rows []HomeRowPref, id string) int {
	for i, row := range rows {
		if row.ID == id {
			return i
		}
	}
	return -1
}
