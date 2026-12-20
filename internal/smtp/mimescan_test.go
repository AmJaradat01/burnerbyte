package smtp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// nestedUnclosedMultipart builds the hostile shape: depth nested multiparts,
// each opened with a delimiter and never closed. Parsing cost grows
// exponentially with depth (25 levels ~10s, 30 levels >20s unguarded).
func nestedUnclosedMultipart(depth int) []byte {
	var b bytes.Buffer
	b.WriteString("From: a@b.c\r\n")
	for i := 0; i < depth; i++ {
		fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=b%d\r\n\r\n--b%d\r\n", i, i)
	}
	b.WriteString("Content-Type: text/plain\r\n\r\nhi\r\n")
	return b.Bytes()
}

func nestedClosedMultipart(depth int) []byte {
	return append([]byte("From: a@b.c\r\nMIME-Version: 1.0\r\n"), closedEntity("b", depth)...)
}

// closedEntity is a properly closed nest of depth multiparts using boundary
// names prefix0..prefixN.
func closedEntity(prefix string, depth int) []byte {
	var b bytes.Buffer
	for i := 0; i < depth; i++ {
		fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=\"%s%d\"\r\n\r\npreamble\r\n--%s%d\r\n", prefix, i, prefix, i)
	}
	b.WriteString("Content-Type: text/plain\r\n\r\nhi\r\n")
	for i := depth - 1; i >= 0; i-- {
		fmt.Fprintf(&b, "--%s%d--\r\n", prefix, i)
	}
	return b.Bytes()
}

func TestScanMIMERejectsDeepNestingQuickly(t *testing.T) {
	for _, depth := range []int{11, 25, 30, 200} {
		start := time.Now()
		err := ScanMIME(nestedUnclosedMultipart(depth), 10, 500)
		var le *MIMELimitError
		if !errors.As(err, &le) || le.Kind != "depth" {
			t.Fatalf("depth %d: want depth limit error, got %v", depth, err)
		}
		if el := time.Since(start); el > 50*time.Millisecond {
			t.Fatalf("depth %d: scan took %v; it must be linear", depth, el)
		}
	}
}

func TestScanMIMEAcceptsWithinLimits(t *testing.T) {
	for _, msg := range [][]byte{
		nestedUnclosedMultipart(10),
		nestedClosedMultipart(10),
		[]byte("From: a@b.c\r\nSubject: plain\r\n\r\nhello\r\n"),
		[]byte("Content-Type: multipart/alternative; boundary=\"x\"\r\n\r\n--x\r\nContent-Type: text/plain\r\n\r\nhi\r\n--x\r\nContent-Type: text/html\r\n\r\n<p>hi</p>\r\n--x--\r\n"),
	} {
		if err := ScanMIME(msg, 10, 500); err != nil {
			t.Fatalf("legitimate message rejected: %v", err)
		}
	}
}

// Closed siblings do not accumulate depth: ten sequential depth-5 subtrees
// are depth 6, not 50.
func TestScanMIMEClosedSiblingsDoNotAccumulate(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("Content-Type: multipart/mixed; boundary=root\r\n\r\n")
	for i := 0; i < 10; i++ {
		b.WriteString("--root\r\n")
		b.Write(closedEntity(fmt.Sprintf("s%d_", i), 5))
	}
	b.WriteString("--root--\r\n")
	if err := ScanMIME(b.Bytes(), 6, 500); err != nil {
		t.Fatalf("depth should be 6: %v", err)
	}
	if err := ScanMIME(b.Bytes(), 5, 500); err == nil {
		t.Fatal("depth 6 must exceed a limit of 5")
	}
}

func TestScanMIMEPartLimit(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("Content-Type: multipart/mixed; boundary=p\r\n\r\n")
	for i := 0; i < 600; i++ {
		b.WriteString("--p\r\nContent-Type: text/plain\r\n\r\nx\r\n")
	}
	b.WriteString("--p--\r\n")
	var le *MIMELimitError
	if err := ScanMIME(b.Bytes(), 10, 500); !errors.As(err, &le) || le.Kind != "parts" {
		t.Fatalf("want parts limit error, got %v", err)
	}
	if err := ScanMIME(b.Bytes(), 10, 1000); err != nil {
		t.Fatalf("600 parts within a 1000 limit: %v", err)
	}
}

