package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// Register adds the sign-in and /me endpoints to api.
func (s *Service) Register(api *httpapi.Server) {
	api.SignInMethods = s.Methods
	if s.oidc != nil {
		api.OIDCName = s.cfg.OIDC.Name
	}
	api.HandleFunc("POST /api/v1/auth/login", s.login)
	api.HandleFunc("POST /api/v1/auth/refresh", s.refresh)
	api.HandleFunc("POST /api/v1/auth/logout", s.logout)
	api.HandleFunc("GET /api/v1/auth/oidc/start", s.oidcStart)
	api.HandleFunc("GET /api/v1/auth/oidc/callback", s.oidcCallback)
	api.HandleFunc("POST /api/v1/auth/pair/start", s.pairStartHandler)
	api.HandleFunc("POST /api/v1/auth/pair/poll", s.pairPoll)
	api.HandleFunc("POST /api/v1/auth/pair/cancel", s.pairCancel)
	api.Handle("POST /api/v1/auth/pair/lookup", s.RequireUser(http.HandlerFunc(s.pairLookup)))
	api.Handle("POST /api/v1/auth/pair/approve", s.RequireUser(http.HandlerFunc(s.pairApprove)))
	api.Handle("GET /api/v1/me", s.RequireUser(http.HandlerFunc(s.me)))
	api.Handle("POST /api/v1/me/password", s.RequireUser(http.HandlerFunc(s.changePassword)))
	api.Handle("PUT /api/v1/me/pin", s.RequireUser(http.HandlerFunc(s.setPIN)))
	api.Handle("POST /api/v1/me/pin/verify", s.RequireUser(http.HandlerFunc(s.verifyPIN)))
	api.Handle("GET /api/v1/me/devices", s.RequireUser(http.HandlerFunc(s.devices)))
	api.Handle("DELETE /api/v1/me/devices/{id}", s.RequireUser(http.HandlerFunc(s.deleteDevice)))
	s.registerProfiles(api)
}

// RequireUser serves h only to a signed-in user, whom h finds with UserFrom.
func (s *Service) RequireUser(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// An in-process call acting for a user (ActAs) has been checked already.
		if acting(r.Context()) {
			h.ServeHTTP(w, r)
			return
		}
		token, viaCookie, ok := s.accessToken(w, r)
		if !ok {
			return
		}
		u, sess, err := s.authenticate(r.Context(), token)
		if err == nil && sess.linked && s.now().Sub(sess.oidcChecked) >= OIDCRecheck {
			if err = s.recheckIfDue(r.Context(), u.ID, sess.oidcChecked); err == nil {
				// Groups, and so admin, may have changed.
				u, sess, err = s.authenticate(r.Context(), token)
			}
		}
		if err != nil {
			s.authError(w, err)
			return
		}
		sess.ViaCookie = viaCookie
		s.touch(r.Context(), sess)
		ctx := context.WithValue(r.Context(), userKey, u)
		ctx = context.WithValue(ctx, sessionKey, sess)
		h.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireAdmin serves h only to an admin who signed in within AdminReauth.
// An admin whose sign-in is older gets 403 "reauth_required" and should
// sign in again (for OIDC, /auth/oidc/start?reauth=1).
func (s *Service) RequireAdmin(h http.Handler) http.Handler {
	return s.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if acting(r.Context()) || !UserFrom(r.Context()).IsAdmin {
			httpapi.Error(w, http.StatusForbidden, "forbidden", "admins only")
			return
		}
		// An admin's login on a kids profile is a kids profile.
		if s.RefuseKids(w, r) {
			return
		}
		// A paired TV watches, records and keeps its own settings, never
		// admin, whoever approved it.
		if SessionFrom(r.Context()).Paired() {
			httpapi.Error(w, http.StatusForbidden, "forbidden", "a paired TV can't make admin changes; use a phone or computer")
			return
		}
		if s.now().Sub(SessionFrom(r.Context()).LastAuthAt) > AdminReauth {
			httpapi.Error(w, http.StatusForbidden, "reauth_required", "sign in again to make admin changes")
			return
		}
		h.ServeHTTP(w, r)
	}))
}

