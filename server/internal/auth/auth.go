// Package auth signs people in and keeps them signed in: local passwords,
// OpenID Connect, TV pairing codes, and the device sessions all three lead
// to. See server/README.md.
//
// # Tokens
//
// A session hands its device two opaque random tokens: an access token that
// lasts AccessTTL, and a refresh token that is replaced at every use and
// lasts RefreshTTL past the last refresh. The database holds only their
// SHA-256 hashes, so a session ends the moment its row is deleted, and a
// copy of the database signs no one in.
//
// A refresh token used a second time ends its session: someone copied it.
// The one exception is a retry within RefreshGrace of the first use (a
// response lost on a flaky network, two tabs refreshing at once), which gets
// the same successor the first use did. Successors are derived from the
// token and the server key (HMAC), so nothing but hashes is stored.
//
// # Presenting tokens
//
// Apps send "Authorization: Bearer <access token>". Browsers are given the
// tokens as HttpOnly cookies instead and never see them. A request
// authenticated by cookie with an unsafe method (anything but GET, HEAD,
// OPTIONS) must carry the header "X-Reeltinee-CSRF: 1": a page on another site
// can't add a custom header without a CORS preflight, which Reeltinee never
// grants, so the header proves the request came from Reeltinee's own page.
// Bearer requests need no such header; no browser attaches them on its own.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/config"
	"github.com/reeltinee/reeltinee/internal/store"
)

// Lifetimes and intervals.
const (
	AccessTTL    = 15 * time.Minute
	RefreshTTL   = 30 * 24 * time.Hour
	RefreshGrace = 30 * time.Second
	// OIDCRecheck is how often, while any session of a user linked to the
	// OIDC provider is in use, the provider is asked whether they are
	// still allowed in.
	OIDCRecheck = 15 * time.Minute
	// AdminReauth is how recent a sign-in admin actions need.
	AdminReauth = time.Hour
	PairingTTL  = 10 * time.Minute
	// PairingInterval is how often a TV should poll.
	PairingInterval = 5 * time.Second
	oidcLoginTTL    = 10 * time.Minute // the sealed state cookie's life
	// lastSeenEvery limits how often a request writes last_seen_at.
	lastSeenEvery = time.Minute
)

// CSRFHeader must be "1" on cookie-authenticated unsafe requests.
const CSRFHeader = "X-Reeltinee-CSRF"

// legacyCSRFHeader is CSRFHeader's name before the rename from Klieg, which a
// page loaded before the upgrade still sends. Remove after 0.30.
const legacyCSRFHeader = "X-Klieg-CSRF"

// Cookie names. With an https base URL they get the __Host- prefix, which
// browsers accept only from this exact host, Secure, with Path=/, so a
// sibling subdomain can't plant one.
const (
	accessCookie  = "reeltinee_access"
	refreshCookie = "reeltinee_refresh"
	oidcCookie    = "reeltinee_oidc"
)

// legacyCookiePrefix and legacyCookie: the cookies' names before the rename
// from Klieg. A request is still read with them, once: the next refresh sets
// the new names and expires the old. Remove after 0.30.
const legacyCookiePrefix = "reeltinee_"

func legacyCookie(name string) string { return "klieg_" + strings.TrimPrefix(name, legacyCookiePrefix) }

// Methods a session can come from.
const (
	MethodPassword = "password"
	MethodOIDC     = "oidc"
	MethodPairing  = "pairing"
)

// Options configure a Service.
type Options struct {
	Config config.Config
	// Key is the server key (see LoadOrCreateKey).
	Key []byte
	// Now is the clock; time.Now if nil.
	Now func() time.Time
	// HTTPClient reaches the OIDC provider; http.DefaultClient if nil.
	HTTPClient *http.Client
	// Leading says whether this server leads the ones sharing the database
	// (store.Cluster), and so deletes what expired; nil always leads.
	Leading func() bool
}

