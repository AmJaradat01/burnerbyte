package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// bulkFixture is a user who belongs to two teams of one org: in team A they
// hold the built-in member role (inboxes and emails manage), in team B a
// custom role that may only view. Each team has its own domain. Another
// member of team A owns an inbox there too.
type bulkFixture struct {
	org, teamA, teamB             uuid.UUID
	domainA, domainB              uuid.UUID
	nameA, nameB                  string
	assignA, assignB              uuid.UUID
	user, other                   uuid.UUID
	inboxSvc                      *InboxService
	emailSvc                      *EmailService
	redis                         *fakeRedisInbox
	changes                       *recordingChanges
	assignSvc                     *DomainAssignmentService
	viewOnlyRole                  string
	inboxA, inboxB, inboxOther    uuid.UUID
	addrA, addrB, addrOther       string
	emailsA, emailsB, emailsOther []uuid.UUID
}

type recordingChanges struct {
	mu     sync.Mutex
	events []realtime.Message
	inbox  []uuid.UUID
}

func (r *recordingChanges) PublishInboxChange(_ context.Context, inboxID uuid.UUID, msg realtime.Message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, msg)
	r.inbox = append(r.inbox, inboxID)
}

func seedEmails(t *testing.T, pool *pgxpool.Pool, inboxID uuid.UUID, n int) []uuid.UUID {
	t.Helper()
	var out []uuid.UUID
	for i := range n {
		id := uuid.New()
		mustExec(t, pool, `INSERT INTO emails (id, inbox_id, from_address, to_address, subject, body_text, expires_at, received_at)
		                    VALUES ($1,$2,$3,'x@y.z',$4,'body',$5,$6)`,
			id, inboxID, fmt.Sprintf("sender%d@example.com", i), fmt.Sprintf("Subject %d", i),
			time.Now().Add(time.Hour), time.Now().Add(-time.Duration(i)*time.Minute))
		out = append(out, id)
	}
	return out
}

func newBulkFixture(t *testing.T, pool *pgxpool.Pool) *bulkFixture {
	t.Helper()
	f := &bulkFixture{redis: newFakeRedisInbox(), changes: &recordingChanges{}}
	f.viewOnlyRole = seedCustomTeamRole(t, pool, "team.inboxes.view", "team.emails.view")
	f.org = seedOrg2(t, pool)
	f.teamA = seedTeam(t, pool, f.org, false)
	f.teamB = seedTeam(t, pool, f.org, false)
	f.domainA, f.nameA = seedDomain(t, pool, f.org, true)
	f.domainB, f.nameB = seedDomain(t, pool, f.org, true)
	f.assignA = seedAssignment(t, pool, f.teamA, f.domainA, "full")
	f.assignB = seedAssignment(t, pool, f.teamB, f.domainB, "full")
	f.user = newUser(t, pool)
	f.other = newUser(t, pool)
	seedOrgMember(t, pool, f.org, f.user, "member")
	seedOrgMember(t, pool, f.org, f.other, "member")
	seedTeamMember(t, pool, f.teamA, f.user, "member")
	seedTeamMember(t, pool, f.teamB, f.user, f.viewOnlyRole)
	seedTeamMember(t, pool, f.teamA, f.other, "member")

	f.inboxSvc = newInboxSvcDB(pool, f.redis, testCfg())
	checker, _ := dbChecker(pool)
	f.emailSvc = NewEmailService(postgres.NewEmailRepo(pool), postgres.NewInboxRepo(pool), nil, nil)
	f.emailSvc.SetTeamPermissionChecker(checker)
	f.emailSvc.SetChangePublisher(f.changes)
	f.assignSvc = newAssignmentSvcDB(pool, f.redis)

	f.inboxA, f.addrA = seedInbox(t, pool, f.assignA, f.domainA, f.user, f.nameA)
	f.inboxB, f.addrB = seedInbox(t, pool, f.assignB, f.domainB, f.user, f.nameB)
	f.inboxOther, f.addrOther = seedInbox(t, pool, f.assignA, f.domainA, f.other, f.nameA)
	for _, a := range []string{f.addrA, f.addrB, f.addrOther} {
		f.redis.keys[a] = "x"
	}
	f.emailsA = seedEmails(t, pool, f.inboxA, 3)
	f.emailsB = seedEmails(t, pool, f.inboxB, 2)
	f.emailsOther = seedEmails(t, pool, f.inboxOther, 1)
	return f
}

