package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/reeltinee/reeltinee/internal/auth"
)

// profilesKidsCopied is the settings key saying CopyKidsLimits has run
// with the profiles capability on (`"on"`); from then on each profile's
// limits are its own. Written while the capability was off (`"done"`, by
// servers before 1.19.3, or `"off"`), it doesn't stop the copy.
const profilesKidsCopied = "profiles_kids_copied"

// ErrProfilesInUse is CopyKidsLimits refusing to go on with the profiles
// capability off after it was on: the households have changed since, and
// the model without profiles would drop a kids profile's limits or a
// household's narrowed sources. The server must not start like that.
var ErrProfilesInUse = errors.New("REELTINEE_PROFILES is off, but this server's households were changed while it was on, " +
	"and without it kids limits and source limits would be lost: set REELTINEE_PROFILES=true, " +
	"or restore the backup taken before it was switched on (server/docs/profiles.md)")

// loginLimits are what group policy and the default policy limit a login
// to: what its profile and its household start with.
type loginLimits struct {
	// kids is the profile's kids_limits, "" for a grown-up.
	kids string
	// sources are the sources the login may see, nil for every one.
	sources *[]string
}

// policyLimits works out login userID's limits from its groups and the
// default policy, as accessForProfile does while profiles are off. An
// admin has none.
func policyLimits(ctx context.Context, q policyReader, userID string, isAdmin bool) (loginLimits, error) {
	var l loginLimits
	if isAdmin {
		return l, nil
	}
	policies, err := groupPoliciesIn(ctx, q, userID)
	if err != nil {
		return l, err
	}
	def, err := defaultPolicyIn(ctx, q)
	if err != nil {
		return l, err
	}
	if r := kidsIn(policies, def); r != nil {
		cats := r.LiveCategories
		if cats == nil {
			cats = []string{}
		}
		v, err := json.Marshal(Kids{MaxAge: r.MaxAge, AllowUnrated: r.AllowUnrated, LiveCategories: cats})
		if err != nil {
			return l, err
		}
		l.kids = string(v)
	}
	if !slices.ContainsFunc(policies, func(p Policy) bool { return p.Sources != nil }) {
		policies = []Policy{def}
	}
	ids := []string{}
	for _, p := range policies {
		if p.Sources == nil {
			continue
		}
		for _, id := range *p.Sources {
			if id == AllSources {
				return l, nil
			}
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	slices.Sort(ids)
	l.sources = &ids
	return l, nil
}

// sourcesJSON is households.sources for ids: NULL for every source.
func sourcesJSON(ids *[]string) any {
	if ids == nil {
		return nil
	}
	b, _ := json.Marshal(*ids)
	return string(b)
}

// write puts l on a login's profile and household.
func (l loginLimits) write(ctx context.Context, tx *sql.Tx, profile, household string) error {
	kind, kids := auth.ProfileGrownUp, any(nil)
	if l.kids != "" {
		kind, kids = auth.ProfileKids, l.kids
	}
	if _, err := tx.ExecContext(ctx, `UPDATE profiles SET kind = ?, kids_limits = ? WHERE id = ?`, kind, kids, profile); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE households SET sources = ? WHERE id = ?`, sourcesJSON(l.sources), household)
	return err
}

// LimitNewLogin gives a login just made in tx, with its own household and
// profile, the limits its groups or the default policy set. With profiles
// on nothing reads group limits afterwards, so without this a new login
// would start with none. While they're off, CopyKidsLimits does it.
func (s *Service) LimitNewLogin(ctx context.Context, tx *sql.Tx, userID string) error {
	if !s.profiles {
		return nil
	}
	var admin bool
	var profile, household string
	if err := tx.QueryRowContext(ctx, `SELECT `+auth.IsAdminSQL+`, hl.default_profile_id, hl.household_id
		FROM users u JOIN household_logins hl ON hl.user_id = u.id WHERE u.id = ?`, userID).Scan(&admin, &profile, &household); err != nil {
		return err
	}
	l, err := policyLimits(ctx, tx, userID, admin)
	if err != nil {
		return err
	}
	return l.write(ctx, tx, profile, household)
}

// CopyKidsLimits writes each login's effective limits onto what holds them
// with profiles on (server/docs/profiles.md): its kids limits (its groups'
// or the default policy's, the strictest; none for an admin) onto its
// default profile, making it a kids profile, or a grown-up one again when
// it has none, and the sources it may see onto its household. Until the
// profiles capability is on, group policy is still what the server
// enforces and no one edits a profile, so it runs at every start, keeping
// them in step with group edits and new logins; the first start with the
// capability on copies them once more and is the last. A PIN set before
// the login was limited stays until then, as today. It returns how many
// kids profiles there are.
//
// With the capability off again after that, it copies only if nothing
// would be lost, and otherwise returns ErrProfilesInUse.
func (s *Service) CopyKidsLimits(ctx context.Context) (int, error) {
	kids := 0
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		var done string
		err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, profilesKidsCopied).Scan(&done)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		wasOn := done == `"on"`
		if wasOn && s.profiles {
			return nil
		}
		type login struct {
			id, profile, household string
			admin                  bool
			// kids and sources are what is stored now.
			kids, sources string
		}
		var logins []login
		rows, err := tx.QueryContext(ctx, `SELECT u.id, hl.default_profile_id, hl.household_id, `+auth.IsAdminSQL+`,
			CASE WHEN p.kind = 'kids' THEN COALESCE(p.kids_limits, '-') ELSE '' END, COALESCE(h.sources, '')
			FROM users u JOIN household_logins hl ON hl.user_id = u.id JOIN profiles p ON p.id = hl.default_profile_id
			JOIN households h ON h.id = hl.household_id ORDER BY u.id`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var l login
			if err := rows.Scan(&l.id, &l.profile, &l.household, &l.admin, &l.kids, &l.sources); err != nil {
				rows.Close()
				return err
			}
			logins = append(logins, l)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if wasOn {
			// A second profile or login anywhere: someone added a profile or
			// merged households.
			var changed bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM profiles GROUP BY household_id HAVING count(*) > 1)
				OR EXISTS (SELECT 1 FROM household_logins GROUP BY household_id HAVING count(*) > 1)`).Scan(&changed); err != nil {
				return err
			}
			if changed {
				return ErrProfilesInUse
			}
		}
		for _, l := range logins {
			want, err := policyLimits(ctx, tx, l.id, l.admin)
			if err != nil {
				return err
			}
			if sources, _ := sourcesJSON(want.sources).(string); wasOn && (l.kids != "" && l.kids != want.kids || l.sources != "" && l.sources != sources) {
				return ErrProfilesInUse
			}
			if want.kids != "" {
				kids++
			}
			if err := want.write(ctx, tx, l.profile, l.household); err != nil {
				return err
			}
		}
		state := `"off"`
		if s.profiles {
			state = `"on"`
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`,
			profilesKidsCopied, state)
		return err
	})
	if err != nil {
		return 0, err
	}
	return kids, nil
}
