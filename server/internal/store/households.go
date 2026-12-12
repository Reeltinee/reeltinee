package store

import (
	"context"
	"database/sql"
)

// Execer is what AddLoginHousehold writes through: a transaction or a pool.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// AddLoginHousehold gives a new login (a users row just inserted) its own
// household and one profile, its default, both with the user's id
// (server/docs/profiles.md). Call it in the transaction that inserts the
// user. Removing the login removes them again (the household_logins_last
// trigger), unless another login has joined the household.
func AddLoginHousehold(ctx context.Context, ex Execer, userID, name string) error {
	if _, err := ex.ExecContext(ctx, `INSERT INTO households (id, name) VALUES (?, ?)`, userID, name); err != nil {
		return err
	}
	if _, err := ex.ExecContext(ctx, `INSERT INTO profiles (id, household_id, name) VALUES (?, ?, ?)`, userID, userID, name); err != nil {
		return err
	}
	_, err := ex.ExecContext(ctx, `INSERT INTO household_logins (user_id, household_id, default_profile_id) VALUES (?, ?, ?)`,
		userID, userID, userID)
	return err
}