func TestScanMIMECountsEmbeddedMessages(t *testing.T) {
	var b bytes.Buffer
	for i := 0; i < 12; i++ {
		b.WriteString("Content-Type: message/rfc822\r\n\r\n")
	}
	b.WriteString("Subject: innermost\r\n\r\nbody\r\n")
	if err := ScanMIME(b.Bytes(), 10, 500); err == nil {
		t.Fatal("12 nested message/rfc822 entities must exceed depth 10")
	}
}

// The scanner must find boundaries even in headers the strict parser
// rejects, and in folded headers, so it never under-counts nesting.
func TestScanMIMELenientBoundaryExtraction(t *testing.T) {
	cases := []string{
		"Content-Type: multipart/mixed; boundary=b%d; bad==param\r\n\r\n--b%d\r\n",
		"Content-Type: multipart/mixed;\r\n\tboundary=\"b%d\"\r\n\r\n--b%d\r\n",
		"content-type: MULTIPART/Mixed; BOUNDARY=b%d\r\n\r\n--b%d\r\n",
	}
	for _, format := range cases {
		var b bytes.Buffer
		for i := 0; i < 15; i++ {
			fmt.Fprintf(&b, format, i, i)
		}
		if err := ScanMIME(b.Bytes(), 10, 500); err == nil {
			t.Errorf("nesting not detected for header form %q", format)
		}
	}
}

func TestParsePoolHandlesAcceptedShapesPromptly(t *testing.T) {
	p := newParsePool(2, 5*time.Second, 500)
	start := time.Now()
	if _, err := p.Parse(context.Background(), nestedUnclosedMultipart(10)); err != nil {
		t.Fatalf("depth-10 message should parse: %v", err)
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("depth-10 parse took %v", el)
	}
}

func TestParsePoolTimeout(t *testing.T) {
	p := newParsePool(1, 30*time.Millisecond, 10000)
	start := time.Now()
	_, err := p.Parse(context.Background(), nestedUnclosedMultipart(22)) // ~1s unguarded
	if !errors.Is(err, errParseTimeout) {
		t.Fatalf("want timeout, got %v", err)
	}
	if el := time.Since(start); el > 500*time.Millisecond {
		t.Fatalf("caller waited %v despite a 30ms budget", el)
	}
	// The overrunning parse still holds the only slot, so the next caller
	// times out waiting for it instead of adding a second CPU-bound parse.
	_, err = p.Parse(context.Background(), []byte("Subject: x\r\n\r\nhi\r\n"))
	if !errors.Is(err, errParseTimeout) {
		t.Fatalf("pool must stay bounded while the slot is busy, got %v", err)
	}
}

func TestFallbackMessageKeepsRawAndHeaders(t *testing.T) {
	raw := []byte("Subject: =?utf-8?B?aMOpbGxv?=\r\nMessage-ID: <x@y>\r\nFrom: a@b.c\r\n\r\nbody\r\n")
	pm := fallbackMessage(raw)
	if pm.Subject != "héllo" || pm.MessageID != "<x@y>" {
		t.Fatalf("headers not recovered: subject=%q id=%q", pm.Subject, pm.MessageID)
	}
	if pm.Text != string(raw) {
		t.Fatal("raw message must be kept as the text body")
	}
	if fb := fallbackMessage([]byte("garbage without headers")); !strings.Contains(fb.Text, "garbage") || fb.Subject == "" {
		t.Fatalf("garbage fallback: %+v", fb)
	}
}

// TestScanMIMEFollowsBoundaryOnAnyMediaType is the regression for a fuzzer
// finding: the parser descends into any child part that declares a boundary,
// even when its media type is misspelt ("multipadt/mixed"), so a chain of
// such parts must count towards the depth limit too.
func TestScanMIMEFollowsBoundaryOnAnyMediaType(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("From: a@b.c\r\nContent-Type: multipart/mixed; boundary=b0\r\n\r\n--b0\r\n")
	for i := 1; i < 30; i++ {
		fmt.Fprintf(&b, "Content-Type: multipadt/mixed; boundary=b%d\r\n\r\n--b%d\r\n", i, i)
	}
	b.WriteString("Content-Type: text/plain\r\n\r\nhi\r\n")
	var le *MIMELimitError
	if err := ScanMIME(b.Bytes(), 10, 500); !errors.As(err, &le) || le.Kind != "depth" {
		t.Fatalf("want depth limit error, got %v", err)
	}
}
