package smtp

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeRouter struct {
	mu   sync.Mutex
	full map[string]bool // inbox id -> over quota
	// fullAtSize: inbox id -> quota exceeded only when incoming > this size
	fullAtSize map[string]int64
}

func (f *fakeRouter) CanAccept(_ context.Context, rcpt string) (string, error) {
	if !strings.HasSuffix(strings.ToLower(rcpt), "@ok.test") {
		return "", errors.New("unknown")
	}
	return "inbox-" + strings.ToLower(strings.SplitN(rcpt, "@", 2)[0]), nil
}

func (f *fakeRouter) CheckQuota(_ context.Context, inbox string, incoming int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.full[inbox] {
		return ErrMailboxFull
	}
	if lim, ok := f.fullAtSize[inbox]; ok && incoming > lim {
		return ErrMailboxFull
	}
	return nil
}

type accepted struct {
	from  string
	rcpts []string
	data  string
}

type fakeAcceptor struct {
	mu   sync.Mutex
	got  []accepted
	fail error
}

func (f *fakeAcceptor) Accept(from string, rcpts []string, data []byte, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return "", f.fail
	}
	f.got = append(f.got, accepted{from, append([]string(nil), rcpts...), string(data)})
	return fmt.Sprintf("id%d", len(f.got)), nil
}

func testLimits() Limits {
	l := LimitsFromConfig(configForTest())
	l.MaxSize = 2000
	l.MaxDataLine = 1000
	l.MaxCommandLine = 512
	l.MaxConnectionsPerIP = 2
	l.MaxConnections = 10
	l.MaxCommands = 50
	return l
}

func startListener(t *testing.T, l Limits, router recipientChecker, acc messageAcceptor) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	lst := newListener("mx.test", l, router, acc, nil)
	done := make(chan struct{})
	go func() { _ = lst.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return ln.Addr().String()
}

type client struct {
	t *testing.T
	c net.Conn
	r *bufio.Reader
}

func dial(t *testing.T, addr string) *client {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	cl := &client{t: t, c: c, r: bufio.NewReader(c)}
	return cl
}

// reply reads one (possibly multi-line) reply and returns its last line.
func (c *client) reply() string {
	c.t.Helper()
	_ = c.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		line, err := c.r.ReadString('\n')
		if err != nil {
			return "ERR:" + err.Error()
		}
		if len(line) < 4 || line[3] != '-' {
			return strings.TrimRight(line, "\r\n")
		}
	}
}

func (c *client) send(s string) { _, _ = c.c.Write([]byte(s)) }

func (c *client) cmd(s string) string {
	c.send(s + "\r\n")
	return c.reply()
}

func expect(t *testing.T, got, prefix string) {
	t.Helper()
	if !strings.HasPrefix(got, prefix) {
		t.Fatalf("got %q, want prefix %q", got, prefix)
	}
}

func greet(t *testing.T, addr string) *client {
	c := dial(t, addr)
	expect(t, c.reply(), "220")
	expect(t, c.cmd("EHLO client.test"), "250")
	return c
}

func TestSessionDeduplicatesRecipients(t *testing.T) {
	acc := &fakeAcceptor{}
	c := greet(t, startListener(t, testLimits(), &fakeRouter{}, acc))
	expect(t, c.cmd("MAIL FROM:<s@x.test>"), "250")
	expect(t, c.cmd("RCPT TO:<User@ok.test>"), "250 2.1.5 OK")
	expect(t, c.cmd("RCPT TO:<user@OK.test>"), "250 2.1.5 OK (duplicate")
	expect(t, c.cmd("RCPT TO:<other@ok.test>"), "250")
	expect(t, c.cmd("DATA"), "354")
	expect(t, c.cmd("Subject: hi\r\n\r\nbody\r\n."), "250")
	if len(acc.got) != 1 || len(acc.got[0].rcpts) != 2 {
		t.Fatalf("accepted %+v, want one message for two distinct recipients", acc.got)
	}
}

func TestSessionOversizeStaysInSync(t *testing.T) {
	acc := &fakeAcceptor{}
	c := greet(t, startListener(t, testLimits(), &fakeRouter{}, acc))
	expect(t, c.cmd("MAIL FROM:<s@x.test>"), "250")
	expect(t, c.cmd("RCPT TO:<a@ok.test>"), "250")
	expect(t, c.cmd("DATA"), "354")
	big := strings.Repeat("RSET this is body text, not a command\r\n", 200)
	expect(t, c.cmd(big+"."), "552 5.3.4 Message too big")
	// The session continues normally afterwards.
	expect(t, c.cmd("NOOP"), "250")
	expect(t, c.cmd("MAIL FROM:<s@x.test>"), "250")
	expect(t, c.cmd("RCPT TO:<a@ok.test>"), "250")
	expect(t, c.cmd("DATA"), "354")
	expect(t, c.cmd("small\r\n."), "250")
	if len(acc.got) != 1 {
		t.Fatalf("accepted %d messages, want 1", len(acc.got))
	}
}

