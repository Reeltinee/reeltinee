package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/push"
	"github.com/reeltinee/reeltinee/internal/source"
)

// "Ready for you": what has become ready for a person since they last
// looked. Three things make an item:
//
//   - requested: a title they asked for with Keep (keep.go) is in the
//     library; the server checks their pending requests at Seerr, as them.
//   - recording: a recording they scheduled finished with something to
//     play (dvr_sync.go, updateRec); one they stopped themselves doesn't.
//   - episode: a series they follow (favorited) has a new episode; the
//     first check of a series only notes its newest episode.
//
// Home shows the items as its ready_for_you row (a Home row a person can
// hide or move) until they dismiss one or it is notifyKeep old. Apps show
// the unseen count as a badge, and opening Home marks them seen. With APNs
// set up (Options.Push), each new item also goes to the person's iPhones
// and iPads that allowed notifications.

const (
	notifyRequested = "requested"
	notifyRecording = "recording"
	notifyEpisode   = "episode"

	// notifyKeep is how long an item stays in the row.
	notifyKeep = 14 * 24 * time.Hour
	// notifyForget is when an item is deleted.
	notifyForget = 30 * 24 * time.Hour
	// followEvery is how often followed series are checked for new
	// episodes; keepCheckEvery how often pending Keep requests are.
	followEvery    = 30 * time.Minute
	keepCheckEvery = 15 * time.Minute
	// followActive: only people seen within it have their series checked.
	followActive = 30 * 24 * time.Hour
	// followSeries bounds the series checked per person per round.
	followSeries = 50
	// pushDeviceIdle: a device token not registered again within it is
	// forgotten.
	pushDeviceIdle = 180 * 24 * time.Hour
	// notifyList bounds GET /me/notifications.
	notifyList = 50
)

// Pusher sends to devices: Options.Push.
type Pusher interface {
	Send(ctx context.Context, token string, sandbox bool, m push.Message) error
}

// notifyState is the background checks' wake channel.
type notifyState struct {
	wake chan struct{}
	// pushes counts sends in flight (tests wait on it).
	pushes sync.WaitGroup
}

