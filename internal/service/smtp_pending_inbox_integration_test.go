package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/smtp"
)

// CreateInbox writes the SMTP routing key before its transaction commits, so
// for a moment smtpd can accept mail (RCPT answers from Redis) for an inbox
// row it cannot see yet. These DB + real-Redis tests pin down what delivery
// does then: wait for the creation to finish and deliver if it committed,
// drop the message permanently (no spool retry) if it did not.

func newDeliveryHandler(f *raceFixture) *smtp.Handler {
	return smtp.NewHandler(postgres.NewInboxRepo(f.pool), f.keys, postgres.NewEmailRepo(f.pool),
		nil, nil, nil, nil, nil, nil, nil, nil)
}

func inboundTo(addr string) *smtp.InboundEmail {
	return &smtp.InboundEmail{
		MessageID:  "<" + uuid.NewString() + "@sender.test>",
		From:       "sender@sender.test",
		To:         addr,
		Subject:    "hello",
		BodyText:   "hello",
		Headers:    map[string]string{},
		SizeBytes:  5,
		ReceivedAt: time.Now(),
	}
}

// A message processed while the inbox's creation is still committing is
// delivered once the commit lands, instead of being dropped as "inbox not
// found" because the row was not visible yet.
func TestIntegration_SMTPDelivery_WaitsForSlowInboxCommit(t *testing.T) {
	f := newRaceFixture(t)
	h := newDeliveryHandler(f)
	ctx := context.Background()
	reached, release := holdCreateBeforeCommit(t)

	created := make(chan createResult, 1)
	go func() {
		in, err := f.inbox.CreateInbox(ctx, f.team, f.domainID, f.user, domain.CreateInboxInput{})
		created <- createResult{in, err}
	}()
	var pending *domain.Inbox
	select {
	case pending = <-reached:
	case r := <-created:
		t.Fatalf("create finished without reaching the hook: %v", r.err)
	case <-time.After(15 * time.Second):
		t.Fatal("create never reached the pre-commit hook")
	}
	// RCPT already accepts the address.
	if _, err := f.router.CanAccept(ctx, pending.FullAddress); err != nil {
		t.Fatalf("RCPT before commit: %v", err)
	}

	delivered := make(chan error, 1)
	go func() { delivered <- h.Process(ctx, inboundTo(pending.FullAddress)) }()
	waitForLockWaiter(t, f.pool, delivered)
	select {
	case err := <-delivered:
		t.Fatalf("delivery finished before the create committed: %v", err)
	default:
	}
	close(release)
	if r := <-created; r.err != nil {
		t.Fatalf("create: %v", r.err)
	}
	if err := <-delivered; err != nil {
		t.Fatalf("delivery: %v", err)
	}
	if n := count(t, f.pool, `SELECT COUNT(*) FROM emails WHERE inbox_id = $1`, pending.ID); n != 1 {
		t.Fatalf("stored emails = %d, want 1", n)
	}
}

// A routing key whose creation rolls back (or one left behind for an inbox
// that no longer exists) makes delivery drop the message permanently: the
// spool removes it rather than retrying for days, and nothing is stored.
func TestIntegration_SMTPDelivery_DropsMailForRolledBackInbox(t *testing.T) {
	f := newRaceFixture(t)
	h := newDeliveryHandler(f)
	ctx := context.Background()
	addr := "ghost-" + uuid.NewString()[:8] + "@" + f.domainName

	// An inbox creation in flight: it holds the domain's creation lock and
	// has written the key, then rolls back and removes it.
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockInboxQuotaDomain, f.domainID); err != nil {
		t.Fatal(err)
	}
	if err := f.keys.Set(ctx, addr, uuid.NewString(), time.Hour); err != nil {
		t.Fatal(err)
	}

	delivered := make(chan error, 1)
	go func() { delivered <- h.Process(ctx, inboundTo(addr)) }()
	waitForLockWaiter(t, f.pool, delivered)
	if err := f.keys.Delete(ctx, addr); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-delivered; !errors.Is(err, smtp.ErrPermanent) {
		t.Fatalf("delivery = %v, want a permanent failure", err)
	}

	// A stale key with no creation in flight: the same answer, at once.
	if err := f.keys.Set(ctx, addr, uuid.NewString(), time.Hour); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.keys.Delete(context.Background(), addr) })
	if err := h.Process(ctx, inboundTo(addr)); !errors.Is(err, smtp.ErrPermanent) {
		t.Fatalf("stale key: delivery = %v, want a permanent failure", err)
	}
	if n := count(t, f.pool, `SELECT COUNT(*) FROM emails WHERE to_address = $1`, addr); n != 0 {
		t.Fatalf("stored %d emails for a missing inbox", n)
	}
}

// The spool replays a recipient after a crash between storing it and
// recording that in the spool. With the message's delivery key the replay
// finds the stored copy and stores nothing; without one (direct callers),
// every call stores a new email as before.
func TestIntegration_SMTPDelivery_DeliveryKeyStoresOnce(t *testing.T) {
	f := newRaceFixture(t)
	h := newDeliveryHandler(f)
	ctx := context.Background()
	in, err := f.inbox.CreateInbox(ctx, f.team, f.domainID, f.user, domain.CreateInboxInput{})
	if err != nil {
		t.Fatal(err)
	}
	stored := func() int {
		return count(t, f.pool, `SELECT COUNT(*) FROM emails WHERE inbox_id = $1`, in.ID)
	}

	keyed := inboundTo(in.FullAddress)
	keyed.DeliveryKey = "0123456789abcdef0123456789abcdef"
	for i := 0; i < 3; i++ {
		replay := *keyed
		if err := h.Process(ctx, &replay); err != nil {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	if n := stored(); n != 1 {
		t.Fatalf("stored %d emails for one keyed delivery, want 1", n)
	}

	other := inboundTo(in.FullAddress)
	other.DeliveryKey = "fedcba9876543210fedcba9876543210"
	if err := h.Process(ctx, other); err != nil {
		t.Fatal(err)
	}
	if n := stored(); n != 2 {
		t.Fatalf("a different message must be stored: %d emails, want 2", n)
	}

	for i := 0; i < 2; i++ {
		if err := h.Process(ctx, inboundTo(in.FullAddress)); err != nil {
			t.Fatal(err)
		}
	}
	if n := stored(); n != 4 {
		t.Fatalf("unkeyed deliveries are not deduplicated: %d emails, want 4", n)
	}
}
