package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// ObjectStorage is the interface for storing and retrieving attachment files.
// Implemented by *minio.Client and *storage.LocalFS.
type ObjectStorage interface {
	PutObject(ctx context.Context, bucket, key string, reader io.Reader, size int64, opts minio.PutObjectOptions) (minio.UploadInfo, error)
	RemoveObject(ctx context.Context, bucket, key string, opts minio.RemoveObjectOptions) error
	PresignedGetObject(ctx context.Context, bucket, key string, expiry time.Duration, reqParams url.Values) (*url.URL, error)
}

// bucketSource is implemented by *storage.Manager: it reports the bucket of
// the backend currently in use, which changes on a storage hot-reload.
type bucketSource interface {
	Bucket() string
}

// deletionDequeuer removes keys from storage_deletion_queue once their
// objects have been deleted directly.
type deletionDequeuer interface {
	Complete(ctx context.Context, keys []string) error
}

type AttachmentService struct {
	attachmentRepo *postgres.AttachmentRepo
	emailRepo      *postgres.EmailRepo
	inboxRepo      *postgres.InboxRepo
	s3             ObjectStorage
	bucket         string
	maxSizeMB      int
	maxSizeMBFn    func() int
	presignedTTL   time.Duration
	deletionQueue  deletionDequeuer
	perms          TeamPermissionChecker
}

// SetTeamPermissionChecker installs the RBAC check attachment downloads run
// against the caller's team role (team.emails.view). Without one, downloads
// are refused.
func (s *AttachmentService) SetTeamPermissionChecker(p TeamPermissionChecker) { s.perms = p }

// SetMaxSizeMBSource makes the platform attachment-size cap a live value
// (e.g. cfg.RuntimeDefaults().MaxAttachmentSizeMB) instead of the number
// captured at construction, so an admin change applies without a restart.
func (s *AttachmentService) SetMaxSizeMBSource(fn func() int) {
	s.maxSizeMBFn = fn
}

// SetDeletionQueue lets DeleteByEmail dequeue the keys it removed itself, so
// the storage_deletion job does not repeat the work.
func (s *AttachmentService) SetDeletionQueue(q deletionDequeuer) {
	s.deletionQueue = q
}

// currentBucket returns the bucket of the storage backend in use right now.
// The bucket captured at startup goes stale when the admin storage editor
// reloads the backend, which sent uploads and presigned URLs to the old one.
func (s *AttachmentService) currentBucket() string {
	if bs, ok := s.s3.(bucketSource); ok {
		if b := bs.Bucket(); b != "" {
			return b
		}
	}
	return s.bucket
}

func (s *AttachmentService) currentMaxSizeMB() int {
	if s.maxSizeMBFn != nil {
		if n := s.maxSizeMBFn(); n > 0 {
			return n
		}
	}
	return s.maxSizeMB
}

func NewAttachmentService(
	attachmentRepo *postgres.AttachmentRepo,
	emailRepo *postgres.EmailRepo,
	inboxRepo *postgres.InboxRepo,
	s3 ObjectStorage,
	cfg config.MinIOConfig,
	maxSizeMB int,
	presignedTTL time.Duration,
) *AttachmentService {
	if presignedTTL <= 0 {
		presignedTTL = 15 * time.Minute
	}
	return &AttachmentService{
		attachmentRepo: attachmentRepo,
		emailRepo:      emailRepo,
		inboxRepo:      inboxRepo,
		s3:             s3,
		bucket:         cfg.Bucket,
		maxSizeMB:      maxSizeMB,
		presignedTTL:   presignedTTL,
	}
}

// PutAttachment uploads an attachment's content and completes a, whose ID,
// EmailID, Filename and ContentType the caller sets, with its size and
// storage key. It does not store the attachment row: the caller inserts it
// with its email in one transaction (EmailRepo.CreateWithAttachments). The
// key is derived from the email and attachment IDs, so uploading the same
// attachment again overwrites the object instead of adding one. An object
// whose row is never committed is deleted by the storage orphan sweep.
// Content over the platform cap is refused with domain.ErrAttachmentTooLarge.
func (s *AttachmentService) PutAttachment(ctx context.Context, a *domain.Attachment, data []byte) error {
	maxSizeMB := s.currentMaxSizeMB()
	maxBytes := int64(maxSizeMB) * 1024 * 1024
	if int64(len(data)) > maxBytes {
		return fmt.Errorf("%w (%dMB)", domain.ErrAttachmentTooLarge, maxSizeMB)
	}
	a.StorageKey = fmt.Sprintf("attachments/%s/%s/%s", a.EmailID, a.ID, sanitizeFilename(a.Filename))
	a.SizeBytes = int64(len(data))
	if _, err := s.s3.PutObject(ctx, s.currentBucket(), a.StorageKey, bytes.NewReader(data), a.SizeBytes,
		minio.PutObjectOptions{ContentType: a.ContentType}); err != nil {
		return fmt.Errorf("upload to s3: %w", err)
	}
	return nil
}

// RemoveAttachments deletes uploaded objects whose rows will not be stored.
// It is best-effort: the orphan sweep deletes any it misses.
func (s *AttachmentService) RemoveAttachments(ctx context.Context, keys []string) {
	bucket := s.currentBucket()
	for _, k := range keys {
		if err := s.s3.RemoveObject(ctx, bucket, k, minio.RemoveObjectOptions{}); err != nil {
			slog.Warn("remove unstored attachment object", "key", k, "error", err)
		}
	}
}

