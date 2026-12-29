package auth

import "time"

// The nested-profiles API contract (server/docs/profiles.md).
// These are the JSON shapes the server answers and accepts once the
// "profiles" capability is on; the fixtures in server/docs/profiles-fixtures
// decode into them strictly (TestProfilesFixtures). The handlers come
// later. Change a shape here, in the doc and in the fixtures
// together, and only additively once a client builds against it.

// CapabilityProfiles is the name GET /api/v1/server lists in capabilities
// when nested profiles are switched on.
const CapabilityProfiles = "profiles"

// Profile kinds.
const (
	ProfileGrownUp = "grown_up"
	ProfileKids    = "kids"
)

// Device grants: what a paired TV may switch to.
const (
	GrantHousehold = "household"
	GrantKids      = "kids"
)

// Error codes the profiles endpoints answer, beyond the ones every
// endpoint shares (server/docs/client-api.md "Errors").
var ProfileErrorCodes = []string{
	"profiles_off",          // 404: the capability is off on this server
	"profile_not_found",     // 404: no such profile in the caller's household
	"profile_not_allowed",   // 403: not in this device's grant
	"pin_required",          // 403: the target grown-up's PIN is needed
	"grown_up_pin_required", // 403: leaving a kids profile needs a grown-up's PIN
	"wrong_pin",             // 403: the PIN sent is wrong
	"kids_profile",          // 403: a kids profile can't do this
	"grown_up_pin_needed",   // 409: set a grown-up PIN before adding a kids profile
	"last_grown_up_pin",     // 409: the last grown-up PIN can't be cleared while kids profiles exist
	"last_grown_up",         // 409: the household's last grown-up profile can't be deleted
	"kids_login_default",    // 409: removing it would promote a child's login
	"profile_active",        // 409: the profile is in use by this session
	"profile_limit",         // 409: the household has the most profiles allowed
	"invalid_profile",       // 422: a field is out of range (message says which)
	"no_kids_profile",       // 409: a kids grant, but the household has no kids profile
	"invalid_grant",         // 422: a pairing's grant or profile_id doesn't fit
}

// Avatar presets and colors. A client draws the preset's art, or the
// profile's initials on its color when avatar is null or a preset it doesn't
// know; new presets and colors are additive.
var (
	AvatarPresets = []string{"fox", "owl", "bear", "cat", "dog", "panda", "rabbit", "penguin", "lion", "frog", "whale", "robot"}
	AvatarColors  = []string{"red", "orange", "amber", "green", "teal", "blue", "indigo", "purple", "pink", "gray"}
)

// Profile limits.
const (
	MaxProfilesPerHousehold = 12
	MaxProfileNameRunes     = 40
)

// KidsLimits are a kids profile's limits: the same rules as a group policy's
// kids block (internal/api Policy.Kids), held by the profile.
type KidsLimits struct {
	MaxAge         int      `json:"max_age"`
	AllowUnrated   bool     `json:"allow_unrated"`
	LiveCategories []string `json:"live_categories"`
}

// Profile is one profile of a household.
type Profile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	// Avatar is a preset from AvatarPresets, or nil for initials.
	Avatar *string `json:"avatar"`
	Color  string  `json:"color"`
	PINSet bool    `json:"pin_set"`
	// KidsLimits is set on a kids profile only.
	KidsLimits *KidsLimits `json:"kids_limits,omitempty"`
	CreatedAt  time.Time   `json:"created_at"`
}

// Household names the caller's household.
type Household struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ProfileList is GET /api/v1/profiles.
type ProfileList struct {
	Household       Household `json:"household"`
	Profiles        []Profile `json:"profiles"`
	ActiveProfileID string    `json:"active_profile_id"`
	// Grant is the paired device's grant, absent for a browser or a
	// password sign-in.
	Grant         string `json:"grant,omitempty"`
	KidsPINExempt bool   `json:"kids_pin_exempt,omitempty"`
}

