package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/store"
)

// Group is a group as admins see it.
type Group struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// OIDCGroup is the provider group mapped to this one; members are kept
	// in step with the provider at each OIDC sign-in, so manual changes to
	// a mapped group's members last only until then.
	OIDCGroup *string   `json:"oidc_group"`
	Policy    Policy    `json:"policy"`
	Members   []Member  `json:"members"`
	CreatedAt time.Time `json:"created_at"`
}

// Member is a group member.
type Member struct {
	UserID   string `json:"user_id"`
	Username string `json:"username"`
}

// GroupList is GET /api/v1/admin/groups.
type GroupList struct {
	Groups []Group `json:"groups"`
}

// GroupRequest is POST /api/v1/admin/groups and PATCH .../{id}; in a
// PATCH absent fields are left alone, and oidc_group "" clears the mapping.
type GroupRequest struct {
	Name      *string         `json:"name"`
	OIDCGroup *string         `json:"oidc_group"`
	Policy    json.RawMessage `json:"policy"`
}

func (s *Service) groups(ctx context.Context, groupID string) ([]Group, error) {
	q := `SELECT id, name, oidc_group, policy, created_at FROM groups`
	var args []any
	if groupID != "" {
		q += ` WHERE id = ?`
		args = append(args, groupID)
	}
	rows, err := s.st.R.QueryContext(ctx, q+` ORDER BY name`, args...)
	if err != nil {
		return nil, err
	}
	var out []Group
	byID := map[string]int{}
	for rows.Next() {
		var g Group
		var oidc sql.NullString
		var policy string
		var created int64
		if err := rows.Scan(&g.ID, &g.Name, &oidc, &policy, &created); err != nil {
			rows.Close()
			return nil, err
		}
		if oidc.Valid {
			g.OIDCGroup = &oidc.String
		}
		g.Policy = parsePolicy(policy)
		g.CreatedAt = time.Unix(created, 0).UTC()
		g.Members = []Member{}
		byID[g.ID] = len(out)
		out = append(out, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = s.st.R.QueryContext(ctx, `SELECT gm.group_id, u.id, u.username FROM group_members gm
		JOIN users u ON u.id = gm.user_id WHERE ? = '' OR gm.group_id = ? ORDER BY u.username`, groupID, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var gid string
		var m Member
		if err := rows.Scan(&gid, &m.UserID, &m.Username); err != nil {
			return nil, err
		}
		if i, ok := byID[gid]; ok {
			out[i].Members = append(out[i].Members, m)
		}
	}
	return out, rows.Err()
}

func (s *Service) listGroups(w http.ResponseWriter, r *http.Request) {
	gs, err := s.groups(r.Context(), "")
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if gs == nil {
		gs = []Group{}
	}
	httpapi.JSON(w, http.StatusOK, GroupList{Groups: gs})
}

func (s *Service) writeGroup(w http.ResponseWriter, r *http.Request, groupID string, status int) {
	gs, err := s.groups(r.Context(), groupID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if len(gs) == 0 {
		notFound(w)
		return
	}
	httpapi.JSON(w, status, gs[0])
}

func (s *Service) getGroup(w http.ResponseWriter, r *http.Request) {
	s.writeGroup(w, r, r.PathValue("id"), http.StatusOK)
}

// groupFields validates a GroupRequest's fields that are set.
func (s *Service) groupFields(ctx context.Context, req GroupRequest) (name, oidc *string, policy *string, err error) {
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if n == "" || utf8.RuneCountInString(n) > 100 || !utf8.ValidString(n) || strings.ContainsFunc(n, isControl) {
			return nil, nil, nil, &userError{"name must be 1 to 100 characters, no control characters"}
		}
		name = &n
	}
	if req.OIDCGroup != nil {
		o := strings.TrimSpace(*req.OIDCGroup)
		if len(o) > 200 || !utf8.ValidString(o) || strings.ContainsFunc(o, isControl) {
			return nil, nil, nil, &userError{"oidc_group must be at most 200 characters, no control characters"}
		}
		oidc = &o
	}
	if len(req.Policy) > 0 {
		p, err := decodePolicy(req.Policy)
		if err != nil {
			return nil, nil, nil, err
		}
		if err := s.validatePolicy(ctx, &p); err != nil {
			return nil, nil, nil, err
		}
		enc := mustJSON(p)
		policy = &enc
	}
	return name, oidc, policy, nil
}

// conflict answers a uniqueness failure (a taken name or provider group).
func (s *Service) groupWriteErr(w http.ResponseWriter, r *http.Request, err error) {
	var ce *conflictError
	switch {
	case errors.As(err, &ce):
		httpapi.Error(w, http.StatusConflict, ce.code, ce.msg)
	case errors.Is(err, sql.ErrNoRows):
		notFound(w)
	case store.IsUnique(err, ""):
		httpapi.Error(w, http.StatusConflict, "conflict", "another group has that name or oidc_group")
	default:
		s.writeErr(w, r, err)
	}
}

// keepAnAdmin runs fn in a transaction and refuses it with errLastAdmin
// when it would take Reeltinee from having an enabled admin to having none.
func (s *Service) keepAnAdmin(ctx context.Context, fn func(*sql.Tx) error) error {
	return s.st.Tx(ctx, func(tx *sql.Tx) error {
		var before, after int
		if err := tx.QueryRowContext(ctx, enabledAdminsSQL).Scan(&before); err != nil {
			return err
		}
		if err := fn(tx); err != nil {
			return err
		}
		if before == 0 {
			return nil
		}
		if err := tx.QueryRowContext(ctx, enabledAdminsSQL).Scan(&after); err != nil {
			return err
		}
		if after == 0 {
			return errLastAdmin
		}
		return nil
	})
}

func nullable(s *string) any {
	if s == nil || *s == "" {
		return nil
	}
	return *s
}

func (s *Service) createGroup(w http.ResponseWriter, r *http.Request) {
	var req GroupRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if req.Name == nil {
		badRequest(w, "name is required")
		return
	}
	name, oidc, policy, err := s.groupFields(r.Context(), req)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	if policy == nil {
		p := "{}"
		policy = &p
	}
	gid := id.New()
	if _, err := s.st.W.ExecContext(r.Context(), `INSERT INTO groups (id, name, oidc_group, policy) VALUES (?, ?, ?, ?)`,
		gid, *name, nullable(oidc), *policy); err != nil {
		s.groupWriteErr(w, r, err)
		return
	}
	s.writeGroup(w, r, gid, http.StatusCreated)
}

func (s *Service) updateGroup(w http.ResponseWriter, r *http.Request) {
	var req GroupRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	gid := r.PathValue("id")
	name, oidc, policy, err := s.groupFields(r.Context(), req)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	err = s.keepAnAdmin(r.Context(), func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(r.Context(), `SELECT count(*) FROM groups WHERE id = ?`, gid).Scan(&n); err != nil || n == 0 {
			if err == nil {
				err = sql.ErrNoRows
			}
			return err
		}
		if name != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE groups SET name = ? WHERE id = ?`, *name, gid); err != nil {
				return err
			}
		}
		if oidc != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE groups SET oidc_group = ? WHERE id = ?`, nullable(oidc), gid); err != nil {
				return err
			}
		}
		if policy != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE groups SET policy = ? WHERE id = ?`, *policy, gid); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.groupWriteErr(w, r, err)
		return
	}
	s.writeGroup(w, r, gid, http.StatusOK)
}

func (s *Service) deleteGroup(w http.ResponseWriter, r *http.Request) {
	err := s.keepAnAdmin(r.Context(), func(tx *sql.Tx) error {
		return deleteOne(r.Context(), tx, `DELETE FROM groups WHERE id = ?`, r.PathValue("id"))
	})
	if err != nil {
		s.groupWriteErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteOne runs a DELETE and gives sql.ErrNoRows when it removed nothing.
func deleteOne(ctx context.Context, tx *sql.Tx, q string, args ...any) error {
	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Service) addMember(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.userExists(w, r)
	if !ok {
		return
	}
	gid := r.PathValue("id")
	res, err := s.st.W.ExecContext(r.Context(), `INSERT INTO group_members (group_id, user_id)
		SELECT id, ? FROM groups WHERE id = ? ON CONFLICT DO NOTHING`, uid, gid)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var exists int
		if err := s.st.R.QueryRowContext(r.Context(), `SELECT count(*) FROM groups WHERE id = ?`, gid).Scan(&exists); err != nil {
			s.internalError(w, r, err)
			return
		}
		if exists == 0 {
			notFound(w)
			return
		}
	}
	s.writeGroup(w, r, gid, http.StatusOK)
}

func (s *Service) removeMember(w http.ResponseWriter, r *http.Request) {
	err := s.keepAnAdmin(r.Context(), func(tx *sql.Tx) error {
		return deleteOne(r.Context(), tx, `DELETE FROM group_members WHERE group_id = ? AND user_id = ?`, r.PathValue("id"), r.PathValue("user"))
	})
	if err != nil {
		s.groupWriteErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DefaultPolicyBody is GET and PUT /api/v1/admin/settings/default-policy:
// the policy for users in no group that sets "sources". Admin can't be set
// here.
type DefaultPolicyBody struct {
	Policy Policy `json:"policy"`
}

func (s *Service) getDefaultPolicy(w http.ResponseWriter, r *http.Request) {
	p, err := s.defaultPolicy(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, DefaultPolicyBody{Policy: p})
}

func (s *Service) putDefaultPolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Policy json.RawMessage `json:"policy"`
	}
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if len(req.Policy) == 0 {
		badRequest(w, "policy is required")
		return
	}
	p, err := decodePolicy(req.Policy)
	if err == nil && p.Admin {
		err = &userError{"the default policy can't make anyone an admin"}
	}
	if err == nil {
		err = s.validatePolicy(r.Context(), &p)
	}
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	if p.Sources == nil {
		// Unset would mean "the built-in default" to a reader; say nothing.
		p.Sources = &[]string{}
	}
	if _, err := s.st.W.ExecContext(r.Context(), `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, defaultPolicyKey, mustJSON(p)); err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, DefaultPolicyBody{Policy: p})
}
