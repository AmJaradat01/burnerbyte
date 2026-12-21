package mailer

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/config"
)

// fakeRelay is a minimal SMTP server: it greets (unless silent), answers
// every command, and records the DATA it receives.
type fakeRelay struct {
	ln     net.Listener
	silent bool // accept and never speak

	mu   sync.Mutex
	data []string
	rcpt []string
}

func startRelay(t *testing.T, silent bool) *fakeRelay {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeRelay{ln: ln, silent: silent}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go r.serve(c)
		}
	}()
	return r
}

func (r *fakeRelay) port() int { return r.ln.Addr().(*net.TCPAddr).Port }

func (r *fakeRelay) serve(c net.Conn) {
	defer c.Close()
	if r.silent {
		// Hold the connection open without a greeting until the client gives up.
		_, _ = c.Read(make([]byte, 1))
		return
	}
	br := bufio.NewReader(c)
	w := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
	w("220 fake ESMTP")
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			w("250-fake")
			w("250 8BITMIME")
		case strings.HasPrefix(cmd, "MAIL"):
			w("250 ok")
		case strings.HasPrefix(cmd, "RCPT"):
			r.mu.Lock()
			r.rcpt = append(r.rcpt, strings.TrimSpace(line))
			r.mu.Unlock()
			w("250 ok")
		case cmd == "DATA":
			w("354 go")
			var b strings.Builder
			for {
				l, err := br.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			r.mu.Lock()
			r.data = append(r.data, b.String())
			r.mu.Unlock()
			w("250 queued")
		case cmd == "QUIT":
			w("221 bye")
			return
		default:
			w("250 ok")
		}
	}
}

func newTestMailer(t *testing.T, port int, send time.Duration) *Mailer {
	t.Helper()
	m, err := New(config.MailerConfig{
		Host: "127.0.0.1", Port: port, From: "noreply@test.local",
		DialTimeout: time.Second, SendTimeout: send,
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSendContextDelivers(t *testing.T) {
	r := startRelay(t, false)
	m := newTestMailer(t, r.port(), 5*time.Second)
	err := m.SendContext(context.Background(), "user@example.test", "Hello\r\nBcc: evil@x", "invite.html", map[string]string{
		"OrgName": "Acme", "InviterName": "Bob", "AcceptURL": "https://x/invite", "ExpiresIn": "2 days",
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.data) != 1 {
		t.Fatalf("relay received %d messages, want 1", len(r.data))
	}
	if !strings.Contains(r.data[0], "To: user@example.test\r\n") {
		t.Errorf("missing To header in %q", r.data[0])
	}
	if strings.Contains(r.data[0], "\r\nBcc:") {
		t.Error("CRLF in the subject must not inject a header")
	}
}

func TestSendContextBoundedBySilentRelay(t *testing.T) {
	r := startRelay(t, true)
	m := newTestMailer(t, r.port(), 200*time.Millisecond)
	start := time.Now()
	err := m.SendContext(context.Background(), "user@example.test", "s", "invite.html", map[string]string{})
	if err == nil {
		t.Fatal("a relay that never greets must make the send fail")
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("send took %v; the send timeout did not bound it", el)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Logf("error (informational): %v", err)
	}
}

func TestSendContextHonoursCancellation(t *testing.T) {
	r := startRelay(t, true)
	m := newTestMailer(t, r.port(), time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	start := time.Now()
	err := m.SendContext(ctx, "user@example.test", "s", "invite.html", map[string]string{})
	if err == nil {
		t.Fatal("cancelled send must fail")
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("cancellation took %v to take effect", el)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled in the chain, got %v", err)
	}
}

func TestDialTimeoutUnreachable(t *testing.T) {
	// A port with nothing listening fails fast; the point is that it fails
	// with an error rather than hanging.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	m := newTestMailer(t, port, time.Second)
	if err := m.SendContext(context.Background(), "u@x.test", "s", "invite.html", map[string]string{}); err == nil {
		t.Fatal("expected a dial error")
	}
}

func TestSendUnconfiguredLogsOnly(t *testing.T) {
	m, err := New(config.MailerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SendContext(context.Background(), "u@x.test", "s", "invite.html", map[string]string{}); err != nil {
		t.Fatalf("unconfigured mailer should log and succeed, got %v", err)
	}
}

func TestSendAsyncReturnsImmediately(t *testing.T) {
	r := startRelay(t, true)
	m := newTestMailer(t, r.port(), 300*time.Millisecond)
	start := time.Now()
	m.SendAsync("test", "u@x.test", "s", "invite.html", map[string]string{})
	if el := time.Since(start); el > 50*time.Millisecond {
		t.Fatalf("SendAsync blocked the caller for %v", el)
	}
	time.Sleep(500 * time.Millisecond) // let the background send time out cleanly
}