// accessToken finds the request's access token: the Authorization header
// if present, else the access cookie, which for unsafe methods needs the
// CSRF header too. On failure it has written the response.
func (s *Service) accessToken(w http.ResponseWriter, r *http.Request) (token string, viaCookie, ok bool) {
	if h := r.Header.Get("Authorization"); h != "" {
		scheme, tok, found := strings.Cut(h, " ")
		if !found || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(tok) == "" {
			unauthorized(w, "invalid_token", "malformed Authorization header")
			return "", false, false
		}
		return strings.TrimSpace(tok), false, true
	}
	c, err := s.readCookie(r, accessCookie)
	if err != nil || c.Value == "" {
		unauthorized(w, "unauthenticated", "sign in first")
		return "", false, false
	}
	if !csrfOK(r) {
		csrfError(w)
		return "", false, false
	}
	return c.Value, true, true
}

// csrfOK reports whether a cookie-authenticated request may proceed.
func csrfOK(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	return r.Header.Get(CSRFHeader) == "1" || r.Header.Get(legacyCSRFHeader) == "1"
}

func csrfError(w http.ResponseWriter) {
	httpapi.Error(w, http.StatusForbidden, "csrf_required", "cookie requests that change something need the "+CSRFHeader+": 1 header")
}

func unauthorized(w http.ResponseWriter, code, msg string) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="reeltinee"`)
	httpapi.Error(w, http.StatusUnauthorized, code, msg)
}

// authError answers a failed authentication.
func (s *Service) authError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errInvalidToken):
		unauthorized(w, "invalid_token", "token invalid or expired; refresh or sign in")
	case errors.Is(err, errTokenReused):
		unauthorized(w, "token_reused", "this sign-in was used elsewhere and has ended; sign in again")
	case errors.Is(err, errSessionEnded):
		unauthorized(w, "session_ended", "this sign-in has ended; sign in again")
	case errors.Is(err, errDisabled):
		httpapi.Error(w, http.StatusForbidden, "account_disabled", "this account is disabled")
	case errors.Is(err, context.Canceled):
		// The client went away; no one reads the answer.
		s.log.Debug("authentication abandoned by the client", "err", err)
	default:
		s.log.Error("authentication", "err", err)
		httpapi.Error(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

func (s *Service) busy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	httpapi.Error(w, http.StatusServiceUnavailable, "busy", "too many sign-ins at once; try again shortly")
}

func (s *Service) rateLimited(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
	httpapi.Error(w, http.StatusTooManyRequests, "rate_limited", "too many attempts; try again later")
}

// setSessionCookies gives a browser its tokens.
func (s *Service) setSessionCookies(w http.ResponseWriter, t Tokens) {
	http.SetCookie(w, s.cookie(accessCookie, t.Access, AccessTTL))
	http.SetCookie(w, s.cookie(refreshCookie, t.Refresh, RefreshTTL))
	s.clearLegacyCookies(w)
}

func (s *Service) clearSessionCookies(w http.ResponseWriter) {
	http.SetCookie(w, s.cookie(accessCookie, "", -1))
	http.SetCookie(w, s.cookie(refreshCookie, "", -1))
	s.clearLegacyCookies(w)
}

// clearLegacyCookies expires the session cookies' names before the rename.
func (s *Service) clearLegacyCookies(w http.ResponseWriter) {
	http.SetCookie(w, s.cookie(legacyCookie(accessCookie), "", -1))
	http.SetCookie(w, s.cookie(legacyCookie(refreshCookie), "", -1))
}

// cookie makes one of Reeltinee's cookies. All have Path=/, which the __Host-
// prefix requires; the refresh token, too, is only ever in an HttpOnly cookie.
func (s *Service) cookie(name, value string, maxAge time.Duration) *http.Cookie {
	c := &http.Cookie{
		Name: s.cookieName(name), Value: value, Path: "/",
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode,
	}
	if maxAge < 0 {
		c.MaxAge = -1
	} else {
		c.MaxAge = int(maxAge / time.Second)
	}
	return c
}

// cookieSession is the session a browser's refresh cookie names, if any,
// so a fresh sign-in in that browser can replace it.
func (s *Service) cookieSession(r *http.Request) string {
	c, err := s.readCookie(r, refreshCookie)
	if err != nil || c.Value == "" {
		return ""
	}
	sid, _, _ := s.sessionForRefresh(r.Context(), c.Value)
	return sid
}

// TokenResponse is what a sign-in, a refresh or an approved pairing returns.
// In cookie mode the tokens are in cookies and left out here.
type TokenResponse struct {
	// Status is "approved" from /auth/pair/poll, otherwise empty.
	Status           string `json:"status,omitempty"`
	TokenType        string `json:"token_type,omitempty"`
	AccessToken      string `json:"access_token,omitempty"`
	ExpiresIn        int    `json:"expires_in"`
	RefreshToken     string `json:"refresh_token,omitempty"`
	RefreshExpiresIn int    `json:"refresh_expires_in"`
	SessionID        string `json:"session_id"`
	User             *Me    `json:"user,omitempty"`
}

func (s *Service) writeTokens(w http.ResponseWriter, t Tokens, cookie bool, u *User, status string) {
	now := s.now()
	resp := TokenResponse{
		Status:           status,
		ExpiresIn:        int(t.AccessExpires.Sub(now) / time.Second),
		RefreshExpiresIn: int(t.RefreshExpires.Sub(now) / time.Second),
		SessionID:        t.SessionID,
	}
	if u != nil {
		resp.User = &Me{ID: u.ID, Username: u.Username, DisplayName: u.DisplayName, Email: u.Email, IsAdmin: u.IsAdmin}
	}
	if cookie {
		s.setSessionCookies(w, t)
	} else {
		resp.TokenType, resp.AccessToken, resp.RefreshToken = "Bearer", t.Access, t.Refresh
	}
	httpapi.JSON(w, http.StatusOK, resp)
}

// writeTokensMe is writeTokens with the full GET /me of the new session as
// user (a profile switch).
func (s *Service) writeTokensMe(w http.ResponseWriter, t Tokens, cookie bool, me *Me) {
	now := s.now()
	resp := TokenResponse{
		ExpiresIn:        int(t.AccessExpires.Sub(now) / time.Second),
		RefreshExpiresIn: int(t.RefreshExpires.Sub(now) / time.Second),
		SessionID:        t.SessionID,
		User:             me,
	}
	if cookie {
		s.setSessionCookies(w, t)
	} else {
		resp.TokenType, resp.AccessToken, resp.RefreshToken = "Bearer", t.Access, t.Refresh
	}
	httpapi.JSON(w, http.StatusOK, resp)
}

// LoginRequest is POST /api/v1/auth/login.
type LoginRequest struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	DeviceName string `json:"device_name"`
	DeviceKind string `json:"device_kind"`
	// Cookie asks for the tokens as cookies (the web app); the request then
	// needs the CSRF header.
	Cookie bool `json:"cookie"`
}

func (s *Service) login(w http.ResponseWriter, r *http.Request) {
	var req LoginRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if req.Cookie && r.Header.Get(CSRFHeader) != "1" && r.Header.Get(legacyCSRFHeader) != "1" {
		csrfError(w)
		return
	}
	if !s.passwordAllowed(r) {
		httpapi.Error(w, http.StatusForbidden, "password_login_disabled", "password sign-in is not offered here")
		return
	}
	if req.Username == "" || req.Password == "" {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "username and password are required")
		return
	}
	addr := clientAddr(r, s.cfg.TrustedProxies)
	userKey := strings.ToLower(req.Username)
	pairKey := userKey + "\x00" + addrKey(addr)
	for _, lim := range []struct {
		l   *limiter
		key string
	}{{s.loginByAddr, addrKey(addr)}, {s.loginByUserAddr, pairKey}, {s.loginByUser, userKey}} {
		if ok, wait := lim.l.take(lim.key); !ok {
			s.rateLimited(w, wait)
			return
		}
	}
	refund := func() {
		s.loginByAddr.give(addrKey(addr))
		s.loginByUserAddr.give(pairKey)
		s.loginByUser.give(userKey)
	}
	ctx := r.Context()
	var (
		userID, hash string
		disabled     bool
		revoked      sql.NullInt64
	)
	err := s.st.R.QueryRowContext(ctx, `SELECT u.id, u.disabled, u.oidc_revoked_at, p.hash FROM users u
		JOIN passwords p ON p.user_id = u.id WHERE u.username = ?`, req.Username).Scan(&userID, &disabled, &revoked, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		if _, _, err := VerifyPassword(ctx, req.Password, dummyHash()); err != nil {
			refund()
			s.busy(w)
			return
		}
		s.log.Info("sign-in failed", "addr", addr, "reason", "no such user")
		httpapi.Error(w, http.StatusUnauthorized, "invalid_credentials", "wrong username or password")
		return
	}
	if err != nil {
		s.authError(w, err)
		return
	}
	ok, rehash, err := VerifyPassword(ctx, req.Password, hash)
	if errors.Is(err, ErrBusy) || ctx.Err() != nil {
		refund()
		s.busy(w)
		return
	}
	if err != nil {
		s.log.Error("stored password hash unreadable", "user_id", userID, "err", err)
	}
	// A disabled account answers as a wrong password does, the attempt
	// spent: a right guess at its password must not show it is right.
	if !ok || disabled {
		reason := "wrong password"
		if ok {
			reason = "account disabled"
		}
		s.log.Info("sign-in failed", "addr", addr, "user_id", userID, "reason", reason)
		httpapi.Error(w, http.StatusUnauthorized, "invalid_credentials", "wrong username or password")
		return
	}
	refund()
	// A user linked to the OIDC provider is admitted on its word, password
	// or not: refused once, only an OIDC sign-in lets them back in.
	if !revoked.Valid {
		err = s.recheckUser(ctx, userID)
	}
	if revoked.Valid || errors.Is(err, errSessionEnded) {
		httpapi.Error(w, http.StatusForbidden, "oidc_reauth_required", "sign in with your identity provider first")
		return
	}
	if err != nil {
		s.authError(w, err)
		return
	}
	var newHash string
	if rehash {
		if newHash, err = HashPassword(ctx, req.Password); err != nil {
			newHash = "" // upgrade next time
		}
	}
	replace := ""
	if req.Cookie {
		replace = s.cookieSession(r)
	}
	var t Tokens
	err = s.st.Tx(ctx, func(tx *sql.Tx) error {
		// Serialize the final password check and session creation with
		// password changes on other servers.
		if err := s.holdLogin(ctx, tx, userID); err != nil {
			if errors.Is(err, errDisabled) {
				return errPasswordChanged
			}
			return err
		}
		// The password may have been changed or reset, or the account
		// disabled, since it was checked: a session is only made, and the
		// hash only upgraded, for the password as it still is.
		var current string
		var off bool
		if err := tx.QueryRowContext(ctx, `SELECT p.hash, u.disabled FROM users u JOIN passwords p ON p.user_id = u.id
			WHERE u.id = ?`, userID).Scan(&current, &off); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errPasswordChanged
			}
			return err
		}
		if current != hash || off {
			return errPasswordChanged
		}
		if newHash != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE passwords SET hash = ?, updated_at = ? WHERE user_id = ? AND hash = ?`,
				newHash, s.now().Unix(), userID, hash); err != nil {
				return err
			}
		}
		if replace != "" {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, replace); err != nil {
				return err
			}
		}
		var err error
		t, err = s.createSession(ctx, tx, newSession{
			userID: userID, method: MethodPassword, deviceName: req.DeviceName, deviceKind: req.DeviceKind,
			authAt: s.now(),
		})
		return err
	})
	if errors.Is(err, errSessionEnded) {
		httpapi.Error(w, http.StatusForbidden, "oidc_reauth_required", "sign in with your identity provider first")
		return
	}
	if errors.Is(err, errPasswordChanged) {
		s.log.Info("sign-in failed", "addr", addr, "user_id", userID, "reason", "password changed while signing in")
		httpapi.Error(w, http.StatusUnauthorized, "invalid_credentials", "wrong username or password")
		return
	}
	if err != nil {
		s.authError(w, err)
		return
	}
	u, err := s.loadUser(ctx, s.st.R, userID)
	if err != nil {
		s.authError(w, err)
		return
	}
	s.log.Info("signed in", "user_id", userID, "session_id", t.SessionID, "method", MethodPassword, "rehashed", newHash != "")
	s.writeTokens(w, t, req.Cookie, u, "")
}

