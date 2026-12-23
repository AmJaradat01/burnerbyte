package smtp

import (
	"context"
	"errors"
	"html"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/microcosm-cc/bluemonday"
	nethtml "golang.org/x/net/html"
)

// Bounds on the inline CSS handed to the sanitiser.
//
// bluemonday parses every style attribute it keeps with douceur, whose
// declaration parser is quadratic in the length of one declaration: an
// 800 KB style attribute took over a minute. boundStyles drops style
// attributes before bluemonday sees them, in one linear pass, so the CSS
// parser only ever runs on short inputs and on a bounded total:
//
//   - maxStyleAttrBytes: a style attribute longer than this is removed
//     whole. Real mail keeps each element's inline style well under 1 KiB;
//     at 2 KiB the quadratic term costs microseconds.
//   - maxStyleBytesPerMessage: once this much style text has been kept, every
//     further style attribute in the message is removed. Formatting-heavy
//     newsletters use a few tens of KiB of inline style in total.
//
// Removing a style attribute only loses formatting: the element and its
// content are kept.
const (
	maxStyleAttrBytes       = 2 << 10
	maxStyleBytesPerMessage = 128 << 10
)

// defaultSanitizeTimeout is the time budget for sanitising one message's
// HTML body with the styled policy (and, separately, for the style-free
// fallback). With the style bounds above a 25 MiB body takes well under a
// second; the budget only matters on a starved machine.
const defaultSanitizeTimeout = 30 * time.Second

// sanitizeCheckEvery is how many tokens the pre-pass handles between context
// checks; sanitizeReadChunk caps each read the sanitiser's tokenizer makes,
// so cancellation is noticed at least every 32 KiB of input.
const (
	sanitizeCheckEvery = 256
	sanitizeReadChunk  = 32 << 10
)

// plainHTMLSanitizer is the fallback policy: bluemonday's UGC policy, which
// removes every style attribute without parsing it (linear time).
var plainHTMLSanitizer = bluemonday.UGCPolicy()

// boundStyles returns s with every style attribute removed that is longer
// than maxStyleAttrBytes or that would take the message past
// maxStyleBytesPerMessage. Tags without an oversized style keep their exact
// bytes; a tag that loses its style is re-serialised from its parsed form.
//
// It uses the same tokenizer as bluemonday, so both see the same tags and
// the same raw-text elements, and it is linear in len(s).
func boundStyles(ctx context.Context, s string) (string, error) {
	z := nethtml.NewTokenizer(strings.NewReader(s))
	var b strings.Builder
	b.Grow(len(s))
	budget := maxStyleBytesPerMessage
	var raw []byte
	for n := 0; ; n++ {
		if n%sanitizeCheckEvery == 0 {
			if err := ctx.Err(); err != nil {
				return "", err
			}
		}
		tt := z.Next()
		if tt == nethtml.ErrorToken {
			if err := z.Err(); err != io.EOF {
				return "", err
			}
			return b.String(), nil
		}
		if tt != nethtml.StartTagToken && tt != nethtml.SelfClosingTagToken {
			b.Write(z.Raw())
			continue
		}
		// Token lower-cases names in the tokenizer's buffer; keep the raw
		// bytes first so an untouched tag is written back unchanged.
		raw = append(raw[:0], z.Raw()...)
		tok := z.Token()
		dropped := false
		kept := tok.Attr[:0]
		for _, a := range tok.Attr {
			if a.Key == "style" {
				if len(a.Val) > maxStyleAttrBytes || len(a.Val) > budget {
					dropped = true
					budget = 0 // stop keeping styles for the rest of the message
					continue
				}
				budget -= len(a.Val)
			}
			kept = append(kept, a)
		}
		if !dropped {
			b.Write(raw)
			continue
		}
		tok.Attr = kept
		b.WriteString(tok.String())
	}
}

// ctxReader stops a reader once its context is done, and hands out at most
// sanitizeReadChunk bytes per read so the check runs often.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) > sanitizeReadChunk {
		p = p[:sanitizeReadChunk]
	}
	return c.r.Read(p)
}

// sanitizeHTMLWith runs policy p over s, honouring ctx. When style bounding
// is on, oversized style attributes are removed first (see boundStyles).
func sanitizeHTMLWith(ctx context.Context, p *bluemonday.Policy, s string, boundCSS bool) (string, error) {
	if strings.TrimSpace(s) == "" {
		return s, nil
	}
	if boundCSS {
		var err error
		if s, err = boundStyles(ctx, s); err != nil {
			return "", err
		}
	}
	var out strings.Builder
	out.Grow(len(s))
	if err := p.SanitizeReaderToWriter(ctxReader{ctx: ctx, r: strings.NewReader(s)}, &out); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return out.String(), nil
}

// sanitizeHTML cleans an inbound HTML body with the styled policy. Its cost
// is linear in len(s), and it returns ctx's error once ctx is done.
func sanitizeHTML(ctx context.Context, s string) (string, error) {
	return sanitizeHTMLWith(ctx, htmlSanitizer, s, true)
}

// sanitizeBodyHTML returns a safe version of an inbound HTML body and never
// fails, so a body the sanitiser cannot finish never makes a message
// retryable (a retry would only fail the same way).
//
//  1. The styled policy, within budget.
//  2. If that ran out of time or failed: the style-free policy, within a
//     fresh budget.
//  3. If that failed too: the body HTML-escaped inside <pre>. Nothing in it
//     is markup, so it is safe to show, and what the sender sent is kept.
//
// A done parent context skips straight to step 3.
func sanitizeBodyHTML(parent context.Context, raw string, budget time.Duration) string {
	if budget <= 0 {
		budget = defaultSanitizeTimeout
	}
	attempt := func(p *bluemonday.Policy, boundCSS bool) (string, error) {
		ctx, cancel := context.WithTimeout(parent, budget)
		defer cancel()
		return sanitizeHTMLWith(ctx, p, raw, boundCSS)
	}
	out, err := attempt(htmlSanitizer, true)
	if err == nil {
		return out
	}
	slog.Warn("smtp: html sanitiser did not finish, retrying without inline styles",
		"html_bytes", len(raw), "error", err, "timeout", isTimeout(err))
	if out, err = attempt(plainHTMLSanitizer, false); err == nil {
		return out
	}
	slog.Warn("smtp: html sanitiser did not finish, storing the html as escaped text",
		"html_bytes", len(raw), "error", err, "timeout", isTimeout(err))
	return "<pre>" + html.EscapeString(raw) + "</pre>"
}

func isTimeout(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}
