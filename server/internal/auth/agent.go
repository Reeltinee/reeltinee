package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrCannotAct is returned by ActAs when the user may not be acted for:
// unknown, disabled, or no longer let in by the OIDC provider.
var ErrCannotAct = errors.New("auth: the user can't be acted for")

type actingKey struct{}

// ActAs returns ctx carrying userID as the signed-in user, for in-process
// callers that act for a user without a session of theirs: the agent API
// (internal/agentapi), where each agent token is bound to one user.
// RequireUser lets a request with such a context through as that user;
// RequireAdmin never does, because the user is never an admin here. The
// same checks as a session's apply: the user must exist and be enabled,
// and a user with an OIDC identity is re-checked with the provider when
// the last check is older than OIDCRecheck (so Pocket ID stays the source
// of truth for members). Only code in this process can build such a
// context; nothing a client sends can.
func (s *Service) ActAs(ctx context.Context, userID string) (context.Context, error) {
	read := func() (*User, error) {
		u := &User{}
		var disabled bool
		var revoked sql.NullInt64
		err := s.st.R.QueryRowContext(ctx, `SELECT id, username, display_name, email, disabled, oidc_revoked_at FROM users WHERE id = ?`, userID).
			Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &disabled, &revoked)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return nil, fmt.Errorf("%w: no such user", ErrCannotAct)
		case err != nil:
			return nil, err
		case disabled:
			return nil, fmt.Errorf("%w: account disabled", ErrCannotAct)
		case revoked.Valid:
			return nil, fmt.Errorf("%w: the sign-in provider no longer lets them in", ErrCannotAct)
		}
		return u, nil
	}
	if _, err := read(); err != nil {
		return nil, err
	}
	if err := s.recheckUser(ctx, userID); err != nil {
		if errors.Is(err, errSessionEnded) || errors.Is(err, errDisabled) {
			return nil, fmt.Errorf("%w: %v", ErrCannotAct, err)
		}
		return nil, err
	}
	// The re-check may have revoked them.
	u, err := read()
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, userKey, u)
	return context.WithValue(ctx, actingKey{}, true), nil
}

// acting reports whether ctx came from ActAs.
func acting(ctx context.Context) bool {
	v, _ := ctx.Value(actingKey{}).(bool)
	return v && UserFrom(ctx) != nil
}
