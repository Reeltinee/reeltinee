package agentapi

// Delegates: a trusted front end that has already
// verified who a person is (for example a search page behind a
// private proxy that stamps the signed-in person's email) asks Reeltinee a
// narrow set of things on that person's behalf, naming them per call by the
// email the OIDC provider vouches for:
//
//	GET  /api/v1/delegate/live?q=<words>&limit=<n>     what's on now matching q, with a watch link
//	GET  /api/v1/delegate/request/{movie|tv}/{tmdb}    where a title stands at Seerr for them
//	POST /api/v1/delegate/request/{movie|tv}/{tmdb}    request it through Seerr as them
//
// Every call carries the delegate's token (Authorization: Bearer kdg_...)
// and X-Reeltinee-Member-Email. The email names a member only through
// identities.email, which only the provider sets (verified, lower-cased,
// one identity at a time; migration 0013), never through users.email, which
// a user may edit. An email that names no member, or more than one, is 403
// not_a_member. The member is then acted for as an agent token's user is
// (auth.Service.ActAs: enabled, still let in by the provider, never an
// admin), so they see only their own channels and request within their own
// Seerr quota. A delegate can do nothing else: no lists, no history, no
// recordings, no deletes.
//
// Delegates are answered only at the hosts REELTINEE_DELEGATE_HOSTS lists
// (a private name, as REELTINEE_PASSWORD_LOGIN_HOSTS); at any other Host,
// such as a public edge's, the routes are 404, token or not.
//
// Tokens come only from the environment (REELTINEE_DELEGATE_TOKEN_<NAME>);
// removing one from the environment revokes it at the next start. Only the
// SHA-256 of each is held in memory. Delegates follow the agents setting:
// with agents off they get 404 agents_off. server/README.md, "Delegates",
// is the contract.

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// DelegatePrefix starts every delegate token; 32 random bytes follow, base64url.
const DelegatePrefix = "kdg_"

var delegateRE = regexp.MustCompile(`^kdg_[A-Za-z0-9_-]{43}$`)

// DelegatePerMinute is each delegate's requests a minute.
const DelegatePerMinute = 120

// MemberEmailHeader names the member a delegate acts for.
const MemberEmailHeader = "X-Reeltinee-Member-Email"

// Delegate is a delegate the environment provisions.
type Delegate struct {
	// Name is from <NAME> (SEARCH is Search).
	Name string
	hash []byte
}

