package smtp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	redisrepo "github.com/amjaradat01/burnerbyte/internal/repository/redis"
)

// Blocked file extensions for security
var blockedExtensions = map[string]bool{
	".exe": true, ".bat": true, ".cmd": true, ".com": true,
	".msi": true, ".scr": true, ".pif": true, ".vbs": true,
	".js": true, ".wsh": true, ".wsf": true, ".ps1": true,
	".hta": true, ".cpl": true, ".reg": true, ".inf": true,
}

// InboundEmail represents a parsed inbound email.
type InboundEmail struct {
	MessageID    string
	From         string
	To           string
	Subject      string
	BodyText     string
	BodyHTML     string
	Headers      map[string]string
	SizeBytes    int64
	Attachments  []InboundAttachment
	ReceivedAt   time.Time
	ConnectingIP string

	// DeliveryKey, when set, makes Process idempotent per (key, recipient):
	// the stored email's ID is derived from both, and a call for a pair
	// that is already stored stores nothing and succeeds. The spool sets it
	// so that replaying a message after a crash cannot store a recipient's
	// copy twice. It must be secret and random (see SpoolMeta.DeliveryKey):
	// email IDs are derived from it.
	DeliveryKey string

	// htmlSanitized reports that BodyHTML has already been through
	// sanitizeBodyHTML. The spool worker sanitises once per message and
	// sets it, so Process does not repeat the work for every recipient.
	htmlSanitized bool
}

type InboundAttachment struct {
	Filename    string
	ContentType string
	Data        []byte
}

// Handler processes inbound emails and stores them.
type Handler struct {
	inboxRepoPG       *postgres.InboxRepo
	inboxRepoRedis    *redisrepo.InboxRepo
	emailRepo         *postgres.EmailRepo
	assignmentRepo    *postgres.DomainAssignmentRepo
	webhookDispatcher WebhookDispatcher
	hub               RealtimeHub
	notifHub          NotifHub
	publisher         *realtime.Publisher
	attachmentStorer  AttachmentStorer
	settingsChecker   SettingsChecker
	auditRecorder     AuditRecorder

	spf       *SPFChecker
	maxEmails int
	maxBytes  int64
}

// ErrPermanent marks a processing failure that retrying cannot fix (unknown
// or expired inbox, inbox over quota). The spool drops such recipients
// instead of retrying them.
var ErrPermanent = errors.New("permanent delivery failure")

// deliveryNamespace scopes the email IDs derived from spool delivery keys.
var deliveryNamespace = uuid.MustParse("5b0c6f3e-2f7d-4b1a-9c3e-8d2a41f0b7c5")

// deliveryEmailID is the ID of the email stored for one recipient of one
// spooled message: the same for every attempt, different for every
// recipient and message.
func deliveryEmailID(key, recipient string) uuid.UUID {
	return uuid.NewSHA1(deliveryNamespace, []byte(key+"\x00"+recipient))
}

func permanentf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrPermanent, fmt.Sprintf(format, args...))
}

// SetSPFChecker installs the cached, time-bounded SPF lookup used in spam
// scoring. Without one, the SPF check is skipped.
func (h *Handler) SetSPFChecker(c *SPFChecker) { h.spf = c }

// SetInboxLimits sets the per-inbox email-count and byte limits enforced
// when storing (0 disables a limit).
func (h *Handler) SetInboxLimits(maxEmails int, maxBytes int64) {
	h.maxEmails, h.maxBytes = maxEmails, maxBytes
}

// AuditRecorder records audit events for email delivery.
type AuditRecorder interface {
	RecordWithName(ctx context.Context, orgID uuid.UUID, actorID *uuid.UUID, action, resourceType string, resourceID uuid.UUID, resourceName string, metadata any)
}

// WebhookDispatcher dispatches webhook events.
type WebhookDispatcher interface {
	Dispatch(ctx context.Context, teamID uuid.UUID, event string, data any)
}

