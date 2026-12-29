package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
)

// codeAlphabet has no 0/O or 1/I, so a code read off a TV can't be misread.
// Its 32 letters make each character exactly 5 random bits.
const codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

const codeLen = 8 // 40 bits, shown as XXXX-XXXX

func newCode() string {
	b := make([]byte, codeLen)
	rand.Read(b)
	for i := range b {
		b[i] = codeAlphabet[b[i]%byte(len(codeAlphabet))]
	}
	return string(b[:4]) + "-" + string(b[4:])
}

// normalizeCode accepts a code as typed: any case, with or without the
// dash or spaces. It returns "" if it can't be a code.
func normalizeCode(s string) string {
	s = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(s))
	if len(s) != codeLen || strings.Trim(s, codeAlphabet) != "" {
		return ""
	}
	return s
}

// codeHash is a keyed hash: 40 bits is too few for a plain hash to hide
// the code from someone holding a copy of the database.
func (s *Service) codeHash(normalized string) []byte {
	m := hmac.New(sha256.New, s.keys.code)
	m.Write([]byte(normalized))
	return m.Sum(nil)
}

// PairStartRequest is POST /api/v1/auth/pair/start, from a TV.
type PairStartRequest struct {
	DeviceName string `json:"device_name"`
	DeviceKind string `json:"device_kind"`
}

// PairStartResponse: the TV shows Code, and polls with DeviceSecret every
// Interval seconds until approved or ExpiresIn seconds pass.
type PairStartResponse struct {
	Code         string `json:"code"`
	DeviceSecret string `json:"device_secret"`
	ExpiresIn    int    `json:"expires_in"`
	Interval     int    `json:"interval"`
}