// Service is sign-in and sessions.
type Service struct {
	st      *store.Store
	log     *slog.Logger
	cfg     config.Config
	keys    keys
	now     func() time.Time
	secure  bool // cookies are Secure (the base URL is https)
	oidc    *oidcClient
	checks  keyedMutex           // one OIDC re-check per user at a time
	backoff map[string]time.Time // user -> no re-check before, after a provider outage
	bmu     sync.Mutex
	// onAccounts is told of the sources an OIDC sign-in mapped a pending
	// account on (see OnAccountsApplied).
	onAccounts func(sourceIDs []string)
	// onSignedIn is told of each OIDC sign-in, before its session is
	// handed over (see OnOIDCSignIn).
	onSignedIn func(ctx context.Context, userID, issuer, subject string)
	// restricted says whether a user has a kids profile (see
	// OnRestricted).
	restricted func(ctx context.Context, userID string, isAdmin bool) bool
	// library says whether a user's library is connected (see OnLibrary).
	library func(ctx context.Context, userID string) string
	// newMember says whether a user has watched nothing yet (see OnNewMember).
	newMember func(ctx context.Context, userID string) bool
	// leading: see Options.Leading.
	leading func() bool

	// Sign-in limits: strict per account and address, so a guesser can't
	// lock the owner out from elsewhere; a looser ceiling per account
	// across addresses; and one per address across accounts.
	loginByUserAddr, loginByUser, loginByAddr *limiter
	pairStart                                 *limiter
	pairByUser, pairByAddr                    *limiter
	// pinByUser counts wrong PIN guesses per person (pin.go): 5, then
	// one every 5 minutes, about 300 a day out of 10,000 PINs.
	pinByUser *limiter
	// pinBySession counts them per device with profiles on (profiles.go):
	// the same 5, then one every 5 minutes.
	pinBySession *limiter
	// loginRights and onReplaced: see OnLoginRights and OnSessionReplaced.
	loginRights func(ctx context.Context, userID string, isAdmin bool) LoginRights
	onReplaced  func(sessionID string)
	// onNewLogin: see OnNewLogin.
	onNewLogin func(ctx context.Context, tx *sql.Tx, userID string) error
}

