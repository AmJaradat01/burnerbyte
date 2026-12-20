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

func (s *EmailService) GetEmail(ctx context.Context, emailID, userID uuid.UUID) (*domain.Email, error) {
	email, err := s.emailRepo.GetByID(ctx, emailID)
	if err != nil {
		return nil, err
	}

	// Ownership check via inbox
	inbox, err := s.inboxRepo.GetByID(ctx, email.InboxID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeInbox(ctx, inbox, userID, "forbidden: not your email"); err != nil {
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
	inbox, err := s.inboxRepo.GetByID(ctx, inboxID)
	if err != nil {
		return nil, 0, err
	}
	if err := s.authorizeInbox(ctx, inbox, userID, "forbidden: not your inbox"); err != nil {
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
	inbox, err := s.inboxRepo.GetByID(ctx, inboxID)
	if err != nil {
		return nil, 0, err
	}
	if err := s.authorizeInbox(ctx, inbox, userID, "forbidden: not your inbox"); err != nil {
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
	inbox, err := s.inboxRepo.GetByID(ctx, email.InboxID)
	if err != nil {
		return err
	}
	if err := s.authorizeInbox(ctx, inbox, userID, "forbidden: not your email"); err != nil {
		return err
	}
	return s.emailRepo.MarkRead(ctx, emailID, isRead)
}

func (s *EmailService) MarkAllRead(ctx context.Context, inboxID, userID uuid.UUID) (int64, error) {
	inbox, err := s.inboxRepo.GetByID(ctx, inboxID)
	if err != nil {
		return 0, err
	}
	if err := s.authorizeInbox(ctx, inbox, userID, "forbidden: not your inbox"); err != nil {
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
	inbox, err := s.inboxRepo.GetByID(ctx, email.InboxID)
	if err != nil {
		return err
	}
	if err := s.authorizeInbox(ctx, inbox, userID, "forbidden: not your email"); err != nil {
		return err
	}
	// Clean up S3 attachments
	if s.attachmentSvc != nil {
		_ = s.attachmentSvc.DeleteByEmail(ctx, emailID)
	}
	return s.emailRepo.Delete(ctx, emailID)
}

// authorizeInbox is the access rule for an email's (or inbox's) messages: the
// caller owns the inbox and, for an API key, the inbox is on the key's team.
func (s *EmailService) authorizeInbox(ctx context.Context, inbox *domain.Inbox, userID uuid.UUID, notOwnerMsg string) error {
	if inbox.CreatedBy != userID {
		return errors.New(notOwnerMsg)
	}
	return enforceAPIKeyInboxTeam(ctx, s.inboxRepo, inbox.ID)
}
