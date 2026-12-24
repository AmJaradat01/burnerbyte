package domain

import (
	"time"

	"github.com/google/uuid"
)

type Inbox struct {
	ID                 uuid.UUID `json:"id"`
	DomainAssignmentID uuid.UUID `json:"domain_assignment_id"`
	DomainID           uuid.UUID `json:"domain_id"`
	CreatedBy          uuid.UUID `json:"created_by"`
	Address            string    `json:"address"`
	FullAddress        string    `json:"full_address"`
	IsActive           bool      `json:"is_active"`
	ExpiresAt          time.Time `json:"expires_at"`
	CreatedAt          time.Time `json:"created_at"`
	OriginalTTL        *string   `json:"original_ttl,omitempty"`
	// Joined
	DomainName  string    `json:"domain_name,omitempty"`
	OrgID       uuid.UUID `json:"org_id,omitempty"`
	TeamID      uuid.UUID `json:"team_id,omitempty"`
	EmailCount  int       `json:"email_count"`
	UnreadCount int       `json:"unread_count"`
	// LastEmailAt is when the newest stored email arrived; nil when the
	// inbox holds none. Set by the inbox listings.
	LastEmailAt *time.Time `json:"last_email_at,omitempty"`
}

// Inbox list status filters.
const (
	InboxStatusActive   = "active"
	InboxStatusExpiring = "expiring"
	InboxStatusExpired  = "expired"
	InboxStatusAll      = "all"
)

// InboxExpiringSoon is how close to its expiry an active inbox counts as
// expiring soon (status "expiring"). The web app warns at the same mark.
const InboxExpiringSoon = 10 * time.Minute

// Inbox list sort orders. Ties are broken by id, so pages are stable.
const (
	InboxSortCreatedDesc  = "created_desc"
	InboxSortCreatedAsc   = "created_asc"
	InboxSortExpiresAsc   = "expires_asc"
	InboxSortExpiresDesc  = "expires_desc"
	InboxSortLastMailDesc = "last_email_desc"
	InboxSortLastMailAsc  = "last_email_asc"
)

// ValidInboxSort reports whether s is one of the inbox sort orders.
func ValidInboxSort(s string) bool {
	switch s {
	case InboxSortCreatedDesc, InboxSortCreatedAsc, InboxSortExpiresAsc,
		InboxSortExpiresDesc, InboxSortLastMailDesc, InboxSortLastMailAsc:
		return true
	}
	return false
}

// InboxFilter narrows and orders a user's inbox list. Status "" means
// active; Sort "" means newest created first.
type InboxFilter struct {
	Status string
	// Search is a literal, case-insensitive substring of the full address.
	Search    string
	DomainID  *uuid.UUID
	TeamID    *uuid.UUID
	HasUnread bool
	Sort      string
}

type CreateInboxInput struct {
	CustomAlias *string `json:"custom_alias,omitempty"`
	TTL         *string `json:"ttl,omitempty"`
}
