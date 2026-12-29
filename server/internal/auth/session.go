package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"errors"
	"time"

	"github.com/reeltinee/reeltinee/internal/id"
)

var b32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// Token prefixes say what a token is, for people and secret scanners.
const (
	accessPrefix  = "ka_"
	refreshPrefix = "kr_"
	devicePrefix  = "kd_"
)

var (
	errInvalidToken = errors.New("auth: invalid or expired token")
	errTokenReused  = errors.New("auth: refresh token reused")
	errDisabled     = errors.New("auth: account disabled")
)

// IsAdminSQL is an SQL expression that is 1 when the row u of users is an
// admin, by flag or by group.
const IsAdminSQL = isAdminSQL

// isAdminSQL is 1 when user u is an admin, by flag or by group.
const isAdminSQL = `(u.is_admin = 1 OR EXISTS (
	SELECT 1 FROM group_members gm JOIN groups g ON g.id = gm.group_id
	WHERE gm.user_id = u.id AND CAST(json_extract(g.policy, '$.admin') AS INTEGER) = 1))`

// Tokens are what a sign-in hands a device.
type Tokens struct {
	SessionID      string
	Access         string
	AccessExpires  time.Time
	Refresh        string
	RefreshExpires time.Time
}

// newSession describes a session to create.
type newSession struct {
	userID, method         string
	deviceName, deviceKind string
	authAt                 time.Time
	// createdAt is when the device first signed in, kept across profile
	// switches; zero is now.
	createdAt time.Time
	// profileID is the active profile, "" for the login's default; grant a
	// paired TV's (GrantHousehold, GrantKids), "" for none; lineage the
	// first session a switch replaced, "" for this one.
	profileID, grant, lineage string
	// refresh is the first refresh token, "" for a new random one.
	refresh string
}

