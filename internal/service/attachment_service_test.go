package service

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// newAttachmentSvcWithOwner builds an AttachmentService whose mocked database
// resolves any storage-key lookup to an attachment -> email -> inbox chain where
// the inbox is owned by inboxOwner, and whose registry holds the attachment's
// file on local disk.
// legacyProvider is the provider the mocked attachment row names; it holds
// the attachment's file on local disk.
var legacyProvider = uuid.MustParse("6f1c0a52-3b7e-4c51-9d0e-2f6a8c4b1e01")

func newAttachmentSvcWithOwner(t *testing.T, inboxOwner uuid.UUID) *AttachmentService {
	t.Helper()
	now := time.Now()
	emailID := uuid.New()
	inboxID := uuid.New()
	local, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := local.Put(context.Background(), "attachments/x/y/file.pdf", strings.NewReader("%PDF-1.7"), 8, "application/pdf"); err != nil {
		t.Fatal(err)
	}
	reg := storage.NewManager(nil, nil)
	reg.Register(legacyProvider, local, true)

	db := &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "storage_key = $1"):
				// AttachmentRepo.GetByStorageKey: id, email_id, filename,
				// content_type, size_bytes, storage_key, provider_id, created_at
				return &mockRow{values: []any{
					uuid.New(), emailID, "file.pdf", "application/pdf",
					int64(1234), "attachments/x/y/file.pdf", legacyProvider, now,
				}}
			case strings.Contains(sql, "FROM emails"):
				// EmailRepo.GetByID (15 cols).
				return &mockRow{values: []any{
					emailID, inboxID, nil, "from@a.com", "to@b.com", nil, nil, nil,
					true, any(nil), int64(1234), float32(0), false, now, now,
				}}
			case strings.Contains(sql, "JOIN team_memberships tm"):
				// InboxRepo.GetAccessibleByID (13 cols): a row only for the
				// creator who is still a member of the inbox's team ($2).
				if args[1].(uuid.UUID) != inboxOwner {
					return &mockRow{err: pgx.ErrNoRows}
				}
				return &mockRow{values: []any{
					inboxID, uuid.New(), uuid.New(), inboxOwner, "addr", "addr@b.com",
					true, now, now, (*string)(nil), "b.com", uuid.New(), uuid.New(),
				}}
			default:
				return &mockRow{err: pgx.ErrNoRows}
			}
		},
	}

	svc := NewAttachmentService(
		postgres.NewAttachmentRepo(db),
		postgres.NewEmailRepo(db),
		postgres.NewInboxRepo(db),
		reg,
		25,
		15*time.Minute,
	)
	svc.SetTeamPermissionChecker(allowAllPerms())
	return svc
}

// openLegacy opens an attachment through a pre-1.30 /files link and reads
// it, closing the body.
func openLegacy(svc *AttachmentService, ctx context.Context, key string, user uuid.UUID) (string, error) {
	_, body, _, err := svc.OpenByLegacyKey(ctx, key, user)
	if err != nil {
		return "", err
	}
	defer body.Close()
	b, err := io.ReadAll(body)
	return string(b), err
}

// TestAttachmentOpenByLegacyKey guards the /files authorization that closes
// the attachment IDOR: the key alone is not a capability, so only someone
// who may read the inbox gets the file, from the provider that holds it.
func TestAttachmentOpenByLegacyKey(t *testing.T) {
	owner := uuid.New()
	key := "burnerbyte/attachments/x/y/file.pdf"

	t.Run("owner allowed", func(t *testing.T) {
		svc := newAttachmentSvcWithOwner(t, owner)
		body, err := openLegacy(svc, asUser(owner), key, owner)
		if err != nil || body != "%PDF-1.7" {
			t.Fatalf("owner should get the file, got %q, %v", body, err)
		}
	})

	t.Run("owner whose team role lacks emails.view denied", func(t *testing.T) {
		svc := newAttachmentSvcWithOwner(t, owner)
		svc.SetTeamPermissionChecker(denyPerms("team.emails.view"))
		_, err := openLegacy(svc, asUser(owner), key, owner)
		if err == nil || !strings.Contains(err.Error(), "forbidden") {
			t.Fatalf("custom role without team.emails.view must be refused, got: %v", err)
		}
	})

	t.Run("non-owner denied", func(t *testing.T) {
		svc := newAttachmentSvcWithOwner(t, owner)
		attacker := uuid.New()
		_, err := openLegacy(svc, context.Background(), key, attacker)
		if err == nil {
			t.Fatal("IDOR: a non-owner was authorized to read an attachment by key")
		}
		// Inaccessible looks exactly like nonexistent.
		if !errors.Is(err, postgres.ErrNotFound) {
			t.Fatalf("expected a not-found error, got: %v", err)
		}
	})

	t.Run("malformed key rejected without a lookup", func(t *testing.T) {
		// No bucket separator: must be rejected before any repository call.
		svc := newAttachmentSvcWithOwner(t, owner)
		if _, err := openLegacy(svc, context.Background(), "nokeyhere", owner); err == nil {
			t.Fatal("a key with no bucket segment should be rejected")
		}
	})
}
