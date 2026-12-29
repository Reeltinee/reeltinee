package auth

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// TestProfilesFixtures keeps the nested-profiles contract in one piece:
// every fixture the apps build against decodes strictly into the server's
// types, its profiles follow the documented rules, and server/docs/profiles.md
// names every fixture, error code, avatar preset and color.
func TestProfilesFixtures(t *testing.T) {
	const dir = "../../docs/profiles-fixtures"
	doc, err := os.ReadFile("../../docs/profiles.md")
	if err != nil {
		t.Fatalf("read the contract: %v", err)
	}
	fixtures := map[string]func() any{
		"server.json":                      func() any { return new(httpapi.ServerInfo) },
		"profiles.json":                    func() any { return new(ProfileList) },
		"profiles-kids-grant.json":         func() any { return new(ProfileList) },
		"me-grown-up.json":                 func() any { return new(Me) },
		"me-kids.json":                     func() any { return new(Me) },
		"switch-request.json":              func() any { return new(SwitchProfileRequest) },
		"switch-prepare-request.json":      func() any { return new(SwitchProfileRequest) },
		"switch-prepared.json":             func() any { return new(SwitchPrepared) },
		"switch-token-request.json":        func() any { return new(SwitchTokenRequest) },
		"switch-cancel-response.json":      func() any { return new(SwitchCancelResponse) },
		"switch-response.json":             func() any { return new(TokenResponse) },
		"create-request.json":              func() any { return new(CreateProfileRequest) },
		"create-response.json":             func() any { return new(Profile) },
		"update-request.json":              func() any { return new(UpdateProfileRequest) },
		"profile-pin-request.json":         func() any { return new(ProfilePINRequest) },
		"grown-up-pin-verify-request.json": func() any { return new(GrownUpPINRequest) },
		"pair-approve-request.json":        func() any { return new(PairApproveProfiles) },
		"logout-request.json":              func() any { return new(LogoutProfiles) },
		"error-grown-up-pin-required.json": func() any { return new(httpapi.ErrorBody) },
		"error-kids-profile.json":          func() any { return new(httpapi.ErrorBody) },
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures in %s: %v", dir, err)
	}
	for _, f := range files {
		name := filepath.Base(f)
		mk, ok := fixtures[name]
		if !ok {
			t.Errorf("%s has no type in TestProfilesFixtures", name)
			continue
		}
		if !bytes.Contains(doc, []byte(name)) {
			t.Errorf("server/docs/profiles.md doesn't mention the fixture %s", name)
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		v := mk()
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(v); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		checkFixture(t, name, v)
	}
	for name := range fixtures {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("fixture %s is missing", name)
		}
	}
	for _, c := range ProfileErrorCodes {
		if !bytes.Contains(doc, []byte("`"+c+"`")) {
			t.Errorf("server/docs/profiles.md doesn't document the error code %s", c)
		}
	}
	for _, p := range append(slices.Clone(AvatarPresets), AvatarColors...) {
		if !bytes.Contains(doc, []byte("`"+p+"`")) {
			t.Errorf("server/docs/profiles.md doesn't list the avatar preset or color %s", p)
		}
	}
}

func checkFixture(t *testing.T, name string, v any) {
	t.Helper()
	switch x := v.(type) {
	case *httpapi.ServerInfo:
		if !slices.Contains(x.Capabilities, CapabilityProfiles) {
			t.Errorf("%s: capabilities lacks %q", name, CapabilityProfiles)
		}
	case *ProfileList:
		active := false
		for _, p := range x.Profiles {
			checkProfile(t, name, &p)
			active = active || p.ID == x.ActiveProfileID
			if x.Grant == GrantKids && p.Kind != ProfileKids {
				t.Errorf("%s: a kids grant lists the grown-up %s", name, p.ID)
			}
		}
		if !active {
			t.Errorf("%s: active_profile_id %q isn't in profiles", name, x.ActiveProfileID)
		}
		checkGrant(t, name, x.Grant)
	case *Me:
		checkMe(t, name, x)
	case *TokenResponse:
		if x.User == nil || x.AccessToken == "" || x.RefreshToken == "" {
			t.Errorf("%s: a switch answers new tokens and the user", name)
		} else {
			checkMe(t, name, x.User)
		}
	case *Profile:
		checkProfile(t, name, x)
	case *CreateProfileRequest:
		checkProfile(t, name, &Profile{ID: "new", Name: x.Name, Kind: x.Kind, Avatar: x.Avatar, Color: x.Color, KidsLimits: x.KidsLimits})
	case *PairApproveProfiles:
		checkGrant(t, name, x.Grant)
	case *httpapi.ErrorBody:
		if !slices.Contains(ProfileErrorCodes, x.Error.Code) {
			t.Errorf("%s: error code %q isn't in ProfileErrorCodes", name, x.Error.Code)
		}
	}
}

func checkMe(t *testing.T, name string, m *Me) {
	t.Helper()
	if m.Household == nil || m.Profile == nil || m.Permissions == nil {
		t.Errorf("%s: /me with profiles on has household, profile and permissions", name)
		return
	}
	checkProfile(t, name, m.Profile)
	kids := m.Profile.Kind == ProfileKids
	if m.Kids != kids {
		t.Errorf("%s: kids %t but the active profile is %s", name, m.Kids, m.Profile.Kind)
	}
	if m.PINSet == nil || *m.PINSet != m.Profile.PINSet {
		t.Errorf("%s: pin_set should be the active profile's", name)
	}
	p := m.Permissions
	if kids && (p.ManageProfiles || p.Record || p.Keep || p.ReportProblems || p.Admin) {
		t.Errorf("%s: a kids profile may do none of the managed things: %+v", name, p)
	}
	checkGrant(t, name, m.Grant)
}

func checkGrant(t *testing.T, name, g string) {
	t.Helper()
	if g != "" && g != GrantHousehold && g != GrantKids {
		t.Errorf("%s: unknown grant %q", name, g)
	}
}

func checkProfile(t *testing.T, name string, p *Profile) {
	t.Helper()
	if p.ID == "" || strings.TrimSpace(p.Name) == "" || len([]rune(p.Name)) > MaxProfileNameRunes {
		t.Errorf("%s: profile %q needs an id and a name of 1 to %d characters", name, p.ID, MaxProfileNameRunes)
	}
	switch p.Kind {
	case ProfileGrownUp:
		if p.KidsLimits != nil {
			t.Errorf("%s: grown-up %s has kids_limits", name, p.ID)
		}
	case ProfileKids:
		if p.KidsLimits == nil {
			t.Errorf("%s: kids profile %s has no kids_limits", name, p.ID)
		} else if p.KidsLimits.MaxAge < 0 || p.KidsLimits.MaxAge > 18 || p.KidsLimits.LiveCategories == nil {
			t.Errorf("%s: kids profile %s limits out of range: %+v", name, p.ID, p.KidsLimits)
		}
		if p.PINSet {
			t.Errorf("%s: kids profile %s has a PIN", name, p.ID)
		}
	default:
		t.Errorf("%s: profile %s kind %q", name, p.ID, p.Kind)
	}
	if p.Avatar != nil && !slices.Contains(AvatarPresets, *p.Avatar) {
		t.Errorf("%s: profile %s avatar %q isn't a preset", name, p.ID, *p.Avatar)
	}
	if p.Color != "" && !slices.Contains(AvatarColors, p.Color) {
		t.Errorf("%s: profile %s color %q isn't a preset color", name, p.ID, p.Color)
	}
}
