//go:build seerr

package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/seerr"
	"github.com/reeltinee/reeltinee/internal/source"
)

func (s *Service) issueItem(ctx context.Context, a *access, v visible, id string) source.Item {
	ref := source.Ref{Source: v.id, Item: id}
	e, err := s.cat.Get(ctx, a.catalog, catalogKey(v, ref))
	if err == nil && (e.Kind == source.KindEpisode || e.Kind == source.KindSeason || e.ProviderIDs["tmdb"] != "") {
		return e.Item
	}
	if det, ok := v.src.(source.Detailer); ok {
		d, err := det.Detail(ctx, v.viewer(a.userID), id)
		if err == nil {
			return d.Item
		}
	}
	return e.Item
}

func (s *Service) issueTitle(ctx context.Context, a *access, v visible, it source.Item) (seerr.Kind, int, bool) {
	if it.Kind == source.KindEpisode {
		series := it.SeriesID
		if series == "" && it.ParentID != "" {
			if season := s.issueItem(ctx, a, v, it.ParentID); season.Kind == source.KindSeason {
				series = season.ParentID
			}
		}
		if series == "" {
			return "", 0, false
		}
		it = s.issueItem(ctx, a, v, series)
		if it.Kind != source.KindSeries {
			return "", 0, false
		}
	}
	return seerrTitle(it.Kind, it.ProviderIDs)
}

func (s *Service) issueOffered(r *http.Request, a *access, v visible, it source.Item) bool {
	if s.seerr == nil || a.restricted() || (it.Kind != source.KindMovie && it.Kind != source.KindSeries && it.Kind != source.KindEpisode) {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	m, ok, err := s.keepMember(ctx, r)
	if !ok || err != nil {
		return false
	}
	kind, tmdb, ok := s.issueTitle(ctx, a, v, it)
	if !ok {
		return false
	}
	// Seerr files an issue against its media entry: a title it has none
	// for (a streamed title nobody asked for) would answer not_in_seerr.
	st, err := s.seerr.Status(ctx, m, kind, tmdb)
	return err == nil && st.HasMedia
}

func (s *Service) reportIssue(w http.ResponseWriter, r *http.Request) {
	if s.seerr == nil {
		notFound(w)
		return
	}
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	if a.restricted() {
		// A kids profile reports nothing to the people who run the media.
		notFound(w)
		return
	}
	var req struct {
		Type    string          `json:"type"`
		Message json.RawMessage `json:"message"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		badRequest(w, "invalid problem report")
		return
	}
	var message string
	if len(req.Message) > 0 && (string(req.Message) == "null" || json.Unmarshal(req.Message, &message) != nil) {
		badRequest(w, "message must be a string")
		return
	}
	issueType := map[string]int{"video": 1, "audio": 2, "subtitles": 3, "other": 4}[req.Type]
	message = strings.TrimSpace(message)
	if issueType == 0 || utf8.RuneCountInString(message) > 500 {
		badRequest(w, "choose an issue type and use at most 500 characters")
		return
	}
	ref, v, ok := s.refFor(w, r, a, "ref")
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	member, ok, err := s.keepMember(ctx, r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !ok {
		httpapi.Error(w, http.StatusForbidden, "no_seerr_user", "problem reports aren't set up for your account")
		return
	}
	kind, tmdb, ok := s.issueTitle(ctx, a, v, s.issueItem(ctx, a, v, ref.Item))
	if !ok {
		notFound(w)
		return
	}
	switch err := s.seerr.ReportIssue(r.Context(), member, kind, tmdb, issueType, message); {
	case errors.Is(err, seerr.ErrNoAccount):
		httpapi.Error(w, http.StatusForbidden, "no_seerr_user", "problem reports aren't set up for your account")
	case errors.Is(err, seerr.ErrNotFound):
		httpapi.Error(w, http.StatusNotFound, "not_in_seerr", "the title has no media in Seerr")
	case err != nil:
		httpapi.Error(w, http.StatusBadGateway, "seerr_unavailable", "problem reports are unavailable; try again later")
	default:
		s.log.Info("seerr: reported issue", "user", a.userID, "kind", kind, "tmdb", tmdb, "issue_type", issueType)
		httpapi.JSON(w, http.StatusCreated, map[string]bool{"ok": true})
	}
}
