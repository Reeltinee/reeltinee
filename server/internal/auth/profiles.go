package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"hash/fnv"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
)

// Nested profiles: switching, managing profiles, PINs and the kids lock
// (server/docs/profiles.md). Everything here answers 404 profiles_off
// until REELTINEE_PROFILES switches the capability on; with it off the
// server keeps today's one-person-per-session model.

// Kids limits' bounds, as a group policy's kids block (internal/api).
const (
	maxKidsAge        = 18
	maxKidsCategories = 500
	maxCategoryName   = 200
)

// ProfilesOn says whether nested profiles are switched on.
func (s *Service) ProfilesOn() bool { return s.cfg.Profiles }

// Capabilities lists the optional features switched on, for
// GET /api/v1/server.
func (s *Service) Capabilities(*http.Request) []string {
	if s.cfg.Profiles {
		return []string{CapabilityProfiles}
	}
	return []string{}
}

// KidsProfile reports whether profiles are on and the request's active
// profile is a kids profile: what the kids lock refuses (RefuseKids) and
// whose limits apply.
func (s *Service) KidsProfile(ctx context.Context) bool {
	return s.cfg.Profiles && ActiveKids(ctx)
}

// RefuseKids answers 403 kids_profile and reports true when the request's
// active profile is a kids profile (profiles on). Handlers a kids profile
// may not use call it first.
func (s *Service) RefuseKids(w http.ResponseWriter, r *http.Request) bool {
	if !s.KidsProfile(r.Context()) {
		return false
	}
	httpapi.Error(w, http.StatusForbidden, "kids_profile", "a kids profile can't do this; ask a grown-up")
	return true
}

// requireProfiles serves h to a signed-in session while profiles are on,
// and answers 404 profiles_off, signed in or not, while they're off.
func (s *Service) requireProfiles(h http.HandlerFunc) http.Handler {
	return s.whileProfilesOn(s.RequireUser(h))
}

// whileProfilesOn serves h, which checks for itself who is asking, while
// profiles are on.
func (s *Service) whileProfilesOn(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.cfg.Profiles {
			httpapi.Error(w, http.StatusNotFound, "profiles_off", "profiles are off on this server")
			return
		}
		h.ServeHTTP(w, r)
	})
}

// registerProfiles adds the profiles endpoints.
func (s *Service) registerProfiles(api *httpapi.Server) {
	s.registerInvitations(api)
	api.Capabilities = s.Capabilities
	api.Handle("GET /api/v1/profiles", s.requireProfiles(s.listProfiles))
	api.Handle("POST /api/v1/profiles/switch", s.requireProfiles(s.switchProfile))
	api.Handle("POST /api/v1/profiles/switch/confirm", s.whileProfilesOn(http.HandlerFunc(s.confirmSwitchHandler)))
	api.Handle("POST /api/v1/profiles/switch/cancel", s.whileProfilesOn(http.HandlerFunc(s.cancelSwitchHandler)))
	api.Handle("POST /api/v1/profiles", s.requireProfiles(s.createProfile))
	api.Handle("PATCH /api/v1/profiles/{id}", s.requireProfiles(s.updateProfile))
	api.Handle("DELETE /api/v1/profiles/{id}", s.requireProfiles(s.deleteProfile))
	api.Handle("PUT /api/v1/profiles/{id}/pin", s.requireProfiles(s.setProfilePIN))
	api.Handle("POST /api/v1/profiles/grown-up-pin/verify", s.requireProfiles(s.verifyGrownUpPIN))
}

// querier is a *sql.DB or a *sql.Tx.
type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// profileRow is a stored profile.
type profileRow struct {
	Profile
	householdID string
	pinHash     string
}

func (p profileRow) kids() bool { return p.Kind == ProfileKids }

const profileCols = `id, household_id, name, kind, avatar, color, COALESCE(pin_hash, ''), kids_limits, created_at`

func scanProfile(sc interface{ Scan(...any) error }) (profileRow, error) {
	var (
		p       profileRow
		avatar  sql.NullString
		limits  sql.NullString
		created int64
	)
	if err := sc.Scan(&p.ID, &p.householdID, &p.Name, &p.Kind, &avatar, &p.Color, &p.pinHash, &limits, &created); err != nil {
		return p, err
	}
	if avatar.Valid && avatar.String != "" {
		p.Avatar = &avatar.String
	}
	p.PINSet = p.pinHash != "" && !p.kids()
	if p.kids() {
		k := KidsLimits{LiveCategories: []string{}}
		if limits.Valid {
			if err := json.Unmarshal([]byte(limits.String), &k); err != nil {
				// A damaged limit is the strictest one, never none.
				k = KidsLimits{LiveCategories: []string{}}
			}
		}
		if k.LiveCategories == nil {
			k.LiveCategories = []string{}
		}
		p.KidsLimits = &k
	}
	p.CreatedAt = time.Unix(created, 0).UTC()
	return p, nil
}

// householdProfiles are a household's profiles, oldest first.
func householdProfiles(ctx context.Context, q querier, household string) ([]profileRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+profileCols+` FROM profiles WHERE household_id = ? ORDER BY created_at, id`, household)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []profileRow
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

