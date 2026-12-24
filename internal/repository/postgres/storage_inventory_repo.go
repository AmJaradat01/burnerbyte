package postgres

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/database"
)

// Stored objects. BurnerByte keeps one kind of object in storage: the
// content of each email attachment (one row of attachments). Message bodies
// and headers live in the database, so the inventory below is exactly the
// set of attachment rows.

// StoredObjectKindAttachment is the kind of every stored object.
const StoredObjectKindAttachment = "attachment"

// File type groups the inventory filters on, derived from the content type.
const (
	TypeGroupImage       = "image"
	TypeGroupPDF         = "pdf"
	TypeGroupDocument    = "document"
	TypeGroupSpreadsheet = "spreadsheet"
	TypeGroupArchive     = "archive"
	TypeGroupText        = "text"
	TypeGroupCalendar    = "calendar"
	TypeGroupAudio       = "audio"
	TypeGroupVideo       = "video"
	TypeGroupEmail       = "email"
	TypeGroupOther       = "other"
)

// TypeGroups lists every group in display order.
var TypeGroups = []string{
	TypeGroupImage, TypeGroupPDF, TypeGroupDocument, TypeGroupSpreadsheet, TypeGroupArchive,
	TypeGroupText, TypeGroupCalendar, TypeGroupAudio, TypeGroupVideo, TypeGroupEmail, TypeGroupOther,
}

// ValidTypeGroup reports whether g names a group.
func ValidTypeGroup(g string) bool {
	for _, t := range TypeGroups {
		if t == g {
			return true
		}
	}
	return false
}

// typeGroupSQL is the group of a.content_type, in SQL. Matching is on the
// lowercased media type without parameters.
const typeGroupSQL = `(CASE
    WHEN ct.v LIKE 'image/%' THEN 'image'
    WHEN ct.v = 'application/pdf' THEN 'pdf'
    WHEN ct.v IN ('application/vnd.ms-excel', 'text/csv', 'application/vnd.oasis.opendocument.spreadsheet')
      OR ct.v LIKE 'application/vnd.openxmlformats-officedocument.spreadsheetml.%' THEN 'spreadsheet'
    WHEN ct.v IN ('application/msword', 'application/rtf', 'text/rtf', 'application/vnd.ms-powerpoint',
                  'application/vnd.oasis.opendocument.text', 'application/vnd.oasis.opendocument.presentation')
      OR ct.v LIKE 'application/vnd.openxmlformats-officedocument.%' THEN 'document'
    WHEN ct.v IN ('application/zip', 'application/x-zip-compressed', 'application/gzip', 'application/x-gzip',
                  'application/x-tar', 'application/x-7z-compressed', 'application/x-rar-compressed',
                  'application/vnd.rar', 'application/x-bzip2', 'application/x-xz', 'application/zstd') THEN 'archive'
    WHEN ct.v IN ('text/calendar', 'application/ics') THEN 'calendar'
    WHEN ct.v LIKE 'text/%' THEN 'text'
    WHEN ct.v LIKE 'audio/%' THEN 'audio'
    WHEN ct.v LIKE 'video/%' THEN 'video'
    WHEN ct.v LIKE 'message/%' THEN 'email'
    ELSE 'other' END)`

// inventoryFrom joins each attachment to its email, inbox, domain and
// organization. ct.v is the normalized content type.
const inventoryFrom = `
  FROM attachments a
  JOIN emails e ON e.id = a.email_id
  JOIN inboxes i ON i.id = e.inbox_id
  JOIN domains d ON d.id = i.domain_id
  JOIN organizations o ON o.id = d.org_id
  CROSS JOIN LATERAL (SELECT lower(split_part(a.content_type, ';', 1)) AS v) ct`

// InventoryFilter selects stored files. Every field is optional; together
// they are ANDed. Times are absolute: relative ages ("older than 30 days")
// are resolved by the caller.
type InventoryFilter struct {
	OrgIDs        []uuid.UUID `json:"org_ids,omitempty"`
	InboxIDs      []uuid.UUID `json:"inbox_ids,omitempty"`
	ProviderIDs   []uuid.UUID `json:"provider_ids,omitempty"`
	TypeGroups    []string    `json:"type_groups,omitempty"`
	ContentType   string      `json:"content_type,omitempty"`
	CreatedAfter  *time.Time  `json:"created_after,omitempty"`
	CreatedBefore *time.Time  `json:"created_before,omitempty"`
	MinSize       *int64      `json:"min_size,omitempty"`
	MaxSize       *int64      `json:"max_size,omitempty"`
	Search        string      `json:"search,omitempty"`
}

