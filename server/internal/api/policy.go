package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Policy is a group's permissions, groups.policy. A user's permissions
// combine their groups' policies:
//
//   - Admin: any group with "admin": true makes its members admins (read by
//     the auth package). Admins see every enabled source.
//
//   - Sources: the sources members may see, by ID, or "*" for every enabled
//     source. A user sees the union over their groups that set "sources";
//     a group that leaves it out grants nothing and restricts nothing, and a
//     user none of whose groups set it (or who is in no group) gets the
//     server's default policy (see DefaultPolicy). "sources": [] sees nothing.
//
//   - Prefer: source kinds, most preferred first, deciding which copy of a
//     film in several sources is listed (catalog.Access.Prefer). The lists of
//     the user's groups are joined in group-name order; with none, the
//     default policy's; with none there either, library sources over IPTV.
//
//   - Kids: "kids": {"max_age": 0 to 18, "allow_unrated": bool,
//     "live_categories": [names]} makes members a kids profile, enforced by
//     the catalog's queries (catalog.Restriction): films and series rated
//     for older than max_age are gone from every listing, search, detail,
//     row and ticket (0 is all ages only), those with no rating (or one the
//     server can't read) only when allow_unrated, and live TV is only the
//     channels in the named categories, none when the list is empty. A user
//     is restricted when any of their groups sets "kids", and several
//     combine to the strictest: the lowest max_age, allow_unrated only if
//     every one allows it, the categories every one lists. A user in no
//     group that sets it gets the default policy's, if it sets one. Admins
//     are never restricted.
//
// A per-user source is visible only to users mapped to an account on it
// (source_accounts), whatever the policy says.
type Policy struct {
	Admin   bool      `json:"admin,omitempty"`
	Sources *[]string `json:"sources,omitempty"`
	Prefer  []string  `json:"prefer,omitempty"`
	Kids    *Kids     `json:"kids,omitempty"`
}

// Kids is Policy.Kids.
type Kids struct {
	// MaxAge is the highest age rating allowed, 0 to 18.
	MaxAge int `json:"max_age"`
	// AllowUnrated allows titles with no rating.
	AllowUnrated bool `json:"allow_unrated"`
	// LiveCategories are the channel categories (by name) live TV is
	// limited to.
	LiveCategories []string `json:"live_categories"`
}

// Limits on a kids profile's live categories.
const (
	maxKidsAge        = 18
	maxKidsCategories = 500
	maxCategoryName   = 200
)

// AllSources in Policy.Sources means every enabled source.
const AllSources = "*"

// defaultPolicyKey is the settings row holding the default policy.
const defaultPolicyKey = "default_policy"

// DefaultPolicy applies to users in no group that sets "sources": every
// enabled source, unless an admin changes it. Reeltinee's usual home is one
// household where everyone sees everything; tighten it for anything wider.
func DefaultPolicy() Policy { return Policy{Sources: &[]string{AllSources}} }

// validatePolicy checks a policy an admin sent. Source IDs must exist;
// preferred kinds must be registered.
func (s *Service) validatePolicy(ctx context.Context, p *Policy) error {
	if p.Sources != nil {
		if len(*p.Sources) > 1000 {
			return errors.New("policy.sources: too many entries")
		}
		seen := map[string]bool{}
		var out []string
		for _, id := range *p.Sources {
			if seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
			if id == AllSources {
				continue
			}
			var n int
			if err := s.st.R.QueryRowContext(ctx, `SELECT count(*) FROM sources WHERE id = ?`, id).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return &userError{fmt.Sprintf("policy.sources: no source %q", clip(id, 64))}
			}
		}
		if out == nil {
			out = []string{}
		}
		p.Sources = &out
	}
	kinds := source.Kinds()
	var prefer []string
	for _, k := range p.Prefer {
		if !slices.Contains(kinds, k) {
			return &userError{fmt.Sprintf("policy.prefer: unknown source kind %q", clip(k, 64))}
		}
		if !slices.Contains(prefer, k) {
			prefer = append(prefer, k)
		}
	}
	p.Prefer = prefer
	if p.Kids != nil {
		k := *p.Kids
		if k.MaxAge < 0 || k.MaxAge > maxKidsAge {
			return &userError{fmt.Sprintf("policy.kids.max_age: 0 to %d", maxKidsAge)}
		}
		if len(k.LiveCategories) > maxKidsCategories {
			return &userError{"policy.kids.live_categories: too many entries"}
		}
		live := []string{}
		for _, n := range k.LiveCategories {
			n = strings.TrimSpace(n)
			switch {
			case n == "":
				return &userError{"policy.kids.live_categories: a category name can't be empty"}
			case len(n) > maxCategoryName:
				return &userError{"policy.kids.live_categories: a category name is too long"}
			case !slices.ContainsFunc(live, func(o string) bool { return strings.EqualFold(o, n) }):
				live = append(live, n)
			}
		}
		k.LiveCategories = live
		p.Kids = &k
	}
	return nil
}