var errNotHousehold = errors.New("auth: no such profile in the household")

// householdProfile is one profile of the household, errNotHousehold if it
// isn't one of its.
func householdProfile(ctx context.Context, q querier, household, profileID string) (profileRow, error) {
	p, err := scanProfile(q.QueryRowContext(ctx, `SELECT `+profileCols+` FROM profiles WHERE id = ? AND household_id = ?`,
		profileID, household))
	if errors.Is(err, sql.ErrNoRows) {
		return p, errNotHousehold
	}
	return p, err
}

// householdName is the household's name.
func householdOf(ctx context.Context, q querier, household string) (Household, error) {
	h := Household{ID: household}
	err := q.QueryRowContext(ctx, `SELECT name FROM households WHERE id = ?`, household).Scan(&h.Name)
	return h, err
}

// grownUpPINs are the PIN hashes of the household's grown-ups that have
// one, but skip's.
func grownUpPINs(profiles []profileRow, skip string) []string {
	var out []string
	for _, p := range profiles {
		if !p.kids() && p.pinHash != "" && p.ID != skip {
			out = append(out, p.pinHash)
		}
	}
	return out
}

func onlyKids(all []profileRow) bool {
	return len(all) > 0 && !slices.ContainsFunc(all, func(p profileRow) bool { return !p.kids() })
}

// A nil result waives the gate. An inconsistent household with grown-ups
// but no usable PIN must stay locked, even if no PIN can pass the check.
func lockHashes(all []profileRow) []string {
	if onlyKids(all) {
		return nil
	}
	return append([]string{}, grownUpPINs(all, "")...)
}

// Serialize changes to household membership and PINs before checking
// capacity or the last PIN. A row update takes a lock on both backends.
func lockedProfiles(ctx context.Context, tx *sql.Tx, household string) ([]profileRow, error) {
	res, err := tx.ExecContext(ctx, `UPDATE households SET name = name WHERE id = ?`, household)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, errNotHousehold
	}
	return householdProfiles(ctx, tx, household)
}

func hasKids(profiles []profileRow) bool {
	return slices.ContainsFunc(profiles, func(p profileRow) bool { return p.kids() })
}

// inGrant reports whether a session with grant may reach p.
func inGrant(grant string, p profileRow) bool { return grant != GrantKids || p.kids() }

// profileError answers the errors these handlers share.
func (s *Service) profileError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errLastPIN):
		httpapi.Error(w, http.StatusConflict, "last_grown_up_pin", "the last grown-up PIN can't be cleared while there's a kids profile")
	case errors.Is(err, errNotHousehold):
		httpapi.Error(w, http.StatusNotFound, "profile_not_found", "no such profile in this household")
	default:
		s.authError(w, err)
	}
}

// noHousehold answers for a session whose login has no household yet:
// the upgrade gives every login one, so this is a login made by a server
// from before it.
func (s *Service) noHousehold(w http.ResponseWriter, sess *Session) bool {
	if sess.HouseholdID != "" {
		return false
	}
	s.log.Error("profiles: a session's login has no household", "session_id", sess.ID, "user_id", sess.UserID)
	httpapi.Error(w, http.StatusConflict, "no_household", "this account has no household yet; ask the server's admin")
	return true
}

func (s *Service) listProfiles(w http.ResponseWriter, r *http.Request) {
	sess := SessionFrom(r.Context())
	if s.noHousehold(w, sess) {
		return
	}
	h, err := householdOf(r.Context(), s.st.R, sess.HouseholdID)
	if err != nil {
		s.authError(w, err)
		return
	}
	all, err := householdProfiles(r.Context(), s.st.R, sess.HouseholdID)
	if err != nil {
		s.authError(w, err)
		return
	}
	list := ProfileList{KidsPINExempt: sess.Kids() && onlyKids(all), Household: h, Profiles: []Profile{}, ActiveProfileID: sess.ProfileID, Grant: sess.Grant}
	for _, p := range all {
		if inGrant(sess.Grant, p) {
			list.Profiles = append(list.Profiles, p.Profile)
		}
	}
	httpapi.JSON(w, http.StatusOK, list)
}

// pinKey is what wrong PIN guesses are counted against with profiles on:
// the session lineage. Unpaired kids sessions also share a login budget.
func pinKey(sess *Session) string { return "session\x00" + sess.Lineage }