// RealtimeHub broadcasts messages to WebSocket clients.
type RealtimeHub interface {
	Broadcast(inboxID uuid.UUID, msg interface{})
}

// AttachmentStorer stores email attachments.
type AttachmentStorer interface {
	StoreAttachment(ctx context.Context, emailID uuid.UUID, filename, contentType string, data []byte) (*domain.Attachment, error)
}

// SettingsChecker resolves settings from the cascade.
type SettingsChecker interface {
	ResolveAttachmentsEnabled(ctx context.Context, assignmentID uuid.UUID) (bool, error)
	ResolveMaxAttachmentSize(ctx context.Context, assignmentID uuid.UUID) int
}

// NotifHub pushes user-level notifications.
type NotifHub interface {
	Notify(userID uuid.UUID, msg realtime.Message)
}

func NewHandler(
	inboxRepoPG *postgres.InboxRepo,
	inboxRepoRedis *redisrepo.InboxRepo,
	emailRepo *postgres.EmailRepo,
	assignmentRepo *postgres.DomainAssignmentRepo,
	webhookDispatcher WebhookDispatcher,
	hub RealtimeHub,
	notifHub NotifHub,
	attachmentStorer AttachmentStorer,
	settingsChecker SettingsChecker,
	publisher *realtime.Publisher,
	auditRecorder AuditRecorder,
) *Handler {
	return &Handler{
		inboxRepoPG:       inboxRepoPG,
		inboxRepoRedis:    inboxRepoRedis,
		emailRepo:         emailRepo,
		assignmentRepo:    assignmentRepo,
		webhookDispatcher: webhookDispatcher,
		hub:               hub,
		notifHub:          notifHub,
		publisher:         publisher,
		attachmentStorer:  attachmentStorer,
		settingsChecker:   settingsChecker,
		auditRecorder:     auditRecorder,
	}
}

