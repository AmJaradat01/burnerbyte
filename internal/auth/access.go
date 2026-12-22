package auth

import (
	"context"

	"github.com/google/uuid"
)

// AccessChange names whose access may just have been withdrawn, so that
// long-lived connections admitted earlier (the /ws/* sockets) re-validate now
// instead of at their next periodic check. Every non-nil field selects the
// connections it matches; All selects every connection.
//
// A change carries no verdict of its own: a connection it selects re-runs the
// same checks that admitted it and closes only if those now fail. Publishing
// one too many is therefore harmless, and one too few only delays the close
// to the next periodic check.
type AccessChange struct {
	// UserID: the account's sessions, password, deletion, system-admin flag,
	// or org/team memberships and roles changed.
	UserID uuid.UUID `json:"user_id,omitempty"`
	// Family: one sign-in (refresh-token family) was revoked.
	Family uuid.UUID `json:"family,omitempty"`
	// APIKeyID: the key was revoked, disabled, rotated or edited.
	APIKeyID uuid.UUID `json:"api_key_id,omitempty"`
	// InboxID: the inbox was deleted or expired.
	InboxID uuid.UUID `json:"inbox_id,omitempty"`
	// TeamID / OrgID: the team or organization (its memberships, domain
	// assignments, domains, archival or existence) changed.
	TeamID uuid.UUID `json:"team_id,omitempty"`
	OrgID  uuid.UUID `json:"org_id,omitempty"`
	// All: a change that may touch anyone, such as a role's permissions.
	All bool `json:"all,omitempty"`
}

// IsZero reports whether the change selects nothing.
func (c AccessChange) IsZero() bool {
	return !c.All && c.UserID == uuid.Nil && c.Family == uuid.Nil && c.APIKeyID == uuid.Nil &&
		c.InboxID == uuid.Nil && c.TeamID == uuid.Nil && c.OrgID == uuid.Nil
}

// AccessNotifier announces access changes to every API instance.
// *realtime.AccessPublisher satisfies it. Implementations must not block for
// long and must tolerate a nil-field change.
type AccessNotifier interface {
	AccessChanged(ctx context.Context, change AccessChange)
}
