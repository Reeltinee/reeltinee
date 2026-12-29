package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/store"
)

// A profile switch in two steps (server/docs/profiles.md, "Switching in two
// steps"), so that a lost answer signs nobody out. Preparing checks the PIN
// and changes nothing; confirming replaces the session, and can be asked
// again for RefreshGrace after it happened. Refresh tokens know nothing of
// this: no refresh token leads to another profile, and reuse ends a session
// as ever.

// SwitchPrepareTTL is how long a prepared switch can be confirmed.
const SwitchPrepareTTL = 2 * time.Minute

// switchKept is how long the record of a finished or lapsed switch stays,
// so that canceling it late still says what became of it.
const switchKept = 24 * time.Hour

const switchPrefix = "ks_"

var (
	errSwitchGone      = errors.New("auth: no such prepared switch")
	errSwitchExpired   = errors.New("auth: the prepared switch expired")
	errSwitchChanged   = errors.New("auth: what the switch was allowed by has changed")
	errSwitchCommitted = errors.New("auth: the switch is done and its answer can't be given again")
	errSwitchBrowser   = errors.New("auth: the switch belongs to another browser")
)

// profileSwitch is a row of profile_switches. Exactly one of parent (while
// prepared) and successor (once committed) is set.
type profileSwitch struct {
	hash              []byte
	userID            string // the login of whichever session it belongs to
	parent, successor string
	profileID         string
	viaCookie         bool
	parentCookie      []byte
	pinState          []byte
	expires           int64
	committed         int64
}

func (p profileSwitch) session() string { return p.parent + p.successor }

// readSwitch finds a switch by its token's digest.
func readSwitch(ctx context.Context, q querier, hash []byte) (profileSwitch, error) {
	p := profileSwitch{hash: hash}
	err := q.QueryRowContext(ctx, `SELECT s.user_id, COALESCE(w.parent_id, ''), COALESCE(w.successor_id, ''), w.profile_id,
		w.via_cookie, w.parent_cookie, w.pin_state, w.expires_at, COALESCE(w.committed_at, 0)
		FROM profile_switches w JOIN sessions s ON s.id = COALESCE(w.parent_id, w.successor_id)
		WHERE w.token_hash = ?`, hash).
		Scan(&p.userID, &p.parent, &p.successor, &p.profileID, &p.viaCookie, &p.parentCookie, &p.pinState, &p.expires, &p.committed)
	if errors.Is(err, sql.ErrNoRows) {
		err = errSwitchGone
	}
	return p, err
}

// holdLogin keeps userID's account from being disabled, revoked or given a
// new password until tx ends, and refuses one that can't sign in. Those
// changes hold the same row before they end the account's sessions, so they
// find a session made here, or this finds them done.
func (s *Service) holdLogin(ctx context.Context, tx *sql.Tx, userID string) error {
	q := `SELECT disabled, oidc_revoked_at FROM users WHERE id = ?`
	if s.st.Postgres {
		q += ` FOR SHARE`
	}
	var disabled bool
	var revoked sql.NullInt64
	err := tx.QueryRowContext(ctx, q, userID).Scan(&disabled, &revoked)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return errSessionEnded
	case err != nil:
		return err
	case disabled:
		return errDisabled
	case revoked.Valid:
		return errSessionEnded
	}
	return nil
}

