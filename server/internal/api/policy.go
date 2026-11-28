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

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Policy is a group's permissions, groups.policy. A user's permissions
// combine their groups' policies:
//
//   - Admin: any group with "admin": true makes its members admins (read by
//     the auth package). Admins see every enabled source.
//   - Sources: the sources members may see, by ID, or "*" for every enabled
//     source. A user sees the union over their groups that set "sources";
//     a group that leaves it out grants nothing and restricts nothing, and a
//     user none of whose groups set it (or who is in no group) gets the
//     server's default policy (see DefaultPolicy). "sources": [] sees nothing.
//   - Prefer: source kinds, most preferred first, deciding which copy of a
//     film in several sources is listed (catalog.Access.Prefer). The lists of
//     the user's groups are joined in group-name order; with none, the
//     default policy's; with none there either, library sources over IPTV.
//
// A per-user source is visible only to users mapped to an account on it
// (source_accounts), whatever the policy says.
type Policy struct {
	Admin   bool      `json:"admin,omitempty"`
	Sources *[]string `json:"sources,omitempty"`
	Prefer  []string  `json:"prefer,omitempty"`
}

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
// know (a newer server may have written them).
func parsePolicy(raw string) Policy {
	var p Policy
	json.Unmarshal([]byte(raw), &p)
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
	var raw string
	err := s.st.R.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, defaultPolicyKey).Scan(&raw)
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
}

// viewer is who a source is asked as.
func (v visible) viewer(userID string) source.Viewer {
	return source.Viewer{UserID: userID, Account: v.account}
}

// access is what one user may read.
type access struct {
	userID  string
	admin   bool
	sources map[string]visible
	catalog catalog.Access
}

// accessFor works out a user's access from their groups, the default
// policy, their source accounts and the loaded sources.
func (s *Service) accessFor(ctx context.Context, userID string, isAdmin bool) (*access, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT g.policy FROM group_members gm JOIN groups g ON g.id = gm.group_id
		WHERE gm.user_id = ? ORDER BY g.name`, userID)
	if err != nil {
		return nil, err
	}
	var policies []Policy
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return nil, err
		}
		policies = append(policies, parsePolicy(raw))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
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

	accounts := map[string]string{}
	rows, err = s.st.R.QueryContext(ctx, `SELECT source_id, account_id FROM source_accounts WHERE user_id = ?`, userID)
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
	progress, err := s.progressRefs(ctx, userID)
	if err != nil {
		return nil, err
	}
	a := &access{userID: userID, admin: isAdmin, sources: map[string]visible{}, catalog: catalog.Access{Prefer: prefer, Progress: progress}}
	for _, l := range s.reg.snapshot() {
		if !all && !allowed[l.id] {
			continue
		}
		v := visible{loaded: l, scope: catalog.Scope{SourceID: l.id}}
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

// access is the signed-in user's access; on failure it has answered.
func (s *Service) access(w http.ResponseWriter, r *http.Request) (*access, bool) {
	u := currentUser(r)
	a, err := s.accessFor(r.Context(), u.ID, u.IsAdmin)
	if err != nil {
		s.internalError(w, r, err)
		return nil, false
	}
	return a, true
}