func statusOf(res domain.BulkResult) map[uuid.UUID]string {
	out := map[uuid.UUID]string{}
	for _, r := range res.Results {
		out[r.ID] = r.Status
	}
	return out
}

func emailExists(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) (exists, read bool) {
	t.Helper()
	err := pool.QueryRow(context.Background(), `SELECT is_read FROM emails WHERE id = $1`, id).Scan(&read)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return true, read
}

func inboxExists(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) bool {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM inboxes WHERE id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// One request mixing emails the caller may manage, emails in a team where
// their role only views, someone else's email and an unknown id reports each
// on its own and changes only the permitted ones.
func TestIntegration_BulkEmails_MixedPermissions(t *testing.T) {
	pool := svcTestPool(t)
	f := newBulkFixture(t, pool)
	ctx := asUser(f.user)
	unknown := uuid.New()
	ids := []uuid.UUID{f.emailsA[0], f.emailsB[0], f.emailsOther[0], unknown, f.emailsA[1], f.emailsA[0]}

	out, err := f.emailSvc.Bulk(ctx, f.user, domain.EmailBulkMarkRead, ids)
	if err != nil {
		t.Fatal(err)
	}
	st := statusOf(out.Result)
	want := map[uuid.UUID]string{
		f.emailsA[0]: domain.BulkOK, f.emailsA[1]: domain.BulkOK,
		f.emailsB[0]:     domain.BulkForbidden,
		f.emailsOther[0]: domain.BulkNotFound, unknown: domain.BulkNotFound,
	}
	for id, s := range want {
		if st[id] != s {
			t.Errorf("mark_read %s: %s, want %s", id, st[id], s)
		}
	}
	if len(out.Result.Results) != 5 || out.Result.OK != 2 || out.Result.Forbidden != 1 || out.Result.NotFound != 2 {
		t.Fatalf("counts: %+v", out.Result)
	}
	// Request order is kept and repeats are dropped.
	if out.Result.Results[0].ID != f.emailsA[0] || out.Result.Results[4].ID != f.emailsA[1] {
		t.Fatalf("order: %+v", out.Result.Results)
	}
	if _, read := emailExists(t, pool, f.emailsA[0]); !read {
		t.Fatal("permitted email not marked read")
	}
	if _, read := emailExists(t, pool, f.emailsB[0]); read {
		t.Fatal("forbidden email was marked read")
	}
	if _, read := emailExists(t, pool, f.emailsOther[0]); read {
		t.Fatal("another user's email was marked read")
	}
	if len(f.changes.events) != 1 || f.changes.inbox[0] != f.inboxA || f.changes.events[0].Type != realtime.EmailsChangedType {
		t.Fatalf("change events: %+v", f.changes.events)
	}

	out, err = f.emailSvc.Bulk(ctx, f.user, domain.EmailBulkMarkUnread, []uuid.UUID{f.emailsA[0]})
	if err != nil || out.Result.OK != 1 {
		t.Fatalf("mark_unread: %+v %v", out, err)
	}
	if _, read := emailExists(t, pool, f.emailsA[0]); read {
		t.Fatal("email still read")
	}

	out, err = f.emailSvc.Bulk(ctx, f.user, domain.EmailBulkDelete, ids)
	if err != nil {
		t.Fatal(err)
	}
	st = statusOf(out.Result)
	for id, s := range want {
		if st[id] != s {
			t.Errorf("delete %s: %s, want %s", id, st[id], s)
		}
	}
	for _, id := range []uuid.UUID{f.emailsA[0], f.emailsA[1]} {
		if ok, _ := emailExists(t, pool, id); ok {
			t.Errorf("email %s not deleted", id)
		}
	}
	for _, id := range []uuid.UUID{f.emailsA[2], f.emailsB[0], f.emailsOther[0]} {
		if ok, _ := emailExists(t, pool, id); !ok {
			t.Errorf("email %s deleted", id)
		}
	}
	if len(out.Applied) != 1 || out.Applied[0].Inbox.ID != f.inboxA || len(out.Applied[0].Emails) != 2 {
		t.Fatalf("applied: %+v", out.Applied)
	}
	// Deleting the same ids again: they are gone now.
	out, _ = f.emailSvc.Bulk(ctx, f.user, domain.EmailBulkDelete, []uuid.UUID{f.emailsA[0], f.emailsA[1]})
	if out.Result.NotFound != 2 {
		t.Fatalf("second delete: %+v", out.Result)
	}
}

// The request size is bounded: more than 100 distinct ids is refused before
// anything is read or changed; repeats do not count; an unknown action or an
// empty list is refused.
func TestIntegration_BulkEmails_Limits(t *testing.T) {
	pool := svcTestPool(t)
	f := newBulkFixture(t, pool)
	ctx := asUser(f.user)

	ids := []uuid.UUID{f.emailsA[0]}
	for range domain.MaxBulkIDs {
		ids = append(ids, uuid.New())
	}
	if _, err := f.emailSvc.Bulk(ctx, f.user, domain.EmailBulkDelete, ids); err == nil || !strings.Contains(err.Error(), "at most 100") {
		t.Fatalf("101 ids: %v", err)
	}
	if ok, _ := emailExists(t, pool, f.emailsA[0]); !ok {
		t.Fatal("an over-limit request deleted an email")
	}
	// Exactly 100 distinct ids, with repeats, is accepted.
	exact := append([]uuid.UUID{}, ids[:domain.MaxBulkIDs]...)
	exact = append(exact, ids[:50]...)
	out, err := f.emailSvc.Bulk(ctx, f.user, domain.EmailBulkMarkRead, exact)
	if err != nil || len(out.Result.Results) != domain.MaxBulkIDs || out.Result.OK != 1 || out.Result.NotFound != 99 {
		t.Fatalf("100 ids: %+v %v", out, err)
	}
	if _, err := f.emailSvc.Bulk(ctx, f.user, "archive", []uuid.UUID{f.emailsA[0]}); err == nil {
		t.Fatal("unknown action accepted")
	}
	if _, err := f.emailSvc.Bulk(ctx, f.user, domain.EmailBulkDelete, nil); err == nil {
		t.Fatal("empty list accepted")
	}
	if _, _, err := f.inboxSvc.BulkDelete(ctx, f.user, ids); err == nil {
		t.Fatal("inbox bulk delete accepted 101 ids")
	}
	if !inboxExists(t, pool, f.inboxA) {
		t.Fatal("an over-limit inbox request deleted an inbox")
	}
}

// Bulk inbox delete reports each inbox on its own, deletes only what the
// caller may manage, drops the routing keys of what it deleted and nothing
// else.
func TestIntegration_BulkInboxDelete_MixedPermissions(t *testing.T) {
	pool := svcTestPool(t)
	f := newBulkFixture(t, pool)
	ctx := asUser(f.user)
	second, addr2 := seedInbox(t, pool, f.assignA, f.domainA, f.user, f.nameA)
	f.redis.keys[addr2] = "x"
	unknown := uuid.New()

	res, deleted, err := f.inboxSvc.BulkDelete(ctx, f.user, []uuid.UUID{f.inboxA, f.inboxB, f.inboxOther, unknown, second})
	if err != nil {
		t.Fatal(err)
	}
	st := statusOf(res)
	want := map[uuid.UUID]string{f.inboxA: domain.BulkOK, second: domain.BulkOK, f.inboxB: domain.BulkForbidden,
		f.inboxOther: domain.BulkNotFound, unknown: domain.BulkNotFound}
	for id, s := range want {
		if st[id] != s {
			t.Errorf("%s: %s, want %s", id, st[id], s)
		}
	}
	if len(deleted) != 2 || deleted[0].EmailCount+deleted[1].EmailCount != 3 {
		t.Fatalf("deleted: %+v", deleted)
	}
	for _, id := range []uuid.UUID{f.inboxA, second} {
		if inboxExists(t, pool, id) {
			t.Errorf("inbox %s not deleted", id)
		}
	}
	for _, id := range []uuid.UUID{f.inboxB, f.inboxOther} {
		if !inboxExists(t, pool, id) {
			t.Errorf("inbox %s deleted", id)
		}
	}
	// The emails went with the inbox.
	if ok, _ := emailExists(t, pool, f.emailsA[0]); ok {
		t.Fatal("emails of a deleted inbox remain")
	}
	if !f.redis.wasDeleted(f.addrA) || !f.redis.wasDeleted(addr2) || f.redis.wasDeleted(f.addrB) || f.redis.wasDeleted(f.addrOther) {
		t.Fatalf("routing keys dropped: %v", f.redis.deleted)
	}
}

// A member removed from the team after the inbox was authorized but before
// the bulk delete locked it no longer reaches it: the delete re-checks
// reachability under the caller's access lock and reports it not found.
func TestIntegration_BulkInboxDelete_RechecksUnderLock(t *testing.T) {
	pool := svcTestPool(t)
	f := newBulkFixture(t, pool)
	ctx := asUser(f.user)
	// Another transaction holds the caller's access lock, as a member
	// removal does. The bulk delete authorizes (the membership is still
	// there) and then waits for that lock; the removal commits meanwhile.
	holder, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := postgres.LockUsersAccess(context.Background(), holder, f.user); err != nil {
		t.Fatal(err)
	}
	type result struct {
		res domain.BulkResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, _, err := f.inboxSvc.BulkDelete(ctx, f.user, []uuid.UUID{f.inboxA})
		done <- result{res, err}
	}()
	// The bulk delete authorizes, then blocks on the held access lock.
	time.Sleep(300 * time.Millisecond)
	select {
	case r := <-done:
		t.Fatalf("bulk delete did not wait for the access lock: %+v", r)
	default:
	}
	if _, err := holder.Exec(context.Background(), `DELETE FROM team_memberships WHERE team_id = $1 AND user_id = $2`, f.teamA, f.user); err != nil {
		t.Fatal(err)
	}
	if err := holder.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	if st := statusOf(r.res); st[f.inboxA] != domain.BulkNotFound {
		t.Fatalf("status %s, want not_found", st[f.inboxA])
	}
	if !inboxExists(t, pool, f.inboxA) {
		t.Fatal("inbox of a removed member was deleted")
	}
}

// Bulk and single deletes of the same inboxes running at once neither
// deadlock nor fail: every inbox ends up deleted exactly once, and the bulk
// report says not_found for those a single delete got to first.
func TestIntegration_BulkInboxDelete_ConcurrentWithSingleDeletes(t *testing.T) {
	pool := svcTestPool(t)
	f := newBulkFixture(t, pool)
	ctx := asUser(f.user)
	var ids []uuid.UUID
	for range 30 {
		id, addr := seedInbox(t, pool, f.assignA, f.domainA, f.user, f.nameA)
		f.redis.keys[addr] = "x"
		seedEmails(t, pool, id, 2)
		ids = append(ids, id)
	}

	for round := range 3 {
		var wg sync.WaitGroup
		singleOK := make([]bool, len(ids))
		var bulkRes domain.BulkResult
		var bulkErr error
		start := make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			bulkRes, _, bulkErr = f.inboxSvc.BulkDelete(ctx, f.user, ids)
		}()
		for i, id := range ids {
			if i%2 != round%2 {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, err := f.inboxSvc.DeleteInbox(ctx, id, f.user)
				singleOK[i] = err == nil
				if err != nil && !errors.Is(err, postgres.ErrNotFound) {
					t.Errorf("single delete: %v", err)
				}
			}()
		}
		close(start)
		waitTimeout(t, &wg, 30*time.Second)
		if bulkErr != nil {
			t.Fatalf("round %d bulk: %v", round, bulkErr)
		}
		st := statusOf(bulkRes)
		for i, id := range ids {
			if inboxExists(t, pool, id) {
				t.Fatalf("round %d: inbox %s survived", round, id)
			}
			if st[id] != domain.BulkOK && st[id] != domain.BulkNotFound {
				t.Fatalf("round %d: status %s", round, st[id])
			}
			if st[id] == domain.BulkNotFound && !singleOK[i] {
				t.Fatalf("round %d: inbox %s reported not found by both", round, id)
			}
		}
		if bulkRes.OK+bulkRes.NotFound != len(ids) {
			t.Fatalf("round %d: %+v", round, bulkRes)
		}
		// Re-seed for the next round.
		ids = ids[:0]
		for range 30 {
			id, _ := seedInbox(t, pool, f.assignA, f.domainA, f.user, f.nameA)
			ids = append(ids, id)
		}
	}
}