// sqlBuilder accumulates WHERE clauses and their arguments.
type sqlBuilder struct {
	where []string
	args  []any
}

func (b *sqlBuilder) arg(v any) string {
	b.args = append(b.args, v)
	return "$" + strconv.Itoa(len(b.args))
}

func (b *sqlBuilder) add(clause string) { b.where = append(b.where, clause) }

func (b *sqlBuilder) clause() string {
	if len(b.where) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(b.where, " AND ")
}

// likeEscape escapes LIKE wildcards in a user's search text.
func likeEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func (f InventoryFilter) apply(b *sqlBuilder) {
	if len(f.OrgIDs) > 0 {
		b.add("d.org_id = ANY(" + b.arg(f.OrgIDs) + ")")
	}
	if len(f.InboxIDs) > 0 {
		b.add("e.inbox_id = ANY(" + b.arg(f.InboxIDs) + ")")
	}
	if len(f.ProviderIDs) > 0 {
		b.add("a.provider_id = ANY(" + b.arg(f.ProviderIDs) + ")")
	}
	if len(f.TypeGroups) > 0 {
		b.add(typeGroupSQL + " = ANY(" + b.arg(f.TypeGroups) + ")")
	}
	if f.ContentType != "" {
		b.add("ct.v = " + b.arg(strings.ToLower(strings.TrimSpace(f.ContentType))))
	}
	if f.CreatedAfter != nil {
		b.add("a.created_at >= " + b.arg(*f.CreatedAfter))
	}
	if f.CreatedBefore != nil {
		b.add("a.created_at < " + b.arg(*f.CreatedBefore))
	}
	if f.MinSize != nil {
		b.add("a.size_bytes >= " + b.arg(*f.MinSize))
	}
	if f.MaxSize != nil {
		b.add("a.size_bytes <= " + b.arg(*f.MaxSize))
	}
	if s := strings.TrimSpace(f.Search); s != "" {
		b.add("a.filename ILIKE " + b.arg("%"+likeEscape(s)+"%"))
	}
}

// InventorySort orders the inventory.
type InventorySort string

const (
	SortCreatedDesc InventorySort = "created_desc"
	SortCreatedAsc  InventorySort = "created_asc"
	SortSizeDesc    InventorySort = "size_desc"
	SortSizeAsc     InventorySort = "size_asc"
)

// ValidInventorySort reports whether s is a supported order.
func ValidInventorySort(s InventorySort) bool {
	switch s {
	case SortCreatedDesc, SortCreatedAsc, SortSizeDesc, SortSizeAsc:
		return true
	}
	return false
}

func (s InventorySort) column() string {
	if s == SortSizeDesc || s == SortSizeAsc {
		return "a.size_bytes"
	}
	return "a.created_at"
}

func (s InventorySort) desc() bool { return s == SortCreatedDesc || s == SortSizeDesc || s == "" }

// ErrInvalidCursor is returned for a page cursor that does not decode, or
// was issued for another sort order.
var ErrInvalidCursor = errors.New("invalid page cursor")

type inventoryCursor struct {
	Sort InventorySort `json:"s"`
	At   *time.Time    `json:"t,omitempty"`
	Size *int64        `json:"z,omitempty"`
	ID   uuid.UUID     `json:"i"`
}

func encodeCursor(c inventoryCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string, sort InventorySort) (*inventoryCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, ErrInvalidCursor
	}
	var c inventoryCursor
	if json.Unmarshal(b, &c) != nil || c.Sort != sort || c.ID == uuid.Nil {
		return nil, ErrInvalidCursor
	}
	if (sort.column() == "a.size_bytes" && c.Size == nil) || (sort.column() == "a.created_at" && c.At == nil) {
		return nil, ErrInvalidCursor
	}
	return &c, nil
}

// InventoryMove is a move in progress for one file.
type InventoryMove struct {
	JobID            uuid.UUID  `json:"job_id"`
	State            string     `json:"state"`
	TargetProviderID *uuid.UUID `json:"target_provider_id"`
}

// InventoryEntry is one stored file. The email is described by its subject
// and sender only; no body is read.
type InventoryEntry struct {
	ID           uuid.UUID      `json:"id"`
	Kind         string         `json:"kind"`
	OrgID        uuid.UUID      `json:"org_id"`
	OrgName      string         `json:"org_name"`
	InboxID      uuid.UUID      `json:"inbox_id"`
	InboxAddress string         `json:"inbox_address"`
	EmailID      uuid.UUID      `json:"email_id"`
	Subject      string         `json:"email_subject"`
	Sender       string         `json:"email_sender"`
	Filename     string         `json:"filename"`
	ContentType  string         `json:"content_type"`
	TypeGroup    string         `json:"type_group"`
	SizeBytes    int64          `json:"size_bytes"`
	CreatedAt    time.Time      `json:"created_at"`
	ProviderID   uuid.UUID      `json:"provider_id"`
	Move         *InventoryMove `json:"move"`
}

