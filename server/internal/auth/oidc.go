package auth

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/reeltinee/reeltinee/internal/config"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/store"
)

// oidcScopes are asked of the provider: groups for the group mapping,
// offline_access for the refresh token the 15-minute re-check uses.
var oidcScopes = []string{oidc.ScopeOpenID, "profile", "email", "groups", oidc.ScopeOfflineAccess}

const (
	// discoveryRetry is how long after a failed discovery the next request
	// may try again.
	discoveryRetry = 15 * time.Second
	// recheckRetry is how long after a provider outage a session's re-check
	// is tried again. The session stays usable meanwhile: an outage is not
	// a refusal.
	recheckRetry = time.Minute
	oidcTimeout  = 10 * time.Second
)

var (
	errSessionEnded    = errors.New("auth: session ended")
	errProviderRefused = errors.New("auth: provider refused")
	errNotProvisioned  = errors.New("auth: no Reeltinee account for this person")
	errNoAccess        = errors.New("auth: in no group that admits them")
	errPasswordChanged = errors.New("auth: password changed while signing in")
)

// oidcClient talks to the provider. Discovery is lazy: the provider is
// looked up on first use and again, at most every discoveryRetry, until it
// answers, so Reeltinee starts and serves local accounts while it is down.
type oidcClient struct {
	cfg      config.OIDC
	redirect string
	client   *http.Client
	now      func() time.Time
	log      *slog.Logger

	mu      sync.Mutex
	p       *oidc.Provider
	lastTry time.Time
	lastErr error
}

func newOIDCClient(cfg config.OIDC, redirect string, client *http.Client, now func() time.Time, log *slog.Logger) *oidcClient {
	return &oidcClient{cfg: cfg, redirect: redirect, client: client, now: now, log: log}
}

// ctx carries the HTTP client to go-oidc and oauth2.
func (c *oidcClient) ctx(ctx context.Context) context.Context {
	ctx = oidc.ClientContext(ctx, c.client)
	return context.WithValue(ctx, oauth2.HTTPClient, c.client)
}

func (c *oidcClient) provider(ctx context.Context) (*oidc.Provider, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.p != nil {
		return c.p, nil
	}
	if !c.lastTry.IsZero() && c.now().Sub(c.lastTry) < discoveryRetry {
		return nil, c.lastErr
	}
	c.lastTry = c.now()
	// Not the request's context: discovery shouldn't fail because one
	// client went away, and the provider keeps this context for key fetches.
	dctx, cancel := context.WithTimeout(c.ctx(context.WithoutCancel(ctx)), oidcTimeout)
	defer cancel()
	p, err := oidc.NewProvider(dctx, c.cfg.Issuer)
	if err != nil {
		c.lastErr = fmt.Errorf("OIDC discovery: %w", err)
		c.log.Warn("OIDC provider unreachable", "issuer", c.cfg.Issuer, "err", err)
		return nil, c.lastErr
	}
	c.p = p
	c.log.Info("OIDC provider found", "issuer", c.cfg.Issuer)
	return p, nil
}

func (c *oidcClient) oauth(p *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     c.cfg.ClientID,
		ClientSecret: c.cfg.ClientSecret,
		Endpoint:     p.Endpoint(),
		RedirectURL:  c.redirect,
		Scopes:       oidcScopes,
	}
}

// claims are what Reeltinee reads from the ID token and userinfo.
type claims struct {
	Subject           string    `json:"sub"`
	PreferredUsername string    `json:"preferred_username"`
	Name              string    `json:"name"`
	Email             string    `json:"email"`
	EmailVerified     *bool     `json:"email_verified"` // nil: the provider didn't say
	Groups            *[]string `json:"groups"`         // nil: the provider didn't say
	AuthTime          int64     `json:"auth_time"`
}

// userinfo reads the userinfo endpoint. A 401 or 403 is the provider
// refusing (errProviderRefused); anything else that fails is an outage.
func (c *oidcClient) userinfo(ctx context.Context, p *oidc.Provider, accessToken string) (claims, error) {
	var cl claims
	endpoint := p.UserInfoEndpoint()
	if endpoint == "" {
		return cl, errors.New("provider has no userinfo endpoint")
	}
	ctx, cancel := context.WithTimeout(ctx, oidcTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return cl, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return cl, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return cl, err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return cl, fmt.Errorf("%w: userinfo %s", errProviderRefused, resp.Status)
	case resp.StatusCode != http.StatusOK:
		return cl, fmt.Errorf("userinfo: %s", resp.Status)
	}
	if err := json.Unmarshal(body, &cl); err != nil {
		return cl, fmt.Errorf("userinfo: %w", err)
	}
	return cl, nil
}

