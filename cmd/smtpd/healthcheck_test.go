package main

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"
)

func TestHealthcheckAddr(t *testing.T) {
	cases := map[string]string{
		":2525":          "127.0.0.1:2525",
		"0.0.0.0:2525":   "127.0.0.1:2525",
		"[::]:25":        "127.0.0.1:25",
		"10.0.0.5:2525":  "10.0.0.5:2525",
		"localhost:2525": "localhost:2525",
		"[::1]:2525":     "[::1]:2525",
	}
	for in, want := range cases {
		got, err := healthcheckAddr(in)
		if err != nil {
			t.Errorf("healthcheckAddr(%q): %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("healthcheckAddr(%q) = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []string{"2525", "", "host:"} {
		if _, err := healthcheckAddr(bad); err == nil {
			t.Errorf("healthcheckAddr(%q) accepted an address with no usable port", bad)
		}
	}
}

// fakeSMTP serves one connection with the given greeting and records whether
// the client said QUIT.
func fakeSMTP(t *testing.T, greeting string) (addr string, quit chan bool) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	quit = make(chan bool, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if greeting != "" {
			_, _ = conn.Write([]byte(greeting))
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		line, _ := bufio.NewReader(conn).ReadString('\n')
		got := strings.TrimSpace(line) == "QUIT"
		if got {
			_, _ = conn.Write([]byte("221 bye\r\n"))
		}
		quit <- got
	}()
	return ln.Addr().String(), quit
}

func TestProbeSMTPHealthy(t *testing.T) {
	addr, quit := fakeSMTP(t, "220 mail.example.com ESMTP BurnerByte\r\n")
	if err := probeSMTP(addr, time.Second); err != nil {
		t.Fatalf("probe failed: %v", err)
	}
	if !<-quit {
		t.Error("probe did not end the session with QUIT")
	}
}

func TestProbeSMTPMultilineGreeting(t *testing.T) {
	addr, _ := fakeSMTP(t, "220-mail.example.com welcome\r\n220 ready\r\n")
	if err := probeSMTP(addr, time.Second); err != nil {
		t.Fatalf("probe failed on a multi-line greeting: %v", err)
	}
}

func TestProbeSMTPUnhealthy(t *testing.T) {
	addr, _ := fakeSMTP(t, "421 service not available\r\n")
	if err := probeSMTP(addr, time.Second); err == nil {
		t.Error("probe accepted a 421 greeting")
	}

	// Accepts the connection but never greets.
	silent, _ := fakeSMTP(t, "")
	if err := probeSMTP(silent, 200*time.Millisecond); err == nil {
		t.Error("probe accepted a listener that never greeted")
	}

	// Nothing listening.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().String()
	_ = ln.Close()
	if err := probeSMTP(closed, 200*time.Millisecond); err == nil {
		t.Error("probe succeeded with nothing listening")
	}
}
