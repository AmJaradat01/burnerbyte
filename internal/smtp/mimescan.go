package smtp

import (
	"bytes"
	"fmt"
	"mime"
	"regexp"
	"strings"
)

// MIMELimitError reports a message whose structure exceeds a configured
// limit. It is a permanent rejection (5xx): retrying cannot help.
type MIMELimitError struct {
	Kind  string // "depth" or "parts"
	Limit int
}

func (e *MIMELimitError) Error() string {
	if e.Kind == "depth" {
		return fmt.Sprintf("MIME nesting deeper than %d levels", e.Limit)
	}
	return fmt.Sprintf("more than %d MIME parts", e.Limit)
}

// maxScannedHeaderBytes caps how much of one entity's header block the
// scanner keeps; only Content-Type matters and it is never this long.
const maxScannedHeaderBytes = 64 * 1024

var boundaryParamRe = regexp.MustCompile(`(?i)boundary\s*=\s*(?:"([^"]*)"|([^;\s]+))`)

// scanFrame is one open container: a multipart (with its boundary) or a
// message/rfc822 body (which nests an entity but has no delimiter of its own
// and ends when an enclosing boundary is seen).
type scanFrame struct {
	boundary string
}

// ScanMIME walks the raw message once, in linear time, tracking multipart
// boundaries and embedded message/rfc822 entities, and fails when the
// nesting depth exceeds maxDepth or the number of parts exceeds maxParts.
//
// It exists because the MIME parser re-scans nested multiparts whose
// boundaries are never closed, so its cost grows exponentially with depth
// (depth 25 measured at ~10s, depth 30 at >20s of CPU for a 1.4 KB
// message). Rejecting such structures before parsing — and before the
// message is acknowledged — removes that denial-of-service. The scanner is
// deliberately at least as eager as the parser to recognise nesting: it
// follows any boundary parameter it can extract, even from a malformed
// Content-Type header.
func ScanMIME(data []byte, maxDepth, maxParts int) error {
	var (
		stack     []scanFrame
		inHeaders = true
		header    bytes.Buffer
		parts     = 0
	)
	for len(data) > 0 {
		var line []byte
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			line, data = data[:i+1], data[i+1:]
		} else {
			line, data = data, nil
		}
		trimmed := bytes.TrimRight(line, "\r\n")

		if inHeaders {
			if len(bytes.TrimSpace(trimmed)) == 0 {
				// End of this entity's headers.
				inHeaders = false
				ctype := contentTypeOf(header.Bytes())
				header.Reset()
				switch {
				case ctype.boundary != "":
					// The parser descends into any child entity that
					// declares a boundary, whatever its media type, so
					// the scanner must too.
					stack = append(stack, scanFrame{boundary: ctype.boundary})
				case ctype.mediaType == "message/rfc822" || ctype.mediaType == "message/global":
					// The body is itself a message: its headers follow.
					stack = append(stack, scanFrame{})
					inHeaders = true
				}
				if len(stack) > maxDepth {
					return &MIMELimitError{Kind: "depth", Limit: maxDepth}
				}
				continue
			}
			if header.Len()+len(line) <= maxScannedHeaderBytes {
				header.Write(line)
			}
			continue
		}

		if !bytes.HasPrefix(trimmed, []byte("--")) {
			continue
		}
		rest := string(bytes.TrimRight(trimmed[2:], " \t"))
		for i := len(stack) - 1; i >= 0; i-- {
			b := stack[i].boundary
			if b == "" {
				continue
			}
			if rest == b {
				// Delimiter: everything nested inside frame i is closed and
				// a new part of frame i begins with its headers.
				stack = stack[:i+1]
				parts++
				if parts > maxParts {
					return &MIMELimitError{Kind: "parts", Limit: maxParts}
				}
				inHeaders = true
				break
			}
			if rest == b+"--" {
				// Close delimiter: frame i and everything inside it end.
				stack = stack[:i]
				break
			}
		}
	}
	return nil
}

type scannedContentType struct {
	mediaType string
	boundary  string
}

// contentTypeOf extracts the media type and boundary from a raw header
// block, unfolding continuation lines.
func contentTypeOf(block []byte) scannedContentType {
	var value string
	found := false
	for _, raw := range bytes.Split(block, []byte("\n")) {
		l := string(bytes.TrimRight(raw, "\r"))
		if l == "" {
			continue
		}
		if l[0] == ' ' || l[0] == '\t' {
			if found {
				value += " " + strings.TrimSpace(l)
			}
			continue
		}
		if found {
			break // first Content-Type header wins, as in the parser
		}
		if k, v, ok := strings.Cut(l, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "Content-Type") {
			value = strings.TrimSpace(v)
			found = true
		}
	}
	if !found {
		return scannedContentType{}
	}
	var ct scannedContentType
	if mt, params, err := mime.ParseMediaType(value); err == nil {
		ct.mediaType = strings.ToLower(mt)
		ct.boundary = params["boundary"]
	} else {
		mt, _, _ := strings.Cut(value, ";")
		ct.mediaType = strings.ToLower(strings.TrimSpace(mt))
	}
	if ct.boundary == "" {
		if m := boundaryParamRe.FindStringSubmatch(value); m != nil {
			ct.boundary = m[1] + m[2]
		}
	}
	return ct
}
