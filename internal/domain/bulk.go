package domain

import "github.com/google/uuid"

// MaxBulkIDs is the most ids one inbox or email bulk request may name.
const MaxBulkIDs = 100

// Outcomes of one item of a bulk request.
const (
	// BulkOK: the action was applied.
	BulkOK = "ok"
	// BulkForbidden: the caller can see the item but their role does not
	// allow the action on it.
	BulkForbidden = "forbidden"
	// BulkNotFound: the item does not exist or the caller cannot reach it
	// (the two are not told apart, as on the single-item routes), or it
	// was removed while the request ran.
	BulkNotFound = "not_found"
	// BulkFailed: the item was found and permitted but the action was
	// refused for it (an expired inbox cannot be extended, an extension
	// past the maximum TTL); Error says why.
	BulkFailed = "failed"
)

// Bulk actions on emails (POST /emails/bulk).
const (
	EmailBulkMarkRead   = "mark_read"
	EmailBulkMarkUnread = "mark_unread"
	EmailBulkDelete     = "delete"
)

// Bulk actions on inboxes (POST /inboxes/bulk).
const (
	InboxBulkDelete   = "delete"
	InboxBulkExtend   = "extend"
	InboxBulkMarkRead = "mark_read"
)

// BulkRequest is the body of the inbox and email bulk endpoints.
type BulkRequest struct {
	Action string      `json:"action"`
	IDs    []uuid.UUID `json:"ids"`
	// Duration applies to the inbox "extend" action: how far from now to
	// move each expiry ("1h", "30m"). Empty applies each inbox's renewal
	// policy, as the single-inbox extend does.
	Duration string `json:"duration,omitempty"`
}

// BulkItemResult is the outcome for one requested id.
type BulkItemResult struct {
	ID     uuid.UUID `json:"id"`
	Status string    `json:"status"`
	Error  string    `json:"error,omitempty"`
}

// BulkResult reports every requested id, in request order, and the count of
// each outcome.
type BulkResult struct {
	Action    string           `json:"action"`
	Results   []BulkItemResult `json:"results"`
	OK        int              `json:"ok"`
	Forbidden int              `json:"forbidden"`
	NotFound  int              `json:"not_found"`
	Failed    int              `json:"failed"`
}

// NewBulkResult builds a result from per-id outcomes. ids gives the order;
// an id missing from outcomes is reported as not found.
func NewBulkResult(action string, ids []uuid.UUID, outcomes map[uuid.UUID]BulkItemResult) BulkResult {
	res := BulkResult{Action: action, Results: make([]BulkItemResult, 0, len(ids))}
	for _, id := range ids {
		item, ok := outcomes[id]
		if !ok {
			item = BulkItemResult{ID: id, Status: BulkNotFound}
		}
		item.ID = id
		switch item.Status {
		case BulkOK:
			res.OK++
		case BulkForbidden:
			res.Forbidden++
		case BulkFailed:
			res.Failed++
		default:
			item.Status = BulkNotFound
			res.NotFound++
		}
		res.Results = append(res.Results, item)
	}
	return res
}

// UniqueIDs returns ids without repeats, keeping the first occurrence of each.
func UniqueIDs(ids []uuid.UUID) []uuid.UUID {
	seen := make(map[uuid.UUID]struct{}, len(ids))
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// Bulk domain assignment (POST /orgs/{orgId}/domains/bulk-assign and
// bulk-unassign).
type BulkAssignRequest struct {
	TeamID      uuid.UUID   `json:"team_id"`
	DomainIDs   []uuid.UUID `json:"domain_ids"`
	AccessLevel string      `json:"access_level,omitempty"`
	// Force (unassign only) expires the assignment's active inboxes instead
	// of skipping a domain that still has some.
	Force bool `json:"force,omitempty"`
}