// checkPINAny spends one of the device's PIN tries and checks pin against
// each of hashes. Like checkPIN it writes the answer itself unless the PIN
// was right; a right PIN gives the try back.
func (s *Service) checkPINAny(w http.ResponseWriter, r *http.Request, sess *Session, hashes []string, pin string) bool {
	keys := []string{pinKey(sess)}
	if sess.Kids() && sess.Grant == "" {
		keys = append(keys, "kids-login\x00"+sess.UserID)
	}
	refund := func(charged []string) {
		for _, key := range charged {
			s.pinBySession.give(key)
		}
	}
	for i, key := range keys {
		if ok, wait := s.pinBySession.take(key); !ok {
			refund(keys[:i])
			s.rateLimited(w, wait)
			return false
		}
	}
	if !ValidPIN(pin) {
		httpapi.Error(w, http.StatusForbidden, "wrong_pin", "wrong PIN")
		return false
	}
	for _, hash := range hashes {
		ok, _, err := VerifyPassword(r.Context(), pin, hash)
		if errors.Is(err, ErrBusy) || r.Context().Err() != nil {
			refund(keys)
			s.busy(w)
			return false
		}
		if err != nil {
			s.log.Error("stored PIN hash unreadable", "household_id", sess.HouseholdID, "err", err)
		}
		if ok {
			refund(keys)
			return true
		}
	}
	s.log.Info("wrong PIN", "session_id", sess.ID, "household_id", sess.HouseholdID, "addr", clientAddr(r, s.cfg.TrustedProxies))
	httpapi.Error(w, http.StatusForbidden, "wrong_pin", "wrong PIN")
	return false
}

// switchPIN is the one PIN switching from the session's profile to target
// needs (docs: "POST /api/v1/profiles/switch"): the target grown-up's own,
// else, leaving a kids profile, any grown-up's. code is the error a
// missing PIN answers; hashes nil means no PIN is needed.
func switchPIN(sess *Session, all []profileRow, target profileRow) (hashes []string, code string) {
	if !target.kids() && target.pinHash != "" {
		return []string{target.pinHash}, "pin_required"
	}
	if sess.Kids() && !(sess.Grant == GrantKids && target.kids()) {
		return lockHashes(all), "grown_up_pin_required"
	}
	return nil, ""
}

func (s *Service) switchProfile(w http.ResponseWriter, r *http.Request) {
	var req SwitchProfileRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	u, sess := UserFrom(ctx), SessionFrom(ctx)
	if s.noHousehold(w, sess) {
		return
	}
	all, err := householdProfiles(ctx, s.st.R, sess.HouseholdID)
	if err != nil {
		s.authError(w, err)
		return
	}
	i := slices.IndexFunc(all, func(p profileRow) bool { return p.ID == req.ProfileID })
	if i < 0 {
		s.profileError(w, errNotHousehold)
		return
	}
	target := all[i]
	if !inGrant(sess.Grant, target) {
		httpapi.Error(w, http.StatusForbidden, "profile_not_allowed", "this TV can only switch between kids profiles")
		return
	}
	if hashes, code := switchPIN(sess, all, target); hashes != nil {
		if req.PIN == nil || *req.PIN == "" {
			msg := "this profile has a PIN"
			if code == "grown_up_pin_required" {
				msg = "leaving a kids profile needs a grown-up's PIN"
			}
			httpapi.Error(w, http.StatusForbidden, code, msg)
			return
		}
		if !s.checkPINAny(w, r, sess, hashes, *req.PIN) {
			return
		}
	}
	if req.Prepare {
		token, err := s.prepareSwitch(ctx, sess, target.ID, pinState(sess, all, target))
		if err != nil {
			if errors.Is(err, errSessionEnded) {
				s.authError(w, err)
			} else {
				s.switchError(w, err)
			}
			return
		}
		httpapi.JSON(w, http.StatusOK, SwitchPrepared{SwitchToken: token, ExpiresIn: int(SwitchPrepareTTL / time.Second), Profile: target.Profile})
		return
	}
	t, next, err := s.replaceSession(ctx, sess, target)
	if err != nil {
		s.authError(w, err)
		return
	}
	s.log.Info("profile switched", "user_id", u.ID, "old_session_id", sess.ID, "session_id", t.SessionID,
		"from_profile", sess.ProfileID, "to_profile", target.ID)
	if s.onReplaced != nil {
		s.onReplaced(sess.ID)
	}
	me, err := s.buildMe(ctx, u, next)
	if err != nil {
		s.profileError(w, err) // it may have been removed right after
		return
	}
	s.writeTokensMe(w, t, sess.ViaCookie, me)
}

// replaceSession switches sess to target in one step.
func (s *Service) replaceSession(ctx context.Context, sess *Session, target profileRow) (t Tokens, next *Session, err error) {
	err = s.st.Tx(ctx, func(tx *sql.Tx) error {
		if err := s.holdHousehold(ctx, tx, sess.UserID); err != nil {
			return err
		}
		if err := s.holdLogin(ctx, tx, sess.UserID); err != nil {
			return err
		}
		if err := s.holdSession(ctx, tx, sess.ID); err != nil {
			return err
		}
		t, next, err = s.succeed(ctx, tx, sess, target, "", nil)
		return err
	})
	return t, next, err
}

