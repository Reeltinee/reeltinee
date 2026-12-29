package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// Nested profiles on the library's side (server/docs/profiles.md), all of
// it inert until Options.Profiles (REELTINEE_PROFILES) is on:
//
//   - the kids lock: a kids profile gets 403 kids_profile from scheduling,
//     stopping or deleting recordings, Keep requests and problem reports
//     (grownUp), and admin routes refuse it in auth.RequireAdmin;
//   - kids limits follow the active profile, even on an admin's login, in
//     place of group policy (profileScope);
//   - sources: every household sees every enabled source the login may
//     reach, unless the server owner narrowed it for that household
//     (households.sources); group source limits no longer apply;
//   - recordings belong to the household: every profile lists them, any
//     grown-up deletes them.

// grownUp serves h unless the request's active profile is a kids profile,
// which gets 403 kids_profile.
func (s *Service) grownUp(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.kidsProfile(r.Context()) {
			httpapi.Error(w, http.StatusForbidden, "kids_profile", "a kids profile can't do this; ask a grown-up")
			return
		}
		h(w, r)
	}
}

// kidsProfile reports whether profiles are on and ctx's active profile is a
// kids profile.
func (s *Service) kidsProfile(ctx context.Context) bool {
	return s.profiles && auth.ActiveKids(ctx)
}

// profileScope is what a profile changes about a login's access, with
// profiles on.
type profileScope struct {
	householdID string
	kids        *catalog.Restriction
	// sources is the household's narrowing of the server's sources, nil
	// for every one.
	sources *[]string
	// isDefault: the profile is its login's default, the one upstream watch
	// state (a library source's own) belongs to.
	isDefault bool
	missing   bool // the login has a household but its active profile is gone
}

// scopeOf reads profile's scope for login userID.
func (s *Service) scopeOf(ctx context.Context, userID, profileID string) (profileScope, error) {
	var (
		sc       profileScope
		kind     string
		limits   sql.NullString
		narrowed sql.NullString
		def      sql.NullString
	)
	err := s.st.R.QueryRowContext(ctx, `SELECT p.household_id, p.kind, p.kids_limits, h.sources,
		(SELECT default_profile_id FROM household_logins WHERE user_id = ?)
		FROM profiles p JOIN households h ON h.id = p.household_id WHERE p.id = ?`, userID, profileID).
		Scan(&sc.householdID, &kind, &limits, &narrowed, &def)
	if errors.Is(err, sql.ErrNoRows) {
		// Only logins the upgrade hasn't reached may use the old fallback.
		var linked bool
		if err := s.st.R.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM household_logins WHERE user_id = ?)", userID).Scan(&linked); err != nil {
			return sc, err
		}
		if linked {
			return profileScope{missing: true, sources: &[]string{}}, nil
		}
		return profileScope{isDefault: true}, nil
	}
	if err != nil {
		return sc, err
	}
	sc.isDefault = !def.Valid || def.String == profileID
	if kind == auth.ProfileKids {
		var k auth.KidsLimits
		if !limits.Valid || json.Unmarshal([]byte(limits.String), &k) != nil {
			// A damaged limit is the strictest, never none.
			k = auth.KidsLimits{}
		}
		sc.kids = &catalog.Restriction{MaxAge: min(max(k.MaxAge, 0), maxKidsAge), AllowUnrated: k.AllowUnrated,
			LiveCategories: slices.Clone(k.LiveCategories)}
		if sc.kids.LiveCategories == nil {
			sc.kids.LiveCategories = []string{}
		}
	}
	if narrowed.Valid {
		var ids []string
		if json.Unmarshal([]byte(narrowed.String), &ids) != nil {
			ids = []string{} // a damaged narrowing shows nothing rather than everything
		}
		sc.sources = &ids
	}
	return sc, nil
}