// SwitchProfileRequest is POST /api/v1/profiles/switch. PIN is the one PIN
// the switch needs, if any (docs: "Switching").
type SwitchProfileRequest struct {
	ProfileID string  `json:"profile_id"`
	PIN       *string `json:"pin,omitempty"`
	// Prepare asks for a switch in two steps: the answer is a
	// SwitchPrepared, and nothing changes until it is confirmed.
	Prepare bool `json:"prepare,omitempty"`
}

// SwitchPrepared answers a switch asked with prepare. SwitchToken confirms
// (POST /profiles/switch/confirm) or cancels it, for ExpiresIn seconds.
type SwitchPrepared struct {
	SwitchToken string  `json:"switch_token"`
	ExpiresIn   int     `json:"expires_in"`
	Profile     Profile `json:"profile"`
}

// SwitchTokenRequest is POST /api/v1/profiles/switch/confirm and /cancel.
type SwitchTokenRequest struct {
	SwitchToken string `json:"switch_token"`
}

// What became of a switch, as canceling it says: it can't happen anymore;
// it has happened; or no such switch waits (canceled before, or its session
// has ended), so it can't happen anymore either.
const (
	SwitchCanceled  = "canceled"
	SwitchCommitted = "committed"
	SwitchUnknown   = "unknown"
)

// SwitchCancelResponse answers POST /api/v1/profiles/switch/cancel.
type SwitchCancelResponse struct {
	Status string `json:"status"`
}

// CreateProfileRequest is POST /api/v1/profiles.
type CreateProfileRequest struct {
	Name       string      `json:"name"`
	Kind       string      `json:"kind"`
	Avatar     *string     `json:"avatar"`
	Color      string      `json:"color,omitempty"`
	KidsLimits *KidsLimits `json:"kids_limits,omitempty"`
}

// UpdateProfileRequest is PATCH /api/v1/profiles/{id}: only the fields
// sent change. Kind can't change.
type UpdateProfileRequest struct {
	Name *string `json:"name,omitempty"`
	// Avatar is a preset, or "" for initials.
	Avatar     *string     `json:"avatar,omitempty"`
	Color      *string     `json:"color,omitempty"`
	KidsLimits *KidsLimits `json:"kids_limits,omitempty"`
}

// ProfilePINRequest is PUT /api/v1/profiles/{id}/pin: a grown-up sets or
// clears another grown-up's PIN. CurrentPIN is the caller's own PIN, needed
// from a paired device once the caller has one.
type ProfilePINRequest struct {
	PIN        *string `json:"pin"`
	CurrentPIN *string `json:"current_pin,omitempty"`
}

// GrownUpPINRequest is POST /api/v1/profiles/grown-up-pin/verify.
type GrownUpPINRequest struct {
	PIN string `json:"pin"`
}

// PairApproveProfiles is the fields POST /api/v1/auth/pair/approve gains.
type PairApproveProfiles struct {
	Code  string `json:"code"`
	Grant string `json:"grant,omitempty"`
	// ProfileID is the kids profile a kids-grant TV starts on; the
	// household's oldest kids profile when left out.
	ProfileID string `json:"profile_id,omitempty"`
}

// LogoutProfiles is the field POST /api/v1/auth/logout gains: leaving a
// kids profile needs a grown-up's PIN.
type LogoutProfiles struct {
	RefreshToken string  `json:"refresh_token,omitempty"`
	GrownUpPIN   *string `json:"grown_up_pin,omitempty"`
}

// MePermissions says what the active profile may do here (GET /me, profiles
// on); the server enforces every one regardless.
type MePermissions struct {
	ManageProfiles bool `json:"manage_profiles"`
	Record         bool `json:"record"`
	Keep           bool `json:"keep"`
	ReportProblems bool `json:"report_problems"`
	Admin          bool `json:"admin"`
}
