package smtp

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// recipientChecker validates recipients and per-inbox quotas; *Router
// implements it.
type recipientChecker interface {
	CanAccept(ctx context.Context, rcpt string) (string, error)
	CheckQuota(ctx context.Context, inboxID string, incoming int64) error
}

// messageAcceptor durably queues an accepted message; *Server implements it.
type messageAcceptor interface {
	Accept(from string, rcpts []string, data []byte, remoteIP string) (string, error)
}

// Listener accepts inbound SMTP connections and runs the protocol. It reads
// the message, applies every size, structure and quota limit, and hands the
// raw message to the Server, which makes it durable before 250 is sent.
// Parsing happens later, in the Server's workers.
type Listener struct {
	router    recipientChecker
	acceptor  messageAcceptor
	limits    Limits
	ln        net.Listener
	hostname  string
	connSem   chan struct{}
	wg        sync.WaitGroup
	tlsConfig *tls.Config

	ipMu    sync.Mutex
	ipConns map[string]int
}

func NewListener(server *Server, router *Router) *Listener {
	var tlsCfg *tls.Config
	if server.cfg.TLSCert != "" && server.cfg.TLSKey != "" {
		cert, err := tls.LoadX509KeyPair(server.cfg.TLSCert, server.cfg.TLSKey)
		if err != nil {
			slog.Error("smtp: failed to load TLS cert", "error", err)
		} else {
			tlsCfg = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		}
	}
	return newListener(server.cfg.Hostname, server.limits, router, server, tlsCfg)
}

func newListener(hostname string, limits Limits, router recipientChecker, acceptor messageAcceptor, tlsCfg *tls.Config) *Listener {
	return &Listener{
		router:    router,
		acceptor:  acceptor,
		limits:    limits,
		hostname:  hostname,
		connSem:   make(chan struct{}, limits.MaxConnections),
		tlsConfig: tlsCfg,
		ipConns:   map[string]int{},
	}
}

// ListenAndServe starts the SMTP listener. It blocks until ctx is cancelled.
func (l *Listener) ListenAndServe(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("smtp listen on %s: %w", addr, err)
	}
	return l.Serve(ctx, ln)
}

// Serve accepts connections on ln until ctx is cancelled.
func (l *Listener) Serve(ctx context.Context, ln net.Listener) error {
	l.ln = ln
	slog.Info("smtp listener started", "addr", ln.Addr().String(), "hostname", l.hostname,
		"max_connections", l.limits.MaxConnections, "max_connections_per_ip", l.limits.MaxConnectionsPerIP)

	go func() {
		<-ctx.Done()
		ln.Close() //nolint:errcheck
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				l.wg.Wait()
				slog.Info("smtp listener stopped")
				return nil
			default:
				slog.Error("smtp accept error", "error", err)
				time.Sleep(50 * time.Millisecond)
				continue
			}
		}
		ip := remoteIP(conn)
		select {
		case l.connSem <- struct{}{}:
		default:
			rejectConn(conn, "421 4.7.0 Too many connections, try again later")
			slog.Warn("smtp max connections reached, rejecting", "remote", ip)
			continue
		}
		if !l.acquireIP(ip) {
			<-l.connSem
			rejectConn(conn, "421 4.7.0 Too many connections from your address, try again later")
			slog.Warn("smtp per-IP connection limit reached, rejecting", "remote", ip)
			continue
		}
		l.wg.Add(1)
		go func() {
			defer l.wg.Done()
			defer func() { <-l.connSem }()
			defer l.releaseIP(ip)
			l.handleConn(ctx, conn)
		}()
	}
}

func remoteIP(c net.Conn) string {
	host, _, err := net.SplitHostPort(c.RemoteAddr().String())
	if err != nil {
		return c.RemoteAddr().String()
	}
	return host
}

func rejectConn(c net.Conn, reply string) {
	_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(c, reply+"\r\n")
	_ = c.Close()
}

func (l *Listener) acquireIP(ip string) bool {
	l.ipMu.Lock()
	defer l.ipMu.Unlock()
	if l.ipConns[ip] >= l.limits.MaxConnectionsPerIP {
		return false
	}
	l.ipConns[ip]++
	return true
}

