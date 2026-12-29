// Package agentapi lets assistants (AI agents) use
// Reeltinee as one member: see what's on, search, read the guide, Continue
// watching and My list (Favorites), add to and take from My list, and
// schedule or cancel DVR recordings. Each agent token is bound to one user
// and acts as them (auth.Service.ActAs), so every tool goes through the
// same routes and checks as that user's own apps: their groups decide what
// they see, the DVR's rules and their quota decide what they may record.
// A token can never do more than its user, never acts as an admin, and an
// admin revokes it at once.
//
// Agents speak MCP at POST /api/v1/agent/mcp (mcp.go). Tokens come from the
// environment (REELTINEE_AGENT_TOKEN_<NAME>, bound by REELTINEE_AGENT_USER_<NAME>)
// or from an admin (/api/v1/admin/agents). server/README.md, "Agents", is
// the contract.
package agentapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/store"
)

// TokenPrefix starts every agent token; 32 random bytes follow, base64url.
const TokenPrefix = "kag_"

// tokenRE is what an agent token looks like.
var tokenRE = regexp.MustCompile(`^kag_[A-Za-z0-9_-]{43}$`)

// nameRE is an agent's name: a letter, then letters, digits, spaces, _ or -.
var nameRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9 _-]{0,39}$`)

// DefaultPerMinute is a token's MCP requests a minute unless set.
const DefaultPerMinute = 60

// provisionEvery is how often the environment's tokens are bound again, so
// one whose user hadn't signed in yet starts working once they have.
const provisionEvery = 10 * time.Minute

// Actor acts for a user (auth.Service).
type Actor interface {
	ActAs(ctx context.Context, userID string) (context.Context, error)
}

// Guard is the admin middleware (auth.Service).
type Guard interface {
	RequireAdmin(http.Handler) http.Handler
}

// EnvToken is a token the environment provisions.
type EnvToken struct {
	// Name is the agent's name, from <NAME> (ROBIN is Robin, _ a space).
	Name string
	// Token is the token itself (never logged); User the username or email
	// of the Reeltinee user it acts as.
	Token, User string
	// Record: it may schedule and cancel recordings (REELTINEE_AGENT_RECORD_<NAME>,
	// default true).
	Record bool
}

// FromEnv reads REELTINEE_AGENT_TOKEN_<NAME>, REELTINEE_AGENT_USER_<NAME> and
// REELTINEE_AGENT_RECORD_<NAME> from env (os.Environ's form). A malformed
// token, a missing user or a bad name is an error: the server shouldn't
// start with a token it would silently ignore.
func FromEnv(env []string) ([]EnvToken, error) {
	vals := map[string]string{}
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			vals[k] = v
		}
	}
	var out []EnvToken
	for k, v := range vals {
		suffix, ok := strings.CutPrefix(k, "REELTINEE_AGENT_TOKEN_")
		if !ok {
			continue
		}
		name := strings.ReplaceAll(strings.ToLower(suffix), "_", " ")
		if name != "" {
			name = strings.ToUpper(name[:1]) + name[1:]
		}
		if !nameRE.MatchString(name) {
			return nil, errors.New(k + ": an agent's name is a letter, then up to 39 letters, digits or _")
		}
		tok := strings.TrimSpace(v)
		if !tokenRE.MatchString(tok) {
			return nil, errors.New(k + ": a token is kag_ and 43 base64url characters")
		}
		user := strings.TrimSpace(vals["REELTINEE_AGENT_USER_"+suffix])
		if user == "" {
			return nil, errors.New("REELTINEE_AGENT_USER_" + suffix + ": which user the agent acts as (username or email)")
		}
		rec := true
		switch strings.ToLower(strings.TrimSpace(vals["REELTINEE_AGENT_RECORD_"+suffix])) {
		case "", "true", "1", "yes":
		case "false", "0", "no":
			rec = false
		default:
			return nil, errors.New("REELTINEE_AGENT_RECORD_" + suffix + ": true or false")
		}
		out = append(out, EnvToken{Name: name, Token: tok, User: user, Record: rec})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Options configure a Service.
type Options struct {
	Store *store.Store
	Log   *slog.Logger
	// Auth acts for a token's user.
	Auth Actor
	// Library is the HTTP API the tools call as the user (httpapi.Server
	// with the library registered).
	Library http.Handler
	// Env are the environment's tokens (FromEnv).
	Env []EnvToken
	// Enabled is the environment's default for the agents setting
	// (EnabledFromEnv; setting.go). LoadSetting applies an admin's choice.
	Enabled bool
	// Delegates are the environment's delegates (DelegatesFromEnv;
	// delegate.go), and BaseURL the server's public base URL for their
	// watch links.
	Delegates []Delegate
	BaseURL   string
	// DelegateHost says whether a request came to a host delegates are
	// answered at (REELTINEE_DELEGATE_HOSTS); nil answers none.
	DelegateHost func(*http.Request) bool
	Now          func() time.Time
	// Changed, if set, hears that an admin changed the agents setting
	// here, to tell the other servers sharing the database (which call
	// ReloadSetting).
	Changed func()
}

// Service is the agent API.
type Service struct {
	st      *store.Store
	log     *slog.Logger
	auth    Actor
	library http.Handler
	env     []EnvToken
	now     func() time.Time

	delegates    []Delegate
	baseURL      string
	delegateHost func(*http.Request) bool

	// def is Options.Enabled; on is the setting in force (setting.go).
	def       bool
	on        atomic.Bool
	settingMu sync.Mutex
	changed   func()

	mu      sync.Mutex
	windows map[string]*window
	// unbound: env agents whose user wasn't found, so it's logged once.
	unbound map[string]bool
}

type window struct {
	start time.Time
	n     int
}

// New makes the service; call Provision before serving and Run after.
func New(opts Options) *Service {
	s := &Service{st: opts.Store, log: opts.Log, auth: opts.Auth, library: opts.Library, env: opts.Env, now: opts.Now,
		windows: map[string]*window{}, unbound: map[string]bool{}, def: opts.Enabled,
		delegates: opts.Delegates, baseURL: strings.TrimRight(opts.BaseURL, "/"), delegateHost: opts.DelegateHost,
		changed: opts.Changed}
	s.on.Store(opts.Enabled)
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

// newToken makes a token: TokenPrefix and 32 random bytes, base64url.
func newToken() string {
	b := make([]byte, 32)
	rand.Read(b) // never fails; see crypto/rand.Read
	return TokenPrefix + base64.RawURLEncoding.EncodeToString(b)
}

func hash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// Provision brings the environment's tokens into the database: each is
// bound to its user (by username or email, case-insensitive) once that user
// exists; a token already known keeps its row, follows the environment's
// user and recording setting, and stays revoked if an admin revoked it; an
// env token no longer in the environment is revoked.
func (s *Service) Provision(ctx context.Context) error {
	now := s.now().Unix()
	tx, err := s.st.W.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	keep := map[string]bool{}
	for _, t := range s.env {
		h := hash(t.Token)
		keep[string(h)] = true
		// A username, else an email exactly one user holds: emails come from
		// the provider's claims and aren't unique.
		var uid string
		err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE lower(username) = lower(?)`, t.User).Scan(&uid)
		if errors.Is(err, sql.ErrNoRows) && strings.Contains(t.User, "@") {
			var n int
			if err = tx.QueryRowContext(ctx, `SELECT count(*), coalesce(min(id), '') FROM (`+auth.UsersByEmailSQL+`) matches`,
				strings.ToLower(strings.TrimSpace(t.User))).Scan(&n, &uid); err == nil && n != 1 {
				if n > 1 && !s.unbound[t.Name] {
					s.log.Warn("agent token's email belongs to several users; name the username", "agent", t.Name)
				}
				err = sql.ErrNoRows
			}
		}
		if errors.Is(err, sql.ErrNoRows) {
			if !s.unbound[t.Name] {
				s.log.Warn("agent token waits for its user to exist", "agent", t.Name, "user", t.User)
				s.unbound[t.Name] = true
			}
			// It mustn't go on acting as whoever it was bound to before: a live
			// row goes (and comes back bound to the right user); a revoked one
			// stays, so the revocation holds.
			if _, err := tx.ExecContext(ctx, `DELETE FROM agent_tokens WHERE hash = ? AND revoked_at IS NULL`, h); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		delete(s.unbound, t.Name)
		res, err := tx.ExecContext(ctx, `UPDATE agent_tokens SET name = ?, user_id = ?, can_record = ? WHERE hash = ?`, t.Name, uid, t.Record, h)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			var revoked sql.NullInt64
			if tx.QueryRowContext(ctx, `SELECT revoked_at FROM agent_tokens WHERE hash = ?`, h).Scan(&revoked) == nil && revoked.Valid && !s.unbound["revoked:"+t.Name] {
				s.log.Warn("agent token in the environment was revoked; mint a new one to bring the agent back", "agent", t.Name)
				s.unbound["revoked:"+t.Name] = true
			}
		} else {
			if _, err := tx.ExecContext(ctx, `INSERT INTO agent_tokens (id, name, user_id, hash, can_record, per_minute, source, created_at)
				VALUES (?, ?, ?, ?, ?, ?, 'env', ?) ON CONFLICT (hash) DO NOTHING`, id.New(), t.Name, uid, h, t.Record, DefaultPerMinute, now); err != nil {
				// DO NOTHING: another server sharing the database, starting at the
				// same moment, provisioned it first.
				return err
			}
			s.log.Info("agent token provisioned", "agent", t.Name, "user_id", uid, "record", t.Record)
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, name, hash FROM agent_tokens WHERE source = 'env' AND revoked_at IS NULL`)
	if err != nil {
		return err
	}
	var gone [][2]string
	for rows.Next() {
		var tid, name string
		var h []byte
		if err := rows.Scan(&tid, &name, &h); err != nil {
			rows.Close()
			return err
		}
		if !keep[string(h)] {
			gone = append(gone, [2]string{tid, name})
		}
	}
	rows.Close()
	for _, g := range gone {
		if _, err := tx.ExecContext(ctx, `UPDATE agent_tokens SET revoked_at = ? WHERE id = ?`, now, g[0]); err != nil {
			return err
		}
		s.log.Info("agent token revoked: no longer in the environment", "agent", g[1], "token_id", g[0])
	}
	return tx.Commit()
}

// Run provisions the environment's tokens again every provisionEvery until
// ctx ends.
func (s *Service) Run(ctx context.Context) {
	if len(s.env) == 0 {
		return
	}
	t := time.NewTicker(provisionEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.Provision(ctx); err != nil {
				s.log.Warn("agent tokens", "err", err)
			}
		}
	}
}

// agent is a caller holding a live token.
type agent struct {
	tokenID, name, userID string
	canRecord             bool
	perMinute             int
}

// byToken finds the live token's agent, or nil. used_at moves at most once
// a minute.
func (s *Service) byToken(ctx context.Context, token string) (*agent, error) {
	if !tokenRE.MatchString(token) {
		return nil, nil
	}
	a := &agent{}
	var used sql.NullInt64
	err := s.st.R.QueryRowContext(ctx, `SELECT id, name, user_id, can_record, per_minute, used_at FROM agent_tokens WHERE hash = ? AND revoked_at IS NULL`,
		hash(token)).Scan(&a.tokenID, &a.name, &a.userID, &a.canRecord, &a.perMinute, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	now := s.now().Unix()
	if !used.Valid || now-used.Int64 >= 60 {
		if _, err := s.st.W.ExecContext(ctx, `UPDATE agent_tokens SET used_at = ? WHERE id = ?`, now, a.tokenID); err != nil {
			s.log.Warn("agent token used_at", "err", err)
		}
	}
	return a, nil
}

// allow counts n requests (a batch's messages) against the token's minute;
// the wait when they don't all fit, and then none is counted.
func (s *Service) allow(a *agent, n int) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	w := s.windows[a.tokenID]
	if w == nil || now.Sub(w.start) >= time.Minute {
		w = &window{start: now}
		s.windows[a.tokenID] = w
	}
	if w.n+n > a.perMinute {
		return max(w.start.Add(time.Minute).Sub(now), time.Second)
	}
	w.n += n
	return 0
}

// Register adds the MCP endpoint and the admin routes.
func (s *Service) Register(api *httpapi.Server, g Guard) {
	api.HandleFunc("POST /api/v1/agent/mcp", s.mcp)
	api.HandleFunc("GET /api/v1/agent/mcp", func(w http.ResponseWriter, r *http.Request) {
		httpapi.Error(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST JSON-RPC here; no stream is offered")
	})
	api.Handle("GET /api/v1/admin/agents", g.RequireAdmin(http.HandlerFunc(s.listTokens)))
	api.Handle("POST /api/v1/admin/agents", g.RequireAdmin(http.HandlerFunc(s.createToken)))
	api.Handle("PATCH /api/v1/admin/agents/{id}", g.RequireAdmin(http.HandlerFunc(s.updateToken)))
	api.Handle("DELETE /api/v1/admin/agents/{id}", g.RequireAdmin(http.HandlerFunc(s.revokeToken)))
	api.Handle("GET /api/v1/admin/settings/agents", g.RequireAdmin(http.HandlerFunc(s.getSetting)))
	api.Handle("PUT /api/v1/admin/settings/agents", g.RequireAdmin(http.HandlerFunc(s.putSetting)))
	s.registerDelegates(api)
}

// Token is an agent token as admins see it (never the token itself, but
// once when an admin makes one).
type Token struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	User      TokenUser  `json:"user"`
	CanRecord bool       `json:"can_record"`
	PerMinute int        `json:"per_minute"`
	Source    string     `json:"source"`
	CreatedAt time.Time  `json:"created_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
	// Token is set only in the answer to POST /api/v1/admin/agents.
	Token string `json:"token,omitempty"`
}

