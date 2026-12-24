package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// StorageRegistry is the set of connected storage providers;
// *storage.Manager implements it. New objects go to the active provider;
// every stored object is read and deleted through the provider that holds
// it.
type StorageRegistry interface {
	Active() (uuid.UUID, storage.Provider, error)
	Provider(id uuid.UUID) (storage.Provider, error)
}

// deletionDequeuer removes keys from storage_deletion_queue once their
// objects have been deleted directly.
type deletionDequeuer interface {
	Complete(ctx context.Context, provider uuid.UUID, keys []string) error
}

type AttachmentService struct {
	attachmentRepo *postgres.AttachmentRepo
	emailRepo      *postgres.EmailRepo
	inboxRepo      *postgres.InboxRepo
	storage        StorageRegistry
	maxSizeMB      int
	maxSizeMBFn    func() int
	presignedTTL   time.Duration
	deletionQueue  deletionDequeuer
	perms          TeamPermissionChecker
	apiBaseURL     string
	signedLinks    bool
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

// SetDownloadLinks configures GetDownloadURL: apiBaseURL is the API's public
// base URL (server.base_url), used for the streaming link
// (/api/v1/emails/{id}/attachments/{id}/content) when no signed link is
// issued; signed turns provider-signed links on (storage.signed_links).
func (s *AttachmentService) SetDownloadLinks(apiBaseURL string, signed bool) {
	s.apiBaseURL = strings.TrimRight(apiBaseURL, "/")
	s.signedLinks = signed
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
	registry StorageRegistry,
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
		storage:        registry,
		maxSizeMB:      maxSizeMB,
		presignedTTL:   presignedTTL,
		signedLinks:    true,
	}
}

// PutAttachment uploads an attachment's content to the active storage
// provider and completes a, whose ID, EmailID, Filename and ContentType the
// caller sets, with its size, storage key and provider. It does not store
// the attachment row: the caller inserts it with its email in one
// transaction (EmailRepo.CreateWithAttachments). The key is derived from the
// email and attachment IDs, so uploading the same attachment again
// overwrites the object instead of adding one. An object whose row is never
// committed is deleted by the storage orphan sweep. Content over the
// platform cap is refused with domain.ErrAttachmentTooLarge.
func (s *AttachmentService) PutAttachment(ctx context.Context, a *domain.Attachment, data []byte) error {
	maxSizeMB := s.currentMaxSizeMB()
	maxBytes := int64(maxSizeMB) * 1024 * 1024
	if int64(len(data)) > maxBytes {
		return fmt.Errorf("%w (%dMB)", domain.ErrAttachmentTooLarge, maxSizeMB)
	}
	id, p, err := s.storage.Active()
	if err != nil {
		return fmt.Errorf("upload attachment: %w", err)
	}
	a.StorageKey = fmt.Sprintf("attachments/%s/%s/%s", a.EmailID, a.ID, sanitizeFilename(a.Filename))
	a.SizeBytes = int64(len(data))
	a.ProviderID = id
	if err := p.Put(ctx, a.StorageKey, bytes.NewReader(data), a.SizeBytes, a.ContentType); err != nil {
		return fmt.Errorf("upload attachment: %w", err)
	}
	return nil
}

// RemoveAttachments deletes uploaded objects whose rows will not be stored,
// each from the provider it was uploaded to. It is best-effort: the orphan
// sweep deletes any it misses.
func (s *AttachmentService) RemoveAttachments(ctx context.Context, atts []*domain.Attachment) {
	byProvider := map[uuid.UUID][]string{}
	for _, a := range atts {
		if a != nil && a.StorageKey != "" {
			byProvider[a.ProviderID] = append(byProvider[a.ProviderID], a.StorageKey)
		}
	}
	for id, keys := range byProvider {
		p, err := s.storage.Provider(id)
		if err != nil {
			slog.Warn("remove unstored attachment objects: provider unavailable", "provider_id", id, "error", err)
			continue
		}
		for _, ke := range p.DeleteMany(ctx, keys) {
			slog.Warn("remove unstored attachment object", "provider_id", id, "key", ke.Key, "error", ke.Err)
		}
	}
}