// RefreshRequest is POST /api/v1/auth/refresh and, optionally, /auth/logout.
// Browsers send no body; their refresh cookie is used.
type RefreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

// refreshToken reads the refresh token from the body or, if the body is
// empty, the cookie (then requiring the CSRF header). On failure it has
// written the response.
func (s *Service) refreshToken(w http.ResponseWriter, r *http.Request) (token string, viaCookie, ok bool) {
	body, err := io.ReadAll(httpapi.LimitBody(w, r, 1<<16))
	if err != nil {
		httpapi.Error(w, http.StatusRequestEntityTooLarge, "too_large", "request body too large")
		return "", false, false
	}
	if len(strings.TrimSpace(string(body))) > 0 {
		var req RefreshRequest
		dec := json.NewDecoder(strings.NewReader(string(body)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil || req.RefreshToken == "" {
			httpapi.Error(w, http.StatusBadRequest, "bad_request", "want {\"refresh_token\": ...}")
			return "", false, false
		}
		return req.RefreshToken, false, true
	}
	c, err := s.readCookie(r, refreshCookie)
	if err != nil || c.Value == "" {
		return "", true, true // nothing to go on; the caller decides
	}
	if !csrfOK(r) {
		csrfError(w)
		return "", false, false
	}
	return c.Value, true, true
}

func (s *Service) refresh(w http.ResponseWriter, r *http.Request) {
	token, viaCookie, ok := s.refreshToken(w, r)
	if !ok {
		return
	}
	fail := func(err error) {
		// A tab that slept through a profile switch asks with the cookie the
		// switch replaced: clearing would take the new ones from the browser.
		if viaCookie && errors.Is(err, errInvalidToken) && s.switchedFrom(r.Context(), token) {
			unauthorized(w, "session_switched", "this browser has switched to another profile")
			return
		}
		// No cookie came (a cross-site POST carries none of the Lax
		// cookies): clear nothing unless the app itself asked, so another
		// site can't sign the browser out.
		if viaCookie && (token != "" || csrfOK(r)) {
			s.clearSessionCookies(w)
		}
		s.authError(w, err)
	}
	if token == "" {
		fail(errInvalidToken)
		return
	}
	ctx := r.Context()
	_, userID, err := s.sessionForRefresh(ctx, token)
	if err == nil {
		err = s.recheckUser(ctx, userID)
	}
	if err != nil {
		fail(err)
		return
	}
	t, err := s.rotate(ctx, token)
	if err != nil {
		fail(err)
		return
	}
	s.writeTokens(w, t, viaCookie, nil, "")
}

// logout ends the caller's session. On a kids profile (profiles on) it
// needs a grown-up's PIN, grown_up_pin: the kids lock. The session is found
// by its access token, else its refresh token, so a lapsed access token
// still signs out.
func (s *Service) logout(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	body, ok := s.logoutBody(w, r)
	if !ok {
		return
	}
	sid := ""
	if r.Header.Get("Authorization") != "" || hasCookie(s.readCookie(r, accessCookie)) {
		token, _, ok := s.accessToken(w, r)
		if !ok {
			return
		}
		if _, sess, err := s.authenticate(ctx, token); err == nil {
			sid = sess.ID
		}
	}
	if sid == "" {
		token := body.RefreshToken
		if token == "" {
			if c, err := s.readCookie(r, refreshCookie); err == nil && c.Value != "" {
				if !csrfOK(r) {
					csrfError(w)
					return
				}
				token = c.Value
			}
		}
		if token != "" {
			sid, _, _ = s.sessionForRefresh(ctx, token)
		}
	}
	if sid != "" {
		hashes, sess, err := s.kidsLockPIN(ctx, sid)
		if err != nil {
			s.authError(w, err)
			return
		}
		if hashes != nil {
			if body.GrownUpPIN == nil || *body.GrownUpPIN == "" {
				httpapi.Error(w, http.StatusForbidden, "grown_up_pin_required", "signing out of a kids profile needs a grown-up's PIN")
				return
			}
			if !s.checkPINAny(w, r, sess, hashes, *body.GrownUpPIN) {
				return
			}
		}
		if err := s.endSession(ctx, sid); err != nil {
			s.authError(w, err)
			return
		}
		s.log.Info("signed out", "session_id", sid)
	}
	// Cookies are cleared only for the browser app: a cookie came (it
	// passed the CSRF check above) or the CSRF header did. Another site's
	// form POST carries neither, even with a token of its own in the body,
	// so it can't sign the browser out.
	if csrfOK(r) || hasCookie(s.readCookie(r, accessCookie)) || hasCookie(s.readCookie(r, refreshCookie)) {
		s.clearSessionCookies(w)
	}
	w.WriteHeader(http.StatusNoContent)
}

// logoutBody reads POST /auth/logout's optional body: a refresh token and,
// leaving a kids profile, a grown-up's PIN. On failure it has answered.
func (s *Service) logoutBody(w http.ResponseWriter, r *http.Request) (LogoutProfiles, bool) {
	var req LogoutProfiles
	body, err := io.ReadAll(httpapi.LimitBody(w, r, 1<<16))
	if err != nil {
		httpapi.Error(w, http.StatusRequestEntityTooLarge, "too_large", "request body too large")
		return req, false
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return req, true
	}
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "want {\"refresh_token\": ..., \"grown_up_pin\": ...}")
		return req, false
	}
	return req, true
}

