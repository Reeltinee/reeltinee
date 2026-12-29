package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/source"
)

// The household merge (server/docs/profiles.md): an admin moves whole
// households, their logins, profiles, recordings and series rules, into
// one. It only moves pointers: every login, profile and row of history
// keeps its id, and no two people's data are combined. Every sign-in of the
// households ends, since what it may reach changes.
//
// The preview writes nothing and works before the profiles capability is
// on; the merge needs it on, and the preview's digest, so it does what the
// admin saw or nothing.

// maxMergeHouseholds bounds a merge's joining households: more couldn't fit
// a household's profiles anyway.
const maxMergeHouseholds = auth.MaxProfilesPerHousehold

// HouseholdMergeRequest is POST /api/v1/admin/households/merge/preview, and
// with Digest POST /api/v1/admin/households/merge.
type HouseholdMergeRequest struct {
	// HouseholdID is the household that stays; MergeIDs join it.
	HouseholdID string   `json:"household_id"`
	MergeIDs    []string `json:"merge_ids"`
	// Name renames it, "" keeps its name.
	Name string `json:"name,omitempty"`
	// Sources is "intersection" (the default: what every one of them may
	// see), "all", or a list of source ids.
	Sources json.RawMessage `json:"sources,omitempty"`
	Digest  string          `json:"digest,omitempty"`
}

// MergePreview is what a merge would do.
type MergePreview struct {
	Digest     string          `json:"digest"`
	CanMerge   bool            `json:"can_merge"`
	ProfilesOn bool            `json:"profiles_on"`
	Household  MergeHousehold  `json:"household"`
	Logins     []MergeLogin    `json:"logins"`
	Profiles   []MergeProfile  `json:"profiles"`
	Recordings MergeRecordings `json:"recordings"`
	Ends       MergeEnds       `json:"ends"`
	Blockers   []MergeNote     `json:"blockers"`
	Warnings   []MergeNote     `json:"warnings"`
}

// MergeHousehold is the household a merge leaves; Sources is its narrowing
// of the server's sources, null for all of them.
type MergeHousehold struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Sources *[]string `json:"sources"`
}

