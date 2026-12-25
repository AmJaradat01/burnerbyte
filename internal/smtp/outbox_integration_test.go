package smtp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/audit"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/netguard"
	"github.com/amjaradat01/burnerbyte/internal/outbox"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	redisrepo "github.com/amjaradat01/burnerbyte/internal/repository/redis"
	"github.com/amjaradat01/burnerbyte/internal/service"
	"github.com/amjaradat01/burnerbyte/internal/testutil/redistest"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
	"github.com/amjaradat01/burnerbyte/internal/webhook"
)

// These tests store mail through the real Handler with the outbox enabled,
// against PostgreSQL and Redis, a real webhook endpoint and the real audit
// recorder, and crash the email's events at every point: before the commit,
// after the commit before they run, between two of them, and in the outbox
// worker after it performed them but before it recorded that. Every crash
// must end, once the worker has run, with each effect performed at least
// once, exactly one audit entry (stored with the email, under the event id),
// and every webhook copy carrying the same event id. A row stored by 1.30.0,
// which still names the audit effect, is completed the same way. Crashes are
// injected with hooks; time is the processor's clock, moved by the test.

// fakeClock is the processor's clock.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// hookDelivery is one request the webhook endpoint received.
type hookDelivery struct {
	EventID, DeliveryID string
	Body                string
	Payload             webhook.EventPayload
}

// hookReceiver is a webhook endpoint on a private address of this machine
// (webhooks refuse loopback), allowed by the dispatcher's address policy.
type hookReceiver struct {
	srv *httptest.Server
	mu  sync.Mutex
	got []hookDelivery
}

func privateIPv4(t *testing.T) net.IP {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok || ipn.IP.To4() == nil || !ipn.IP.IsPrivate() {
			continue
		}
		return ipn.IP.To4()
	}
	t.Fatal("no private IPv4 address on this machine for the webhook endpoint (webhooks refuse loopback)")
	return nil
}

func newHookReceiver(t *testing.T) *hookReceiver {
	t.Helper()
	ip := privateIPv4(t)
	ln, err := net.Listen("tcp", net.JoinHostPort(ip.String(), "0"))
	if err != nil {
		t.Fatal(err)
	}
	r := &hookReceiver{}
	r.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		d := hookDelivery{EventID: req.Header.Get(webhook.HeaderEventID), DeliveryID: req.Header.Get(webhook.HeaderDeliveryID), Body: string(body)}
		_ = json.Unmarshal(body, &d.Payload)
		r.mu.Lock()
		r.got = append(r.got, d)
		r.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	r.srv.Listener = ln
	r.srv.Start()
	t.Cleanup(r.srv.Close)
	return r
}

func (r *hookReceiver) deliveries() []hookDelivery {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]hookDelivery(nil), r.got...)
}

// realtimeCounter counts email.received events on the bb:inbox channel per
// email id.
type realtimeCounter struct {
	mu sync.Mutex
	n  map[uuid.UUID]int
}

func countRealtime(t *testing.T, rdb *redis.Client) *realtimeCounter {
	t.Helper()
	c := &realtimeCounter{n: map[uuid.UUID]int{}}
	ctx, cancel := context.WithCancel(context.Background())
	sub := rdb.Subscribe(ctx, realtime.ChannelInbox)
	if _, err := sub.Receive(ctx); err != nil { // the subscription confirmation
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for msg := range sub.Channel() {
			var evt struct {
				Stored  bool `json:"stored"`
				Message struct {
					Type string `json:"type"`
					Data struct {
						EmailID uuid.UUID `json:"email_id"`
					} `json:"data"`
				} `json:"message"`
			}
			if json.Unmarshal([]byte(msg.Payload), &evt) != nil || evt.Message.Type != "email.received" {
				continue
			}
			if !evt.Stored {
				t.Errorf("realtime event for %s not marked stored: the api would count it again", evt.Message.Data.EmailID)
			}
			c.mu.Lock()
			c.n[evt.Message.Data.EmailID]++
			c.mu.Unlock()
		}
	}()
	t.Cleanup(func() { cancel(); _ = sub.Close(); <-done })
	return c
}