// succeed ends sess, which the caller holds, and starts its successor on
// target: the same login, sign-in method and time, device and grant, new
// tokens, the first refresh token refresh ("" for a random one). The old
// session's tokens are gone on every server the moment this commits, and
// its device's push registration follows to the new one. made, if set, runs
// with the new session's id before the old one goes.
func (s *Service) succeed(ctx context.Context, tx *sql.Tx, sess *Session, target profileRow, refresh string, made func(string) error) (Tokens, *Session, error) {
	var (
		method, name, kind string
		created, lastAuth  int64
		grant              sql.NullString
		lineage            string
	)
	err := tx.QueryRowContext(ctx, `SELECT method, device_name, device_kind, created_at, last_auth_at, device_grant,
		COALESCE(lineage_id, id) FROM sessions WHERE id = ? AND expires_at > ?`, sess.ID, s.now().Unix()).
		Scan(&method, &name, &kind, &created, &lastAuth, &grant, &lineage)
	if errors.Is(err, sql.ErrNoRows) {
		return Tokens{}, nil, errSessionEnded
	}
	if err != nil {
		return Tokens{}, nil, err
	}
	t, err := s.createSession(ctx, tx, newSession{
		userID: sess.UserID, method: method, deviceName: name, deviceKind: kind,
		authAt: time.Unix(lastAuth, 0), createdAt: time.Unix(created, 0),
		profileID: target.ID, grant: grant.String, lineage: lineage, refresh: refresh,
	})
	if err != nil {
		return Tokens{}, nil, err
	}
	if made != nil {
		if err := made(t.SessionID); err != nil {
			return Tokens{}, nil, err
		}
	}
	// Switches that led to sess lead to its successor now (switchedFrom).
	if _, err := tx.ExecContext(ctx, `UPDATE profile_switches SET successor_id = ? WHERE successor_id = ?`, t.SessionID, sess.ID); err != nil {
		return Tokens{}, nil, err
	}
	// Transfer registrations before deleting the old session clears them.
	if _, err := tx.ExecContext(ctx, `UPDATE push_devices SET session_id = ?, profile_id = ? WHERE session_id = ?`,
		t.SessionID, target.ID, sess.ID); err != nil {
		return Tokens{}, nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, sess.ID); err != nil {
		return Tokens{}, nil, err
	}
	return t, &Session{ID: t.SessionID, UserID: sess.UserID, Method: method, LastAuthAt: time.Unix(lastAuth, 0),
		ViaCookie: sess.ViaCookie, ProfileID: target.ID, HouseholdID: target.householdID, ProfileKind: target.Kind,
		Grant: grant.String, Lineage: lineage}, nil
}

// validName trims and checks a profile name.
func validName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	return name, n >= 1 && n <= MaxProfileNameRunes && !strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// validKids checks and cleans kids limits, as a group policy's kids block.
func validKids(k KidsLimits) (KidsLimits, string) {
	if k.MaxAge < 0 || k.MaxAge > maxKidsAge {
		return k, "kids_limits.max_age: 0 to 18"
	}
	if len(k.LiveCategories) > maxKidsCategories {
		return k, "kids_limits.live_categories: too many entries"
	}
	live := []string{}
	for _, n := range k.LiveCategories {
		n = strings.TrimSpace(n)
		switch {
		case n == "":
			return k, "kids_limits.live_categories: a category name can't be empty"
		case len(n) > maxCategoryName:
			return k, "kids_limits.live_categories: a category name is too long"
		case !slices.ContainsFunc(live, func(o string) bool { return strings.EqualFold(o, n) }):
			live = append(live, n)
		}
	}
	k.LiveCategories = live
	return k, ""
}

// colorFor picks a profile's initials color from its name.
func colorFor(name string) string {
	h := fnv.New32a()
	h.Write([]byte(strings.ToLower(name)))
	return AvatarColors[h.Sum32()%uint32(len(AvatarColors))]
}

func invalidProfile(w http.ResponseWriter, msg string) {
	httpapi.Error(w, http.StatusUnprocessableEntity, "invalid_profile", msg)
}