// MergeSource names a source.
type MergeSource struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// MergeDevice is a sign-in that ends.
type MergeDevice struct {
	Name       string    `json:"name"`
	Kind       string    `json:"kind"`
	Paired     bool      `json:"paired"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

// MergeLogin is a login of the merged household.
type MergeLogin struct {
	ID               string `json:"id"`
	Username         string `json:"username"`
	DisplayName      string `json:"display_name"`
	Admin            bool   `json:"admin"`
	Disabled         bool   `json:"disabled"`
	FromHouseholdID  string `json:"from_household_id"`
	DefaultProfileID string `json:"default_profile_id"`
	// SourcesGained and SourcesLost are how what it sees changes.
	SourcesGained []MergeSource `json:"sources_gained"`
	SourcesLost   []MergeSource `json:"sources_lost"`
	Devices       []MergeDevice `json:"devices"`
	// Downloads is how many copies the server holds for its devices.
	Downloads int `json:"downloads"`
}

// MergeProfile is a profile of the merged household.
type MergeProfile struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	Kind            string           `json:"kind"`
	Avatar          *string          `json:"avatar"`
	Color           string           `json:"color"`
	PINSet          bool             `json:"pin_set"`
	KidsLimits      *auth.KidsLimits `json:"kids_limits"`
	FromHouseholdID string           `json:"from_household_id"`
	// LoginIDs are the logins that start on it.
	LoginIDs []string `json:"login_ids"`
	// History and Favorites count what Reeltinee keeps for it.
	History   int `json:"history"`
	Favorites int `json:"favorites"`
	// UpstreamHistory: a login that starts on it keeps watch state at a
	// library source, which only that login's own sign-ins show.
	UpstreamHistory bool `json:"upstream_history"`
}

// MergeRecordings are the recordings and series rules of the merged household.
type MergeRecordings struct {
	Total int `json:"total"`
	// NewlyVisible is how many that not everyone could see become the whole
	// household's to own; Private those of them one login alone sees today.
	// Who then sees one still depends on its source and, on a kids
	// profile, its limits.
	NewlyVisible int              `json:"newly_visible"`
	Private      int              `json:"private"`
	InProgress   int              `json:"in_progress"`
	Series       int              `json:"series"`
	Items        []MergeRecording `json:"items"`
	Rules        []MergeRule      `json:"rules"`
}

// MergeRecording is one of them.
type MergeRecording struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	FromHouseholdID string `json:"from_household_id"`
	Private         bool   `json:"private"`
	InProgress      bool   `json:"in_progress"`
	NewlyVisible    bool   `json:"newly_visible"`
}

// MergeRule is a series rule.
type MergeRule struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	FromHouseholdID string `json:"from_household_id"`
}

// MergeEnds counts what a merge ends now: sign-ins (paired of them on
// TVs), approved pairings not yet collected, push registrations and unused invitations.
type MergeEnds struct {
	Sessions    int `json:"sessions"`
	Paired      int `json:"paired"`
	Pairings    int `json:"pairings"`
	PushDevices int `json:"push_devices"`
	Invitations int `json:"invitations"`
	// OwnSession: the admin's own sign-in is one of them.
	OwnSession bool `json:"own_session"`
}

// MergeNote is something that stops a merge, or that the admin should know.
type MergeNote struct {
	Code       string   `json:"code"`
	Message    string   `json:"message"`
	ProfileIDs []string `json:"profile_ids"`
	LoginIDs   []string `json:"login_ids"`
}

// HouseholdMergeResult is POST /api/v1/admin/households/merge.
type HouseholdMergeResult struct {
	Household     AdminHousehold `json:"household"`
	SessionsEnded int            `json:"sessions_ended"`
	// SignedOut: the caller's own sign-in was one of them.
	SignedOut bool `json:"signed_out"`
}

func (s *Service) registerHouseholdMerge(admin, change func(string, http.HandlerFunc)) {
	admin("POST /api/v1/admin/households/merge/preview", s.previewMerge)
	change("POST /api/v1/admin/households/merge", s.profilesOnly(s.mergeHouseholds))
}

// mergeAsk is a checked HouseholdMergeRequest.
type mergeAsk struct {
	Kept string
	// Joining is sorted, so the same merge has one digest.
	Joining []string
	Name    string
	// Mode is "intersection", "all" or "list" (of Sources).
	Mode    string
	Sources []string
}

// all are the merge's households.
func (m mergeAsk) all() []string { return append([]string{m.Kept}, m.Joining...) }

// readMerge reads and checks a merge request; on failure it has answered.
func (s *Service) readMerge(w http.ResponseWriter, r *http.Request) (mergeAsk, string, bool) {
	var req HouseholdMergeRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return mergeAsk{}, "", false
	}
	ask := mergeAsk{Kept: req.HouseholdID, Joining: slices.Clone(req.MergeIDs), Name: strings.TrimSpace(req.Name), Mode: "intersection"}
	slices.Sort(ask.Joining)
	switch {
	case ask.Kept == "" || len(ask.Joining) == 0 || ask.Joining[0] == "":
		badRequest(w, "household_id and merge_ids name the household that stays and those that join it")
		return ask, "", false
	case len(slices.Compact(slices.Clone(ask.Joining))) != len(ask.Joining) || slices.Contains(ask.Joining, ask.Kept):
		badRequest(w, "merge_ids: a household is named twice")
		return ask, "", false
	case len(ask.Joining) > maxMergeHouseholds:
		badRequest(w, "merge_ids: at most %d", maxMergeHouseholds)
		return ask, "", false
	case utf8.RuneCountInString(ask.Name) > 100 || !utf8.ValidString(ask.Name) || strings.ContainsFunc(ask.Name, isControl):
		badRequest(w, "name: at most 100 characters, no control characters")
		return ask, "", false
	}
	if raw := string(req.Sources); raw != "" && raw != "null" {
		var word string
		switch {
		case json.Unmarshal(req.Sources, &word) == nil && (word == "intersection" || word == "all"):
			ask.Mode = word
		case word == "" && json.Unmarshal(req.Sources, &ask.Sources) == nil:
			ask.Mode = "list"
			slices.Sort(ask.Sources)
			ask.Sources = slices.Compact(ask.Sources)
		default:
			badRequest(w, `sources: "intersection", "all" or a list of source ids`)
			return ask, "", false
		}
	}
	return ask, req.Digest, true
}

// errNoHousehold: a merge names a household that isn't there.
var errNoHousehold = errors.New("api: no such household")

// plannedLogin and the rest are what a merge reads: MergePreview's parts
// with what the merge itself needs.
type mergePlan struct {
	MergePreview
	ask mergeAsk
	// names and sources are each household's own, before the merge.
	names   map[string]string
	sources map[string]*[]string
	// kidsChanged are the kids profiles whose sources change.
	kidsChanged []string
}

// planMerge reads what ask would do through q: the read pool for a preview,
// the merge's own transaction for the merge.
func (s *Service) planMerge(ctx context.Context, q policyReader, ask mergeAsk, set DVRSettings, ownSession string) (*mergePlan, error) {
	p := &mergePlan{ask: ask, names: map[string]string{}, sources: map[string]*[]string{}}
	p.ProfilesOn = s.profiles
	p.Logins, p.Profiles = []MergeLogin{}, []MergeProfile{}
	p.Blockers, p.Warnings = []MergeNote{}, []MergeNote{}
	for _, hh := range ask.all() {
		if err := s.planHousehold(ctx, q, p, hh, ownSession); err != nil {
			return nil, err
		}
		var invitations int
		if err := q.QueryRowContext(ctx, `SELECT count(*) FROM household_invitations WHERE household_id = ? AND expires_at > ?`, hh, time.Now().Unix()).Scan(&invitations); err != nil {
			return nil, err
		}
		p.Ends.Invitations += invitations
	}
	p.Household = MergeHousehold{ID: ask.Kept, Name: cmp.Or(ask.Name, p.names[ask.Kept])}
	switch ask.Mode {
	case "intersection":
		for _, hh := range ask.all() {
			p.Household.Sources = intersect(p.Household.Sources, p.sources[hh])
		}
	case "list":
		for _, sid := range ask.Sources {
			var n int
			if err := q.QueryRowContext(ctx, `SELECT count(*) FROM sources WHERE id = ?`, sid).Scan(&n); err != nil {
				return nil, err
			}
			if n == 0 {
				return nil, &userError{"sources: no source " + clip(sid, 64)}
			}
		}
		ids := append([]string{}, ask.Sources...)
		p.Household.Sources = &ids
	}
	if err := s.planSources(ctx, q, p); err != nil {
		return nil, err
	}
	if err := planRecordings(ctx, q, p, set); err != nil {
		return nil, err
	}
	p.judge()
	p.digest(set)
	return p, nil
}

// intersect is what both a and b allow; nil allows every source.
func intersect(a, b *[]string) *[]string {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	out := []string{}
	for _, id := range *a {
		if slices.Contains(*b, id) {
			out = append(out, id)
		}
	}
	return &out
}

// planHousehold adds household hh's logins and profiles to p.
func (s *Service) planHousehold(ctx context.Context, q policyReader, p *mergePlan, hh, ownSession string) error {
	var name string
	var stored sql.NullString
	err := q.QueryRowContext(ctx, `SELECT name, sources FROM households WHERE id = ?`, hh).Scan(&name, &stored)
	if errors.Is(err, sql.ErrNoRows) {
		return errNoHousehold
	}
	if err != nil {
		return err
	}
	p.names[hh] = name
	if s.profiles && stored.Valid {
		ids := []string{}
		if json.Unmarshal([]byte(stored.String), &ids) != nil || ids == nil {
			ids = []string{} // as scopeOf: a damaged narrowing shows nothing
		}
		p.sources[hh] = &ids
	}

	rows, err := q.QueryContext(ctx, `SELECT u.id, u.username, u.display_name, `+auth.IsAdminSQL+`, u.disabled, hl.default_profile_id,
		(SELECT count(*) FROM downloads d WHERE d.user_id = u.id)
		FROM household_logins hl JOIN users u ON u.id = hl.user_id WHERE hl.household_id = ? ORDER BY hl.joined_at, u.id`, hh)
	if err != nil {
		return err
	}
	var logins []MergeLogin
	for rows.Next() {
		l := MergeLogin{FromHouseholdID: hh, SourcesGained: []MergeSource{}, SourcesLost: []MergeSource{}, Devices: []MergeDevice{}}
		if err := rows.Scan(&l.ID, &l.Username, &l.DisplayName, &l.Admin, &l.Disabled, &l.DefaultProfileID, &l.Downloads); err != nil {
			rows.Close()
			return err
		}
		logins = append(logins, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	// With profiles off, group policy is what counts and what switching
	// them on will copy (CopyKidsLimits).
	policyKids := map[string]string{}
	upstream := map[string]bool{}
	for i := range logins {
		l := &logins[i]
		if !s.profiles {
			lim, err := policyLimits(ctx, q, l.ID, l.Admin)
			if err != nil {
				return err
			}
			policyKids[l.DefaultProfileID] = lim.kids
			p.sources[hh] = intersect(p.sources[hh], lim.sources)
		}
		if err := planSessions(ctx, q, p, l, ownSession); err != nil {
			return err
		}
		keeps, err := s.keepsUpstream(ctx, q, l.ID)
		if err != nil {
			return err
		}
		upstream[l.DefaultProfileID] = upstream[l.DefaultProfileID] || keeps
	}

	rows, err = q.QueryContext(ctx, `SELECT p.id, p.name, p.kind, p.avatar, p.color, p.pin_hash IS NOT NULL, COALESCE(p.kids_limits, ''),
		(SELECT count(*) FROM watch_state w WHERE w.profile_id = p.id), (SELECT count(*) FROM favorites f WHERE f.profile_id = p.id)
		FROM profiles p WHERE p.household_id = ? ORDER BY p.created_at, p.id`, hh)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		m := MergeProfile{FromHouseholdID: hh, LoginIDs: []string{}}
		var avatar sql.NullString
		var limits string
		if err := rows.Scan(&m.ID, &m.Name, &m.Kind, &avatar, &m.Color, &m.PINSet, &limits, &m.History, &m.Favorites); err != nil {
			return err
		}
		if avatar.Valid && avatar.String != "" {
			m.Avatar = &avatar.String
		}
		if k, ok := policyKids[m.ID]; ok {
			m.Kind, limits = auth.ProfileGrownUp, k
			if k != "" {
				m.Kind = auth.ProfileKids
			}
		}
		if m.Kind == auth.ProfileKids {
			m.PINSet = false // never asked for
			k := auth.KidsLimits{}
			if json.Unmarshal([]byte(limits), &k) != nil {
				k = auth.KidsLimits{} // as scopeOf: the strictest
			}
			if k.LiveCategories == nil {
				k.LiveCategories = []string{}
			}
			m.KidsLimits = &k
		}
		for _, l := range logins {
			if l.DefaultProfileID == m.ID {
				m.LoginIDs = append(m.LoginIDs, l.ID)
			}
		}
		m.UpstreamHistory = upstream[m.ID]
		p.Profiles = append(p.Profiles, m)
	}
	p.Logins = append(p.Logins, logins...)
	return rows.Err()
}

// planSessions adds login l's sign-ins to it, and what of its ends to p.
func planSessions(ctx context.Context, q policyReader, p *mergePlan, l *MergeLogin, ownSession string) error {
	rows, err := q.QueryContext(ctx, `SELECT id, device_name, device_kind, method, last_seen_at FROM sessions
		WHERE user_id = ? AND expires_at > ? ORDER BY last_seen_at DESC, id`, l.ID, time.Now().Unix())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var d MergeDevice
		var sid, method string
		var seen int64
		if err := rows.Scan(&sid, &d.Name, &d.Kind, &method, &seen); err != nil {
			return err
		}
		d.Paired, d.LastSeenAt = method == auth.MethodPairing, time.Unix(seen, 0).UTC()
		l.Devices = append(l.Devices, d)
		p.Ends.Sessions++
		if d.Paired {
			p.Ends.Paired++
		}
		p.Ends.OwnSession = p.Ends.OwnSession || sid == ownSession
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var pairings, push int
	if err := q.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM pairings WHERE user_id = ? AND status = 'approved' AND expires_at > ?),
		(SELECT count(*) FROM push_devices WHERE user_id = ?)`, l.ID, time.Now().Unix(), l.ID).Scan(&pairings, &push); err != nil {
		return err
	}
	p.Ends.Pairings += pairings
	p.Ends.PushDevices += push
	return nil
}