// InventoryPage is one page of the inventory.
type InventoryPage struct {
	Entries    []InventoryEntry `json:"entries"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

// StorageInventoryRepo reads the inventory of stored files.
type StorageInventoryRepo struct {
	db database.DBTX
}

func NewStorageInventoryRepo(db database.DBTX) *StorageInventoryRepo {
	return &StorageInventoryRepo{db: db}
}

// List returns one page of stored files matching f in the given order,
// after cursor (from a previous page's NextCursor, "" for the first). The
// order is total (ties broken by id), so paging neither skips nor repeats a
// file that stays put.
func (r *StorageInventoryRepo) List(ctx context.Context, f InventoryFilter, sort InventorySort, cursor string, limit int) (*InventoryPage, error) {
	if sort == "" {
		sort = SortCreatedDesc
	}
	if !ValidInventorySort(sort) {
		return nil, fmt.Errorf("invalid sort %q", sort)
	}
	b := &sqlBuilder{}
	f.apply(b)
	col, op, dir := sort.column(), ">", "ASC"
	if sort.desc() {
		op, dir = "<", "DESC"
	}
	if cursor != "" {
		c, err := decodeCursor(cursor, sort)
		if err != nil {
			return nil, err
		}
		var v any
		if c.At != nil {
			v = *c.At
		} else {
			v = *c.Size
		}
		b.add("(" + col + ", a.id) " + op + " (" + b.arg(v) + ", " + b.arg(c.ID) + ")")
	}
	q := `SELECT a.id, d.org_id, o.name, e.inbox_id, i.full_address, a.email_id, COALESCE(e.subject, ''), e.from_address,
	             a.filename, a.content_type, ` + typeGroupSQL + `, a.size_bytes, a.created_at, a.provider_id,
	             mv.job_id, mv.state, mv.target_provider_id` + inventoryFrom + `
	  LEFT JOIN LATERAL (
	      SELECT j.id AS job_id, it.state, j.target_provider_id
	        FROM storage_migration_items it JOIN storage_migration_jobs j ON j.id = it.job_id
	       WHERE it.attachment_id = a.id AND it.state IN ('pending', 'copying')
	         AND j.state IN ('queued', 'running', 'paused', 'cancelling')
	       LIMIT 1) mv ON TRUE` + b.clause() +
		` ORDER BY ` + col + ` ` + dir + `, a.id ` + dir + ` LIMIT ` + b.arg(limit+1)
	rows, err := r.db.Query(ctx, q, b.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := &InventoryPage{Entries: []InventoryEntry{}}
	for rows.Next() {
		var e InventoryEntry
		var jobID *uuid.UUID
		var state *string
		var target *uuid.UUID
		if err := rows.Scan(&e.ID, &e.OrgID, &e.OrgName, &e.InboxID, &e.InboxAddress, &e.EmailID, &e.Subject, &e.Sender,
			&e.Filename, &e.ContentType, &e.TypeGroup, &e.SizeBytes, &e.CreatedAt, &e.ProviderID, &jobID, &state, &target); err != nil {
			return nil, err
		}
		e.Kind = StoredObjectKindAttachment
		if jobID != nil && state != nil {
			e.Move = &InventoryMove{JobID: *jobID, State: *state, TargetProviderID: target}
		}
		page.Entries = append(page.Entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(page.Entries) > limit {
		last := page.Entries[limit-1]
		c := inventoryCursor{Sort: sort, ID: last.ID}
		if col == "a.size_bytes" {
			c.Size = &last.SizeBytes
		} else {
			at := last.CreatedAt
			c.At = &at
		}
		page.Entries = page.Entries[:limit]
		page.NextCursor = encodeCursor(c)
	}
	return page, nil
}

// ProviderTotal is what the matching files hold on one provider.
type ProviderTotal struct {
	ProviderID uuid.UUID `json:"provider_id"`
	Count      int64     `json:"count"`
	Bytes      int64     `json:"bytes"`
}

// InventoryTotals counts the files matching a filter, in all and per
// provider.
type InventoryTotals struct {
	Count      int64           `json:"count"`
	Bytes      int64           `json:"bytes"`
	ByProvider []ProviderTotal `json:"by_provider"`
}

// totalsFrom is inventoryFrom with only the joins the filter needs: the
// common filters (provider, type, age, size, name) read attachments alone.
func totalsFrom(f InventoryFilter) string {
	if len(f.OrgIDs) == 0 && len(f.InboxIDs) == 0 {
		return `
  FROM attachments a
  CROSS JOIN LATERAL (SELECT lower(split_part(a.content_type, ';', 1)) AS v) ct`
	}
	if len(f.OrgIDs) == 0 {
		return `
  FROM attachments a
  JOIN emails e ON e.id = a.email_id
  CROSS JOIN LATERAL (SELECT lower(split_part(a.content_type, ';', 1)) AS v) ct`
	}
	return `
  FROM attachments a
  JOIN emails e ON e.id = a.email_id
  JOIN inboxes i ON i.id = e.inbox_id
  JOIN domains d ON d.id = i.domain_id
  CROSS JOIN LATERAL (SELECT lower(split_part(a.content_type, ';', 1)) AS v) ct`
}

// Totals counts the files matching f and their bytes, per provider.
func (r *StorageInventoryRepo) Totals(ctx context.Context, f InventoryFilter) (*InventoryTotals, error) {
	b := &sqlBuilder{}
	f.apply(b)
	rows, err := r.db.Query(ctx, `SELECT a.provider_id, count(*), COALESCE(sum(a.size_bytes), 0)::bigint`+totalsFrom(f)+b.clause()+
		` GROUP BY a.provider_id ORDER BY a.provider_id`, b.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &InventoryTotals{ByProvider: []ProviderTotal{}}
	for rows.Next() {
		var t ProviderTotal
		if err := rows.Scan(&t.ProviderID, &t.Count, &t.Bytes); err != nil {
			return nil, err
		}
		out.Count += t.Count
		out.Bytes += t.Bytes
		out.ByProvider = append(out.ByProvider, t)
	}
	return out, rows.Err()
}

// TotalsForIDs counts the files among ids (that still exist), per provider.
func (r *StorageInventoryRepo) TotalsForIDs(ctx context.Context, ids []uuid.UUID) (*InventoryTotals, error) {
	rows, err := r.db.Query(ctx, `SELECT provider_id, count(*), COALESCE(sum(size_bytes), 0)::bigint
	  FROM attachments WHERE id = ANY($1) GROUP BY provider_id ORDER BY provider_id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &InventoryTotals{ByProvider: []ProviderTotal{}}
	for rows.Next() {
		var t ProviderTotal
		if err := rows.Scan(&t.ProviderID, &t.Count, &t.Bytes); err != nil {
			return nil, err
		}
		out.Count += t.Count
		out.Bytes += t.Bytes
		out.ByProvider = append(out.ByProvider, t)
	}
	return out, rows.Err()
}

