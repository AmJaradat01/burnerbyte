package handler

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

func fakeTeams(teams ...domain.Team) teamLookup {
	return func(_ context.Context, id uuid.UUID) (*domain.Team, error) {
		for i := range teams {
			if teams[i].ID == id {
				return &teams[i], nil
			}
		}
		return nil, errors.New("not found")
	}
}

const baseProviderJSON = `"name":"corp","provider_type":"google","client_id":"cid","client_secret":"sec","redirect_url":"https://app.example.com/api/v1/auth/sso/corp/callback"`

// The settings form sends default_team_id: "" when no team is chosen; that
// used to fail decoding and every create answered 400.
func TestDecodeSSOProviderRequest_DefaultTeamID(t *testing.T) {
	team := uuid.New()
	cases := []struct {
		name    string
		field   string
		want    *uuid.UUID
		wantErr bool
	}{
		{"empty string", `,"default_team_id":""`, nil, false},
		{"null", `,"default_team_id":null`, nil, false},
		{"absent", ``, nil, false},
		{"whitespace", `,"default_team_id":"  "`, nil, false},
		{"uuid", `,"default_team_id":"` + team.String() + `"`, &team, false},
		{"garbage", `,"default_team_id":"team-1"`, nil, true},
	}
	for _, c := range cases {
		p, err := decodeSSOProviderRequest(strings.NewReader(`{` + baseProviderJSON + c.field + `}`))
		if c.wantErr {
			if err == nil {
				t.Errorf("%s: expected an error", c.name)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if (p.DefaultTeamID == nil) != (c.want == nil) || (p.DefaultTeamID != nil && *p.DefaultTeamID != *c.want) {
			t.Errorf("%s: default team = %v, want %v", c.name, p.DefaultTeamID, c.want)
		}
		if p.Name != "corp" || p.ClientSecret != "sec" {
			t.Errorf("%s: embedded fields not decoded: %+v", c.name, p)
		}
	}
	if _, err := decodeSSOProviderRequest(strings.NewReader(`{`)); !errors.Is(err, errSSOProviderBody) {
		t.Errorf("malformed JSON: got %v", err)
	}
}

func TestValidateSSOProvider(t *testing.T) {
	ctx := context.Background()
	active := domain.Team{ID: uuid.New(), Name: "Active"}
	archived := domain.Team{ID: uuid.New(), Name: "Old", IsArchived: true}
	lookup := fakeTeams(active, archived)

	valid := func() *domain.SSOProvider {
		return &domain.SSOProvider{
			Name: "corp", ProviderType: "google", ClientID: "cid", ClientSecret: "sec",
			RedirectURL: "https://app.example.com/cb",
		}
	}

	p := valid()
	if err := validateSSOProvider(ctx, p, true, lookup); err != nil {
		t.Fatalf("valid provider: %v", err)
	}
	if p.DefaultOrgRole != "member" || p.DefaultTeamRole != "member" {
		t.Fatalf("role defaults not filled: %+v", p)
	}

	// An update may leave the (masked) secret empty; a create may not.
	upd := valid()
	upd.ClientSecret = ""
	if err := validateSSOProvider(ctx, upd, false, lookup); err != nil {
		t.Fatalf("update without secret: %v", err)
	}
	if err := validateSSOProvider(ctx, upd, true, lookup); err == nil {
		t.Fatal("create without secret accepted")
	}

	bad := map[string]func(p *domain.SSOProvider){
		"http redirect":       func(p *domain.SSOProvider) { p.RedirectURL = "http://evil.example.com/cb" },
		"unknown type":        func(p *domain.SSOProvider) { p.ProviderType = "saml" },
		"oidc without issuer": func(p *domain.SSOProvider) { p.ProviderType = "oidc" },
		"http issuer":         func(p *domain.SSOProvider) { p.ProviderType = "okta"; p.IssuerURL = "http://idp" },
		"azure no tenant":     func(p *domain.SSOProvider) { p.ProviderType = "azure" },
		"bad org role":        func(p *domain.SSOProvider) { p.DefaultOrgRole = "superuser" },
		"bad team role":       func(p *domain.SSOProvider) { p.DefaultTeamRole = "boss" },
		"unknown team":        func(p *domain.SSOProvider) { id := uuid.New(); p.DefaultTeamID = &id },
		"archived team":       func(p *domain.SSOProvider) { p.DefaultTeamID = &archived.ID },
		"mapping no claim":    func(p *domain.SSOProvider) { p.ClaimMappings = []domain.ClaimMapping{{ClaimValue: "x"}} },
		"mapping bad team id": func(p *domain.SSOProvider) {
			p.ClaimMappings = []domain.ClaimMapping{{ClaimName: "groups", TeamID: "not-a-uuid"}}
		},
		"mapping unknown team": func(p *domain.SSOProvider) {
			p.ClaimMappings = []domain.ClaimMapping{{ClaimName: "groups", TeamID: uuid.NewString()}}
		},
		"mapping bad org role": func(p *domain.SSOProvider) {
			p.ClaimMappings = []domain.ClaimMapping{{ClaimName: "groups", OrgRole: "god"}}
		},
	}
	for name, mutate := range bad {
		p := valid()
		mutate(p)
		if err := validateSSOProvider(ctx, p, true, lookup); err == nil {
			t.Errorf("%s: expected a validation error", name)
		}
	}

	// A default team that exists is kept; mapping defaults are filled in.
	p = valid()
	p.DefaultTeamID = &active.ID
	p.ClaimMappings = []domain.ClaimMapping{
		{ClaimName: " groups ", ClaimValue: "eng", TeamID: active.ID.String()},
		{ClaimName: "dept", ClaimValue: "ops", TeamID: "", TeamRole: "lead"},
	}
	if err := validateSSOProvider(ctx, p, true, lookup); err != nil {
		t.Fatalf("provider with team references: %v", err)
	}
	m := p.ClaimMappings
	if m[0].ClaimName != "groups" || m[0].OrgRole != "member" || m[0].TeamRole != "member" {
		t.Errorf("mapping with team not normalised: %+v", m[0])
	}
	if m[1].TeamRole != "" {
		t.Errorf("team role without a team should be dropped: %+v", m[1])
	}
}
