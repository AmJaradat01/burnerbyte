package service

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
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
// every other team too. Interactive sessions are unaffected.
func enforceAPIKeyInboxTeam(ctx context.Context, teams inboxTeamLookup, inboxID uuid.UUID) error {
	keyTeam, isKey := auth.APIKeyTeam(ctx)
	if !isKey {
		return nil
	}
	if teams == nil {
		return errInboxOutsideKeyTeam
	}
	teamID, err := teams.TeamIDOf(ctx, inboxID)
	if err != nil || teamID != keyTeam {
		// Fail closed: an inbox whose team cannot be established is not
		// provably inside the key's team.
		return errInboxOutsideKeyTeam
	}
	return nil
}