// userError is a validation failure whose message is for the client.
type userError struct{ msg string }

func (e *userError) Error() string { return e.msg }

// requestError is a userError with its own error code.
type requestError struct{ code, msg string }

func (e *requestError) Error() string { return e.msg }

// writeErr answers a userError or requestError with 400 and anything else
// with 500.
func (s *Service) writeErr(w http.ResponseWriter, r *http.Request, err error) {
	var re *requestError
	if errors.As(err, &re) {
		httpapi.Error(w, http.StatusBadRequest, re.code, re.msg)
		return
	}
	var ue *userError
	if errors.As(err, &ue) {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", ue.msg)
		return
	}
	s.internalError(w, r, err)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// parsePolicy reads a stored policy, ignoring fields this server doesn't
// know (a newer server may have written them). One it can't read at all
// is the strictest kids profile (all ages, no unrated titles, no channel):
// a damaged policy must not free the people it was meant to restrict.
// Admins are never restricted, so they can still repair it.
func parsePolicy(raw string) Policy {
	if strings.TrimSpace(raw) == "" {
		return Policy{}
	}
	var p Policy
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return Policy{Kids: &Kids{}}
	}
	return p
}

// decodePolicy reads a policy from a request body field, strictly.
func decodePolicy(raw json.RawMessage) (Policy, error) {
	var p Policy
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, &userError{"policy: " + err.Error()}
	}
	return p, nil
}

func (s *Service) defaultPolicy(ctx context.Context) (Policy, error) {
	return defaultPolicyIn(ctx, s.st.R)
}

// policyReader is the read pool, or the transaction a login is made in.
type policyReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func defaultPolicyIn(ctx context.Context, q policyReader) (Policy, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, defaultPolicyKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultPolicy(), nil
	}
	if err != nil {
		return Policy{}, err
	}
	return parsePolicy(raw), nil
}

// visible is a source a user may see, as they see it.
type visible struct {
	*loaded
	// account is the user's account on a per-user source.
	account string
	scope   catalog.Scope
	// localState: watch state for this viewer stays in Reeltinee even where
	// the source keeps its own, because the viewer is a profile other than
	// its login's default (server/docs/profiles.md: upstream history syncs
	// only for the default profile).
	localState bool
}

// viewer is who a source is asked as.
func (v visible) viewer(userID string) source.Viewer {
	return source.Viewer{UserID: userID, Account: v.account}
}

// access is what one user may read.
type access struct {
	// userID is the login: its groups, source access and accounts.
	userID string
	// profileID is the active profile (server/docs/profiles.md): whose
	// watch state, favorites and preferences a request reads and writes.
	profileID string
	// householdID is the profile's household with profiles on, else "".
	householdID string
	admin       bool
	sources     map[string]visible
	catalog     catalog.Access
}

// accessFor works out a user's access from their groups, the default
// policy, their source accounts and the loaded sources.
func (s *Service) accessFor(ctx context.Context, userID string, isAdmin bool) (*access, error) {
	return s.accessForProfile(ctx, userID, userID, isAdmin)
}

