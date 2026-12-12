package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Usage signals: which app each play comes from, how many plays, and how
// many people used Reeltinee in the last week. Counts only: no names, no
// titles. The metrics are served on their own listener
// (REELTINEE_METRICS_LISTEN), never on the public port.

// clients are the play request's client values that are counted under
// their own name; anything else counts as "other", which keeps the
// metric's labels few.
var clients = []string{"web", "ios", "tvos", "android", "android-tv"}

// playClient is req's client as counted and logged: one of clients,
// "other" for any other value, "unknown" when the app sent none (an app
// from before 1.16).
func playClient(c string) string {
	c = strings.ToLower(strings.TrimSpace(c))
	if c == "" {
		return "unknown"
	}
	for _, k := range clients {
		if c == k {
			return c
		}
	}
	return "other"
}

// maxAppVersion bounds the logged app version.
const maxAppVersion = 32

// appVersion is req's app version as logged: letters, digits and . + - _
// only, at most maxAppVersion bytes; "" when the app sent none.
func appVersion(v string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(v) {
		if b.Len() >= maxAppVersion {
			break
		}
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '.', r == '+', r == '-', r == '_':
			b.WriteRune(r)
		}
	}
	return b.String()
}

// playCounts counts this server's plays by client and live since it
// started (a Prometheus counter: a restart starts it again at 0).
type playCounts struct {
	mu sync.Mutex
	n  map[playKey]uint64
}

type playKey struct {
	client string
	live   bool
}

func (c *playCounts) add(client string, live bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n == nil {
		c.n = map[playKey]uint64{}
	}
	c.n[playKey{client, live}]++
}

func (c *playCounts) snapshot() map[playKey]uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[playKey]uint64, len(c.n))
	for k, v := range c.n {
		out[k] = v
	}
	return out
}

// countPlay counts a ticket and returns the attributes its log line adds.
func (s *Service) countPlay(req PlayRequest, live bool) []any {
	client := playClient(req.Client)
	s.playCounts.add(client, live)
	return []any{"client", client, "app_version", appVersion(req.AppVersion)}
}

// activeWindow is the weekly active people's window.
const activeWindow = 7 * 24 * time.Hour

// activePeople counts the people who watched something in the window: a
// channel (live_views) or a film or episode (watch_state).
func (s *Service) activePeople(ctx context.Context, since time.Time) (int, error) {
	var n int
	err := s.st.R.QueryRowContext(ctx, `SELECT count(*) FROM (
		SELECT profile_id FROM live_views WHERE last_at >= ?
		UNION
		SELECT profile_id FROM watch_state WHERE updated_at >= ?)`, since.Unix(), since.Unix()).Scan(&n)
	return n, err
}

// perUserSources lists the IDs of the sources a person needs their own
// account on to see (a media server's library, such as Jellyfin).
func (s *Service) perUserSources() []string {
	var ids []string
	for _, l := range s.reg.snapshot() {
		if l.src.Identity() == source.PerUser {
			ids = append(ids, l.id)
		}
	}
	return ids
}

// Library states, GET /api/v1/me's library.
const (
	LibraryConnected    = "connected"
	LibraryNotConnected = "not_connected"
)

// LibraryState says whether userID has an account on a per-user source:
// LibraryConnected, LibraryNotConnected, or "" when the server has no
// such source (or it can't tell), so a client shows nothing.
func (s *Service) LibraryState(ctx context.Context, userID string) string {
	ids := s.perUserSources()
	if len(ids) == 0 {
		return ""
	}
	q := `SELECT count(*) FROM source_accounts WHERE user_id = ? AND source_id IN (?` + strings.Repeat(", ?", len(ids)-1) + `)`
	args := []any{userID}
	for _, id := range ids {
		args = append(args, id)
	}
	var n int
	if err := s.st.R.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
		return ""
	}
	if n > 0 {
		return LibraryConnected
	}
	return LibraryNotConnected
}

// NewMember says userID has watched nothing yet: no live view and no
// watch state. GET /me's new_member, so apps offer the first run to new
// members only, not to everyone the release finds without favorites.
func (s *Service) NewMember(ctx context.Context, userID string) bool {
	var watched bool
	err := s.st.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM live_views WHERE profile_id = ?)
		OR EXISTS (SELECT 1 FROM watch_state WHERE profile_id = ?)`, userID, userID).Scan(&watched)
	return err == nil && !watched
}

// peopleWithoutLibrary counts the users with no account on any per-user
// source; -1 when the server has no such source.
func (s *Service) peopleWithoutLibrary(ctx context.Context) (int, error) {
	ids := s.perUserSources()
	if len(ids) == 0 {
		return -1, nil
	}
	q := `SELECT count(*) FROM users u WHERE NOT EXISTS (SELECT 1 FROM source_accounts sa
		WHERE sa.user_id = u.id AND sa.source_id IN (?` + strings.Repeat(", ?", len(ids)-1) + `))`
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	var n int
	err := s.st.R.QueryRowContext(ctx, q, args...).Scan(&n)
	return n, err
}

// checkLibrary, after an OIDC sign-in bound what it could, gives the admin
// a line when the person still has no library: they see live TV only
// until someone links their media server account.
func (s *Service) checkLibrary(ctx context.Context, userID string) {
	if s.LibraryState(ctx, userID) == LibraryNotConnected {
		s.log.Warn("library: member signed in with no linked library; link their media server account (Settings → Sources → User accounts)",
			"user_id", userID)
	}
}

// MetricsHandler serves the usage metrics in Prometheus' text format.
// Mount it only on the private metrics listener.
func (s *Service) MetricsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		s.writeMetrics(ctx, w, time.Now())
	})
}

func (s *Service) writeMetrics(ctx context.Context, w io.Writer, now time.Time) {
	counts := s.playCounts.snapshot()
	keys := make([]playKey, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].client != keys[j].client {
			return keys[i].client < keys[j].client
		}
		return !keys[i].live && keys[j].live
	})
	fmt.Fprintln(w, "# HELP reeltinee_plays_total Play tickets this server issued since it started, by app and live TV or not.")
	fmt.Fprintln(w, "# TYPE reeltinee_plays_total counter")
	for _, k := range keys {
		fmt.Fprintf(w, "reeltinee_plays_total{client=%q,live=\"%t\"} %d\n", k.client, k.live, counts[k])
	}
	if n, err := s.activePeople(ctx, now.Add(-activeWindow)); err != nil {
		s.log.Warn("metrics: active people", "err", err)
	} else {
		fmt.Fprintln(w, "# HELP reeltinee_active_people_7d People who watched a channel, film or episode in the last 7 days.")
		fmt.Fprintln(w, "# TYPE reeltinee_active_people_7d gauge")
		fmt.Fprintf(w, "reeltinee_active_people_7d %d\n", n)
	}
	if n, err := s.peopleWithoutLibrary(ctx); err != nil {
		s.log.Warn("metrics: people without a library", "err", err)
	} else if n >= 0 {
		fmt.Fprintln(w, "# HELP reeltinee_people_without_library Users with no account on any per-person library source (they see live TV only).")
		fmt.Fprintln(w, "# TYPE reeltinee_people_without_library gauge")
		fmt.Fprintf(w, "reeltinee_people_without_library %d\n", n)
	}
}
