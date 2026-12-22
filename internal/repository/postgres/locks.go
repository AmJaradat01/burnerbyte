package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/database"
)

// Lock namespaces for transaction-scoped advisory locks. Each guards a
// count-then-write invariant that a plain read cannot protect against
// concurrent requests.
const (
	LockInboxQuotaDomain = "inbox-quota:domain" // per-domain/per-team inbox limits
	LockInboxQuotaUser   = "inbox-quota:user"   // per-user active inbox cap
	LockOrgOwners        = "org-owners"         // last-owner protection
	LockTeamLeads        = "team-leads"         // last-lead protection
	LockOrgTeams         = "org-teams"          // per-org team limit
	LockOrgDomains       = "org-domains"        // per-org domain limit
	LockDomainName       = "domain-name"        // claiming a domain name
	LockDemoInboxes      = "demo-inboxes"       // demo inbox cap + eviction
	LockSystemAdmins     = "system-admins"      // last-system-admin protection
	// LockUserAccess serializes the changes that remove a user's memberships
	// and expire their inboxes (account deletion, org deactivation, team
	// member removal and transfer, team deletion). Each touches the same membership and
	// inbox rows, some in the opposite order; holding this per-user lock
	// first keeps them from deadlocking. Take it after the guard locks above
	// (owners, leads, admins) and before the inbox-quota user lock.
	LockUserAccess = "user-access"
)

// AdvisoryXactLock takes a transaction-scoped advisory lock on (namespace, id).
// It must be called on a transaction; the lock is released at commit or
// rollback. Concurrent transactions locking the same key serialize, which is
// what makes "count, check limit, insert" and "count owners, demote" atomic.
func AdvisoryXactLock(ctx context.Context, tx database.DBTX, namespace string, id uuid.UUID) error {
	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "bb:"+namespace+":"+id.String()); err != nil {
		return fmt.Errorf("acquire %s lock: %w", namespace, err)
	}
	return nil
}

// AdvisoryXactLockKey is AdvisoryXactLock for a string key (e.g. a domain
// name) rather than a UUID.
func AdvisoryXactLockKey(ctx context.Context, tx database.DBTX, namespace, key string) error {
	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "bb:"+namespace+":"+key); err != nil {
		return fmt.Errorf("acquire %s lock: %w", namespace, err)
	}
	return nil
}
