package mailer

import (
	"bytes"
	"context"
	"crypto/tls"
	"embed"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/bgtask"
	"github.com/amjaradat01/burnerbyte/internal/config"
)

//go:embed templates/*.html
var templateFS embed.FS

type Mailer struct {
	mu        sync.RWMutex
	cfg       config.MailerConfig
	templates *template.Template
}

func New(cfg config.MailerConfig) (*Mailer, error) {
	tmpl, err := template.ParseFS(templateFS, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse email templates: %w", err)
	}
	return &Mailer{cfg: cfg, templates: tmpl}, nil
}

func (m *Mailer) getConfig() config.MailerConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

func (m *Mailer) isConfigured() bool {
	return m.getConfig().Host != ""
}

// Default bounds for one outbound message. A relay that accepts the TCP
// connection and then never speaks (or stalls mid-DATA) used to hold the
// sending goroutine forever; with these the worst case is bounded.
const (
	DefaultDialTimeout = 10 * time.Second
	DefaultSendTimeout = 30 * time.Second
)

func (t *mailerTimeouts) normalize() {
	if t.dial <= 0 {
		t.dial = DefaultDialTimeout
	}
	if t.send <= 0 {
		t.send = DefaultSendTimeout
	}
}

type mailerTimeouts struct{ dial, send time.Duration }

func timeoutsFor(cfg config.MailerConfig) mailerTimeouts {
	t := mailerTimeouts{dial: cfg.DialTimeout, send: cfg.SendTimeout}
	t.normalize()
	return t
}

// Send renders and sends a message with a background context bounded by the
// configured send timeout. Prefer SendContext when a context is available,
// or SendAsync from request handlers.
func (m *Mailer) Send(to, subject, templateName string, data any) error {
	t := timeoutsFor(m.getConfig())
	ctx, cancel := context.WithTimeout(context.Background(), t.send)
	defer cancel()
	return m.SendContext(ctx, to, subject, templateName, data)
}

// SendAsync sends in a background task (see package bgtask, which lets
// shutdown wait for it) with a context detached from any request (a request context is cancelled as soon as the response is
// written, which would abort the send) but still bounded by the send
// timeout. Failures are logged; label identifies the message kind in logs.
func (m *Mailer) SendAsync(label, to, subject, templateName string, data any) {
	bgtask.Go("mail:"+label, func(ctx context.Context) {
		if err := m.SendContext(ctx, to, subject, templateName, data); err != nil {
			slog.Error("mailer: async send failed", "kind", label, "to", to, "error", err)
		}
	})
}

// SendContext renders the template and delivers the message. The whole
// exchange — dial, TLS handshake, every SMTP command and the DATA transfer —
// is bounded by ctx and by the configured dial/send timeouts, whichever is
// sooner, and cancelling ctx aborts an in-flight send.
func (m *Mailer) SendContext(ctx context.Context, to, subject, templateName string, data any) error {
	// Sanitize CRLF to prevent header injection
	subject = strings.ReplaceAll(subject, "\r", "")
	subject = strings.ReplaceAll(subject, "\n", "")
	to = strings.ReplaceAll(to, "\r", "")
	to = strings.ReplaceAll(to, "\n", "")

	var body bytes.Buffer
	if err := m.templates.ExecuteTemplate(&body, templateName, data); err != nil {
		return fmt.Errorf("execute template %s: %w", templateName, err)
	}

	cfg := m.getConfig()
	if cfg.Host == "" {
		slog.Info("mailer not configured, logging email",
			"to", to, "subject", subject, "body_preview", truncate(body.String(), 200))
		return nil
	}

	// RFC 5322 compliant headers including Date and Message-ID
	msgID := fmt.Sprintf("<%d.%s@burnerbyte>", time.Now().UnixNano(), to)
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=UTF-8\r\n\r\n%s",
		cfg.From, to, subject, time.Now().Format(time.RFC1123Z), msgID, body.String())

	var auth smtp.Auth
	if cfg.Username != "" {
		auth = smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
	}
	return deliver(ctx, cfg, auth, cfg.From, to, []byte(msg))
}

// deliver performs one SMTP transaction. With cfg.TLS the connection is TLS
// from the first byte (SMTPS); otherwise it is plaintext and upgraded with
// STARTTLS when the server offers it, which is what smtp.SendMail did.
func deliver(ctx context.Context, cfg config.MailerConfig, auth smtp.Auth, from, to string, msg []byte) error {
	t := timeoutsFor(cfg)
	ctx, cancel := context.WithTimeout(ctx, t.send)
	defer cancel()

	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	dialer := &net.Dialer{Timeout: t.dial}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("dial %s: %w", addr, err)
	}
	// One absolute deadline for every read and write on the connection, and
	// an explicit close if the caller cancels before it is reached.
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	tlsCfg := &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}
	if cfg.TLS {
		tlsConn := tls.Client(conn, tlsCfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return fmt.Errorf("tls handshake: %w", err)
		}
		conn = tlsConn
	}

	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp client: %w", ctxErr(ctx, err))
	}
	defer client.Close() //nolint:errcheck

	if !cfg.TLS {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("starttls: %w", ctxErr(ctx, err))
			}
		}
	}
	if auth != nil {
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth: %w", ctxErr(ctx, err))
		}
	}
	if err := client.Mail(from); err != nil {
		return fmt.Errorf("mail from: %w", ctxErr(ctx, err))
	}
	if err := client.Rcpt(to); err != nil {
		return fmt.Errorf("rcpt to: %w", ctxErr(ctx, err))
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("data: %w", ctxErr(ctx, err))
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("write body: %w", ctxErr(ctx, err))
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("end data: %w", ctxErr(ctx, err))
	}
	if err := client.Quit(); err != nil {
		// The message was accepted at end-of-DATA; a failed QUIT is not a
		// delivery failure.
		slog.Debug("mailer: quit failed after successful send", "error", err)
	}
	return nil
}

// ctxErr prefers the context's error when the context ended, so callers see
// "context deadline exceeded" instead of an opaque "use of closed network
// connection" produced by the cancellation closing the socket.
func ctxErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%w (%v)", ctx.Err(), err)
	}
	return err
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func HumanDuration(d time.Duration) string {
	if h := int(d.Hours()); h >= 24 && h%24 == 0 {
		days := h / 24
		if days == 1 {
			return "1 day"
		}
		return fmt.Sprintf("%d days", days)
	} else if h > 0 {
		if h == 1 {
			return "1 hour"
		}
		return fmt.Sprintf("%d hours", h)
	}
	m := int(d.Minutes())
	if m == 1 {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", m)
}

func (m *Mailer) Reconfigure(cfg config.MailerConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cfg = cfg
}

// Config returns a snapshot of the mailer's current configuration (including the
// password). It is the live source of truth after any Reconfigure, so callers
// should read it rather than the boot-time cfg.Mailer.
func (m *Mailer) Config() config.MailerConfig {
	return m.getConfig()
}