// Notification is one item of GET /api/v1/me/notifications. Title names
// what is ready (the film, recording or series), Body says why it's here.
type Notification struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Body      string    `json:"body,omitempty"`
	Ref       string    `json:"ref,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	Seen      bool      `json:"seen"`
}

// Notifications is GET /api/v1/me/notifications: the items still in the
// row, newest first, and how many of them are unseen. Push says the server
// can send to iPhones, so the app may offer to turn notifications on.
type Notifications struct {
	Unseen int            `json:"unseen"`
	Items  []Notification `json:"items"`
	Push   bool           `json:"push"`
}

// ReadyNote is on a ready_for_you row's item: the notification it comes
// from, to dismiss it, and why it's there.
type ReadyNote struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Body string `json:"body,omitempty"`
}

// registerNotify adds the notification routes.
func (s *Service) registerNotify(user func(string, http.HandlerFunc)) {
	user("GET /api/v1/me/notifications", s.listNotifications)
	user("POST /api/v1/me/notifications/seen", s.seenNotifications)
	user("DELETE /api/v1/me/notifications/{id}", s.dismissNotification)
	user("PUT /api/v1/me/push-devices/{token}", s.putPushDevice)
	user("DELETE /api/v1/me/push-devices/{token}", s.deletePushDevice)
}

func (s *Service) listNotifications(w http.ResponseWriter, r *http.Request) {
	out, err := s.notifications(r.Context(), currentProfile(r), notifyList)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out.Push = s.push != nil
	httpapi.JSON(w, http.StatusOK, out)
}

// notifications are userID's items still in the row, newest first, up to
// limit, and the unseen count among them.
func (s *Service) notifications(ctx context.Context, userID string, limit int) (Notifications, error) {
	out := Notifications{Items: []Notification{}}
	rows, err := s.st.R.QueryContext(ctx, `SELECT id, kind, title, body, ref, created_at, COALESCE(seen_at, 0) FROM notifications
		WHERE profile_id = ? AND dismissed_at IS NULL AND created_at > ? ORDER BY created_at DESC, id LIMIT ?`,
		userID, time.Now().Add(-notifyKeep).Unix(), limit)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var n Notification
		var created, seen int64
		if err := rows.Scan(&n.ID, &n.Kind, &n.Title, &n.Body, &n.Ref, &created, &seen); err != nil {
			return out, err
		}
		n.CreatedAt, n.Seen = time.Unix(created, 0).UTC(), seen > 0
		if !n.Seen {
			out.Unseen++
		}
		out.Items = append(out.Items, n)
	}
	return out, rows.Err()
}

// seenNotifications marks every item seen: the person opened Home.
func (s *Service) seenNotifications(w http.ResponseWriter, r *http.Request) {
	if _, err := s.st.W.ExecContext(r.Context(), `UPDATE notifications SET seen_at = ? WHERE profile_id = ? AND seen_at IS NULL`,
		time.Now().Unix(), currentProfile(r)); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// dismissNotification takes an item off the row, for good.
func (s *Service) dismissNotification(w http.ResponseWriter, r *http.Request) {
	now := time.Now().Unix()
	res, err := s.st.W.ExecContext(r.Context(), `UPDATE notifications SET dismissed_at = ?, seen_at = COALESCE(seen_at, ?)
		WHERE id = ? AND profile_id = ?`, now, now, r.PathValue("id"), currentProfile(r))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		notFound(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// putPushDevice registers an iPhone's or iPad's APNs token for the
// caller: {"platform": "ios", "sandbox": false}. A token another person
// registered moves to the caller (the device signed in as someone else).
func (s *Service) putPushDevice(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if !push.ValidToken(token) {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "that isn't a device token")
		return
	}
	var req struct {
		Platform string `json:"platform"`
		Sandbox  bool   `json:"sandbox"`
	}
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if req.Platform != "ios" {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", `platform must be "ios"`)
		return
	}
	now := time.Now().Unix()
	// The token follows the session's active profile (a profile switch
	// moves it along; server/docs/profiles.md).
	var sessionID, profileID any
	if sess := auth.SessionFrom(r.Context()); sess != nil {
		sessionID = sess.ID
		if s.profiles && sess.ProfileID != "" {
			profileID = sess.ProfileID
		}
	}
	_, err := s.st.W.ExecContext(r.Context(), `INSERT INTO push_devices (token, user_id, platform, sandbox, created_at, seen_at,
		session_id, profile_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (token) DO UPDATE SET user_id = excluded.user_id, platform = excluded.platform,
			sandbox = excluded.sandbox, seen_at = excluded.seen_at, session_id = excluded.session_id,
			profile_id = excluded.profile_id`,
		token, currentUser(r).ID, req.Platform, req.Sandbox, now, now, sessionID, profileID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deletePushDevice forgets a token of the caller's: notifications turned
// off, or signing out.
func (s *Service) deletePushDevice(w http.ResponseWriter, r *http.Request) {
	if _, err := s.st.W.ExecContext(r.Context(), `DELETE FROM push_devices WHERE token = ? AND user_id = ?`,
		r.PathValue("token"), currentUser(r).ID); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// note is a notification to add.
type note struct {
	profileID, kind, dedup string
	title, body, ref       string
}

// notify adds n unless the person already has one with its dedup key, and
// pushes it to their devices. It reports whether it was new.
func (s *Service) notify(ctx context.Context, n note) (bool, error) {
	if n.profileID == "" {
		return false, nil
	}
	nid := id.New()
	res, err := s.st.W.ExecContext(ctx, `INSERT INTO notifications (id, profile_id, kind, dedup, title, body, ref, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (profile_id, dedup) DO NOTHING`,
		nid, n.profileID, n.kind, n.dedup, n.title, n.body, n.ref, time.Now().Unix())
	if err != nil {
		// The person may have been deleted since.
		return false, err
	}
	if k, _ := res.RowsAffected(); k == 0 {
		return false, nil
	}
	s.log.Info("ready for you", "profile", n.profileID, "kind", n.kind, "notification", nid)
	s.pushNote(nid, n)
	return true, nil
}

// pushNote sends n to its person's devices in the background, with their
// unseen count as the badge.
func (s *Service) pushNote(nid string, n note) {
	if s.push == nil {
		return
	}
	s.notifyS.pushes.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		type device struct {
			token   string
			sandbox bool
		}
		var devs []device
		// A device's registration follows its session's active profile;
		// one with no profile noted is its login's default's.
		rows, err := s.st.R.QueryContext(ctx, `SELECT d.token, d.sandbox FROM push_devices d
 JOIN sessions s ON s.id=d.session_id AND s.user_id=d.user_id
 JOIN users u ON u.id=d.user_id
			LEFT JOIN household_logins hl ON hl.user_id = d.user_id
			WHERE COALESCE(d.profile_id, hl.default_profile_id, d.user_id) = ? AND s.expires_at > ? AND u.disabled=0 AND u.oidc_revoked_at IS NULL`, n.profileID, time.Now().Unix())
		if err != nil {
			s.log.Warn("push: devices", "err", err)
			return
		}
		for rows.Next() {
			var d device
			if err := rows.Scan(&d.token, &d.sandbox); err == nil {
				devs = append(devs, d)
			}
		}
		rows.Close()
		if len(devs) == 0 {
			return
		}
		var unseen int
		_ = s.st.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM notifications WHERE profile_id = ? AND seen_at IS NULL
			AND dismissed_at IS NULL AND created_at > ?`, n.profileID, time.Now().Add(-notifyKeep).Unix()).Scan(&unseen)
		m := push.Message{Title: n.title, Body: n.body, Badge: &unseen, Thread: n.kind, CollapseID: nid,
			Data: map[string]string{"notification": nid, "kind": n.kind}}
		if n.ref != "" {
			m.Data["ref"] = n.ref
		}
		sent := false
		for _, d := range devs {
			err := s.push.Send(ctx, d.token, d.sandbox, m)
			switch {
			case errors.Is(err, push.ErrGone):
				s.log.Info("push: forgetting a device APNs no longer knows", "profile", n.profileID)
				_, _ = s.st.W.ExecContext(ctx, `DELETE FROM push_devices WHERE token = ?`, d.token)
			case err != nil:
				s.log.Warn("push: send failed", "profile", n.profileID, "err", err)
			default:
				sent = true
			}
		}
		if sent {
			_, _ = s.st.W.ExecContext(ctx, `UPDATE notifications SET pushed_at = ? WHERE id = ?`, time.Now().Unix(), nid)
		}
	})
}

