package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// errInboxOutsideKeyTeam is returned when an API key reaches for an inbox
// created on a domain assignment of a team other than the key's own. It keeps
// the "forbidden" prefix handlers already map to 403.
var errInboxOutsideKeyTeam = fmt.Errorf("forbidden: inbox is outside this API key's team")

// inboxTeamLookup resolves the team an inbox belongs to.
type inboxTeamLookup interface {
	TeamIDOf(ctx context.Context, inboxID uuid.UUID) (uuid.UUID, error)
}

// enforceAPIKeyInboxTeam is the team binding for API keys on the flat inbox,
// email and attachment routes. Those routes authorize by inbox ownership
// (created_by), and an API key resolves to its creator — so before this check
// a key issued for one team could read and manage the creator's inboxes on
// every other team too. Interactive sessions are unaffected. It returns
// errInboxOutsideKeyTeam when the inbox is not provably on the key's team,
// and an error wrapping rbac.ErrCheckFailed when the lookup failed.
func enforceAPIKeyInboxTeam(ctx context.Context, teams inboxTeamLookup, inboxID uuid.UUID) error {
	keyTeam, isKey := auth.APIKeyTeam(ctx)
	if !isKey {
		return nil
	}
	if teams == nil {
		return errInboxOutsideKeyTeam
	}
	teamID, err := teams.TeamIDOf(ctx, inboxID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return errInboxOutsideKeyTeam
		}
		// Fail closed, but as "could not check": a lookup that failed says
		// nothing about the inbox, and must not read as a final not found.
		return fmt.Errorf("%w: resolve the inbox's team: %w", rbac.ErrCheckFailed, err)
	}
	if teamID != keyTeam {
		return errInboxOutsideKeyTeam
	}
	return nil
}