func (l *Listener) releaseIP(ip string) {
	l.ipMu.Lock()
	defer l.ipMu.Unlock()
	if l.ipConns[ip] <= 1 {
		delete(l.ipConns, ip)
	} else {
		l.ipConns[ip]--
	}
}

// smtpSession holds the state for a single SMTP conversation.
type smtpSession struct {
	conn       net.Conn
	reader     *bufio.Reader
	remoteIP   string
	tls        bool
	sessionEnd time.Time

	from      string
	declSize  int64
	rcptTo    []string
	rcptSeen  map[string]bool
	rcptInbox map[string]string // recipient -> inbox id
}

func (s *smtpSession) resetTxn() {
	s.from = ""
	s.declSize = 0
	s.rcptTo = nil
	s.rcptSeen = nil
	s.rcptInbox = nil
}

// deadline returns now+d, but never later than the end of the session.
func (s *smtpSession) deadline(d time.Duration) time.Time {
	t := time.Now().Add(d)
	if t.After(s.sessionEnd) {
		return s.sessionEnd
	}
	return t
}

func (l *Listener) handleConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()

	sess := &smtpSession{
		conn:       conn,
		reader:     bufio.NewReaderSize(conn, 8192),
		remoteIP:   remoteIP(conn),
		sessionEnd: time.Now().Add(l.limits.SessionTimeout),
	}
	slog.Debug("smtp connection opened", "remote", sess.remoteIP)

	sess.writef("220 %s ESMTP BurnerByte", l.hostname)

	commands := 0
	for {
		if ctx.Err() != nil {
			sess.writef("421 4.3.2 %s shutting down", l.hostname)
			return
		}
		if time.Now().After(sess.sessionEnd) {
			sess.writef("421 4.4.2 %s session time limit reached, closing", l.hostname)
			return
		}
		_ = sess.conn.SetReadDeadline(sess.deadline(l.limits.IdleTimeout))

		line, tooLong, err := readCommandLine(sess.reader, l.limits.MaxCommandLine)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				sess.writef("421 4.4.2 %s timeout, closing connection", l.hostname)
			} else if err != io.EOF {
				slog.Debug("smtp read error", "error", err, "remote", sess.remoteIP)
			}
			return
		}
		commands++
		if commands > l.limits.MaxCommands {
			sess.writef("421 4.7.0 Too many commands, closing connection")
			return
		}
		if tooLong {
			sess.writef("500 5.5.2 Line too long")
			continue
		}
		if line == "" {
			continue
		}

		cmd, arg := parseCommand(line)
		switch cmd {
		case "HELO":
			sess.resetTxn()
			sess.writef("250 %s Hello %s", l.hostname, arg)

		case "EHLO":
			sess.resetTxn()
			lines := []string{
				fmt.Sprintf("%s Hello %s", l.hostname, arg),
				fmt.Sprintf("SIZE %d", l.limits.MaxSize),
				"8BITMIME",
				"PIPELINING",
			}
			if l.tlsConfig != nil && !sess.tls {
				lines = append(lines, "STARTTLS")
			}
			lines = append(lines, "ENHANCEDSTATUSCODES")
			for i, ln := range lines {
				sep := "-"
				if i == len(lines)-1 {
					sep = " "
				}
				sess.writef("250%s%s", sep, ln)
			}

		case "STARTTLS":
			if l.tlsConfig == nil || sess.tls {
				sess.writef("502 5.5.1 STARTTLS not available")
				continue
			}
			// Anything pipelined after STARTTLS was sent in plaintext and
			// must not be executed inside the TLS session (CVE-2011-0411
			// class command injection).
			if sess.reader.Buffered() > 0 {
				sess.writef("554 5.5.1 Pipelined data after STARTTLS, closing connection")
				return
			}
			sess.writef("220 2.0.0 Ready to start TLS")
			tlsConn := tls.Server(sess.conn, l.tlsConfig)
			_ = tlsConn.SetDeadline(sess.deadline(time.Minute))
			if err := tlsConn.Handshake(); err != nil {
				slog.Debug("smtp STARTTLS handshake failed", "error", err, "remote", sess.remoteIP)
				return
			}
			_ = tlsConn.SetDeadline(time.Time{})
			sess.conn = tlsConn
			sess.reader = bufio.NewReaderSize(tlsConn, 8192)
			sess.tls = true
			sess.resetTxn()

		case "MAIL":
			from, params, ok := parsePath(arg, "FROM")
			if !ok {
				sess.writef("501 5.5.4 Syntax: MAIL FROM:<address>")
				continue
			}
			var declared int64
			if v, ok := params["SIZE"]; ok {
				n, err := strconv.ParseInt(v, 10, 64)
				if err != nil || n < 0 {
					sess.writef("501 5.5.4 Invalid SIZE parameter")
					continue
				}
				if n > l.limits.MaxSize {
					sess.writef("552 5.3.4 Message size exceeds fixed maximum message size")
					continue
				}
				declared = n
			}
			sess.resetTxn()
			sess.from = from
			if sess.from == "" {
				sess.from = "<>" // null reverse-path (bounces)
			}
			sess.declSize = declared
			sess.writef("250 2.1.0 OK")

		case "RCPT":
			if sess.from == "" {
				sess.writef("503 5.5.1 MAIL FROM required first")
				continue
			}
			to, _, ok := parsePath(arg, "TO")
			if !ok || to == "" {
				sess.writef("501 5.5.4 Syntax: RCPT TO:<address>")
				continue
			}
			key := strings.ToLower(to)
			if sess.rcptSeen[key] {
				// Same mailbox named twice: one copy is delivered.
				sess.writef("250 2.1.5 OK (duplicate recipient)")
				continue
			}
			if len(sess.rcptTo) >= l.limits.MaxRecipients {
				sess.writef("452 4.5.3 Too many recipients")
				continue
			}
			inboxID, err := l.router.CanAccept(ctx, to)
			if err != nil {
				slog.Debug("smtp rcpt rejected", "to", to, "reason", err)
				sess.writef("550 5.1.1 <%s> Recipient rejected", to)
				continue
			}
			if err := l.router.CheckQuota(ctx, inboxID, sess.declSize); err != nil {
				slog.Info("smtp rcpt deferred: mailbox full", "to", to, "reason", err)
				sess.writef("452 4.2.2 <%s> Mailbox full", to)
				continue
			}
			if sess.rcptSeen == nil {
				sess.rcptSeen = map[string]bool{}
				sess.rcptInbox = map[string]string{}
			}
			sess.rcptSeen[key] = true
			sess.rcptInbox[to] = inboxID
			sess.rcptTo = append(sess.rcptTo, to)
			sess.writef("250 2.1.5 OK")

		case "DATA":
			if sess.from == "" {
				sess.writef("503 5.5.1 MAIL FROM required first")
				continue
			}
			if len(sess.rcptTo) == 0 {
				sess.writef("503 5.5.1 RCPT TO required first")
				continue
			}
			if !l.handleData(ctx, sess) {
				return
			}
			sess.resetTxn()

		case "RSET":
			sess.resetTxn()
			sess.writef("250 2.0.0 OK")

		case "NOOP":
			sess.writef("250 2.0.0 OK")

		case "VRFY":
			sess.writef("252 2.5.0 Cannot VRFY user")

		case "QUIT":
			sess.writef("221 2.0.0 %s closing connection", l.hostname)
			return

		default:
			sess.writef("502 5.5.2 Command not recognized")
		}
	}
}

