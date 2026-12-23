package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
	"github.com/amjaradat01/burnerbyte/internal/worker"
)

func newDomainSvcDB(pool *pgxpool.Pool, redis RedisInboxDeleter, unverifiedTTL time.Duration) *DomainService {
	cfg := testCfg()
	cfg.Workers.UnverifiedDomainTTL = unverifiedTTL
	return NewDomainService(pool, postgres.NewDomainRepo(pool), postgres.NewOrgRepo(pool), postgres.NewInboxRepo(pool), redis, nil, cfg)
}

func seedNamedDomain(t *testing.T, pool *pgxpool.Pool, orgID uuid.UUID, name string, txtVerified bool, age time.Duration) uuid.UUID {
	t.Helper()
	id := uuid.New()
	mustExec(t, pool, `INSERT INTO domains (id, org_id, domain_name, mx_verified, txt_verified, created_at) VALUES ($1,$2,$3,$4,$4,$5)`,
		id, orgID, name, txtVerified, time.Now().Add(-age))
	return id
}

// An unverified, unused claim blocks a name only for the squatting window;
// verified or used names stay unique.
func TestIntegration_AddDomain_ReleasesStaleUnverifiedClaims(t *testing.T) {
	pool := svcTestPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	svc := newDomainSvcDB(pool, newFakeRedisInbox(), 7*24*time.Hour)
	squatter, owner := seedOrg2(t, pool), seedOrg2(t, pool)
	suffix := uuid.New().String()[:8] + ".example.com"

	// Fresh unverified claim: still blocks.
	seedNamedDomain(t, pool, squatter, "fresh-"+suffix, false, time.Hour)
	if _, err := svc.AddDomain(ctx, owner, domain.CreateDomainInput{DomainName: "fresh-" + suffix}); err == nil ||
		!strings.Contains(err.Error(), "already registered") {
		t.Fatalf("fresh claim: %v", err)
	}

	// Stale unverified, unused claim: released to the new org.
	staleID := seedNamedDomain(t, pool, squatter, "stale-"+suffix, false, 8*24*time.Hour)
	d, err := svc.AddDomain(ctx, owner, domain.CreateDomainInput{DomainName: "stale-" + suffix})
	if err != nil {
		t.Fatalf("stale claim not released: %v", err)
	}
	if d.OrgID != owner || count(t, pool, `SELECT COUNT(*) FROM domains WHERE id=$1`, staleID) != 0 {
		t.Fatal("stale claim not replaced")
	}

	// Stale but verified: stays.
	seedNamedDomain(t, pool, squatter, "verified-"+suffix, true, 30*24*time.Hour)
	if _, err := svc.AddDomain(ctx, owner, domain.CreateDomainInput{DomainName: "verified-" + suffix}); err == nil {
		t.Fatal("verified domain taken over")
	}

	// Stale, unverified but in use (assigned): stays.
	usedID := seedNamedDomain(t, pool, squatter, "used-"+suffix, false, 30*24*time.Hour)
	seedAssignment(t, pool, seedTeam(t, pool, squatter, false), usedID, "full")
	if _, err := svc.AddDomain(ctx, owner, domain.CreateDomainInput{DomainName: "used-" + suffix}); err == nil {
		t.Fatal("assigned domain taken over")
	}

	// Window 0 disables release.
	seedNamedDomain(t, pool, squatter, "never-"+suffix, false, 365*24*time.Hour)
	if _, err := newDomainSvcDB(pool, newFakeRedisInbox(), 0).AddDomain(ctx, owner, domain.CreateDomainInput{DomainName: "never-" + suffix}); err == nil {
		t.Fatal("release happened with the window disabled")
	}
}

// The retention worker releases stale claims and purges old audit and
// webhook delivery logs.
func TestIntegration_RetentionJob(t *testing.T) {
	pool := svcTestPool(t)
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()
	org := seedOrg2(t, pool)
	suffix := uuid.New().String()[:8] + ".example.com"
	stale := seedNamedDomain(t, pool, org, "r-stale-"+suffix, false, 10*24*time.Hour)
	fresh := seedNamedDomain(t, pool, org, "r-fresh-"+suffix, false, time.Hour)

	oldAudit, newAudit := uuid.New(), uuid.New()
	for id, age := range map[uuid.UUID]time.Duration{oldAudit: 400 * 24 * time.Hour, newAudit: time.Hour} {
		mustExec(t, pool, `INSERT INTO audit_logs (id, org_id, action, resource_type, resource_id, created_at) VALUES ($1,$2,'x','x',$1,$3)`,
			id, org, time.Now().Add(-age))
	}

	job := worker.RetentionJob(postgres.NewAuditRepo(pool), postgres.NewWebhookRepo(pool), postgres.NewDomainRepo(pool), nil,
		func() worker.RetentionSettings {
			return worker.RetentionSettings{AuditLogs: 365 * 24 * time.Hour, WebhookDeliveries: 30 * 24 * time.Hour, UnverifiedDomains: 7 * 24 * time.Hour}
		})
	if err := job(ctx); err != nil {
		t.Fatalf("retention job: %v", err)
	}
	if count(t, pool, `SELECT COUNT(*) FROM domains WHERE id=$1`, stale) != 0 || count(t, pool, `SELECT COUNT(*) FROM domains WHERE id=$1`, fresh) != 1 {
		t.Fatal("domain release wrong")
	}
	if count(t, pool, `SELECT COUNT(*) FROM audit_logs WHERE id=$1`, oldAudit) != 0 || count(t, pool, `SELECT COUNT(*) FROM audit_logs WHERE id=$1`, newAudit) != 1 {
		t.Fatal("audit purge wrong")
	}
}

// TransferDomain expires the domain's inboxes (dropping Redis keys) before
// removing assignments, and moves the domain, in one transaction.
func TestIntegration_TransferDomain_ExpiresInboxes(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	redis := newFakeRedisInbox()
	svc := newDomainSvcDB(pool, redis, 0)
	src, dst := seedOrg2(t, pool), seedOrg2(t, pool)
	team := seedTeam(t, pool, src, false)
	dom, name := seedDomain(t, pool, src, true)
	asg := seedAssignment(t, pool, team, dom, "full")
	_, addr := seedInbox(t, pool, asg, dom, newUser(t, pool), name)

	res, err := svc.TransferDomain(ctx, src, dom, dst)
	if err != nil {
		t.Fatalf("transfer: %v", err)
	}
	if res.DeactivatedInboxesCount != 1 || res.RemovedAssignmentsCount != 1 || !redis.wasDeleted(addr) {
		t.Fatalf("result %+v, redis deleted=%v", res, redis.wasDeleted(addr))
	}
	if res.Domain.OrgID != dst {
		t.Fatal("domain not moved")
	}
	if _, err := svc.TransferDomain(ctx, src, dom, dst); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("transfer from old org: %v", err)
	}
}