// TokenUser is the user a token acts as.
type TokenUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name,omitempty"`
}

func unix(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := time.Unix(v.Int64, 0).UTC()
	return &t
}

const tokenSelect = `SELECT t.id, t.name, u.id, u.username, u.display_name, t.can_record, t.per_minute, t.source, t.created_at, t.used_at, t.revoked_at
	FROM agent_tokens t JOIN users u ON u.id = t.user_id`

func scanToken(sc interface{ Scan(...any) error }) (Token, error) {
	var t Token
	var created int64
	var used, revoked sql.NullInt64
	err := sc.Scan(&t.ID, &t.Name, &t.User.ID, &t.User.Username, &t.User.DisplayName, &t.CanRecord, &t.PerMinute, &t.Source, &created, &used, &revoked)
	t.CreatedAt, t.UsedAt, t.RevokedAt = time.Unix(created, 0).UTC(), unix(used), unix(revoked)
	return t, err
}

func (s *Service) token(ctx context.Context, tid string) (Token, error) {
	return scanToken(s.st.R.QueryRowContext(ctx, tokenSelect+` WHERE t.id = ?`, tid))
}

func (s *Service) listTokens(w http.ResponseWriter, r *http.Request) {
	rows, err := s.st.R.QueryContext(r.Context(), tokenSelect+` ORDER BY t.revoked_at IS NOT NULL, lower(t.name), t.created_at`)
	if err != nil {
		s.internal(w, err)
		return
	}
	defer rows.Close()
	out := []Token{}
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			s.internal(w, err)
			return
		}
		out = append(out, t)
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"agents": out})
}