// GetDownloadURL returns a link to download the attachment: a signed link
// from the provider that holds it (time-limited, forcing a download under
// the file's name) when the provider can issue one and signed links are on,
// otherwise the API's streaming endpoint, which needs the caller's
// credentials. Authorization is the same either way.
func (s *AttachmentService) GetDownloadURL(ctx context.Context, attachmentID, userID uuid.UUID) (string, error) {
	a, err := s.attachmentRepo.GetByID(ctx, attachmentID)
	if err != nil {
		return "", err
	}
	if err := s.checkOwnership(ctx, a, userID); err != nil {
		return "", err
	}
	if s.signedLinks {
		p, err := s.storage.Provider(a.ProviderID)
		if err == nil {
			link, serr := p.SignedURL(ctx, a.StorageKey, s.presignedTTL, a.Filename)
			if serr == nil {
				return link, nil
			}
			err = serr
		}
		if !errors.Is(err, storage.ErrSignedURLUnsupported) {
			slog.Warn("signed attachment link unavailable; using the streaming endpoint", "attachment_id", a.ID, "provider_id", a.ProviderID, "error", err)
		}
	}
	return fmt.Sprintf("%s/api/v1/emails/%s/attachments/%s/content", s.apiBaseURL, a.EmailID, a.ID), nil
}

// OpenAttachment authorizes the caller exactly as GetDownloadURL does and
// opens the attachment's content, on the provider that holds it, for the
// API to stream. emailID must be the email the attachment belongs to. The
// caller closes the reader.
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
	return s.open(ctx, a)
}

func (s *AttachmentService) open(ctx context.Context, a *domain.Attachment) (*domain.Attachment, io.ReadCloser, int64, error) {
	p, err := s.storage.Provider(a.ProviderID)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("open attachment: %w", err)
	}
	r, info, err := p.Get(ctx, a.StorageKey)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("open attachment: %w", err)
	}
	return a, r, info.Size, nil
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

// OpenByLegacyKey serves the /api/v1/files?key= links that releases before
// 1.30 issued for local-filesystem attachments. The key is
// "{bucket}/{storage_key}"; the bucket segment is stripped, the attachment is
// resolved by its storage key, the caller is authorized exactly as for any
// download (the link carries no signature, so the key alone is not a
// capability), and the content is opened on the provider that holds it.
func (s *AttachmentService) OpenByLegacyKey(ctx context.Context, urlKey string, userID uuid.UUID) (*domain.Attachment, io.ReadCloser, int64, error) {
	parts := strings.SplitN(urlKey, "/", 2)
	if len(parts) != 2 || parts[1] == "" {
		return nil, nil, 0, notFound("attachment not found")
	}
	a, err := s.attachmentRepo.GetByStorageKey(ctx, parts[1])
	if err != nil {
		return nil, nil, 0, err
	}
	if err := s.checkOwnership(ctx, a, userID); err != nil {
		return nil, nil, 0, err
	}
	return s.open(ctx, a)
}

// DeleteByEmail removes an email's attachment rows and their objects. The
// row delete fires the attachments trigger, which queues every object in
// storage_deletion_queue; the objects are then removed right away from the
// providers holding them and dequeued. Anything that fails here stays
// queued and is retried by the storage_deletion job, so a storage outage
// cannot leak objects.
func (s *AttachmentService) DeleteByEmail(ctx context.Context, emailID uuid.UUID) error {
	objects, err := s.attachmentRepo.DeleteByEmail(ctx, emailID)
	if err != nil {
		return err
	}
	byProvider := map[uuid.UUID][]string{}
	for _, o := range objects {
		byProvider[o.ProviderID] = append(byProvider[o.ProviderID], o.StorageKey)
	}
	for id, keys := range byProvider {
		p, err := s.storage.Provider(id)
		if err != nil {
			slog.Warn("attachment objects left queued: provider unavailable", "provider_id", id, "error", err)
			continue
		}
		failed := map[string]bool{}
		for _, ke := range p.DeleteMany(ctx, keys) {
			slog.Warn("attachment object removal failed; left queued for retry", "provider_id", id, "key", ke.Key, "error", ke.Err)
			failed[ke.Key] = true
		}
		var removed []string
		for _, k := range keys {
			if !failed[k] {
				removed = append(removed, k)
			}
		}
		if s.deletionQueue != nil && len(removed) > 0 {
			if err := s.deletionQueue.Complete(ctx, id, removed); err != nil {
				slog.Warn("failed to dequeue removed attachment keys", "count", len(removed), "error", err)
			}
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