func (c *realtimeCounter) count(id uuid.UUID) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n[id]
}

// switchablePublisher publishes through a Redis client that the test can
// point at a server that is down and back.
type switchablePublisher struct {
	mu  sync.Mutex
	pub *realtime.Publisher
}

func (s *switchablePublisher) set(p *realtime.Publisher) {
	s.mu.Lock()
	s.pub = p
	s.mu.Unlock()
}

func (s *switchablePublisher) Publish(ctx context.Context, evt realtime.InboxEvent) error {
	s.mu.Lock()
	p := s.pub
	s.mu.Unlock()
	return p.Publish(ctx, evt)
}

// downRedis is a client for an address where no server listens.
func downRedis(t *testing.T) *redis.Client {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	c := redis.NewClient(&redis.Options{Addr: addr, MaxRetries: -1, DialTimeout: 200 * time.Millisecond})
	t.Cleanup(func() { _ = c.Close() })
	return c
}

type outboxRig struct {
	pool      *pgxpool.Pool
	rdb       *redis.Client
	handler   *Handler
	proc      *outbox.Processor
	repo      *postgres.OutboxRepo
	clock     *fakeClock
	hooks     *hookReceiver
	rt        *realtimeCounter
	publisher *switchablePublisher
	addr      string
	inboxID   uuid.UUID
	orgID     uuid.UUID
	teamID    uuid.UUID
	userID    uuid.UUID
	seq       atomic.Int64
}

const testLease = time.Minute

func newOutboxRig(t *testing.T) *outboxRig {
	t.Helper()
	pool := deliveryTestPool(t)
	// The worker claims every due row in the database.
	sweeplock.Exclusive(t, pool)
	rdb := redistest.Client(t)
	r := &outboxRig{pool: pool, rdb: rdb, repo: postgres.NewOutboxRepo(pool), clock: &fakeClock{now: time.Now()}}

	org, team, dom, asg, user, inbox := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	short := org.String()[:8]
	domainName := "ob-" + dom.String()[:12] + ".example.com"
	r.orgID, r.teamID, r.userID, r.inboxID = org, team, user, inbox
	r.addr = "o" + inbox.String()[:10] + "@" + domainName
	mustExecT(t, pool, `INSERT INTO organizations (id, name, slug, settings) VALUES ($1,$2,$3,'{}'::jsonb)`, org, "Org "+short, "ob-"+short)
	mustExecT(t, pool, `INSERT INTO teams (id, org_id, name, slug, is_archived, settings) VALUES ($1,$2,$3,$4,false,'{}'::jsonb)`, team, org, "Team "+short, "ob-"+short)
	mustExecT(t, pool, `INSERT INTO domains (id, org_id, domain_name, mx_verified, txt_verified) VALUES ($1,$2,$3,true,true)`, dom, org, domainName)
	mustExecT(t, pool, `INSERT INTO domain_assignments (id, team_id, domain_id, access_level, settings) VALUES ($1,$2,$3,'full','{}'::jsonb)`, asg, team, dom)
	mustExecT(t, pool, `INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,$3,false)`, user, "ob-"+user.String()[:12]+"@corp.test", "User "+short)
	mustExecT(t, pool,
		`INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at)
		 VALUES ($1,$2,$3,$4,$5,$6,TRUE,$7)`,
		inbox, asg, dom, user, r.addr[:11], r.addr, time.Now().Add(time.Hour))
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = pool.Exec(ctx, `DELETE FROM event_outbox WHERE org_id = $1`, org)
		_, _ = pool.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, org)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, user)
	})

	r.hooks = newHookReceiver(t)
	webhookRepo := postgres.NewWebhookRepo(pool)
	if err := webhookRepo.Create(context.Background(), &domain.Webhook{
		ID: uuid.New(), TeamID: team, CreatedBy: user, URL: r.hooks.srv.URL + "/hook", Secret: "s3cret",
		Events: []string{"email.received"}, Active: true,
	}); err != nil {
		t.Fatal(err)
	}
	guard, err := netguard.NewGuard([]string{privateIPv4(t).String()})
	if err != nil {
		t.Fatal(err)
	}
	dispatcher := webhook.NewDispatcher(webhookRepo, 5*time.Second, 1, webhook.WithNetGuard(guard))

	r.rt = countRealtime(t, rdb)
	r.publisher = &switchablePublisher{pub: realtime.NewPublisher(rdb)}
	auditRec := audit.NewRecorder(service.NewAuditService(postgres.NewAuditRepo(pool)))
	r.handler = NewHandler(postgres.NewInboxRepo(pool), redisrepo.NewInboxRepo(rdb), postgres.NewEmailRepo(pool),
		postgres.NewDomainAssignmentRepo(pool), dispatcher, nil, nil, nil, nil, r.publisher, auditRec)
	r.proc = r.handler.EnableOutbox(r.repo, outbox.Config{Lease: testLease, MaxAge: time.Hour, BatchSize: 500})
	r.proc.SetClock(r.clock.Now)
	return r
}

