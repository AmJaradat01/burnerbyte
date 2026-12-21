package service

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

type failingSessionRevoker struct{}

func (failingSessionRevoker) RevokeAllByUser(context.Context, uuid.UUID) error {
	return errors.New("redis down")
}
func (failingSessionRevoker) MarkRevoked(context.Context, uuid.UUID) {}

// A revocation failure is reported as such, not as success and not silently.
func TestIntegration_DeactivateUser_ReportsRevocationFailure(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newOrgSvcDB(pool)
	svc.SetMemberAccessDeps(postgres.NewInboxRepo(pool), newFakeRedisInbox(), failingSessionRevoker{}, failingSessionRevoker{})

	org := seedOrg2(t, pool)
	owner := newUser(t, pool)
	seedOrgMember(t, pool, org, owner, "owner")
	user := newUser(t, pool)
	seedOrgMember(t, pool, org, user, "member")

	res, err := svc.DeactivateUser(ctx, org, user)
	if err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	if res.SessionsRevoked || res.SessionsStatus != SessionsRevokeFailed {
		t.Fatalf("want a reported revocation failure, got %+v", res)
	}
}