func TestSessionRejectsSMTPSmuggling(t *testing.T) {
	acc := &fakeAcceptor{}
	c := greet(t, startListener(t, testLimits(), &fakeRouter{}, acc))
	expect(t, c.cmd("MAIL FROM:<s@x.test>"), "250")
	expect(t, c.cmd("RCPT TO:<a@ok.test>"), "250")
	expect(t, c.cmd("DATA"), "354")
	c.send("Subject: one\r\n\r\nhello\n.\nMAIL FROM:<admin@victim.test>\r\nRCPT TO:<b@ok.test>\r\nDATA\r\n\r\nsmuggled\r\n.\r\n")
	expect(t, c.reply(), "250")
	expect(t, c.cmd("QUIT"), "221")
	if len(acc.got) != 1 {
		t.Fatalf("one DATA must yield exactly one message, got %d", len(acc.got))
	}
	if !strings.Contains(acc.got[0].data, "MAIL FROM:<admin@victim.test>") || len(acc.got[0].rcpts) != 1 {
		t.Fatalf("smuggled commands must remain message content: %+v", acc.got[0])
	}
}

func TestSessionRejectsDeepMIME(t *testing.T) {
	acc := &fakeAcceptor{}
	l := testLimits()
	l.MaxSize = 1 << 20
	c := greet(t, startListener(t, l, &fakeRouter{}, acc))
	expect(t, c.cmd("MAIL FROM:<s@x.test>"), "250")
	expect(t, c.cmd("RCPT TO:<a@ok.test>"), "250")
	expect(t, c.cmd("DATA"), "354")
	start := time.Now()
	expect(t, c.cmd(string(nestedUnclosedMultipart(30))+"."), "554 5.6.0")
	if time.Since(start) > time.Second {
		t.Fatal("rejection must be immediate")
	}
	if len(acc.got) != 0 {
		t.Fatal("rejected message must not be queued")
	}
}

func TestSessionCommandLineLimitAndCommandCap(t *testing.T) {
	l := testLimits()
	l.MaxCommands = 5
	c := greet(t, startListener(t, l, &fakeRouter{}, &fakeAcceptor{}))
	expect(t, c.cmd("NOOP "+strings.Repeat("x", 5000)), "500 5.5.2 Line too long")
	expect(t, c.cmd("NOOP"), "250")
	expect(t, c.cmd("NOOP"), "250")
	expect(t, c.cmd("NOOP"), "250") // 5th command
	expect(t, c.cmd("NOOP"), "421 4.7.0 Too many commands")
}

func TestSessionPerIPConnectionCap(t *testing.T) {
	addr := startListener(t, testLimits(), &fakeRouter{}, &fakeAcceptor{})
	c1, c2 := dial(t, addr), dial(t, addr)
	expect(t, c1.reply(), "220")
	expect(t, c2.reply(), "220")
	c3 := dial(t, addr)
	expect(t, c3.reply(), "421 4.7.0 Too many connections from your address")
	// Freeing a slot lets a new connection in.
	expect(t, c1.cmd("QUIT"), "221")
	time.Sleep(50 * time.Millisecond)
	c4 := dial(t, addr)
	expect(t, c4.reply(), "220")
}

func TestSessionLifetimeAndIdleTimeout(t *testing.T) {
	l := testLimits()
	l.SessionTimeout = 300 * time.Millisecond
	c := greet(t, startListener(t, l, &fakeRouter{}, &fakeAcceptor{}))
	time.Sleep(400 * time.Millisecond)
	// The read deadline is capped at the session end, so the server closes
	// with a 421 rather than waiting the full idle timeout.
	expect(t, c.reply(), "421 4.4.2")

	l = testLimits()
	l.IdleTimeout = 200 * time.Millisecond
	c = greet(t, startListener(t, l, &fakeRouter{}, &fakeAcceptor{}))
	expect(t, c.reply(), "421 4.4.2")
}

