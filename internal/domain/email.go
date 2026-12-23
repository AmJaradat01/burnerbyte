package domain

import (
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Email struct {
	ID             uuid.UUID    `json:"id"`
	InboxID        uuid.UUID    `json:"inbox_id"`
	MessageID      *string      `json:"message_id,omitempty"`
	FromAddress    string       `json:"from_address"`
	ToAddress      string       `json:"to_address"`
	Subject        *string      `json:"subject,omitempty"`
	BodyText       *string      `json:"body_text,omitempty"`
	BodyHTML       *string      `json:"body_html,omitempty"`
	HasAttachments bool         `json:"has_attachments"`
	RawHeaders     any          `json:"raw_headers,omitempty"`
	SizeBytes      int64        `json:"size_bytes"`
	SpamScore      float32      `json:"spam_score"`
	IsRead         bool         `json:"is_read"`
	ReceivedAt     time.Time    `json:"received_at"`
	ExpiresAt      time.Time    `json:"expires_at"`
	Attachments    []Attachment `json:"attachments,omitempty"`
}

type EmailSummary struct {
	ID          uuid.UUID `json:"id"`
	FromAddress string    `json:"from_address"`
	// FromName is the display name of the From header ("Ada Lovelace" in
	// "Ada Lovelace <ada@example.com>"), empty when the header has none.
	FromName       string    `json:"from_name,omitempty"`
	Subject        *string   `json:"subject,omitempty"`
	Snippet        string    `json:"snippet"`
	HasAttachments bool      `json:"has_attachments"`
	IsRead         bool      `json:"is_read"`
	SizeBytes      int64     `json:"size_bytes"`
	ReceivedAt     time.Time `json:"received_at"`
}

// Sort orders for an inbox's email list.
const (
	EmailSortNewest = "newest"
	EmailSortOldest = "oldest"
)

// MaxEmailQueryRunes bounds the free-text email search term.
const MaxEmailQueryRunes = 200

// EmailFilter narrows and orders an inbox's email list. The zero value lists
// every email, newest first.
type EmailFilter struct {
	// Query is matched as a literal, case-insensitive substring of the
	// sender address, the From header (display name), the subject and the
	// indexed part of the text body. LIKE metacharacters in it are literal.
	Query string
	// Read keeps only read (true) or unread (false) emails when set.
	Read *bool
	// HasAttachments keeps only emails with (true) or without (false)
	// attachments when set.
	HasAttachments *bool
	// ReceivedFrom (inclusive) and ReceivedBefore (exclusive) bound the
	// received time when set.
	ReceivedFrom   *time.Time
	ReceivedBefore *time.Time
	// Sort is EmailSortNewest (default) or EmailSortOldest.
	Sort string
}

// SenderDisplayName returns the display name of a From header value, or ""
// when it has none. The header is the decoded value smtpd stores in
// raw_headers ("Ada Lovelace <ada@example.com>", `"Lovelace, Ada"
// <ada@example.com>`, or a bare address).
func SenderDisplayName(header string) string {
	header = strings.TrimSpace(header)
	if header == "" {
		return ""
	}
	if addr, err := mail.ParseAddress(header); err == nil {
		return strings.TrimSpace(addr.Name)
	}
	// Not RFC 5322 (unquoted specials, a missing angle bracket): take what
	// precedes the address, without quotes.
	if i := strings.LastIndex(header, "<"); i > 0 {
		return strings.Trim(strings.TrimSpace(header[:i]), `"' `)
	}
	return ""
}
