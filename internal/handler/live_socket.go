package handler

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
)

// Close codes for a live socket ended by the server because access to it
// was withdrawn (4000-4999 is the application range; each mirrors the HTTP
// status the same request would now get). Clients treat all of them as
// final: reconnecting cannot help. On closeAuthRevoked a browser runs its
// normal session check, which either refreshes the session (after the
// user's own password change, say) or signs out.
const (
	// closeAuthRevoked: the session or API key the socket was opened with
	// has ended (sign-out, revocation, password change, deletion, expiry).
	closeAuthRevoked = 4401
	// closeForbidden: the identity is valid but no longer holds the
	// permission the stream needs (a role or system-admin flag removed).
	closeForbidden = 4403
	// closeNotFound: the streamed inbox is gone or out of the caller's reach.
	closeNotFound = 4404
	// closeGone: the streamed inbox has expired or been deactivated.
	closeGone = 4410
)

// DefaultLiveSocketRecheck is how often a live socket re-validates when
// security.ws_revalidate_interval is not set.
const DefaultLiveSocketRecheck = 30 * time.Second

// liveSocketCheckTimeout bounds one re-validation.
const liveSocketCheckTimeout = 10 * time.Second

// liveSocketUnverifiedLimit is how many intervals a socket may go without a
// completed re-validation (the database or Redis unreachable) before it is
// closed with 1013 "try again later" rather than kept on trust.
const liveSocketUnverifiedLimit = 3

// originChecker returns the CheckOrigin function every /ws/* socket uses. It
// compares the whole origin (scheme, host and port), case-insensitively as
// origins are: matching the hostname alone let an allowlist entry of
// https://app.example.com also admit http://app.example.com:1337, and a
// case-sensitive comparison refused a browser's lower-case Origin for an
// entry written as https://App.example.com. Non-browser clients send no
// Origin and are allowed.
func originChecker(allowed []string) func(r *http.Request) bool {
	return func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true
		}
		for _, a := range allowed {
			if a == "*" || strings.EqualFold(strings.TrimRight(a, "/"), origin) {
				return true
			}
		}
		return false
	}
}

func newSocketUpgrader(allowed []string) websocket.Upgrader {
	return websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		CheckOrigin:     originChecker(allowed),
	}
}

// identityRevalidator is the part of *auth.Revalidator a socket needs.
type identityRevalidator interface {
	Revalidate(ctx context.Context, uc *auth.UserContext) (*auth.UserContext, time.Time, error)
}

// socketClose is the server's decision to end a live socket.
type socketClose struct {
	code   int
	reason string
}

// permissionCheck re-checks, for a re-validated identity, that it may still
// use the stream. It returns a close decision when it may not, nil when it
// may, and an error when the check could not be completed.
type permissionCheck func(ctx context.Context, uc *auth.UserContext) (*socketClose, error)

// LiveSocketGuard keeps live sockets authorized for as long as they stay
// open. A socket is checked at the upgrade like any request; afterwards the
// guard re-validates it on a timer (every interval, or sooner when the
// identity lapses on its own, as an expiring API key does) and at once
// whenever an access change announced through the registry selects it.
// When the identity or the permission is gone the socket is closed with one
// of the close codes above.
type LiveSocketGuard struct {
	revalidator identityRevalidator
	registry    *realtime.AccessRegistry
	interval    time.Duration
}

// NewLiveSocketGuard returns a guard. A nil registry disables the immediate
// re-validation on announced changes (the timer still runs); a non-positive
// interval uses DefaultLiveSocketRecheck.
func NewLiveSocketGuard(rv identityRevalidator, registry *realtime.AccessRegistry, interval time.Duration) *LiveSocketGuard {
	if interval <= 0 {
		interval = DefaultLiveSocketRecheck
	}
	return &LiveSocketGuard{revalidator: rv, registry: registry, interval: interval}
}

// liveSocket describes one accepted socket for serveLiveSocket.
type liveSocket struct {
	conn *websocket.Conn
	// send delivers the hub's messages; closed when the hub drops the client.
	send <-chan []byte
	// unregister removes the client from its hub (idempotent).
	unregister func()
	uc         *auth.UserContext
	subject    realtime.SocketSubject
	// permission re-checks the stream's own permission; nil when the stream
	// needs nothing beyond a valid identity.
	permission permissionCheck
	// log names the socket in log lines.
	log []any
}