// New makes the service. It doesn't contact the OIDC provider; that waits
// for the first sign-in, so the server starts while the provider is down.
func New(st *store.Store, log *slog.Logger, opts Options) (*Service, error) {
	k, err := deriveKeys(opts.Key)
	if err != nil {
		return nil, err
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	if opts.Config.BaseURL == nil {
		return nil, errors.New("auth: no base URL")
	}
	s := &Service{
		st:      st,
		log:     log,
		cfg:     opts.Config,
		keys:    k,
		now:     now,
		secure:  opts.Config.BaseURL.Scheme == "https",
		backoff: map[string]time.Time{},

		loginByUserAddr: newLimiter(5, time.Minute, now),
		loginByUser:     newLimiter(50, time.Hour/50, now),
		loginByAddr:     newLimiter(20, 10*time.Second, now),
		pairStart:       newLimiter(10, 30*time.Second, now),
		pairByUser:      newLimiter(5, time.Minute, now),
		pairByAddr:      newLimiter(10, 30*time.Second, now),
		pinByUser:       newLimiter(5, 5*time.Minute, now),
		pinBySession:    newLimiter(5, 5*time.Minute, now),
		leading:         opts.Leading,
	}
	if s.leading == nil {
		s.leading = func() bool { return true }
	}
	if st.Postgres {
		// Servers sharing the database share the buckets, so a guesser
		// can't multiply the limits by the number of servers.
		warn := func(err error) {
			log.Warn("sign-in rate limit: database unavailable; counting on this server only", "err", err)
		}
		mac := hmac.New(sha256.New, opts.Key)
		mac.Write([]byte("reeltinee rate limit keys"))
		hashKey := mac.Sum(nil)
		for name, l := range map[string]*limiter{"login_user_addr": s.loginByUserAddr, "login_user": s.loginByUser,
			"login_addr": s.loginByAddr, "pair_start": s.pairStart, "pair_user": s.pairByUser, "pair_addr": s.pairByAddr,
			"pin_user": s.pinByUser, "pin_session": s.pinBySession} {
			l.share(st.C, name, hashKey, warn)
		}
	}
	if u := opts.Config.BaseURL; u.Scheme != "https" && !isLoopback(u.Hostname()) {
		log.Warn("REELTINEE_BASE_URL is not https: cookies won't be Secure. Set it to the public https URL, even behind a TLS-terminating proxy",
			"base_url", u.String())
	}
	if opts.Config.OIDC.Enabled() {
		client := opts.HTTPClient
		if client == nil {
			client = http.DefaultClient
		}
		redirect := opts.Config.BaseURL.JoinPath("/api/v1/auth/oidc/callback")
		s.oidc = newOIDCClient(opts.Config.OIDC, redirect.String(), client, now, log)
	}
	return s, nil
}

// Methods lists the sign-in methods offered, for GET /api/v1/server.
func (s *Service) Methods(r *http.Request) []string {
	var m []string
	if s.passwordAllowed(r) {
		m = append(m, MethodPassword)
	}
	m = append(m, MethodPairing)
	if s.oidc != nil {
		m = append(m, MethodOIDC)
	}
	return m
}

// passwordAllowed says whether r may sign in with a password: never with
// REELTINEE_PASSWORD_LOGIN=false, else always, unless
// REELTINEE_PASSWORD_LOGIN_HOSTS lists hosts, when r's Host must be one of them
// (an entry without a port matches any port), or be a loopback, private or
// CGNAT address literal if the list has "private". Only the Host header the
// connection itself sent counts, never X-Forwarded-Host.
func (s *Service) passwordAllowed(r *http.Request) bool {
	if s.cfg.PasswordLoginOff {
		return false
	}
	if len(s.cfg.PasswordLoginHosts) == 0 {
		return true
	}
	return s.HostAllowed(r, s.cfg.PasswordLoginHosts)
}

// HostAllowed says whether r's Host is one of hosts (lowercase; an entry
// without a port matches any port), or a loopback, private or CGNAT address
// literal from a private client if hosts has "private". Only the Host
// header the connection itself sent counts, never X-Forwarded-Host. An empty
// list allows nothing.
func (s *Service) HostAllowed(r *http.Request, hosts []string) bool {
	host := strings.ToLower(r.Host)
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	name = strings.TrimSuffix(strings.TrimPrefix(name, "["), "]")
	for _, allowed := range hosts {
		if allowed == host || (!strings.Contains(allowed, ":") && allowed == name) {
			return true
		}
		if allowed == "private" {
			// The Host header is the client's to write, so a private
			// literal there counts only from a client that is private
			// too (its address after the trusted proxies), never one on
			// the internet behind a proxy that passes Host through.
			ip, err := netip.ParseAddr(name)
			from, ferr := netip.ParseAddr(clientAddr(r, s.cfg.TrustedProxies))
			if err == nil && privateAddr(ip.Unmap()) && ferr == nil && privateAddr(from.Unmap()) {
				return true
			}
		}
	}
	return false
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// privateAddr says whether ip is loopback, private (RFC 1918 or IPv6 ULA)
// or carrier-grade NAT space.
func privateAddr(ip netip.Addr) bool {
	return ip.IsLoopback() || ip.IsPrivate() || cgnat.Contains(ip)
}

// Run does background upkeep until ctx ends: it deletes expired sessions,
// tokens and pairings, forgets idle rate-limit
// buckets, and warms up OIDC discovery.
func (s *Service) Run(ctx context.Context) {
	if s.oidc != nil {
		go s.oidc.provider(ctx)
	}
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		if !s.leading() {
			// The leading server deletes what expired.
		} else if err := s.cleanup(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("auth cleanup", "err", err)
		}
		for _, l := range []*limiter{s.loginByUserAddr, s.loginByUser, s.loginByAddr, s.pairStart, s.pairByUser, s.pairByAddr, s.pinByUser, s.pinBySession} {
			l.sweep()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Service) cleanup(ctx context.Context) error {
	now := s.now().Unix()
	return s.st.Tx(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`DELETE FROM sessions WHERE expires_at <= ?1`,
			`DELETE FROM access_tokens WHERE expires_at <= ?1`,
			// Kept an hour past expiry, so entering a code that ran out (or
			// was canceled) says it expired rather than "no such code".
			`DELETE FROM pairings WHERE expires_at <= ?1 - 3600`,
			// Kept a while, so a late cancel says what became of the switch.
			`DELETE FROM profile_switches WHERE expires_at <= ?4`,
			// A rotated token older than RefreshTTL couldn't be used anyway.
			`DELETE FROM refresh_tokens WHERE rotated_at <= ?2`,
			// Shared sign-in buckets (Postgres) long since refilled.
			`DELETE FROM rate_limits WHERE at_ms <= ?3`,
		} {
			if _, err := tx.ExecContext(ctx, q, now, now-int64(RefreshTTL/time.Second), s.now().Add(-sharedKeep).UnixMilli(), now-int64(switchKept/time.Second)); err != nil {
				return err
			}
		}
		return nil
	})
}

// User is a signed-in person.
type User struct {
	ID          string
	Username    string
	DisplayName string
	Email       string
	// IsAdmin: the user's own admin flag, or membership of a group whose
	// policy has "admin": true.
	IsAdmin bool
}

// Session is the session a request is made in.
type Session struct {
	ID         string
	UserID     string
	Method     string
	LastAuthAt time.Time
	// ViaCookie: the access token came from a cookie, not a header.
	ViaCookie bool
	// ProfileID is the session's active profile (server/docs/profiles.md):
	// the one it switched to, else its login's default. Every personal
	// read and write is the active profile's.
	ProfileID string
	// HouseholdID is the active profile's household, "" for a login the
	// upgrade hasn't given one.
	HouseholdID string
	// ProfileKind is the active profile's kind, ProfileGrownUp or
	// ProfileKids.
	ProfileKind string
	// Grant is a paired TV's grant (GrantHousehold or GrantKids), "" for
	// any other sign-in.
	Grant string
	// Lineage is the first session of the chain profile switches
	// replaced, which wrong PIN guesses are counted against.
	Lineage string

	lastSeen time.Time
	// linked: the user has an OIDC identity, last vouched for at oidcChecked.
	linked      bool
	oidcChecked time.Time
}

// Kids reports whether the session's active profile is a kids profile.
func (s *Session) Kids() bool { return s != nil && s.ProfileKind == ProfileKids }

// Paired reports whether the session is a TV signed in by pairing: never
// an admin, whoever approved it.
func (s *Session) Paired() bool { return s != nil && s.Method == MethodPairing }

type ctxKey int

const (
	userKey ctxKey = iota
	sessionKey
)

// UserFrom returns the signed-in user, or nil outside RequireUser.
func UserFrom(ctx context.Context) *User {
	u, _ := ctx.Value(userKey).(*User)
	return u
}

// ProfileFrom returns the request's active profile: the session's, or for
// a request without one (an agent token) the login's current default. "" outside RequireUser.
func ProfileFrom(ctx context.Context) string {
	if profile, _ := ctx.Value(actingProfileKey{}).(string); profile != "" {
		return profile
	}
	if sess := SessionFrom(ctx); sess != nil && sess.ProfileID != "" {
		return sess.ProfileID
	}
	if u := UserFrom(ctx); u != nil {
		return u.ID
	}
	return ""
}

// SessionFrom returns the request's session, or nil outside RequireUser.
func SessionFrom(ctx context.Context) *Session {
	v, _ := ctx.Value(sessionKey).(*Session)
	return v
}

func hashToken(t string) []byte {
	h := sha256.Sum256([]byte(t))
	return h[:]
}

// keyedMutex hands out one lock per key.
type keyedMutex struct {
	mu    sync.Mutex
	locks map[string]*keyedLock
}

type keyedLock struct {
	sync.Mutex
	users int
}

func (k *keyedMutex) lock(key string) (unlock func()) {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = map[string]*keyedLock{}
	}
	l := k.locks[key]
	if l == nil {
		l = &keyedLock{}
		k.locks[key] = l
	}
	l.users++
	k.mu.Unlock()
	l.Lock()
	return func() {
		l.Unlock()
		k.mu.Lock()
		if l.users--; l.users == 0 {
			delete(k.locks, key)
		}
		k.mu.Unlock()
	}
}

