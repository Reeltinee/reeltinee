package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/store"
)

// AdminUser is a user as admins see it.
type AdminUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	// Admin is whether the user is an admin, by their own flag or by a
	// group; AdminFlag is the flag alone (what create and PATCH "admin" set).
	Admin     bool      `json:"admin"`
	AdminFlag bool      `json:"admin_flag"`
	Disabled  bool      `json:"disabled"`
	CreatedAt time.Time `json:"created_at"`
	// LastSeenAt is the last use of any of their sessions, null if none.
	LastSeenAt *time.Time    `json:"last_seen_at"`
	SignIn     SignInMethods `json:"sign_in"`
	Groups     []UserGroup   `json:"groups"`
	// OIDC are the provider identities linked to the user, oldest first.
	OIDC []UserIdentity `json:"oidc"`
}

// UserIdentity is an OIDC identity linked to a user: the provider's issuer
// and its permanent subject for them.
type UserIdentity struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
}

// SignInMethods says how a user can sign in.
type SignInMethods struct {
	// Password: a local password is set.
	Password bool `json:"password"`
	// OIDC: an OIDC identity is linked.
	OIDC bool `json:"oidc"`
	// Devices is how many sessions (browsers, apps, paired TVs) are signed in.
	Devices int `json:"devices"`
}

// UserGroup is a group a user is in.
type UserGroup struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Admin: the group's policy makes its members admins.
	Admin bool `json:"admin"`
}

// UserList is GET /api/v1/admin/users. A household has a handful of
// users, so the list isn't paged.
type UserList struct {
	Users []AdminUser `json:"users"`
}

// CreateUserRequest is POST /api/v1/admin/users: a local (password) user.
type CreateUserRequest struct {
	Username    string  `json:"username"`
	Password    string  `json:"password"`
	DisplayName *string `json:"display_name"`
	Admin       bool    `json:"admin"`
}

// UpdateUserRequest is PATCH /api/v1/admin/users/{id}; absent fields are
// left alone.
type UpdateUserRequest struct {
	Disabled *bool `json:"disabled"`
	// Password sets (or resets) the user's local password, and signs out
	// their sessions (all but the caller's own, for their own password).
	Password *string `json:"password"`
	// Admin sets the user's own admin flag; a group can still make them one.
	Admin *bool `json:"admin"`
	// DisplayName and Email set the user's name and address; an empty email
	// clears it. Refused (409 managed_by_oidc) for an OIDC-linked user, whose
	// provider overwrites both at each sign-in, unless they already match.
	DisplayName *string `json:"display_name"`
	Email       *string `json:"email"`
}

// conflictError is a 409 with its own code.
type conflictError struct{ code, msg string }

func (e *conflictError) Error() string { return e.msg }

var (
	errOwnAccount  = &conflictError{"own_account", "you can't disable or delete your own account"}
	errLastAdmin   = &conflictError{"last_admin", "this is the last enabled admin; make another admin first"}
	errManagedOIDC = &conflictError{"managed_by_oidc", "this user's name and email come from the sign-in provider"}
)

// enabledAdmins counts the users who are admins and not disabled.
const enabledAdminsSQL = `SELECT count(*) FROM users u WHERE u.disabled = 0 AND ` + auth.IsAdminSQL