// CreateRequest is the body of POST /api/v1/admin/agents.
type CreateRequest struct {
	Name string `json:"name"`
	// User is the ID of the user the agent acts as.
	User      string `json:"user"`
	CanRecord *bool  `json:"can_record,omitempty"`
	PerMinute *int   `json:"per_minute,omitempty"`
}

func (s *Service) createToken(w http.ResponseWriter, r *http.Request) {
	var req CreateRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !nameRE.MatchString(req.Name) {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "name: a letter, then up to 39 letters, digits, spaces, _ or -")
		return
	}
	rec, per := true, DefaultPerMinute
	if req.CanRecord != nil {
		rec = *req.CanRecord
	}
	if req.PerMinute != nil {
		if *req.PerMinute < 1 || *req.PerMinute > 600 {
			httpapi.Error(w, http.StatusBadRequest, "bad_request", "per_minute: 1 to 600")
			return
		}
		per = *req.PerMinute
	}
	var n int
	if err := s.st.R.QueryRowContext(r.Context(), `SELECT count(*) FROM users WHERE id = ?`, req.User).Scan(&n); err != nil {
		s.internal(w, err)
		return
	}
	if n == 0 {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "user: no such user")
		return
	}
	tok := newToken()
	tid := id.New()
	admin := auth.UserFrom(r.Context())
	if _, err := s.st.W.ExecContext(r.Context(), `INSERT INTO agent_tokens (id, name, user_id, hash, can_record, per_minute, source, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, 'app', ?, ?)`, tid, req.Name, req.User, hash(tok), rec, per, admin.ID, s.now().Unix()); err != nil {
		s.internal(w, err)
		return
	}
	s.log.Info("agent token made", "token_id", tid, "agent", req.Name, "user_id", req.User, "by", admin.ID)
	t, err := s.token(r.Context(), tid)
	if err != nil {
		s.internal(w, err)
		return
	}
	t.Token = tok
	httpapi.JSON(w, http.StatusCreated, t)
}

