//go:build seerr

package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/seerr"
	"github.com/reeltinee/reeltinee/internal/source"
)

// "Keep in the library": a streamed film or series
// (one from a source that isn't a media library, so it plays from a
// stream) can be asked for through Seerr, as the signed-in member, and
// its detail page says where that stands. Only members who signed in
// through the OIDC provider can ask: the request is made as their own
// Seerr user (package seerr), never as an admin's or a shared account.
// Nothing here deletes a request.
//
// Detail.Keep says the button may be shown; GET .../keep is its state and
// POST .../keep asks.

// This file and package seerr are built only with the seerr build tag
// (go build -tags seerr): "Keep in the library" needs a proxy of the
// operator's own in front of Seerr, so the published image leaves it
// out; keep_off.go stands in without the tag.

// keepBuilt says this build has Keep.
const keepBuilt = true

// Keeper is what asks Seerr: Options.Seerr.
type Keeper = seerr.Client

// registerKeep adds the keep routes.
func (s *Service) registerKeep(user func(string, http.HandlerFunc)) {
	user("POST /api/v1/items/{ref}/issue", s.grownUp(limited(s.keeps, s.reportIssue)))
	user("GET /api/v1/items/{ref}/keep", s.keepHandler(false))
	user("POST /api/v1/items/{ref}/keep", s.grownUp(limited(s.keeps, s.keepHandler(true))))
	// The same by TMDB ID, for a title Reeltinee may not list (a delegate's
	// "request this", internal/agentapi delegate.go): kind is movie or tv.
	user("GET /api/v1/tmdb/{kind}/{tmdb}/keep", s.keepTMDBHandler(false))
	user("POST /api/v1/tmdb/{kind}/{tmdb}/keep", s.grownUp(limited(s.keeps, s.keepTMDBHandler(true))))
}

// keepTMDBHandler is keepHandler for a title named by kind and TMDB ID.
func (s *Service) keepTMDBHandler(ask bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.seerr == nil {
			notFound(w)
			return
		}
		var kind seerr.Kind
		switch r.PathValue("kind") {
		case "movie":
			kind = seerr.Movie
		case "tv":
			kind = seerr.TV
		default:
			notFound(w)
			return
		}
		if a, ok := s.access(w, r); !ok {
			return
		} else if a.restricted() {
			notFound(w)
			return
		}
		raw := r.PathValue("tmdb")
		tmdb, err := strconv.Atoi(raw)
		if err != nil || tmdb <= 0 || len(raw) > 10 || strconv.Itoa(tmdb) != raw {
			notFound(w)
			return
		}
		s.keepAnswer(w, r, ask, kind, tmdb, "")
	}
}

// Keep is a title's keep state.
type Keep struct {
	// State is none, requested, waiting, partial, available or blocked
	// (see package seerr).
	State string `json:"state"`
	// Release is the day the release it waits for is expected
	// (YYYY-MM-DD), when known.
	Release string `json:"release,omitempty"`
}

// keepTitle is what an item is at Seerr; ok is false for one that can't
// be kept: Keep is off, the item is a library's own file (a stream a
// library relays, such as a STRM file of the Discover catalog, can be
// kept: the index says which), isn't a film or a series, or has no TMDB
// ID.
func (s *Service) keepTitle(ctx context.Context, a *access, v visible, ref source.Ref, kind source.ItemKind, ids source.ProviderIDs) (seerr.Kind, int, bool) {
	// A kids profile asks for nothing: a request is a title nobody has
	// rated for them yet.
	if s.seerr == nil || a.restricted() {
		return "", 0, false
	}
	if source.IsLibrary(v.src) {
		e, err := s.cat.Get(ctx, a.catalog, catalogKey(v, ref))
		if err != nil || !e.Remote {
			return "", 0, false
		}
	}
	if kind == "" || len(ids) == 0 {
		// The index's, else the source's detail (a title the index
		// doesn't hold, as the detail page does).
		if e, err := s.cat.Get(ctx, a.catalog, catalogKey(v, ref)); err == nil && e.ProviderIDs["tmdb"] != "" {
			kind, ids = e.Kind, e.ProviderIDs
		} else if det, ok := v.src.(source.Detailer); ok {
			dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			d, err := det.Detail(dctx, v.viewer(a.userID), ref.Item)
			cancel()
			if err != nil {
				return "", 0, false
			}
			kind, ids = d.Kind, d.ProviderIDs
		} else {
			return "", 0, false
		}
	}
	return seerrTitle(kind, ids)
}

func seerrTitle(kind source.ItemKind, ids source.ProviderIDs) (seerr.Kind, int, bool) {
	var k seerr.Kind
	switch kind {
	case source.KindMovie:
		k = seerr.Movie
	case source.KindSeries:
		k = seerr.TV
	default:
		return "", 0, false
	}
	tmdb, err := strconv.Atoi(strings.TrimSpace(ids["tmdb"]))
	if err != nil || tmdb <= 0 {
		return "", 0, false
	}
	return k, tmdb, true
}