func (s *Service) users(ctx context.Context, userID string) ([]AdminUser, error) {
	q := `SELECT u.id, u.username, u.display_name, u.email, ` + auth.IsAdminSQL + `, u.is_admin, u.disabled, u.created_at,
		(SELECT max(last_seen_at) FROM sessions WHERE user_id = u.id),
		EXISTS (SELECT 1 FROM passwords WHERE user_id = u.id),
		EXISTS (SELECT 1 FROM identities WHERE user_id = u.id),
		(SELECT count(*) FROM sessions WHERE user_id = u.id AND expires_at > ?)
		FROM users u`
	args := []any{time.Now().Unix()}
	if userID != "" {
		q += ` WHERE u.id = ?`
		args = append(args, userID)
	}
	rows, err := s.st.R.QueryContext(ctx, q+` ORDER BY u.username`, args...)
	if err != nil {
		return nil, err
	}
	var out []AdminUser
	byID := map[string]int{}
	for rows.Next() {
		var (
			u        AdminUser
			created  int64
			lastSeen sql.NullInt64
		)
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Admin, &u.AdminFlag, &u.Disabled, &created,
			&lastSeen, &u.SignIn.Password, &u.SignIn.OIDC, &u.SignIn.Devices); err != nil {
			rows.Close()
			return nil, err
		}
		u.CreatedAt = time.Unix(created, 0).UTC()
		if lastSeen.Valid {
			t := time.Unix(lastSeen.Int64, 0).UTC()
			u.LastSeenAt = &t
		}
		u.Groups = []UserGroup{}
		u.OIDC = []UserIdentity{}
		byID[u.ID] = len(out)
		out = append(out, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = s.st.R.QueryContext(ctx, `SELECT gm.user_id, g.id, g.name, coalesce(CAST(json_extract(g.policy, '$.admin') AS INTEGER), 0) = 1
		FROM group_members gm JOIN groups g ON g.id = gm.group_id
		WHERE ? = '' OR gm.user_id = ? ORDER BY g.name`, userID, userID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var uid string
		var g UserGroup
		if err := rows.Scan(&uid, &g.ID, &g.Name, &g.Admin); err != nil {
			rows.Close()
			return nil, err
		}
		if i, ok := byID[uid]; ok {
			out[i].Groups = append(out[i].Groups, g)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = s.st.R.QueryContext(ctx, `SELECT user_id, issuer, subject FROM identities
		WHERE ? = '' OR user_id = ? ORDER BY created_at, issuer, subject`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var uid string
		var ident UserIdentity
		if err := rows.Scan(&uid, &ident.Issuer, &ident.Subject); err != nil {
			return nil, err
		}
		if i, ok := byID[uid]; ok {
			out[i].OIDC = append(out[i].OIDC, ident)
		}
	}
	return out, rows.Err()
}

func (s *Service) listUsers(w http.ResponseWriter, r *http.Request) {
	us, err := s.users(r.Context(), "")
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if us == nil {
		us = []AdminUser{}
	}
	httpapi.JSON(w, http.StatusOK, UserList{Users: us})
}

func (s *Service) writeUser(w http.ResponseWriter, r *http.Request, userID string, status int) {
	us, err := s.users(r.Context(), userID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if len(us) == 0 {
		notFound(w)
		return
	}
	httpapi.JSON(w, status, us[0])
}

func (s *Service) getUser(w http.ResponseWriter, r *http.Request) {
	s.writeUser(w, r, r.PathValue("id"), http.StatusOK)
}

var passwordRule = fmt.Sprintf("password must be %d to %d characters", auth.MinPasswordLen, auth.MaxPasswordLen)

// hashPassword hashes pw, answering 503 busy if no hashing slot comes free.
func (s *Service) hashPassword(w http.ResponseWriter, r *http.Request, pw string) (string, bool) {
	hash, err := auth.HashPassword(r.Context(), pw)
	if errors.Is(err, auth.ErrBusy) {
		w.Header().Set("Retry-After", "5")
		httpapi.Error(w, http.StatusServiceUnavailable, "busy", "too many passwords are being checked at once; try again shortly")
		return "", false
	}
	if err != nil {
		s.internalError(w, r, err)
		return "", false
	}
	return hash, true
}

// userWriteErr answers an error from a user change.
func (s *Service) userWriteErr(w http.ResponseWriter, r *http.Request, err error) {
	var ce *conflictError
	switch {
	case errors.As(err, &ce):
		httpapi.Error(w, http.StatusConflict, ce.code, ce.msg)
	case errors.Is(err, sql.ErrNoRows):
		notFound(w)
	case store.IsUnique(err, "users.username"):
		httpapi.Error(w, http.StatusConflict, "username_taken", "another user has that username")
	default:
		s.writeErr(w, r, err)
	}
}

func (s *Service) createUser(w http.ResponseWriter, r *http.Request) {
	var req CreateUserRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if !auth.ValidUsername(req.Username) {
		badRequest(w, "username must be 1 to 64 of a-z, 0-9, '.', '_', '-'")
		return
	}
	if !auth.ValidPassword(req.Password) {
		badRequest(w, "%s", passwordRule)
		return
	}
	display := ""
	if req.DisplayName != nil {
		display = strings.TrimSpace(*req.DisplayName)
		if utf8.RuneCountInString(display) > 100 || !utf8.ValidString(display) || strings.ContainsFunc(display, isControl) {
			badRequest(w, "display_name must be at most 100 characters, no control characters")
			return
		}
	}
	username := strings.ToLower(req.Username)
	ctx := r.Context()
	// Spare the hash for a name that's taken; the insert checks again.
	var taken int
	if err := s.st.R.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE username = ?`, username).Scan(&taken); err != nil {
		s.internalError(w, r, err)
		return
	}
	if taken > 0 {
		httpapi.Error(w, http.StatusConflict, "username_taken", "another user has that username")
		return
	}
	hash, ok := s.hashPassword(w, r, req.Password)
	if !ok {
		return
	}
	uid := id.New()
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, username, display_name, is_admin) VALUES (?, ?, ?, ?)`,
			uid, username, display, req.Admin); err != nil {
			return err
		}
		name := display
		if name == "" {
			name = username
		}
		if err := store.AddLoginHousehold(ctx, tx, uid, name); err != nil {
			return err
		}
		if err := s.LimitNewLogin(ctx, tx, uid); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO passwords (user_id, hash, updated_at) VALUES (?, ?, ?)`, uid, hash, time.Now().Unix())
		return err
	})
	if err != nil {
		s.userWriteErr(w, r, err)
		return
	}
	s.log.Info("user created", "user_id", uid, "username", username, "admin", req.Admin, "by", currentUser(r).ID)
	s.writeUser(w, r, uid, http.StatusCreated)
}

// validEmail is whether e (already trimmed) is one "@" between non-empty
// parts, with no whitespace, in at most 254 bytes.
func validEmail(e string) bool {
	local, domain, ok := strings.Cut(e, "@")
	return ok && local != "" && domain != "" && len(e) <= 254 &&
		!strings.Contains(domain, "@") && !strings.ContainsFunc(e, unicode.IsSpace)
}

func (s *Service) updateUser(w http.ResponseWriter, r *http.Request) {
	var req UpdateUserRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	uid := r.PathValue("id")
	me := currentUser(r)
	var display, email string
	if req.DisplayName != nil {
		display = strings.TrimSpace(*req.DisplayName)
		if utf8.RuneCountInString(display) > 128 || !utf8.ValidString(display) {
			badRequest(w, "display_name must be at most 128 characters")
			return
		}
	}
	if req.Email != nil {
		email = strings.TrimSpace(*req.Email)
		if email != "" && !validEmail(email) {
			badRequest(w, "email must be like name@example.com, at most 254 bytes")
			return
		}
	}
	var hash string
	if req.Password != nil {
		if !auth.ValidPassword(*req.Password) {
			badRequest(w, "%s", passwordRule)
			return
		}
		var ok bool
		if hash, ok = s.hashPassword(w, r, *req.Password); !ok {
			return
		}
	}
	ctx := r.Context()
	keepSession := ""
	if uid == me.ID {
		keepSession = auth.SessionFrom(ctx).ID
	}
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		if err := auth.HoldLoginToChange(ctx, tx, s.st, uid); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE id = ?`, uid).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return sql.ErrNoRows
		}
		if req.Disabled != nil && *req.Disabled && uid == me.ID {
			return errOwnAccount
		}
		if req.DisplayName != nil || req.Email != nil {
			var curName, curEmail string
			var linked bool
			if err := tx.QueryRowContext(ctx, `SELECT display_name, email, EXISTS (SELECT 1 FROM identities WHERE user_id = users.id)
				FROM users WHERE id = ?`, uid).Scan(&curName, &curEmail, &linked); err != nil {
				return err
			}
			if linked && (req.DisplayName != nil && display != curName || req.Email != nil && email != curEmail) {
				return errManagedOIDC
			}
			if req.DisplayName != nil {
				if _, err := tx.ExecContext(ctx, `UPDATE users SET display_name = ?, updated_at = unixepoch() WHERE id = ?`, display, uid); err != nil {
					return err
				}
			}
			if req.Email != nil {
				if _, err := tx.ExecContext(ctx, `UPDATE users SET email = ?, updated_at = unixepoch() WHERE id = ?`, email, uid); err != nil {
					return err
				}
			}
		}
		if req.Admin != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE users SET is_admin = ?, updated_at = unixepoch() WHERE id = ?`, *req.Admin, uid); err != nil {
				return err
			}
		}
		if req.Disabled != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE users SET disabled = ?, updated_at = unixepoch() WHERE id = ?`, *req.Disabled, uid); err != nil {
				return err
			}
			if *req.Disabled {
				// Every sign-in ends now (tokens go with their sessions),
				// and no TV pairing they approved can be collected.
				if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, uid); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM pairings WHERE user_id = ?`, uid); err != nil {
					return err
				}
			}
		}
		if req.Password != nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO passwords (user_id, hash, updated_at) VALUES (?, ?, ?)
				ON CONFLICT (user_id) DO UPDATE SET hash = excluded.hash, updated_at = excluded.updated_at`,
				uid, hash, time.Now().Unix()); err != nil {
				return err
			}
			// Whoever knew the old password is signed out, and can't collect
			// a TV pairing they approved before.
			if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id != ?`, uid, keepSession); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM pairings WHERE user_id = ? AND status = 'approved'`, uid); err != nil {
				return err
			}
		}
		if req.Admin != nil || req.Disabled != nil {
			if err := tx.QueryRowContext(ctx, enabledAdminsSQL).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return errLastAdmin
			}
		}
		return nil
	})
	if err != nil {
		s.userWriteErr(w, r, err)
		return
	}
	if req.Disabled != nil {
		// A per-user source's views follow its enabled users.
		s.triggerUserSources(ctx, uid)
	}
	s.log.Info("user changed", "user_id", uid, "by", me.ID,
		"disabled", ptrString(req.Disabled), "admin", ptrString(req.Admin), "password_set", req.Password != nil,
		"display_name_set", req.DisplayName != nil, "email_set", req.Email != nil)
	s.writeUser(w, r, uid, http.StatusOK)
}