func hasCookie(c *http.Cookie, err error) bool {
	return err == nil && c.Value != ""
}

// readCookie reads one of the server's cookies, or the same cookie under
// its name before the rename.
func (s *Service) readCookie(r *http.Request, name string) (*http.Cookie, error) {
	c, err := r.Cookie(s.cookieName(name))
	if err == nil && c.Value != "" {
		return c, nil
	}
	if old, oldErr := r.Cookie(s.cookieName(legacyCookie(name))); oldErr == nil && old.Value != "" {
		return old, nil
	}
	return c, err
}

// Me is GET /api/v1/me.
type Me struct {
	ID          string   `json:"id"`
	Username    string   `json:"username"`
	DisplayName string   `json:"display_name"`
	Email       string   `json:"email"`
	IsAdmin     bool     `json:"is_admin"`
	Groups      []string `json:"groups,omitempty"`
	// Kids is true for a user with a kids profile (a group's policy
	// limits what they may watch). The server enforces it on every
	// request; this is for apps to leave out what they can't do, such as
	// the admin pages and scheduling a recording.
	Kids bool `json:"kids,omitempty"`
	// Library is "connected" when the person has an account on a
	// per-person library source (a media server), "not_connected" when
	// they don't and so see live TV only, absent when the server has no
	// such source.
	Library string `json:"library,omitempty"`
	// NewMember says the person has watched nothing yet: apps offer the
	// first run (favorite channels, subtitle language) only then.
	NewMember bool `json:"new_member,omitempty"`
	// HasPassword says whether the account has a password, which
	// POST /me/password can change; false for one that only signs in
	// through the sign-in provider or a paired device (GET /me only).
	HasPassword *bool `json:"has_password,omitempty"`
	// PINSet says whether the person has a PIN for switching to them on a
	// shared TV (PUT /me/pin; GET /me only).
	PINSet *bool `json:"pin_set,omitempty"`
	// Session is the session this request was made in (GET /me only).
	Session *MeSession `json:"session,omitempty"`

	// With the profiles capability on (server/docs/profiles.md): the
	// caller's household, the session's active profile, what that profile
	// may do here, and a paired device's grant. Absent otherwise.
	Household     *Household     `json:"household,omitempty"`
	Profile       *Profile       `json:"profile,omitempty"`
	Permissions   *MePermissions `json:"permissions,omitempty"`
	Grant         string         `json:"grant,omitempty"`
	KidsPINExempt bool           `json:"kids_pin_exempt,omitempty"`
}