// deliver stores one message for the rig's inbox and returns the email ID.
func (r *outboxRig) deliver(t *testing.T) (uuid.UUID, error) {
	t.Helper()
	return r.deliverKey(t, uuid.New().String())
}

// deliverKey delivers a message under the spool delivery key key: a second
// call with the same key is the spool's replay of the same message.
func (r *outboxRig) deliverKey(t *testing.T, key string) (uuid.UUID, error) {
	t.Helper()
	n := r.seq.Add(1)
	err := r.handler.Process(context.Background(), &InboundEmail{
		MessageID: "<ob" + key + "@sender.test>", From: "a@sender.test", To: r.addr, Subject: "Outbox " + key[:8],
		BodyText: "hello", Headers: map[string]string{"From": "a@sender.test"}, SizeBytes: 100 + n,
		ReceivedAt: time.Now(), DeliveryKey: key,
	})
	return deliveryEmailID(key, r.addr), err
}

// drain moves the clock by d and runs the outbox worker once. Rows already
// completed are recorded done first, as they are moments after their run.
func (r *outboxRig) drain(t *testing.T, d time.Duration) {
	t.Helper()
	if err := r.proc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(d)
	if _, err := r.proc.Drain(context.Background()); err != nil {
		t.Fatalf("drain: %v", err)
	}
}

func (r *outboxRig) row(t *testing.T, emailID uuid.UUID) *postgres.OutboxEvent {
	t.Helper()
	ev, err := r.repo.Get(context.Background(), EmailEventID(emailID))
	if err != nil {
		t.Fatalf("outbox row of %s: %v", emailID, err)
	}
	return ev
}

// waitDone waits until the email's outbox row is done (an asynchronous
// webhook delivery settles it after the run returns).
func (r *outboxRig) waitDone(t *testing.T, emailID uuid.UUID) {
	t.Helper()
	waitFor(t, func() bool { return r.row(t, emailID).Status == postgres.OutboxDone })
}

func (r *outboxRig) deliveriesOf(emailID uuid.UUID) []hookDelivery {
	var out []hookDelivery
	for _, d := range r.hooks.deliveries() {
		if d.EventID == EmailEventID(emailID).String() {
			out = append(out, d)
		}
	}
	return out
}

func (r *outboxRig) auditCount(t *testing.T, emailID uuid.UUID) int {
	return countT(t, r.pool, `SELECT COUNT(*) FROM audit_logs WHERE action = 'email.received' AND resource_id = $1`, emailID)
}