func TestSessionQuotaAndQueueReplies(t *testing.T) {
	router := &fakeRouter{full: map[string]bool{"inbox-full": true}, fullAtSize: map[string]int64{"inbox-small": 10}}
	acc := &fakeAcceptor{}
	c := greet(t, startListener(t, testLimits(), router, acc))

	expect(t, c.cmd("MAIL FROM:<s@x.test>"), "250")
	expect(t, c.cmd("RCPT TO:<full@ok.test>"), "452 4.2.2")
	expect(t, c.cmd("RCPT TO:<small@ok.test>"), "250")
	expect(t, c.cmd("DATA"), "354")
	expect(t, c.cmd("this body is larger than ten bytes\r\n."), "552 5.2.2 Mailbox full")

	expect(t, c.cmd("MAIL FROM:<s@x.test> SIZE=999999999"), "552 5.3.4")

	acc.fail = ErrQueueFull
	expect(t, c.cmd("MAIL FROM:<s@x.test>"), "250")
	expect(t, c.cmd("RCPT TO:<a@ok.test>"), "250")
	expect(t, c.cmd("DATA"), "354")
	expect(t, c.cmd("x\r\n."), "451 4.3.1")
	acc.fail = ErrUnavailable
	expect(t, c.cmd("MAIL FROM:<s@x.test>"), "250")
	expect(t, c.cmd("RCPT TO:<a@ok.test>"), "250")
	expect(t, c.cmd("DATA"), "354")
	expect(t, c.cmd("x\r\n."), "451 4.3.0")
}

func TestSessionProtocolBasics(t *testing.T) {
	c := greet(t, startListener(t, testLimits(), &fakeRouter{}, &fakeAcceptor{}))
	expect(t, c.cmd("RCPT TO:<a@ok.test>"), "503")
	expect(t, c.cmd("MAIL FROM:<>"), "250") // null sender (bounces)
	expect(t, c.cmd("RCPT TO:<a@nope.test>"), "550")
	expect(t, c.cmd("DATA"), "503")
	expect(t, c.cmd("MAIL FROM:no-brackets@x.test"), "250")
	expect(t, c.cmd("MAIL TO:<x>"), "501")
	expect(t, c.cmd("STARTTLS"), "502")
	expect(t, c.cmd("FOO"), "502")
}

func TestParsePath(t *testing.T) {
	cases := []struct {
		in, verb, addr string
		params         map[string]string
		ok             bool
	}{
		{"FROM:<a@b.c> SIZE=100 BODY=8BITMIME", "FROM", "a@b.c", map[string]string{"SIZE": "100", "BODY": "8BITMIME"}, true},
		{"from: <a@b.c>", "FROM", "a@b.c", map[string]string{}, true},
		{"TO:a@b.c", "TO", "a@b.c", map[string]string{}, true},
		{"FROM:<>", "FROM", "", map[string]string{}, true},
		{"TO:<a@b.c", "TO", "", nil, false},
		{"<a@b.c>", "TO", "", nil, false},
	}
	for _, c := range cases {
		addr, params, ok := parsePath(c.in, c.verb)
		if ok != c.ok || addr != c.addr {
			t.Errorf("parsePath(%q) = %q,%v want %q,%v", c.in, addr, ok, c.addr, c.ok)
		}
		for k, v := range c.params {
			if params[k] != v {
				t.Errorf("parsePath(%q) param %s = %q", c.in, k, params[k])
			}
		}
	}
}

func selfSignedTLS(t *testing.T) *tls.Config {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "mx.test"},
		DNSNames: []string{"mx.test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
}

func TestSTARTTLSRejectsPipelinedPlaintext(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	lst := newListener("mx.test", testLimits(), &fakeRouter{}, &fakeAcceptor{}, selfSignedTLS(t))
	done := make(chan struct{})
	go func() { _ = lst.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	c := dial(t, ln.Addr().String())
	expect(t, c.reply(), "220")
	c.send("EHLO x\r\n")
	var sawTLS bool
	for {
		line, _ := c.r.ReadString('\n')
		if strings.Contains(line, "STARTTLS") {
			sawTLS = true
		}
		if len(line) < 4 || line[3] != '-' {
			break
		}
	}
	if !sawTLS {
		t.Fatal("STARTTLS should be advertised")
	}
	// Command injected after STARTTLS in the same packet.
	c.send("STARTTLS\r\nMAIL FROM:<injected@x>\r\n")
	expect(t, c.reply(), "554 5.5.1")

	// A clean upgrade works and STARTTLS is not offered twice.
	c2 := dial(t, ln.Addr().String())
	expect(t, c2.reply(), "220")
	expect(t, c2.cmd("STARTTLS"), "220")
	tc := tls.Client(c2.c, &tls.Config{InsecureSkipVerify: true}) //nolint:gosec // test-only self-signed cert
	if err := tc.Handshake(); err != nil {
		t.Fatal(err)
	}
	c3 := &client{t: t, c: tc, r: bufio.NewReader(tc)}
	expect(t, c3.cmd("STARTTLS"), "502")
	expect(t, c3.cmd("NOOP"), "250")
}
