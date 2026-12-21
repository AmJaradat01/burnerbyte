package domain

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

type Team struct {
	ID          uuid.UUID    `json:"id"`
	OrgID       uuid.UUID    `json:"org_id"`
	Name        string       `json:"name"`
	Slug        string       `json:"slug"`
	Description *string      `json:"description,omitempty"`
	IsArchived  bool         `json:"is_archived"`
	ArchivedAt  *time.Time   `json:"archived_at,omitempty"`
	Settings    TeamSettings `json:"settings"`
	CreatedAt   time.Time    `json:"created_at"`
	UpdatedAt   time.Time    `json:"updated_at"`
	// Joined counts (list endpoint)
	MemberCount   int `json:"member_count"`
	DomainCount   int `json:"domain_count"`
	ActiveInboxes int `json:"active_inboxes"`
}

type TeamDetail struct {
	Team
	TotalInboxes        int   `json:"total_inboxes"`
	EmailCount          int   `json:"email_count"`
	WebhookCount        int   `json:"webhook_count"`
	APIKeyCount         int   `json:"apikey_count"`
	TotalEmailsReceived int64 `json:"total_emails_received"`
}

type TeamSettings struct {
	AttachmentsEnabled  *string `json:"attachments_enabled,omitempty"`
	MaxInboxTTL         *string `json:"max_inbox_ttl,omitempty"`
	DefaultInboxTTL     *string `json:"default_inbox_ttl,omitempty"`
	MaxInboxesPerDomain *int    `json:"max_inboxes_per_domain,omitempty"`
}

type TeamMembership struct {
	ID          uuid.UUID `json:"id"`
	UserID      uuid.UUID `json:"user_id"`
	TeamID      uuid.UUID `json:"team_id"`
	Role        string    `json:"role"`
	CreatedAt   time.Time `json:"created_at"`
	Email       string    `json:"email,omitempty"`
	DisplayName string    `json:"display_name,omitempty"`
}

// MyTeamRole is one of the caller's own team memberships in an org: which
// team, and the team role they hold there. The UI resolves the role to its
// permissions with the role catalogue (GET /roles) so it can gate team-scoped
// actions the same way RequireTeamPermission does.
type MyTeamRole struct {
	TeamID     uuid.UUID `json:"team_id"`
	TeamName   string    `json:"team_name"`
	TeamSlug   string    `json:"team_slug"`
	Role       string    `json:"role"`
	IsArchived bool      `json:"is_archived"`
}

type CreateTeamInput struct {
	Name        string                  `json:"name"`
	Description *string                 `json:"description,omitempty"`
	Members     []AddTeamMemberInput    `json:"members,omitempty"`
	Domains     []CreateTeamDomainInput `json:"domains,omitempty"`
}

type CreateTeamDomainInput struct {
	DomainID    string `json:"domain_id"`
	AccessLevel string `json:"access_level"`
}

type UpdateTeamInput struct {
	Name        *string       `json:"name,omitempty"`
	Description *string       `json:"description,omitempty"`
	Settings    *TeamSettings `json:"settings,omitempty"`
	// ClearMaxInboxesPerDomain is set when the request sent
	// settings.max_inboxes_per_domain as null: remove the team's override.
	ClearMaxInboxesPerDomain bool `json:"-"`
}

// UnmarshalJSON decodes an update and gives an explicit JSON null inside
// "settings" its natural meaning, "remove this override". With plain
// pointer fields a null decoded exactly like an absent field, so a client
// clearing a team's max inbox TTL (which sends null) silently changed
// nothing. A null TTL becomes "" and a null attachments_enabled becomes
// "inherit", the values the settings merge already treats as a clear.
func (in *UpdateTeamInput) UnmarshalJSON(data []byte) error {
	type plain UpdateTeamInput
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw struct {
		Settings map[string]json.RawMessage `json:"settings"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for key, v := range raw.Settings {
		if string(v) != "null" {
			continue
		}
		if p.Settings == nil {
			p.Settings = &TeamSettings{}
		}
		switch key {
		case "max_inbox_ttl":
			empty := ""
			p.Settings.MaxInboxTTL = &empty
		case "default_inbox_ttl":
			empty := ""
			p.Settings.DefaultInboxTTL = &empty
		case "attachments_enabled":
			inherit := "inherit"
			p.Settings.AttachmentsEnabled = &inherit
		case "max_inboxes_per_domain":
			p.ClearMaxInboxesPerDomain = true
		}
	}
	*in = UpdateTeamInput(p)
	return nil
}

type AddTeamMemberInput struct {
	UserID string `json:"user_id,omitempty"`
	Email  string `json:"email,omitempty"`
	Role   string `json:"role"`
}

type ChangeTeamRoleInput struct {
	Role string `json:"role"`
}

type BulkAddMembersInput struct {
	Members []AddTeamMemberInput `json:"members"`
}

type BulkRemoveMembersInput struct {
	UserIDs []uuid.UUID `json:"user_ids"`
}

type BulkMemberResult struct {
	AddedCount   int                 `json:"added_count,omitempty"`
	RemovedCount int                 `json:"removed_count,omitempty"`
	Skipped      []BulkMemberSkipped `json:"skipped"`
	Failed       []BulkMemberFailed  `json:"failed,omitempty"`
}

type BulkMemberSkipped struct {
	Identifier string `json:"identifier"`
	Reason     string `json:"reason"`
}

type BulkMemberFailed struct {
	Identifier string `json:"identifier"`
	Reason     string `json:"reason"`
}

type TeamImpact struct {
	MemberCount           int `json:"member_count"`
	InboxCount            int `json:"inbox_count"`
	ActiveInboxCount      int `json:"active_inbox_count"`
	EmailCount            int `json:"email_count"`
	DomainAssignmentCount int `json:"domain_assignment_count"`
	WebhookCount          int `json:"webhook_count"`
	APIKeyCount           int `json:"apikey_count"`
}

type TransferTeamInput struct {
	TargetOrgID uuid.UUID `json:"target_org_id"`
}

type TransferTeamResult struct {
	Team           *Team             `json:"team"`
	RemovedMembers []TransferRemoved `json:"removed_members"`
	// ExpiredInboxes is how many active inboxes on the team's (source-org)
	// domain assignments were expired by the transfer.
	ExpiredInboxes int `json:"expired_inboxes"`
}

type TransferRemoved struct {
	UserID      uuid.UUID `json:"user_id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
}

type CreateTeamResult struct {
	Team            *Team              `json:"team"`
	FailedMembers   []BulkMemberFailed `json:"failed_members,omitempty"`
	FailedDomains   []BulkDomainFailed `json:"failed_domains,omitempty"`
	AssignedDomains int                `json:"assigned_domains"`
}

type BulkDomainFailed struct {
	DomainID string `json:"domain_id"`
	Reason   string `json:"reason"`
}