// HoldLoginToChange is taken by what is about to end userID's sessions for a
// reason of their account's (a new password): a switch under way finishes
// first, so the session it makes is found, or waits. The account's other
// readers and new sign-ins aren't held up.
func HoldLoginToChange(ctx context.Context, tx *sql.Tx, st *store.Store, userID string) error {
	if !st.Postgres {
		return nil
	}
	var held string
	err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id = ? FOR NO KEY UPDATE`, userID).Scan(&held)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// holdSession keeps session sid for this transaction alone, so a switch, a
// refresh, a reused token and a sign-out of one session happen one after
// another. What was read of the session before must be read again. Lock
// order: household, login, session. SQLite has one writer.
func (s *Service) holdSession(ctx context.Context, tx *sql.Tx, sid string) error {
	if !s.st.Postgres {
		return nil
	}
	var held string
	err := tx.QueryRowContext(ctx, `SELECT id FROM sessions WHERE id = ? FOR UPDATE`, sid).Scan(&held)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // gone: the next read finds that
	}
	return err
}

// holdSwitch reads a switch with the session it belongs to held. A confirm
// that commits while this waits moves the switch to the new session, so it
// looks again.
func (s *Service) holdSwitch(ctx context.Context, tx *sql.Tx, hash []byte) (profileSwitch, error) {
	for range 3 {
		before, err := readSwitch(ctx, tx, hash)
		if err != nil {
			return before, err
		}
		if err := s.holdSession(ctx, tx, before.session()); err != nil {
			return before, err
		}
		now, err := readSwitch(ctx, tx, hash)
		if err != nil || now.session() == before.session() {
			return now, err
		}
	}
	return profileSwitch{}, errSwitchGone
}

// pinState is a digest of what a switch was allowed by: which PIN it
// needed, if any, and the PINs that answer it.
func pinState(sess *Session, all []profileRow, target profileRow) []byte {
	h := sha256.New()
	hashes, code := switchPIN(sess, all, target)
	h.Write([]byte(code))
	for _, p := range hashes {
		h.Write([]byte("\x00" + p))
	}
	return h.Sum(nil)
}

// switchTarget reads session sid and the profile it would switch to as they
// are in tx, whose caller holds the household: a profile that has left the
// household or the device's grant is refused.
func (s *Service) switchTarget(ctx context.Context, tx *sql.Tx, sid, profileID string) (*Session, []profileRow, profileRow, error) {
	sess := &Session{ID: sid}
	err := tx.QueryRowContext(ctx, `SELECT s.user_id, `+sessionProfileCols+` FROM sessions s `+sessionProfileJoin+`
		WHERE s.id = ? AND s.expires_at > ?`, sid, s.now().Unix()).
		Scan(&sess.UserID, &sess.ProfileID, &sess.HouseholdID, &sess.ProfileKind, &sess.Grant, &sess.Lineage)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, profileRow{}, errSessionEnded
	}
	if err != nil {
		return nil, nil, profileRow{}, err
	}
	all, err := householdProfiles(ctx, tx, sess.HouseholdID)
	if err != nil {
		return nil, nil, profileRow{}, err
	}
	for _, p := range all {
		if p.ID == profileID && inGrant(sess.Grant, p) {
			return sess, all, p, nil
		}
	}
	return nil, nil, profileRow{}, errSwitchChanged
}

// prepareSwitch records that sess may switch to profileID, having been
// allowed by allowed, and returns the token that confirms it. An earlier
// one the session didn't confirm goes.
func (s *Service) prepareSwitch(ctx context.Context, sess *Session, profileID string, allowed []byte) (string, error) {
	token := switchPrefix + id.Token(32)
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		if err := s.holdHousehold(ctx, tx, sess.UserID); err != nil {
			return err
		}
		if err := s.holdLogin(ctx, tx, sess.UserID); err != nil {
			return err
		}
		if err := s.holdSession(ctx, tx, sess.ID); err != nil {
			return err
		}
		now, all, target, err := s.switchTarget(ctx, tx, sess.ID, profileID)
		if err != nil {
			return err
		}
		if !bytes.Equal(pinState(now, all, target), allowed) {
			return errSwitchChanged
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM profile_switches WHERE parent_id = ?`, sess.ID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO profile_switches (token_hash, parent_id, profile_id, via_cookie, pin_state, expires_at)
			VALUES (?, ?, ?, ?, ?, ?)`, hashToken(token), sess.ID, profileID, sess.ViaCookie, allowed, s.now().Add(SwitchPrepareTTL).Unix())
		return err
	})
	return token, err
}

// switchRefresh is the first refresh token of the session that switch token
// makes: derived, like a refresh's successor, so a repeated confirm can give
// it again without storing it, but with a key of its own.
func (s *Service) switchRefresh(token string) string {
	m := hmac.New(sha256.New, s.keys.switches)
	m.Write([]byte(token))
	return refreshPrefix + b32.EncodeToString(m.Sum(nil))
}

// cookieOf reports whether refresh, a browser's refresh cookie, is session
// sid's: its current one, or the one before it as rotate would still take
// it: within the grace, and with the current one its successor.
func (s *Service) cookieOf(ctx context.Context, tx *sql.Tx, sid, refresh string) (bool, error) {
	var rotated sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT rotated_at FROM refresh_tokens WHERE hash = ? AND session_id = ?`,
		hashToken(refresh), sid).Scan(&rotated)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !rotated.Valid || s.within(rotated.Int64) && s.isCurrent(ctx, tx, sid, s.successor(refresh)), nil
}