func (s *Service) createProfile(w http.ResponseWriter, r *http.Request) {
	if s.RefuseKids(w, r) {
		return
	}
	var req CreateProfileRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	sess := SessionFrom(ctx)
	if s.noHousehold(w, sess) {
		return
	}
	name, ok := validName(req.Name)
	if !ok {
		invalidProfile(w, "name: 1 to 40 characters")
		return
	}
	var limits []byte
	switch req.Kind {
	case ProfileGrownUp:
		if req.KidsLimits != nil {
			invalidProfile(w, "kids_limits: only a kids profile has them")
			return
		}
	case ProfileKids:
		if req.KidsLimits == nil {
			invalidProfile(w, "kids_limits: a kids profile needs them")
			return
		}
		k, msg := validKids(*req.KidsLimits)
		if msg != "" {
			invalidProfile(w, msg)
			return
		}
		limits, _ = json.Marshal(k)
	default:
		invalidProfile(w, `kind: "grown_up" or "kids"`)
		return
	}
	var avatar any
	if req.Avatar != nil && *req.Avatar != "" {
		if !slices.Contains(AvatarPresets, *req.Avatar) {
			invalidProfile(w, "avatar: not a preset")
			return
		}
		avatar = *req.Avatar
	}
	color := req.Color
	if color == "" {
		color = colorFor(name)
	} else if !slices.Contains(AvatarColors, color) {
		invalidProfile(w, "color: not a preset color")
		return
	}
	var kidsLimits any
	if limits != nil {
		kidsLimits = string(limits)
	}
	pid := id.New()
	errLimit, errPIN := errors.New("limit"), errors.New("pin")
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		all, err := lockedProfiles(ctx, tx, sess.HouseholdID)
		if err != nil {
			return err
		}
		if len(all) >= MaxProfilesPerHousehold {
			return errLimit
		}
		if req.Kind == ProfileKids && len(grownUpPINs(all, "")) == 0 {
			return errPIN
		}
		// Oldest first is the household's order: a profile made within the
		// same second as the newest still comes after it.
		created := s.now().Unix()
		for _, p := range all {
			created = max(created, p.CreatedAt.Unix()+1)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO profiles (id, household_id, name, kind, avatar, color, kids_limits, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, pid, sess.HouseholdID, name, req.Kind, avatar, color, kidsLimits, created)
		return err
	})
	switch {
	case errors.Is(err, errLimit):
		httpapi.Error(w, http.StatusConflict, "profile_limit", "a household has at most 12 profiles")
		return
	case errors.Is(err, errPIN):
		httpapi.Error(w, http.StatusConflict, "grown_up_pin_needed", "set a grown-up's PIN before adding a kids profile")
		return
	case err != nil:
		s.authError(w, err)
		return
	}
	p, err := householdProfile(ctx, s.st.R, sess.HouseholdID, pid)
	if err != nil {
		s.profileError(w, err)
		return
	}
	s.log.Info("profile added", "household_id", sess.HouseholdID, "profile_id", pid, "kind", req.Kind, "by_session", sess.ID)
	httpapi.JSON(w, http.StatusCreated, p.Profile)
}

func (s *Service) updateProfile(w http.ResponseWriter, r *http.Request) {
	if s.RefuseKids(w, r) {
		return
	}
	var req UpdateProfileRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	sess := SessionFrom(ctx)
	if s.noHousehold(w, sess) {
		return
	}
	p, err := householdProfile(ctx, s.st.R, sess.HouseholdID, r.PathValue("id"))
	if err != nil {
		s.profileError(w, err)
		return
	}
	sets, args := []string{}, []any{}
	if req.Name != nil {
		name, ok := validName(*req.Name)
		if !ok {
			invalidProfile(w, "name: 1 to 40 characters")
			return
		}
		sets, args = append(sets, "name = ?"), append(args, name)
	}
	if req.Avatar != nil {
		var avatar any
		if *req.Avatar != "" {
			if !slices.Contains(AvatarPresets, *req.Avatar) {
				invalidProfile(w, "avatar: not a preset")
				return
			}
			avatar = *req.Avatar
		}
		sets, args = append(sets, "avatar = ?"), append(args, avatar)
	}
	if req.Color != nil {
		if !slices.Contains(AvatarColors, *req.Color) {
			invalidProfile(w, "color: not a preset color")
			return
		}
		sets, args = append(sets, "color = ?"), append(args, *req.Color)
	}
	if req.KidsLimits != nil {
		if !p.kids() {
			invalidProfile(w, "kids_limits: only a kids profile has them")
			return
		}
		k, msg := validKids(*req.KidsLimits)
		if msg != "" {
			invalidProfile(w, msg)
			return
		}
		b, _ := json.Marshal(k)
		sets, args = append(sets, "kids_limits = ?"), append(args, string(b))
	}
	if len(sets) > 0 {
		args = append(args, p.ID, sess.HouseholdID)
		if _, err := s.st.W.ExecContext(ctx, `UPDATE profiles SET `+strings.Join(sets, ", ")+` WHERE id = ? AND household_id = ?`,
			args...); err != nil {
			s.authError(w, err)
			return
		}
		s.log.Info("profile changed", "household_id", sess.HouseholdID, "profile_id", p.ID, "by_session", sess.ID)
	}
	if p, err = householdProfile(ctx, s.st.R, sess.HouseholdID, p.ID); err != nil {
		s.profileError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, p.Profile)
}

