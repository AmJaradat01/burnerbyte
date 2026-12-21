package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// ssoProviderRequest is the body of the SSO provider create and update
// endpoints. It decodes like domain.SSOProvider except for default_team_id,
// which a form naturally sends as "" when no team is chosen. Decoding that
// straight into *uuid.UUID failed ("invalid UUID length: 0") and every
// provider created from the settings page was answered with 400. Here a UUID
// sets the default team, and null or "" mean "no default team".
type ssoProviderRequest struct {
	domain.SSOProvider
	// Shadows the embedded field: the shallower field wins in encoding/json.
	DefaultTeamID *string `json:"default_team_id"`
}

// errSSOProviderBody marks a body that is not valid JSON for a provider.
var errSSOProviderBody = errors.New("invalid request body")

// decodeSSOProviderRequest decodes and normalises a provider body. The
// returned provider has DefaultTeamID set only for a non-empty UUID.
func decodeSSOProviderRequest(body io.Reader) (*domain.SSOProvider, error) {
	var req ssoProviderRequest
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		return nil, errSSOProviderBody
	}
	p := req.SSOProvider
	p.DefaultTeamID = nil
	if req.DefaultTeamID != nil {
		if v := strings.TrimSpace(*req.DefaultTeamID); v != "" {
			id, err := uuid.Parse(v)
			if err != nil {
				return nil, fmt.Errorf("default_team_id must be a team ID or empty")
			}
			p.DefaultTeamID = &id
		}
	}
	// Never taken from the client.
	p.ClientSecretEncrypted = ""
	p.LinkedUserCount = 0
	return &p, nil
}

// teamLookup resolves a team by id; the handler passes the team repository.
type teamLookup func(ctx context.Context, id uuid.UUID) (*domain.Team, error)

var validSSOProviderTypes = map[string]bool{"google": true, "github": true, "azure": true, "okta": true, "oidc": true}

// validateSSOProvider checks a provider for create (creating) or update and
// fills in defaults. Create and update share it: update used to store
// whatever it was sent, including a plain-http redirect or a missing issuer.
//
// Every optional team reference is checked against the database, so a
// provider can no longer point auto-provisioning at a team that does not
// exist or is archived and fail silently at the first sign-in.
func validateSSOProvider(ctx context.Context, p *domain.SSOProvider, creating bool, lookup teamLookup) error {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || p.ProviderType == "" || p.ClientID == "" {
		return fmt.Errorf("name, provider_type, client_id, and client_secret are required")
	}
	if creating && p.ClientSecret == "" {
		return fmt.Errorf("name, provider_type, client_id, and client_secret are required")
	}
	if p.RedirectURL == "" {
		return fmt.Errorf("redirect_url is required")
	}
	if !strings.HasPrefix(p.RedirectURL, "https://") && !strings.HasPrefix(p.RedirectURL, "http://localhost") {
		return fmt.Errorf("redirect_url must use HTTPS (except localhost for development)")
	}
	if !validSSOProviderTypes[p.ProviderType] {
		return fmt.Errorf("provider_type must be one of: google, github, azure, okta, oidc")
	}
	if p.ProviderType == "okta" || p.ProviderType == "oidc" {
		if p.IssuerURL == "" {
			return fmt.Errorf("issuer_url is required for okta and oidc provider types")
		}
		if !strings.HasPrefix(p.IssuerURL, "https://") {
			return fmt.Errorf("issuer_url must use HTTPS")
		}
	}
	if p.ProviderType == "azure" && p.TenantID == "" {
		return fmt.Errorf("tenant_id is required for azure provider type")
	}

	if p.DefaultOrgRole == "" {
		p.DefaultOrgRole = "member"
	}
	if !rbac.ValidOrgRole(p.DefaultOrgRole) {
		return fmt.Errorf("invalid default_org_role: %s", p.DefaultOrgRole)
	}
	if p.DefaultTeamRole == "" {
		p.DefaultTeamRole = "member"
	}
	if !rbac.ValidTeamRole(p.DefaultTeamRole) {
		return fmt.Errorf("invalid default_team_role: %s", p.DefaultTeamRole)
	}
	if p.DefaultTeamID != nil {
		if err := requireActiveTeam(ctx, lookup, *p.DefaultTeamID, "default_team_id"); err != nil {
			return err
		}
	}

	for i := range p.ClaimMappings {
		m := &p.ClaimMappings[i]
		m.ClaimName = strings.TrimSpace(m.ClaimName)
		m.TeamID = strings.TrimSpace(m.TeamID)
		if m.ClaimName == "" {
			return fmt.Errorf("claim_mappings[%d]: claim_name is required", i)
		}
		if m.OrgRole == "" {
			m.OrgRole = "member"
		}
		if !rbac.ValidOrgRole(m.OrgRole) {
			return fmt.Errorf("claim_mappings[%d]: invalid org_role: %s", i, m.OrgRole)
		}
		if m.TeamID == "" {
			// No team: a team role on its own means nothing.
			m.TeamRole = ""
			continue
		}
		teamID, err := uuid.Parse(m.TeamID)
		if err != nil {
			return fmt.Errorf("claim_mappings[%d]: team_id must be a team ID or empty", i)
		}
		if err := requireActiveTeam(ctx, lookup, teamID, fmt.Sprintf("claim_mappings[%d].team_id", i)); err != nil {
			return err
		}
		// The sign-in path ignores a mapping whose team role is empty, so a
		// team given without a role used to do nothing at all.
		if m.TeamRole == "" {
			m.TeamRole = "member"
		}
		if !rbac.ValidTeamRole(m.TeamRole) {
			return fmt.Errorf("claim_mappings[%d]: invalid team_role: %s", i, m.TeamRole)
		}
	}
	return nil
}

func requireActiveTeam(ctx context.Context, lookup teamLookup, id uuid.UUID, field string) error {
	if lookup == nil {
		return fmt.Errorf("%s cannot be checked: team repository not configured", field)
	}
	team, err := lookup(ctx, id)
	if err != nil || team == nil {
		return fmt.Errorf("%s: team not found", field)
	}
	if team.IsArchived {
		return fmt.Errorf("%s: team is archived", field)
	}
	return nil
}
