package smtp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// fakeProcessor records deliveries and can fail per recipient.
type fakeProcessor struct {
	mu        sync.Mutex
	stored    []*InboundEmail
	transient map[string]int // recipient -> remaining transient failures
	permanent map[string]bool
	dedupe    bool // skip a (DeliveryKey, To) pair already stored
}

func (f *fakeProcessor) Process(_ context.Context, e *InboundEmail) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dedupe {
		// Like Handler.Process: a (delivery key, recipient) pair that is
		// already stored is not stored again.
		for _, prev := range f.stored {
			if prev.DeliveryKey == e.DeliveryKey && prev.To == e.To {
				return nil
			}
		}
	}
	if f.permanent[e.To] {
		return fmt.Errorf("%w: no such inbox", ErrPermanent)
	}
	if f.transient[e.To] > 0 {
		f.transient[e.To]--
		return errors.New("database unavailable")
	}
	f.stored = append(f.stored, e)
	return nil
}

func (f *fakeProcessor) count(to string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, e := range f.stored {
		if e.To == to {
			n++
		}
	}
	return n
}

func newTestServer(t *testing.T, dir string, p Processor, mut func(*Limits)) *Server {
	t.Helper()
	sp, err := OpenSpool(dir)
	if err != nil {
		t.Fatal(err)
	}
	l := LimitsFromConfig(configForTest())
	l.SpoolRetryInterval = 20 * time.Millisecond
	l.Workers = 2
	if mut != nil {
		mut(&l)
	}
	return newServer(configForTest(), l, p, sp)
}

func runServer(t *testing.T, s *Server) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = s.Start(ctx); close(done) }()
	return func() { cancel(); <-done }
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func spoolCount(t *testing.T, dir string) int {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	return len(m)
}

const simpleMsg = "From: a@b.test\r\nSubject: Hello\x00 there\r\nMessage-ID: <m1@b.test>\r\n\r\nbody \x00 \xff\xfe text\r\n"

func TestServerStoresAndClearsSpool(t *testing.T) {
	dir := t.TempDir()
	p := &fakeProcessor{}
	s := newTestServer(t, dir, p, nil)
	stop := runServer(t, s)
	defer stop()

	id, err := s.Accept("a@b.test", []string{"x@ok.test", "y@ok.test"}, []byte(simpleMsg), "203.0.113.9")
	if err != nil || id == "" {
		t.Fatalf("accept: %q %v", id, err)
	}
	waitFor(t, func() bool { return p.count("x@ok.test") == 1 && p.count("y@ok.test") == 1 })
	waitFor(t, func() bool { return spoolCount(t, dir) == 0 })

	e := p.stored[0]
	if strings.ContainsRune(e.Subject, 0) || strings.ContainsRune(e.BodyText, 0) {
		t.Fatal("NUL bytes must be stripped before storage")
	}
	if !utf8.ValidString(e.BodyText) || !utf8.ValidString(e.Subject) {
		t.Fatal("invalid UTF-8 must never reach storage")
	}
	if e.MessageID != "<m1@b.test>" || e.ConnectingIP != "203.0.113.9" || e.SizeBytes != int64(len(simpleMsg)) {
		t.Fatalf("envelope fields not carried: %+v", e)
	}
}

// A transient failure keeps the message spooled and retries only the
// recipients not yet stored; a permanent failure is dropped.
func TestServerRetriesTransientFailuresWithoutDuplicates(t *testing.T) {
	dir := t.TempDir()
	p := &fakeProcessor{transient: map[string]int{"y@ok.test": 2}, permanent: map[string]bool{"gone@ok.test": true}}
	s := newTestServer(t, dir, p, nil)
	stop := runServer(t, s)
	defer stop()

	if _, err := s.Accept("a@b.test", []string{"x@ok.test", "y@ok.test", "gone@ok.test"}, []byte(simpleMsg), ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return p.count("y@ok.test") == 1 })
	waitFor(t, func() bool { return spoolCount(t, dir) == 0 })
	if n := p.count("x@ok.test"); n != 1 {
		t.Fatalf("x stored %d times; retries must skip delivered recipients", n)
	}
	if p.count("gone@ok.test") != 0 {
		t.Fatal("permanent failure must not be stored")
	}
}