func (s *Service) deleteProfile(w http.ResponseWriter, r *http.Request) {
	if s.RefuseKids(w, r) {
		return
	}
	ctx := r.Context()
	sess := SessionFrom(ctx)
	if s.noHousehold(w, sess) {
		return
	}
	pid := r.PathValue("id")
	if pid == sess.ProfileID {
		httpapi.Error(w, http.StatusConflict, "profile_active", "that's this device's profile; switch to another first")
		return
	}
	type refusal struct{ code, msg string }
	var refused *refusal
	var ended int64
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		all, err := lockedProfiles(ctx, tx, sess.HouseholdID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(all, func(p profileRow) bool { return p.ID == pid })
		if i < 0 {
			return errNotHousehold
		}
		target := all[i]
		rest := slices.Delete(slices.Clone(all), i, i+1)
		var oldestGrownUp string
		for _, p := range rest {
			if !p.kids() {
				oldestGrownUp = p.ID
				break
			}
		}
		switch {
		case !target.kids() && oldestGrownUp == "":
			refused = &refusal{"last_grown_up", "a household needs a grown-up profile"}
			return nil
		case target.pinHash != "" && !target.kids() && hasKids(rest) && len(grownUpPINs(rest, "")) == 0:
			refused = &refusal{"last_grown_up_pin", "that's the last grown-up with a PIN, and kids profiles need one"}
			return nil
		}
		if target.kids() {
			var isDefault bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM household_logins WHERE household_id = ? AND default_profile_id = ?)`, sess.HouseholdID, pid).Scan(&isDefault); err != nil {
				return err
			}
			if isDefault {
				refused = &refusal{"kids_login_default", "an admin must remove the child's login before this kids profile can be removed"}
				return nil
			}
		}
		// Push registrations of the profile, and of the sessions that end
		// with it, go: left alone, a registration without a profile is
		// its login's default's, so another profile's notices would
		// reach the device.
		if _, err := tx.ExecContext(ctx, `DELETE FROM push_devices WHERE profile_id = ? OR session_id IN
			(SELECT id FROM sessions WHERE active_profile_id = ? OR (active_profile_id IS NULL AND user_id IN
				(SELECT user_id FROM household_logins WHERE household_id = ? AND default_profile_id = ?)))`,
			pid, pid, sess.HouseholdID, pid); err != nil {
			return err
		}
		// Sessions running as the profile end with it: those switched to it
		// (the foreign key does that), and those of the logins whose
		// default it is that never switched. Those logins start on the
		// oldest grown-up from now on.
		res, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE active_profile_id IS NULL AND user_id IN
			(SELECT user_id FROM household_logins WHERE household_id = ? AND default_profile_id = ?)`, sess.HouseholdID, pid)
		if err != nil {
			return err
		}
		ended, _ = res.RowsAffected()
		if _, err := tx.ExecContext(ctx, `UPDATE household_logins SET default_profile_id = ?
			WHERE household_id = ? AND default_profile_id = ?`, oldestGrownUp, sess.HouseholdID, pid); err != nil {
			return err
		}
		res, err = tx.ExecContext(ctx, `DELETE FROM sessions WHERE active_profile_id = ?`, pid)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		ended += n
		if target.kids() && !hasKids(rest) {
			// A kids-grant TV has nothing left to show: back to pairing.
			res, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE device_grant = 'kids' AND user_id IN
				(SELECT user_id FROM household_logins WHERE household_id = ?)`, sess.HouseholdID)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			ended += n
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM profiles WHERE id = ? AND household_id = ?`, pid, sess.HouseholdID)
		return err
	})
	if err != nil {
		s.profileError(w, err)
		return
	}
	if refused != nil {
		httpapi.Error(w, http.StatusConflict, refused.code, refused.msg)
		return
	}
	s.log.Info("profile removed", "household_id", sess.HouseholdID, "profile_id", pid, "by_session", sess.ID, "sessions_ended", ended)
	w.WriteHeader(http.StatusNoContent)
}

var errLastPIN = errors.New("last grown-up PIN")

func (s *Service) setProfilePIN(w http.ResponseWriter, r *http.Request) {
	if s.RefuseKids(w, r) {
		return
	}
	var req ProfilePINRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	sess := SessionFrom(ctx)
	if s.noHousehold(w, sess) {
		return
	}
	if req.PIN != nil && !ValidPIN(*req.PIN) {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "a PIN is 4 digits")
		return
	}
	all, err := householdProfiles(ctx, s.st.R, sess.HouseholdID)
	if err != nil {
		s.authError(w, err)
		return
	}
	i := slices.IndexFunc(all, func(p profileRow) bool { return p.ID == r.PathValue("id") })
	if i < 0 {
		s.profileError(w, errNotHousehold)
		return
	}
	target := all[i]
	if target.kids() {
		httpapi.Error(w, http.StatusForbidden, "kids_no_pin", "a kids profile doesn't have a PIN")
		return
	}
	// From a paired TV, the caller proves it's them with their own PIN,
	// once they have one: the remote alone mustn't reset anyone's.
	if sess.Paired() {
		self := slices.IndexFunc(all, func(p profileRow) bool { return p.ID == sess.ProfileID })
		if self >= 0 && all[self].pinHash != "" {
			current := ""
			if req.CurrentPIN != nil {
				current = *req.CurrentPIN
			}
			if current == "" {
				httpapi.Error(w, http.StatusForbidden, "wrong_pin", "your own PIN is needed to change another's from a TV")
				return
			}
			if !s.checkPINAny(w, r, sess, []string{all[self].pinHash}, current) {
				return
			}
		}
	}
	if err := s.writeProfilePIN(ctx, sess.HouseholdID, target.ID, req.PIN); err != nil {
		if errors.Is(err, ErrBusy) {
			s.busy(w)
			return
		}
		s.profileError(w, err)
		return
	}
	s.log.Info("profile PIN changed", "household_id", sess.HouseholdID, "profile_id", target.ID, "cleared", req.PIN == nil,
		"by_session", sess.ID)
	w.WriteHeader(http.StatusNoContent)
}