// DelegatesFromEnv reads REELTINEE_DELEGATE_TOKEN_<NAME> from env
// (os.Environ's form). A malformed token or name is an error.
func DelegatesFromEnv(env []string) ([]Delegate, error) {
	var out []Delegate
	seen := map[string]bool{}
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		suffix, ok := strings.CutPrefix(k, "REELTINEE_DELEGATE_TOKEN_")
		if !ok {
			continue
		}
		name := strings.ReplaceAll(strings.ToLower(suffix), "_", " ")
		if name != "" {
			name = strings.ToUpper(name[:1]) + name[1:]
		}
		if !nameRE.MatchString(name) {
			return nil, errors.New(k + ": a delegate's name is a letter, then up to 39 letters, digits or _")
		}
		tok := strings.TrimSpace(v)
		if !delegateRE.MatchString(tok) {
			return nil, errors.New(k + ": a delegate token is kdg_ and 43 base64url characters")
		}
		h := hash(tok)
		if seen[string(h)] {
			return nil, errors.New(k + ": the same token is set for two delegates")
		}
		seen[string(h)] = true
		out = append(out, Delegate{Name: name, hash: h})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// delegateFor is the delegate holding token, or nil. Every delegate's hash
// is compared, in constant time.
func (s *Service) delegateFor(token string) *Delegate {
	if !delegateRE.MatchString(token) {
		return nil
	}
	h := hash(token)
	var found *Delegate
	for i := range s.delegates {
		if subtle.ConstantTimeCompare(h, s.delegates[i].hash) == 1 {
			found = &s.delegates[i]
		}
	}
	return found
}

// memberEmail is the request's member email, normalised, or "" if absent,
// repeated or malformed.
func memberEmail(r *http.Request) string {
	vals := r.Header.Values(MemberEmailHeader)
	if len(vals) != 1 {
		return ""
	}
	e := strings.ToLower(strings.TrimSpace(vals[0]))
	if len(e) < 3 || len(e) > 254 || strings.Count(e, "@") != 1 || strings.HasPrefix(e, "@") || strings.HasSuffix(e, "@") {
		return ""
	}
	for _, c := range e {
		if c <= ' ' || c == ',' || c == ';' || c == '<' || c == '>' || c == '"' || c > unicode.MaxASCII {
			return ""
		}
	}
	return e
}

// memberByEmail is the one user whose identity the provider vouches for
// with email; "" if none or several.
func (s *Service) memberByEmail(ctx context.Context, email string) (string, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT DISTINCT user_id FROM identities WHERE email = ? LIMIT 2`, email)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return "", err
		}
		ids = append(ids, uid)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(ids) != 1 {
		return "", nil
	}
	return ids[0], nil
}

// delegated checks a delegate call (token, rate, member) and runs h as the
// member.
func (s *Service) delegated(action string, h func(ctx context.Context, w http.ResponseWriter, r *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		// Only at the private hosts REELTINEE_DELEGATE_HOSTS names: never
		// through a public address, even with a token.
		if s.delegateHost == nil || !s.delegateHost(r) {
			httpapi.Error(w, http.StatusNotFound, "not_found", "no such route")
			return
		}
		if r.Header.Get("Origin") != "" {
			httpapi.Error(w, http.StatusForbidden, "forbidden", "no browser origins")
			return
		}
		if !s.on.Load() {
			httpapi.Error(w, http.StatusNotFound, "agents_off", "agents are turned off on this server")
			return
		}
		scheme, tok, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		var d *Delegate
		if strings.EqualFold(scheme, "Bearer") {
			d = s.delegateFor(strings.TrimSpace(tok))
		}
		if d == nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="reeltinee-delegates"`)
			httpapi.Error(w, http.StatusUnauthorized, "invalid_token", "a delegate token is required")
			return
		}
		if wait := s.allow(&agent{tokenID: "delegate:" + d.Name, perMinute: DelegatePerMinute}, 1); wait > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
			httpapi.Error(w, http.StatusTooManyRequests, "rate_limited", "too many requests from this delegate")
			return
		}
		email := memberEmail(r)
		if email == "" {
			httpapi.Error(w, http.StatusBadRequest, "bad_request", "send the member's email in "+MemberEmailHeader)
			return
		}
		uid, err := s.memberByEmail(r.Context(), email)
		if err != nil {
			s.internal(w, err)
			return
		}
		if uid == "" {
			httpapi.Error(w, http.StatusForbidden, "not_a_member", "no Reeltinee member signs in with that email")
			return
		}
		actx, err := s.auth.ActAs(r.Context(), uid)
		if err != nil {
			if errors.Is(err, auth.ErrCannotAct) {
				httpapi.Error(w, http.StatusForbidden, "member_cannot_act", "this member can't use Reeltinee right now")
				return
			}
			s.log.Warn("delegate act as", "delegate", d.Name, "err", err)
			httpapi.Error(w, http.StatusServiceUnavailable, "unavailable", "Reeltinee couldn't check the member's sign-in; try again shortly")
			return
		}
		// Never the email: the user's ID is enough to follow a call.
		s.log.Info("delegate call", "delegate", d.Name, "action", action, "user_id", uid)
		h(actx, w, r)
	}
}

// registerDelegates adds the delegate routes.
func (s *Service) registerDelegates(api *httpapi.Server) {
	api.HandleFunc("GET /api/v1/delegate/live", s.delegated("live", s.delegateLive))
	api.HandleFunc("GET /api/v1/delegate/request/{kind}/{tmdb}", s.delegated("request_status", s.delegateRequest))
	api.HandleFunc("POST /api/v1/delegate/request/{kind}/{tmdb}", s.delegated("request", s.delegateRequest))
}

// LiveChannel is one channel in GET /api/v1/delegate/live's answer.
type LiveChannel struct {
	Title    string     `json:"title"`
	Number   float64    `json:"number,omitempty"`
	Now      *programme `json:"now,omitempty"`
	WatchURL string     `json:"watch_url"`
}

// liveFiller words say how to watch, not what: they never have to match.
var liveFiller = map[string]bool{"watch": true, "live": true, "on": true, "tv": true, "now": true, "the": true,
	"channel": true, "stream": true, "streaming": true, "game": true, "match": true, "vs": true, "v": true, "at": true, "a": true}