// readyRow is Home's ready_for_you row: the items still in it that name
// something the person can open, newest first.
func (s *Service) readyRow(ctx context.Context, a *access) ([]HomeItem, error) {
	list, err := s.notifications(ctx, a.profileID, notifyList)
	if err != nil {
		return nil, err
	}
	out := []HomeItem{}
	for _, n := range list.Items {
		if len(out) == homeRow {
			break
		}
		ref, err := source.ParseRef(n.Ref)
		if n.Ref == "" || err != nil {
			continue
		}
		it, ok, err := s.resolve(ctx, a, ref)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue // deleted since, or no longer theirs to see
		}
		out = append(out, HomeItem{Item: it, Ready: &ReadyNote{ID: n.ID, Kind: n.Kind, Body: n.Body}})
	}
	return out, nil
}

// notifyRecording is a finished recording's item, for the profile that
// scheduled it (dvr_sync.go). A recording the person stopped themselves
// isn't news to them.
func (s *Service) notifyRecording(ctx context.Context, x recRow, state source.RecordingState) {
	if x.UserID == "" || !state.Finished() || state == source.RecordingStopped {
		return
	}
	body := "Your recording finished"
	title := x.Title
	if x.Subtitle != "" {
		title += ": " + x.Subtitle
	}
	ref := source.Ref{Source: x.SourceID, Item: source.RecordingItem(x.UpstreamID)}.String()
	// The profile that scheduled it; a row from before profiles has none,
	// and its login's id is its default profile's.
	profileID := x.ProfileID
	if profileID == "" {
		profileID = x.UserID
	}
	if _, err := s.notify(ctx, note{profileID: profileID, kind: notifyRecording, dedup: "recording:" + x.ID,
		title: title, body: body, ref: ref}); err != nil {
		s.log.Warn("ready for you: recording", "recording", x.ID, "err", err)
	}
}

// pokeNotify has the background checks run now.
func (s *Service) pokeNotify() {
	select {
	case s.notifyS.wake <- struct{}{}:
	default:
	}
}

