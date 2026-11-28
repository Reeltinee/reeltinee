//go:build seerr

package main

import (
	"log/slog"

	"github.com/reeltinee/reeltinee/internal/api"
	"github.com/reeltinee/reeltinee/internal/config"
	"github.com/reeltinee/reeltinee/internal/seerr"
)

// newKeep is "Keep in the library" (internal/api/keep.go), or nil when
// REELTINEE_SEERR_URL and REELTINEE_SEERR_TOKEN_FILE aren't both set. Built only
// with the seerr tag.
func newKeep(cfg *config.Config, log *slog.Logger) (*api.Keeper, error) {
	keep, err := seerr.New(seerr.Options{URL: cfg.SeerrURL, TokenFile: cfg.SeerrTokenFile})
	if err != nil {
		return nil, err
	}
	if keep != nil {
		log.Info("keep in the library: on", "url", cfg.SeerrURL)
	}
	return keep, nil
}