// Messages spooled before a crash are processed on the next start.
func TestServerRecoversSpoolOnStartup(t *testing.T) {
	dir := t.TempDir()
	// First "process": accepts but never runs workers (simulates a crash
	// right after the 250 reply).
	s1 := newTestServer(t, dir, &fakeProcessor{}, nil)
	for i := 0; i < 3; i++ {
		if _, err := s1.Accept("a@b.test", []string{fmt.Sprintf("r%d@ok.test", i)}, []byte(simpleMsg), ""); err != nil {
			t.Fatal(err)
		}
	}
	// An interrupted write from before the 250: .eml with no metadata.
	stale := filepath.Join(dir, "20200101T000000-deadbeef.eml")
	_ = os.WriteFile(stale, []byte("partial"), 0o600)
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(stale, old, old)

	p := &fakeProcessor{}
	s2 := newTestServer(t, dir, p, nil)
	stop := runServer(t, s2)
	defer stop()
	waitFor(t, func() bool { return p.count("r0@ok.test")+p.count("r1@ok.test")+p.count("r2@ok.test") == 3 })
	waitFor(t, func() bool { return spoolCount(t, dir) == 0 })
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("uncommitted spool file should be discarded")
	}
}

func TestServerQueueByteBudget(t *testing.T) {
	dir := t.TempDir()
	s := newTestServer(t, dir, &fakeProcessor{}, func(l *Limits) { l.QueueMaxBytes = 100; l.MaxSize = 50 })
	// Workers not running: the budget fills up.
	msg := []byte(strings.Repeat("x", 40))
	if _, err := s.Accept("a@b", []string{"r@ok.test"}, msg, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Accept("a@b", []string{"r@ok.test"}, msg, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Accept("a@b", []string{"r@ok.test"}, msg, ""); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("third message exceeds the 100-byte budget: want ErrQueueFull, got %v", err)
	}
	if spoolCount(t, dir) != 2 {
		t.Fatal("a rejected message must not be spooled")
	}
}

func TestServerGivesUpAfterMaxAge(t *testing.T) {
	dir := t.TempDir()
	p := &fakeProcessor{transient: map[string]int{"r@ok.test": 1 << 30}}
	s := newTestServer(t, dir, p, func(l *Limits) { l.SpoolMaxAge = time.Nanosecond })
	stop := runServer(t, s)
	defer stop()
	if _, err := s.Accept("a@b", []string{"r@ok.test"}, []byte(simpleMsg), ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		m, _ := filepath.Glob(filepath.Join(dir, "failed", "*.json"))
		return len(m) == 1
	})
	if spoolCount(t, dir) != 0 {
		t.Fatal("expired message must leave the active spool")
	}
}

// A message spooled under laxer limits (or one the parser chokes on) is
// stored as raw text instead of being parsed.
func TestServerFallsBackForHostileStructure(t *testing.T) {
	dir := t.TempDir()
	p := &fakeProcessor{}
	s := newTestServer(t, dir, p, nil)
	stop := runServer(t, s)
	defer stop()
	msg := nestedUnclosedMultipart(40)
	start := time.Now()
	if _, err := s.Accept("a@b", []string{"r@ok.test"}, msg, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return p.count("r@ok.test") == 1 })
	if time.Since(start) > 2*time.Second {
		t.Fatal("hostile message must not be handed to the parser")
	}
	if p.stored[0].BodyText != string(msg) {
		t.Fatal("fallback must keep the raw message")
	}
}

func TestServerRejectsWhenStopped(t *testing.T) {
	s := newTestServer(t, t.TempDir(), &fakeProcessor{}, nil)
	s.stopped.Store(true)
	if _, err := s.Accept("a@b", []string{"r@ok.test"}, []byte("x"), ""); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("want ErrUnavailable, got %v", err)
	}
}

func TestRetryDelayBacksOff(t *testing.T) {
	s := newTestServer(t, t.TempDir(), &fakeProcessor{}, func(l *Limits) { l.SpoolRetryInterval = time.Minute })
	if s.retryDelay(1) != time.Minute || s.retryDelay(3) != 4*time.Minute || s.retryDelay(50) != time.Hour {
		t.Fatalf("delays: %v %v %v", s.retryDelay(1), s.retryDelay(3), s.retryDelay(50))
	}
}

// drainQueue processes every queued job on the calling goroutine, the way
// a worker would, and returns how many there were.
func drainQueue(s *Server) int {
	n := 0
	for {
		select {
		case job := <-s.queue:
			s.processJob(0, job)
			n++
		default:
			return n
		}
	}
}

