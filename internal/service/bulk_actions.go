package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// Bulk actions on emails, inboxes and domain assignments.
//
// Every bulk request is authorized item by item, with the same check the
// single-item route runs, before anything is changed: an item the caller
// cannot reach is reported not_found and one their role may not act on
// forbidden, exactly as the single route would answer 404 or 403. Only a
// permission lookup that could not complete fails the whole request (500),
// and since that happens before any change, nothing is half done. The
// changes are then applied, and an item that disappeared in between (a
// concurrent single delete, the expiry job) is reported not_found.

// errBulkItemUnavailable is the message for an item whose change failed for
// a reason the caller cannot act on (the database, a permission lookup).
const errBulkItemUnavailable = "could not be processed right now; try again"

// InboxChangePublisher sends an event to the live streams of one inbox.
// *realtime.Publisher implements it.
type InboxChangePublisher interface {
	PublishInboxChange(ctx context.Context, inboxID uuid.UUID, msg realtime.Message)
}

// SetChangePublisher sets where bulk changes to emails are announced, so
// other open views of the inbox refresh. Without one nothing is announced.
func (s *EmailService) SetChangePublisher(p InboxChangePublisher) { s.changes = p }

// validateBulkIDs drops repeated ids and checks the request size.
func validateBulkIDs(ids []uuid.UUID, limit int) ([]uuid.UUID, error) {
	if len(ids) == 0 {
		return nil, errors.New("ids is required")
	}
	if slices.Contains(ids, uuid.Nil) {
		return nil, errors.New("ids contains an invalid id")
	}
	ids = domain.UniqueIDs(ids)
	if len(ids) > limit {
		return nil, fmt.Errorf("a bulk request may name at most %d ids", limit)
	}
	return ids, nil
}

// bulkDenial maps an authorization error for one item to its outcome. ok is
// false for an error that is not a verdict on the item (a lookup that
// failed), which fails the whole request.
func bulkDenial(err error) (status string, ok bool) {
	switch {
	case errors.Is(err, rbac.ErrCheckFailed):
		return "", false
	case errors.Is(err, postgres.ErrNotFound):
		return domain.BulkNotFound, true
	case errors.Is(err, ErrTeamPermission):
		return domain.BulkForbidden, true
	}
	return "", false
}

// isUnexpectedError reports whether err comes from the database, the
// network or a failed lookup rather than a service-authored refusal, so its
// text must not be shown to the client.
func isUnexpectedError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) || errors.Is(err, rbac.ErrCheckFailed) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, pgx.ErrTxClosed)
}

