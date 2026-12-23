package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

type EmailService struct {
	emailRepo      *postgres.EmailRepo
	inboxRepo      *postgres.InboxRepo
	attachmentRepo *postgres.AttachmentRepo
	attachmentSvc  AttachmentCleaner
	perms          TeamPermissionChecker
	changes        InboxChangePublisher
}

// SetTeamPermissionChecker installs the RBAC check the flat /emails routes
// run against the caller's team role. Without one, every operation that
// needs a team permission is refused.
func (s *EmailService) SetTeamPermissionChecker(p TeamPermissionChecker) { s.perms = p }

// AttachmentCleaner deletes attachments for an email.
type AttachmentCleaner interface {
	DeleteByEmail(ctx context.Context, emailID uuid.UUID) error
}

func NewEmailService(emailRepo *postgres.EmailRepo, inboxRepo *postgres.InboxRepo, attachmentRepo *postgres.AttachmentRepo, attachmentSvc AttachmentCleaner) *EmailService {
	return &EmailService{emailRepo: emailRepo, inboxRepo: inboxRepo, attachmentRepo: attachmentRepo, attachmentSvc: attachmentSvc}
}

// checkInboxAccess allows access only when userID created the inbox and is
// still a member of the team that holds its domain assignment, and the
// caller's team role (or org-role fallback) holds perm in that team. An
// unreachable inbox is reported as not found (with notFoundMsg), so ids of
// other users' inboxes and emails can't be probed and former members lose
// access immediately; a reachable one the role may not act on is forbidden.
func (s *EmailService) checkInboxAccess(ctx context.Context, inboxID, userID uuid.UUID, notFoundMsg, perm string) (*domain.Inbox, error) {
	inbox, err := s.inboxRepo.GetAccessibleByID(ctx, inboxID, userID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound(notFoundMsg)
		}
		return nil, err
	}
	// An API key may only reach inboxes on its own team's domains.
	if err := enforceAPIKeyInboxTeam(ctx, s.inboxRepo, inboxID); err != nil {
		if errors.Is(err, errInboxOutsideKeyTeam) {
			return nil, notFound(notFoundMsg)
		}
		return nil, err
	}
	if err := requireTeamPermission(ctx, s.perms, userID, inbox.OrgID, inbox.TeamID, perm); err != nil {
		return nil, err
	}
	return inbox, nil
}

func (s *EmailService) GetEmail(ctx context.Context, emailID, userID uuid.UUID) (*domain.Email, error) {
	email, err := s.emailRepo.GetByID(ctx, emailID)
	if err != nil {
		return nil, err
	}

	if _, err := s.checkInboxAccess(ctx, email.InboxID, userID, "email not found", permEmailsView); err != nil {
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
	return s.List(ctx, inboxID, userID, domain.EmailFilter{}, page, perPage)
}

func (s *EmailService) Search(ctx context.Context, inboxID, userID uuid.UUID, query string, page, perPage int) ([]domain.EmailSummary, int, error) {
	return s.List(ctx, inboxID, userID, domain.EmailFilter{Query: query}, page, perPage)
}

// List returns a page of the inbox's emails narrowed by f, for a caller
// holding team.emails.view. f is validated: the query is trimmed and at most
// domain.MaxEmailQueryRunes long, the sort is newest or oldest, and the date
// range is not reversed.
func (s *EmailService) List(ctx context.Context, inboxID, userID uuid.UUID, f domain.EmailFilter, page, perPage int) ([]domain.EmailSummary, int, error) {
	f, err := normalizeEmailFilter(f)
	if err != nil {
		return nil, 0, err
	}
	if _, err := s.checkInboxAccess(ctx, inboxID, userID, "inbox not found", permEmailsView); err != nil {
		return nil, 0, err
	}
	if page < 1 {
		page = 1
	}
	perPage = domain.ClampPerPage(perPage)
	return s.emailRepo.List(ctx, inboxID, f, page, perPage)
}

// normalizeEmailFilter trims the query and checks the filter's values.
func normalizeEmailFilter(f domain.EmailFilter) (domain.EmailFilter, error) {
	f.Query = strings.TrimSpace(f.Query)
	if utf8.RuneCountInString(f.Query) > domain.MaxEmailQueryRunes {
		return f, fmt.Errorf("search query too long (max %d characters)", domain.MaxEmailQueryRunes)
	}
	if strings.ContainsRune(f.Query, 0) || !utf8.ValidString(f.Query) {
		return f, errors.New("search query contains invalid characters")
	}
	switch f.Sort {
	case "":
		f.Sort = domain.EmailSortNewest
	case domain.EmailSortNewest, domain.EmailSortOldest:
	default:
		return f, fmt.Errorf("invalid sort %q: use newest or oldest", f.Sort)
	}
	if f.ReceivedFrom != nil && f.ReceivedBefore != nil && !f.ReceivedFrom.Before(*f.ReceivedBefore) {
		return f, errors.New("invalid date range: received_from must be before received_to")
	}
	return f, nil
}

func (s *EmailService) MarkReadUnread(ctx context.Context, emailID, userID uuid.UUID, isRead bool) error {
	email, err := s.emailRepo.GetByID(ctx, emailID)
	if err != nil {
		return err
	}
	if _, err := s.checkInboxAccess(ctx, email.InboxID, userID, "email not found", permEmailsManage); err != nil {
		return err
	}
	return s.emailRepo.MarkRead(ctx, emailID, isRead)
}

func (s *EmailService) MarkAllRead(ctx context.Context, inboxID, userID uuid.UUID) (int64, *domain.Inbox, error) {
	inbox, err := s.checkInboxAccess(ctx, inboxID, userID, "inbox not found", permEmailsManage)
	if err != nil {
		return 0, nil, err
	}
	n, err := s.emailRepo.MarkAllRead(ctx, inboxID)
	if err != nil {
		return 0, nil, err
	}
	return n, inbox, nil
}

// DeleteEmail deletes an email for a caller holding team.emails.manage. It
// returns the deleted email and the inbox it lived in, so the caller can
// audit the deletion without a separate read (which would demand
// team.emails.view and mark the message read as a side effect).
func (s *EmailService) DeleteEmail(ctx context.Context, emailID, userID uuid.UUID) (*domain.Email, *domain.Inbox, error) {
	email, err := s.emailRepo.GetByID(ctx, emailID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, nil, notFound("email not found")
		}
		return nil, nil, err
	}
	inbox, err := s.checkInboxAccess(ctx, email.InboxID, userID, "email not found", permEmailsManage)
	if err != nil {
		return nil, nil, err
	}
	// Clean up S3 attachments
	if s.attachmentSvc != nil {
		_ = s.attachmentSvc.DeleteByEmail(ctx, emailID)
	}
	if err := s.emailRepo.Delete(ctx, emailID); err != nil {
		return nil, nil, err
	}
	return email, inbox, nil
}