// checkEffects asserts the end state every scenario must reach: the row is
// done with its payload cleared, the webhook arrived at least once and every
// copy is identical under one event and delivery id, the audit entry exists
// exactly once, and the realtime event was published at least once.
func (r *outboxRig) checkEffects(t *testing.T, emailID uuid.UUID, wantWebhooks, wantRealtime int) {
	t.Helper()
	r.waitDone(t, emailID)
	row := r.row(t, emailID)
	if len(row.Pending) != 0 || row.Payload != nil || row.CompletedAt == nil {
		t.Fatalf("done row: pending %v, payload %s, completed_at %v", row.Pending, row.Payload, row.CompletedAt)
	}
	eventID := EmailEventID(emailID)
	waitFor(t, func() bool { return len(r.deliveriesOf(emailID)) >= wantWebhooks })
	hooks := r.deliveriesOf(emailID)
	if len(hooks) != wantWebhooks {
		t.Fatalf("webhook delivered %d times, want %d", len(hooks), wantWebhooks)
	}
	for _, d := range hooks {
		if d.Payload.ID != eventID || d.Payload.Event != "email.received" {
			t.Fatalf("webhook body id %s event %q, want %s", d.Payload.ID, d.Payload.Event, eventID)
		}
		if d.DeliveryID != hooks[0].DeliveryID || d.Body != hooks[0].Body {
			t.Fatalf("redelivered webhook differs: delivery %s vs %s, body %s vs %s", d.DeliveryID, hooks[0].DeliveryID, d.Body, hooks[0].Body)
		}
	}
	if n := r.auditCount(t, emailID); n != 1 {
		t.Fatalf("%d audit entries, want exactly 1", n)
	}
	if n := countT(t, r.pool, `SELECT COUNT(*) FROM audit_logs WHERE id = $1`, eventID); n != 1 {
		t.Fatalf("the audit entry is not stored under the event id %s", eventID)
	}
	waitFor(t, func() bool { return r.rt.count(emailID) >= wantRealtime })
	if n := r.rt.count(emailID); n != wantRealtime {
		t.Fatalf("realtime event published %d times, want %d", n, wantRealtime)
	}
	// The notification and counters were stored with the email, once.
	if n := countT(t, r.pool, `SELECT COUNT(*) FROM notifications WHERE user_id = $1 AND inbox_id = $2 AND type = 'email.received'`, r.userID, r.inboxID); n < 1 {
		t.Fatal("no notification stored with the email")
	}
}

var errHookCrash = errors.New("simulated crash")

// The normal path: everything runs right after the commit and the row is
// done; the worker finds nothing to do.
func TestIntegration_OutboxInlinePathCompletesEverything(t *testing.T) {
	r := newOutboxRig(t)
	id, err := r.deliver(t)
	if err != nil {
		t.Fatal(err)
	}
	r.checkEffects(t, id, 1, 1)
	r.drain(t, 24*time.Hour)
	r.checkEffects(t, id, 1, 1)
	// Recorded once, in the email's transaction, and folded into the
	// counters once.
	if _, err := postgres.NewCounterRepo(r.pool).FoldEmailCounts(context.Background(), 1000); err != nil {
		t.Fatal(err)
	}
	if n := countT(t, r.pool, `SELECT COALESCE(SUM(emails_received),0) FROM org_activity_buckets WHERE org_id = $1`, r.orgID); n != 1 {
		t.Fatalf("activity bucket counts %d emails, want 1", n)
	}
	if n := countT(t, r.pool, `SELECT total_emails_received FROM org_analytics_counters WHERE org_id = $1`, r.orgID); n != 1 {
		t.Fatalf("org counter %d, want 1", n)
	}
	if n := countT(t, r.pool, `SELECT total_emails_received FROM team_analytics_counters WHERE team_id = $1`, r.teamID); n != 1 {
		t.Fatalf("team counter %d, want 1", n)
	}
}