// While a bulk delete holds the inbox rows, a single delete of one of them
// waits for it to commit and then finds the inbox gone.
func TestIntegration_BulkInboxDelete_SingleDeleteWaitsForLocks(t *testing.T) {
	pool := svcTestPool(t)
	f := newBulkFixture(t, pool)
	ctx := asUser(f.user)
	singleDone := make(chan error, 1)
	bulkDeleteAfterLockHook = func(context.Context, pgx.Tx) {
		bulkDeleteAfterLockHook = nil
		go func() {
			_, err := f.inboxSvc.DeleteInbox(ctx, f.inboxA, f.user)
			singleDone <- err
		}()
		select {
		case err := <-singleDone:
			t.Errorf("single delete finished while the bulk delete held the row: %v", err)
		case <-time.After(300 * time.Millisecond):
		}
	}
	t.Cleanup(func() { bulkDeleteAfterLockHook = nil })
	res, _, err := f.inboxSvc.BulkDelete(ctx, f.user, []uuid.UUID{f.inboxA})
	if err != nil || res.OK != 1 {
		t.Fatalf("bulk: %+v %v", res, err)
	}
	// The single delete either saw the inbox gone at its access check (not
	// found) or deleted nothing after waiting; the inbox is gone either way.
	if err := <-singleDone; err != nil && !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("single delete: %v", err)
	}
	if inboxExists(t, pool, f.inboxA) {
		t.Fatal("inbox survived")
	}
}