// Process stores an inbound email. Called by worker goroutines.
func (h *Handler) Process(ctx context.Context, email *InboundEmail) error {
	toAddr := strings.ToLower(strings.TrimSpace(email.To))

	// Fast lookup in Redis
	inboxID, err := h.inboxRepoRedis.Get(ctx, toAddr)
	if err != nil {
		slog.Error("redis inbox lookup failed, falling back to PG", "error", err)
	}

	// routed: Redis maps the address to an inbox. CreateInbox writes that
	// key before its transaction commits, so a routed address whose row is
	// not visible may belong to an inbox that is being created right now.
	routed := false
	var inbox *domain.Inbox
	if inboxID != "" {
		id, err := uuid.Parse(inboxID)
		if err != nil {
			slog.Warn("corrupt inbox ID in redis, falling back to PG lookup", "raw", inboxID)
			inboxID = "" // Force PG fallback
		} else {
			routed = true
			inbox, err = h.inboxRepoPG.GetByID(ctx, id)
			if errors.Is(err, postgres.ErrNotFound) {
				inboxID = "" // stale cache entry; confirm by address below
			} else if err != nil {
				return fmt.Errorf("inbox lookup by ID: %w", err)
			}
		}
	}
	if inboxID == "" {
		// Fallback to PG
		inbox, err = h.inboxRepoPG.GetByFullAddress(ctx, toAddr)
		if errors.Is(err, postgres.ErrNotFound) && routed {
			// Wait for the creations in flight on the domain to commit or
			// roll back, then look again: a committed inbox is delivered
			// to, one that rolled back is not (its key is removed on
			// rollback), and the answer no longer depends on timing.
			if werr := h.inboxRepoPG.WaitForCreates(ctx, domainOf(toAddr)); werr != nil {
				return fmt.Errorf("inbox lookup for %s: %w", toAddr, werr)
			}
			inbox, err = h.inboxRepoPG.GetByFullAddress(ctx, toAddr)
		}
		if errors.Is(err, postgres.ErrNotFound) {
			return permanentf("inbox not found for %s", toAddr)
		}
		if err != nil {
			return fmt.Errorf("inbox lookup for %s: %w", toAddr, err)
		}
		// Re-populate Redis
		remaining := time.Until(inbox.ExpiresAt)
		if remaining > 0 {
			_ = h.inboxRepoRedis.Set(ctx, toAddr, inbox.ID.String(), remaining)
		}
	}

	if !inbox.IsActive || time.Now().After(inbox.ExpiresAt) {
		return permanentf("inbox expired or inactive: %s", toAddr)
	}

	// Per-inbox limits, re-checked at store time: RCPT/DATA checks can race
	// with other messages for the same inbox.
	if err := checkInboxQuota(ctx, h.emailRepo, inbox.ID.String(), email.SizeBytes, h.maxEmails, h.maxBytes); err != nil {
		return permanentf("%s: %v", toAddr, err)
	}

	// Basic spam scoring
	spamScore := calcSpamScore(ctx, email, h.spf)

	// Sanitize HTML body to prevent stored XSS (unless the caller already
	// did, once for the whole message).
	sanitizedHTML := email.BodyHTML
	if sanitizedHTML != "" && !email.htmlSanitized {
		sanitizedHTML = sanitizeBodyHTML(ctx, sanitizedHTML, defaultSanitizeTimeout)
	}

	// Determine if attachments are expected (optimistic flag)
	expectAttachments := len(email.Attachments) > 0 && h.attachmentStorer != nil && h.settingsChecker != nil
	var attachmentsEnabled bool
	if expectAttachments {
		attachmentsEnabled, _ = h.settingsChecker.ResolveAttachmentsEnabled(ctx, inbox.DomainAssignmentID)
		expectAttachments = attachmentsEnabled
	}

	// Store email with optimistic HasAttachments flag
	id := uuid.New()
	if email.DeliveryKey != "" {
		id = deliveryEmailID(email.DeliveryKey, toAddr)
	}
	e := &domain.Email{
		ID:             id,
		InboxID:        inbox.ID,
		MessageID:      nilIfEmpty(email.MessageID),
		FromAddress:    email.From,
		ToAddress:      email.To,
		Subject:        &email.Subject,
		BodyText:       &email.BodyText,
		BodyHTML:       &sanitizedHTML,
		HasAttachments: expectAttachments,
		RawHeaders:     email.Headers,
		SizeBytes:      email.SizeBytes,
		SpamScore:      spamScore,
		ReceivedAt:     email.ReceivedAt,
		ExpiresAt:      inbox.ExpiresAt,
	}

	if email.DeliveryKey == "" {
		if err := h.emailRepo.Create(ctx, e); err != nil {
			return fmt.Errorf("store email: %w", err)
		}
	} else {
		created, err := h.emailRepo.CreateIfAbsent(ctx, e)
		if err != nil {
			return fmt.Errorf("store email: %w", err)
		}
		if !created {
			// A replay after a crash: this recipient's copy was stored by an
			// earlier attempt, whose notifications already went out (or were
			// lost with the crash). Storing or announcing it again would
			// duplicate it.
			slog.Info("smtp: recipient already stored, skipping",
				"email_id", e.ID, "message_id", email.MessageID, "to", toAddr)
			return nil
		}
	}

	// Store attachments
	var storedCount int
	if expectAttachments {
		maxSize := h.settingsChecker.ResolveMaxAttachmentSize(ctx, inbox.DomainAssignmentID)
		for _, att := range email.Attachments {
			ext := strings.ToLower(filepath.Ext(att.Filename))
			if blockedExtensions[ext] {
				slog.Warn("blocked attachment type", "filename", att.Filename, "ext", ext)
				continue
			}
			if len(att.Data) > maxSize {
				slog.Warn("attachment exceeds max size, skipping", "filename", att.Filename, "size", len(att.Data), "max", maxSize)
				continue
			}
			if _, err := h.attachmentStorer.StoreAttachment(ctx, e.ID, att.Filename, att.ContentType, att.Data); err != nil {
				slog.Error("failed to store attachment", "filename", att.Filename, "error", err)
			} else {
				storedCount++
			}
		}
	}

	// Correct the flag if we expected attachments but none were stored
	if expectAttachments && storedCount == 0 {
		if err := h.emailRepo.SetHasAttachments(ctx, e.ID, false); err != nil {
			slog.Error("failed to correct has_attachments flag", "error", err)
		}
	}

	// Look up domain assignment for analytics metadata and webhook dispatch
	var teamID uuid.UUID
	var domainName string
	if h.assignmentRepo != nil {
		assignment, err := h.assignmentRepo.GetByID(ctx, inbox.DomainAssignmentID)
		if err == nil {
			teamID = assignment.TeamID
			domainName = assignment.DomainName
		}
	}

	// Extract sender domain from From address
	var senderDomain string
	if parts := strings.SplitN(email.From, "@", 2); len(parts) == 2 {
		senderDomain = strings.ToLower(parts[1])
	}

	// Dispatch webhook event
	if h.webhookDispatcher != nil && teamID != uuid.Nil {
		h.webhookDispatcher.Dispatch(ctx, teamID, "email.received", map[string]any{
			"email_id": e.ID, "inbox_id": inbox.ID, "from": email.From, "subject": email.Subject,
		})
	}

	// Record audit event with inbox address as resource_name for searchability
	if h.auditRecorder != nil {
		h.auditRecorder.RecordWithName(ctx, inbox.OrgID, &inbox.CreatedBy, "email.received", "email", e.ID, inbox.FullAddress, map[string]any{
			"from": email.From, "subject": email.Subject, "inbox_id": inbox.ID.String(), "inbox_address": inbox.FullAddress,
		})
	}

	// Broadcast to WebSocket. Metadata only: clients fetch the full email by
	// id. Publishing the stored email put whole bodies on Redis pub/sub.
	event := realtime.Message{Type: "email.received", Data: realtime.NewEmailReceivedData(e)}
	if h.publisher != nil {
		h.publisher.PublishInboxEvent(ctx, inbox.ID, inbox.CreatedBy, inbox.OrgID, e.SizeBytes,
			senderDomain, domainName, teamID, email.ReceivedAt.Hour(), event)
	} else {
		if h.hub != nil {
			h.hub.Broadcast(inbox.ID, event)
		}
		if h.notifHub != nil {
			h.notifHub.Notify(inbox.CreatedBy, event)
		}
	}

	slog.Info("email stored", "email_id", e.ID, "inbox", toAddr, "from", email.From)
	return nil
}

