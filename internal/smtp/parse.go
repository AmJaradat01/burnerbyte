package smtp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/textproto"
	"strings"
	"time"

	"github.com/jhillyerd/enmime/v2"
)

// errParseTimeout is returned when a message could not be parsed within the
// time budget (or no parse slot freed up in time).
var errParseTimeout = errors.New("mime parse exceeded its time budget")

// parsePool runs MIME parsing on a bounded number of goroutines with a time
// budget per message.
//
// Go cannot pre-empt a goroutine, so a parse that overruns keeps its slot
// until it actually returns; what the pool guarantees is that at most
// `workers` parses are ever burning CPU, and that the caller stops waiting
// after `timeout` and moves on. Combined with the ScanMIME pre-check (which
// removes the known exponential shapes before the message is accepted), no
// single message can pin the process.
//
// On timeout the caller stores the message as raw text (see
// fallbackEnvelope) rather than dropping it: the sender has already been
// told 250 and the recipient should still see what arrived.
type parsePool struct {
	slots   chan struct{}
	timeout time.Duration
	parser  *enmime.Parser
}

func newParsePool(workers int, timeout time.Duration, maxParts int) *parsePool {
	if workers <= 0 {
		workers = 1
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &parsePool{
		slots:   make(chan struct{}, workers),
		timeout: timeout,
		// MaxMIMEParts is the parser's own guard against part floods; the
		// pre-scan enforces the same limit earlier.
		parser: enmime.NewParser(enmime.MaxMIMEParts(maxParts), enmime.SkipMalformedParts(true)),
	}
}

type parseResult struct {
	env *enmime.Envelope
	err error
}

// Parse parses data within the pool's time budget.
func (p *parsePool) Parse(ctx context.Context, data []byte) (*enmime.Envelope, error) {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	select {
	case p.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, errParseTimeout
	}
	done := make(chan parseResult, 1)
	go func() {
		defer func() { <-p.slots }()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("smtp: mime parser panicked", "panic", r)
				done <- parseResult{err: errors.New("mime parser panicked")}
			}
		}()
		env, err := p.parser.ReadEnvelope(bytes.NewReader(data))
		done <- parseResult{env: env, err: err}
	}()
	select {
	case r := <-done:
		return r.env, r.err
	case <-ctx.Done():
		return nil, errParseTimeout
	}
}

// parsedMessage is what processing needs from a message, whether it came
// from the MIME parser or the raw fallback.
type parsedMessage struct {
	MessageID   string
	Subject     string
	Text        string
	HTML        string
	Headers     map[string]string
	Attachments []InboundAttachment
}

func fromEnvelope(env *enmime.Envelope) *parsedMessage {
	pm := &parsedMessage{
		MessageID: env.GetHeader("Message-ID"),
		Subject:   env.GetHeader("Subject"),
		Text:      env.Text,
		HTML:      env.HTML,
		Headers:   make(map[string]string),
	}
	for _, key := range env.GetHeaderKeys() {
		pm.Headers[key] = env.GetHeader(key)
	}
	for _, att := range env.Attachments {
		pm.Attachments = append(pm.Attachments, InboundAttachment{
			Filename: att.FileName, ContentType: att.ContentType, Data: att.Content,
		})
	}
	// Inline parts with a filename (images embedded in HTML).
	for _, att := range env.Inlines {
		if att.FileName != "" {
			pm.Attachments = append(pm.Attachments, InboundAttachment{
				Filename: att.FileName, ContentType: att.ContentType, Data: att.Content,
			})
		}
	}
	return pm
}

// maxFallbackHeaderBytes bounds the header block read by the fallback.
const maxFallbackHeaderBytes = 256 * 1024

// fallbackMessage builds a message from raw bytes when MIME parsing failed or
// timed out: top-level headers are read with net/textproto (linear and
// bounded), the subject is decoded if possible, and the whole raw message is
// kept as the text body so nothing the sender transmitted is lost.
func fallbackMessage(data []byte) *parsedMessage {
	pm := &parsedMessage{Headers: map[string]string{}, Text: string(data)}
	hdrBlock := data
	if len(hdrBlock) > maxFallbackHeaderBytes {
		hdrBlock = hdrBlock[:maxFallbackHeaderBytes]
	}
	tp := textproto.NewReader(bufio.NewReader(io.MultiReader(bytes.NewReader(hdrBlock), strings.NewReader("\r\n\r\n"))))
	if h, err := tp.ReadMIMEHeader(); err == nil || len(h) > 0 {
		dec := &mime.WordDecoder{}
		for k, v := range h {
			if len(v) == 0 {
				continue
			}
			val := v[0]
			if d, err := dec.DecodeHeader(val); err == nil {
				val = d
			}
			pm.Headers[k] = val
		}
	}
	pm.MessageID = pm.Headers["Message-Id"]
	if pm.MessageID == "" {
		pm.MessageID = pm.Headers["Message-ID"]
	}
	pm.Subject = pm.Headers["Subject"]
	if pm.Subject == "" {
		pm.Subject = "(unparsed message)"
	}
	return pm
}