// liveWords are q's words that must all match, lower-cased; q itself if it
// is only filler.
func liveWords(q string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(q), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if !liveFiller[w] {
			out = append(out, w)
		}
	}
	if len(out) == 0 {
		return []string{strings.ToLower(strings.TrimSpace(q))}
	}
	return out
}

// liveMatch: every word is in the channel's name or the programme's title
// or subtitle. Channels whose programme matches come first (rank 0).
func liveMatch(words []string, channel string, on *programme) (bool, int) {
	ch := strings.ToLower(channel)
	var prog string
	if on != nil {
		prog = strings.ToLower(on.Title + " " + on.Subtitle)
	}
	inProg := on != nil
	for _, w := range words {
		p := strings.Contains(prog, w)
		if !p && !strings.Contains(ch, w) {
			return false, 0
		}
		inProg = inProg && p
	}
	if inProg {
		return true, 0
	}
	return true, 1
}

// watchURL is where the web app plays a channel live (web/src/lib/guide.ts
// guidePlayHref), on the server's public base URL.
func (s *Service) watchURL(ref string) string {
	return s.baseURL + "/play/" + strings.ReplaceAll(url.QueryEscape(ref), "+", "%20") + "?start=0&from=guide"
}

func (s *Service) delegateLive(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len(q) > 200 {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "q: 1 to 200 characters")
		return
	}
	limit := 5
	if l := r.URL.Query().Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 || n > 20 {
			httpapi.Error(w, http.StatusBadRequest, "bad_request", "limit: 1 to 20")
			return
		}
		limit = n
	}
	now := s.now()
	g, err := s.guide(ctx, now, now.Add(time.Minute))
	if err != nil {
		var te *toolError
		if errors.As(err, &te) {
			httpapi.Error(w, http.StatusBadGateway, "unavailable", "the guide is unavailable; try again shortly")
			return
		}
		s.internal(w, err)
		return
	}
	words := liveWords(q)
	var first, rest []LiveChannel
	for _, c := range g.Channels {
		var on *programme
		if len(c.Programmes) > 0 {
			p := c.Programmes[0]
			on = &p
		}
		ok, rank := liveMatch(words, c.Channel.Title, on)
		if !ok {
			continue
		}
		lc := LiveChannel{Title: c.Channel.Title, Number: c.Channel.Number, Now: on, WatchURL: s.watchURL(c.Channel.Ref)}
		if rank == 0 {
			first = append(first, lc)
		} else {
			rest = append(rest, lc)
		}
	}
	out := append(first, rest...)
	if len(out) > limit {
		out = out[:limit]
	}
	if out == nil {
		out = []LiveChannel{}
	}
	res := map[string]any{"channels": out}
	if g.Incomplete {
		res["note"] = "some guides are still loading"
	}
	httpapi.JSON(w, http.StatusOK, res)
}

var tmdbRE = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)

// delegateRequest asks (POST) or reads (GET) a title's Seerr state through
// the library's own route (/api/v1/tmdb/{kind}/{tmdb}/keep) as the member,
// and passes its answer on: {"state": ..., "release": ...} or its error.
func (s *Service) delegateRequest(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	kind, tmdb := r.PathValue("kind"), r.PathValue("tmdb")
	if (kind != "movie" && kind != "tv") || !tmdbRE.MatchString(tmdb) {
		httpapi.Error(w, http.StatusNotFound, "not_found", "kind is movie or tv, then a TMDB ID")
		return
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, "/api/v1/tmdb/"+kind+"/"+tmdb+"/keep", nil)
	if err != nil {
		s.internal(w, err)
		return
	}
	req.RemoteAddr = "127.0.0.1:0"
	rec := &recorder{h: http.Header{}}
	s.library.ServeHTTP(rec, req)
	if rec.status == 0 {
		rec.status = http.StatusOK
	}
	if rec.status == http.StatusNotFound && rec.body.Len() == 0 {
		httpapi.Error(w, http.StatusNotFound, "not_found", "requests aren't offered here")
		return
	}
	if ra := rec.h.Get("Retry-After"); ra != "" {
		w.Header().Set("Retry-After", ra)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(rec.status)
	_, _ = w.Write(bytes.TrimSpace(rec.body.Bytes()))
}