// keepsUpstream reports whether login uid has an account on a library
// source that keeps watch state or favorites itself.
func (s *Service) keepsUpstream(ctx context.Context, q policyReader, uid string) (bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT source_id FROM source_accounts WHERE user_id = ?`, uid)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	keeps := false
	for rows.Next() {
		var sid string
		if err := rows.Scan(&sid); err != nil {
			return false, err
		}
		if l := s.reg.get(sid); l != nil && l.src.Identity() == source.PerUser {
			keeps = keeps || source.Has(l.src, source.Progress) || source.Has(l.src, source.Favorites)
		}
	}
	return keeps, rows.Err()
}

// planSources says which enabled sources each login gains and loses. An
// admin sees every one whatever the household's narrowing, and a per-user
// source needs an account of the login's own, merged or not. A kids profile
// is held to the household's on any login, an admin's too, so those whose
// sources change are named by themselves (kidsChanged).
func (s *Service) planSources(ctx context.Context, q policyReader, p *mergePlan) error {
	sees := func(limit *[]string, id string) bool { return limit == nil || slices.Contains(*limit, id) }
	for i := range p.Logins {
		l := &p.Logins[i]
		if l.Admin {
			continue
		}
		for _, src := range s.reg.snapshot() {
			before, after := sees(p.sources[l.FromHouseholdID], src.id), sees(p.Household.Sources, src.id)
			if before == after {
				continue
			}
			if src.src.Identity() == source.PerUser {
				var mapped bool
				if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM source_accounts WHERE source_id = ? AND user_id = ?)`,
					src.id, l.ID).Scan(&mapped); err != nil {
					return err
				}
				if !mapped {
					continue
				}
			}
			if m := (MergeSource{ID: src.id, Name: src.name}); after {
				l.SourcesGained = append(l.SourcesGained, m)
			} else {
				l.SourcesLost = append(l.SourcesLost, m)
			}
		}
	}
	changed := map[string]bool{}
	for _, hh := range p.ask.all() {
		for _, src := range s.reg.snapshot() {
			if sees(p.sources[hh], src.id) == sees(p.Household.Sources, src.id) {
				continue
			}
			mapped := true
			if src.src.Identity() == source.PerUser {
				if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM source_accounts a JOIN household_logins hl ON hl.user_id = a.user_id
					WHERE a.source_id = ? AND hl.household_id = ?)`, src.id, hh).Scan(&mapped); err != nil {
					return err
				}
			}
			changed[hh] = changed[hh] || mapped
		}
	}
	for _, m := range p.Profiles {
		if m.Kind == auth.ProfileKids && changed[m.FromHouseholdID] {
			p.kidsChanged = append(p.kidsChanged, m.ID)
		}
	}
	return nil
}

// planRecordings adds the households' recordings and series rules to p.
func planRecordings(ctx context.Context, q policyReader, p *mergePlan, set DVRSettings) error {
	r := &p.Recordings
	r.Items, r.Rules = []MergeRecording{}, []MergeRule{}
	vis := dvrView{set: set}
	logins := map[string]int{}
	for _, l := range p.Logins {
		logins[l.FromHouseholdID]++
	}
	for _, hh := range p.ask.all() {
		rows, err := q.QueryContext(ctx, `SELECT id, title, shared, state FROM recordings WHERE household_id = ? ORDER BY start, id`, hh)
		if err != nil {
			return err
		}
		for rows.Next() {
			x := MergeRecording{FromHouseholdID: hh}
			var shared bool
			var state string
			if err := rows.Scan(&x.ID, &x.Title, &shared, &state); err != nil {
				rows.Close()
				return err
			}
			x.InProgress = state == string(source.RecordingActive)
			r.Total++
			if x.InProgress {
				r.InProgress++
			}
			if !vis.shared(shared) {
				r.NewlyVisible++
				x.NewlyVisible = true
				if x.Private = !p.ProfilesOn || logins[hh] == 1; x.Private {
					r.Private++
				}
			}
			r.Items = append(r.Items, x)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = q.QueryContext(ctx, `SELECT id, title FROM recording_series WHERE household_id = ? ORDER BY created_at, id`, hh)
		if err != nil {
			return err
		}
		for rows.Next() {
			x := MergeRule{FromHouseholdID: hh}
			if err := rows.Scan(&x.ID, &x.Title); err != nil {
				rows.Close()
				return err
			}
			r.Series++
			r.Rules = append(r.Rules, x)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// judge fills in p's blockers and warnings.
func (p *mergePlan) judge() {
	note := func(to *[]MergeNote, code, msg string, profiles, logins []string) {
		*to = append(*to, MergeNote{Code: code, Message: msg, ProfileIDs: append([]string{}, profiles...), LoginIDs: append([]string{}, logins...)})
	}
	var kids, grownUps, open, upstream, same []string
	names := map[string][]string{}
	for _, m := range p.Profiles {
		if m.Kind == auth.ProfileKids {
			kids = append(kids, m.ID)
		} else {
			grownUps = append(grownUps, m.ID)
			if !m.PINSet {
				open = append(open, m.ID)
			}
		}
		if m.UpstreamHistory {
			upstream = append(upstream, m.ID)
		}
		n := strings.ToLower(strings.TrimSpace(m.Name))
		names[n] = append(names[n], m.ID)
	}
	for _, m := range p.Profiles {
		if len(names[strings.ToLower(strings.TrimSpace(m.Name))]) > 1 {
			same = append(same, m.ID)
		}
	}
	switch {
	case len(grownUps) == 0:
		note(&p.Blockers, "grown_up_needed", "The household needs a grown-up profile.", kids, nil)
	case len(kids) > 0 && len(open) == len(grownUps):
		note(&p.Blockers, "grown_up_pin_needed", "A household with a kids profile needs a grown-up with a PIN. Have one of the grown-ups set theirs first.", grownUps, nil)
	}
	if n := len(p.Profiles); n > auth.MaxProfilesPerHousehold {
		note(&p.Blockers, "profile_limit", fmt.Sprintf("That would be %d profiles; a household can have %d.", n, auth.MaxProfilesPerHousehold), nil, nil)
	}
	if h := p.Household.Sources; p.ask.Mode == "intersection" && h != nil && len(*h) == 0 {
		note(&p.Blockers, "sources_empty", "No source is allowed to all of these households, so the merged one would see nothing. Choose its sources.", nil, nil)
	}
	p.CanMerge = len(p.Blockers) == 0

	if len(open) > 0 && len(p.Profiles) > 1 {
		note(&p.Warnings, "grown_up_without_pin", "Anyone in the household can open these profiles and see their history: they have no PIN.", open, nil)
	}
	if len(same) > 0 {
		note(&p.Warnings, "duplicate_name", "These profiles have the same name.", same, nil)
	}
	var changed, disabled []string
	for _, l := range p.Logins {
		if len(l.SourcesGained)+len(l.SourcesLost) > 0 {
			changed = append(changed, l.ID)
		}
		if l.Disabled {
			disabled = append(disabled, l.ID)
		}
	}
	if len(changed)+len(p.kidsChanged) > 0 {
		note(&p.Warnings, "sources_change", "These logins and kids profiles will see different sources.", p.kidsChanged, changed)
	}
	if p.Recordings.NewlyVisible > 0 {
		note(&p.Warnings, "private_recordings", "Recordings only some of them see now will belong to the whole household: every grown-up who may see their source can watch and delete them.", nil, nil)
	}
	if len(upstream) > 0 {
		note(&p.Warnings, "history_stays_with_login", "Part of these people's watch history is kept in their own library account. It won't show on a TV someone else approved.", upstream, nil)
	}
	if len(disabled) > 0 {
		note(&p.Warnings, "disabled_login", "These logins are disabled. Their profiles join all the same.", nil, disabled)
	}
	if p.Recordings.InProgress > 0 {
		note(&p.Warnings, "recording_in_progress", "Something is recording now. It goes on recording.", nil, nil)
	}
}

// digest names what the admin is agreeing to: the request, everything it
// decides on and what the preview says will change, and none of what changes by the minute (sign-ins, history,
// a recording's progress).
func (p *mergePlan) digest(set DVRSettings) {
	type login struct {
		ID, Household, Default string
		Username, DisplayName  string
		Admin, Disabled        bool
		Gained, Lost           []string
	}
	type profile struct {
		ID, Household, Name, Kind string
		PIN, Upstream             bool
		Limits                    *auth.KidsLimits
	}
	type recording struct {
		ID, Household, Title string
		Private, Newly       bool
	}
	ids := func(list []MergeSource) []string {
		out := []string{}
		for _, x := range list {
			out = append(out, x.ID)
		}
		slices.Sort(out)
		return out
	}
	facts := struct {
		Ask        mergeAsk
		On         bool
		Visibility string
		Names      map[string]string
		Sources    map[string]*[]string
		Result     MergeHousehold
		Logins     []login
		Profiles   []profile
		KidsChange []string
		Recordings []recording
		Rules      [][3]string
	}{Ask: p.ask, On: p.ProfilesOn, Visibility: set.Visibility, Names: p.names, Sources: p.sources, Result: p.Household, KidsChange: p.kidsChanged}
	for _, l := range p.Logins {
		facts.Logins = append(facts.Logins, login{l.ID, l.FromHouseholdID, l.DefaultProfileID, l.Username, l.DisplayName,
			l.Admin, l.Disabled, ids(l.SourcesGained), ids(l.SourcesLost)})
	}
	for _, m := range p.Profiles {
		facts.Profiles = append(facts.Profiles, profile{m.ID, m.FromHouseholdID, m.Name, m.Kind, m.PINSet, m.UpstreamHistory, m.KidsLimits})
	}
	for _, x := range p.Recordings.Items {
		facts.Recordings = append(facts.Recordings, recording{x.ID, x.FromHouseholdID, x.Title, x.Private, x.NewlyVisible})
	}
	for _, x := range p.Recordings.Rules {
		facts.Rules = append(facts.Rules, [3]string{x.ID, x.FromHouseholdID, x.Title})
	}
	b, _ := json.Marshal(facts)
	sum := sha256.Sum256(b)
	p.Digest = hex.EncodeToString(sum[:])
}

// mergeErr answers a failed preview or merge.
func (s *Service) mergeErr(w http.ResponseWriter, r *http.Request, err error) {
	var ce *conflictError
	switch {
	case errors.Is(err, errNoHousehold):
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such household")
	case errors.As(err, &ce):
		httpapi.Error(w, http.StatusConflict, ce.code, ce.msg)
	default:
		s.writeErr(w, r, err)
	}
}

func (s *Service) previewMerge(w http.ResponseWriter, r *http.Request) {
	ask, _, ok := s.readMerge(w, r)
	if !ok {
		return
	}
	set, err := s.dvrSettings(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	p, err := s.planMerge(r.Context(), s.st.R, ask, set, sessionOf(r))
	if err != nil {
		s.mergeErr(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, p.MergePreview)
}

func (s *Service) mergeHouseholds(w http.ResponseWriter, r *http.Request) {
	ask, digest, ok := s.readMerge(w, r)
	if !ok {
		return
	}
	if digest == "" {
		badRequest(w, "digest: preview the merge first and send its digest")
		return
	}
	ctx := r.Context()
	// Nothing schedules a recording for a household that is going.
	unlock, err := s.lockDVR(ctx)
	if err != nil {
		w.Header().Set("Retry-After", "5")
		httpapi.Error(w, http.StatusServiceUnavailable, "busy", "the DVR is busy; try again in a moment")
		s.log.Warn("household merge refused", "err", err)
		return
	}
	defer unlock()
	var ended []string
	err = s.st.Tx(ctx, func(tx *sql.Tx) error {
		if err := s.lockHouseholds(ctx, tx, ask.all()); err != nil {
			return err
		}
		o, err := s.dvrOverridesIn(ctx, tx)
		if err != nil {
			return err
		}
		set := o.apply(s.dvrDefaults)
		p, err := s.planMerge(ctx, tx, ask, set, sessionOf(r))
		if err != nil {
			return err
		}
		if p.Digest != digest {
			return &conflictError{"preview_changed", "something changed since the preview; look at a new one"}
		}
		if !p.CanMerge {
			return &conflictError{"merge_blocked", p.Blockers[0].Message}
		}
		if err := p.move(ctx, tx, currentUser(r).ID); err != nil {
			return err
		}
		ended, err = endSignIns(ctx, tx, ask.Kept)
		return err
	})
	if err != nil {
		s.mergeErr(w, r, err)
		return
	}
	for _, sid := range ended {
		s.endSessionPlays(sid, "household merged")
	}
	s.log.Info("households merged", "household_id", ask.Kept, "joined", ask.Joining, "sessions_ended", len(ended), "by", currentUser(r).ID)
	out := HouseholdMergeResult{SessionsEnded: len(ended), SignedOut: slices.Contains(ended, sessionOf(r))}
	// The merge is done whatever becomes of its answer's details.
	out.Household = AdminHousehold{ID: ask.Kept, Logins: []UserBrief{}}
	if list, err := s.households(context.WithoutCancel(ctx)); err != nil {
		s.log.Warn("household merge: reading the result", "err", err)
	} else if i := slices.IndexFunc(list, func(h AdminHousehold) bool { return h.ID == ask.Kept }); i >= 0 {
		out.Household = list[i]
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// lockHouseholds holds the households and their profiles until tx ends, so
// no login or profile is added to one, no PIN cleared and no sign-in made
// from another, between the check and the move. SQLite has one writer, which is this one.
func (s *Service) lockHouseholds(ctx context.Context, tx *sql.Tx, ids []string) error {
	if !s.st.Postgres {
		return nil
	}
	ids = slices.Sorted(slices.Values(ids))
	for _, q := range []string{`SELECT id FROM households WHERE id = ? FOR UPDATE`, `SELECT id FROM profiles WHERE household_id = ? ORDER BY id FOR UPDATE`} {
		for _, hh := range ids {
			rows, err := tx.QueryContext(ctx, q, hh)
			if err != nil {
				return err
			}
			for rows.Next() {
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}
	}
	return nil
}

// mergeRecord is household_merges.record: who was where before.
type mergeRecord struct {
	Kept     string            `json:"kept"`
	Joined   []mergedHousehold `json:"joined"`
	Name     string            `json:"name"`
	Sources  *[]string         `json:"sources"`
	KeptWas  mergedHousehold   `json:"kept_was"`
	MergedAt int64             `json:"merged_at"`
}

type mergedHousehold struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Sources    *[]string         `json:"sources"`
	Logins     map[string]string `json:"logins"` // to its default profile
	Profiles   []string          `json:"profiles"`
	Recordings []string          `json:"recordings"`
	Rules      []string          `json:"rules"`
}

func (p *mergePlan) was(hh string) mergedHousehold {
	m := mergedHousehold{ID: hh, Name: p.names[hh], Sources: p.sources[hh], Logins: map[string]string{},
		Profiles: []string{}, Recordings: []string{}, Rules: []string{}}
	for _, l := range p.Logins {
		if l.FromHouseholdID == hh {
			m.Logins[l.ID] = l.DefaultProfileID
		}
	}
	for _, x := range p.Profiles {
		if x.FromHouseholdID == hh {
			m.Profiles = append(m.Profiles, x.ID)
		}
	}
	for _, x := range p.Recordings.Items {
		if x.FromHouseholdID == hh {
			m.Recordings = append(m.Recordings, x.ID)
		}
	}
	for _, x := range p.Recordings.Rules {
		if x.FromHouseholdID == hh {
			m.Rules = append(m.Rules, x.ID)
		}
	}
	return m
}

// move does the merge. A login's household and default profile are one
// foreign key into profiles, so its login can't move before its profile nor
// the profile before it: the login first borrows a profile of the household
// that stays, its profiles follow, and it takes its own default back.
// household_logins rows are only ever updated: deleting a household's last
// one deletes the household with its profiles and all their history (the
// household_logins_last trigger).
func (p *mergePlan) move(ctx context.Context, tx *sql.Tx, by string) error {
	exec := func(q string, args ...any) error {
		_, err := tx.ExecContext(ctx, q, args...)
		return err
	}
	kept := p.ask.Kept
	// Joining households lose their invitations on delete. A link issued
	// by the household that stays must not grant access to a larger family.
	if err := exec(`DELETE FROM household_invitations WHERE household_id = ?`, kept); err != nil {
		return err
	}
	var borrowed string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM profiles WHERE household_id = ? ORDER BY created_at, id LIMIT 1`, kept).Scan(&borrowed); err != nil {
		return fmt.Errorf("household merge: the household has no profile: %w", err)
	}
	rec := mergeRecord{Kept: kept, Joined: []mergedHousehold{}, Name: p.Household.Name, Sources: p.Household.Sources,
		KeptWas: p.was(kept), MergedAt: time.Now().Unix()}
	for _, hh := range p.ask.Joining {
		rec.Joined = append(rec.Joined, p.was(hh))
		if err := exec(`UPDATE household_logins SET household_id = ?, default_profile_id = ? WHERE household_id = ?`, kept, borrowed, hh); err != nil {
			return err
		}
		if err := exec(`UPDATE profiles SET household_id = ? WHERE household_id = ?`, kept, hh); err != nil {
			return err
		}
		for _, l := range p.Logins {
			if l.FromHouseholdID != hh {
				continue
			}
			if err := exec(`UPDATE household_logins SET default_profile_id = ? WHERE user_id = ?`, l.DefaultProfileID, l.ID); err != nil {
				return err
			}
		}
		for _, t := range []string{"recordings", "recording_series", "household_merges"} {
			if err := exec(`UPDATE `+t+` SET household_id = ? WHERE household_id = ?`, kept, hh); err != nil {
				return err
			}
		}
		// Deleting a household deletes what is still in it.
		var left int
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM household_logins WHERE household_id = ?)
			+ (SELECT count(*) FROM profiles WHERE household_id = ?)`, hh, hh).Scan(&left); err != nil {
			return err
		}
		if left != 0 {
			return fmt.Errorf("household merge: %d logins and profiles are still in household %s", left, hh)
		}
		if err := exec(`DELETE FROM households WHERE id = ?`, hh); err != nil {
			return err
		}
	}
	if err := exec(`UPDATE households SET name = ?, sources = ? WHERE id = ?`, p.Household.Name, sourcesJSON(p.Household.Sources), kept); err != nil {
		return err
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return exec(`INSERT INTO household_merges (id, household_id, merged_at, merged_by, record) VALUES (?, ?, ?, ?, ?)`,
		id.New(), kept, rec.MergedAt, by, string(b))
}

// endSignIns ends every sign-in of household hh's logins and returns their
// ids: their pairings a TV hasn't collected, their sessions and their
// devices' push registrations. None can be made from another meanwhile:
// auth's holdHousehold waits for the rows lockHouseholds took.
func endSignIns(ctx context.Context, tx *sql.Tx, hh string) ([]string, error) {
	const theirs = `user_id IN (SELECT user_id FROM household_logins WHERE household_id = ?)`
	if _, err := tx.ExecContext(ctx, `DELETE FROM pairings WHERE status <> 'pending' AND `+theirs, hh); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `DELETE FROM sessions WHERE `+theirs+` RETURNING id`, hh)
	if err != nil {
		return nil, err
	}
	var ended []string
	for rows.Next() {
		var sid string
		if err := rows.Scan(&sid); err != nil {
			rows.Close()
			return nil, err
		}
		ended = append(ended, sid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM push_devices WHERE `+theirs, hh)
	return ended, err
}
