// Token verification: Keycloak OIDC in normal mode, "dev:<user>" tokens in dev mode.

package auth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
)

// ErrUnauthenticated is returned for missing, malformed or invalid tokens.
var ErrUnauthenticated = errors.New("unauthenticated")

// Verifier turns a bearer token into a Principal.
type Verifier interface {
	Verify(ctx context.Context, rawToken string) (*Principal, error)
}

// OIDCVerifier validates Keycloak-issued JWT access tokens against the realm
// JWKS. Signature, issuer, expiry and authorised party are all enforced.
type OIDCVerifier struct {
	verifier *oidc.IDTokenVerifier
	clientID string
}

// NewOIDCVerifier builds a verifier. jwksURL may point at an internal host
// (e.g. http://keycloak:8080/...) while issuer is the public URL found in the
// token's `iss` claim.
func NewOIDCVerifier(ctx context.Context, issuer, jwksURL, clientID string) *OIDCVerifier {
	keySet := oidc.NewRemoteKeySet(ctx, jwksURL)
	v := oidc.NewVerifier(issuer, keySet, &oidc.Config{
		// Keycloak access tokens carry aud="account" by default; we check the
		// authorised party (azp) instead, below.
		SkipClientIDCheck: true,
	})
	return &OIDCVerifier{verifier: v, clientID: clientID}
}

type keycloakClaims struct {
	Subject           string   `json:"sub"`
	PreferredUsername string   `json:"preferred_username"`
	Name              string   `json:"name"`
	Email             string   `json:"email"`
	AuthorizedParty   string   `json:"azp"`
	Audience          audience `json:"aud"`
	Groups            []string `json:"groups"`
	RealmAccess       struct {
		Roles []string `json:"roles"`
	} `json:"realm_access"`
}

// audience accepts both the string and array JSON forms of `aud`.
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if strings.HasPrefix(s, "[") {
		var arr []string
		if err := jsonUnmarshal(b, &arr); err != nil {
			return err
		}
		*a = arr
		return nil
	}
	var one string
	if err := jsonUnmarshal(b, &one); err != nil {
		return err
	}
	*a = []string{one}
	return nil
}

// Verify implements Verifier.
func (v *OIDCVerifier) Verify(ctx context.Context, raw string) (*Principal, error) {
	tok, err := v.verifier.Verify(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnauthenticated, err)
	}
	var c keycloakClaims
	if err := tok.Claims(&c); err != nil {
		return nil, fmt.Errorf("%w: claims: %v", ErrUnauthenticated, err)
	}
	if v.clientID != "" && c.AuthorizedParty != v.clientID && !slices.Contains(c.Audience, v.clientID) {
		return nil, fmt.Errorf("%w: token not issued for client %q", ErrUnauthenticated, v.clientID)
	}
	groups := make([]string, 0, len(c.Groups))
	for _, g := range c.Groups {
		groups = append(groups, NormalizeGroup(g))
	}
	return &Principal{
		ExpiresAt:   tok.Expiry,
		Subject:     c.Subject,
		Username:    c.PreferredUsername,
		DisplayName: c.Name,
		Email:       c.Email,
		Roles:       knownRoles(c.RealmAccess.Roles),
		Groups:      groups,
	}, nil
}

// knownRoles drops Keycloak's built-in roles (offline_access, uma_authorization...).
func knownRoles(in []string) []string {
	var out []string
	for _, r := range in {
		if _, ok := rolePermissions[r]; ok {
			out = append(out, r)
		}
	}
	return out
}

// DevVerifier accepts tokens of the form "dev:<username>" for a fixed set of
// demo users. It exists so the frontend and integration tests can run without
// Keycloak. config.Validate refuses it when ORGCS_ENV=production.
type DevVerifier struct{}

// DevUsers lists the identities DevVerifier understands (same names as the
// dev Keycloak realm). Groups are legacy: access is decided by robot
// ownership and grants.
var DevUsers = map[string]Principal{
	"admin":   {Subject: "dev-admin", Username: "admin", DisplayName: "Dev Admin", Roles: []string{RoleAdmin}},
	"member1": {Subject: "dev-member1", Username: "member1", DisplayName: "Dev Member 1", Roles: []string{RoleMember}, Groups: []string{"lab-a"}},
	"member2": {Subject: "dev-member2", Username: "member2", DisplayName: "Dev Member 2", Roles: []string{RoleMember}, Groups: []string{"lab-a"}},
	"viewer1": {Subject: "dev-viewer1", Username: "viewer1", DisplayName: "Dev Viewer 1", Roles: []string{RoleViewer}, Groups: []string{"lab-a"}},
	// A member outside lab-a, used by the integration isolation tests.
	"outsider": {Subject: "dev-outsider", Username: "outsider", DisplayName: "Dev Outsider", Roles: []string{RoleMember}, Groups: []string{"lab-b"}},
}

// Verify implements Verifier.
func (DevVerifier) Verify(_ context.Context, raw string) (*Principal, error) {
	name, ok := strings.CutPrefix(raw, "dev:")
	if !ok {
		return nil, fmt.Errorf("%w: dev tokens look like dev:<username>", ErrUnauthenticated)
	}
	p, ok := DevUsers[name]
	if !ok {
		return nil, fmt.Errorf("%w: unknown dev user %q", ErrUnauthenticated, name)
	}
	cp := p
	cp.Roles = slices.Clone(p.Roles)
	cp.Groups = slices.Clone(p.Groups)
	return &cp, nil
}