// A scan that lists the spool right after Accept commits a message, before
// Accept queues it, must not queue it a second time. Accept used to claim
// the message only after the commit, so the scan claimed it too and two
// workers stored it twice and raced on its metadata (the CI failure of
// TestServerRetriesTransientFailuresWithoutDuplicates).
func TestAcceptedMessageIsNotQueuedAgainByConcurrentScan(t *testing.T) {
	dir := t.TempDir()
	p := &fakeProcessor{transient: map[string]int{"y@ok.test": 1}}
	s := newTestServer(t, dir, p, nil)
	scanned := false
	s.afterSpoolWrite = func(string) {
		if spoolCount(t, dir) != 1 {
			t.Fatal("the message must be committed when the hook runs")
		}
		s.scanSpool(true)
		scanned = true
	}
	if _, err := s.Accept("a@b.test", []string{"x@ok.test", "y@ok.test"}, []byte(simpleMsg), ""); err != nil {
		t.Fatal(err)
	}
	if !scanned {
		t.Fatal("hook did not run")
	}
	if n := len(s.queue); n != 1 {
		t.Fatalf("message queued %d times, want once", n)
	}
	drainQueue(s)
	s.now = func() time.Time { return time.Now().Add(time.Hour) }
	s.scanSpool(false)
	drainQueue(s)
	if p.count("x@ok.test") != 1 || p.count("y@ok.test") != 1 || spoolCount(t, dir) != 0 {
		t.Fatalf("x=%d y=%d spooled=%d, want 1 1 0", p.count("x@ok.test"), p.count("y@ok.test"), spoolCount(t, dir))
	}
}

// A scan's listing can be stale by the time it claims a message: the job
// that owned it may have stored some recipients and scheduled a retry in
// between. The scan must act on the message's current metadata, not the
// listed copy, or it queues the message early and re-delivers recipients
// that were already stored.
func TestScanActsOnCurrentMetadataNotItsListing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		advance time.Duration // clock moved after the owner finishes
		queued  int
	}{
		{"retry not yet due", 0, 0},
		{"retry due", time.Hour, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := &fakeProcessor{transient: map[string]int{"y@ok.test": 1}}
			s := newTestServer(t, dir, p, nil)
			clock := time.Now()
			s.now = func() time.Time { return clock }
			if _, err := s.Accept("a@b.test", []string{"x@ok.test", "y@ok.test"}, []byte(simpleMsg), ""); err != nil {
				t.Fatal(err)
			}
			first := <-s.queue

			// The scan lists the message (it is not owned for a moment, as
			// between a job finishing and the next claim)...
			s.unclaim(first.meta.ID)
			s.afterSpoolList = func() {
				s.afterSpoolList = nil
				// ...and before it claims it, the first attempt runs to
				// completion: x is stored, y is scheduled for a retry.
				s.claim(first.meta.ID)
				s.processJob(0, first)
				clock = clock.Add(tc.advance)
			}
			s.scanSpool(false)

			if n := len(s.queue); n != tc.queued {
				t.Fatalf("queued %d, want %d", n, tc.queued)
			}
			if tc.queued == 1 {
				job := <-s.queue
				if fmt.Sprint(job.meta.Delivered) != "[x@ok.test]" || job.meta.Attempts != 1 {
					t.Fatalf("queued the listed copy, not the current one: %+v", job.meta)
				}
				s.processJob(0, job)
			}
			clock = clock.Add(time.Hour)
			s.scanSpool(false)
			drainQueue(s)
			if p.count("x@ok.test") != 1 || p.count("y@ok.test") != 1 || spoolCount(t, dir) != 0 {
				t.Fatalf("x=%d y=%d spooled=%d, want 1 1 0", p.count("x@ok.test"), p.count("y@ok.test"), spoolCount(t, dir))
			}
		})
	}
}

// Many messages with failing recipients, accepted from several goroutines
// while the server retries them and extra scans run alongside its own:
// every recipient is stored exactly once, and nothing is parked or left in
// the spool.
func TestServerStressStoresEachRecipientExactlyOnce(t *testing.T) {
	dir := t.TempDir()
	const senders, perSender, rcpts = 4, 10, 3
	p := &fakeProcessor{transient: map[string]int{}}
	addr := func(sender, msg, r int) string { return fmt.Sprintf("r%d-%d-%d@ok.test", sender, msg, r) }
	for i := 0; i < senders; i++ {
		for j := 0; j < perSender; j++ {
			for r := 0; r < rcpts; r++ {
				p.transient[addr(i, j, r)] = (i + j + r) % 3 // 0-2 transient failures
			}
		}
	}
	s := newTestServer(t, dir, p, func(l *Limits) {
		l.Workers = 4
		l.SpoolRetryInterval = time.Millisecond
	})
	stop := runServer(t, s)
	defer stop()

	done := make(chan struct{})
	var scanners sync.WaitGroup
	for k := 0; k < 2; k++ {
		scanners.Add(1)
		go func() {
			defer scanners.Done()
			for {
				select {
				case <-done:
					return
				default:
					s.scanSpool(false)
				}
			}
		}()
	}
	var accepts sync.WaitGroup
	for i := 0; i < senders; i++ {
		accepts.Add(1)
		go func(i int) {
			defer accepts.Done()
			for j := 0; j < perSender; j++ {
				to := make([]string, rcpts)
				for r := range to {
					to[r] = addr(i, j, r)
				}
				for {
					_, err := s.Accept("a@b.test", to, []byte(simpleMsg), "")
					if err == nil {
						break
					}
					if !errors.Is(err, ErrQueueFull) {
						t.Error(err)
						return
					}
					time.Sleep(time.Millisecond)
				}
			}
		}(i)
	}
	accepts.Wait()
	waitFor(t, func() bool { return spoolCount(t, dir) == 0 })
	close(done)
	scanners.Wait()

	for i := 0; i < senders; i++ {
		for j := 0; j < perSender; j++ {
			for r := 0; r < rcpts; r++ {
				if n := p.count(addr(i, j, r)); n != 1 {
					t.Errorf("%s stored %d times, want 1", addr(i, j, r), n)
				}
			}
		}
	}
	if parked, _ := filepath.Glob(filepath.Join(dir, "failed", "*")); len(parked) != 0 {
		t.Fatalf("messages parked as failed: %v", parked)
	}
}

