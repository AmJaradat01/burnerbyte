package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

type EmailService struct {
	emailRepo      *postgres.EmailRepo
	inboxRepo      *postgres.InboxRepo
	attachmentRepo *postgres.AttachmentRepo
	attachmentSvc  AttachmentCleaner
}

// AttachmentCleaner deletes attachments for an email.
type AttachmentCleaner interface {
	DeleteByEmail(ctx context.Context, emailID uuid.UUID) error
}

func NewEmailService(emailRepo *postgres.EmailRepo, inboxRepo *postgres.InboxRepo, attachmentRepo *postgres.AttachmentRepo, attachmentSvc AttachmentCleaner) *EmailService {
	return &EmailService{emailRepo: emailRepo, inboxRepo: inboxRepo, attachmentRepo: attachmentRepo, attachmentSvc: attachmentSvc}
}

// checkInboxAccess allows access only when userID created the inbox and is
// still a member of the team that holds its domain assignment. Anything else
// is reported as not found (with notFoundMsg), so ids of other users' inboxes
// and emails can't be probed and former members lose access immediately.
func (s *EmailService) checkInboxAccess(ctx context.Context, inboxID, userID uuid.UUID, notFoundMsg string) error {
	if _, err := s.inboxRepo.GetAccessibleByID(ctx, inboxID, userID); err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return notFound(notFoundMsg)
		}
		return err
	}
	// An API key may only reach inboxes on its own team's domains.
	if err := enforceAPIKeyInboxTeam(ctx, s.inboxRepo, inboxID); err != nil {
		return notFound(notFoundMsg)
	}
	return nil
}

func (s *EmailService) GetEmail(ctx context.Context, emailID, userID uuid.UUID) (*domain.Email, error) {
	email, err := s.emailRepo.GetByID(ctx, emailID)
	if err != nil {
		return nil, err
	}

	if err := s.checkInboxAccess(ctx, email.InboxID, userID, "email not found"); err != nil {
		return nil, err
	}

	// Auto-mark as read on preview
	if !email.IsRead {
		_ = s.emailRepo.MarkRead(ctx, emailID, true)
		email.IsRead = true
	}

	// Load attachments
	if email.HasAttachments && s.attachmentRepo != nil {
		atts, _ := s.attachmentRepo.ListByEmail(ctx, emailID)
		email.Attachments = atts
	}

	return email, nil
}

func (s *EmailService) ListByInbox(ctx context.Context, inboxID, userID uuid.UUID, page, perPage int) ([]domain.EmailSummary, int, error) {
	if err := s.checkInboxAccess(ctx, inboxID, userID, "inbox not found"); err != nil {
		return nil, 0, err
	}
	if page < 1 {
		page = 1
	}
	if perPage < 1 || perPage > 100 {
		perPage = 20
	}
	return s.emailRepo.ListByInbox(ctx, inboxID, page, perPage)
}

func (s *EmailService) Search(ctx context.Context, inboxID, userID uuid.UUID, query string, page, perPage int) ([]domain.EmailSummary, int, error) {
	if err := s.checkInboxAccess(ctx, inboxID, userID, "inbox not found"); err != nil {
		return nil, 0, err
	}
	if page < 1 {
		page = 1
	}
	if perPage < 1 || perPage > 100 {
		perPage = 20
	}
	return s.emailRepo.Search(ctx, inboxID, query, page, perPage)
}

func (s *EmailService) MarkReadUnread(ctx context.Context, emailID, userID uuid.UUID, isRead bool) error {
	email, err := s.emailRepo.GetByID(ctx, emailID)
	if err != nil {
		return err
	}
	if err := s.checkInboxAccess(ctx, email.InboxID, userID, "email not found"); err != nil {
		return err
	}
	return s.emailRepo.MarkRead(ctx, emailID, isRead)
}

func (s *EmailService) MarkAllRead(ctx context.Context, inboxID, userID uuid.UUID) (int64, error) {
	if err := s.checkInboxAccess(ctx, inboxID, userID, "inbox not found"); err != nil {
		return 0, err
	}
	return s.emailRepo.MarkAllRead(ctx, inboxID)
}

func (s *EmailService) DeleteEmail(ctx context.Context, emailID, userID uuid.UUID) error {
	email, err := s.emailRepo.GetByID(ctx, emailID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return fmt.Errorf("email not found")
		}
		return err
	}
	if err := s.checkInboxAccess(ctx, email.InboxID, userID, "email not found"); err != nil {
		return err
	}
	// Clean up S3 attachments
	if s.attachmentSvc != nil {
		_ = s.attachmentSvc.DeleteByEmail(ctx, emailID)
	}
	return s.emailRepo.Delete(ctx, emailID)
}