func (s *Service) pairStartHandler(w http.ResponseWriter, r *http.Request) {
	var req PairStartRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if ok, wait := s.pairStart.take(addrKey(clientAddr(r, s.cfg.TrustedProxies))); !ok {
		s.rateLimited(w, wait)
		return
	}
	now := s.now()
	secret := devicePrefix + id.Token(32)
	var code string
	var err error
	for range 5 { // a fresh code on the rare collision with a live one
		code = newCode()
		_, err = s.st.W.ExecContext(r.Context(), `INSERT INTO pairings
			(id, code_hash, secret_hash, device_name, device_kind, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			id.New(), s.codeHash(normalizeCode(code)), hashToken(secret), clip(req.DeviceName, 100), clip(req.DeviceKind, 40),
			now.Unix(), now.Add(PairingTTL).Unix())
		if err == nil || !strings.Contains(err.Error(), "UNIQUE") {
			break
		}
	}
	if err != nil {
		s.authError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, PairStartResponse{
		Code: code, DeviceSecret: secret,
		ExpiresIn: int(PairingTTL / time.Second), Interval: int(PairingInterval / time.Second),
	})
}

// PairCodeRequest is POST /api/v1/auth/pair/lookup and /pair/approve.
type PairCodeRequest struct {
	Code string `json:"code"`
}

// PairDevice is the TV a code belongs to, shown before approving.
type PairDevice struct {
	DeviceName string `json:"device_name"`
	DeviceKind string `json:"device_kind"`
	ExpiresIn  int    `json:"expires_in"`
}

// pairCode reads and rate-limits a code from a signed-in user. On failure
// it has written the response.
func (s *Service) pairCode(w http.ResponseWriter, r *http.Request) (hash []byte, undo func(), ok bool) {
	var req PairCodeRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return nil, nil, false
	}
	return s.pairCodeOf(w, r, req.Code)
}

// pairCodeOf is pairCode for a code already read.
func (s *Service) pairCodeOf(w http.ResponseWriter, r *http.Request, typed string) (hash []byte, undo func(), ok bool) {
	user, addr := UserFrom(r.Context()).ID, addrKey(clientAddr(r, s.cfg.TrustedProxies))
	if ok, wait := s.pairByAddr.take(addr); !ok {
		s.rateLimited(w, wait)
		return nil, nil, false
	}
	if ok, wait := s.pairByUser.take(user); !ok {
		s.rateLimited(w, wait)
		return nil, nil, false
	}
	undo = func() { s.pairByAddr.give(addr); s.pairByUser.give(user) }
	code := normalizeCode(typed)
	if code == "" {
		httpapi.Error(w, http.StatusNotFound, "pairing_not_found", "no TV is waiting with that code")
		return nil, nil, false
	}
	return s.codeHash(code), undo, true
}

func (s *Service) pairLookup(w http.ResponseWriter, r *http.Request) {
	hash, undo, ok := s.pairCode(w, r)
	if !ok {
		return
	}
	var d PairDevice
	var expires int64
	err := s.st.R.QueryRowContext(r.Context(), `SELECT device_name, device_kind, expires_at FROM pairings
		WHERE code_hash = ? AND status = 'pending' AND expires_at > ?`, hash, s.now().Unix()).
		Scan(&d.DeviceName, &d.DeviceKind, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		s.pairMiss(w, r, hash)
		return
	}
	if err != nil {
		s.authError(w, err)
		return
	}
	undo()
	d.ExpiresIn = int(expires - s.now().Unix())
	httpapi.JSON(w, http.StatusOK, d)
}

// pairExpiredMessage is what a person entering an expired code is told:
// that it expired, and how to get a new one.
const pairExpiredMessage = "That code has expired. On the TV, go back and open sign-in again for a new code, then enter the new one here."

// pairMiss answers a code no TV is waiting with: 410 "pairing_expired"
// when it was a real code that ran out or was canceled (the TV left its
// sign-in screen), else 404 "pairing_not_found".
func (s *Service) pairMiss(w http.ResponseWriter, r *http.Request, hash []byte) {
	var expired bool
	err := s.st.R.QueryRowContext(r.Context(), `SELECT 1 FROM pairings WHERE code_hash = ? AND status = 'pending' AND expires_at <= ?`,
		hash, s.now().Unix()).Scan(&expired)
	if err == nil && expired {
		httpapi.Error(w, http.StatusGone, "pairing_expired", pairExpiredMessage)
		return
	}
	httpapi.Error(w, http.StatusNotFound, "pairing_not_found", "no TV is waiting with that code")
}

func (s *Service) pairApprove(w http.ResponseWriter, r *http.Request) {
	var req PairApproveProfiles
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	// Only a grown-up approves a TV; a kids grant names the kids profile
	// it starts on (server/docs/profiles.md "Pairing").
	if s.RefuseKids(w, r) {
		return
	}
	grant, startOn, ok := s.pairGrant(w, r, req)
	if !ok {
		return
	}
	hash, undo, ok := s.pairCodeOf(w, r, req.Code)
	if !ok {
		return
	}
	u := UserFrom(r.Context())
	var d PairDevice
	var expires int64
	// The TV inherits the approving session's sign-in time, so pairing
	// can't make a session fresher (for admin actions) than its approver.
	sess := SessionFrom(r.Context())
	approverAuth := sess.LastAuthAt.Unix()
	// The approving session must still exist as the row changes: one ended
	// meanwhile (a password change, a sign-out everywhere) approves nothing,
	// so a pairing can't outlive the revocation that raced it.
	err := s.st.Tx(r.Context(), func(tx *sql.Tx) error {
		if err := s.holdHousehold(r.Context(), tx, u.ID); err != nil {
			return err
		}
		if grant == GrantHousehold {
			var err error
			if startOn, err = s.approverProfile(r.Context(), tx, sess.ID, u.ID); err != nil {
				return err
			}
		}
		return tx.QueryRowContext(r.Context(), `UPDATE pairings SET status = 'approved', user_id = ?, approved_at = ?, approver_auth_at = ?,
		device_grant = ?, profile_id = ?
		WHERE code_hash = ? AND status = 'pending' AND expires_at > ?
		AND EXISTS (SELECT 1 FROM sessions WHERE id = ? AND user_id = ? AND expires_at > ?)
		RETURNING device_name, device_kind, expires_at`, u.ID, s.now().Unix(), approverAuth, nullable(grant), nullable(startOn),
			hash, s.now().Unix(), sess.ID, u.ID, s.now().Unix()).
			Scan(&d.DeviceName, &d.DeviceKind, &expires)
	})
	if errors.Is(err, sql.ErrNoRows) {
		s.pairMiss(w, r, hash)
		return
	}
	if errors.Is(err, errKidsApproval) {
		httpapi.Error(w, http.StatusForbidden, "kids_profile", "a kids profile can't do this; ask a grown-up")
		return
	}
	if err != nil {
		s.authError(w, err)
		return
	}
	undo()
	d.ExpiresIn = int(expires - s.now().Unix())
	s.log.Info("pairing approved", "user_id", u.ID, "device_name", d.DeviceName, "grant", grant)
	httpapi.JSON(w, http.StatusOK, d)
}

// PairPollRequest is POST /api/v1/auth/pair/poll, from the TV.
type PairPollRequest struct {
	DeviceSecret string `json:"device_secret"`
}

// PairPending is the poll's answer until someone approves.
type PairPending struct {
	Status   string `json:"status"` // "pending"
	Interval int    `json:"interval"`
}

var errPairingUsed = errors.New("auth: pairing already used")

func (s *Service) pairPoll(w http.ResponseWriter, r *http.Request) {
	var req PairPollRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	now := s.now()
	// Unknown and still-pending secrets are answered from the read pool:
	// this route takes no sign-in, so a flood of polls mustn't queue on
	// the single write connection.
	var preStatus string
	var preExpires int64
	switch err := s.st.R.QueryRowContext(ctx, `SELECT status, expires_at FROM pairings WHERE secret_hash = ?`,
		hashToken(req.DeviceSecret)).Scan(&preStatus, &preExpires); {
	case errors.Is(err, sql.ErrNoRows):
		httpapi.Error(w, http.StatusNotFound, "pairing_not_found", "unknown device secret; start again")
		return
	case err == nil && preStatus == "pending" && preExpires > now.Unix():
		httpapi.JSON(w, http.StatusOK, PairPending{Status: "pending", Interval: int(PairingInterval / time.Second)})
		return
	}
	var (
		t      Tokens
		u      *User
		status string
	)
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		var (
			pid, deviceName, deviceKind string
			userID, grant, startOn      sql.NullString
			approverAuth                sql.NullInt64
			expires                     int64
		)
		err := tx.QueryRowContext(ctx, `SELECT id, status, user_id, approver_auth_at, device_name, device_kind, expires_at,
			device_grant, profile_id
			FROM pairings WHERE secret_hash = ?`, hashToken(req.DeviceSecret)).
			Scan(&pid, &status, &userID, &approverAuth, &deviceName, &deviceKind, &expires, &grant, &startOn)
		if err != nil {
			return err
		}
		switch {
		case status == "released":
			return errPairingUsed
		case expires <= now.Unix():
			return errPairingExpired
		case status == "pending":
			return nil
		}
		// Approved: release, exactly once.
		if err := s.holdHousehold(ctx, tx, userID.String); err != nil {
			return err
		}
		// Keep the switch lock order (household, login, then the pairing).
		if err := s.holdLogin(ctx, tx, userID.String); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE pairings SET status = 'released' WHERE id = ? AND status = 'approved'`, pid)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			// Collected by another poll, or revoked, since it was read.
			return errPairingUsed
		}
		profileID, err := s.pairStartProfile(ctx, tx, userID.String, grant.String, startOn.String)
		if err != nil {
			return err
		}
		t, err = s.createSession(ctx, tx, newSession{
			userID: userID.String, method: MethodPairing, deviceName: deviceName, deviceKind: deviceKind,
			authAt: time.Unix(approverAuth.Int64, 0), profileID: profileID, grant: grant.String,
		})
		if err != nil {
			return err
		}
		u, err = s.loadUser(ctx, tx, userID.String)
		return err
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		httpapi.Error(w, http.StatusNotFound, "pairing_not_found", "unknown device secret; start again")
	case errors.Is(err, errPairingUsed):
		httpapi.Error(w, http.StatusGone, "pairing_used", "this pairing has already been used; start again")
	case errors.Is(err, errPairingExpired):
		httpapi.Error(w, http.StatusGone, "pairing_expired", "the code expired; start again")
	case errors.Is(err, errStartGone):
		httpapi.Error(w, http.StatusGone, "pairing_expired", "the profile this was approved from is gone; start again")
	case errors.Is(err, errNoKidsLeft):
		httpapi.Error(w, http.StatusGone, "pairing_expired", "the household has no kids profile any more; start again")
	case err != nil:
		s.authError(w, err)
	case status == "pending":
		httpapi.JSON(w, http.StatusOK, PairPending{Status: "pending", Interval: int(PairingInterval / time.Second)})
	default:
		s.log.Info("signed in", "user_id", u.ID, "session_id", t.SessionID, "method", MethodPairing)
		// A paired TV is never an admin (see Session.Paired).
		tv := *u
		tv.IsAdmin = false
		s.writeTokens(w, t, false, &tv, "approved")
	}
}

var errPairingExpired = errors.New("auth: pairing expired")

// pairCancel is POST /api/v1/auth/pair/cancel, from the TV as it leaves
// its sign-in screen: the code lasts only while it is on screen. A canceled code can't be approved, and
// entering it says it expired. Answers 204 whether or not there was one.
func (s *Service) pairCancel(w http.ResponseWriter, r *http.Request) {
	var req PairPollRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if req.DeviceSecret != "" {
		if _, err := s.st.W.ExecContext(r.Context(), `UPDATE pairings SET expires_at = ?
			WHERE secret_hash = ? AND status = 'pending' AND expires_at > ?`,
			s.now().Unix(), hashToken(req.DeviceSecret), s.now().Unix()); err != nil {
			s.authError(w, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