// nullable is s, or NULL for "".
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// holdHousehold keeps login userID's household as it is until tx ends. An
// admin's household merge holds the same row for itself while it ends every
// sign-in there (internal/api endSignIns), so what makes a sign-in out of
// another (approving a pairing, collecting one, switching profiles) takes
// this first and reads what it goes by afterwards: it finishes before the
// merge, which then ends it, or finds what it went by gone. Taken before
// any other row, it can't deadlock with the merge. SQLite has one writer.
func (s *Service) holdHousehold(ctx context.Context, tx *sql.Tx, userID string) error {
	if !s.st.Postgres {
		return nil
	}
	// A household that was merged away while this waited gives no row: the
	// next look finds the one the login is in now.
	for range 3 {
		var hh string
		err := tx.QueryRowContext(ctx, `SELECT h.id FROM household_logins hl JOIN households h ON h.id = hl.household_id
			WHERE hl.user_id = ? FOR SHARE OF h`, userID).Scan(&hh)
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return nil // a login the upgrade hasn't reached
}

// createSession starts a session in tx and returns its first tokens.
func (s *Service) createSession(ctx context.Context, tx *sql.Tx, ns newSession) (Tokens, error) {
	now := s.now()
	t := Tokens{
		SessionID:      id.New(),
		Refresh:        refreshPrefix + id.Token(32),
		RefreshExpires: now.Add(RefreshTTL),
	}
	if ns.refresh != "" {
		t.Refresh = ns.refresh
	}
	created := now
	if !ns.createdAt.IsZero() {
		created = ns.createdAt
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO sessions
		(id, user_id, method, device_name, device_kind, created_at, last_seen_at, expires_at, last_auth_at,
		active_profile_id, device_grant, lineage_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.SessionID, ns.userID, ns.method, clip(ns.deviceName, 100), clip(ns.deviceKind, 40),
		created.Unix(), now.Unix(), t.RefreshExpires.Unix(), ns.authAt.Unix(),
		nullable(ns.profileID), nullable(ns.grant), nullable(ns.lineage))
	if err != nil {
		return Tokens{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO refresh_tokens (hash, session_id, issued_at) VALUES (?, ?, ?)`,
		hashToken(t.Refresh), t.SessionID, now.Unix()); err != nil {
		return Tokens{}, err
	}
	t.Access, t.AccessExpires, err = s.issueAccess(ctx, tx, t.SessionID)
	return t, err
}

func (s *Service) issueAccess(ctx context.Context, tx *sql.Tx, sessionID string) (string, time.Time, error) {
	tok := accessPrefix + id.Token(32)
	exp := s.now().Add(AccessTTL)
	_, err := tx.ExecContext(ctx, `INSERT INTO access_tokens (hash, session_id, expires_at) VALUES (?, ?, ?)`,
		hashToken(tok), sessionID, exp.Unix())
	return tok, exp, err
}

// successor is the refresh token that replaces t. Deriving it, rather than
// drawing a random one, lets a retry inside the grace window be given the
// same successor without storing it.
func (s *Service) successor(t string) string {
	m := hmac.New(sha256.New, s.keys.refresh)
	m.Write([]byte(t))
	return refreshPrefix + b32.EncodeToString(m.Sum(nil))
}

// sessionForRefresh finds the live session a refresh token belongs to, and
// its user, without changing anything, so an OIDC re-check can run before
// rotating.
func (s *Service) sessionForRefresh(ctx context.Context, refresh string) (sid, userID string, err error) {
	err = s.st.R.QueryRowContext(ctx, `SELECT s.id, s.user_id FROM refresh_tokens r JOIN sessions s ON s.id = r.session_id
		WHERE r.hash = ? AND s.expires_at > ?`, hashToken(refresh), s.now().Unix()).Scan(&sid, &userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", errInvalidToken
	}
	return sid, userID, err
}

// rotate exchanges a refresh token for new tokens. A rotated token presented
// again after RefreshGrace ends the session and returns errTokenReused.
func (s *Service) rotate(ctx context.Context, refresh string) (Tokens, error) {
	var t Tokens
	reused := false
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		var (
			sid      string
			rotated  sql.NullInt64
			expires  int64
			disabled bool
			revoked  sql.NullInt64
		)
		// The session first, before what is read of it: a profile switch
		// that is replacing it is waited for, not raced.
		err := tx.QueryRowContext(ctx, `SELECT session_id FROM refresh_tokens WHERE hash = ?`, hashToken(refresh)).Scan(&sid)
		if errors.Is(err, sql.ErrNoRows) {
			return errInvalidToken
		}
		if err != nil {
			return err
		}
		if err := s.holdSession(ctx, tx, sid); err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT r.session_id, r.rotated_at, s.expires_at, u.disabled, u.oidc_revoked_at
			FROM refresh_tokens r JOIN sessions s ON s.id = r.session_id JOIN users u ON u.id = s.user_id
			WHERE r.hash = ?`, hashToken(refresh)).Scan(&sid, &rotated, &expires, &disabled, &revoked)
		if errors.Is(err, sql.ErrNoRows) {
			return errInvalidToken
		}
		if err != nil {
			return err
		}
		// Only now: waiting for the writer or the session takes time.
		now := s.now()
		if expires <= now.Unix() {
			return errInvalidToken // Run's cleanup deletes it
		}
		if disabled {
			return errDisabled
		}
		if revoked.Valid {
			return errSessionEnded
		}
		next := s.successor(refresh)
		switch {
		case !rotated.Valid:
			if _, err := tx.ExecContext(ctx, `UPDATE refresh_tokens SET rotated_at = ? WHERE hash = ?`,
				now.Unix(), hashToken(refresh)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO refresh_tokens (hash, session_id, issued_at) VALUES (?, ?, ?)`,
				hashToken(next), sid, now.Unix()); err != nil {
				return err
			}
		case now.Sub(time.Unix(rotated.Int64, 0)) <= RefreshGrace && s.isCurrent(ctx, tx, sid, next):
			// A retry: hand out the same successor again, as long as no one
			// has used it yet. If someone has, this is a second copy at work.
		default:
			reused = true
			_, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, sid)
			t.SessionID = sid
			return err
		}
		t.SessionID, t.Refresh = sid, next
		t.RefreshExpires = now.Add(RefreshTTL)
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET expires_at = ?, last_seen_at = ? WHERE id = ?`,
			t.RefreshExpires.Unix(), now.Unix(), sid); err != nil {
			return err
		}
		t.Access, t.AccessExpires, err = s.issueAccess(ctx, tx, sid)
		return err
	})
	if err == nil && reused {
		// Committed the deletion; now report it.
		s.log.Warn("refresh token reused; session ended", "session_id", t.SessionID)
		return Tokens{}, errTokenReused
	}
	return t, err
}

// isCurrent reports whether refresh is session sid's current, unused token.
func (s *Service) isCurrent(ctx context.Context, tx *sql.Tx, sid, refresh string) bool {
	var current bool
	err := tx.QueryRowContext(ctx, `SELECT rotated_at IS NULL FROM refresh_tokens WHERE hash = ? AND session_id = ?`,
		hashToken(refresh), sid).Scan(&current)
	return err == nil && current
}

// sessionProfileJoin and sessionProfileCols read a session s's active
// profile (its own, else its login u's default), household, profile kind,
// device grant and lineage. A login with no household (none before the
// upgrade has run for it) runs as a grown-up profile with its own id.
const (
	sessionProfileJoin = `LEFT JOIN household_logins hl ON hl.user_id = s.user_id
		LEFT JOIN profiles p ON p.id = COALESCE(s.active_profile_id, hl.default_profile_id)`
	sessionProfileCols = `COALESCE(p.id, s.user_id), COALESCE(p.household_id, ''), COALESCE(p.kind, 'grown_up'),
		COALESCE(s.device_grant, ''), COALESCE(s.lineage_id, s.id)`
)

// authenticate finds the user and session an access token belongs to.
func (s *Service) authenticate(ctx context.Context, access string) (*User, *Session, error) {
	now := s.now().Unix()
	u := &User{}
	sess := &Session{}
	var (
		disabled           bool
		lastAuth, lastSeen int64
		oidcChecked        sql.NullInt64
		revoked            sql.NullInt64
	)
	// oidcChecked: when the provider last vouched for the user, NULL if
	// they have no OIDC identity.
	// The session's active profile: the one it switched to, or its login's
	// default (server/docs/profiles.md).
	err := s.st.R.QueryRowContext(ctx, `SELECT s.id, s.method, s.last_auth_at, s.last_seen_at,
		(SELECT min(checked_at) FROM identities WHERE user_id = u.id), u.oidc_revoked_at,
		u.id, u.username, u.display_name, u.email, u.disabled, `+isAdminSQL+`,
		`+sessionProfileCols+`
		FROM access_tokens a JOIN sessions s ON s.id = a.session_id JOIN users u ON u.id = s.user_id
		`+sessionProfileJoin+`
		WHERE a.hash = ? AND a.expires_at > ? AND s.expires_at > ?`, hashToken(access), now, now).
		Scan(&sess.ID, &sess.Method, &lastAuth, &lastSeen, &oidcChecked, &revoked,
			&u.ID, &u.Username, &u.DisplayName, &u.Email, &disabled, &u.IsAdmin,
			&sess.ProfileID, &sess.HouseholdID, &sess.ProfileKind, &sess.Grant, &sess.Lineage)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, errInvalidToken
	}
	if err != nil {
		return nil, nil, err
	}
	if disabled {
		return nil, nil, errDisabled
	}
	if revoked.Valid {
		return nil, nil, errSessionEnded
	}
	sess.UserID = u.ID
	sess.LastAuthAt = time.Unix(lastAuth, 0)
	sess.lastSeen = time.Unix(lastSeen, 0)
	if oidcChecked.Valid {
		sess.linked, sess.oidcChecked = true, time.Unix(oidcChecked.Int64, 0)
	}
	return u, sess, nil
}

// touch records that a session was used, at most once a minute.
func (s *Service) touch(ctx context.Context, sess *Session) {
	now := s.now()
	if now.Sub(sess.lastSeen) < lastSeenEvery {
		return
	}
	if _, err := s.st.W.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE id = ?`, now.Unix(), sess.ID); err != nil {
		s.log.Warn("session last seen", "session_id", sess.ID, "err", err)
	}
}

// endSession deletes a session, and with it its tokens.
func (s *Service) endSession(ctx context.Context, sessionID string) error {
	_, err := s.st.W.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, sessionID)
	return err
}

// loadUser reads a user for a response.
func (s *Service) loadUser(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, userID string) (*User, error) {
	u := &User{}
	err := q.QueryRowContext(ctx, `SELECT u.id, u.username, u.display_name, u.email, `+isAdminSQL+`
		FROM users u WHERE u.id = ?`, userID).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.IsAdmin)
	return u, err
}

// clip shortens s to at most n bytes without splitting a character.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}
