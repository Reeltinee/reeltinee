package jellyfin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/reeltinee/reeltinee/internal/source"
)

// The SSO plugin (homelab jellyfin-plugin-sso) links an OpenID identity to
// a Jellyfin user. Its admin lookup, POST /sso/OID/AdminLookup/{provider}
// with {"sub": ...}, answers {"user_id": ...} for the user the subject is
// linked to, and 404 when it isn't (or for an administrator, which is
// never handed out). The onboarding broker links every account it makes,
// so a new member's first Reeltinee sign-in finds theirs by identity,
// never by name or email.

// ssoLink is the source's SSO settings; the zero value is off.
type ssoLink struct {
	provider, issuer string
}

// ssoProvider is a plugin provider name, as it goes in a path.
var ssoProvider = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.-]{0,63}$`)

// maxSubject is the plugin's own limit on a link key.
const maxSubject = 255

func (s Settings) validateSSO(kind string) error {
	if s.SSOProvider == "" && s.SSOIssuer == "" {
		return nil
	}
	if kind != Kind {
		return errors.New(kind + ": sso_provider and sso_issuer are Jellyfin's only")
	}
	if s.SSOProvider == "" || s.SSOIssuer == "" {
		return errors.New(kind + ": sso_provider and sso_issuer go together")
	}
	if !ssoProvider.MatchString(s.SSOProvider) {
		return errors.New(kind + ": sso_provider must be the SSO plugin's provider name: letters, digits, space, _ . -")
	}
	u, err := url.Parse(s.SSOIssuer)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New(kind + ": sso_issuer must be the OIDC issuer's URL")
	}
	return nil
}

// sameIssuer compares issuers as OIDC does, but forgiving a trailing slash.
func sameIssuer(a, b string) bool {
	return a != "" && strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}

// LinkedAccount returns the Jellyfin user the SSO plugin links to subject,
// for a sign-in through the configured issuer.
func (s *Source) LinkedAccount(ctx context.Context, issuer, subject string) (string, error) {
	if s.sso.provider == "" || !sameIssuer(issuer, s.sso.issuer) || subject == "" || len(subject) > maxSubject {
		return "", fmt.Errorf("%s: no SSO link for this issuer: %w", s.c.flavor.name, source.ErrNotFound)
	}
	var out struct {
		UserID string `json:"user_id"`
	}
	path := "/sso/OID/AdminLookup/" + url.PathEscape(s.sso.provider)
	if err := s.c.do(ctx, http.MethodPost, path, nil, map[string]string{"sub": subject}, &out); err != nil {
		return "", err
	}
	id, ok := normID(out.UserID)
	if !ok {
		return "", fmt.Errorf("%s: SSO lookup named no user: %w", s.c.flavor.name, source.ErrNotFound)
	}
	return id, nil
}
