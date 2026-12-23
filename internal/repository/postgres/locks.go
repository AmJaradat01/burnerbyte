package postgres

import (
	"context"
	"fmt"
	"hash/fnv"
	"slices"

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
	// member removal, and the deletes and transfers of orgs, teams and
	// domains, which cascade over the same rows). Each touches the same membership and
	// inbox rows, some in the opposite order; holding this per-user lock
	// first keeps them from deadlocking. Take it after the guard locks above
	// (owners, leads, admins) and before the inbox-quota user lock.
	//
	// It is striped: take it only through LockUsersAccess, never with
	// AdvisoryXactLock.
	LockUserAccess = "user-access"
)

// UserAccessBuckets is the number of LockUserAccess stripes. A user's
// access lock is the lock of their bucket (UserAccessBucket), so a
// transaction holds at most this many access locks however many users it
// covers. One advisory lock per user exhausted PostgreSQL's shared lock
// table (max_locks_per_transaction x max_connections, 6,400 slots at the
// defaults) when an org with tens of thousands of users was deleted, and
// failed that delete and unrelated transactions with SQLSTATE 53200.
//
// The cost of striping: two unrelated users whose ids fall in the same
// bucket share a lock, so two operations on them serialize, for as long as
// the shorter transaction holds it (milliseconds for member removal or
// account deletion). It never deadlocks: every path takes its buckets
// together, in ascending order, at the same point of the global lock order.
// An operation over a large scope (an org delete) holds most or all buckets
// until it commits, which briefly queues every other access-changing
// operation on the server behind it.
const UserAccessBuckets = 1024

// UserAccessBucket returns the LockUserAccess stripe of a user.
func UserAccessBucket(id uuid.UUID) int32 {
	h := fnv.New32a()
	_, _ = h.Write(id[:])
	return int32(h.Sum32() % UserAccessBuckets)
}

// UserAccessBucketsOf returns the distinct buckets of ids, ascending.
func UserAccessBucketsOf(ids []uuid.UUID) []int32 {
	seen := make(map[int32]struct{}, len(ids))
	out := make([]int32, 0, min(len(ids), UserAccessBuckets))
	for _, id := range ids {
		b := UserAccessBucket(id)
		if _, ok := seen[b]; ok {
			continue
		}
		seen[b] = struct{}{}
		out = append(out, b)
	}
	slices.Sort(out)
	return out
}

// LockUsersAccess takes LockUserAccess for every user in ids: the locks of
// their buckets, in ascending bucket order, in one statement. It returns
// the buckets it holds. Taking the same bucket again in one transaction is
// a no-op wait-wise (advisory locks are re-entrant per session), so callers
// may call it more than once, but a later call must not add a bucket lower
// than one already held unless the caller can show no other transaction
// waits in the other direction; lockScope instead restarts.
func LockUsersAccess(ctx context.Context, tx database.DBTX, ids ...uuid.UUID) ([]int32, error) {
	buckets := UserAccessBucketsOf(ids)
	if len(buckets) == 0 {
		return buckets, nil
	}
	// The ORDER BY sorts before the (volatile) lock calls run: PostgreSQL
	// evaluates volatile target-list functions after a sort.
	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('bb:' || $1 || ':bucket:' || b::text, 0))
		   FROM unnest($2::int[]) AS b ORDER BY b`, LockUserAccess, buckets); err != nil {
		return nil, fmt.Errorf("acquire %s lock: %w", LockUserAccess, err)
	}
	return buckets, nil
}

// AdvisoryXactLock takes a transaction-scoped advisory lock on (namespace, id).
// It must be called on a transaction; the lock is released at commit or
// rollback. Concurrent transactions locking the same key serialize, which is
// what makes "count, check limit, insert" and "count owners, demote" atomic.
func AdvisoryXactLock(ctx context.Context, tx database.DBTX, namespace string, id uuid.UUID) error {
	if namespace == LockUserAccess {
		return fmt.Errorf("%s is striped: use LockUsersAccess", LockUserAccess)
	}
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

// WaitForInboxCreates waits until no transaction holds LockInboxQuotaDomain
// for the named domain, i.e. until every inbox creation on it that was in
// flight has committed or rolled back. It takes the lock in shared mode for
// one statement and releases it at once, so it never blocks a creation that
// starts afterwards for longer than that statement. An unknown domain
// returns at once.
//
// smtpd uses it when Redis routes an address to an inbox whose row it
// cannot see: InboxService.CreateInbox writes the routing key before it
// commits, while holding this lock, so after the wait the row is either
// visible or never will be.
func WaitForInboxCreates(ctx context.Context, db database.DBTX, domainName string) error {
	if _, err := db.Exec(ctx,
		`SELECT pg_advisory_xact_lock_shared(hashtextextended('bb:' || $1 || ':' || d.id::text, 0))
		   FROM domains d WHERE d.domain_name = $2`, LockInboxQuotaDomain, domainName); err != nil {
		return fmt.Errorf("wait for inbox creates on %s: %w", domainName, err)
	}
	return nil
}