// RunNotify checks pending Keep requests and followed series, and forgets
// old items and idle devices, until ctx ends. Only the leading server runs
// it.
func (s *Service) RunNotify(ctx context.Context) {
	keepTick := time.NewTicker(keepCheckEvery)
	defer keepTick.Stop()
	followTick := time.NewTicker(followEvery)
	defer followTick.Stop()
	// Give the catalog and sources a moment after a start.
	select {
	case <-ctx.Done():
		return
	case <-time.After(time.Minute):
	case <-s.notifyS.wake:
	}
	keep, follow := true, true
	for {
		if keep {
			s.checkKeeps(ctx)
			s.forgetNotifications(ctx)
		}
		if follow {
			s.checkFollows(ctx)
		}
		keep, follow = false, false
		select {
		case <-ctx.Done():
			return
		case <-keepTick.C:
			keep = true
		case <-followTick.C:
			follow = true
		case <-s.notifyS.wake:
			keep, follow = true, true
		}
	}
}

// forgetNotifications deletes old items, answered requests and idle
// devices.
func (s *Service) forgetNotifications(ctx context.Context) {
	now := time.Now()
	for _, q := range []struct {
		sql string
		at  time.Time
	}{
		{`DELETE FROM notifications WHERE created_at < ?`, now.Add(-notifyForget)},
		{`DELETE FROM keep_requests WHERE COALESCE(ready_at, requested_at) < ?`, now.Add(-keepPending)},
		{`DELETE FROM push_devices WHERE seen_at < ? OR NOT EXISTS (SELECT 1 FROM sessions s WHERE s.id=push_devices.session_id)`, now.Add(-pushDeviceIdle)},
	} {
		if _, err := s.st.W.ExecContext(ctx, q.sql, q.at.Unix()); err != nil && ctx.Err() == nil {
			s.log.Warn("ready for you: cleanup", "err", err)
		}
	}
}

// keepPending is how long a Keep request is watched for.
const keepPending = 180 * 24 * time.Hour

// follower is a person whose followed series are checked.
type follower struct {
	id    string
	admin bool
	// profile is whose follows are checked: the login's default, or with
	// profiles on each profile of its household.
	profile string
}

