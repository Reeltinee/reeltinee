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
type actingProfileKey struct{}

// actingKidsKey marks an ActAs context whose user's default profile, the
// one an agent acts as, is a kids profile (profiles on).
type actingKidsKey struct{}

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
	if s.cfg.Profiles {
		// An agent acts as the login's default profile: a kids one keeps
		// the kids lock (KidsProfile), as it would in the app.
		var profile, kind string
		err := s.st.R.QueryRowContext(ctx, `SELECT p.id,p.kind FROM household_logins hl JOIN profiles p ON p.id = hl.default_profile_id
			WHERE hl.user_id = ?`, userID).Scan(&profile, &kind)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		ctx = context.WithValue(ctx, actingProfileKey{}, profile)
		if kind == ProfileKids {
			ctx = context.WithValue(ctx, actingKidsKey{}, true)
		}
	}
	return context.WithValue(ctx, actingKey{}, true), nil
}

// ActiveKids reports whether ctx's active profile is a kids profile: its
// session's, or for an agent (ActAs) its login's default profile. Whether
// profiles are on is the caller's to check (Service.KidsProfile).
func ActiveKids(ctx context.Context) bool {
	if SessionFrom(ctx).Kids() {
		return true
	}
	v, _ := ctx.Value(actingKidsKey{}).(bool)
	return v && acting(ctx)
}

// acting reports whether ctx came from ActAs.
func acting(ctx context.Context) bool {
	v, _ := ctx.Value(actingKey{}).(bool)
	return v && UserFrom(ctx) != nil
}

// Forward returns ctx, a request's that RequireUser let through, marked so
// that in-process calls to the library made for that request (the "Describe
// it" assistant's tools, internal/assistant) pass RequireUser as the same
// user on the same session: its active profile, and a kids profile's
// limits, stay as they are. RequireAdmin still refuses such a call. ctx
// without a signed-in user is returned unchanged.
func Forward(ctx context.Context) context.Context {
	if UserFrom(ctx) == nil {
		return ctx
	}
	return context.WithValue(ctx, actingKey{}, true)
}

// UsersByEmailSQL selects each matching login once. Only local accounts
// without a provider identity use the editable user email.
const UsersByEmailSQL = `SELECT DISTINCT u.id FROM users u
 LEFT JOIN identities i ON i.user_id=u.id
 WHERE lower(trim(CASE WHEN i.user_id IS NULL THEN u.email ELSE i.email END))=lower(?)`
