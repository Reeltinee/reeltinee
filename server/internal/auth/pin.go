package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// A person's optional PIN for "Who's watching?" on a shared TV.
//
// A TV that holds several people's sessions asks for a person's PIN before
// it switches to them. The server keeps the PIN, hashed like a password, so
// the same PIN works on every TV, and checks it, counting wrong guesses per
// person. A kids profile has no PIN: switching to a child is never asked.
//
// The PIN guards the remote, not the device: the TV already holds each
// person's tokens. It stops someone picking up the remote from walking into
// another person's profile, which is what a household asks of it.

// PINLen is how many digits a PIN has.
const PINLen = 4

// PINRequest is PUT /api/v1/me/pin. A null or absent pin turns the PIN off.
type PINRequest struct {
	PIN        *string `json:"pin"`
	CurrentPIN string  `json:"current_pin"`
}

// PINVerifyRequest is POST /api/v1/me/pin/verify.
type PINVerifyRequest struct {
	PIN string `json:"pin"`
}

// ValidPIN says whether p is exactly PINLen ASCII digits.
func ValidPIN(p string) bool {
	if len(p) != PINLen {
		return false
	}
	for i := 0; i < len(p); i++ {
		if p[i] < '0' || p[i] > '9' {
			return false
		}
	}
	return true
}

var errNoProfile = errors.New("auth: the session's profile is gone")

// rowsNone reports whether an update changed no row.
func rowsNone(res sql.Result) bool {
	n, err := res.RowsAffected()
	return err == nil && n == 0
}

// pinHashCtx is the session's active profile's PIN hash, outside a request.
func (s *Service) pinHashCtx(ctx context.Context, sess *Session, _ string) (string, error) {
	var hash string
	err := s.st.R.QueryRowContext(ctx, `SELECT COALESCE(pin_hash, '') FROM profiles WHERE id = ?`, sess.ProfileID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return hash, err
}

// pinHash is the profile's stored PIN hash, "" when it has none.
func (s *Service) pinHash(r *http.Request, profileID string) (string, error) {
	var hash string
	err := s.st.R.QueryRowContext(r.Context(), `SELECT COALESCE(pin_hash, '') FROM profiles WHERE id = ?`, profileID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return hash, err
}

// checkPIN spends one of the user's PIN tries and checks pin against hash.
// It writes the answer itself unless the PIN was right: a 429 when no try
// is left, a 503 when hashing is busy, a 403 wrong_pin for a wrong one.
// A right PIN gives the try back.
func (s *Service) checkPIN(w http.ResponseWriter, r *http.Request, userID, hash, pin string) bool {
	// With profiles on, wrong guesses are the device's (profiles.go).
	if sess := SessionFrom(r.Context()); s.cfg.Profiles && sess != nil {
		return s.checkPINAny(w, r, sess, []string{hash}, pin)
	}
	if ok, wait := s.pinByUser.take(userID); !ok {
		s.rateLimited(w, wait)
		return false
	}
	ok, _, err := VerifyPassword(r.Context(), pin, hash)
	if errors.Is(err, ErrBusy) || r.Context().Err() != nil {
		s.pinByUser.give(userID)
		s.busy(w)
		return false
	}
	if err != nil {
		s.log.Error("stored PIN hash unreadable", "user_id", userID, "err", err)
	}
	if !ok {
		s.log.Info("wrong PIN", "user_id", userID, "addr", clientAddr(r, s.cfg.TrustedProxies))
		httpapi.Error(w, http.StatusForbidden, "wrong_pin", "wrong PIN")
		return false
	}
	s.pinByUser.give(userID)
	return true
}

// verifyPIN answers 204 when pin is the caller's PIN, or they have none.
func (s *Service) verifyPIN(w http.ResponseWriter, r *http.Request) {
	var req PINVerifyRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	u := UserFrom(r.Context())
	hash, err := s.pinHash(r, ProfileFrom(r.Context()))
	if err != nil {
		s.authError(w, err)
		return
	}
	if hash == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !ValidPIN(req.PIN) {
		// Not a guess worth counting, but not a pass either.
		httpapi.Error(w, http.StatusForbidden, "wrong_pin", "wrong PIN")
		return
	}
	if s.checkPIN(w, r, u.ID, hash, req.PIN) {
		w.WriteHeader(http.StatusNoContent)
	}
}

// setPIN sets, changes or turns off the caller's PIN. Changing or turning
// off a PIN asks for the current one, except in a session signed in with a
// password or the provider (not a paired TV): that is how a person who
// forgot it resets it, from the web app. A kids profile can't have one.
func (s *Service) setPIN(w http.ResponseWriter, r *http.Request) {
	var req PINRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	u, sess := UserFrom(r.Context()), SessionFrom(r.Context())
	if req.PIN != nil && !ValidPIN(*req.PIN) {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "a PIN is 4 digits")
		return
	}
	if s.cfg.Profiles {
		s.setActivePIN(w, r, req)
		return
	}
	if req.PIN != nil && s.restricted != nil && s.restricted(r.Context(), u.ID, u.IsAdmin) {
		httpapi.Error(w, http.StatusForbidden, "kids_no_pin", "a kids profile doesn't have a PIN")
		return
	}
	profileID := ProfileFrom(r.Context())
	hash, err := s.pinHash(r, profileID)
	if err != nil {
		s.authError(w, err)
		return
	}
	if hash != "" && sess.Paired() {
		if !ValidPIN(req.CurrentPIN) {
			httpapi.Error(w, http.StatusForbidden, "wrong_pin", "the current PIN is needed to change it")
			return
		}
		if !s.checkPIN(w, r, u.ID, hash, req.CurrentPIN) {
			return
		}
	}
	if req.PIN == nil {
		if _, err := s.st.W.ExecContext(r.Context(), `UPDATE profiles SET pin_hash = NULL, pin_updated_at = ? WHERE id = ?`,
			s.now().Unix(), profileID); err != nil {
			s.authError(w, err)
			return
		}
		s.log.Info("PIN turned off", "user_id", u.ID, "session_id", sess.ID)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	newHash, err := HashPassword(r.Context(), *req.PIN)
	if err != nil {
		s.busy(w)
		return
	}
	if res, err := s.st.W.ExecContext(r.Context(), `UPDATE profiles SET pin_hash = ?, pin_updated_at = ? WHERE id = ?`,
		newHash, s.now().Unix(), profileID); err != nil || rowsNone(res) {
		if err == nil {
			err = errNoProfile
		}
		s.authError(w, err)
		return
	}
	s.log.Info("PIN set", "user_id", u.ID, "session_id", sess.ID)
	w.WriteHeader(http.StatusNoContent)
}