// writeProfilePIN sets a profile's PIN, or clears it for nil.
func (s *Service) writeProfilePIN(ctx context.Context, household, profileID string, pin *string) error {
	var hash any
	if pin != nil {
		h, err := HashPassword(ctx, *pin)
		if err != nil {
			return ErrBusy
		}
		hash = h
	}
	return s.st.Tx(ctx, func(tx *sql.Tx) error {
		all, err := lockedProfiles(ctx, tx, household)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(all, func(p profileRow) bool { return p.ID == profileID && !p.kids() })
		if i < 0 {
			return errNotHousehold
		}
		if pin == nil && all[i].PINSet && hasKids(all) && len(grownUpPINs(all, profileID)) == 0 {
			return errLastPIN
		}
		_, err = tx.ExecContext(ctx, `UPDATE profiles SET pin_hash = ?, pin_updated_at = ? WHERE id = ? AND household_id = ?`, hash, s.now().Unix(), profileID, household)
		return err
	})
}

func (s *Service) verifyGrownUpPIN(w http.ResponseWriter, r *http.Request) {
	var req GrownUpPINRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	sess := SessionFrom(ctx)
	if s.noHousehold(w, sess) {
		return
	}
	all, err := householdProfiles(ctx, s.st.R, sess.HouseholdID)
	if err != nil {
		s.authError(w, err)
		return
	}
	if s.checkPINAny(w, r, sess, grownUpPINs(all, ""), req.PIN) {
		w.WriteHeader(http.StatusNoContent)
	}
}

// kidsLockPIN reports whether ending session sid needs a grown-up's PIN
// (its active profile is a kids profile in a household with a grown-up
// PIN), and the hashes that answer it.
func (s *Service) kidsLockPIN(ctx context.Context, sid string) ([]string, *Session, error) {
	if !s.cfg.Profiles {
		return nil, nil, nil
	}
	sess := &Session{ID: sid}
	err := s.st.R.QueryRowContext(ctx, `SELECT s.user_id, `+sessionProfileCols+` FROM sessions s `+sessionProfileJoin+`
		WHERE s.id = ?`, sid).Scan(&sess.UserID, &sess.ProfileID, &sess.HouseholdID, &sess.ProfileKind, &sess.Grant, &sess.Lineage)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil || !sess.Kids() || sess.HouseholdID == "" {
		return nil, sess, err
	}
	all, err := householdProfiles(ctx, s.st.R, sess.HouseholdID)
	if err != nil {
		return nil, sess, err
	}
	return lockHashes(all), sess, nil
}

// permissionsFor says what the session's active profile may do here.
func (s *Service) permissionsFor(ctx context.Context, u *User, sess *Session) *MePermissions {
	grownUp := !sess.Kids()
	p := &MePermissions{ManageProfiles: grownUp, Keep: grownUp, ReportProblems: grownUp,
		Admin: grownUp && u.IsAdmin && !sess.Paired()}
	if s.loginRights != nil {
		rights := s.loginRights(ctx, u.ID, u.IsAdmin)
		p.Record = grownUp && rights.Record
		p.Keep = p.Keep && rights.Keep
	}
	return p
}

// LoginRights are what a login's own rights allow, whatever its profile:
// scheduling recordings (the DVR permission and a server that records)
// and Keep requests (a server with Seerr).
type LoginRights struct {
	Record bool
	Keep   bool
}

// OnLoginRights sets f to say what a login's rights allow, for /me's
// permissions with profiles on.
func (s *Service) OnLoginRights(f func(ctx context.Context, userID string, isAdmin bool) LoginRights) {
	s.loginRights = f
}

// OnSessionReplaced sets f to be told of each session a profile switch
// ended, so its plays end at once (409 ticket_ended).
func (s *Service) OnSessionReplaced(f func(sessionID string)) { s.onReplaced = f }

// setActivePIN is PUT /me/pin with profiles on: the active profile's PIN,
// with today's rules, plus the kids lock's: a kids profile has none, and
// the last grown-up PIN stays while there's a kids profile.
func (s *Service) setActivePIN(w http.ResponseWriter, r *http.Request, req PINRequest) {
	ctx := r.Context()
	sess := SessionFrom(ctx)
	if sess.Kids() {
		httpapi.Error(w, http.StatusForbidden, "kids_no_pin", "a kids profile doesn't have a PIN")
		return
	}
	if s.noHousehold(w, sess) {
		return
	}
	all, err := householdProfiles(ctx, s.st.R, sess.HouseholdID)
	if err != nil {
		s.authError(w, err)
		return
	}
	i := slices.IndexFunc(all, func(p profileRow) bool { return p.ID == sess.ProfileID })
	if i < 0 {
		s.profileError(w, errNotHousehold)
		return
	}
	self := all[i]
	if self.pinHash != "" && sess.Paired() {
		if !ValidPIN(req.CurrentPIN) {
			httpapi.Error(w, http.StatusForbidden, "wrong_pin", "the current PIN is needed to change it")
			return
		}
		if !s.checkPINAny(w, r, sess, []string{self.pinHash}, req.CurrentPIN) {
			return
		}
	}
	if err := s.writeProfilePIN(ctx, sess.HouseholdID, self.ID, req.PIN); err != nil {
		if errors.Is(err, ErrBusy) {
			s.busy(w)
			return
		}
		s.profileError(w, err)
		return
	}
	s.log.Info("PIN changed", "profile_id", self.ID, "session_id", sess.ID, "cleared", req.PIN == nil)
	w.WriteHeader(http.StatusNoContent)
}

