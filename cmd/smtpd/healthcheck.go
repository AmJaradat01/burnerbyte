package main

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"time"
)

// healthcheckTimeout bounds the whole probe. The compose healthcheck allows
// 5s, so finishing well inside it means a slow listener is reported as
// unhealthy by this process rather than killed mid-probe.
const healthcheckTimeout = 3 * time.Second

// healthcheckAddr turns the configured listen address into one a client on
// the same host can dial: a wildcard bind (":2525", "0.0.0.0:2525", "[::]:2525")
// is probed on loopback, and an explicit interface address is probed as-is.
func healthcheckAddr(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("parse smtp.listen %q: %w", listen, err)
	}
	if port == "" {
		return "", fmt.Errorf("smtp.listen %q has no port", listen)
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port), nil
}

// probeSMTP connects to addr and requires an RFC 5321 "220" service-ready
// greeting, then closes the session politely with QUIT. A listener that
// accepts the TCP connection but never greets (worker pool wedged, TLS
// misconfigured so the session dies) fails the probe, which a bare port check
// would not catch.
func probeSMTP(addr string, timeout time.Duration) error {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return fmt.Errorf("dial %s: %w", addr, err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}

	r := bufio.NewReader(conn)
	// A greeting may span several lines ("220-..." continuations); the last
	// line is the one with a space after the code.
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return fmt.Errorf("read greeting from %s: %w", addr, err)
		}
		line = strings.TrimRight(line, "\r\n")
		if !strings.HasPrefix(line, "220") {
			return fmt.Errorf("unexpected greeting from %s: %q", addr, line)
		}
		if len(line) < 4 || line[3] != '-' {
			break
		}
	}

	// Best effort: the probe has already passed, and a server that drops the
	// connection on QUIT is not unhealthy.
	_, _ = conn.Write([]byte("QUIT\r\n"))
	_, _ = r.ReadString('\n')
	return nil
}
