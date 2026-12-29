package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/store"
)

const invitationPath = "/api/v1/admin/households/{household}/invitations"

// The issuer can sign out after sharing a link, but must still be allowed
// to invite someone when the link is used. Include admin rights from groups.
const invitationAdminSQL = `u.disabled = 0 AND u.oidc_revoked_at IS NULL AND ` + isAdminSQL
const hasInvitationAdminSQL = `EXISTS (SELECT 1 FROM users u WHERE u.id = household_invitations.issued_by AND ` + invitationAdminSQL + `)`

func (s *Service) registerInvitations(api *httpapi.Server) {
	api.Handle("GET "+invitationPath, s.RequireAdmin(s.invitationHandler(s.listInvitations)))
	api.Handle("POST "+invitationPath, s.RequireAdmin(s.invitationHandler(s.invite)))
	api.Handle("DELETE "+invitationPath+"/{id}", s.RequireAdmin(s.invitationHandler(s.revokeInvitation)))
	api.Handle("POST /api/v1/auth/invitations/accept", s.invitationHandler(s.acceptInvitation))
}

func (s *Service) invitationHandler(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !s.cfg.Profiles {
			httpapi.Error(w, 404, "profiles_off", "profiles are off on this server")
			return
		}
		if r.Method == http.MethodPost && !s.passwordAllowed(r) {
			httpapi.Error(w, 403, "password_login_disabled", "password sign-in is not offered here")
			return
		}
		next(w, r)
	}
}

type invitation struct {
	ID        string    `json:"id"`
	ExpiresAt time.Time `json:"expires_at"`
	Token     string    `json:"token,omitempty"`
}

func (s *Service) listInvitations(w http.ResponseWriter, r *http.Request) {
	rows, err := s.st.R.QueryContext(r.Context(), `SELECT id,expires_at FROM household_invitations WHERE household_id=? AND expires_at>? ORDER BY expires_at,id`, r.PathValue("household"), s.now().Unix())
	if err != nil {
		s.authError(w, err)
		return
	}
	defer rows.Close()
	items := []invitation{}
	for rows.Next() {
		var v invitation
		var expires int64
		if err := rows.Scan(&v.ID, &expires); err != nil {
			s.authError(w, err)
			return
		}
		v.ExpiresAt = time.Unix(expires, 0).UTC()
		items = append(items, v)
	}
	if err := rows.Err(); err != nil {
		s.authError(w, err)
		return
	}
	httpapi.JSON(w, 200, map[string]any{"items": items})
}

func (s *Service) revokeInvitation(w http.ResponseWriter, r *http.Request) {
	_, err := s.st.W.ExecContext(r.Context(), `DELETE FROM household_invitations WHERE id=? AND household_id=?`, r.PathValue("id"), r.PathValue("household"))
	if err != nil {
		s.authError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var (
	errInvalidInvitation = errors.New("invalid invitation")
	errFullHousehold     = errors.New("household full")
	errNeedsAdult        = errors.New("household needs a grown-up")
)

// The same lock as profile creation keeps two redemptions from both
// claiming the last spot. Never turn a kids-only login into a household
// with a grown-up but no PIN.
func checkInvitationHousehold(ctx context.Context, tx *sql.Tx, hh string) error {
	all, err := lockedProfiles(ctx, tx, hh)
	if err != nil {
		return err
	}
	if len(all) >= MaxProfilesPerHousehold {
		return errFullHousehold
	}
	if len(all) == 0 || hasKids(all) && len(grownUpPINs(all, "")) == 0 {
		return errNeedsAdult
	}
	return nil
}

func (s *Service) invitationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errInvalidInvitation), errors.Is(err, errNotHousehold):
		httpapi.Error(w, 404, "invalid_invitation", "the invitation is invalid, expired or already used")
	case errors.Is(err, errFullHousehold):
		httpapi.Error(w, 409, "profile_limit", "a household can have at most 12 profiles")
	case errors.Is(err, errNeedsAdult):
		httpapi.Error(w, 409, "grown_up_pin_needed", "merge this household with a grown-up who has a PIN first")
	case store.IsUnique(err, "users.username"):
		httpapi.Error(w, 409, "username_taken", "that login already exists. Ask an admin about a household merge")
	default:
		s.authError(w, err)
	}
}