// pairGrant checks a pairing approval's grant and profile_id. With
// profiles off both are ignored. On failure it has answered.
func (s *Service) pairGrant(w http.ResponseWriter, r *http.Request, req PairApproveProfiles) (grant, startOn string, ok bool) {
	if !s.cfg.Profiles {
		return "", "", true
	}
	sess := SessionFrom(r.Context())
	switch req.Grant {
	case "", GrantHousehold:
		if req.ProfileID != "" {
			httpapi.Error(w, http.StatusUnprocessableEntity, "invalid_grant", "profile_id goes with a kids grant only")
			return "", "", false
		}
		// Which profile it starts on is read with the approval itself
		// (approverProfile).
		return GrantHousehold, "", !s.noHousehold(w, sess)
	case GrantKids:
	default:
		httpapi.Error(w, http.StatusUnprocessableEntity, "invalid_grant", `grant: "household" or "kids"`)
		return "", "", false
	}
	if s.noHousehold(w, sess) {
		return "", "", false
	}
	all, err := householdProfiles(r.Context(), s.st.R, sess.HouseholdID)
	if err != nil {
		s.authError(w, err)
		return "", "", false
	}
	if !hasKids(all) {
		httpapi.Error(w, http.StatusConflict, "no_kids_profile", "this household has no kids profile yet")
		return "", "", false
	}
	if req.ProfileID != "" {
		i := slices.IndexFunc(all, func(p profileRow) bool { return p.ID == req.ProfileID })
		if i < 0 || !all[i].kids() {
			httpapi.Error(w, http.StatusUnprocessableEntity, "invalid_grant", "profile_id must be one of this household's kids profiles")
			return "", "", false
		}
	}
	return GrantKids, req.ProfileID, true
}

var (
	errNoKidsLeft   = errors.New("auth: no kids profile left")
	errStartGone    = errors.New("auth: the approver's profile is gone")
	errKidsApproval = errors.New("auth: approved from a kids profile")
)

// approverProfile is the grown-up profile session sid is on as it approves
// a TV for its household: the TV starts there, so it never opens a profile
// the approver isn't already in. sql.ErrNoRows: the session has ended. The
// row is held, so a switch comes wholly before or after.
func (s *Service) approverProfile(ctx context.Context, tx *sql.Tx, sid, userID string) (string, error) {
	hold := ""
	if s.st.Postgres {
		hold = " FOR SHARE OF s"
	}
	var profile, kind string
	err := tx.QueryRowContext(ctx, `SELECT p.id, p.kind FROM sessions s
		JOIN household_logins hl ON hl.user_id = s.user_id
		JOIN profiles p ON p.id = COALESCE(s.active_profile_id, hl.default_profile_id) AND p.household_id = hl.household_id
		WHERE s.id = ? AND s.user_id = ?`+hold, sid, userID).Scan(&profile, &kind)
	if err != nil {
		return "", err
	}
	if kind != ProfileGrownUp {
		return "", errKidsApproval
	}
	return profile, nil
}

// pairStartProfile is the profile a newly paired TV starts on. A kids
// grant: the chosen kids profile, or the household's oldest. A household
// grant: the profile its approver was on, startOn, and no other. If that is
// gone, or an older server recorded none, the TV needs a new approval: the
// login's default could be a profile with a PIN nobody was asked for. With
// profiles off, the login's default (stored as "").
func (s *Service) pairStartProfile(ctx context.Context, tx *sql.Tx, userID, grant, startOn string) (string, error) {
	if grant != GrantKids {
		if !s.cfg.Profiles {
			return "", nil
		}
		var id string
		err := tx.QueryRowContext(ctx, `SELECT p.id FROM profiles p JOIN household_logins hl ON hl.household_id = p.household_id
			WHERE hl.user_id = ? AND p.id = ? AND p.kind = 'grown_up'`, userID, startOn).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return "", errStartGone
		}
		return id, err
	}
	var household string
	if err := tx.QueryRowContext(ctx, `SELECT household_id FROM household_logins WHERE user_id = ?`, userID).Scan(&household); err != nil {
		return "", err
	}
	all, err := householdProfiles(ctx, tx, household)
	if err != nil {
		return "", err
	}
	first := ""
	for _, p := range all {
		if !p.kids() {
			continue
		}
		if p.ID == startOn {
			return p.ID, nil
		}
		if first == "" {
			first = p.ID
		}
	}
	if first == "" {
		return "", errNoKidsLeft
	}
	return first, nil
}