// refresh trades the provider's refresh token for fresh tokens. Only
// invalid_grant or invalid_client, with status 400 or 401 (the person was
// removed or disabled, or revoked Reeltinee), is errProviderRefused; anything
// else, a 429 or a 5xx included, is an outage.
func (c *oidcClient) refresh(ctx context.Context, p *oidc.Provider, refreshToken string) (*oauth2.Token, error) {
	ctx, cancel := context.WithTimeout(c.ctx(ctx), oidcTimeout)
	defer cancel()
	tok, err := c.oauth(p).TokenSource(ctx, &oauth2.Token{RefreshToken: refreshToken}).Token()
	var re *oauth2.RetrieveError
	if errors.As(err, &re) && re.Response != nil &&
		(re.Response.StatusCode == http.StatusBadRequest || re.Response.StatusCode == http.StatusUnauthorized) &&
		(re.ErrorCode == "invalid_grant" || re.ErrorCode == "invalid_client") {
		return nil, fmt.Errorf("%w: token endpoint said %s", errProviderRefused, re.ErrorCode)
	}
	return tok, err
}

// verifyIDToken checks an ID token from the provider: signature, issuer,
// audience (Reeltinee's client ID) and expiry.
func (c *oidcClient) verifyIDToken(ctx context.Context, p *oidc.Provider, raw string) (*oidc.IDToken, error) {
	return p.Verifier(&oidc.Config{ClientID: c.cfg.ClientID, Now: c.now}).Verify(ctx, raw)
}

// oidcLogin is a sign-in in progress, between /auth/oidc/start and the
// callback. It lives only in a cookie on the browser that started it,
// sealed with the server key, so starting sign-ins writes nothing to the
// database. The callback's state must match the one inside.
type oidcLogin struct {
	Started int64  `json:"t,omitempty"`
	KidsID  string `json:"k,omitempty"`

	State      string `json:"s"`
	Nonce      string `json:"n"`
	Verifier   string `json:"v"`
	ReturnTo   string `json:"r"`
	DeviceName string `json:"d,omitempty"`
	Reauth     bool   `json:"a,omitempty"`
	Expires    int64  `json:"e"`
}

const oidcLoginContext = "oidc login"

func (s *Service) oidcStart(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		httpapi.Error(w, http.StatusNotFound, "oidc_disabled", "OIDC sign-in isn't configured")
		return
	}
	q := r.URL.Query()
	returnTo := q.Get("return_to")
	if returnTo == "" {
		returnTo = "/"
	}
	returnTo, ok := cleanReturn(returnTo)
	if !ok {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "return_to must be a path on this server")
		return
	}
	p, err := s.oidc.provider(r.Context())
	if err != nil {
		httpapi.Error(w, http.StatusServiceUnavailable, "oidc_unavailable", "the sign-in provider can't be reached; try again shortly")
		return
	}
	login := oidcLogin{
		State: id.Token(32), Nonce: id.Token(32), Verifier: oauth2.GenerateVerifier(),
		ReturnTo: returnTo, DeviceName: clip(q.Get("device_name"), 100), Reauth: q.Get("reauth") == "1",
		Expires: s.now().Add(oidcLoginTTL).Unix(),
	}
	if s.cfg.Profiles {
		login.Started = s.now().Unix()
		if sid := s.cookieSession(r); sid != "" {
			_, sess, err := s.kidsLockPIN(r.Context(), sid)
			if err != nil {
				s.busy(w)
				return
			}
			if sess != nil && sess.Kids() {
				login.KidsID = sess.ProfileID
			}
		}
	}
	b, _ := json.Marshal(login)
	http.SetCookie(w, s.cookie(oidcCookie, s.keys.seal(string(b), oidcLoginContext), oidcLoginTTL))
	opts := []oauth2.AuthCodeOption{oidc.Nonce(login.Nonce), oauth2.S256ChallengeOption(login.Verifier)}
	if login.Reauth || s.cfg.Profiles {
		// Make the provider ask again rather than reuse its own session, so
		// the sign-in counts as recent for admin actions.
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "login"), oauth2.SetAuthURLParam("max_age", "0"))
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, s.oidc.oauth(p).AuthCodeURL(login.State, opts...), http.StatusFound)
}