// serve runs the socket until the client goes away, the hub drops it, or the
// guard closes it. It blocks.
func (g *LiveSocketGuard) serve(ctx context.Context, s liveSocket) {
	// The request context ends when the handler returns; the socket's own
	// lifetime is bounded by done instead.
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()

	var kick <-chan struct{}
	stopWatch := func() {}
	if g != nil && g.revalidator != nil && g.registry != nil {
		kick, stopWatch = g.registry.Watch(s.subject)
	}

	done := make(chan struct{})
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		g.writeLoop(ctx, s, kick, done)
	}()

	conn := s.conn
	conn.SetReadLimit(wsMaxMessageSize)
	_ = conn.SetReadDeadline(time.Now().Add(wsPongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(wsPongWait))
	})
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			if websocket.IsUnexpectedCloseError(err,
				websocket.CloseGoingAway,
				websocket.CloseNormalClosure,
				websocket.CloseNoStatusReceived,
			) {
				slog.Debug("ws unexpected close", append([]any{"error", err}, s.log...)...)
			}
			break
		}
	}
	close(done)
	stopWatch()
	s.unregister()
	<-writerDone
	_ = conn.Close()
}

// writeLoop owns every write to the connection: hub messages, pings and the
// guard's close frame. gorilla/websocket allows one concurrent writer.
func (g *LiveSocketGuard) writeLoop(ctx context.Context, s liveSocket, kick <-chan struct{}, done <-chan struct{}) {
	conn := s.conn
	defer func() { _ = conn.Close() }() // unblocks the reader

	ping := time.NewTicker(wsPingPeriod)
	defer ping.Stop()

	guarded := g != nil && g.revalidator != nil
	var recheck *time.Timer
	var recheckC <-chan time.Time
	lastVerified := time.Now()
	uc := s.uc
	if guarded {
		// The first check runs as soon as the socket is registered: a
		// revocation announced between the upgrade's own check and the
		// registration would otherwise go unnoticed for a whole interval,
		// and an identity that lapses sooner than that (an API key near its
		// expiry) needs its deadline from the first check.
		recheck = time.NewTimer(0)
		defer recheck.Stop()
		recheckC = recheck.C
	}

	// check re-validates the socket and reports whether it may stay open.
	check := func() bool {
		cctx, cancel := context.WithTimeout(ctx, liveSocketCheckTimeout)
		defer cancel()
		verdict, until, err := g.evaluate(cctx, s, uc)
		next := g.interval
		switch {
		case verdict != nil:
			slog.Info("ws closed: access withdrawn", append([]any{"code", verdict.code, "reason", verdict.reason}, s.log...)...)
			closeSocket(conn, verdict.code, verdict.reason)
			return false
		case err != nil:
			slog.Warn("ws re-validation failed", append([]any{"error", err}, s.log...)...)
			if time.Since(lastVerified) >= time.Duration(liveSocketUnverifiedLimit)*g.interval {
				closeSocket(conn, websocket.CloseTryAgainLater, "could not re-validate the session")
				return false
			}
		default:
			lastVerified = time.Now()
			if !until.IsZero() {
				if d := time.Until(until) + 10*time.Millisecond; d < next {
					next = d
				}
			}
		}
		if next < 0 {
			next = 0
		}
		recheck.Reset(next)
		return true
	}

	for {
		select {
		case msg, ok := <-s.send:
			if !ok {
				// The hub dropped the client (shutdown or replacement).
				closeSocket(conn, websocket.CloseGoingAway, "")
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
			if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				slog.Debug("ws write error", append([]any{"error", err}, s.log...)...)
				return
			}
		case <-ping.C:
			_ = conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		case <-recheckC:
			if !check() {
				return
			}
		case <-kick:
			if !recheck.Stop() {
				select {
				case <-recheck.C:
				default:
				}
			}
			if !check() {
				return
			}
		case <-done:
			return
		}
	}
}

// evaluate re-validates the identity and then the stream's permission.
func (g *LiveSocketGuard) evaluate(ctx context.Context, s liveSocket, uc *auth.UserContext) (*socketClose, time.Time, error) {
	fresh, until, err := g.revalidator.Revalidate(ctx, uc)
	if err != nil {
		if auth.IsRevoked(err) {
			return &socketClose{closeAuthRevoked, err.Error()}, time.Time{}, nil
		}
		return nil, time.Time{}, err
	}
	if s.permission != nil {
		verdict, err := s.permission(context.WithValue(ctx, auth.UserContextKey, fresh), fresh)
		if verdict != nil || err != nil {
			return verdict, time.Time{}, err
		}
	}
	return nil, until, nil
}

// closeSocket sends a close frame. The reader then sees the client's reply
// (or the connection end) and tears the socket down.
func closeSocket(conn *websocket.Conn, code int, reason string) {
	// A close frame's payload is at most 125 bytes, two of which hold the code.
	if len(reason) > 123 {
		reason = reason[:123]
	}
	_ = conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(code, reason),
		time.Now().Add(wsWriteWait))
}
