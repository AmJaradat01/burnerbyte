package service

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// SettingsResolver walks the cascade: assignment → domain → org → system default.
type SettingsResolver struct {
	assignmentRepo *postgres.DomainAssignmentRepo
	domainRepo     *postgres.DomainRepo
	orgRepo        *postgres.OrgRepo
	defaults       config.DefaultsConfig
}

func NewSettingsResolver(
	assignmentRepo *postgres.DomainAssignmentRepo,
	domainRepo *postgres.DomainRepo,
	orgRepo *postgres.OrgRepo,
	defaults config.DefaultsConfig,
) *SettingsResolver {
	return &SettingsResolver{
		assignmentRepo: assignmentRepo,
		domainRepo:     domainRepo,
		orgRepo:        orgRepo,
		defaults:       defaults,
	}
}

// ResolveAttachmentsEnabled walks the cascade for the attachments_enabled setting.
func (r *SettingsResolver) ResolveAttachmentsEnabled(ctx context.Context, assignmentID uuid.UUID) (bool, error) {
	assignment, err := r.assignmentRepo.GetByID(ctx, assignmentID)
	if err != nil {
		return r.defaults.AttachmentsEnabled, err
	}

	// 1. Assignment level
	if assignment.Settings.AttachmentsEnabled != nil && *assignment.Settings.AttachmentsEnabled != "inherit" {
		return *assignment.Settings.AttachmentsEnabled == "enabled", nil
	}

	// 2. Domain level
	dom, err := r.domainRepo.GetByID(ctx, assignment.DomainID)
	if err != nil {
		return r.defaults.AttachmentsEnabled, nil
	}
	if dom.Settings.AttachmentsEnabled != nil && *dom.Settings.AttachmentsEnabled != "inherit" {
		return *dom.Settings.AttachmentsEnabled == "enabled", nil
	}

	// 3. Org level
	org, err := r.orgRepo.GetByID(ctx, dom.OrgID)
	if err == nil && org.Settings.AttachmentsEnabled != nil {
		return *org.Settings.AttachmentsEnabled, nil
	}

	// 4. System default
	return r.defaults.AttachmentsEnabled, nil
}

// ResolveDefaultInboxTTL returns the default TTL for new inboxes.
// Cascade: domain → org → system default.
func (r *SettingsResolver) ResolveDefaultInboxTTL(ctx context.Context, assignmentID uuid.UUID) time.Duration {
	assignment, err := r.assignmentRepo.GetByID(ctx, assignmentID)
	if err != nil {
		return r.defaults.DefaultInboxTTL
	}

	// 1. Domain level
	dom, err := r.domainRepo.GetByID(ctx, assignment.DomainID)
	if err != nil {
		return r.defaults.DefaultInboxTTL
	}
	if dom.Settings.DefaultInboxTTL != nil {
		if d, err := time.ParseDuration(*dom.Settings.DefaultInboxTTL); err == nil {
			return d
		}
	}

	// 2. Org level
	org, _ := r.orgRepo.GetByID(ctx, dom.OrgID)
	if org != nil && org.Settings.DefaultInboxTTL != nil {
		if d, err := time.ParseDuration(*org.Settings.DefaultInboxTTL); err == nil {
			return d
		}
	}

	// 3. System default
	return r.defaults.DefaultInboxTTL
}

// ResolveDefaultInboxTTLWithTeam returns the default TTL for new inboxes with team-level override.
// Cascade: team → domain → org → system default.
func (r *SettingsResolver) ResolveDefaultInboxTTLWithTeam(ctx context.Context, assignmentID uuid.UUID, teamSettings *domain.TeamSettings) time.Duration {
	// 1. Team level
	if teamSettings != nil && teamSettings.DefaultInboxTTL != nil {
		if d, err := time.ParseDuration(*teamSettings.DefaultInboxTTL); err == nil {
			return d
		}
	}
	// 2. Fall through to domain → org → system default
	return r.ResolveDefaultInboxTTL(ctx, assignmentID)
}

// ResolveMaxInboxTTL returns the maximum allowed TTL.
// Cascade: assignment → domain → org → system default. An assignment-level
// value can only narrow the inherited maximum, never widen it: it is clamped
// to the domain/org/system maximum even if an older row stored a larger value.
func (r *SettingsResolver) ResolveMaxInboxTTL(ctx context.Context, assignmentID uuid.UUID) time.Duration {
	assignment, err := r.assignmentRepo.GetByID(ctx, assignmentID)
	if err != nil {
		return r.defaults.MaxInboxTTL
	}
	parent := r.ResolveDomainMaxInboxTTL(ctx, assignment.DomainID)
	if assignment.Settings.MaxInboxTTL != nil {
		if d, err := time.ParseDuration(*assignment.Settings.MaxInboxTTL); err == nil && d > 0 && d < parent {
			return d
		}
	}
	return parent
}

