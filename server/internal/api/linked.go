package api

import (
	"context"
	"errors"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// BindLinkedAccounts gives someone who just signed in with OIDC their
// account on each per-user source that can say which account their
// identity is linked to (source.SubjectLinker: Jellyfin with its SSO
// plugin), where they have none yet. So a member the onboarding broker
// made a linked Jellyfin account for sees their library at their first
// sign-in, without an admin mapping it. An account
// another user already holds is never given out a second time. Called by
// auth (OnOIDCSignIn); failures are logged and wait for the next sign-in.
func (s *Service) BindLinkedAccounts(ctx context.Context, userID, issuer, subject string) {
	// The check gets its own short budget: a slow linker may have spent ctx's.
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		s.checkLibrary(cctx, userID)
	}()
	for _, l := range s.reg.snapshot() {
		linker, ok := l.src.(source.SubjectLinker)
		if !ok || l.src.Identity() != source.PerUser {
			continue
		}
		var n int
		if err := s.st.R.QueryRowContext(ctx, `SELECT count(*) FROM source_accounts WHERE source_id = ? AND user_id = ?`,
			l.id, userID).Scan(&n); err != nil || n > 0 {
			continue
		}
		acct, err := linker.LinkedAccount(ctx, issuer, subject)
		if errors.Is(err, source.ErrNotFound) {
			continue
		}
		if err != nil {
			s.log.Warn("linked account lookup failed", "source_id", l.id, "user_id", userID, "err", err)
			continue
		}
		res, err := s.st.W.ExecContext(ctx, `INSERT INTO source_accounts (source_id, user_id, account_id)
			SELECT ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM source_accounts WHERE source_id = ? AND account_id = ?)
			ON CONFLICT (source_id, user_id) DO NOTHING`, l.id, userID, acct, l.id, acct)
		if err != nil {
			s.log.Warn("linked account not saved", "source_id", l.id, "user_id", userID, "err", err)
			continue
		}
		if added, _ := res.RowsAffected(); added == 0 {
			s.log.Warn("linked account already held by another user; not bound", "source_id", l.id, "user_id", userID)
			continue
		}
		s.log.Info("linked source account bound at sign-in", "source_id", l.id, "user_id", userID)
		s.triggerIndex(l.id)
	}
}