// accessForProfile is accessFor with profileID as the active profile; a
// login's own default profile has its id, which accessFor uses.
func (s *Service) accessForProfile(ctx context.Context, userID, profileID string, isAdmin bool) (*access, error) {
	policies, err := s.groupPolicies(ctx, userID)
	if err != nil {
		return nil, err
	}
	kids, err := s.kidsOf(ctx, policies, isAdmin)
	if err != nil {
		return nil, err
	}
	var (
		allowed = map[string]bool{}
		all     = isAdmin
		set     bool
		prefer  []string
	)
	for _, p := range policies {
		if p.Sources != nil {
			set = true
			for _, id := range *p.Sources {
				all = all || id == AllSources
				allowed[id] = true
			}
		}
		for _, k := range p.Prefer {
			if !slices.Contains(prefer, k) {
				prefer = append(prefer, k)
			}
		}
	}
	if !set || prefer == nil {
		def, err := s.defaultPolicy(ctx)
		if err != nil {
			return nil, err
		}
		if !set && def.Sources != nil {
			for _, id := range *def.Sources {
				all = all || id == AllSources
				allowed[id] = true
			}
		}
		if prefer == nil {
			prefer = def.Prefer
		}
	}

	localState, householdID := false, ""
	if s.profiles {
		// With profiles on (profiles.go): kids limits are the profile's,
		// even on an admin's login, and every household sees every
		// source unless the server owner narrowed its household's; group
		// source limits and group kids limits no longer apply. An admin's
		// login sees every source, but not in a kids profile's hands.
		sc, err := s.scopeOf(ctx, userID, profileID)
		if err != nil {
			return nil, err
		}
		kids, localState, householdID = sc.kids, !sc.isDefault, sc.householdID
		if sc.missing || !isAdmin || sc.kids != nil {
			all, allowed = sc.sources == nil, map[string]bool{}
			if sc.sources != nil {
				for _, id := range *sc.sources {
					allowed[id] = true
				}
			}
		}
	}

	accounts := map[string]string{}
	rows, err := s.st.R.QueryContext(ctx, `SELECT source_id, account_id FROM source_accounts WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var src, acct string
		if err := rows.Scan(&src, &acct); err != nil {
			rows.Close()
			return nil, err
		}
		accounts[src] = acct
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Copies the user is partway through win the dedup, for them.
	progress, err := s.progressRefs(ctx, profileID)
	if err != nil {
		return nil, err
	}
	a := &access{userID: userID, profileID: profileID, householdID: householdID, admin: isAdmin, sources: map[string]visible{}, catalog: catalog.Access{Prefer: prefer, Progress: progress, Kids: kids}}
	for _, l := range s.reg.snapshot() {
		if !all && !allowed[l.id] {
			continue
		}
		v := visible{loaded: l, scope: catalog.Scope{SourceID: l.id}, localState: localState}
		if l.src.Identity() == source.PerUser {
			acct, ok := accounts[l.id]
			if !ok {
				continue
			}
			v.account, v.scope.ViewKey = acct, viewKey(acct)
		}
		a.sources[l.id] = v
		a.catalog.Scopes = append(a.catalog.Scopes, v.scope)
	}
	return a, nil
}

// groupPolicies are the policies of the user's groups, in group-name order.
func (s *Service) groupPolicies(ctx context.Context, userID string) ([]Policy, error) {
	return groupPoliciesIn(ctx, s.st.R, userID)
}

func groupPoliciesIn(ctx context.Context, q policyReader, userID string) ([]Policy, error) {
	rows, err := q.QueryContext(ctx, `SELECT g.policy FROM group_members gm JOIN groups g ON g.id = gm.group_id
		WHERE gm.user_id = ? ORDER BY g.name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var policies []Policy
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		policies = append(policies, parsePolicy(raw))
	}
	return policies, rows.Err()
}

// kidsOf is the kids profile of a user whose groups have policies, nil for
// none: the strictest of their groups' (Policy), else the default
// policy's. An admin has none.
func (s *Service) kidsOf(ctx context.Context, policies []Policy, isAdmin bool) (*catalog.Restriction, error) {
	if isAdmin {
		return nil, nil
	}
	def, err := s.defaultPolicy(ctx)
	if err != nil {
		return nil, err
	}
	return kidsIn(policies, def), nil
}

// kidsIn is kidsOf for someone who isn't an admin, given the default policy.
func kidsIn(policies []Policy, def Policy) *catalog.Restriction {
	var set []*Kids
	for _, p := range policies {
		if p.Kids != nil {
			set = append(set, p.Kids)
		}
	}
	if len(set) == 0 {
		if def.Kids == nil {
			return nil
		}
		set = append(set, def.Kids)
	}
	r := &catalog.Restriction{MaxAge: maxKidsAge, AllowUnrated: true, LiveCategories: slices.Clone(set[0].LiveCategories)}
	for _, k := range set {
		r.MaxAge = min(r.MaxAge, k.MaxAge)
		r.AllowUnrated = r.AllowUnrated && k.AllowUnrated
		r.LiveCategories = slices.DeleteFunc(r.LiveCategories, func(n string) bool {
			return !slices.ContainsFunc(k.LiveCategories, func(o string) bool { return strings.EqualFold(o, n) })
		})
	}
	return r
}

// Restricted reports whether the user has a kids profile (GET /api/v1/me
// says so, so apps can leave out what a kids profile may not do).
func (s *Service) Restricted(ctx context.Context, userID string, isAdmin bool) bool {
	policies, err := s.groupPolicies(ctx, userID)
	if err != nil {
		// Not knowing is not a reason to hide the app's controls; the
		// server decides every request itself.
		return false
	}
	r, err := s.kidsOf(ctx, policies, isAdmin)
	return err == nil && r != nil
}

// access is the signed-in user's access; on failure it has answered.
func (s *Service) access(w http.ResponseWriter, r *http.Request) (*access, bool) {
	u := currentUser(r)
	a, err := s.accessForProfile(r.Context(), u.ID, currentProfile(r), u.IsAdmin)
	if err != nil {
		s.internalError(w, r, err)
		return nil, false
	}
	return a, true
}