// handleData runs the DATA phase. It returns false when the connection must
// be closed.
func (l *Listener) handleData(ctx context.Context, sess *smtpSession) bool {
	sess.writef("354 Start mail input; end with <CRLF>.<CRLF>")
	_ = sess.conn.SetReadDeadline(sess.deadline(l.limits.DataTimeout))

	data, err := readDotData(sess.reader, dataReadOptions{
		maxSize:      l.limits.MaxSize,
		maxLine:      l.limits.MaxDataLine,
		rejectBareLF: l.limits.RejectBareLF,
	})
	switch {
	case errors.Is(err, errMessageTooBig):
		sess.writef("552 5.3.4 Message too big")
		return true
	case errors.Is(err, errLineTooLong):
		sess.writef("500 5.5.0 Line too long (max %d bytes)", l.limits.MaxDataLine)
		return true
	case errors.Is(err, errBareLF):
		sess.writef("550 5.5.2 Bare <LF> line endings are not allowed; use <CRLF>")
		return true
	case errors.Is(err, errDataHardLimit):
		sess.writef("552 5.3.4 Message too big; closing connection")
		return false
	case err != nil:
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			sess.writef("421 4.4.2 %s DATA timeout, closing connection", l.hostname)
		}
		slog.Debug("smtp data read error", "error", err, "remote", sess.remoteIP)
		return false
	}

	// Structure limits, checked before the message is acknowledged so an
	// abusive message is refused rather than stored and parsed.
	if err := ScanMIME(data, l.limits.MaxMIMEDepth, l.limits.MaxMIMEParts); err != nil {
		slog.Warn("smtp message rejected: MIME limits", "from", sess.from, "remote", sess.remoteIP, "reason", err)
		sess.writef("554 5.6.0 Message rejected: %s", err)
		return true
	}

	// Per-inbox quota with the real size. Recipients over quota are dropped
	// (and logged); if none remain, the message is refused.
	var accepted []string
	for _, rcpt := range sess.rcptTo {
		if err := l.router.CheckQuota(ctx, sess.rcptInbox[rcpt], int64(len(data))); err != nil {
			slog.Info("smtp recipient dropped at DATA: mailbox full", "to", rcpt, "reason", err)
			continue
		}
		accepted = append(accepted, rcpt)
	}
	if len(accepted) == 0 {
		sess.writef("552 5.2.2 Mailbox full")
		return true
	}

	id, err := l.acceptor.Accept(sess.from, accepted, data, sess.remoteIP)
	switch {
	case errors.Is(err, ErrQueueFull):
		sess.writef("451 4.3.1 Insufficient system resources, try again later")
	case err != nil:
		sess.writef("451 4.3.0 Service unavailable, try again later")
	default:
		slog.Info("smtp message accepted", "spool_id", id, "from", sess.from,
			"recipients", len(accepted), "size", len(data), "remote", sess.remoteIP)
		sess.writef("250 2.0.0 OK: queued as %s", id)
	}
	return true
}

