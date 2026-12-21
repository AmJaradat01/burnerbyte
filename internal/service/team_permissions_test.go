package service

import (
	"context"
	"errors"
	"sync"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
)

// fakeTeamPerms stands in for *rbac.Checker. It grants every permission not
// listed in deny and mirrors the checker's API-key rules: a key acts only on
// its own team and only within its scopes.
type fakeTeamPerms struct {
	mu    sync.Mutex
	deny  map[string]bool
	calls []string
}

func allowAllPerms() *fakeTeamPerms { return &fakeTeamPerms{} }

func denyPerms(keys ...string) *fakeTeamPerms {
	f := &fakeTeamPerms{deny: map[string]bool{}}
	for _, k := range keys {
		f.deny[k] = true
	}
	return f
}

func (f *fakeTeamPerms) RequireTeamPermissionCtx(ctx context.Context, _, teamID uuid.UUID, key string) error {
	f.mu.Lock()
	f.calls = append(f.calls, key)
	f.mu.Unlock()
	uc := auth.GetUser(ctx)
	if uc == nil {
		return errors.New("unauthorized")
	}
	if uc.IsAPIKey() && (uc.APIKeyTeamID != teamID || !auth.HasScope(ctx, key)) {
		return errors.New("api key")
	}
	if f.deny[key] {
		return errors.New("insufficient team permissions")
	}
	return nil
}
