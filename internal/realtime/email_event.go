package realtime

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// PreviewMaxRunes caps the body preview carried by realtime email events.
const PreviewMaxRunes = 200

// EmailReceivedData is the payload of an "email.received" realtime event.
//
// It is deliberately metadata only. Publishing the whole stored email (body
// text, sanitised HTML, raw headers) put up to max_size bytes on the Redis
// `bb:inbox` channel per recipient, enough to trip Redis's pub/sub client
// output-buffer limit and disconnect every subscriber. Clients that need
// the body fetch GET /emails/{id}; the field names match domain.Email so
// existing consumers (from_address, to_address, subject, inbox_id) keep
// working unchanged.
type EmailReceivedData struct {
	ID          uuid.UUID `json:"id"`
	EmailID     uuid.UUID `json:"email_id"`
	InboxID     uuid.UUID `json:"inbox_id"`
	FromAddress string    `json:"from_address"`
	// FromName is the From header's display name, so a client can tell
	// whether the new email matches a search on the sender's name.
	FromName       string    `json:"from_name,omitempty"`
	ToAddress      string    `json:"to_address"`
	Subject        string    `json:"subject"`
	Preview        string    `json:"preview"`
	SizeBytes      int64     `json:"size_bytes"`
	HasAttachments bool      `json:"has_attachments"`
	SpamScore      float32   `json:"spam_score"`
	IsRead         bool      `json:"is_read"`
	ReceivedAt     time.Time `json:"received_at"`
}

// NewEmailReceivedData builds the metadata payload for a stored email.
func NewEmailReceivedData(e *domain.Email) EmailReceivedData {
	d := EmailReceivedData{
		ID:             e.ID,
		EmailID:        e.ID,
		InboxID:        e.InboxID,
		FromAddress:    truncateRunes(e.FromAddress, 320),
		ToAddress:      truncateRunes(e.ToAddress, 320),
		SizeBytes:      e.SizeBytes,
		HasAttachments: e.HasAttachments,
		SpamScore:      e.SpamScore,
		IsRead:         e.IsRead,
		ReceivedAt:     e.ReceivedAt,
	}
	if h, ok := e.RawHeaders.(map[string]string); ok {
		d.FromName = truncateRunes(domain.SenderDisplayName(h["From"]), 320)
	}
	if e.Subject != nil {
		d.Subject = truncateRunes(*e.Subject, 998)
	}
	if e.BodyText != nil {
		d.Preview = Preview(*e.BodyText, PreviewMaxRunes)
	}
	return d
}

// Preview collapses whitespace and returns at most maxRunes runes of s,
// never splitting a UTF-8 sequence.
func Preview(s string, maxRunes int) string {
	var b strings.Builder
	n := 0
	space := false
	for _, r := range s {
		if n >= maxRunes {
			break
		}
		if r == utf8.RuneError || (unicode.IsControl(r) && !unicode.IsSpace(r)) {
			continue
		}
		if unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if space {
			if n+1 >= maxRunes {
				break
			}
			b.WriteByte(' ')
			n++
			space = false
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes])
}
