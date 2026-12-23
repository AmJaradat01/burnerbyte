package service

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// ── Shared DB fixtures for the authorization / tenancy integration tests ──

// fakeRedisInbox records address-key writes and deletes in memory.
type fakeRedisInbox struct {
	mu      sync.Mutex
	keys    map[string]string
	deleted []string
}

func newFakeRedisInbox() *fakeRedisInbox { return &fakeRedisInbox{keys: map[string]string{}} }

func (f *fakeRedisInbox) Set(_ context.Context, addr, id string, _ time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys[addr] = id
	return nil
}

func (f *fakeRedisInbox) Delete(_ context.Context, addr string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.keys, addr)
	f.deleted = append(f.deleted, addr)
	return nil
}

func (f *fakeRedisInbox) wasDeleted(addr string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.deleted {
		if a == addr {
			return true
		}
	}
	return false
}

func testDefaults() config.DefaultsConfig {
	return config.DefaultsConfig{
		DefaultInboxTTL:     10 * time.Minute,
		MaxInboxTTL:         24 * time.Hour,
		MaxInboxesPerDomain: 100,
		MaxDomains:          10,
		MaxTeams:            50,
		AttachmentsEnabled:  true,
	}
}

func testCfg() *config.Config {
	return &config.Config{Defaults: testDefaults()}
}

func seedOrgMember(t *testing.T, pool *pgxpool.Pool, orgID, userID uuid.UUID, role string) {
	t.Helper()
	mustExec(t, pool, `INSERT INTO org_memberships (id, user_id, org_id, role) VALUES ($1,$2,$3,$4)`,
		uuid.New(), userID, orgID, role)
}

func seedTeamMember(t *testing.T, pool *pgxpool.Pool, teamID, userID uuid.UUID, role string) {
	t.Helper()
	mustExec(t, pool, `INSERT INTO team_memberships (id, user_id, team_id, role) VALUES ($1,$2,$3,$4)`,
		uuid.New(), userID, teamID, role)
}

func newUser(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	return seedUser(t, pool, "u-"+uuid.New().String()[:12]+"@corp.com")
}

// seedDomain inserts a domain; verified sets both MX and TXT.
func seedDomain(t *testing.T, pool *pgxpool.Pool, orgID uuid.UUID, verified bool) (uuid.UUID, string) {
	t.Helper()
	id := uuid.New()
	name := "d-" + id.String()[:12] + ".example.com"
	mustExec(t, pool, `INSERT INTO domains (id, org_id, domain_name, mx_verified, txt_verified) VALUES ($1,$2,$3,$4,$4)`,
		id, orgID, name, verified)
	return id, name
}

func seedAssignment(t *testing.T, pool *pgxpool.Pool, teamID, domainID uuid.UUID, access string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	mustExec(t, pool, `INSERT INTO domain_assignments (id, team_id, domain_id, access_level, settings) VALUES ($1,$2,$3,$4,'{}'::jsonb)`,
		id, teamID, domainID, access)
	return id
}

// seedInbox inserts an active inbox and returns its id and full address.
func seedInbox(t *testing.T, pool *pgxpool.Pool, assignmentID, domainID, userID uuid.UUID, domainName string) (uuid.UUID, string) {
	t.Helper()
	id := uuid.New()
	local := "i" + id.String()[:10]
	full := local + "@" + domainName
	mustExec(t, pool,
		`INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at)
		 VALUES ($1,$2,$3,$4,$5,$6,TRUE,$7)`,
		id, assignmentID, domainID, userID, local, full, time.Now().Add(time.Hour))
	return id, full
}

func inboxActive(t *testing.T, pool *pgxpool.Pool, inboxID uuid.UUID) bool {
	t.Helper()
	var active bool
	if err := pool.QueryRow(context.Background(),
		`SELECT is_active AND expires_at > NOW() FROM inboxes WHERE id = $1`, inboxID).Scan(&active); err != nil {
		t.Fatalf("inbox state: %v", err)
	}
	return active
}

func newAssignmentSvcDB(pool *pgxpool.Pool, redis RedisInboxDeleter) *DomainAssignmentService {
	return NewDomainAssignmentService(pool, postgres.NewDomainAssignmentRepo(pool), postgres.NewDomainRepo(pool),
		postgres.NewOrgRepo(pool), postgres.NewTeamRepo(pool), postgres.NewInboxRepo(pool), redis, testDefaults())
}

// seedUserInBucket inserts a user whose id falls in the given
// LockUserAccess bucket.
func seedUserInBucket(t *testing.T, pool *pgxpool.Pool, bucket int32) uuid.UUID {
	t.Helper()
	for {
		id := uuid.New()
		if postgres.UserAccessBucket(id) != bucket {
			continue
		}
		mustExec(t, pool, `INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,$3,false)`,
			id, "b-"+id.String()[:12]+"@corp.com", "User "+id.String()[:8])
		return id
	}
}

// seedUserOutsideBuckets inserts a user whose LockUserAccess bucket is not
// one of taken.
func seedUserOutsideBuckets(t *testing.T, pool *pgxpool.Pool, taken []int32) uuid.UUID {
	t.Helper()
	for {
		id := uuid.New()
		if slices.Contains(taken, postgres.UserAccessBucket(id)) {
			continue
		}
		mustExec(t, pool, `INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,$3,false)`,
			id, "b-"+id.String()[:12]+"@corp.com", "User "+id.String()[:8])
		return id
	}
}