// LoginRights says what a login's own rights allow whatever its profile,
// for GET /me's permissions (auth.OnLoginRights).
func (s *Service) LoginRights(ctx context.Context, userID string, isAdmin bool) auth.LoginRights {
	var r auth.LoginRights
	r.Keep = s.seerr != nil
	set, err := s.dvrSettings(ctx)
	if err != nil || !set.Enabled || len(s.recorders()) == 0 {
		return r
	}
	switch {
	case isAdmin, set.Record == recordEveryone:
		r.Record = true
	case set.Record == recordPerUser:
		_ = s.st.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM dvr_recorders WHERE user_id = ?)`, userID).Scan(&r.Record)
	}
	return r
}

// AdminHousehold is one household in GET /api/v1/admin/households.
type AdminHousehold struct {
	ID       string      `json:"id"`
	Name     string      `json:"name"`
	Logins   []UserBrief `json:"logins"`
	Profiles int         `json:"profiles"`
	// Sources is the household's narrowing of the server's sources, null
	// for all of them.
	Sources *[]string `json:"sources"`
}

// AdminHouseholdList is GET /api/v1/admin/households.
type AdminHouseholdList struct {
	Items []AdminHousehold `json:"items"`
}

// HouseholdSourcesRequest is PUT /api/v1/admin/households/{id}/sources.
type HouseholdSourcesRequest struct {
	Sources *[]string `json:"sources"`
}

func (s *Service) registerProfiles(admin, change func(string, http.HandlerFunc)) {
	// Before profiles are on too: choosing whom to merge starts here.
	admin("GET /api/v1/admin/households", s.listHouseholds)
	s.registerHouseholdMerge(admin, change)
	change("PUT /api/v1/admin/households/{id}/sources", s.profilesOnly(s.putHouseholdSources))
}

// profilesOnly answers 404 profiles_off while profiles are off.
func (s *Service) profilesOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.profiles {
			httpapi.Error(w, http.StatusNotFound, "profiles_off", "profiles are off on this server")
			return
		}
		h(w, r)
	}
}

func (s *Service) listHouseholds(w http.ResponseWriter, r *http.Request) {
	list, err := s.households(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, AdminHouseholdList{Items: list})
}

// households are every household, by name.
func (s *Service) households(ctx context.Context) ([]AdminHousehold, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT h.id, h.name, h.sources,
		(SELECT count(*) FROM profiles p WHERE p.household_id = h.id)
		FROM households h ORDER BY h.name, h.id`)
	if err != nil {
		return nil, err
	}
	list := []AdminHousehold{}
	index := map[string]int{}
	for rows.Next() {
		var (
			h       AdminHousehold
			sources sql.NullString
		)
		if err := rows.Scan(&h.ID, &h.Name, &sources, &h.Profiles); err != nil {
			rows.Close()
			return nil, err
		}
		if sources.Valid {
			ids := []string{}
			_ = json.Unmarshal([]byte(sources.String), &ids)
			h.Sources = &ids
		}
		h.Logins = []UserBrief{}
		index[h.ID] = len(list)
		list = append(list, h)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = s.st.R.QueryContext(ctx, `SELECT hl.household_id, u.id, u.username
		FROM household_logins hl JOIN users u ON u.id = hl.user_id ORDER BY u.username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var hh string
		var u UserBrief
		if err := rows.Scan(&hh, &u.ID, &u.Username); err != nil {
			return nil, err
		}
		if i, ok := index[hh]; ok {
			list[i].Logins = append(list[i].Logins, u)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return list, nil
}

func (s *Service) putHouseholdSources(w http.ResponseWriter, r *http.Request) {
	var req HouseholdSourcesRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	var value any
	if req.Sources != nil {
		ids := []string{}
		for _, id := range *req.Sources {
			id = strings.TrimSpace(id)
			if id == "" || slices.Contains(ids, id) {
				continue
			}
			var n int
			if err := s.st.R.QueryRowContext(ctx, `SELECT count(*) FROM sources WHERE id = ?`, id).Scan(&n); err != nil {
				s.internalError(w, r, err)
				return
			}
			if n == 0 {
				httpapi.Error(w, http.StatusBadRequest, "bad_request", "sources: no source "+clip(id, 64))
				return
			}
			ids = append(ids, id)
		}
		b, _ := json.Marshal(ids)
		value = string(b)
	}
	res, err := s.st.W.ExecContext(ctx, `UPDATE households SET sources = ? WHERE id = ?`, value, r.PathValue("id"))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such household")
		return
	}
	s.log.Info("household sources changed", "household_id", r.PathValue("id"), "narrowed", req.Sources != nil,
		"by", currentUser(r).ID)
	w.WriteHeader(http.StatusNoContent)
}

// EndSessionPlays ends this server's plays made in sessionID, which a
// profile switch just ended (auth.OnSessionReplaced): their players get
// 409 ticket_ended. Another server's plays from it stop at their next media
// request, which finds the session gone.
func (s *Service) EndSessionPlays(sessionID string) { s.endSessionPlays(sessionID, "switched profile") }

func (s *Service) endSessionPlays(sessionID, why string) {
	for _, t := range s.plays.all() {
		if t.sessionID == sessionID {
			s.endTicket(context.Background(), t, why)
		}
	}
}
