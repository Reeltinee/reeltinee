// Package watch stores Reeltinee's own watch state for shared sources: resume
// positions, favorites and live view counts. Per-user sources (such as
// Jellyfin) keep watch state at the source instead, so nothing here applies
// to them.
package watch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
)

// Store records and reads watch state.
type Store struct {
	st  *store.Store
	now func() time.Time
}

// New makes a watch state store on st.
func New(st *store.Store) *Store {
	return &Store{st: st, now: time.Now}
}

// playedRule reports whether a position is done: flagged played, or at or
// past 95% of a known duration. A done position resumes from the start.
func playedRule(p source.Position) bool {
	return p.Played || (p.Duration > 0 && float64(p.At) >= float64(p.Duration)*0.95)
}

// Get returns the stored position for ref, or the zero Position when nothing
// is stored.
func (s *Store) Get(ctx context.Context, userID string, ref source.Ref) (source.Position, error) {
	var positionMs, durationMs int64
	var played int
	err := s.st.R.QueryRowContext(ctx, `SELECT position_ms, duration_ms, played FROM watch_state
		WHERE profile_id = ? AND source_id = ? AND item_id = ?`,
		userID, ref.Source, ref.Item).Scan(&positionMs, &durationMs, &played)
	if errors.Is(err, sql.ErrNoRows) {
		return source.Position{}, nil
	}
	if err != nil {
		return source.Position{}, err
	}
	return source.Position{
		At:       time.Duration(positionMs) * time.Millisecond,
		Duration: time.Duration(durationMs) * time.Millisecond,
		Played:   played == 1,
	}, nil
}

// Put records p for ref. A played item (or one at or past 95% of its
// duration) is stored with position 0 and played set, so it never appears in
// ContinueWatching.
func (s *Store) Put(ctx context.Context, userID string, ref source.Ref, p source.Position) error {
	positionMs := p.At / time.Millisecond
	if positionMs < 0 {
		positionMs = 0
	}
	durationMs := p.Duration / time.Millisecond
	if durationMs < 0 {
		durationMs = 0
	}
	played := 0
	if playedRule(p) {
		played, positionMs = 1, 0
	}
	when := s.now()
	if !p.WatchedAt.IsZero() && p.WatchedAt.Before(when) {
		when = p.WatchedAt
	}
	_, err := s.st.W.ExecContext(ctx, `INSERT INTO watch_state
			(profile_id, source_id, item_id, position_ms, duration_ms, played, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(profile_id, source_id, item_id) DO UPDATE SET
			position_ms = excluded.position_ms,
			duration_ms = excluded.duration_ms,
			played      = excluded.played,
			updated_at  = CASE WHEN ? = 1 THEN watch_state.updated_at ELSE excluded.updated_at END
		WHERE ? = 1 OR watch_state.updated_at <= excluded.updated_at`,
		userID, ref.Source, ref.Item, positionMs, durationMs, played, when.Unix(), p.Idle, p.WatchedAt.IsZero())
	return err
}

// Entry is one unfinished item in ContinueWatching.
type Entry struct {
	Ref      source.Ref
	Position source.Position
	Updated  time.Time
}

// ContinueWatching lists up to limit unfinished entries (a positive position
// not yet played), newest first.
func (s *Store) ContinueWatching(ctx context.Context, userID string, limit int) ([]Entry, error) {
	return s.entries(ctx, `played = 0 AND position_ms > 0`, userID, limit)
}

// Recent lists up to limit entries the user played, finished or partway,
// newest first.
func (s *Store) Recent(ctx context.Context, userID string, limit int) ([]Entry, error) {
	return s.entries(ctx, `(played = 1 OR position_ms > 0)`, userID, limit)
}

// entries lists up to limit of the user's entries matching cond, newest
// first.
func (s *Store) entries(ctx context.Context, cond, userID string, limit int) ([]Entry, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := s.st.R.QueryContext(ctx, `SELECT source_id, item_id, position_ms, duration_ms, played, updated_at
		FROM watch_state
		WHERE profile_id = ? AND `+cond+`
		ORDER BY updated_at DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		var positionMs, durationMs, updated int64
		if err := rows.Scan(&e.Ref.Source, &e.Ref.Item, &positionMs, &durationMs, &e.Position.Played, &updated); err != nil {
			return nil, err
		}
		e.Position.At = time.Duration(positionMs) * time.Millisecond
		e.Position.Duration = time.Duration(durationMs) * time.Millisecond
		e.Updated = time.Unix(updated, 0)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Favorites lists the user's favorite refs, newest first.
func (s *Store) Favorites(ctx context.Context, userID string) ([]source.Ref, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT source_id, item_id FROM favorites
		WHERE profile_id = ? ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []source.Ref{}
	for rows.Next() {
		var r source.Ref
		if err := rows.Scan(&r.Source, &r.Item); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// IsFavorite reports whether ref is one of the user's favorites.
func (s *Store) IsFavorite(ctx context.Context, userID string, ref source.Ref) (bool, error) {
	var found int
	err := s.st.R.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM favorites
		WHERE profile_id = ? AND source_id = ? AND item_id = ?)`,
		userID, ref.Source, ref.Item).Scan(&found)
	return found == 1, err
}

// SetFavorite adds or removes a favorite for the user.
func (s *Store) SetFavorite(ctx context.Context, userID string, ref source.Ref, favorite bool) error {
	if favorite {
		_, err := s.st.W.ExecContext(ctx, `INSERT INTO favorites (profile_id, source_id, item_id, created_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(profile_id, source_id, item_id) DO NOTHING`,
			userID, ref.Source, ref.Item, s.now().Unix())
		return err
	}
	_, err := s.st.W.ExecContext(ctx, `DELETE FROM favorites WHERE profile_id = ? AND source_id = ? AND item_id = ?`,
		userID, ref.Source, ref.Item)
	return err
}