// keepMember is the user as Seerr's proxy knows them; ok is false for a
// user who never signed in through the OIDC provider.
func (s *Service) keepMember(ctx context.Context, r *http.Request) (seerr.Member, bool, error) {
	u := currentUser(r)
	var subject string
	err := s.st.R.QueryRowContext(ctx, `SELECT subject FROM identities WHERE user_id = ?
		ORDER BY last_login_at DESC LIMIT 1`, u.ID).Scan(&subject)
	if errors.Is(err, sql.ErrNoRows) {
		return seerr.Member{}, false, nil
	}
	if err != nil {
		return seerr.Member{}, false, err
	}
	return seerr.Member{Subject: subject, Email: u.Email, Username: u.Username}, true, nil
}

// keepOffered is Detail.Keep: the item can be kept and the user can ask.
func (s *Service) keepOffered(r *http.Request, a *access, v visible, ref source.Ref, it source.Item) bool {
	if _, _, ok := s.keepTitle(r.Context(), a, v, ref, it.Kind, it.ProviderIDs); !ok {
		return false
	}
	_, ok, err := s.keepMember(r.Context(), r)
	return ok && err == nil
}

func (s *Service) keepHandler(ask bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, ok := s.access(w, r)
		if !ok {
			return
		}
		ref, v, ok := s.refFor(w, r, a, "ref")
		if !ok {
			return
		}
		kind, tmdb, ok := s.keepTitle(r.Context(), a, v, ref, "", nil)
		if !ok {
			notFound(w)
			return
		}
		var title string
		if ask {
			if e, err := s.cat.Get(r.Context(), a.catalog, catalogKey(v, ref)); err == nil {
				title = e.Title
			}
		}
		s.keepAnswer(w, r, ask, kind, tmdb, title)
	}
}

