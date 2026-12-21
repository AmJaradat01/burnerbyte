package service

import (
	"fmt"
	"net/mail"
	"strings"

	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// NormalizeInviteEmail canonicalises an invite address and checks its format
// with the same rules as InviteMember: RFC 5322 syntax, then a domain with at
// least one dot and a TLD of two or more letters. It does not look up the
// domain's mail servers; that check stays with the invite endpoints.
func NormalizeInviteEmail(raw string) (string, error) {
	email := domain.NormalizeEmail(raw)
	if email == "" {
		return "", fmt.Errorf("email is required")
	}
	if _, err := mail.ParseAddress(email); err != nil {
		return "", fmt.Errorf("invalid email format")
	}
	parts := strings.SplitN(email, "@", 2)
	if len(parts) != 2 || !emailDomainRe.MatchString(parts[1]) {
		return "", fmt.Errorf("invalid email domain")
	}
	return email, nil
}

// ValidateInviteOrgRole applies the invite endpoints' role rule: the role
// must exist at org scope ("member" when empty).
func ValidateInviteOrgRole(role string) (string, error) {
	if role == "" {
		role = rbac.OrgMember
	}
	if !rbac.ValidOrgRole(role) {
		return "", fmt.Errorf("invalid org_role: %s", role)
	}
	return role, nil
}

// ValidateLogoURL is the org branding rule (https, a host, no credentials),
// exported for the setup wizard. An empty value means "no logo" and is not
// passed here.
func ValidateLogoURL(raw string) error {
	return validateLogoURL(raw)
}

// ValidateOrgName trims an organization name and checks it is present and
// at most 200 characters, the rule UpdateOrg applies.
func ValidateOrgName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("organization name is required")
	}
	if len(name) > 200 {
		return "", fmt.Errorf("name must not exceed 200 characters")
	}
	return name, nil
}
