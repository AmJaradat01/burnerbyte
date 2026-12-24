package smtp

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/outbox"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	redisrepo "github.com/amjaradat01/burnerbyte/internal/repository/redis"
	"github.com/amjaradat01/burnerbyte/internal/service"
	"github.com/amjaradat01/burnerbyte/internal/storage"
	"github.com/amjaradat01/burnerbyte/internal/testutil/redistest"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// These tests run the spool, the real Handler, PostgreSQL and the local
// storage backend together, and crash a delivery at each step that writes
// something: after the attachment objects are uploaded, after the email is
// committed, and before the spool records the result. Every crash must
// replay to exactly one complete email per recipient, with all its
// attachments, announced exactly once: the email's events are in the
// outbox, so a crash after the commit leaves them to the outbox worker.

const testBucket = "att"

func deliveryTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://postgres:password@localhost:5432/burnerbyte_test?sslmode=disable"
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Skipf("integration test DB unavailable (%v); set TEST_DATABASE_URL to run", err)
	}
	if err := pool.Ping(context.Background()); err != nil {
		pool.Close()
		t.Skipf("integration test DB not reachable (%v); set TEST_DATABASE_URL to run", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func mustExecT(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func countT(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// seedInboxes creates an organization, team, verified domain, assignment
// and user, and n active inboxes; it returns their addresses and IDs.
func seedInboxes(t *testing.T, pool *pgxpool.Pool, n int) ([]string, []uuid.UUID) {
	t.Helper()
	org, team, dom, asg, user := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	short := org.String()[:8]
	domainName := "d-" + dom.String()[:12] + ".example.com"
	mustExecT(t, pool, `INSERT INTO organizations (id, name, slug, settings) VALUES ($1,$2,$3,'{}'::jsonb)`, org, "Org "+short, "org-"+short)
	mustExecT(t, pool, `INSERT INTO teams (id, org_id, name, slug, is_archived, settings) VALUES ($1,$2,$3,$4,false,'{}'::jsonb)`, team, org, "Team "+short, "team-"+short)
	mustExecT(t, pool, `INSERT INTO domains (id, org_id, domain_name, mx_verified, txt_verified) VALUES ($1,$2,$3,true,true)`, dom, org, domainName)
	mustExecT(t, pool, `INSERT INTO domain_assignments (id, team_id, domain_id, access_level, settings) VALUES ($1,$2,$3,'full','{}'::jsonb)`, asg, team, dom)
	mustExecT(t, pool, `INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,$3,false)`, user, "u-"+user.String()[:12]+"@corp.test", "User "+short)
	var addrs []string
	var ids []uuid.UUID
	for i := 0; i < n; i++ {
		id := uuid.New()
		local := "i" + id.String()[:10]
		full := local + "@" + domainName
		mustExecT(t, pool,
			`INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at)
			 VALUES ($1,$2,$3,$4,$5,$6,TRUE,$7)`,
			id, asg, dom, user, local, full, time.Now().Add(time.Hour))
		addrs = append(addrs, full)
		ids = append(ids, id)
	}
	return addrs, ids
}

type allowAttachments struct{}

func (allowAttachments) ResolveAttachmentsEnabled(context.Context, uuid.UUID) (bool, error) {
	return true, nil
}
func (allowAttachments) ResolveMaxAttachmentSize(context.Context, uuid.UUID) int { return 10 << 20 }

// countingAudit counts email.received events per inbox address.
type countingAudit struct {
	mu sync.Mutex
	n  map[string]int
}

func (a *countingAudit) RecordEvent(_ context.Context, _, _ uuid.UUID, _ *uuid.UUID, action, _ string, _ uuid.UUID, name string, _ any) error {
	if action != "email.received" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.n == nil {
		a.n = map[string]int{}
	}
	a.n[name]++
	return nil
}

func (a *countingAudit) count(addr string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.n[addr]
}

type deliveryRig struct {
	pool    *pgxpool.Pool
	handler *Handler
	events  *outbox.Processor
	clock   *fakeClock
	audit   *countingAudit
	storDir string
}

func newDeliveryRig(t *testing.T) *deliveryRig {
	t.Helper()
	pool := deliveryTestPool(t)
	// drainEvents runs the outbox worker, which claims every due row.
	sweeplock.Exclusive(t, pool)
	keys := redisrepo.NewInboxRepo(redistest.Client(t))
	storDir := t.TempDir()
	local, err := storage.NewLocal(filepath.Join(storDir, testBucket))
	if err != nil {
		t.Fatal(err)
	}
	// The attachment rows name the bootstrap provider, which every database
	// has; the objects go to this test's directory.
	reg := storage.NewManager(nil, nil)
	reg.Register(postgres.BootstrapStorageProviderID, local, true)
	attSvc := service.NewAttachmentService(postgres.NewAttachmentRepo(pool), postgres.NewEmailRepo(pool),
		postgres.NewInboxRepo(pool), reg, 10, time.Minute)
	audit := &countingAudit{}
	h := NewHandler(postgres.NewInboxRepo(pool), keys, postgres.NewEmailRepo(pool), nil, nil, nil, nil,
		attSvc, allowAttachments{}, nil, audit)
	clock := &fakeClock{now: time.Now()}
	events := h.EnableOutbox(postgres.NewOutboxRepo(pool), outbox.Config{Lease: testLease})
	events.SetClock(clock.Now)
	return &deliveryRig{pool: pool, handler: h, events: events, clock: clock, audit: audit, storDir: storDir}
}

// drainEvents runs the outbox worker past every lease, as it would once a
// crashed run's lease has run out.
func (r *deliveryRig) drainEvents(t *testing.T) {
	t.Helper()
	if err := r.events.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(testLease + time.Second)
	if _, err := r.events.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// objects returns the stored objects (key -> content) under attachments/.
func (r *deliveryRig) objects(t *testing.T) map[string]string {
	t.Helper()
	root := filepath.Join(r.storDir, testBucket)
	out := map[string]string{}
	err := filepath.WalkDir(filepath.Join(root, "attachments"), func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		out[filepath.ToSlash(rel)] = string(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var testAttachments = map[string]string{"a.txt": "first attachment\n", "b.csv": "x,y\n1,2\n"}

func messageWithAttachments() []byte {
	var b strings.Builder
	b.WriteString("From: a@sender.test\r\nSubject: With files\r\nMessage-ID: <files@sender.test>\r\n")
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=\"BND\"\r\n\r\n")
	b.WriteString("--BND\r\nContent-Type: text/plain\r\n\r\nSee attached.\r\n")
	names := make([]string, 0, len(testAttachments))
	for n := range testAttachments {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(&b, "--BND\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=%q\r\n\r\n%s\r\n", n, testAttachments[n])
	}
	b.WriteString("--BND--\r\n")
	return []byte(b.String())
}

// checkDelivered asserts one complete email per recipient: its row, both
// attachment rows, each row's object with the right content, no other
// objects, and announced email.received events (audit, webhook, realtime
// fire together, after the commit).
func (r *deliveryRig) checkDelivered(t *testing.T, addrs []string, inboxIDs []uuid.UUID, announced int) {
	t.Helper()
	objs := r.objects(t)
	referenced := map[string]bool{}
	for i, addr := range addrs {
		if n := countT(t, r.pool, `SELECT COUNT(*) FROM emails WHERE inbox_id = $1`, inboxIDs[i]); n != 1 {
			t.Fatalf("%s: %d emails stored, want 1", addr, n)
		}
		var emailID uuid.UUID
		var has bool
		if err := r.pool.QueryRow(context.Background(),
			`SELECT id, has_attachments FROM emails WHERE inbox_id = $1`, inboxIDs[i]).Scan(&emailID, &has); err != nil {
			t.Fatal(err)
		}
		rows, err := r.pool.Query(context.Background(),
			`SELECT filename, storage_key, size_bytes FROM attachments WHERE email_id = $1`, emailID)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for rows.Next() {
			var name, key string
			var size int64
			if err := rows.Scan(&name, &key, &size); err != nil {
				t.Fatal(err)
			}
			content, ok := objs[key]
			if !ok {
				t.Fatalf("%s: attachment %s has no object at %s", addr, name, key)
			}
			if int64(len(content)) != size {
				t.Fatalf("%s: attachment %s size %d, object holds %d bytes", addr, name, size, len(content))
			}
			got[name] = strings.TrimRight(content, "\r\n")
			referenced[key] = true
		}
		rows.Close()
		if !has || len(got) != len(testAttachments) {
			t.Fatalf("%s: has_attachments=%v, attachments %v, want all of %v", addr, has, got, testAttachments)
		}
		for name, want := range testAttachments {
			if got[name] != strings.TrimRight(want, "\r\n") {
				t.Fatalf("%s: attachment %s = %q, want %q", addr, name, got[name], want)
			}
		}
		if n := r.audit.count(addr); n != announced {
			t.Fatalf("%s: email.received recorded %d times, want %d", addr, n, announced)
		}
	}
	for key := range objs {
		if !referenced[key] {
			t.Fatalf("object %s is not referenced by any attachment row (a replay duplicated it)", key)
		}
	}
}

var errCrash = errors.New("simulated crash")

func TestIntegration_SpoolCrashAtEachStepReplaysToOneCompleteEmail(t *testing.T) {
	for _, step := range []string{"after attachment upload", "after email commit", "before spool update"} {
		t.Run(step, func(t *testing.T) {
			rig := newDeliveryRig(t)
			addrs, ids := seedInboxes(t, rig.pool, 2)
			dir := t.TempDir()

			// First run: deliver, and crash at the step.
			crashed := false
			crash := func() error { crashed = true; return errCrash }
			switch step {
			case "after attachment upload":
				rig.handler.afterAttachmentUpload = crash
			case "after email commit":
				rig.handler.afterEmailCommit = crash
			}
			sp, err := OpenSpool(dir)
			if err != nil {
				t.Fatal(err)
			}
			s1 := newServer(configForTest(), LimitsFromConfig(configForTest()), rig.handler, sp)
			s1.beforeSpoolUpdate = func() bool { return step == "before spool update" || crashed }
			if _, err := s1.Accept("a@sender.test", addrs, messageWithAttachments(), "203.0.113.5"); err != nil {
				t.Fatal(err)
			}
			s1.processJob(0, <-s1.queue)
			if step != "before spool update" && !crashed {
				t.Fatal("the crash hook did not run")
			}
			if spoolCount(t, dir) != 1 {
				t.Fatal("a crashed delivery must stay in the spool")
			}

			// Restart: recovery replays the message.
			rig.handler.afterAttachmentUpload, rig.handler.afterEmailCommit = nil, nil
			sp2, err := OpenSpool(dir)
			if err != nil {
				t.Fatal(err)
			}
			s2 := newServer(configForTest(), LimitsFromConfig(configForTest()), rig.handler, sp2)
			stop := runServer(t, s2)
			waitFor(t, func() bool { return spoolCount(t, dir) == 0 })
			stop()
			if parked, _ := filepath.Glob(filepath.Join(dir, "failed", "*")); len(parked) != 0 {
				t.Fatalf("replay parked the message: %v", parked)
			}
			// A crash between the commit and the announcements leaves them
			// in the outbox: the replay finds the email stored and stops,
			// and the outbox worker announces it. Every crash point
			// announces exactly once.
			rig.drainEvents(t)
			rig.checkDelivered(t, addrs, ids, 1)
		})
	}
}

// A replay of a recipient that is already stored is recognised before the
// quota and inbox checks: a full or since-expired inbox must not turn a
// delivered message into a permanent failure, and the stored copy is not
// counted against the quota twice.
func TestIntegration_ReplayOfStoredRecipientSkipsQuotaAndInboxChecks(t *testing.T) {
	rig := newDeliveryRig(t)
	addrs, ids := seedInboxes(t, rig.pool, 1)
	rig.handler.SetInboxLimits(1, 0) // one email per inbox
	ctx := context.Background()
	keyed := func() *InboundEmail {
		return &InboundEmail{
			MessageID: "<q@sender.test>", From: "a@sender.test", To: addrs[0], Subject: "q",
			BodyText: "q", Headers: map[string]string{}, SizeBytes: 1, ReceivedAt: time.Now(),
			DeliveryKey: "00112233445566778899aabbccddeeff",
		}
	}
	if err := rig.handler.Process(ctx, keyed()); err != nil {
		t.Fatal(err)
	}
	// The inbox is now full: a new message is refused...
	other := keyed()
	other.DeliveryKey = "ffeeddccbbaa99887766554433221100"
	if err := rig.handler.Process(ctx, other); !errors.Is(err, ErrPermanent) {
		t.Fatalf("a new message for a full inbox: %v, want a permanent failure", err)
	}
	// ...but the replay of the stored one succeeds without a new row.
	if err := rig.handler.Process(ctx, keyed()); err != nil {
		t.Fatalf("replay of a stored recipient into a full inbox: %v", err)
	}
	// Likewise once the inbox has expired.
	mustExecT(t, rig.pool, `UPDATE inboxes SET is_active = FALSE WHERE id = $1`, ids[0])
	if err := rig.handler.Process(ctx, keyed()); err != nil {
		t.Fatalf("replay of a stored recipient into an expired inbox: %v", err)
	}
	if n := countT(t, rig.pool, `SELECT COUNT(*) FROM emails WHERE inbox_id = $1`, ids[0]); n != 1 {
		t.Fatalf("%d emails stored, want 1", n)
	}
	if n := rig.audit.count(addrs[0]); n != 1 {
		t.Fatalf("email.received recorded %d times, want 1", n)
	}
}

// failingStorer fails the upload of the second attachment.
type failingStorer struct {
	AttachmentStorer
	puts, removed []string
}

func (f *failingStorer) PutAttachment(ctx context.Context, a *domain.Attachment, data []byte) error {
	if len(f.puts) == 1 {
		return errors.New("storage unavailable")
	}
	if err := f.AttachmentStorer.PutAttachment(ctx, a, data); err != nil {
		return err
	}
	f.puts = append(f.puts, a.StorageKey)
	return nil
}

func (f *failingStorer) RemoveAttachments(ctx context.Context, atts []*domain.Attachment) {
	for _, a := range atts {
		f.removed = append(f.removed, a.StorageKey)
	}
	f.AttachmentStorer.RemoveAttachments(ctx, atts)
}

// An upload failure stores nothing: the recipient is retried (not stored
// without the attachment), and the objects this attempt uploaded are removed.
func TestIntegration_AttachmentUploadFailureStoresNothing(t *testing.T) {
	rig := newDeliveryRig(t)
	addrs, ids := seedInboxes(t, rig.pool, 1)
	fst := &failingStorer{AttachmentStorer: rig.handler.attachmentStorer}
	rig.handler.attachmentStorer = fst
	email := &InboundEmail{
		From: "a@sender.test", To: addrs[0], Subject: "s", BodyText: "b", Headers: map[string]string{},
		SizeBytes: 10, ReceivedAt: time.Now(), DeliveryKey: "0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f",
		Attachments: []InboundAttachment{
			{Filename: "a.txt", ContentType: "text/plain", Data: []byte("a")},
			{Filename: "b.txt", ContentType: "text/plain", Data: []byte("b")},
		},
	}
	err := rig.handler.Process(context.Background(), email)
	if err == nil || errors.Is(err, ErrPermanent) {
		t.Fatalf("upload failure: %v, want a transient error", err)
	}
	if n := countT(t, rig.pool, `SELECT COUNT(*) FROM emails WHERE inbox_id = $1`, ids[0]); n != 0 {
		t.Fatalf("%d emails stored after a failed upload, want 0", n)
	}
	if len(fst.removed) != 1 || fst.removed[0] != fst.puts[0] {
		t.Fatalf("uploaded %v, removed %v: the uploaded object must be removed", fst.puts, fst.removed)
	}
	if objs := rig.objects(t); len(objs) != 0 {
		t.Fatalf("objects left behind: %v", objs)
	}
}

// Objects uploaded by an attempt that never commits (it crashed and the
// message was later given up) have no attachment row, so the storage orphan
// sweep, which looks under attachments/ for exactly that, deletes them.
func TestIntegration_UncommittedAttachmentObjectsAreSweptAsOrphans(t *testing.T) {
	rig := newDeliveryRig(t)
	addrs, _ := seedInboxes(t, rig.pool, 1)
	rig.handler.afterAttachmentUpload = func() error { return errCrash }
	email := &InboundEmail{
		From: "a@sender.test", To: addrs[0], Subject: "s", BodyText: "b", Headers: map[string]string{},
		SizeBytes: 10, ReceivedAt: time.Now(), DeliveryKey: "a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0",
		Attachments: []InboundAttachment{{Filename: "a.txt", ContentType: "text/plain", Data: []byte("a")}},
	}
	if err := rig.handler.Process(context.Background(), email); !errors.Is(err, errCrash) {
		t.Fatalf("want the simulated crash, got %v", err)
	}
	var keys []string
	for k := range rig.objects(t) {
		if !strings.HasPrefix(k, "attachments/") {
			t.Fatalf("object %s is outside the prefix the orphan sweep scans", k)
		}
		keys = append(keys, k)
	}
	if len(keys) != 1 {
		t.Fatalf("uploaded objects: %v", keys)
	}
	orphans, err := postgres.NewStorageDeletionRepo(rig.pool).FilterOrphans(context.Background(), postgres.BootstrapStorageProviderID, keys)
	if err != nil {
		t.Fatal(err)
	}
	if len(orphans) != 1 || orphans[0] != keys[0] {
		t.Fatalf("orphan sweep would keep %v (orphans %v)", keys, orphans)
	}
}