// A scan neither returns nor cleans up the files of a message a worker
// owns: while MoveToFailed has moved the .eml but not yet the .json, the
// metadata looks orphaned and used to be deleted.
func TestSpoolListSkipsOwnedMessages(t *testing.T) {
	dir := t.TempDir()
	sp, err := OpenSpool(dir)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := sp.Write(SpoolMeta{From: "a@b.test", Recipients: []string{"r@ok.test"}}, []byte(simpleMsg))
	if err != nil {
		t.Fatal(err)
	}
	// Halfway through MoveToFailed.
	if err := os.Rename(sp.emlPath(meta.ID), filepath.Join(dir, "failed", meta.ID+".eml")); err != nil {
		t.Fatal(err)
	}
	metas, err := sp.List(func(id string) bool { return id == meta.ID })
	if err != nil || len(metas) != 0 {
		t.Fatalf("owned message listed: %+v %v", metas, err)
	}
	if _, err := os.Stat(sp.metaPath(meta.ID)); err != nil {
		t.Fatalf("an owned message's metadata must not be cleaned up: %v", err)
	}
	if _, err := sp.List(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sp.metaPath(meta.ID)); !os.IsNotExist(err) {
		t.Fatal("unowned orphaned metadata is still cleaned up")
	}
}

// A crash after a recipient is stored but before the spool records it: the
// next start replays the recipient with the message's delivery key, and an
// idempotent processor (Handler.Process is one, see
// TestIntegration_SMTPDelivery_DeliveryKeyStoresOnce) keeps a single copy.
func TestServerReplayAfterCrashCarriesDeliveryKey(t *testing.T) {
	dir := t.TempDir()
	p := &fakeProcessor{dedupe: true}

	s1 := newTestServer(t, dir, p, nil)
	if _, err := s1.Accept("a@b.test", []string{"x@ok.test", "y@ok.test"}, []byte(simpleMsg), ""); err != nil {
		t.Fatal(err)
	}
	job := <-s1.queue
	if len(job.meta.DeliveryKey) != 32 {
		t.Fatalf("spooled message has no delivery key: %+v", job.meta)
	}
	// The first process stores x, then dies before updating the spool.
	if err := p.Process(context.Background(), &InboundEmail{To: "x@ok.test", DeliveryKey: job.meta.DeliveryKey}); err != nil {
		t.Fatal(err)
	}

	s2 := newTestServer(t, dir, p, nil)
	stop := runServer(t, s2)
	defer stop()
	waitFor(t, func() bool { return spoolCount(t, dir) == 0 })
	if p.count("x@ok.test") != 1 || p.count("y@ok.test") != 1 {
		t.Fatalf("x=%d y=%d, want 1 1", p.count("x@ok.test"), p.count("y@ok.test"))
	}
	for _, e := range p.stored {
		if e.DeliveryKey != job.meta.DeliveryKey {
			t.Fatalf("replay for %s carried key %q, want the spooled one", e.To, e.DeliveryKey)
		}
	}
}

func TestDeliveryEmailIDIsStablePerKeyAndRecipient(t *testing.T) {
	a := deliveryEmailID("k1", "x@ok.test")
	if a != deliveryEmailID("k1", "x@ok.test") {
		t.Fatal("same key and recipient must give the same ID")
	}
	for _, other := range []uuidPair{{"k1", "y@ok.test"}, {"k2", "x@ok.test"}, {"k1x", "@ok.test"}} {
		if deliveryEmailID(other.key, other.rcpt) == a {
			t.Fatalf("%+v collides with (k1, x@ok.test)", other)
		}
	}
	k1, k2 := newDeliveryKey(), newDeliveryKey()
	if len(k1) != 32 || k1 == k2 {
		t.Fatalf("delivery keys must be 128 random bits: %q %q", k1, k2)
	}
}

type uuidPair struct{ key, rcpt string }
