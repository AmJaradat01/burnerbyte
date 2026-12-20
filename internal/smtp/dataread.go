package smtp

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

// DATA-phase outcomes that leave the session in sync: the whole message up
// to the real <CRLF>.<CRLF> terminator has been consumed, so the caller can
// reply and carry on with the next command.
var (
	errMessageTooBig = errors.New("message exceeds maximum size")
	errLineTooLong   = errors.New("line exceeds maximum length")
	errBareLF        = errors.New("bare LF line ending")
)

// errDataHardLimit means the client kept sending far past the size limit;
// the caller replies and closes the connection rather than read forever.
var errDataHardLimit = errors.New("message exceeds hard data limit")

// readLimitedLine reads one line terminated by '\n'. At most max bytes are
// kept; the rest of an over-long line is read and discarded so the stream
// stays in sync. n is the full length of the line as sent, crlf reports a
// "\r\n" ending and lf any '\n' ending (false only at EOF).
func readLimitedLine(r *bufio.Reader, max int, buf []byte) (line []byte, n int, lf, crlf bool, err error) {
	buf = buf[:0]
	var tail byte // last byte of everything read before the current chunk
	for {
		chunk, rerr := r.ReadSlice('\n')
		n += len(chunk)
		if room := max - len(buf); room > 0 {
			if len(chunk) <= room {
				buf = append(buf, chunk...)
			} else {
				buf = append(buf, chunk[:room]...)
			}
		}
		if rerr == bufio.ErrBufferFull {
			tail = chunk[len(chunk)-1]
			continue
		}
		if rerr != nil {
			return buf, n, false, false, rerr
		}
		before := tail
		if len(chunk) >= 2 {
			before = chunk[len(chunk)-2]
		}
		return buf, n, true, n >= 2 && before == '\r', nil
	}
}

// readCommandLine reads one SMTP command line. tooLong is set when it
// exceeded max (the excess has been discarded).
func readCommandLine(r *bufio.Reader, max int) (line string, tooLong bool, err error) {
	b, n, lf, _, err := readLimitedLine(r, max, make([]byte, 0, 128))
	if err != nil {
		if err == io.EOF && n > 0 && !lf {
			return "", false, io.ErrUnexpectedEOF
		}
		return "", false, err
	}
	if n > max {
		return "", true, nil
	}
	return string(bytes.TrimRight(b, "\r\n")), false, nil
}

// dataReadOptions bounds one DATA transfer.
type dataReadOptions struct {
	maxSize      int64 // accepted message size (after dot-unstuffing)
	maxLine      int   // bytes per line including the line ending
	rejectBareLF bool
}

// readDotData reads a DATA payload up to the end-of-data marker.
//
// End of data is exactly <CRLF>.<CRLF>: a "." line that ends in a bare LF,
// or that follows a line ending in a bare LF, is message content. Accepting
// ".\n" (or "\n.\r\n") as the terminator is what SMTP smuggling exploits to
// make one message read as two.
//
// Lines are dot-unstuffed (RFC 5321 §4.5.2) and stored with CRLF endings.
// When the message is too large or a line too long, reading continues,
// discarding, until the real terminator so the session stays in sync, and
// the corresponding error is returned. Only an I/O error or a client that
// streams past twice the size limit leaves the session unusable.
func readDotData(r *bufio.Reader, o dataReadOptions) ([]byte, error) {
	var out bytes.Buffer
	hardLimit := 2 * o.maxSize
	if hardLimit < o.maxSize+1024*1024 {
		hardLimit = o.maxSize + 1024*1024
	}
	var (
		total    int64
		prevCRLF = true // the DATA command line itself ended in CRLF
		tooBig   bool
		tooLong  bool
		bareLF   bool
		lineBuf  = make([]byte, 0, 1024)
	)
	for {
		line, n, lf, crlf, err := readLimitedLine(r, o.maxLine+1, lineBuf)
		lineBuf = line[:0]
		if err != nil {
			if err == io.EOF {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
		total += int64(n)
		if total > hardLimit {
			return nil, errDataHardLimit
		}
		if prevCRLF && crlf && n == 3 && line[0] == '.' {
			break
		}
		prevCRLF = crlf
		if lf && !crlf {
			bareLF = true
		}
		if n > o.maxLine {
			tooLong = true
			continue
		}
		if tooBig || tooLong {
			continue
		}
		content := line
		if crlf {
			content = content[:len(content)-2]
		} else {
			content = content[:len(content)-1]
		}
		if len(content) > 1 && content[0] == '.' {
			content = content[1:]
		}
		if int64(out.Len()+len(content)+2) > o.maxSize {
			tooBig = true
			out = bytes.Buffer{} // release memory now; the message is rejected
			continue
		}
		out.Write(content)
		out.WriteString("\r\n")
	}
	switch {
	case tooBig:
		return nil, errMessageTooBig
	case tooLong:
		return nil, errLineTooLong
	case bareLF && o.rejectBareLF:
		return nil, errBareLF
	}
	return out.Bytes(), nil
}