// cleanReturn turns a return_to value into the exact Location to redirect
// to after sign-in, or reports false if it isn't plainly a path on this
// server. Browsers treat a backslash as a slash and drop control
// characters, so either anywhere (raw or percent-encoded) is refused; the
// path is cleaned here, not by http.Redirect, and the result must start
// with exactly one slash.
func cleanReturn(to string) (string, bool) {
	bad := func(s string) bool {
		return strings.ContainsFunc(s, func(r rune) bool { return r == '\\' || r < 0x20 || r == 0x7f })
	}
	if to == "" || len(to) > 512 || to[0] != '/' || bad(to) {
		return "", false
	}
	u, err := url.Parse(to)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Opaque != "" || bad(u.Path) {
		return "", false
	}
	p := path.Clean(u.Path)
	if strings.HasSuffix(u.Path, "/") && p != "/" {
		p += "/"
	}
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return "", false
	}
	out := (&url.URL{Path: p, RawQuery: u.RawQuery}).String()
	if !strings.HasPrefix(out, "/") || len(out) > 1 && (out[1] == '/' || out[1] == '\\') || bad(out) {
		return "", false
	}
	return out, true
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	a, err := netip.ParseAddr(host)
	return err == nil && a.IsLoopback()
}

// cookieName is name as this server sets it: __Host-name over https.
func (s *Service) cookieName(name string) string {
	if s.secure {
		return "__Host-" + name
	}
	return name
}