// Crash before the commit (after the attachments were uploaded): nothing
// is stored, neither the email nor its audit entry, notification or outbox
// row; the spool's replay stores them all once.
func TestIntegration_OutboxCrashBeforeCommitStoresNothing(t *testing.T) {
	r := newOutboxRig(t)
	r.handler.afterAttachmentUpload = func() error { return errHookCrash }
	key := uuid.New().String()
	id, err := r.deliverKey(t, key)
	if !errors.Is(err, errHookCrash) {
		t.Fatalf("deliver: %v, want the crash", err)
	}
	r.handler.afterAttachmentUpload = nil
	if n := countT(t, r.pool, `SELECT COUNT(*) FROM emails WHERE id = $1`, id); n != 0 {
		t.Fatal("an email was stored before the commit point")
	}
	if n := countT(t, r.pool, `SELECT COUNT(*) FROM event_outbox WHERE id = $1`, EmailEventID(id)); n != 0 {
		t.Fatal("an outbox row was stored without its email")
	}
	if r.auditCount(t, id) != 0 {
		t.Fatal("an audit entry was stored without its email")
	}
	again, err := r.deliverKey(t, key)
	if err != nil || again != id {
		t.Fatalf("replay: %s %v, want %s stored", again, err, id)
	}
	r.checkEffects(t, id, 1, 1)
}

// Crash after the commit, before any effect ran: the spool's replay finds
// the email stored and stops, and the worker performs every effect once the
// lease the crashed run held runs out. The audit entry committed with the
// email and is not repeated.
func TestIntegration_OutboxCrashAfterCommitBeforeInlineRun(t *testing.T) {
	r := newOutboxRig(t)
	r.handler.afterEmailCommit = func() error { return errHookCrash }
	id, err := r.deliver(t)
	if !errors.Is(err, errHookCrash) {
		t.Fatalf("deliver: %v, want the crash", err)
	}
	r.handler.afterEmailCommit = nil
	row := r.row(t, id)
	if row.Status != postgres.OutboxPending || len(row.Pending) != 2 {
		t.Fatalf("after the crash: %s, pending %v; want both effects pending", row.Status, row.Pending)
	}
	if len(r.deliveriesOf(id)) != 0 || r.rt.count(id) != 0 {
		t.Fatal("effects ran before the crash point")
	}
	if r.auditCount(t, id) != 1 {
		t.Fatal("the audit entry did not commit with the email")
	}
	// Not due while the crashed run's lease lasts.
	r.drain(t, testLease/2)
	if r.row(t, id).Status != postgres.OutboxPending || len(r.deliveriesOf(id)) != 0 {
		t.Fatal("the worker took a row still under lease")
	}
	r.drain(t, testLease)
	r.checkEffects(t, id, 1, 1)
}

// Crash between effects: the webhook was queued (and is delivered), the
// realtime event was not performed. The worker repeats the event: the
// webhook arrives a second time with the same ids, the realtime event once,
// and the audit entry stored with the email stays single.
func TestIntegration_OutboxCrashAfterWebhookBeforeRealtime(t *testing.T) {
	r := newOutboxRig(t)
	r.proc.SetHooks(outbox.Hooks{AfterEffect: func(_ *outbox.Event, effect string) error {
		if effect == EffectWebhook {
			return errHookCrash
		}
		return nil
	}})
	id, err := r.deliver(t)
	if err != nil {
		t.Fatalf("a crash in the events must not fail the delivery: %v", err)
	}
	waitFor(t, func() bool { return len(r.deliveriesOf(id)) == 1 })
	if r.rt.count(id) != 0 {
		t.Fatal("realtime ran after the crash point")
	}
	r.proc.SetHooks(outbox.Hooks{})
	r.drain(t, testLease+time.Second)
	r.checkEffects(t, id, 2, 1)
}

