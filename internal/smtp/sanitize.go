package smtp

import (
	"strings"
	"unicode/utf8"
)

// cleanText makes s safe for a Postgres TEXT/VARCHAR or JSONB value: invalid
// UTF-8 is replaced with U+FFFD and NUL bytes are removed (Postgres rejects
// both, and jsonb rejects the \u0000 escape). Before this, a single NUL in a
// subject or header made the INSERT fail after the sender had already been
// told 250, and the message was lost.
func cleanText(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	if strings.IndexByte(s, 0) >= 0 {
		s = strings.ReplaceAll(s, "\x00", "")
	}
	return s
}

// clip truncates s to at most maxBytes without splitting a UTF-8 sequence.
func clip(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// sanitizeInbound cleans every free-text field of an inbound email in place
// and clips the ones stored in length-limited columns.
func sanitizeInbound(e *InboundEmail) {
	e.MessageID = clip(cleanText(e.MessageID), 995)
	e.From = clip(cleanText(e.From), 320)
	e.To = clip(cleanText(e.To), 320)
	e.Subject = cleanText(e.Subject)
	e.BodyText = cleanText(e.BodyText)
	e.BodyHTML = cleanText(e.BodyHTML)
	if len(e.Headers) > 0 {
		clean := make(map[string]string, len(e.Headers))
		for k, v := range e.Headers {
			clean[cleanText(k)] = cleanText(v)
		}
		e.Headers = clean
	}
	for i := range e.Attachments {
		e.Attachments[i].Filename = clip(cleanText(e.Attachments[i].Filename), 255)
		e.Attachments[i].ContentType = clip(cleanText(e.Attachments[i].ContentType), 255)
	}
}