// switchedFrom reports whether refresh is the cookie a browser had when it
// switched, once or several times, to a session that is still alive.
func (s *Service) switchedFrom(ctx context.Context, refresh string) bool {
	var found bool
	err := s.st.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM profile_switches WHERE parent_cookie = ?)`, hashToken(refresh)).Scan(&found)
	return err == nil && found
}

// within reports whether at is no more than RefreshGrace ago.
func (s *Service) within(at int64) bool { return s.now().Sub(time.Unix(at, 0)) <= RefreshGrace }

// confirmSwitch makes the switch token prepared or, for RefreshGrace after
// it was made and until its tokens have been refreshed, gives its answer
// again. cookie is the browser's refresh cookie. ended is the session that
// this call replaced, "" for a repeat.
func (s *Service) confirmSwitch(ctx context.Context, token, cookie string) (t Tokens, next *Session, ended string, err error) {
	hash := hashToken(token)
	// Only to find whose household and login to hold first.
	found, err := readSwitch(ctx, s.st.W, hash)
	if err != nil {
		return t, nil, "", err
	}
	changed := false
	// refuse ends the switch for good, so that a confirm sent earlier can't
	// make it after its client was told no.
	refuse := func(tx *sql.Tx) error {
		changed = true
		_, err := tx.ExecContext(ctx, `DELETE FROM profile_switches WHERE token_hash = ?`, hash)
		return err
	}
	err = s.st.Tx(ctx, func(tx *sql.Tx) error {
		changed = false
		if err := s.holdHousehold(ctx, tx, found.userID); err != nil {
			return err
		}
		if err := s.holdLogin(ctx, tx, found.userID); err != nil {
			return err
		}
		sw, err := s.holdSwitch(ctx, tx, hash)
		if err != nil {
			return err
		}
		if sw.successor != "" {
			t, next, err = s.repeatSwitch(ctx, tx, sw, token, cookie)
			return err
		}
		if sw.viaCookie {
			if ok, err := s.cookieOf(ctx, tx, sw.parent, cookie); err != nil {
				return err
			} else if !ok {
				return errSwitchBrowser
			}
		}
		if sw.expires <= s.now().Unix() {
			return errSwitchExpired
		}
		sess, all, target, err := s.switchTarget(ctx, tx, sw.parent, sw.profileID)
		if errors.Is(err, errSwitchChanged) {
			return refuse(tx)
		}
		if err != nil {
			return err
		}
		if !bytes.Equal(pinState(sess, all, target), sw.pinState) {
			return refuse(tx)
		}
		sess.ViaCookie = sw.viaCookie
		if t, next, err = s.succeed(ctx, tx, sess, target, s.switchRefresh(token), func(successor string) error {
			var presented any
			if sw.viaCookie {
				presented = hashToken(cookie)
			}
			res, err := tx.ExecContext(ctx, `UPDATE profile_switches SET parent_id = NULL, successor_id = ?, parent_cookie = ?, committed_at = ?
				WHERE token_hash = ? AND parent_id = ?`, successor, presented, s.now().Unix(), hash, sw.parent)
			if err == nil && rowsNone(res) {
				err = errSwitchGone
			}
			return err
		}); err != nil {
			return err
		}
		ended = sw.parent
		return nil
	})
	if err == nil && changed {
		err = errSwitchChanged
	}
	if err != nil {
		return Tokens{}, nil, "", err
	}
	return t, next, ended, nil
}

// repeatSwitch gives the answer of a switch that was made again. The caller
// holds its session. A browser proves it is the one that switched with the
// cookie it had then, or the one the lost answer brought.
func (s *Service) repeatSwitch(ctx context.Context, tx *sql.Tx, sw profileSwitch, token, cookie string) (Tokens, *Session, error) {
	first := s.switchRefresh(token)
	if sw.viaCookie {
		had := hashToken(cookie)
		if !hmac.Equal(had, sw.parentCookie) && !hmac.Equal(had, hashToken(first)) {
			// Refreshed since: it is this browser's, and has newer cookies.
			if mine, err := s.cookieOf(ctx, tx, sw.successor, cookie); err != nil {
				return Tokens{}, nil, err
			} else if mine {
				return Tokens{}, nil, errSwitchCommitted
			}
			return Tokens{}, nil, errSwitchBrowser
		}
	}
	if !s.within(sw.committed) || !s.isCurrent(ctx, tx, sw.successor, first) {
		return Tokens{}, nil, errSwitchCommitted
	}
	sess, _, _, err := s.switchTarget(ctx, tx, sw.successor, sw.profileID)
	if err != nil {
		return Tokens{}, nil, err
	}
	var lastAuth, expires int64
	if err := tx.QueryRowContext(ctx, `SELECT method, last_auth_at, expires_at FROM sessions WHERE id = ?`, sess.ID).
		Scan(&sess.Method, &lastAuth, &expires); err != nil {
		return Tokens{}, nil, err
	}
	sess.LastAuthAt, sess.ViaCookie = time.Unix(lastAuth, 0), sw.viaCookie
	t := Tokens{SessionID: sess.ID, Refresh: first, RefreshExpires: time.Unix(expires, 0)}
	t.Access, t.AccessExpires, err = s.issueAccess(ctx, tx, sess.ID)
	return t, sess, err
}

// switchError answers for a switch that can't be confirmed. None is a 401:
// that says a session has ended, never what became of a switch.
func (s *Service) switchError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errSwitchGone), errors.Is(err, errSessionEnded):
		httpapi.Error(w, http.StatusNotFound, "switch_not_found", "that switch isn't waiting: it was canceled, or its sign-in has ended")
	case errors.Is(err, errSwitchExpired):
		httpapi.Error(w, http.StatusGone, "switch_expired", "that switch waited too long; choose the profile again")
	case errors.Is(err, errSwitchChanged):
		httpapi.Error(w, http.StatusConflict, "switch_changed", "the household has changed; choose the profile again")
	case errors.Is(err, errSwitchCommitted):
		httpapi.Error(w, http.StatusConflict, "switch_committed", "that switch is done")
	case errors.Is(err, errSwitchBrowser):
		httpapi.Error(w, http.StatusForbidden, "switch_not_yours", "that switch belongs to another browser")
	default:
		s.authError(w, err)
	}
}

// switchToken reads a request's switch token and, for a request a browser
// may have made, its refresh cookie. A request with cookies needs the CSRF
// header. On failure it has answered.
func (s *Service) switchToken(w http.ResponseWriter, r *http.Request) (token, cookie string, ok bool) {
	var req SwitchTokenRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return "", "", false
	}
	if c, err := s.readCookie(r, refreshCookie); err == nil && c.Value != "" {
		if !csrfOK(r) {
			csrfError(w)
			return "", "", false
		}
		cookie = c.Value
	}
	if !strings.HasPrefix(req.SwitchToken, switchPrefix) {
		s.switchError(w, errSwitchGone)
		return "", "", false
	}
	return req.SwitchToken, cookie, true
}

func (s *Service) confirmSwitchHandler(w http.ResponseWriter, r *http.Request) {
	token, cookie, ok := s.switchToken(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	t, next, ended, err := s.confirmSwitch(ctx, token, cookie)
	if err != nil {
		s.switchError(w, err)
		return
	}
	if ended != "" {
		s.log.Info("profile switched", "user_id", next.UserID, "old_session_id", ended, "session_id", t.SessionID, "to_profile", next.ProfileID)
		if s.onReplaced != nil {
			s.onReplaced(ended)
		}
	}
	u, err := s.loadUser(ctx, s.st.R, next.UserID)
	if err != nil {
		s.authError(w, err)
		return
	}
	me, err := s.buildMe(ctx, u, next)
	if errors.Is(err, errNotHousehold) {
		err = errSwitchGone // the profile was removed right after, and the new session with it
	}
	if err != nil {
		s.switchError(w, err)
		return
	}
	s.writeTokensMe(w, t, next.ViaCookie, me)
}

// cancelSwitchHandler makes sure a prepared switch can't happen anymore, or
// says that it has. It touches that switch alone.
func (s *Service) cancelSwitchHandler(w http.ResponseWriter, r *http.Request) {
	token, _, ok := s.switchToken(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	hash := hashToken(token)
	status := SwitchUnknown
	found, err := readSwitch(ctx, s.st.W, hash)
	if err == nil {
		err = s.st.Tx(ctx, func(tx *sql.Tx) error {
			if err := s.holdHousehold(ctx, tx, found.userID); err != nil {
				return err
			}
			sw, err := s.holdSwitch(ctx, tx, hash)
			if err != nil {
				return err
			}
			if sw.successor != "" {
				status = SwitchCommitted
				return nil
			}
			status = SwitchCanceled
			_, err = tx.ExecContext(ctx, `DELETE FROM profile_switches WHERE token_hash = ?`, hash)
			return err
		})
	}
	if err != nil && !errors.Is(err, errSwitchGone) {
		s.authError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, SwitchCancelResponse{Status: status})
}