// RecordLiveView increments the user's view count for a live item.
func (s *Store) RecordLiveView(ctx context.Context, userID string, ref source.Ref) error {
	_, err := s.st.W.ExecContext(ctx, `INSERT INTO live_views (profile_id, source_id, item_id, count, last_at)
		VALUES (?, ?, ?, 1, ?)
		ON CONFLICT(profile_id, source_id, item_id) DO UPDATE SET
			count   = live_views.count + 1,
			last_at = excluded.last_at`,
		userID, ref.Source, ref.Item, s.now().Unix())
	return err
}

// RecentLive lists up to limit of the user's live channels, the most
// recently watched first.
func (s *Store) RecentLive(ctx context.Context, userID string, limit int) ([]source.Ref, error) {
	return s.liveRefs(ctx, `SELECT source_id, item_id FROM live_views WHERE profile_id = ?
		ORDER BY last_at DESC, source_id, item_id LIMIT ?`, userID, limit)
}

// UsualLive lists up to limit of the user's live channels, the most
// watched first.
func (s *Store) UsualLive(ctx context.Context, userID string, limit int) ([]source.Ref, error) {
	return s.liveRefs(ctx, `SELECT source_id, item_id FROM live_views WHERE profile_id = ?
		ORDER BY count DESC, last_at DESC, source_id, item_id LIMIT ?`, userID, limit)
}

// PopularLive lists up to limit live channels, the most watched by
// everyone first.
func (s *Store) PopularLive(ctx context.Context, limit int) ([]source.Ref, error) {
	return s.liveRefs(ctx, `SELECT source_id, item_id FROM live_views
		GROUP BY source_id, item_id
		ORDER BY SUM(count) DESC, MAX(last_at) DESC, source_id, item_id LIMIT ?`, limit)
}

func (s *Store) liveRefs(ctx context.Context, query string, args ...any) ([]source.Ref, error) {
	if args[len(args)-1].(int) <= 0 {
		return nil, nil
	}
	rows, err := s.st.R.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []source.Ref{}
	for rows.Next() {
		var r source.Ref
		if err := rows.Scan(&r.Source, &r.Item); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Watched lists the items userID finished (played), or with started also
// those they are partway through, most recent first, at most limit. An
// empty userID lists everyone's, each item once.
func (s *Store) Watched(ctx context.Context, userID string, started bool, limit int) ([]source.Ref, error) {
	if limit <= 0 {
		return nil, nil
	}
	cond := `played = 1`
	if started {
		cond = `(played = 1 OR position_ms > 0)`
	}
	args := []any{limit}
	if userID != "" {
		args = []any{userID, limit}
	}
	rows, err := s.st.R.QueryContext(ctx, watchedQuery(userID != "", cond), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []source.Ref{}
	for rows.Next() {
		var r source.Ref
		if err := rows.Scan(&r.Source, &r.Item); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// watchedQuery is Watched's SQL. One user's list is its own query rather
// than an "empty or matching user" condition, so it reads only that user's rows through
// watch_state_continue instead of scanning everyone's (each user has an item
// at most once, so it needs no GROUP BY).
func watchedQuery(oneUser bool, cond string) string {
	if oneUser {
		return `SELECT source_id, item_id FROM watch_state
			WHERE profile_id = ? AND ` + cond + `
			ORDER BY updated_at DESC, source_id, item_id LIMIT ?`
	}
	return `SELECT source_id, item_id FROM watch_state WHERE ` + cond + `
		GROUP BY source_id, item_id ORDER BY MAX(updated_at) DESC, source_id, item_id LIMIT ?`
}

// Updated is when ref's state was last written for userID; ok is false
// when nothing is stored.
func (s *Store) Updated(ctx context.Context, userID string, ref source.Ref) (at time.Time, ok bool, err error) {
	var unix int64
	err = s.st.R.QueryRowContext(ctx, `SELECT updated_at FROM watch_state WHERE profile_id = ? AND source_id = ? AND item_id = ?`,
		userID, ref.Source, ref.Item).Scan(&unix)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return time.Unix(unix, 0), true, nil
}

// Positions looks up one profile's positions for a list of items in one read.
func (s *Store) Positions(ctx context.Context, profile string, refs []source.Ref) (map[source.Ref]source.Position, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	pairs := make([][2]string, len(refs))
	for i, r := range refs {
		pairs[i] = [2]string{r.Source, r.Item}
	}
	data, err := json.Marshal(pairs)
	if err != nil {
		return nil, err
	}
	rows, err := s.st.R.QueryContext(ctx, `SELECT w.source_id,w.item_id,w.position_ms,w.duration_ms,w.played
 FROM json_each(?) k JOIN watch_state w ON w.source_id=k.value ->> 0 AND w.item_id=k.value ->> 1
 WHERE w.profile_id=?`, string(data), profile)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[source.Ref]source.Position)
	for rows.Next() {
		var r source.Ref
		var at, duration int64
		var played bool
		if err := rows.Scan(&r.Source, &r.Item, &at, &duration, &played); err != nil {
			return nil, err
		}
		out[r] = source.Position{At: time.Duration(at) * time.Millisecond, Duration: time.Duration(duration) * time.Millisecond, Played: played}
	}
	return out, rows.Err()
}
