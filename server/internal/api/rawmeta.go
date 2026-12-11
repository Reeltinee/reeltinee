package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// rawMetaReader is a source that can show an item's metadata as its
// upstream sent it, with secrets redacted: AIOStreams's Stremio meta.
type rawMetaReader interface {
	RawMeta(ctx context.Context, itemID string) (json.RawMessage, error)
}

// RawMeta is GET /api/v1/admin/sources/{id}/raw?ref=…: the upstream's
// answer for the item, as sent but with every trace of the manifest URL
// redacted, for admins checking which keys it sends.
type RawMeta struct {
	Ref string          `json:"ref"`
	Raw json.RawMessage `json:"raw"`
}

func (s *Service) sourceRawMeta(w http.ResponseWriter, r *http.Request) {
	row, ok := s.sourceFor(w, r)
	if !ok {
		return
	}
	ref, err := source.ParseRef(r.URL.Query().Get("ref"))
	if err != nil {
		badRequest(w, "ref must be an item reference")
		return
	}
	if ref.Source != row.ID {
		badRequest(w, "ref is another source's item")
		return
	}
	l := s.reg.get(row.ID)
	if !row.Enabled || l == nil {
		httpapi.Error(w, http.StatusConflict, "not_loaded", "the source is disabled or its settings don't load")
		return
	}
	rm, ok := l.src.(rawMetaReader)
	if !ok {
		httpapi.Error(w, http.StatusBadRequest, "not_supported", "this source kind has no raw metadata view")
		return
	}
	raw, err := rm.RawMeta(r.Context(), ref.Item)
	switch {
	case err == nil:
		httpapi.JSON(w, http.StatusOK, RawMeta{Ref: ref.String(), Raw: raw})
	case r.Context().Err() != nil:
	case errors.Is(err, source.ErrNotFound):
		notFound(w)
	default:
		s.log.Warn("raw meta failed", "source", row.ID, "err", redactText(err.Error()))
		httpapi.Error(w, http.StatusBadGateway, "source_unavailable", "the source couldn't be reached; try again later")
	}
}
