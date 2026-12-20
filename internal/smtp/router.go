package smtp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	redisrepo "github.com/amjaradat01/burnerbyte/internal/repository/redis"
)

// Router determines if an inbound email should be accepted or rejected.
type Router struct {
	domainRepo     *postgres.DomainRepo
	inboxRepoRedis *redisrepo.InboxRepo
	inboxRepoPG    *postgres.InboxRepo

	usage     inboxUsager
	maxEmails int
	maxBytes  int64
}

// inboxUsager reports an inbox's stored email count and bytes;
// *postgres.EmailRepo implements it.
type inboxUsager interface {
	InboxUsage(ctx context.Context, inboxID uuid.UUID) (count int64, bytes int64, err error)
}

// ErrMailboxFull is returned when accepting a message would exceed an
// inbox's email-count or byte limit.
var ErrMailboxFull = errors.New("mailbox full")

// SetQuota enables per-inbox limits (0 disables a limit).
func (r *Router) SetQuota(usage *postgres.EmailRepo, maxEmails int, maxBytes int64) {
	if usage != nil {
		r.usage = usage
	}
	r.maxEmails, r.maxBytes = maxEmails, maxBytes
}

// CheckQuota reports ErrMailboxFull if storing incoming more bytes in the
// inbox would exceed its limits. A lookup failure is not treated as full:
// the store-time check in Handler.Process is the backstop.
func (r *Router) CheckQuota(ctx context.Context, inboxID string, incoming int64) error {
	return checkInboxQuota(ctx, r.usage, inboxID, incoming, r.maxEmails, r.maxBytes)
}

func checkInboxQuota(ctx context.Context, usage inboxUsager, inboxID string, incoming int64, maxEmails int, maxBytes int64) error {
	if usage == nil || (maxEmails <= 0 && maxBytes <= 0) {
		return nil
	}
	id, err := uuid.Parse(inboxID)
	if err != nil {
		return nil
	}
	count, size, err := usage.InboxUsage(ctx, id)
	if err != nil {
		return nil
	}
	if maxEmails > 0 && count >= int64(maxEmails) {
		return fmt.Errorf("%w: %d emails (limit %d)", ErrMailboxFull, count, maxEmails)
	}
	if maxBytes > 0 && size+incoming > maxBytes {
		return fmt.Errorf("%w: %d bytes stored, %d incoming (limit %d)", ErrMailboxFull, size, incoming, maxBytes)
	}
	return nil
}

func NewRouter(
	domainRepo *postgres.DomainRepo,
	inboxRepoRedis *redisrepo.InboxRepo,
	inboxRepoPG *postgres.InboxRepo,
) *Router {
	return &Router{
		domainRepo:     domainRepo,
		inboxRepoRedis: inboxRepoRedis,
		inboxRepoPG:    inboxRepoPG,
	}
}

// CanAccept checks if the recipient address maps to a valid, active inbox.
// Returns the inbox ID if accepted, or an error for rejection.
func (r *Router) CanAccept(ctx context.Context, rcptTo string) (string, error) {
	addr := strings.ToLower(strings.TrimSpace(rcptTo))
	parts := strings.SplitN(addr, "@", 2)
	if len(parts) != 2 {
		return "", fmt.Errorf("invalid address format")
	}

	// Check domain exists
	_, err := r.domainRepo.GetByName(ctx, parts[1])
	if err != nil {
		return "", fmt.Errorf("unknown domain: %s", parts[1])
	}

	// Check inbox in Redis first
	inboxID, err := r.inboxRepoRedis.Get(ctx, addr)
	if err == nil && inboxID != "" {
		return inboxID, nil
	}

	// Fallback to PG
	inbox, err := r.inboxRepoPG.GetByFullAddress(ctx, addr)
	if err != nil {
		return "", fmt.Errorf("unknown recipient: %s", addr)
	}
	if !inbox.IsActive || time.Now().After(inbox.ExpiresAt) {
		return "", fmt.Errorf("inbox expired: %s", addr)
	}

	return inbox.ID.String(), nil
}