// oidcLoginFrom opens the browser's sign-in cookie and checks the callback's
// state against it.
func (s *Service) oidcLoginFrom(r *http.Request) (oidcLogin, bool) {
	var login oidcLogin
	c, err := s.readCookie(r, oidcCookie)
	if err != nil {
		return login, false
	}
	plain, err := s.keys.open(c.Value, oidcLoginContext)
	if err != nil || json.Unmarshal([]byte(plain), &login) != nil {
		return login, false
	}
	state := r.URL.Query().Get("state")
	return login, state != "" && login.Expires > s.now().Unix() &&
		subtle.ConstantTimeCompare([]byte(state), []byte(login.State)) == 1
}

func (s *Service) oidcCallback(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		httpapi.Error(w, http.StatusNotFound, "oidc_disabled", "OIDC sign-in isn't configured")
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	// Whatever happens, this sign-in attempt is over. (The code is single-use
	// at the provider, so even a kept copy of the cookie can't replay it.)
	http.SetCookie(w, s.cookie(oidcCookie, "", -1))
	http.SetCookie(w, s.cookie(legacyCookie(oidcCookie), "", -1))

	login, ok := s.oidcLoginFrom(r)
	if !ok {
		httpapi.Error(w, http.StatusBadRequest, "oidc_state", "this sign-in didn't start in this browser, or has expired; start again")
		return
	}
	if e := q.Get("error"); e != "" {
		s.log.Info("OIDC sign-in refused by provider", "error", clip(e, 64))
		httpapi.Error(w, http.StatusUnauthorized, "oidc_denied", "the sign-in provider refused: "+clip(e, 64))
		return
	}
	p, err := s.oidc.provider(ctx)
	if err != nil {
		httpapi.Error(w, http.StatusServiceUnavailable, "oidc_unavailable", "the sign-in provider can't be reached; try again shortly")
		return
	}
	octx, cancel := context.WithTimeout(s.oidc.ctx(ctx), oidcTimeout)
	defer cancel()
	tok, err := s.oidc.oauth(p).Exchange(octx, q.Get("code"), oauth2.VerifierOption(login.Verifier))
	if err != nil {
		s.log.Warn("OIDC code exchange", "err", err)
		httpapi.Error(w, http.StatusBadGateway, "oidc_exchange", "the sign-in provider didn't accept the sign-in; start again")
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		httpapi.Error(w, http.StatusBadGateway, "oidc_token", "the sign-in provider sent no ID token")
		return
	}
	idt, err := s.oidc.verifyIDToken(octx, p, raw)
	if err != nil {
		s.log.Warn("OIDC ID token rejected", "err", err)
		httpapi.Error(w, http.StatusUnauthorized, "oidc_token", "the sign-in provider's ID token is invalid")
		return
	}
	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(login.Nonce)) != 1 {
		s.log.Warn("OIDC nonce mismatch")
		httpapi.Error(w, http.StatusUnauthorized, "oidc_nonce", "the ID token wasn't issued for this sign-in")
		return
	}
	var cl claims
	if err := idt.Claims(&cl); err != nil {
		httpapi.Error(w, http.StatusBadGateway, "oidc_token", "unreadable ID token claims")
		return
	}
	// Groups come from userinfo, as at every re-check, falling back to the
	// ID token's if userinfo leaves them out.
	info, err := s.oidc.userinfo(octx, p, tok.AccessToken)
	if err != nil {
		s.log.Warn("OIDC userinfo", "err", err)
		httpapi.Error(w, http.StatusBadGateway, "oidc_userinfo", "the sign-in provider's userinfo failed")
		return
	}
	if info.Subject != idt.Subject {
		httpapi.Error(w, http.StatusBadGateway, "oidc_userinfo", "userinfo is for someone else")
		return
	}
	if info.Groups != nil {
		cl.Groups = info.Groups
	}
	// Verified only on the provider's word, and unverified on either's.
	if info.EmailVerified != nil && (!*info.EmailVerified || cl.EmailVerified == nil) {
		cl.EmailVerified = info.EmailVerified
	}
	// The sign-in counts as recent for admin actions only on the provider's
	// word (auth_time), or, without it, when Reeltinee made the provider ask
	// (reauth=1). Otherwise it might be an old provider session reused.
	var authAt time.Time
	now := s.now()
	switch {
	case cl.AuthTime > 0:
		authAt = time.Unix(min(cl.AuthTime, now.Unix()), 0)
	case login.Reauth:
		authAt = now
	default:
		authAt = time.Unix(0, 0)
	}
	if tok.RefreshToken == "" {
		s.log.Warn("OIDC provider gave no refresh token (is offline_access allowed?); the user's sessions end at the first re-check")
	}
	// Only a fresh provider authentication may resume the default profile.
	// With no proof, keep the sealed kids profile or refuse the sign-in.
	var keepKids string
	// Allow provider clock skew, with little leeway for authentication
	// before this sign-in. The session time above is still capped at now.
	const behindSeconds, aheadSeconds = 5, 60
	if s.cfg.Profiles && (login.Started == 0 || cl.AuthTime < login.Started-behindSeconds || cl.AuthTime > now.Unix()+aheadSeconds) {
		keepKids = login.KidsID
		if keepKids == "" {
			httpapi.Error(w, http.StatusForbidden, "reauth_required", "sign in again with your provider")
			return
		}
		authAt = time.Unix(0, 0)
	}
	replace := s.cookieSession(r)
	t, u, applied, err := s.signInOIDC(ctx, idt.Issuer, idt.Subject, cl, oidcSignIn{
		authAt: authAt, providerRefresh: tok.RefreshToken, deviceName: login.DeviceName, replace: replace, keepKids: keepKids,
	})
	switch {
	case errors.Is(err, errNotProvisioned):
		httpapi.Error(w, http.StatusForbidden, "not_provisioned", "there's no Reeltinee account for you; ask the admin")
		return
	case errors.Is(err, errNoAccess):
		httpapi.Error(w, http.StatusForbidden, "no_access", "you're in no group that may use Reeltinee; ask the admin")
		return
	case err != nil:
		s.authError(w, err)
		return
	}
	// Checked again, in case the cookie was made with an older rule.
	to, ok := cleanReturn(login.ReturnTo)
	if !ok {
		to = "/"
	}
	s.log.Info("signed in", "user_id", u.ID, "session_id", t.SessionID, "method", MethodOIDC)
	if s.onSignedIn != nil {
		// Bounded, so a slow source can't hold the sign-in; what doesn't
		// finish waits for the next one.
		bctx, cancel := context.WithTimeout(ctx, signInHookTimeout)
		s.onSignedIn(bctx, u.ID, idt.Issuer, idt.Subject)
		cancel()
	}
	if len(applied) > 0 {
		s.log.Info("pending source accounts mapped", "user_id", u.ID, "sources", applied)
		if s.onAccounts != nil {
			s.onAccounts(applied)
		}
	}
	s.setSessionCookies(w, t)
	w.Header().Set("Cache-Control", "no-store")
	// Location set here, not by http.Redirect, which would clean the path again.
	w.Header().Set("Location", to)
	w.WriteHeader(http.StatusFound)
}