// InventoryOrg is an organization that has stored files, for the filter.
type InventoryOrg struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// Orgs lists every organization, by name, for the organization filter.
func (r *StorageInventoryRepo) Orgs(ctx context.Context) ([]InventoryOrg, error) {
	rows, err := r.db.Query(ctx, `SELECT id, name FROM organizations ORDER BY lower(name), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InventoryOrg{}
	for rows.Next() {
		var o InventoryOrg
		if err := rows.Scan(&o.ID, &o.Name); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// InventoryInbox is an inbox, for the inbox filter.
type InventoryInbox struct {
	ID      uuid.UUID `json:"id"`
	Address string    `json:"address"`
	OrgID   uuid.UUID `json:"org_id"`
}

// SearchInboxes finds inboxes whose address contains q, optionally within
// some organizations, for the inbox filter's lookup.
func (r *StorageInventoryRepo) SearchInboxes(ctx context.Context, q string, orgIDs []uuid.UUID, limit int) ([]InventoryInbox, error) {
	b := &sqlBuilder{}
	if s := strings.TrimSpace(q); s != "" {
		b.add("i.full_address ILIKE " + b.arg("%"+likeEscape(strings.ToLower(s))+"%"))
	}
	if len(orgIDs) > 0 {
		b.add("d.org_id = ANY(" + b.arg(orgIDs) + ")")
	}
	rows, err := r.db.Query(ctx, `SELECT i.id, i.full_address, d.org_id FROM inboxes i JOIN domains d ON d.id = i.domain_id`+
		b.clause()+` ORDER BY i.full_address, i.id LIMIT `+b.arg(limit), b.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InventoryInbox{}
	for rows.Next() {
		var x InventoryInbox
		if err := rows.Scan(&x.ID, &x.Address, &x.OrgID); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