// UpdateRequest is the body of PATCH /api/v1/admin/agents/{id}.
type UpdateRequest struct {
	CanRecord *bool `json:"can_record,omitempty"`
	PerMinute *int  `json:"per_minute,omitempty"`
}

func (s *Service) updateToken(w http.ResponseWriter, r *http.Request) {
	var req UpdateRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	t, err := s.token(r.Context(), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such agent token")
		return
	} else if err != nil {
		s.internal(w, err)
		return
	}
	if req.CanRecord != nil {
		t.CanRecord = *req.CanRecord
	}
	if req.PerMinute != nil {
		if *req.PerMinute < 1 || *req.PerMinute > 600 {
			httpapi.Error(w, http.StatusBadRequest, "bad_request", "per_minute: 1 to 600")
			return
		}
		t.PerMinute = *req.PerMinute
	}
	if _, err := s.st.W.ExecContext(r.Context(), `UPDATE agent_tokens SET can_record = ?, per_minute = ? WHERE id = ?`, t.CanRecord, t.PerMinute, t.ID); err != nil {
		s.internal(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, t)
}

func (s *Service) revokeToken(w http.ResponseWriter, r *http.Request) {
	tid := r.PathValue("id")
	res, err := s.st.W.ExecContext(r.Context(), `UPDATE agent_tokens SET revoked_at = coalesce(revoked_at, ?) WHERE id = ?`, s.now().Unix(), tid)
	if err != nil {
		s.internal(w, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such agent token")
		return
	}
	s.log.Info("agent token revoked", "token_id", tid, "by", auth.UserFrom(r.Context()).ID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) internal(w http.ResponseWriter, err error) {
	s.log.Error("agent api", "err", err)
	httpapi.Error(w, http.StatusInternalServerError, "internal", "internal error")
}