type oidcSignIn struct {
	keepKids        string
	authAt          time.Time
	providerRefresh string
	deviceName      string
	replace         string // a session this browser had, to end
}

// identityContext binds a sealed provider refresh token to its identity.
func identityContext(issuer, subject string) string {
	return "oidc refresh " + issuer + "\x00" + subject
}

// signInOIDC links (or creates) the user for issuer+subject, keeps the
// provider's refresh token for re-checks, applies the provider's groups,
// maps source accounts set aside for their email, lifts any earlier
// revocation, and starts a session. It returns the sources an account
// was mapped on.
func (s *Service) signInOIDC(ctx context.Context, issuer, subject string, cl claims, in oidcSignIn) (Tokens, *User, []string, error) {
	var (
		t        Tokens
		u        *User
		applied  []string
		noAccess bool
	)
	now := s.now().Unix()
	var sealed any
	if in.providerRefresh != "" {
		sealed = s.keys.seal(in.providerRefresh, identityContext(issuer, subject))
	}
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		var (
			userID   string
			disabled bool
		)
		err := tx.QueryRowContext(ctx, `SELECT u.id, u.disabled FROM identities i JOIN users u ON u.id = i.user_id
			WHERE i.issuer = ? AND i.subject = ?`, issuer, subject).Scan(&userID, &disabled)
		created := false
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if !s.cfg.OIDC.CreateUsers {
				return errNotProvisioned
			}
			name, err := uniqueUsername(ctx, tx, cl)
			if err != nil {
				return err
			}
			userID, created = id.New(), true
			if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, username, display_name, email) VALUES (?, ?, ?, ?)`,
				userID, name, clip(cl.Name, 200), clip(cl.Email, 200)); err != nil {
				return err
			}
			pname := clip(cl.Name, 200)
			if pname == "" {
				pname = name
			}
			if err := store.AddLoginHousehold(ctx, tx, userID, pname); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO identities
				(issuer, subject, user_id, created_at, last_login_at, refresh_token, checked_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				issuer, subject, userID, now, now, sealed, now); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			if disabled {
				return errDisabled
			}
		}
		admitted, err := s.syncGroups(ctx, tx, userID, cl.Groups)
		if err != nil {
			return err
		}
		if !admitted {
			if created {
				return errNoAccess // and don't keep the account
			}
			noAccess = true // keep the membership changes, refuse the sign-in
			return nil
		}
		if created && s.onNewLogin != nil {
			if err := s.onNewLogin(ctx, tx, userID); err != nil {
				return err
			}
		}
		if !created {
			if _, err := tx.ExecContext(ctx, `UPDATE users SET display_name = ?, email = ?, oidc_revoked_at = NULL, updated_at = ?
				WHERE id = ?`, clip(cl.Name, 200), clip(cl.Email, 200), now, userID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE identities SET last_login_at = ?, refresh_token = ?, checked_at = ?
				WHERE issuer = ? AND subject = ?`, now, sealed, now, issuer, subject); err != nil {
				return err
			}
		}
		if err := setIdentityEmail(ctx, tx, issuer, subject, verifiedEmail(cl)); err != nil {
			return err
		}
		if applied, err = applyPendingAccounts(ctx, tx, userID, cl); err != nil {
			return err
		}
		if in.keepKids != "" {
			var id string
			err := tx.QueryRowContext(ctx, `SELECT p.id FROM household_logins hl JOIN profiles p ON p.household_id=hl.household_id WHERE hl.user_id=? AND p.id=? AND p.kind=?`, userID, in.keepKids, ProfileKids).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				return errNoAccess
			}
			if err != nil {
				return err
			}
		}
		if in.replace != "" {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, in.replace); err != nil {
				return err
			}
		}
		t, err = s.createSession(ctx, tx, newSession{
			profileID: in.keepKids, userID: userID, method: MethodOIDC, deviceName: in.deviceName, deviceKind: "web", authAt: in.authAt,
		})
		if err != nil {
			return err
		}
		u, err = s.loadUser(ctx, tx, userID)
		return err
	})
	if err == nil && noAccess {
		err = errNoAccess
	}
	if err != nil {
		applied = nil
	}
	return t, u, applied, err
}