// activeFollowers are the people seen within followActive.
func (s *Service) activeFollowers(ctx context.Context) ([]follower, error) {
	q := `SELECT u.id, u.is_admin, COALESCE(hl.default_profile_id, u.id) FROM users u
		LEFT JOIN household_logins hl ON hl.user_id = u.id
		WHERE EXISTS (SELECT 1 FROM sessions x WHERE x.user_id = u.id AND x.last_seen_at > ?) ORDER BY u.id`
	if s.profiles {
		// Every profile of an active household, once, as one of its logins.
		q = `SELECT u.id, u.is_admin, p.id FROM users u
			JOIN household_logins hl ON hl.user_id = u.id JOIN profiles p ON p.household_id = hl.household_id
			WHERE EXISTS (SELECT 1 FROM sessions x WHERE x.user_id = u.id AND x.last_seen_at > ?) ORDER BY p.id, u.id`
	}
	rows, err := s.st.R.QueryContext(ctx, q, time.Now().Add(-followActive).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []follower
	for rows.Next() {
		var f follower
		if err := rows.Scan(&f.id, &f.admin, &f.profile); err != nil {
			return nil, err
		}
		if n := len(out); n > 0 && out[n-1].profile == f.profile {
			continue
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// checkFollows looks for new episodes of every active person's followed
// series.
func (s *Service) checkFollows(ctx context.Context) {
	people, err := s.activeFollowers(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("ready for you: people", "err", err)
		}
		return
	}
	for _, p := range people {
		if ctx.Err() != nil {
			return
		}
		if err := s.checkFollowsOf(ctx, p); err != nil && ctx.Err() == nil {
			s.log.Warn("ready for you: followed series", "user", p.id, "err", redactText(err.Error()))
		}
	}
}

// checkFollowsOf checks one person's followed series: their favorites
// that are series.
func (s *Service) checkFollowsOf(ctx context.Context, p follower) error {
	a, err := s.accessForProfile(ctx, p.id, p.profile, p.admin)
	if err != nil {
		return err
	}
	refs, err := s.favoriteRefs(ctx, a)
	if err != nil {
		return err
	}
	checked := 0
	for _, ref := range refs {
		if checked == followSeries || ctx.Err() != nil {
			break
		}
		it, ok, err := s.resolve(ctx, a, ref)
		if err != nil || !ok || it.Kind != string(source.KindSeries) {
			continue
		}
		checked++
		if err := s.checkSeries(ctx, a, ref, it); err != nil && ctx.Err() == nil {
			s.log.Debug("ready for you: series", "user", p.id, "series", ref.String(), "err", redactText(err.Error()))
		}
	}
	return nil
}

// episodeTime is when an episode became watchable: when its source added
// it, else (a streamed series) when it aired; zero when that is unknown
// or still to come.
func episodeTime(ep source.Item, now time.Time) time.Time {
	if !ep.Added.IsZero() && !ep.Added.After(now) {
		return ep.Added
	}
	if !ep.Released.IsZero() && !ep.Released.After(now) {
		return ep.Released
	}
	return time.Time{}
}

// checkSeries compares a followed series' newest episodes with the last
// check: the first check only notes the newest; later, the episodes added
// since become one item.
func (s *Service) checkSeries(ctx context.Context, a *access, ref source.Ref, series Item) error {
	v, ok := a.sources[ref.Source]
	if !ok {
		return nil
	}
	sr, ok := v.src.(source.SeriesReader)
	if !ok {
		return nil
	}
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	seasons, err := sr.Seasons(sctx, v.viewer(a.userID), ref.Item)
	if err != nil {
		return err
	}
	if len(seasons) == 0 {
		return nil
	}
	// New episodes are in the last season (by number; specials, season 0,
	// aside), or a new season of its own.
	slices.SortStableFunc(seasons, func(x, y source.Item) int {
		switch {
		case x.Number < y.Number:
			return -1
		case x.Number > y.Number:
			return 1
		}
		return 0
	})
	last := seasons[len(seasons)-1]
	eps, err := sr.Episodes(sctx, v.viewer(a.userID), ref.Item, last.ID)
	if err != nil {
		return err
	}
	now := time.Now()
	var newest time.Time
	for _, ep := range eps {
		if t := episodeTime(ep, now); t.After(newest) {
			newest = t
		}
	}
	key := ref.String()
	var prev int64
	err = s.st.R.QueryRowContext(ctx, `SELECT newest_at FROM notify_follows WHERE profile_id = ? AND series_ref = ?`, a.profileID, key).Scan(&prev)
	first := errors.Is(err, sql.ErrNoRows)
	if err != nil && !first {
		return err
	}
	if newest.IsZero() {
		newest = time.Unix(prev, 0)
	}
	if _, err := s.st.W.ExecContext(ctx, `INSERT INTO notify_follows (profile_id, series_ref, newest_at, checked_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (profile_id, series_ref) DO UPDATE SET newest_at = excluded.newest_at, checked_at = excluded.checked_at`,
		a.profileID, key, max(newest.Unix(), prev), now.Unix()); err != nil {
		return err
	}
	// A series whose first check knew no episode's time starts now.
	if first || prev == 0 || newest.Unix() <= prev {
		return nil
	}
	var fresh []source.Item
	for _, ep := range eps {
		if t := episodeTime(ep, now); t.Unix() > prev {
			fresh = append(fresh, ep)
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	slices.SortStableFunc(fresh, func(x, y source.Item) int {
		switch {
		case x.Number < y.Number:
			return -1
		case x.Number > y.Number:
			return 1
		}
		return 0
	})
	n := note{profileID: a.profileID, kind: notifyEpisode, title: series.Title}
	if len(fresh) == 1 {
		ep := fresh[0]
		n.ref = source.Ref{Source: ref.Source, Item: ep.ID}.String()
		n.dedup = "episode:" + n.ref
		season := ep.Season
		if season == 0 {
			season = last.Number
		}
		n.body = "New episode: " + episodeLabel(season, ep)
	} else {
		// The first of them, to start from; one item for all.
		n.ref = source.Ref{Source: ref.Source, Item: fresh[0].ID}.String()
		n.dedup = "episodes:" + key + ":" + strconv.FormatInt(newest.Unix(), 10)
		n.body = fmt.Sprintf("%d new episodes", len(fresh))
	}
	_, err = s.notify(ctx, n)
	return err
}

// episodeLabel is "S2 E5 · Title", as far as the source says.
func episodeLabel(season float64, ep source.Item) string {
	var out string
	if season > 0 && ep.Number > 0 {
		out = fmt.Sprintf("S%g E%g", season, ep.Number)
	} else if ep.Number > 0 {
		out = fmt.Sprintf("Episode %g", ep.Number)
	}
	if ep.Title != "" {
		if out != "" {
			out += " · "
		}
		out += ep.Title
	}
	return out
}