func (s *Service) invite(w http.ResponseWriter, r *http.Request) {
	hh := r.PathValue("household")
	ctx := r.Context()
	now := s.now()
	v := invitation{ID: id.New(), ExpiresAt: now.Add(7 * 24 * time.Hour).UTC().Truncate(time.Second), Token: id.Token(32)}
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		if err := checkInvitationHousehold(ctx, tx, hh); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM household_invitations WHERE household_id=? AND expires_at<=?`, hh, now.Unix()); err != nil {
			return err
		}
		// A merge may have ended the admin's sign-in while we waited
		// for the kept household. Never issue a link on that authority.
		res, err := tx.ExecContext(ctx, `INSERT INTO household_invitations (id,household_id,issued_by,token_hash,expires_at)
			SELECT ?, ?, u.id, ?, ? FROM sessions s JOIN users u ON u.id = s.user_id
			WHERE s.id=? AND s.user_id=? AND s.expires_at>? AND `+invitationAdminSQL,
			v.ID, hh, hashToken(v.Token), v.ExpiresAt.Unix(), SessionFrom(ctx).ID, UserFrom(ctx).ID, s.now().Unix())
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errSessionEnded
		}
		return nil
	})
	if err != nil {
		s.invitationError(w, err)
		return
	}
	httpapi.JSON(w, 201, v)
}

func (s *Service) acceptInvitation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token    string `json:"token"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if ok, wait := s.loginByAddr.take("invitation/" + addrKey(clientAddr(r, s.cfg.TrustedProxies))); !ok {
		s.rateLimited(w, wait)
		return
	}
	name := strings.ToLower(req.Username)
	if !ValidUsername(name) || len(name) > MaxProfileNameRunes || !ValidPassword(req.Password) {
		httpapi.Error(w, 400, "bad_request", "use 1–40 letters, numbers, dots, underscores or hyphens for the username and a password of at least 8 characters")
		return
	}
	ctx := r.Context()
	digest := hashToken(req.Token)
	var hh string
	err := s.st.R.QueryRowContext(ctx, `SELECT household_id FROM household_invitations WHERE token_hash=? AND expires_at>? AND `+hasInvitationAdminSQL, digest, s.now().Unix()).Scan(&hh)
	if errors.Is(err, sql.ErrNoRows) {
		err = errInvalidInvitation
	}
	if err != nil {
		s.invitationError(w, err)
		return
	}
	hash, err := HashPassword(ctx, req.Password)
	if err != nil {
		s.busy(w)
		return
	}
	uid := id.New()
	err = s.st.Tx(ctx, func(tx *sql.Tx) error {
		if err := checkInvitationHousehold(ctx, tx, hh); err != nil {
			return err
		}
		// Recheck the issuer and expiry after hashing, in the same statement
		// that consumes the link. A username collision rolls it back too.
		res, err := tx.ExecContext(ctx, `DELETE FROM household_invitations WHERE token_hash=? AND household_id=? AND expires_at>? AND `+hasInvitationAdminSQL, digest, hh, s.now().Unix())
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errInvalidInvitation
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO users (id,username,is_admin) VALUES (?,?,0)`, uid, name); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO profiles (id,household_id,name) VALUES (?,?,?)`, uid, hh, name); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO household_logins (user_id,household_id,default_profile_id) VALUES (?,?,?)`, uid, hh, uid); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO passwords (user_id,hash,updated_at) VALUES (?,?,?)`, uid, hash, s.now().Unix())
		return err
	})
	if err != nil {
		s.invitationError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