// OnAccountsApplied sets f to be told of the sources an OIDC sign-in just
// mapped a pending source account on, so their new views can be indexed.
// Set it before serving.
func (s *Service) OnAccountsApplied(f func(sourceIDs []string)) { s.onAccounts = f }

// OnOIDCSignIn sets f to be told of each OIDC sign-in (the user, and the
// provider's issuer and subject), before the browser is sent on, with a
// context bounded by signInHookTimeout. Set it before serving.
func (s *Service) OnOIDCSignIn(f func(ctx context.Context, userID, issuer, subject string)) {
	s.onSignedIn = f
}

// OnNewLogin sets f to limit a login an OIDC sign-in is making, in the
// transaction that makes it and once its groups are known; an error makes
// none. Set it before serving.
func (s *Service) OnNewLogin(f func(ctx context.Context, tx *sql.Tx, userID string) error) {
	s.onNewLogin = f
}

// OnRestricted sets f to say whether a user has a kids profile, for
// GET /api/v1/me. Set it before serving.
func (s *Service) OnRestricted(f func(ctx context.Context, userID string, isAdmin bool) bool) {
	s.restricted = f
}

// OnLibrary sets f to say whether a user's library is connected
// ("connected", "not_connected" or ""), for GET /api/v1/me. Set it before
// serving.
func (s *Service) OnLibrary(f func(ctx context.Context, userID string) string) {
	s.library = f
}

// OnNewMember sets f to say whether a user has watched nothing yet, for
// GET /api/v1/me. Set it before serving.
func (s *Service) OnNewMember(f func(ctx context.Context, userID string) bool) {
	s.newMember = f
}

// signInHookTimeout bounds OnOIDCSignIn's hook.
const signInHookTimeout = 5 * time.Second