// ResolveMaxInboxTTLWithTeam returns the maximum TTL an inbox on the
// assignment may have when the assignment belongs to a team with
// teamSettings: the assignment cascade (ResolveMaxInboxTTL), narrowed by the
// team's own max_inbox_ttl. Creating, extending and the /my/domains listing
// all use it, so the limit a client is shown is the limit it is held to.
func (r *SettingsResolver) ResolveMaxInboxTTLWithTeam(ctx context.Context, assignmentID uuid.UUID, teamSettings *domain.TeamSettings) time.Duration {
	maxTTL := r.ResolveMaxInboxTTL(ctx, assignmentID)
	if teamSettings != nil && teamSettings.MaxInboxTTL != nil {
		if d, err := time.ParseDuration(*teamSettings.MaxInboxTTL); err == nil && d > 0 && (maxTTL <= 0 || d < maxTTL) {
			maxTTL = d
		}
	}
	return maxTTL
}

// ResolveInboxTTLs returns the default and maximum TTL for a new inbox on the
// assignment, with the team's settings applied. The default never exceeds
// the maximum, whatever the settings say.
func (r *SettingsResolver) ResolveInboxTTLs(ctx context.Context, assignmentID uuid.UUID, teamSettings *domain.TeamSettings) (defaultTTL, maxTTL time.Duration) {
	defaultTTL = r.ResolveDefaultInboxTTLWithTeam(ctx, assignmentID, teamSettings)
	maxTTL = r.ResolveMaxInboxTTLWithTeam(ctx, assignmentID, teamSettings)
	if maxTTL > 0 && defaultTTL > maxTTL {
		defaultTTL = maxTTL
	}
	return defaultTTL, maxTTL
}

// ResolveDomainMaxInboxTTL returns the maximum TTL inherited by assignments of
// a domain. Cascade: domain → org → system default. Non-positive or
// unparseable values are ignored.
func (r *SettingsResolver) ResolveDomainMaxInboxTTL(ctx context.Context, domainID uuid.UUID) time.Duration {
	dom, err := r.domainRepo.GetByID(ctx, domainID)
	if err != nil {
		return r.defaults.MaxInboxTTL
	}
	if dom.Settings.MaxInboxTTL != nil {
		if d, err := time.ParseDuration(*dom.Settings.MaxInboxTTL); err == nil && d > 0 {
			return d
		}
	}
	org, _ := r.orgRepo.GetByID(ctx, dom.OrgID)
	if org != nil && org.Settings.MaxInboxTTL != nil {
		if d, err := time.ParseDuration(*org.Settings.MaxInboxTTL); err == nil && d > 0 {
			return d
		}
	}
	return r.defaults.MaxInboxTTL
}

// ResolveOrgMaxInboxTTL returns the org's maximum inbox TTL (org → system).
func (r *SettingsResolver) ResolveOrgMaxInboxTTL(ctx context.Context, orgID uuid.UUID) time.Duration {
	org, _ := r.orgRepo.GetByID(ctx, orgID)
	if org != nil && org.Settings.MaxInboxTTL != nil {
		if d, err := time.ParseDuration(*org.Settings.MaxInboxTTL); err == nil && d > 0 {
			return d
		}
	}
	return r.defaults.MaxInboxTTL
}

// ResolveMaxAttachmentSize returns the max attachment size in bytes.
func (r *SettingsResolver) ResolveMaxAttachmentSize(ctx context.Context, assignmentID uuid.UUID) int {
	mb := r.defaults.MaxAttachmentSizeMB
	assignment, err := r.assignmentRepo.GetByID(ctx, assignmentID)
	if err != nil {
		return mb * 1024 * 1024
	}
	dom, err := r.domainRepo.GetByID(ctx, assignment.DomainID)
	if err != nil {
		return mb * 1024 * 1024
	}
	org, _ := r.orgRepo.GetByID(ctx, dom.OrgID)
	if org != nil && org.Settings.MaxAttachmentSizeMB != nil {
		mb = *org.Settings.MaxAttachmentSizeMB
	}
	return mb * 1024 * 1024
}

// ResolveMaxInboxesPerDomain returns the max inboxes per domain: the domain
// setting, capped by the org setting (or the system default).
func (r *SettingsResolver) ResolveMaxInboxesPerDomain(ctx context.Context, assignmentID uuid.UUID) int {
	assignment, err := r.assignmentRepo.GetByID(ctx, assignmentID)
	if err != nil {
		return r.defaults.MaxInboxesPerDomain
	}
	dom, err := r.domainRepo.GetByID(ctx, assignment.DomainID)
	if err != nil {
		return r.defaults.MaxInboxesPerDomain
	}
	return r.maxInboxesForDomain(ctx, dom)
}

// maxInboxesForDomain resolves max_inboxes_per_domain for an already-loaded
// domain. The org value (or the system default) is the quota ceiling, which
// only system admins can change; a domain-level value can tighten it but not
// exceed it. Non-positive values are ignored.
func (r *SettingsResolver) maxInboxesForDomain(ctx context.Context, dom *domain.Domain) int {
	ceiling := r.defaults.MaxInboxesPerDomain
	org, _ := r.orgRepo.GetByID(ctx, dom.OrgID)
	if org != nil && org.Settings.MaxInboxesPerDomain != nil && *org.Settings.MaxInboxesPerDomain > 0 {
		ceiling = *org.Settings.MaxInboxesPerDomain
	}
	if dom.Settings.MaxInboxesPerDomain != nil && *dom.Settings.MaxInboxesPerDomain > 0 &&
		(ceiling <= 0 || *dom.Settings.MaxInboxesPerDomain < ceiling) {
		return *dom.Settings.MaxInboxesPerDomain
	}
	return ceiling
}