// domainOf returns the part of addr after the last "@".
func domainOf(addr string) string {
	return addr[strings.LastIndex(addr, "@")+1:]
}

// calcSpamScore returns a basic spam score (0.0 = clean, higher = spammier).
// Checks: missing headers, SPF result, suspicious patterns.
func calcSpamScore(ctx context.Context, email *InboundEmail, spf *SPFChecker) float32 {
	var score float32

	// Missing Message-ID
	if email.MessageID == "" {
		score += 1.0
	}
	// Missing or empty subject
	if strings.TrimSpace(email.Subject) == "" {
		score += 0.5
	}
	// SPF fail from headers
	receivedSPF := strings.ToLower(email.Headers["Received-SPF"])
	if strings.Contains(receivedSPF, "fail") {
		score += 2.0
	} else if receivedSPF == "" {
		score += 0.5
	}
	// Missing Date header
	if email.Headers["Date"] == "" {
		score += 0.5
	}
	// Missing From header (different from envelope)
	if email.Headers["From"] == "" {
		score += 1.0
	}

	// Basic SPF check via TXT record lookup (time-bounded and cached).
	if spf != nil && email.ConnectingIP != "" {
		if parts := strings.SplitN(email.From, "@", 2); len(parts) == 2 {
			if txt, ok := spf.Record(ctx, parts[1]); ok {
				if strings.Contains(txt, "-all") && !strings.Contains(txt, email.ConnectingIP) {
					score += 2.0
				}
			}
		}
	}

	if score > 10.0 {
		score = 10.0
	}
	return score
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
