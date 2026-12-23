package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// slowRedisInbox stands in for a Redis that does not answer: Set blocks
// until its context ends (as go-redis does on a black-holed connection) or
// fails at once.
type slowRedisInbox struct {
	*fakeRedisInbox
	mu      sync.Mutex
	hang    bool
	fail    bool
	setSeen []time.Duration // how long each Set was allowed to run
}

func (s *slowRedisInbox) Set(ctx context.Context, addr, id string, ttl time.Duration) error {
	s.mu.Lock()
	hang, fail := s.hang, s.fail
	s.mu.Unlock()
	start := time.Now()
	defer func() {
		s.mu.Lock()
		s.setSeen = append(s.setSeen, time.Since(start))
		s.mu.Unlock()
	}()
	switch {
	case hang:
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(30 * time.Second):
			return errors.New("test redis hung for 30s")
		}
	case fail:
		return errors.New("connection refused")
	}
	return s.fakeRedisInbox.Set(ctx, addr, id, ttl)
}

func (s *slowRedisInbox) has(addr string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fakeRedisInbox.mu.Lock()
	defer s.fakeRedisInbox.mu.Unlock()
	_, ok := s.fakeRedisInbox.keys[addr]
	return ok
}

// A Redis that does not answer holds the domain's creation lock for at most
// inboxKeyWriteTimeout per create: creates on the domain still go through
// one after another, each stored without a key (smtpd falls back to the
// database).
func TestCreateInbox_SlowRedisDoesNotHoldDomainLockIntegration(t *testing.T) {
	pool := svcTestPool(t)
	keys := &slowRedisInbox{fakeRedisInbox: newFakeRedisInbox(), hang: true}
	svc := newInboxSvcDB(pool, keys, testCfg())
	fx := seedInboxFixture(t, pool)
	ctx := asUser(fx.user)

	const creates = 4
	start := time.Now()
	var wg sync.WaitGroup
	errs := make(chan error, creates)
	made := make(chan *domain.Inbox, creates)
	for i := 0; i < creates; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			in, err := svc.CreateInbox(ctx, fx.team, fx.domainID, fx.user, domain.CreateInboxInput{})
			errs <- err
			made <- in
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	close(errs)
	close(made)
	for err := range errs {
		if err != nil {
			t.Fatalf("create with a hung Redis: %v", err)
		}
	}
	// The creates serialise on the domain lock; each holds it for about
	// inboxKeyWriteTimeout. Without the bound each would wait for the hung
	// call (30 s here, the client's timeouts and retries in production).
	if limit := creates*inboxKeyWriteTimeout + 5*time.Second; elapsed > limit {
		t.Fatalf("%d creates took %v, want under %v", creates, elapsed, limit)
	}
	for _, d := range keys.setSeen {
		if d > inboxKeyWriteTimeout+500*time.Millisecond {
			t.Fatalf("a key write ran for %v, want about %v", d, inboxKeyWriteTimeout)
		}
	}
	for in := range made {
		if keys.has(in.FullAddress) {
			t.Fatalf("%s: key recorded although the write timed out", in.FullAddress)
		}
		if !inboxActive(t, pool, in.ID) {
			t.Fatalf("%s: inbox not stored", in.FullAddress)
		}
	}
}

// A failed key write does not fail the create; a create that then does not
// commit takes back the key it may have written.
func TestCreateInbox_FailingRedisRollsBackCleanlyIntegration(t *testing.T) {
	pool := svcTestPool(t)
	keys := &slowRedisInbox{fakeRedisInbox: newFakeRedisInbox(), fail: true}
	svc := newInboxSvcDB(pool, keys, testCfg())
	fx := seedInboxFixture(t, pool)
	ctx := asUser(fx.user)

	in, err := svc.CreateInbox(ctx, fx.team, fx.domainID, fx.user, domain.CreateInboxInput{})
	if err != nil {
		t.Fatalf("create with a failing Redis: %v", err)
	}
	if !inboxActive(t, pool, in.ID) || keys.has(in.FullAddress) {
		t.Fatal("want the inbox stored without a key")
	}

	// The request ends while the key is being written: the transaction
	// does not commit, and the key is taken back.
	keys.mu.Lock()
	keys.fail, keys.hang = false, true
	keys.mu.Unlock()
	cctx, cancel := context.WithCancel(ctx)
	prev := inboxKeyWriteTimeout
	inboxKeyWriteTimeout = 5 * time.Second
	t.Cleanup(func() { inboxKeyWriteTimeout = prev })
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	addr := "cancelled" + fx.user.String()[:8]
	_, err = svc.CreateInbox(cctx, fx.team, fx.domainID, fx.user, domain.CreateInboxInput{CustomAlias: &addr})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled create: %v, want context.Canceled", err)
	}
	full := addr + "@" + fx.domainName
	if n := count(t, pool, `SELECT COUNT(*) FROM inboxes WHERE full_address = $1`, full); n != 0 {
		t.Fatal("inbox committed although its create was cancelled")
	}
	if !keys.wasDeleted(full) {
		t.Fatal("the key that may have been written was not taken back")
	}
}