// applyPendingAccounts maps to userID the source accounts an admin set
// aside for the provider's email (pending_source_accounts), on sources
// where they have none yet, and deletes the email's pending entries. Only
// the email counts, never a name, and only if the provider says it is
// verified: a provider that lets people set an address of their own,
// without saying whether it checked it, mustn't let them take someone
// else's accounts. It returns the sources an account was mapped on.
func applyPendingAccounts(ctx context.Context, tx *sql.Tx, userID string, cl claims) ([]string, error) {
	email := strings.ToLower(strings.TrimSpace(cl.Email))
	if email == "" || cl.EmailVerified == nil || !*cl.EmailVerified {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `INSERT INTO source_accounts (source_id, user_id, account_id)
		SELECT source_id, ?, account_id FROM pending_source_accounts WHERE email = ?
		ON CONFLICT (source_id, user_id) DO NOTHING RETURNING source_id`, userID, email)
	if err != nil {
		return nil, err
	}
	var applied []string
	for rows.Next() {
		var sid string
		if err := rows.Scan(&sid); err != nil {
			rows.Close()
			return nil, err
		}
		applied = append(applied, sid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM pending_source_accounts WHERE email = ?`, email)
	return applied, err
}

// syncGroups makes the user's memberships of groups mapped to a provider
// group (groups.oidc_group) match groups, the provider's list. Groups with
// no mapping are left alone. Nil groups (the provider said nothing) count
// as no groups: provider-mapped memberships, an admin group's included,
// last only while the provider vouches for them. It reports whether the
// user is admitted: always, unless OIDC.RequireGroup, then only with at
// least one mapped group (so never without a groups claim).
func (s *Service) syncGroups(ctx context.Context, tx *sql.Tx, userID string, groups *[]string) (bool, error) {
	if groups == nil && s.cfg.OIDC.RequireGroup {
		s.log.Warn("OIDC provider sent no groups claim; is the groups scope allowed?")
		return false, nil
	}
	have := map[string]bool{}
	if groups != nil {
		for _, g := range *groups {
			have[g] = true
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, oidc_group FROM groups WHERE oidc_group IS NOT NULL`)
	if err != nil {
		return false, err
	}
	type mapped struct{ id, oidcGroup string }
	var all []mapped
	for rows.Next() {
		var m mapped
		if err := rows.Scan(&m.id, &m.oidcGroup); err != nil {
			rows.Close()
			return false, err
		}
		all = append(all, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	if groups == nil && len(all) > 0 {
		s.log.Warn("OIDC provider sent no groups claim; removing the user from provider-mapped groups (is the groups scope allowed?)", "user_id", userID)
	}
	in := 0
	for _, m := range all {
		var q string
		if have[m.oidcGroup] {
			in++
			q = `INSERT INTO group_members (group_id, user_id) VALUES (?, ?) ON CONFLICT DO NOTHING`
		} else {
			q = `DELETE FROM group_members WHERE group_id = ? AND user_id = ?`
		}
		if _, err := tx.ExecContext(ctx, q, m.id, userID); err != nil {
			return false, err
		}
	}
	return in > 0 || !s.cfg.OIDC.RequireGroup, nil
}

// ValidUsername reports whether name may be a Reeltinee username: 1 to 64 of
// a-z, 0-9, '.', '_' and '-'. Names compare without case.
func ValidUsername(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range strings.ToLower(name) {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// usernameFrom makes a username from a provider's name for someone: lower
// case, only the characters ValidUsername allows, or "" if it has any
// non-ASCII letter (better another source than a mangled name).
func usernameFrom(s string) string {
	s = strings.ToLower(s)
	if strings.ContainsFunc(s, func(r rune) bool { return r > unicode.MaxASCII }) {
		return ""
	}
	s = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			return r
		}
		return -1
	}, s)
	return strings.Trim(clip(s, 58), ".-_") // room for a -NNN suffix
}

// uniqueUsername picks a username for a new OIDC user: from the provider's
// preferred_username, else the email's local part, else "user", with -2,
// -3... added if it's taken.
func uniqueUsername(ctx context.Context, tx *sql.Tx, cl claims) (string, error) {
	base := usernameFrom(cl.PreferredUsername)
	if base == "" {
		local, _, _ := strings.Cut(cl.Email, "@")
		base = usernameFrom(local)
	}
	if base == "" {
		base = "user"
	}
	for n := 1; n < 1000; n++ {
		name := base
		if n > 1 {
			name = fmt.Sprintf("%s-%d", base, n)
		}
		var taken bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE username = ?)`, name).Scan(&taken); err != nil {
			return "", err
		}
		if !taken {
			return name, nil
		}
	}
	return base + "-" + id.Token(4), nil
}

// RecheckUser runs the OIDC re-check for userID if they are linked to the
// provider and it is due, for callers outside a request (the playback
// recheck, whose signed media URLs skip RequireUser). A user the provider
// no longer lets in is revoked as at sign-in.
func (s *Service) RecheckUser(ctx context.Context, userID string) error {
	return s.recheckUser(ctx, userID)
}

// recheckUser runs the OIDC re-check for userID if they are linked to the
// provider and it is due.
func (s *Service) recheckUser(ctx context.Context, userID string) error {
	var checked sql.NullInt64
	err := s.st.R.QueryRowContext(ctx, `SELECT min(checked_at) FROM identities WHERE user_id = ?`, userID).Scan(&checked)
	if err != nil || !checked.Valid {
		return err
	}
	return s.recheckIfDue(ctx, userID, time.Unix(checked.Int64, 0))
}

// verdict is what one re-check of an identity concluded.
type verdict struct {
	refused  string    // why the provider no longer vouches for them, if it doesn't
	outage   error     // the provider couldn't be asked
	groups   *[]string // the provider's groups, nil if it didn't say
	newToken string    // a rotated provider refresh token, sealed, or "" (kept even in an outage)
	email    *string   // the verified email (verifiedEmail), nil if userinfo didn't say it
}

// recheckIfDue asks the provider, when it last vouched for userID more than
// OIDCRecheck ago, whether they are still allowed in: for each of their
// identities it refreshes the provider token and reads groups from
// userinfo (or, failing that, the refreshed ID token). The check is per
// user, not per session, so a password session or a paired TV of a linked
// user is held to it too.
//
// If the provider refuses, the identity changed, the user is disabled, or
// they are in no admitting group, every session of theirs ends, approved
// pairings are dropped, and the user is marked (users.oidc_revoked_at) so
// that only a fresh OIDC sign-in lets them back in; errSessionEnded is
// returned. If the provider can't be reached, sessions carry on and the
// check is retried after recheckRetry.
//
// The check outlives the request that set it off (each provider call has
// its own timeout): a client that goes away mid-refresh must not cost the
// rotated refresh token the provider has already issued, or the next
// check would be refused.
func (s *Service) recheckIfDue(ctx context.Context, userID string, checked time.Time) error {
	if s.now().Sub(checked) < OIDCRecheck {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	s.bmu.Lock()
	wait := s.now().Before(s.backoff[userID])
	s.bmu.Unlock()
	if wait {
		return nil
	}
	unlock := s.checks.lock(userID)
	defer unlock()

	type identity struct {
		issuer, subject string
		sealed          sql.NullString
		checked         int64
	}
	var ids []identity
	rows, err := s.st.R.QueryContext(ctx, `SELECT issuer, subject, refresh_token, checked_at FROM identities WHERE user_id = ?`, userID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var i identity
		if err := rows.Scan(&i.issuer, &i.subject, &i.sealed, &i.checked); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, i)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	due := false
	for _, i := range ids {
		due = due || s.now().Sub(time.Unix(i.checked, 0)) >= OIDCRecheck
	}
	if !due {
		return nil // another request just did it, or the link is gone
	}
	verdicts := make([]verdict, len(ids))
	for n, i := range ids {
		v := s.checkIdentity(ctx, i.issuer, i.subject, i.sealed)
		if v.refused != "" {
			return s.revokeUser(ctx, userID, v.refused)
		}
		if v.outage != nil {
			s.log.Warn("OIDC re-check postponed: provider unreachable", "user_id", userID, "err", v.outage)
			if v.newToken != "" {
				// The refresh went through before the outage: keep its
				// token, as the one it replaced may no longer work.
				if _, err := s.st.W.ExecContext(ctx, `UPDATE identities SET refresh_token = ? WHERE issuer = ? AND subject = ?`,
					v.newToken, i.issuer, i.subject); err != nil {
					return err
				}
			}
			s.bmu.Lock()
			s.backoff[userID] = s.now().Add(recheckRetry)
			s.bmu.Unlock()
			return nil
		}
		verdicts[n] = v
	}
	s.bmu.Lock()
	delete(s.backoff, userID)
	s.bmu.Unlock()

	reason := ""
	err = s.st.Tx(ctx, func(tx *sql.Tx) error {
		var disabled bool
		if err := tx.QueryRowContext(ctx, `SELECT disabled FROM users WHERE id = ?`, userID).Scan(&disabled); err != nil {
			return err
		}
		for n, i := range ids {
			admitted, err := s.syncGroups(ctx, tx, userID, verdicts[n].groups)
			if err != nil {
				return err
			}
			switch {
			case disabled:
				reason = "disabled"
			case !admitted:
				reason = "in no admitting group"
			}
			if reason != "" {
				return s.revokeUserTx(ctx, tx, userID)
			}
			q, args := `UPDATE identities SET checked_at = ? WHERE issuer = ? AND subject = ?`, []any{s.now().Unix(), i.issuer, i.subject}
			if verdicts[n].newToken != "" {
				q, args = `UPDATE identities SET checked_at = ?, refresh_token = ? WHERE issuer = ? AND subject = ?`,
					[]any{s.now().Unix(), verdicts[n].newToken, i.issuer, i.subject}
			}
			if _, err := tx.ExecContext(ctx, q, args...); err != nil {
				return err
			}
			if e := verdicts[n].email; e != nil {
				if err := setIdentityEmail(ctx, tx, i.issuer, i.subject, *e); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if reason != "" {
		s.log.Info("OIDC re-check ended the user's sessions", "user_id", userID, "reason", reason)
		return errSessionEnded
	}
	return nil
}

// checkIdentity asks the provider about one identity.
func (s *Service) checkIdentity(ctx context.Context, issuer, subject string, sealed sql.NullString) verdict {
	switch {
	case s.oidc == nil:
		return verdict{refused: "OIDC no longer configured"}
	case issuer != s.cfg.OIDC.Issuer:
		// go-oidc holds ID tokens to the configured issuer, so an identity
		// from another means the provider was changed since.
		return verdict{refused: "identity from another provider"}
	case !sealed.Valid:
		return verdict{refused: "no provider refresh token"}
	}
	providerRefresh, err := s.keys.open(sealed.String, identityContext(issuer, subject))
	if err != nil {
		return verdict{refused: "provider refresh token unreadable"}
	}
	p, err := s.oidc.provider(ctx)
	if err != nil {
		return verdict{outage: err}
	}
	tok, err := s.oidc.refresh(ctx, p, providerRefresh)
	if errors.Is(err, errProviderRefused) {
		return verdict{refused: err.Error()}
	}
	if err != nil {
		return verdict{outage: err}
	}
	var newToken string
	if tok.RefreshToken != "" && tok.RefreshToken != providerRefresh {
		newToken = s.keys.seal(tok.RefreshToken, identityContext(issuer, subject))
	}
	cl, err := s.oidc.userinfo(s.oidc.ctx(ctx), p, tok.AccessToken)
	if errors.Is(err, errProviderRefused) {
		return verdict{refused: err.Error()}
	}
	if err != nil {
		return verdict{outage: err, newToken: newToken}
	}
	if cl.Subject != subject {
		return verdict{refused: "userinfo is for another subject"}
	}
	v := verdict{groups: cl.Groups}
	// The email only when userinfo says both it and whether it is verified;
	// otherwise the one recorded stands.
	if cl.Email != "" && cl.EmailVerified != nil {
		e := verifiedEmail(cl)
		v.email = &e
	}
	if v.groups == nil {
		// Fall back to a refreshed ID token's groups, as at sign-in.
		if raw, _ := tok.Extra("id_token").(string); raw != "" {
			idt, err := s.oidc.verifyIDToken(s.oidc.ctx(ctx), p, raw)
			if err != nil {
				return verdict{refused: "refreshed ID token invalid: " + err.Error()}
			}
			if idt.Subject != subject {
				return verdict{refused: "refreshed ID token is for another subject"}
			}
			var idc claims
			if err := idt.Claims(&idc); err == nil {
				v.groups = idc.Groups
			}
		}
	}
	v.newToken = newToken
	return v
}

// revokeUser ends every session of userID and marks them as needing a
// fresh OIDC sign-in; it returns errSessionEnded.
func (s *Service) revokeUser(ctx context.Context, userID, reason string) error {
	if err := s.st.Tx(ctx, func(tx *sql.Tx) error { return s.revokeUserTx(ctx, tx, userID) }); err != nil {
		return err
	}
	s.log.Info("OIDC re-check ended the user's sessions", "user_id", userID, "reason", reason)
	return errSessionEnded
}

func (s *Service) revokeUserTx(ctx context.Context, tx *sql.Tx, userID string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE users SET oidc_revoked_at = ? WHERE id = ?`, s.now().Unix(), userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM pairings WHERE user_id = ? AND status = 'approved'`, userID)
	return err
}

// verifiedEmail is cl's email, trimmed and lower-cased, if the provider
// says it is verified; "" otherwise.
func verifiedEmail(cl claims) string {
	if cl.EmailVerified == nil || !*cl.EmailVerified {
		return ""
	}
	e := strings.ToLower(strings.TrimSpace(cl.Email))
	if len(e) > 254 || !strings.Contains(e, "@") {
		return ""
	}
	return e
}

// setIdentityEmail records email ("" for none) as the provider-verified
// email of issuer+subject (identities.email). An email belongs to one
// identity at a time: taking it clears it from any other, so a member
// named by email is always the one the provider last vouched for.
func setIdentityEmail(ctx context.Context, tx *sql.Tx, issuer, subject, email string) error {
	if email == "" {
		_, err := tx.ExecContext(ctx, `UPDATE identities SET email = NULL WHERE issuer = ? AND subject = ?`, issuer, subject)
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE identities SET email = NULL WHERE email = ? AND NOT (issuer = ? AND subject = ?)`,
		email, issuer, subject); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE identities SET email = ? WHERE issuer = ? AND subject = ?`, email, issuer, subject)
	return err
}
