package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/reeltinee/reeltinee/internal/auth"
)

// profilesKidsCopied is the settings key saying CopyKidsLimits has run.
const profilesKidsCopied = "profiles_kids_copied"

// CopyKidsLimits writes each login's effective kids limits (its groups' or
// the default policy's, the strictest; none for an admin) onto its default
// profile, making it a kids profile, once after the upgrade to households
// (server/docs/profiles.md). Until the profiles capability is on, group
// policy is still what the server enforces; this only fills the profiles
// in, and switching the capability on copies them again. A PIN set
// before the login was limited stays until then, as today.
func (s *Service) CopyKidsLimits(ctx context.Context) (int, error) {
	var done string
	err := s.st.R.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, profilesKidsCopied).Scan(&done)
	if err == nil {
		return 0, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	type login struct {
		id, profile string
		admin       bool
	}
	var logins []login
	rows, err := s.st.R.QueryContext(ctx, `SELECT u.id, hl.default_profile_id, `+auth.IsAdminSQL+`
		FROM users u JOIN household_logins hl ON hl.user_id = u.id ORDER BY u.id`)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var l login
		if err := rows.Scan(&l.id, &l.profile, &l.admin); err != nil {
			rows.Close()
			return 0, err
		}
		logins = append(logins, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	type limits struct {
		profile string
		value   []byte
	}
	var kids []limits
	for _, l := range logins {
		policies, err := s.groupPolicies(ctx, l.id)
		if err != nil {
			return 0, err
		}
		r, err := s.kidsOf(ctx, policies, l.admin)
		if err != nil {
			return 0, err
		}
		if r == nil {
			continue
		}
		cats := r.LiveCategories
		if cats == nil {
			cats = []string{}
		}
		v, err := json.Marshal(Kids{MaxAge: r.MaxAge, AllowUnrated: r.AllowUnrated, LiveCategories: cats})
		if err != nil {
			return 0, err
		}
		kids = append(kids, limits{l.profile, v})
	}
	err = s.st.Tx(ctx, func(tx *sql.Tx) error {
		for _, k := range kids {
			if _, err := tx.ExecContext(ctx, `UPDATE profiles SET kind = 'kids', kids_limits = ? WHERE id = ?`, string(k.value), k.profile); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, '"done"') ON CONFLICT (key) DO NOTHING`, profilesKidsCopied)
		return err
	})
	if err != nil {
		return 0, err
	}
	return len(kids), nil
}
