package service

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
)

// TeamPermissionChecker resolves whether the caller in ctx holds a team
// permission. *rbac.Checker satisfies it through RequireTeamPermissionCtx: the
// org-role fallback, then the team role, both read through the RBAC
// permission cache. For an API key it also applies the key's team binding and
// scopes, intersected with the creator's current permissions.
type TeamPermissionChecker interface {
	RequireTeamPermissionCtx(ctx context.Context, orgID, teamID uuid.UUID, permissionKey string) error
}

// ErrTeamPermission is returned when the caller can reach an inbox (they
// created it and are on its team) but their team role does not hold the
// permission the operation needs. The "forbidden" prefix maps to 403; the
// inbox stream matches it with errors.Is to close with 4403.
var ErrTeamPermission = errors.New("forbidden: your team role does not allow this action")

// Team permission keys used by the flat inbox, email and attachment routes.
const (
	permInboxesCreate = "team.inboxes.create"
	permInboxesView   = "team.inboxes.view"
	permInboxesManage = "team.inboxes.manage"
	permEmailsView    = "team.emails.view"
	permEmailsManage  = "team.emails.manage"
	permAPIKeysManage = "team.apikeys.manage"
)

// PermInboxesView, PermEmailsView and PermEmailsManage are exported for the
// handlers that authorize outside a service (the inbox WebSocket).
const (
	PermInboxesView  = permInboxesView
	PermEmailsView   = permEmailsView
	PermEmailsManage = permEmailsManage
)

// requireTeamPermission runs the check for the caller in ctx, who must be the
// user the operation acts for. It fails closed when no checker is configured:
// every production constructor path wires one (cmd/api), and a service built
// without one refuses the operation rather than silently granting what a
// custom team role withholds. It also fails closed when ctx carries no caller,
// or a caller other than userID, so the check can never be evaluated against
// one identity while the operation runs as another. An error wrapping
// rbac.ErrCheckFailed (a lookup failed) is returned as it is.
func requireTeamPermission(ctx context.Context, perms TeamPermissionChecker, userID, orgID, teamID uuid.UUID, key string) error {
	if perms == nil {
		return ErrTeamPermission
	}
	if uc := auth.GetUser(ctx); uc == nil || uc.UserID != userID {
		return ErrTeamPermission
	}
	if err := perms.RequireTeamPermissionCtx(ctx, orgID, teamID, key); err != nil {
		// A check that could not be completed is not a denial: pass it on
		// unchanged, so the HTTP layer answers 500 and a live stream retries
		// instead of closing for good.
		if errors.Is(err, rbac.ErrCheckFailed) {
			return err
		}
		return ErrTeamPermission
	}
	return nil
}

// teamPermitted is requireTeamPermission for filters: false for a denial,
// an error (matching rbac.ErrCheckFailed) only when the check could not be
// completed, which the caller must not read as a denial.
func teamPermitted(ctx context.Context, perms TeamPermissionChecker, userID, orgID, teamID uuid.UUID, key string) (bool, error) {
	err := requireTeamPermission(ctx, perms, userID, orgID, teamID, key)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, rbac.ErrCheckFailed):
		return false, err
	default:
		return false, nil
	}
}