// The worker crashes after performing every effect, before recording it:
// the next worker run (after the lease) performs them again. The audit
// entry stays single, the webhook and realtime copies are duplicates that
// carry the same ids.
func TestIntegration_OutboxWorkerCrashAfterEffectsBeforeMarkingDone(t *testing.T) {
	r := newOutboxRig(t)
	r.handler.afterEmailCommit = func() error { return errHookCrash }
	id, _ := r.deliver(t)
	r.handler.afterEmailCommit = nil

	r.proc.SetHooks(outbox.Hooks{BeforeSettle: func(*outbox.Event) error { return errHookCrash }})
	r.clock.Advance(testLease + time.Second)
	if _, err := r.proc.Drain(context.Background()); !errors.Is(err, errHookCrash) {
		t.Fatalf("drain: %v, want the crash", err)
	}
	waitFor(t, func() bool { return len(r.deliveriesOf(id)) == 1 && r.rt.count(id) == 1 })
	if n := r.auditCount(t, id); n != 1 {
		t.Fatalf("audit entries after the first worker run: %d", n)
	}
	row := r.row(t, id)
	if row.Status != postgres.OutboxPending || len(row.Pending) != 2 || row.Attempts != 2 {
		t.Fatalf("after the worker crash: %s, pending %v, attempts %d", row.Status, row.Pending, row.Attempts)
	}
	r.proc.SetHooks(outbox.Hooks{})
	// Still leased by the crashed run.
	r.drain(t, testLease/2)
	if r.row(t, id).Status != postgres.OutboxPending {
		t.Fatal("the row was taken again before the crashed run's lease ran out")
	}
	r.drain(t, testLease)
	r.checkEffects(t, id, 2, 2)
}

// An outbox row stored by 1.30.0 names the audit effect, which 1.30.1 stores
// with the email instead. The worker still performs it, under the event id
// and once, whether the 1.30.0 run stored the entry before it stopped or
// not, and completes the row.
func TestIntegration_OutboxRowFrom1300CompletesRetiredAuditEffect(t *testing.T) {
	for _, stored := range []bool{false, true} {
		t.Run(fmt.Sprintf("entry stored before the crash: %v", stored), func(t *testing.T) {
			r := newOutboxRig(t)
			r.handler.afterEmailCommit = func() error { return errHookCrash }
			id, _ := r.deliver(t)
			r.handler.afterEmailCommit = nil
			if !stored {
				mustExecT(t, r.pool, `DELETE FROM audit_logs WHERE id = $1`, EmailEventID(id))
			}
			mustExecT(t, r.pool, `UPDATE event_outbox SET pending = '{webhook,audit,realtime}' WHERE id = $1`, EmailEventID(id))
			r.drain(t, testLease+time.Second)
			r.checkEffects(t, id, 1, 1)
		})
	}
}

// New rows name only the effects performed after the commit.
func TestIntegration_OutboxNewRowsDoNotNameTheAuditEffect(t *testing.T) {
	r := newOutboxRig(t)
	r.handler.afterEmailCommit = func() error { return errHookCrash }
	id, _ := r.deliver(t)
	r.handler.afterEmailCommit = nil
	row := r.row(t, id)
	if len(row.Pending) != 2 || row.Pending[0] != EffectWebhook || row.Pending[1] != EffectRealtime {
		t.Fatalf("pending %v, want [webhook realtime]", row.Pending)
	}
	if got := r.proc.Effects(EventEmailReceived); len(got) != 2 {
		t.Fatalf("effects of a new event %v, want webhook and realtime", got)
	}
}

// Redis is down when the email is stored: the webhook goes out (the audit
// entry was stored with the email), the realtime event fails and is retried with backoff, and the outbox
// drains once Redis is back.
func TestIntegration_OutboxRedisDownAtPublishDrainsWhenBack(t *testing.T) {
	r := newOutboxRig(t)
	r.publisher.set(realtime.NewPublisher(downRedis(t)))
	id, err := r.deliver(t)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		row := r.row(t, id)
		return len(row.Pending) == 1 && row.LastError != nil
	})
	row := r.row(t, id)
	if row.Pending[0] != EffectRealtime || row.Status != postgres.OutboxPending {
		t.Fatalf("pending %v status %s, want only realtime pending", row.Pending, row.Status)
	}
	if !row.NextAttemptAt.Equal(r.clock.Now().UTC().Truncate(time.Microsecond).Add(outbox.Backoff(1))) {
		t.Fatalf("next attempt %s, want now + %s", row.NextAttemptAt, outbox.Backoff(1))
	}
	// Still down at the next attempt: backoff doubles.
	r.drain(t, outbox.Backoff(1))
	row = r.row(t, id)
	if row.Attempts != 2 || len(row.Pending) != 1 {
		t.Fatalf("second attempt: attempts %d pending %v", row.Attempts, row.Pending)
	}
	// Redis is back.
	r.publisher.set(realtime.NewPublisher(r.rdb))
	r.drain(t, outbox.Backoff(2))
	r.checkEffects(t, id, 1, 1)
}

