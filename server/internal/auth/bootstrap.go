package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/store"
)

// Bootstrap creates the first admin from Config.Admin when the database has
// no users at all. Once anyone exists it does nothing, so the settings can
// stay in place (or be removed) after the first start.
func (s *Service) Bootstrap(ctx context.Context) error {
	var n int
	if err := s.st.R.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&n); err != nil {
		return err
	}
	admin := s.cfg.Admin
	switch {
	case n > 0:
		return s.warnNoAdmin(ctx)
	case admin.Username == "":
		if s.oidc == nil {
			s.log.Warn("no users yet: set REELTINEE_ADMIN_USERNAME and REELTINEE_ADMIN_PASSWORD to create the first admin")
		} else {
			// Whoever signs in first through the provider gets an
			// ordinary account: nobody could then make an admin.
			s.log.Warn("no users yet, and no first admin: people who sign in with the identity provider get ordinary accounts; " +
				"set REELTINEE_ADMIN_USERNAME and REELTINEE_ADMIN_PASSWORD to create the first admin")
		}
		return nil
	case !ValidUsername(admin.Username):
		return errors.New("REELTINEE_ADMIN_USERNAME: 1 to 64 of a-z, 0-9, '.', '_', '-'")
	case !ValidPassword(admin.Password):
		return fmt.Errorf("REELTINEE_ADMIN_PASSWORD: %d to %d characters", MinPasswordLen, MaxPasswordLen)
	}
	username := strings.ToLower(admin.Username)
	hash, err := HashPassword(ctx, admin.Password)
	if err != nil {
		return err
	}
	created := false
	err = s.st.Tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&n); err != nil || n > 0 {
			return err
		}
		uid := id.New()
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, username, is_admin) VALUES (?, ?, 1)`, uid, username); err != nil {
			return err
		}
		if err := store.AddLoginHousehold(ctx, tx, uid, username); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO passwords (user_id, hash, updated_at) VALUES (?, ?, ?)`, uid, hash, s.now().Unix())
		created = err == nil
		return err
	})
	if created {
		s.log.Info("created the first admin", "username", username)
	}
	return err
}

// warnNoAdmin logs a warning if the server has users but no enabled admin,
// by account or by a group's policy: nobody can change its settings, and
// REELTINEE_ADMIN_* no longer creates one.
func (s *Service) warnNoAdmin(ctx context.Context) error {
	var admins int
	err := s.st.R.QueryRowContext(ctx, `SELECT count(*) FROM users u WHERE u.disabled = 0 AND (u.is_admin = 1 OR EXISTS (
		SELECT 1 FROM group_members gm JOIN groups g ON g.id = gm.group_id
		WHERE gm.user_id = u.id AND CAST(json_extract(g.policy, '$.admin') AS INTEGER) = 1))`).Scan(&admins)
	if err != nil {
		return err
	}
	if admins == 0 {
		s.log.Warn("no enabled admin: nobody can change the server's settings, and REELTINEE_ADMIN_USERNAME is read only " +
			"while there are no users; run `reeltinee reset-admin <username>` on the server to recover")
	}
	return nil
}

// ResetAdmin is the local recovery for a server nobody can administer
// (`reeltinee reset-admin`): it makes username an enabled admin by account,
// creating it if there is none. A non-empty password becomes its local
// password, ending its sessions; an empty one leaves its sign-in alone, for
// someone who signs in through the provider. A new account needs a
// password. It reports whether the account was created.
func ResetAdmin(ctx context.Context, st *store.Store, username, password string, now time.Time) (bool, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if !ValidUsername(username) {
		return false, errors.New("username: 1 to 64 of a-z, 0-9, '.', '_', '-'")
	}
	var hash string
	if password != "" {
		if !ValidPassword(password) {
			return false, fmt.Errorf("password: %d to %d characters", MinPasswordLen, MaxPasswordLen)
		}
		var err error
		if hash, err = HashPassword(ctx, password); err != nil {
			return false, err
		}
	}
	created := false
	err := st.Tx(ctx, func(tx *sql.Tx) error {
		var uid string
		err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE username = ? COLLATE NOCASE`, username).Scan(&uid)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if hash == "" {
				return fmt.Errorf("no user %q: give a password to create one", username)
			}
			uid, created = id.New(), true
			if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, username, is_admin) VALUES (?, ?, 1)`, uid, username); err != nil {
				return err
			}
			if err := store.AddLoginHousehold(ctx, tx, uid, username); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			if _, err := tx.ExecContext(ctx, `UPDATE users SET is_admin = 1, disabled = 0 WHERE id = ?`, uid); err != nil {
				return err
			}
		}
		if hash == "" {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO passwords (user_id, hash, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (user_id) DO UPDATE SET hash = excluded.hash, updated_at = excluded.updated_at`, uid, hash, now.Unix()); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, uid); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM pairings WHERE user_id = ? AND status = 'approved'`, uid)
		return err
	})
	return created, err
}