func waitTimeout(t *testing.T, wg *sync.WaitGroup, d time.Duration) {
	t.Helper()
	c := make(chan struct{})
	go func() { wg.Wait(); close(c) }()
	select {
	case <-c:
	case <-time.After(d):
		t.Fatal("timed out: possible deadlock")
	}
}

// Bulk extend applies each inbox's own rules and reports refusals per inbox.
func TestIntegration_BulkInboxExtend(t *testing.T) {
	pool := svcTestPool(t)
	f := newBulkFixture(t, pool)
	ctx := asUser(f.user)
	expired, _ := seedInbox(t, pool, f.assignA, f.domainA, f.user, f.nameA)
	mustExec(t, pool, `UPDATE inboxes SET is_active = FALSE WHERE id = $1`, expired)

	res, extended, err := f.inboxSvc.BulkExtend(ctx, f.user, []uuid.UUID{f.inboxA, expired, f.inboxB, f.inboxOther}, "30m")
	if err != nil {
		t.Fatal(err)
	}
	st := statusOf(res)
	if st[f.inboxA] != domain.BulkOK || st[expired] != domain.BulkFailed || st[f.inboxB] != domain.BulkForbidden || st[f.inboxOther] != domain.BulkNotFound {
		t.Fatalf("statuses: %+v", res.Results)
	}
	if len(extended) != 1 || time.Until(extended[0].ExpiresAt) < 29*time.Minute {
		t.Fatalf("extended: %+v", extended)
	}
	for _, r := range res.Results {
		if r.ID == expired && !strings.Contains(r.Error, "expired") {
			t.Fatalf("expired reason: %q", r.Error)
		}
	}
	// Beyond the maximum TTL (24h in the test defaults) is refused per inbox.
	res, _, err = f.inboxSvc.BulkExtend(ctx, f.user, []uuid.UUID{f.inboxA}, "100h")
	if err != nil || res.Failed != 1 || !strings.Contains(res.Results[0].Error, "max TTL") {
		t.Fatalf("over max: %+v %v", res, err)
	}
	if _, _, err := f.inboxSvc.BulkExtend(ctx, f.user, []uuid.UUID{f.inboxA}, "soon"); err == nil {
		t.Fatal("invalid duration accepted")
	}
}