// An effect that keeps failing past the max age is dead-lettered, counted
// for the health view and listed for admins; a retry runs it again.
func TestIntegration_OutboxDeadLetterAndRetry(t *testing.T) {
	r := newOutboxRig(t)
	r.publisher.set(realtime.NewPublisher(downRedis(t)))
	id, err := r.deliver(t)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return r.row(t, id).LastError != nil })
	for i := 0; i < 20 && r.row(t, id).Status == postgres.OutboxPending; i++ {
		r.drain(t, outbox.MaxBackoff)
	}
	row := r.row(t, id)
	if row.Status != postgres.OutboxDead {
		t.Fatalf("status %s after the max age, want dead", row.Status)
	}
	counts, err := r.repo.Counts(context.Background(), r.clock.Now())
	if err != nil || counts.Dead < 1 {
		t.Fatalf("counts %+v, %v", counts, err)
	}
	dead, _, err := r.repo.ListDead(context.Background(), 1, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range dead {
		found = found || d.ID == row.ID
	}
	if !found {
		t.Fatal("the dead-lettered event is not listed")
	}
	// A dead row is not claimed any more.
	r.drain(t, time.Hour)
	if r.row(t, id).Status != postgres.OutboxDead {
		t.Fatal("the worker ran a dead-lettered event")
	}
	r.publisher.set(realtime.NewPublisher(r.rdb))
	if _, err := r.repo.Retry(context.Background(), row.ID, r.clock.Now()); err != nil {
		t.Fatal(err)
	}
	r.drain(t, 0)
	r.checkEffects(t, id, 1, 1)
}

// The count folder applies a stored email's counts moments after the commit.
func TestIntegration_CountFolderAppliesStoredCounts(t *testing.T) {
	r := newOutboxRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		// A long interval: only the kick after the commit can fold in time.
		r.handler.RunCountFolder(ctx, postgres.NewCounterRepo(r.pool), time.Hour)
	}()
	t.Cleanup(func() { cancel(); <-done })
	if _, err := r.deliver(t); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return countT(t, r.pool, `SELECT COALESCE(SUM(total_emails_received),0) FROM org_analytics_counters WHERE org_id = $1`, r.orgID) == 1
	})
	if n := countT(t, r.pool, `SELECT COUNT(*) FROM email_count_deltas WHERE org_id = $1`, r.orgID); n != 0 {
		t.Fatalf("%d count records left after the fold", n)
	}
}

// An inbox whose creator was deleted: the email is stored with its events,
// without a notification (no one to notify) and with an audit entry that has
// no actor.
func TestIntegration_OutboxInboxWithoutCreator(t *testing.T) {
	r := newOutboxRig(t)
	mustExecT(t, r.pool, `UPDATE inboxes SET created_by = NULL WHERE id = $1`, r.inboxID)
	_ = r.handler.inboxRepoRedis.Delete(context.Background(), r.addr)
	id, err := r.deliver(t)
	if err != nil {
		t.Fatalf("delivery to an inbox without a creator: %v", err)
	}
	r.waitDone(t, id)
	if n := r.auditCount(t, id); n != 1 {
		t.Fatalf("%d audit entries, want 1", n)
	}
	if n := countT(t, r.pool, `SELECT COUNT(*) FROM audit_logs WHERE id = $1 AND actor_id IS NULL`, EmailEventID(id)); n != 1 {
		t.Fatal("the audit entry should have no actor")
	}
	if n := countT(t, r.pool, `SELECT COUNT(*) FROM notifications WHERE inbox_id = $1`, r.inboxID); n != 0 {
		t.Fatalf("%d notifications for an inbox without a creator", n)
	}
}
