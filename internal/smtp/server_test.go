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
}

func (f *fakeProcessor) Process(_ context.Context, e *InboundEmail) error {
	f.mu.Lock()
	defer f.mu.Unlock()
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
