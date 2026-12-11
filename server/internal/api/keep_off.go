//go:build !seerr

package api

import (
	"context"
	"net/http"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Without the seerr build tag there is no "Keep in the library" (keep.go): no routes, and no title offers it.

// keepBuilt says this build has Keep.
const keepBuilt = false

// Keeper stands in for seerr.Client; Options.Seerr is always nil.
type Keeper struct{}

func (s *Service) registerKeep(func(string, http.HandlerFunc)) {}

// checkKeeps has no requests to check (notify.go).
func (s *Service) checkKeeps(context.Context) {}

func (s *Service) keepOffered(*http.Request, *access, visible, source.Ref, source.Item) bool {
	return false
}

func (s *Service) issueOffered(*http.Request, *access, visible, source.Item) bool {
	return false
}