// Marking whole inboxes read needs team.emails.manage on each.
func TestIntegration_BulkMarkInboxesRead(t *testing.T) {
	pool := svcTestPool(t)
	f := newBulkFixture(t, pool)
	ctx := asUser(f.user)
	res, marked, err := f.emailSvc.MarkInboxesRead(ctx, f.user, []uuid.UUID{f.inboxA, f.inboxB, f.inboxOther})
	if err != nil {
		t.Fatal(err)
	}
	st := statusOf(res)
	if st[f.inboxA] != domain.BulkOK || st[f.inboxB] != domain.BulkForbidden || st[f.inboxOther] != domain.BulkNotFound {
		t.Fatalf("statuses: %+v", res.Results)
	}
	if len(marked) != 1 || marked[0].Marked != 3 {
		t.Fatalf("marked: %+v", marked)
	}
	if _, read := emailExists(t, pool, f.emailsB[0]); read {
		t.Fatal("forbidden inbox was marked read")
	}
}

// Bulk assign and unassign go through the single paths for each domain.
func TestIntegration_BulkDomainAssignment(t *testing.T) {
	pool := svcTestPool(t)
	sweeplock.Shared(t, pool)
	f := newBulkFixture(t, pool)
	ctx := context.Background()
	unverified, _ := seedDomain(t, pool, f.org, false)
	otherOrg := seedOrg2(t, pool)
	foreign, _ := seedDomain(t, pool, otherOrg, true)
	fresh, _ := seedDomain(t, pool, f.org, true)

	out, err := f.assignSvc.BulkAssign(ctx, f.org, f.teamB, []uuid.UUID{f.domainA, fresh, unverified, foreign, f.domainB}, "", f.user)
	if err != nil {
		t.Fatal(err)
	}
	st := statusOf(out.Result)
	if st[f.domainA] != domain.BulkOK || st[fresh] != domain.BulkOK || st[unverified] != domain.BulkFailed ||
		st[foreign] != domain.BulkNotFound || st[f.domainB] != domain.BulkFailed {
		t.Fatalf("assign: %+v", out.Result.Results)
	}
	if len(out.Assigned) != 2 || out.Assigned[0].AccessLevel != "full" {
		t.Fatalf("assigned: %+v", out.Assigned)
	}
	if _, err := f.assignSvc.BulkAssign(ctx, f.org, uuid.New(), []uuid.UUID{fresh}, "full", f.user); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("unknown team: %v", err)
	}
	if _, err := f.assignSvc.BulkAssign(ctx, f.org, f.teamB, []uuid.UUID{fresh}, "owner", f.user); err == nil {
		t.Fatal("invalid access level accepted")
	}

	// teamB's own domain has an active inbox: skipped without force.
	un, err := f.assignSvc.BulkUnassign(ctx, f.org, f.teamB, []uuid.UUID{f.domainA, f.domainB, unverified}, false)
	if err != nil {
		t.Fatal(err)
	}
	st = statusOf(un.Result)
	if st[f.domainA] != domain.BulkOK || st[f.domainB] != domain.BulkFailed || st[unverified] != domain.BulkNotFound {
		t.Fatalf("unassign: %+v", un.Result.Results)
	}
	if !inboxActive(t, pool, f.inboxB) {
		t.Fatal("inbox expired without force")
	}
	un, err = f.assignSvc.BulkUnassign(ctx, f.org, f.teamB, []uuid.UUID{f.domainB}, true)
	if err != nil || un.Result.OK != 1 || un.Unassigned[0].ExpiredInboxes != 1 {
		t.Fatalf("forced unassign: %+v %v", un, err)
	}
	if inboxExists(t, pool, f.inboxB) && inboxActive(t, pool, f.inboxB) {
		t.Fatal("forced unassign left the inbox active")
	}
	if !f.redis.wasDeleted(f.addrB) {
		t.Fatal("routing key of the expired inbox kept")
	}
}
