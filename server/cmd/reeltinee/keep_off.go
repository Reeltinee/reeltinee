//go:build !seerr

package main

import (
	"log/slog"

	"github.com/reeltinee/reeltinee/internal/api"
	"github.com/reeltinee/reeltinee/internal/config"
)

// newKeep: this build has no "Keep in the library" (built without the
// seerr tag), so REELTINEE_SEERR_URL is only warned about.
func newKeep(cfg *config.Config, log *slog.Logger) (*api.Keeper, error) {
	if cfg.SeerrURL != "" || cfg.SeerrTokenFile != "" {
		log.Warn("keep in the library: this build doesn't include it (built without the seerr tag); REELTINEE_SEERR_URL is ignored")
	}
	return nil, nil
}