// MeSession describes the caller's own session.
type MeSession struct {
	ID         string    `json:"id"`
	Method     string    `json:"method"`
	SignedInAt time.Time `json:"signed_in_at"`
}

func (s *Service) me(w http.ResponseWriter, r *http.Request) {
	me, err := s.buildMe(r.Context(), UserFrom(r.Context()), SessionFrom(r.Context()))
	if err != nil {
		s.authError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, me)
}

// buildMe is GET /me for the login u in session sess.
func (s *Service) buildMe(ctx context.Context, u *User, sess *Session) (*Me, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT g.name FROM group_members gm JOIN groups g ON g.id = gm.group_id
		WHERE gm.user_id = ? ORDER BY g.name`, u.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := []string{}
	for rows.Next() {
		var g string
		if err := rows.Scan(&g); err != nil {
			return nil, err
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var hasPassword bool
	if err := s.st.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM passwords WHERE user_id = ?)`, u.ID).
		Scan(&hasPassword); err != nil {
		return nil, err
	}
	library := ""
	if s.library != nil {
		library = s.library(ctx, u.ID)
	}
	me := &Me{
		ID: u.ID, Username: u.Username, DisplayName: u.DisplayName, Email: u.Email, IsAdmin: u.IsAdmin && !sess.Paired(),
		Groups:      groups,
		Library:     library,
		HasPassword: &hasPassword,
		Session:     &MeSession{ID: sess.ID, Method: sess.Method, SignedInAt: sess.LastAuthAt.UTC()},
	}
	if s.cfg.Profiles && sess.HouseholdID != "" {
		// kids and pin_set follow the active profile.
		h, err := householdOf(ctx, s.st.R, sess.HouseholdID)
		if err != nil {
			return nil, err
		}
		p, err := householdProfile(ctx, s.st.R, sess.HouseholdID, sess.ProfileID)
		if err != nil {
			return nil, err
		}
		me.Household, me.Profile, me.Grant = &h, &p.Profile, sess.Grant
		me.Permissions = s.permissionsFor(ctx, u, sess)
		me.Kids = p.kids()
		if me.Kids {
			if err := s.st.R.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM profiles WHERE household_id = ? AND kind = 'grown_up')`, sess.HouseholdID).Scan(&me.KidsPINExempt); err != nil {
				return nil, err
			}
		}
		me.PINSet = &p.PINSet
		me.NewMember = s.newMember != nil && s.newMember(ctx, sess.ProfileID)
		return me, nil
	}
	me.Kids = s.restricted != nil && s.restricted(ctx, u.ID, u.IsAdmin)
	pin, err := s.pinHashCtx(ctx, sess, u.ID)
	if err != nil {
		return nil, err
	}
	pinSet := pin != ""
	me.PINSet = &pinSet
	me.NewMember = s.newMember != nil && s.newMember(ctx, u.ID)
	return me, nil
}

// ChangePasswordRequest is POST /api/v1/me/password.
type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// changePassword gives the signed-in user a new password, if they prove
// the current one, and signs out their other sessions: whoever else knew
// the old password is out. Only an account that has a password can, and
// only where password sign-in is offered. A wrong current password counts
// against the same limits as a failed sign-in, and answers 403, not 401,
// which would tell a client its own session had ended.
func (s *Service) changePassword(w http.ResponseWriter, r *http.Request) {
	var req ChangePasswordRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if !s.passwordAllowed(r) {
		httpapi.Error(w, http.StatusForbidden, "password_login_disabled", "password sign-in is not offered here")
		return
	}
	if s.RefuseKids(w, r) {
		return
	}
	ctx := r.Context()
	u, sess := UserFrom(ctx), SessionFrom(ctx)
	var hash string
	err := s.st.R.QueryRowContext(ctx, `SELECT hash FROM passwords WHERE user_id = ?`, u.ID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		httpapi.Error(w, http.StatusBadRequest, "no_password", "this account signs in through the sign-in provider")
		return
	}
	if err != nil {
		s.authError(w, err)
		return
	}
	switch {
	case req.CurrentPassword == "" || req.NewPassword == "":
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "current_password and new_password are required")
		return
	case !ValidPassword(req.NewPassword):
		httpapi.Error(w, http.StatusBadRequest, "bad_request",
			"the new password must be "+strconv.Itoa(MinPasswordLen)+" to "+strconv.Itoa(MaxPasswordLen)+" characters")
		return
	case req.NewPassword == req.CurrentPassword:
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "the new password must differ from the current one")
		return
	}
	addr := clientAddr(r, s.cfg.TrustedProxies)
	userKey := strings.ToLower(u.Username)
	pairKey := userKey + "\x00" + addrKey(addr)
	for _, lim := range []struct {
		l   *limiter
		key string
	}{{s.loginByAddr, addrKey(addr)}, {s.loginByUserAddr, pairKey}, {s.loginByUser, userKey}} {
		if ok, wait := lim.l.take(lim.key); !ok {
			s.rateLimited(w, wait)
			return
		}
	}
	refund := func() {
		s.loginByAddr.give(addrKey(addr))
		s.loginByUserAddr.give(pairKey)
		s.loginByUser.give(userKey)
	}
	ok, _, err := VerifyPassword(ctx, req.CurrentPassword, hash)
	if errors.Is(err, ErrBusy) || ctx.Err() != nil {
		refund()
		s.busy(w)
		return
	}
	if err != nil {
		s.log.Error("stored password hash unreadable", "user_id", u.ID, "err", err)
	}
	if !ok {
		s.log.Info("password change failed", "addr", addr, "user_id", u.ID, "reason", "wrong password")
		httpapi.Error(w, http.StatusForbidden, "invalid_credentials", "wrong current password")
		return
	}
	refund()
	newHash, err := HashPassword(ctx, req.NewPassword)
	if err != nil {
		s.busy(w)
		return
	}
	var ended int64
	errChanged := errors.New("auth: password changed meanwhile")
	err = s.st.Tx(ctx, func(tx *sql.Tx) error {
		if err := HoldLoginToChange(ctx, tx, s.st, u.ID); err != nil {
			return err
		}
		// The hash just checked: a change made meanwhile isn't undone.
		res, err := tx.ExecContext(ctx, `UPDATE passwords SET hash = ?, updated_at = ? WHERE user_id = ? AND hash = ?`,
			newHash, s.now().Unix(), u.ID, hash)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errChanged
		}
		// Sessions are the user's devices; their tokens go with them.
		res, err = tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id != ?`, u.ID, sess.ID)
		if err != nil {
			return err
		}
		ended, _ = res.RowsAffected()
		// A TV pairing approved before the change can't be collected after it.
		_, err = tx.ExecContext(ctx, `DELETE FROM pairings WHERE user_id = ? AND status = 'approved'`, u.ID)
		return err
	})
	if errors.Is(err, errChanged) {
		httpapi.Error(w, http.StatusConflict, "conflict", "the password was changed elsewhere just now; try again")
		return
	}
	if err != nil {
		s.authError(w, err)
		return
	}
	s.log.Info("password changed", "user_id", u.ID, "session_id", sess.ID, "sessions_ended", ended)
	w.WriteHeader(http.StatusNoContent)
}