func sortedIDs(ids []uuid.UUID) []uuid.UUID {
	out := slices.Clone(ids)
	slices.SortFunc(out, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	return out
}

// BulkEmailGroup is the part of a bulk email action applied in one inbox.
type BulkEmailGroup struct {
	Inbox  *domain.Inbox
	Emails []postgres.EmailRef
}

// BulkEmailOutcome is the result of EmailService.Bulk: the per-id report and,
// for the audit log, what was changed in each inbox.
type BulkEmailOutcome struct {
	Result  domain.BulkResult
	Applied []BulkEmailGroup
}

// Bulk marks emails read or unread or deletes them. The ids may span
// inboxes; each inbox is authorized as the single-email routes do it
// (team.emails.manage, the API key's team binding), and the change is made
// per inbox in one statement that locks the rows in id order.
func (s *EmailService) Bulk(ctx context.Context, userID uuid.UUID, action string, ids []uuid.UUID) (*BulkEmailOutcome, error) {
	switch action {
	case domain.EmailBulkMarkRead, domain.EmailBulkMarkUnread, domain.EmailBulkDelete:
	default:
		return nil, fmt.Errorf("invalid action %q: use mark_read, mark_unread or delete", action)
	}
	ids, err := validateBulkIDs(ids, domain.MaxBulkIDs)
	if err != nil {
		return nil, err
	}
	refs, err := s.emailRepo.Refs(ctx, ids)
	if err != nil {
		return nil, err
	}
	byInbox := map[uuid.UUID][]postgres.EmailRef{}
	var inboxIDs []uuid.UUID
	for _, r := range refs {
		if _, seen := byInbox[r.InboxID]; !seen {
			inboxIDs = append(inboxIDs, r.InboxID)
		}
		byInbox[r.InboxID] = append(byInbox[r.InboxID], r)
	}
	inboxIDs = sortedIDs(inboxIDs)

	outcomes := make(map[uuid.UUID]domain.BulkItemResult, len(ids))
	allowed := map[uuid.UUID]*domain.Inbox{}
	for _, inboxID := range inboxIDs {
		inbox, err := s.checkInboxAccess(ctx, inboxID, userID, "email not found", permEmailsManage)
		if err != nil {
			status, ok := bulkDenial(err)
			if !ok {
				return nil, err
			}
			for _, r := range byInbox[inboxID] {
				outcomes[r.ID] = domain.BulkItemResult{Status: status}
			}
			continue
		}
		allowed[inboxID] = inbox
	}

	out := &BulkEmailOutcome{}
	for _, inboxID := range inboxIDs {
		inbox, ok := allowed[inboxID]
		if !ok {
			continue
		}
		group := byInbox[inboxID]
		groupIDs := make([]uuid.UUID, len(group))
		for i, r := range group {
			groupIDs[i] = r.ID
		}
		var done []uuid.UUID
		switch action {
		case domain.EmailBulkDelete:
			// Remove the stored attachments first, as the single delete
			// does; whatever fails here is queued by the attachments
			// trigger when the rows go and retried by the storage job.
			if s.attachmentSvc != nil {
				for _, r := range group {
					if r.HasAttachments {
						_ = s.attachmentSvc.DeleteByEmail(ctx, r.ID)
					}
				}
			}
			done, err = s.emailRepo.DeleteMany(ctx, inboxID, groupIDs)
		default:
			done, err = s.emailRepo.SetReadMany(ctx, inboxID, groupIDs, action == domain.EmailBulkMarkRead)
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			slog.Error("bulk email action failed for an inbox", "action", action, "inbox_id", inboxID, "error", err)
			for _, id := range groupIDs {
				outcomes[id] = domain.BulkItemResult{Status: domain.BulkFailed, Error: errBulkItemUnavailable}
			}
			continue
		}
		applied := BulkEmailGroup{Inbox: inbox}
		for _, r := range group {
			if slices.Contains(done, r.ID) {
				outcomes[r.ID] = domain.BulkItemResult{Status: domain.BulkOK}
				applied.Emails = append(applied.Emails, r)
			}
			// Not in done: removed since Refs read it; reported not found.
		}
		if len(applied.Emails) > 0 {
			out.Applied = append(out.Applied, applied)
			s.announceEmailsChanged(ctx, inboxID, action, applied.Emails)
		}
	}
	out.Result = domain.NewBulkResult(action, ids, outcomes)
	return out, nil
}

func (s *EmailService) announceEmailsChanged(ctx context.Context, inboxID uuid.UUID, action string, emails []postgres.EmailRef) {
	if s.changes == nil {
		return
	}
	ids := make([]uuid.UUID, len(emails))
	for i, e := range emails {
		ids[i] = e.ID
	}
	s.changes.PublishInboxChange(ctx, inboxID, realtime.Message{
		Type: realtime.EmailsChangedType,
		Data: realtime.EmailsChangedData{InboxID: inboxID, Action: action, EmailIDs: ids},
	})
}

// BulkInboxRead is one inbox marked read by MarkInboxesRead.
type BulkInboxRead struct {
	Inbox  *domain.Inbox
	Marked int64
}

// MarkInboxesRead marks every email of each inbox read, for a caller holding
// team.emails.manage in each inbox's team (the mark-all-read route's check).
func (s *EmailService) MarkInboxesRead(ctx context.Context, userID uuid.UUID, ids []uuid.UUID) (domain.BulkResult, []BulkInboxRead, error) {
	ids, err := validateBulkIDs(ids, domain.MaxBulkIDs)
	if err != nil {
		return domain.BulkResult{}, nil, err
	}
	outcomes := make(map[uuid.UUID]domain.BulkItemResult, len(ids))
	allowed := map[uuid.UUID]*domain.Inbox{}
	for _, id := range ids {
		inbox, err := s.checkInboxAccess(ctx, id, userID, "inbox not found", permEmailsManage)
		if err != nil {
			status, ok := bulkDenial(err)
			if !ok {
				return domain.BulkResult{}, nil, err
			}
			outcomes[id] = domain.BulkItemResult{Status: status}
			continue
		}
		allowed[id] = inbox
	}
	var marked []BulkInboxRead
	for _, id := range sortedIDs(ids) {
		inbox, ok := allowed[id]
		if !ok {
			continue
		}
		n, err := s.emailRepo.MarkAllRead(ctx, id)
		if err != nil {
			if ctx.Err() != nil {
				return domain.BulkResult{}, nil, ctx.Err()
			}
			slog.Error("bulk mark read failed for an inbox", "inbox_id", id, "error", err)
			outcomes[id] = domain.BulkItemResult{Status: domain.BulkFailed, Error: errBulkItemUnavailable}
			continue
		}
		outcomes[id] = domain.BulkItemResult{Status: domain.BulkOK}
		marked = append(marked, BulkInboxRead{Inbox: inbox, Marked: n})
		if n > 0 && s.changes != nil {
			s.changes.PublishInboxChange(ctx, id, realtime.Message{
				Type: realtime.EmailsChangedType,
				Data: realtime.EmailsChangedData{InboxID: id, Action: domain.EmailBulkMarkRead, EmailIDs: []uuid.UUID{}},
			})
		}
	}
	return domain.NewBulkResult(domain.InboxBulkMarkRead, ids, outcomes), marked, nil
}

// bulkDeleteAfterLockHook, when set (tests only), runs inside BulkDelete's
// transaction once the inbox rows are locked.
var bulkDeleteAfterLockHook func(ctx context.Context, tx pgx.Tx)

// BulkDelete deletes inboxes for a caller holding team.inboxes.manage on each
// (the single delete's check). Deletion runs in one transaction on the
// global lock order (scope_locking.go): the caller's LockUserAccess bucket,
// then the inbox rows FOR UPDATE in id order. Holding the access lock means
// a concurrent removal of the caller from a team either committed first
// (its inboxes are then no longer accessible and reported not_found) or
// waits for this delete; reachability is checked again under the locks.
func (s *InboxService) BulkDelete(ctx context.Context, userID uuid.UUID, ids []uuid.UUID) (domain.BulkResult, []domain.Inbox, error) {
	ids, err := validateBulkIDs(ids, domain.MaxBulkIDs)
	if err != nil {
		return domain.BulkResult{}, nil, err
	}
	outcomes := make(map[uuid.UUID]domain.BulkItemResult, len(ids))
	var permitted []uuid.UUID
	for _, id := range ids {
		if _, err := s.accessibleInbox(ctx, id, userID, permInboxesManage); err != nil {
			status, ok := bulkDenial(err)
			if !ok {
				return domain.BulkResult{}, nil, err
			}
			outcomes[id] = domain.BulkItemResult{Status: status}
			continue
		}
		permitted = append(permitted, id)
	}

	var deleted []domain.Inbox
	if len(permitted) > 0 {
		err = withTxRetry(ctx, s.db, func(tx pgx.Tx) error {
			deleted = nil
			if _, err := postgres.LockUsersAccess(ctx, tx, userID); err != nil {
				return err
			}
			inboxTx := s.inboxRepo.WithTx(tx)
			reachable, err := inboxTx.LockOwnedForDelete(ctx, userID, sortedIDs(permitted))
			if err != nil {
				return err
			}
			if bulkDeleteAfterLockHook != nil {
				bulkDeleteAfterLockHook(ctx, tx)
			}
			if len(reachable) == 0 {
				return nil
			}
			reachableIDs := make([]uuid.UUID, len(reachable))
			for i, ib := range reachable {
				reachableIDs[i] = ib.ID
			}
			gone, err := inboxTx.DeleteMany(ctx, reachableIDs)
			if err != nil {
				return err
			}
			for _, ib := range reachable {
				if slices.Contains(gone, ib.ID) {
					deleted = append(deleted, ib)
				}
			}
			return nil
		})
		if err != nil {
			return domain.BulkResult{}, nil, err
		}
	}
	for _, ib := range deleted {
		outcomes[ib.ID] = domain.BulkItemResult{Status: domain.BulkOK}
		s.accessChanged(ctx, auth.AccessChange{InboxID: ib.ID})
		if err := s.redisInboxRepo.Delete(ctx, ib.FullAddress); err != nil {
			slog.Error("redis: failed to delete inbox cache", "address", ib.FullAddress, "error", err)
		}
	}
	// A permitted inbox that is not in deleted was removed or left the
	// caller's reach since it was authorized: NewBulkResult reports it as
	// not found.
	return domain.NewBulkResult(domain.InboxBulkDelete, ids, outcomes), deleted, nil
}

// BulkExtend extends inboxes the way ExtendTTL extends one: duration "" uses
// each inbox's renewal policy, and each inbox is held to its own maximum
// TTL. An inbox that cannot be extended (expired, past its maximum) is
// reported failed with the reason.
func (s *InboxService) BulkExtend(ctx context.Context, userID uuid.UUID, ids []uuid.UUID, duration string) (domain.BulkResult, []domain.Inbox, error) {
	ids, err := validateBulkIDs(ids, domain.MaxBulkIDs)
	if err != nil {
		return domain.BulkResult{}, nil, err
	}
	if duration != "" {
		d, err := time.ParseDuration(duration)
		if err != nil {
			return domain.BulkResult{}, nil, errors.New("invalid duration format")
		}
		if d <= 0 {
			return domain.BulkResult{}, nil, errors.New("duration must be a positive duration")
		}
	}
	outcomes := make(map[uuid.UUID]domain.BulkItemResult, len(ids))
	var extended []domain.Inbox
	for _, id := range ids {
		inbox, err := s.ExtendTTL(ctx, id, userID, duration)
		if err == nil {
			outcomes[id] = domain.BulkItemResult{Status: domain.BulkOK}
			extended = append(extended, *inbox)
			continue
		}
		if ctx.Err() != nil {
			return domain.BulkResult{}, nil, ctx.Err()
		}
		if status, ok := bulkDenial(err); ok {
			outcomes[id] = domain.BulkItemResult{Status: status}
			continue
		}
		if isUnexpectedError(err) {
			slog.Error("bulk extend failed for an inbox", "inbox_id", id, "error", err)
			outcomes[id] = domain.BulkItemResult{Status: domain.BulkFailed, Error: errBulkItemUnavailable}
			continue
		}
		outcomes[id] = domain.BulkItemResult{Status: domain.BulkFailed, Error: err.Error()}
	}
	return domain.NewBulkResult(domain.InboxBulkExtend, ids, outcomes), extended, nil
}

// MaxBulkDomainIDs is the most domains one domain bulk request may name, the
// limit of the existing bulk verify and bulk delete.
const MaxBulkDomainIDs = 50

// BulkAssignOutcome is the result of BulkAssign: the per-domain report and the
// assignments created, for the audit log.
type BulkAssignOutcome struct {
	Result   domain.BulkResult
	Assigned []*domain.DomainAssignment
	TeamName string
}

// BulkAssign assigns each domain to the team with the given access level
// ("full" when empty), through the single assign path: the domain must
// belong to the org and have its MX and TXT records verified. The team is
// checked once up front; a team that is missing, in another org or archived
// fails the whole request.
func (s *DomainAssignmentService) BulkAssign(ctx context.Context, orgID, teamID uuid.UUID, domainIDs []uuid.UUID, accessLevel string, assignedBy uuid.UUID) (*BulkAssignOutcome, error) {
	if accessLevel == "" {
		accessLevel = "full"
	}
	if !validAccessLevel(accessLevel) {
		return nil, fmt.Errorf("invalid access_level: %s", accessLevel)
	}
	ids, err := validateBulkIDs(domainIDs, MaxBulkDomainIDs)
	if err != nil {
		return nil, err
	}
	team, err := s.requireTeamInOrg(ctx, orgID, teamID)
	if err != nil {
		return nil, err
	}
	if team.IsArchived {
		return nil, errors.New("cannot assign domains to an archived team")
	}
	out := &BulkAssignOutcome{TeamName: team.Name}
	outcomes := make(map[uuid.UUID]domain.BulkItemResult, len(ids))
	for _, id := range ids {
		a, err := s.AssignDomain(ctx, orgID, teamID, domain.CreateAssignmentInput{DomainID: id.String(), AccessLevel: accessLevel}, assignedBy)
		outcomes[id] = bulkItemFromError(ctx, err, "bulk assign", id)
		if err == nil {
			out.Assigned = append(out.Assigned, a)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	out.Result = domain.NewBulkResult("assign", ids, outcomes)
	return out, nil
}

// BulkUnassignOutcome is the result of BulkUnassign.
type BulkUnassignOutcome struct {
	Result     domain.BulkResult
	Unassigned []*UnassignResult
	TeamName   string
}

// BulkUnassign removes each domain's assignment to the team through the
// single unassign path, which takes the scope locks in the global order for
// each domain. Without force, a domain whose assignment still has active
// inboxes is reported failed and left assigned.
func (s *DomainAssignmentService) BulkUnassign(ctx context.Context, orgID, teamID uuid.UUID, domainIDs []uuid.UUID, force bool) (*BulkUnassignOutcome, error) {
	ids, err := validateBulkIDs(domainIDs, MaxBulkDomainIDs)
	if err != nil {
		return nil, err
	}
	team, err := s.requireTeamInOrg(ctx, orgID, teamID)
	if err != nil {
		return nil, err
	}
	out := &BulkUnassignOutcome{TeamName: team.Name}
	outcomes := make(map[uuid.UUID]domain.BulkItemResult, len(ids))
	for _, id := range ids {
		res, err := s.Unassign(ctx, orgID, teamID, id, force)
		if errors.Is(err, ErrAssignmentHasActiveInboxes) {
			outcomes[id] = domain.BulkItemResult{Status: domain.BulkFailed,
				Error: fmt.Sprintf("has %d active %s; unassign with force to expire them", res.ActiveInboxes, pluralInboxes(res.ActiveInboxes))}
			continue
		}
		outcomes[id] = bulkItemFromError(ctx, err, "bulk unassign", id)
		if err == nil {
			out.Unassigned = append(out.Unassigned, res)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	out.Result = domain.NewBulkResult("unassign", ids, outcomes)
	return out, nil
}

func pluralInboxes(n int) string {
	if n == 1 {
		return "inbox"
	}
	return "inboxes"
}

// bulkItemFromError turns the error of one single-item call into its bulk
// outcome: nil is ok, a not-found is not_found, a permission refusal is
// forbidden, an unexpected failure is failed with a generic reason (and
// logged), and any other refusal is failed with its message.
func bulkItemFromError(ctx context.Context, err error, what string, id uuid.UUID) domain.BulkItemResult {
	if err == nil {
		return domain.BulkItemResult{Status: domain.BulkOK}
	}
	if status, ok := bulkDenial(err); ok {
		return domain.BulkItemResult{Status: status}
	}
	if isUnexpectedError(err) || ctx.Err() != nil {
		slog.Error(what+" failed for an item", "id", id, "error", err)
		return domain.BulkItemResult{Status: domain.BulkFailed, Error: errBulkItemUnavailable}
	}
	return domain.BulkItemResult{Status: domain.BulkFailed, Error: err.Error()}
}