func (s *smtpSession) writef(format string, args ...any) {
	_ = s.conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	msg := fmt.Sprintf(format, args...)
	// Never let a CR or LF from client-controlled text break the reply.
	msg = strings.NewReplacer("\r", " ", "\n", " ").Replace(msg)
	_, _ = fmt.Fprintf(s.conn, "%s\r\n", msg)
}

// parseCommand splits an SMTP command line into the command verb and its argument.
func parseCommand(line string) (cmd, arg string) {
	parts := strings.SplitN(line, " ", 2)
	cmd = strings.ToUpper(parts[0])
	if len(parts) > 1 {
		arg = parts[1]
	}
	return
}

// parsePath parses "FROM:<addr> PARAM=V ..." / "TO:<addr> ...", returning
// the address and the upper-cased ESMTP parameters. ok is false on a
// missing verb prefix or malformed path.
func parsePath(arg, verb string) (addr string, params map[string]string, ok bool) {
	arg = strings.TrimSpace(arg)
	prefix := verb + ":"
	if len(arg) < len(prefix) || !strings.EqualFold(arg[:len(prefix)], prefix) {
		return "", nil, false
	}
	arg = strings.TrimSpace(arg[len(prefix):])
	var rest string
	if strings.HasPrefix(arg, "<") {
		end := strings.IndexByte(arg, '>')
		if end < 0 {
			return "", nil, false
		}
		addr, rest = strings.TrimSpace(arg[1:end]), arg[end+1:]
	} else {
		addr, rest, _ = strings.Cut(arg, " ")
		if addr == "" {
			return "", nil, false
		}
	}
	params = map[string]string{}
	for _, p := range strings.Fields(rest) {
		k, v, _ := strings.Cut(p, "=")
		params[strings.ToUpper(k)] = v
	}
	if strings.ContainsAny(addr, " \t\r\n<>") {
		return "", nil, false
	}
	return addr, params, true
}