func (s *AttachmentService) GetDownloadURL(ctx context.Context, attachmentID, userID uuid.UUID) (string, error) {
	a, err := s.attachmentRepo.GetByID(ctx, attachmentID)
	if err != nil {
		return "", err
	}

	if err := s.checkOwnership(ctx, a, userID); err != nil {
		return "", err
	}

	// Set response headers on the presigned URL to force download and prevent XSS
	safeFilename := strings.NewReplacer(`"`, `'`, "\n", "", "\r", "").Replace(a.Filename)
	reqParams := url.Values{}
	reqParams.Set("response-content-disposition", fmt.Sprintf("attachment; filename=\"%s\"", safeFilename))

	presignedURL, err := s.s3.PresignedGetObject(ctx, s.currentBucket(), a.StorageKey, s.presignedTTL, reqParams)
	if err != nil {
		return "", fmt.Errorf("generate presigned url: %w", err)
	}

	return presignedURL.String(), nil
}

// objectOpener is implemented by *storage.Manager.
type objectOpener interface {
	OpenObject(ctx context.Context, bucket, key string) (io.ReadCloser, int64, error)
}

// OpenAttachment authorizes the caller exactly as GetDownloadURL does and
// opens the attachment's content for the API to stream. emailID must be the
// email the attachment belongs to. The caller closes the reader.
func (s *AttachmentService) OpenAttachment(ctx context.Context, emailID, attachmentID, userID uuid.UUID) (*domain.Attachment, io.ReadCloser, int64, error) {
	a, err := s.attachmentRepo.GetByID(ctx, attachmentID)
	if err != nil {
		return nil, nil, 0, err
	}
	if a.EmailID != emailID {
		return nil, nil, 0, notFound("attachment not found")
	}
	if err := s.checkOwnership(ctx, a, userID); err != nil {
		return nil, nil, 0, err
	}
	opener, ok := s.s3.(objectOpener)
	if !ok {
		return nil, nil, 0, fmt.Errorf("storage backend cannot stream attachments")
	}
	r, size, err := opener.OpenObject(ctx, s.currentBucket(), a.StorageKey)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("open attachment: %w", err)
	}
	return a, r, size, nil
}

// checkOwnership returns nil only when userID owns the inbox the attachment's
// email belongs to, is still a member of the team holding that inbox's
// domain assignment, and holds team.emails.view there. This is the single authorization rule for attachment
// access; anything else is "attachment not found" so ids can't be probed.
func (s *AttachmentService) checkOwnership(ctx context.Context, a *domain.Attachment, userID uuid.UUID) error {
	email, err := s.emailRepo.GetByID(ctx, a.EmailID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return notFound("attachment not found")
		}
		return err
	}
	inbox, err := s.inboxRepo.GetAccessibleByID(ctx, email.InboxID, userID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return notFound("attachment not found")
		}
		return err
	}
	if err := enforceAPIKeyInboxTeam(ctx, s.inboxRepo, email.InboxID); err != nil {
		return err
	}
	// Reading an attachment is reading the email: the caller's team role
	// must hold team.emails.view.
	return requireTeamPermission(ctx, s.perms, userID, inbox.OrgID, inbox.TeamID, permEmailsView)
}

// AuthorizeKeyAccess verifies that userID may read the file served at the given
// local-storage URL key. The key is "{bucket}/{storage_key}" (see LocalFS.
// PresignedGetObject); the bucket segment is stripped to recover the stored
// storage_key, the attachment is resolved by it, and ownership is enforced.
// The local-FS /files endpoint carries no signature or expiry, so without this
// any authenticated user could read any attachment by key (IDOR).
func (s *AttachmentService) AuthorizeKeyAccess(ctx context.Context, urlKey string, userID uuid.UUID) error {
	// Strip the leading bucket segment. Bucket names contain no "/", so the
	// remainder is exactly the stored storage_key ("attachments/<email>/...").
	parts := strings.SplitN(urlKey, "/", 2)
	if len(parts) != 2 || parts[1] == "" {
		return fmt.Errorf("forbidden: invalid key")
	}
	a, err := s.attachmentRepo.GetByStorageKey(ctx, parts[1])
	if err != nil {
		return err
	}
	return s.checkOwnership(ctx, a, userID)
}

// DeleteByEmail removes an email's attachment rows and their objects. The
// row delete fires the attachments trigger, which queues every key in
// storage_deletion_queue; the objects are then removed right away and the
// keys dequeued. Anything that fails here stays queued and is retried by the
// storage_deletion job, so a storage outage cannot leak objects.
func (s *AttachmentService) DeleteByEmail(ctx context.Context, emailID uuid.UUID) error {
	keys, err := s.attachmentRepo.DeleteByEmail(ctx, emailID)
	if err != nil {
		return err
	}
	bucket := s.currentBucket()
	var removed []string
	for _, key := range keys {
		if err := s.s3.RemoveObject(ctx, bucket, key, minio.RemoveObjectOptions{}); err != nil {
			slog.Warn("attachment object removal failed; left queued for retry", "key", key, "error", err)
			continue
		}
		removed = append(removed, key)
	}
	if s.deletionQueue != nil && len(removed) > 0 {
		if err := s.deletionQueue.Complete(ctx, removed); err != nil {
			slog.Warn("failed to dequeue removed attachment keys", "count", len(removed), "error", err)
		}
	}
	return nil
}

// sanitizeFilename strips path traversal sequences and dangerous characters
// from attachment filenames to prevent S3 key manipulation.
func sanitizeFilename(name string) string {
	// Extract just the base filename, stripping any directory components
	name = filepath.Base(name)
	// Remove null bytes
	name = strings.ReplaceAll(name, "\x00", "")
	// Replace path separators that survived Base()
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, "\\", "_")
	name = strings.ReplaceAll(name, "..", "_")
	if name == "" || name == "." {
		name = "unnamed"
	}
	// Limit length
	if len(name) > 255 {
		name = name[:255]
	}
	return name
}
