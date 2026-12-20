package smtp

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"testing"
)

func readAll(t *testing.T, in string, o dataReadOptions) ([]byte, *bufio.Reader, error) {
	t.Helper()
	r := bufio.NewReaderSize(strings.NewReader(in), 16) // tiny buffer exercises chunked lines
	data, err := readDotData(r, o)
	return data, r, err
}

var defOpts = dataReadOptions{maxSize: 1 << 20, maxLine: 1000}

func rest(r *bufio.Reader) string {
	b, _ := io.ReadAll(r)
	return string(b)
}

func TestReadDotDataUnstuffsAndNormalises(t *testing.T) {
	in := "Subject: x\r\n\r\n..leading dot\r\n.\tdot-tab\r\nplain\r\n.\r\nNEXT\r\n"
	data, r, err := readAll(t, in, defOpts)
	if err != nil {
		t.Fatal(err)
	}
	want := "Subject: x\r\n\r\n.leading dot\r\n\tdot-tab\r\nplain\r\n"
	if string(data) != want {
		t.Fatalf("got %q\nwant %q", data, want)
	}
	if rest(r) != "NEXT\r\n" {
		t.Fatal("reader must stop right after the terminator")
	}
}

// SMTP smuggling: a terminator using a bare LF anywhere must not end DATA.
func TestReadDotDataRequiresStrictTerminator(t *testing.T) {
	cases := []string{
		"body\n.\nMAIL FROM:<evil@x>\r\n",   // <LF>.<LF>
		"body\r\n.\nMAIL FROM:<evil@x>\r\n", // <CRLF>.<LF>
		"body\n.\r\nMAIL FROM:<evil@x>\r\n", // <LF>.<CRLF>
		"body\r.\r\nMAIL FROM:<evil@x>\r\n", // <CR>.<CRLF>
	}
	for _, c := range cases {
		data, r, err := readAll(t, c+"real end\r\n.\r\nAFTER\r\n", defOpts)
		if err != nil {
			t.Fatalf("%q: %v", c, err)
		}
		if !strings.Contains(string(data), "MAIL FROM:<evil@x>") {
			t.Fatalf("%q: smuggled command must stay inside the message, got %q", c, data)
		}
		if rest(r) != "AFTER\r\n" {
			t.Fatalf("%q: DATA ended early", c)
		}
	}
}

func TestReadDotDataBareLFPolicy(t *testing.T) {
	in := "line one\nline two\r\n.\r\n"
	data, _, err := readAll(t, in, defOpts)
	if err != nil || string(data) != "line one\r\nline two\r\n" {
		t.Fatalf("normalize: %q %v", data, err)
	}
	o := defOpts
	o.rejectBareLF = true
	r := bufio.NewReader(strings.NewReader(in + "NEXT\r\n"))
	if _, err := readDotData(r, o); !errors.Is(err, errBareLF) {
		t.Fatalf("reject policy: want errBareLF, got %v", err)
	}
	if rest(r) != "NEXT\r\n" {
		t.Fatal("rejected message must still be drained to its terminator")
	}
}

// After the size limit the rest is discarded up to the real terminator so
// the next command is read correctly (the old reader stopped mid-message
// and treated the remaining body as commands).
func TestReadDotDataOversizeDrains(t *testing.T) {
	body := strings.Repeat("0123456789012345678901234567890123456789\r\n", 100) // 4200 bytes
	o := dataReadOptions{maxSize: 1000, maxLine: 1000}
	r := bufio.NewReader(strings.NewReader(body + ".\r\nNOOP\r\n"))
	if _, err := readDotData(r, o); !errors.Is(err, errMessageTooBig) {
		t.Fatalf("want errMessageTooBig, got %v", err)
	}
	if rest(r) != "NOOP\r\n" {
		t.Fatal("stream out of sync after an oversize message")
	}
}

func TestReadDotDataLineTooLongDrains(t *testing.T) {
	long := strings.Repeat("x", 5000) + "\r\n"
	r := bufio.NewReaderSize(strings.NewReader("ok\r\n"+long+"more\r\n.\r\nNOOP\r\n"), 64)
	if _, err := readDotData(r, dataReadOptions{maxSize: 1 << 20, maxLine: 1000}); !errors.Is(err, errLineTooLong) {
		t.Fatalf("want errLineTooLong, got %v", err)
	}
	if rest(r) != "NOOP\r\n" {
		t.Fatal("stream out of sync after a long line")
	}
}

func TestReadDotDataHardLimitAndEOF(t *testing.T) {
	endless := strings.Repeat(strings.Repeat("y", 500)+"\r\n", 20000) // ~10MB, no terminator
	r := bufio.NewReader(strings.NewReader(endless))
	if _, err := readDotData(r, dataReadOptions{maxSize: 1000, maxLine: 1000}); !errors.Is(err, errDataHardLimit) {
		t.Fatalf("want errDataHardLimit, got %v", err)
	}
	r = bufio.NewReader(strings.NewReader("no terminator\r\n"))
	if _, err := readDotData(r, defOpts); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("want unexpected EOF, got %v", err)
	}
}

func TestReadCommandLineLimit(t *testing.T) {
	r := bufio.NewReaderSize(strings.NewReader(strings.Repeat("A", 10000)+"\r\nNOOP\r\n"), 32)
	_, tooLong, err := readCommandLine(r, 4096)
	if err != nil || !tooLong {
		t.Fatalf("want tooLong, got %v %v", tooLong, err)
	}
	line, tooLong, err := readCommandLine(r, 4096)
	if err != nil || tooLong || line != "NOOP" {
		t.Fatalf("next command after an over-long line: %q %v %v", line, tooLong, err)
	}
}

func TestReadLimitedLineCRLFAcrossChunks(t *testing.T) {
	// "\r" lands at the end of one buffer fill and "\n" at the start of the next.
	r := bufio.NewReaderSize(strings.NewReader(strings.Repeat("z", 15)+"\r\n"), 16)
	_, n, lf, crlf, err := readLimitedLine(r, 100, nil)
	if err != nil || !lf || !crlf || n != 17 {
		t.Fatalf("n=%d lf=%v crlf=%v err=%v", n, lf, crlf, err)
	}
}