// keepAnswer asks Seerr for (ask) or about a title as the signed-in member
// and answers with its Keep state. A request is remembered, so the member
// hears when the title is in the library (see notify.go); title names it,
// when known.
func (s *Service) keepAnswer(w http.ResponseWriter, r *http.Request, ask bool, kind seerr.Kind, tmdb int, title string) {
	m, ok, err := s.keepMember(r.Context(), r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !ok {
		httpapi.Error(w, http.StatusForbidden, "keep_no_account", "requests are only for members who sign in with the sign-in provider")
		return
	}
	var st seerr.Status
	if ask {
		st, err = s.seerr.Request(r.Context(), m, kind, tmdb)
	} else {
		st, err = s.seerr.Status(r.Context(), m, kind, tmdb)
	}
	switch {
	case errors.Is(err, seerr.ErrNoAccount):
		httpapi.Error(w, http.StatusForbidden, "keep_no_account", "requests aren't set up for your account")
		return
	case errors.Is(err, seerr.ErrQuota):
		httpapi.Error(w, http.StatusTooManyRequests, "keep_quota", "you've reached your request limit for now")
		return
	case errors.Is(err, seerr.ErrNotFound):
		notFound(w)
		return
	case err != nil:
		if r.Context().Err() == nil {
			s.log.Warn("keep: seerr", "ask", ask, "err", err)
		}
		httpapi.Error(w, http.StatusBadGateway, "keep_unavailable", "requests are unavailable; try again later")
		return
	}
	if ask {
		s.log.Info("keep: requested", "user", currentUser(r).ID, "kind", kind, "tmdb", tmdb, "state", st.State)
		if st.State != seerr.Available && st.State != seerr.Blocked {
			s.rememberKeep(r.Context(), currentProfile(r), currentUser(r).ID, kind, tmdb, title)
		}
	}
	out := Keep{State: string(st.State)}
	if !st.Release.IsZero() {
		out.Release = st.Release.UTC().Format(time.DateOnly)
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// rememberKeep notes a member's request, to check until it is in the
// library (checkKeeps).
func (s *Service) rememberKeep(ctx context.Context, profileID, userID string, kind seerr.Kind, tmdb int, title string) {
	now := time.Now().Unix()
	_, err := s.st.W.ExecContext(ctx, `INSERT INTO keep_requests (profile_id, user_id, kind, tmdb, title, requested_at, checked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (profile_id, kind, tmdb) DO UPDATE SET user_id = excluded.user_id, title = CASE WHEN excluded.title <> '' THEN excluded.title ELSE keep_requests.title END,
			requested_at = excluded.requested_at, checked_at = excluded.checked_at, available_at = NULL, ready_at = NULL`,
		profileID, userID, string(kind), tmdb, title, now, now)
	if err != nil {
		s.log.Warn("keep: remembering the request", "err", err)
	}
}

// keepNoCopy is how long after Seerr says a title is available the check
// waits for the library's copy to be indexed before telling the member
// without a link to it.
const keepNoCopy = 24 * time.Hour

// pendingKeep is a request not yet in the library.
type pendingKeep struct {
	profileID, userID, kind, title string
	tmdb                           int
	admin                          bool
	member                         seerr.Member
}

// checkKeeps asks Seerr, as each member, about their requests not yet in
// the library, and tells them about the ones that are.
func (s *Service) checkKeeps(ctx context.Context) {
	if s.seerr == nil {
		return
	}
	now := time.Now()
	rows, err := s.st.R.QueryContext(ctx, `SELECT k.profile_id, k.user_id, k.kind, k.tmdb, k.title, u.is_admin, COALESCE(u.email, ''), u.username,
			COALESCE((SELECT i.subject FROM identities i WHERE i.user_id = k.user_id ORDER BY i.last_login_at DESC LIMIT 1), '')
		FROM keep_requests k JOIN users u ON u.id = k.user_id
		WHERE k.ready_at IS NULL AND k.checked_at < ? ORDER BY k.checked_at LIMIT 200`, now.Add(-keepCheckEvery+time.Minute).Unix())
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("ready for you: keep requests", "err", err)
		}
		return
	}
	var list []pendingKeep
	for rows.Next() {
		var p pendingKeep
		if err := rows.Scan(&p.profileID, &p.userID, &p.kind, &p.tmdb, &p.title, &p.admin, &p.member.Email, &p.member.Username, &p.member.Subject); err != nil {
			rows.Close()
			s.log.Warn("ready for you: keep requests", "err", err)
			return
		}
		list = append(list, p)
	}
	rows.Close()
	for _, p := range list {
		if ctx.Err() != nil {
			return
		}
		s.checkKeep(ctx, p, now)
	}
}

// checkKeep checks one request.
func (s *Service) checkKeep(ctx context.Context, p pendingKeep, now time.Time) {
	checked := func(ready bool) {
		var readyAt any
		if ready {
			readyAt = now.Unix()
		}
		if _, err := s.st.W.ExecContext(ctx, `UPDATE keep_requests SET checked_at = ?, ready_at = ? WHERE profile_id = ? AND kind = ? AND tmdb = ?`,
			now.Unix(), readyAt, p.profileID, p.kind, p.tmdb); err != nil {
			s.log.Warn("ready for you: keep request", "err", err)
		}
	}
	if p.member.Subject == "" {
		checked(false)
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	st, err := s.seerr.Status(cctx, p.member, seerr.Kind(p.kind), p.tmdb)
	cancel()
	if err != nil || st.State != seerr.Available {
		// Unavailable for now: the next round asks again.
		checked(false)
		return
	}
	kind := source.KindMovie
	if seerr.Kind(p.kind) == seerr.TV {
		kind = source.KindSeries
	}
	title, ref := p.title, ""
	if a, err := s.accessForProfile(ctx, p.userID, p.profileID, p.admin); err == nil {
		// The library's own file: not the stream it was asked for from.
		e, err := s.cat.Copy(ctx, a.catalog, kind, source.ProviderIDs{"tmdb": strconv.Itoa(p.tmdb)})
		if v, ok := a.sources[e.Key.SourceID]; err == nil && ok && source.IsLibrary(v.src) && !e.Remote {
			ref = e.Key.Ref().String()
			title = e.Title
		}
	}
	if ref == "" {
		// Available at Seerr, but the library's copy isn't indexed yet:
		// wait for it a while, then tell them without a link.
		if _, err := s.st.W.ExecContext(ctx, `UPDATE keep_requests SET available_at = COALESCE(available_at, ?)
			WHERE profile_id = ? AND kind = ? AND tmdb = ?`, now.Unix(), p.profileID, p.kind, p.tmdb); err != nil {
			s.log.Warn("ready for you: keep request", "err", err)
		}
		var since int64
		_ = s.st.R.QueryRowContext(ctx, `SELECT COALESCE(available_at, 0) FROM keep_requests WHERE profile_id = ? AND kind = ? AND tmdb = ?`,
			p.profileID, p.kind, p.tmdb).Scan(&since)
		if since == 0 || now.Sub(time.Unix(since, 0)) < keepNoCopy || title == "" {
			checked(false)
			return
		}
	}
	if _, err := s.notify(ctx, note{profileID: p.profileID, kind: notifyRequested, dedup: "requested:" + p.kind + ":" + strconv.Itoa(p.tmdb),
		title: title, body: "In the library now", ref: ref}); err != nil {
		s.log.Warn("ready for you: keep", "err", err)
		checked(false)
		return
	}
	checked(true)
}
