package service

import (
	"context"
	"testing"

	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// Deleting, unassigning or transferring a domain removes or expires inboxes
// and assignments that account deletion updates (inbox creators and who
// assigned the domain are set to NULL, inboxes expired). Both take the
// per-user access locks first now.
func TestDomainChanges_NoDeadlockWithAccountDeletionIntegration(t *testing.T) {
	pool := svcTestPool(t)
	f := newDeletionFixture(t, pool)
	domainSvc := NewDomainService(pool, postgres.NewDomainRepo(pool), postgres.NewOrgRepo(pool),
		postgres.NewInboxRepo(pool), f.keys, nil, testCfg())
	assignSvc := NewDomainAssignmentService(pool, postgres.NewDomainAssignmentRepo(pool), postgres.NewDomainRepo(pool),
		postgres.NewOrgRepo(pool), postgres.NewTeamRepo(pool), postgres.NewInboxRepo(pool), f.keys, testDefaults())

	ops := map[string]func(ctx context.Context, fx inboxFixture) error{
		"delete domain": func(ctx context.Context, fx inboxFixture) error {
			return domainSvc.DeleteDomain(ctx, fx.org, fx.domainID)
		},
		"unassign domain": func(ctx context.Context, fx inboxFixture) error {
			_, err := assignSvc.Unassign(ctx, fx.org, fx.team, fx.domainID, true)
			return err
		},
		"transfer domain": func(ctx context.Context, fx inboxFixture) error {
			_, err := domainSvc.TransferDomain(ctx, fx.org, fx.domainID, seedOrg2(t, pool))
			return err
		},
	}
	seed := func() inboxFixture {
		fx := seedInboxFixture(t, pool)
		mustExec(t, pool, `UPDATE domain_assignments SET assigned_by = $1 WHERE id = $2`, fx.user, fx.assignment)
		other := newUser(t, pool)
		seedTeamMember(t, pool, fx.team, other, rbac.TeamLead)
		for j := 0; j < 3; j++ {
			seedInbox(t, pool, fx.assignment, fx.domainID, fx.user, fx.domainName)
			seedInbox(t, pool, fx.assignment, fx.domainID, other, fx.domainName)
		}
		return fx
	}
	for name, op := range ops {
		t.Run(name, func(t *testing.T) {
			raceRounds(t, 25, seed, op,
				func(ctx context.Context, fx inboxFixture) error { return f.svc.DeleteUser(ctx, fx.user) },
				func(t *testing.T, i int, fx inboxFixture) {
					if userExists(t, pool, fx.user) {
						t.Fatalf("round %d: account still exists", i)
					}
					if n := count(t, pool, `SELECT COUNT(*) FROM inboxes WHERE domain_id = $1 AND is_active AND expires_at > NOW()`, fx.domainID); n != 0 {
						t.Fatalf("round %d: %d inboxes still active", i, n)
					}
				})
		})
	}
}