func (s *Service) deleteUser(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("id")
	me := currentUser(r)
	ctx := r.Context()
	if uid == me.ID {
		s.userWriteErr(w, r, errOwnAccount)
		return
	}
	var sources []string
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT source_id FROM source_accounts WHERE user_id = ?`, uid)
		if err != nil {
			return err
		}
		for rows.Next() {
			var sid string
			if err := rows.Scan(&sid); err != nil {
				rows.Close()
				return err
			}
			sources = append(sources, sid)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		// Everything of theirs goes with them by foreign key: password,
		// identities, sessions and tokens, pairings, group memberships,
		// source accounts, watch state, favorites and live views.
		res, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, uid)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return sql.ErrNoRows
		}
		var n int
		if err := tx.QueryRowContext(ctx, enabledAdminsSQL).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return errLastAdmin
		}
		return nil
	})
	if err != nil {
		s.userWriteErr(w, r, err)
		return
	}
	for _, sid := range sources {
		if s.reg.get(sid) != nil {
			s.triggerIndex(sid)
		}
	}
	s.log.Info("user deleted", "user_id", uid, "by", me.ID)
	w.WriteHeader(http.StatusNoContent)
}

// triggerUserSources has the loaded per-user sources the user has an
// account on indexed again.
func (s *Service) triggerUserSources(ctx context.Context, uid string) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT source_id FROM source_accounts WHERE user_id = ?`, uid)
	if err != nil {
		s.log.Warn("user's sources", "user_id", uid, "err", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var sid string
		if rows.Scan(&sid) == nil && s.reg.get(sid) != nil {
			s.triggerIndex(sid)
		}
	}
}

func ptrString(b *bool) string {
	if b == nil {
		return "unchanged"
	}
	return fmt.Sprint(*b)
}
