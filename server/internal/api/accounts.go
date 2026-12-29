package api

import (
	"database/sql"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Account maps a Reeltinee user to their account on a per-user source (their
// Jellyfin user ID, say).
type Account struct {
	UserID    string `json:"user_id"`
	Username  string `json:"username"`
	AccountID string `json:"account_id"`
}

// AccountList is GET /api/v1/admin/sources/{id}/accounts.
type AccountList struct {
	Accounts []Account `json:"accounts"`
}

// SetAccountRequest is PUT /api/v1/admin/sources/{id}/accounts/{user}.
type SetAccountRequest struct {
	AccountID string `json:"account_id"`
}

func (s *Service) listAccounts(w http.ResponseWriter, r *http.Request) {
	row, ok := s.sourceFor(w, r)
	if !ok {
		return
	}
	rows, err := s.st.R.QueryContext(r.Context(), `SELECT u.id, u.username, sa.account_id
		FROM source_accounts sa JOIN users u ON u.id = sa.user_id WHERE sa.source_id = ? ORDER BY u.username`, row.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer rows.Close()
	out := AccountList{Accounts: []Account{}}
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.UserID, &a.Username, &a.AccountID); err != nil {
			s.internalError(w, r, err)
			return
		}
		out.Accounts = append(out.Accounts, a)
	}
	if err := rows.Err(); err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// userExists answers 404 for an unknown {user}.
func (s *Service) userExists(w http.ResponseWriter, r *http.Request) (string, bool) {
	uid := r.PathValue("user")
	var n int
	if err := s.st.R.QueryRowContext(r.Context(), `SELECT count(*) FROM users WHERE id = ?`, uid).Scan(&n); err != nil {
		s.internalError(w, r, err)
		return "", false
	}
	if n == 0 {
		notFound(w)
		return "", false
	}
	return uid, true
}

func (s *Service) setAccount(w http.ResponseWriter, r *http.Request) {
	var req SetAccountRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	row, ok := s.sourceFor(w, r)
	if !ok {
		return
	}
	uid, ok := s.userExists(w, r)
	if !ok {
		return
	}
	acct := strings.TrimSpace(req.AccountID)
	if acct == "" || len(acct) > 200 || !utf8.ValidString(acct) || strings.ContainsFunc(acct, isControl) {
		badRequest(w, "account_id must be 1 to 200 characters, no control characters")
		return
	}
	if l := s.reg.get(row.ID); l != nil && l.src.Identity() != source.PerUser {
		httpapi.Error(w, http.StatusConflict, "not_per_user", "this source has one account for everyone")
		return
	}
	ctx := r.Context()
	if _, err := s.st.W.ExecContext(ctx, `INSERT INTO source_accounts (source_id, user_id, account_id) VALUES (?, ?, ?)
		ON CONFLICT (source_id, user_id) DO UPDATE SET account_id = excluded.account_id`, row.ID, uid, acct); err != nil {
		s.internalError(w, r, err)
		return
	}
	if row.Enabled && s.reg.get(row.ID) != nil {
		// A new account may be a new view to index.
		s.triggerIndex(row.ID)
	}
	var a Account
	err := s.st.R.QueryRowContext(ctx, `SELECT u.id, u.username, sa.account_id FROM source_accounts sa JOIN users u ON u.id = sa.user_id
		WHERE sa.source_id = ? AND sa.user_id = ?`, row.ID, uid).Scan(&a.UserID, &a.Username, &a.AccountID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, a)
}

func (s *Service) deleteAccount(w http.ResponseWriter, r *http.Request) {
	row, ok := s.sourceFor(w, r)
	if !ok {
		return
	}
	res, err := s.st.W.ExecContext(r.Context(), `DELETE FROM source_accounts WHERE source_id = ? AND user_id = ?`, row.ID, r.PathValue("user"))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		notFound(w)
		return
	}
	if row.Enabled && s.reg.get(row.ID) != nil {
		// The account's view goes if no one else uses it.
		s.triggerIndex(row.ID)
	}
	w.WriteHeader(http.StatusNoContent)
}

// PendingAccount is an account on a per-user source set aside for someone
// by email, before they first sign in with OIDC: their first sign-in with
// that (verified) email maps it to them.
type PendingAccount struct {
	Email     string    `json:"email"`
	AccountID string    `json:"account_id"`
	CreatedAt time.Time `json:"created_at"`
}

// PendingAccountList is GET /api/v1/admin/sources/{id}/pending-accounts.
type PendingAccountList struct {
	PendingAccounts []PendingAccount `json:"pending_accounts"`
}

// SetPendingAccountRequest is PUT /api/v1/admin/sources/{id}/pending-accounts.
type SetPendingAccountRequest struct {
	Email     string `json:"email"`
	AccountID string `json:"account_id"`
}

// SetPendingAccountResponse answers SetPendingAccountRequest. If a user
// already has the email, the account is mapped to them at once
// (AppliedToUser) and nothing is left pending; otherwise Pending.
type SetPendingAccountResponse struct {
	Email         string `json:"email"`
	AccountID     string `json:"account_id"`
	Pending       bool   `json:"pending"`
	AppliedToUser string `json:"applied_to_user,omitempty"`
}

var errAmbiguousEmail = &conflictError{"ambiguous_email", "more than one user has this email; map the account to one of them instead"}

func (s *Service) listPendingAccounts(w http.ResponseWriter, r *http.Request) {
	row, ok := s.sourceFor(w, r)
	if !ok {
		return
	}
	rows, err := s.st.R.QueryContext(r.Context(), `SELECT email, account_id, created_at
		FROM pending_source_accounts WHERE source_id = ? ORDER BY email`, row.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer rows.Close()
	out := PendingAccountList{PendingAccounts: []PendingAccount{}}
	for rows.Next() {
		var (
			p       PendingAccount
			created int64
		)
		if err := rows.Scan(&p.Email, &p.AccountID, &created); err != nil {
			s.internalError(w, r, err)
			return
		}
		p.CreatedAt = time.Unix(created, 0).UTC()
		out.PendingAccounts = append(out.PendingAccounts, p)
	}
	if err := rows.Err(); err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, out)
}

func (s *Service) setPendingAccount(w http.ResponseWriter, r *http.Request) {
	var req SetPendingAccountRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	row, ok := s.sourceFor(w, r)
	if !ok {
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if !validEmail(email) || !utf8.ValidString(email) || strings.ContainsFunc(email, isControl) {
		badRequest(w, "email must be like name@example.com, at most 254 bytes")
		return
	}
	acct := strings.TrimSpace(req.AccountID)
	if acct == "" || len(acct) > 200 || !utf8.ValidString(acct) || strings.ContainsFunc(acct, isControl) {
		badRequest(w, "account_id must be 1 to 200 characters, no control characters")
		return
	}
	if l := s.reg.get(row.ID); l != nil && l.src.Identity() != source.PerUser {
		httpapi.Error(w, http.StatusConflict, "not_per_user", "this source has one account for everyone")
		return
	}
	ctx := r.Context()
	out := SetPendingAccountResponse{Email: email, AccountID: acct}
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		// Someone who already signed in gets the account now; matched by
		// email like the sign-in would, never by name.
		rows, err := tx.QueryContext(ctx, auth.UsersByEmailSQL, email)
		if err != nil {
			return err
		}
		var users []string
		for rows.Next() {
			var uid string
			if err := rows.Scan(&uid); err != nil {
				rows.Close()
				return err
			}
			users = append(users, uid)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		switch len(users) {
		case 0:
			out.Pending = true
			_, err = tx.ExecContext(ctx, `INSERT INTO pending_source_accounts (source_id, email, account_id) VALUES (?, ?, ?)
				ON CONFLICT (source_id, email) DO UPDATE SET account_id = excluded.account_id`, row.ID, email, acct)
			return err
		case 1:
			out.AppliedToUser = users[0]
			if _, err := tx.ExecContext(ctx, `INSERT INTO source_accounts (source_id, user_id, account_id) VALUES (?, ?, ?)
				ON CONFLICT (source_id, user_id) DO UPDATE SET account_id = excluded.account_id`, row.ID, users[0], acct); err != nil {
				return err
			}
			// An older pending entry for them would only be stale.
			_, err = tx.ExecContext(ctx, `DELETE FROM pending_source_accounts WHERE source_id = ? AND email = ?`, row.ID, email)
			return err
		default:
			return errAmbiguousEmail
		}
	})
	if err != nil {
		s.userWriteErr(w, r, err)
		return
	}
	if out.AppliedToUser != "" && row.Enabled && s.reg.get(row.ID) != nil {
		// A new account may be a new view to index.
		s.triggerIndex(row.ID)
	}
	httpapi.JSON(w, http.StatusOK, out)
}

func (s *Service) deletePendingAccount(w http.ResponseWriter, r *http.Request) {
	row, ok := s.sourceFor(w, r)
	if !ok {
		return
	}
	email := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("email")))
	if email == "" {
		badRequest(w, "email is required")
		return
	}
	res, err := s.st.W.ExecContext(r.Context(), `DELETE FROM pending_source_accounts WHERE source_id = ? AND email = ?`, row.ID, email)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		notFound(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// AccountsApplied is told of the sources a sign-in just mapped a pending
// account on (see auth.Service.OnAccountsApplied), so that their new
// views are indexed now rather than at the next pass.
func (s *Service) AccountsApplied(sourceIDs []string) {
	for _, sid := range sourceIDs {
		if s.reg.get(sid) != nil {
			s.triggerIndex(sid)
		}
	}
}