// Device is one of a user's sessions, in GET /api/v1/me/devices.
type Device struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Kind       string    `json:"kind"`
	Method     string    `json:"method"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	// Current marks the session the request was made in.
	Current bool `json:"current"`
}

// DeviceList is GET /api/v1/me/devices. A person has a handful of devices,
// so the list isn't paged.
type DeviceList struct {
	Items []Device `json:"items"`
}

func (s *Service) devices(w http.ResponseWriter, r *http.Request) {
	u, sess := UserFrom(r.Context()), SessionFrom(r.Context())
	rows, err := s.st.R.QueryContext(r.Context(), `SELECT id, device_name, device_kind, method, created_at, last_seen_at, expires_at
		FROM sessions WHERE user_id = ? AND expires_at > ? ORDER BY last_seen_at DESC`, u.ID, s.now().Unix())
	if err != nil {
		s.authError(w, err)
		return
	}
	defer rows.Close()
	list := DeviceList{Items: []Device{}}
	for rows.Next() {
		var (
			d                      Device
			created, seen, expires int64
		)
		if err := rows.Scan(&d.ID, &d.Name, &d.Kind, &d.Method, &created, &seen, &expires); err != nil {
			s.authError(w, err)
			return
		}
		d.CreatedAt, d.LastSeenAt, d.ExpiresAt = time.Unix(created, 0).UTC(), time.Unix(seen, 0).UTC(), time.Unix(expires, 0).UTC()
		d.Current = d.ID == sess.ID
		list.Items = append(list.Items, d)
	}
	if err := rows.Err(); err != nil {
		s.authError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, list)
}

func (s *Service) deleteDevice(w http.ResponseWriter, r *http.Request) {
	if s.RefuseKids(w, r) {
		return
	}
	u := UserFrom(r.Context())
	res, err := s.st.W.ExecContext(r.Context(), `DELETE FROM sessions WHERE id = ? AND user_id = ?`, r.PathValue("id"), u.ID)
	if err != nil {
		s.authError(w, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such device")
		return
	}
	s.log.Info("device removed", "user_id", u.ID, "session_id", r.PathValue("id"))
	if r.PathValue("id") == SessionFrom(r.Context()).ID && SessionFrom(r.Context()).ViaCookie {
		s.clearSessionCookies(w)
	}
	w.WriteHeader(http.StatusNoContent)
}
