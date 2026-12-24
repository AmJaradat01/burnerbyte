package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	appcrypto "github.com/amjaradat01/burnerbyte/internal/crypto"
	"github.com/amjaradat01/burnerbyte/internal/database"
)

// BootstrapStorageProviderID is the provider migration 000064 creates for
// the storage every install used before 1.30 (config.yaml's minio: section,
// or ./data/attachments). Its settings come from the configuration.
var BootstrapStorageProviderID = uuid.MustParse("b0075742-0000-4000-8000-000000000001")

// ErrSecretNeedsKey refuses to store a storage credential when no
// encryption key is configured: unlike the older settings, storage
// credentials are never written in plain text.
var ErrSecretNeedsKey = errors.New("set encryption.key (BB_ENCRYPTION_KEY) before saving storage credentials: they are stored encrypted")

// ErrProviderActive refuses to remove the active provider.
var ErrProviderActive = errors.New("the active storage provider cannot be removed; activate another one first")

// ProviderInUseError refuses to remove a provider that still holds objects.
type ProviderInUseError struct {
	Objects         int64 // attachment objects stored on it
	PendingDeletion int64 // objects queued for deletion from it
	KeptCopies      int64 // source copies a file move kept on it
}

func (e *ProviderInUseError) Error() string {
	msg := fmt.Sprintf("this provider still holds %d stored file(s) and %d file(s) waiting to be deleted", e.Objects, e.PendingDeletion)
	if e.KeptCopies > 0 {
		msg += fmt.Sprintf(", and %d copies a file move kept (delete them from the move's page)", e.KeptCopies)
	}
	return msg + "; move or delete them first"
}

// ErrProviderMoveTarget refuses to remove the provider an active file move
// is copying to.
var ErrProviderMoveTarget = errors.New("a file move to this provider is in progress; cancel it or let it finish first")

// StorageProviderRow is one row of storage_providers, with the secret
// decrypted.
type StorageProviderRow struct {
	ID              uuid.UUID
	Kind            string
	Name            string
	Config          json.RawMessage
	Secret          json.RawMessage // decrypted JSON, nil when none
	ManagedByConfig bool
	Active          bool
	CreatedBy       *uuid.UUID
	UpdatedBy       *uuid.UUID
	CreatedAt       time.Time
	UpdatedAt       time.Time
	LastTestAt      *time.Time
	LastTestOK      *bool
	LastTestMessage *string
}

// StorageProviderRepo manages storage_providers. Secrets are encrypted with
// the application's encryption key before they are written.
type StorageProviderRepo struct {
	db  database.DBTX
	enc *appcrypto.Encryptor
}

func NewStorageProviderRepo(db database.DBTX, enc *appcrypto.Encryptor) *StorageProviderRepo {
	return &StorageProviderRepo{db: db, enc: enc}
}

// WithTx returns a repo that runs in tx.
func (r *StorageProviderRepo) WithTx(tx database.DBTX) *StorageProviderRepo {
	return &StorageProviderRepo{db: tx, enc: r.enc}
}

const storageProviderCols = `id, kind, name, config, secret_encrypted, managed_by_config, is_active,
	created_by, updated_by, created_at, updated_at, last_test_at, last_test_ok, last_test_message`

func (r *StorageProviderRepo) scan(row pgx.Row) (*StorageProviderRow, error) {
	var p StorageProviderRow
	var sealed *string
	if err := row.Scan(&p.ID, &p.Kind, &p.Name, &p.Config, &sealed, &p.ManagedByConfig, &p.Active,
		&p.CreatedBy, &p.UpdatedBy, &p.CreatedAt, &p.UpdatedAt, &p.LastTestAt, &p.LastTestOK, &p.LastTestMessage); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if sealed != nil && *sealed != "" {
		if r.enc == nil {
			return nil, fmt.Errorf("storage provider %s has an encrypted credential but no encryption key is configured", p.ID)
		}
		plain, err := r.enc.Decrypt(*sealed)
		if err != nil {
			return nil, fmt.Errorf("decrypt storage provider %s credential: %w", p.ID, err)
		}
		p.Secret = json.RawMessage(plain)
	}
	return &p, nil
}

func (r *StorageProviderRepo) seal(secret json.RawMessage) (*string, error) {
	if len(secret) == 0 || string(secret) == "{}" || string(secret) == "null" {
		return nil, nil
	}
	if r.enc == nil {
		return nil, ErrSecretNeedsKey
	}
	s, err := r.enc.Encrypt(string(secret))
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// List returns every provider, the active one first, then by name.
func (r *StorageProviderRepo) List(ctx context.Context) ([]*StorageProviderRow, error) {
	rows, err := r.db.Query(ctx, `SELECT `+storageProviderCols+` FROM storage_providers ORDER BY is_active DESC, lower(name), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*StorageProviderRow
	for rows.Next() {
		p, err := r.scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Get returns one provider.
func (r *StorageProviderRepo) Get(ctx context.Context, id uuid.UUID) (*StorageProviderRow, error) {
	return r.scan(r.db.QueryRow(ctx, `SELECT `+storageProviderCols+` FROM storage_providers WHERE id = $1`, id))
}

// GetForUpdate returns one provider and locks its row for the rest of the
// transaction r runs in.
func (r *StorageProviderRepo) GetForUpdate(ctx context.Context, id uuid.UUID) (*StorageProviderRow, error) {
	return r.scan(r.db.QueryRow(ctx, `SELECT `+storageProviderCols+` FROM storage_providers WHERE id = $1 FOR UPDATE`, id))
}

// Create inserts p (its ID, Kind, Name, Config, Secret and CreatedBy) as an
// inactive provider that passed its connection test at testedAt.
func (r *StorageProviderRepo) Create(ctx context.Context, p *StorageProviderRow, testedAt time.Time, testMsg string) error {
	sealed, err := r.seal(p.Secret)
	if err != nil {
		return err
	}
	if p.ID == uuid.Nil {
		p.ID = uuid.New()
	}
	err = r.db.QueryRow(ctx,
		`INSERT INTO storage_providers (id, kind, name, config, secret_encrypted, created_by, updated_by,
		                                last_test_at, last_test_ok, last_test_message)
		 VALUES ($1, $2, $3, $4, $5, $6, $6, $7, TRUE, $8)
		 RETURNING created_at, updated_at`,
		p.ID, p.Kind, p.Name, p.Config, sealed, p.CreatedBy, testedAt, testMsg).Scan(&p.CreatedAt, &p.UpdatedAt)
	if isUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// Update replaces a provider's kind, name, config and secret, recording a
// passing connection test at testedAt. A provider managed by the
// configuration file becomes managed here from then on.
func (r *StorageProviderRepo) Update(ctx context.Context, p *StorageProviderRow, testedAt time.Time, testMsg string) error {
	sealed, err := r.seal(p.Secret)
	if err != nil {
		return err
	}
	tag, err := r.db.Exec(ctx,
		`UPDATE storage_providers
		    SET kind = $2, name = $3, config = $4, secret_encrypted = $5, managed_by_config = FALSE,
		        updated_by = $6, updated_at = NOW(),
		        last_test_at = $7, last_test_ok = TRUE, last_test_message = $8
		  WHERE id = $1`,
		p.ID, p.Kind, p.Name, p.Config, sealed, p.UpdatedBy, testedAt, testMsg)
	if isUniqueViolation(err) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Rename changes only the name (the provider managed by the configuration
// file keeps taking its settings from there).
func (r *StorageProviderRepo) Rename(ctx context.Context, id uuid.UUID, name string, by uuid.UUID) error {
	tag, err := r.db.Exec(ctx,
		`UPDATE storage_providers SET name = $2, updated_by = $3, updated_at = NOW() WHERE id = $1`, id, name, by)
	if isUniqueViolation(err) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ResolveBootstrap records, once, which kind the bootstrap provider is:
// minio when a MinIO endpoint was configured the first time a 1.30 process
// started, local otherwise. Later starts keep that answer, so objects are
// never looked for on a different kind of store because the configuration
// changed. It reports the kind in effect.
func (r *StorageProviderRepo) ResolveBootstrap(ctx context.Context, kind string) (string, error) {
	var out string
	err := r.db.QueryRow(ctx,
		`UPDATE storage_providers
		    SET kind = CASE WHEN COALESCE((config->>'bootstrap_resolved')::boolean, FALSE) THEN kind ELSE $2 END,
		        config = config || '{"bootstrap_resolved": true}'::jsonb
		  WHERE id = $1 AND managed_by_config
		  RETURNING kind`, BootstrapStorageProviderID, kind).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return out, err
}

// SetTestResult records the outcome of a connection test.
func (r *StorageProviderRepo) SetTestResult(ctx context.Context, id uuid.UUID, ok bool, msg string) error {
	if len(msg) > 1000 {
		msg = msg[:1000]
	}
	_, err := r.db.Exec(ctx,
		`UPDATE storage_providers SET last_test_at = NOW(), last_test_ok = $2, last_test_message = $3 WHERE id = $1`,
		id, ok, msg)
	return err
}

// Activate makes id the provider new objects are written to. Clearing the
// old flag and setting the new one are two statements of one transaction:
// the unique index allows one active row at a time, and the deferred
// constraint trigger checks at commit that exactly one is.
func (r *StorageProviderRepo) Activate(ctx context.Context, id, by uuid.UUID) error {
	db, ok := r.db.(TxStarter)
	if !ok {
		return errors.New("activate storage provider: transactions unavailable")
	}
	return InTx(ctx, db, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT TRUE FROM storage_providers WHERE id = $1 FOR UPDATE`, id).Scan(&exists); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE storage_providers SET is_active = FALSE, updated_at = NOW() WHERE is_active AND id <> $1`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`UPDATE storage_providers SET is_active = TRUE, updated_by = $2, updated_at = NOW() WHERE id = $1 AND NOT is_active`, id, nullableID(by))
		return err
	})
}

// nullableID maps uuid.Nil (no acting user) to NULL.
func nullableID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

// Delete removes an inactive provider that holds no objects. The row is
// locked first, so a concurrent activation of the same provider waits and
// then finds it gone; the attachments foreign key (ON DELETE RESTRICT)
// refuses the delete if an upload committed a row for it in between.
func (r *StorageProviderRepo) Delete(ctx context.Context, id uuid.UUID) error {
	db, ok := r.db.(TxStarter)
	if !ok {
		return errors.New("delete storage provider: transactions unavailable")
	}
	return InTx(ctx, db, func(tx pgx.Tx) error {
		var active bool
		if err := tx.QueryRow(ctx, `SELECT is_active FROM storage_providers WHERE id = $1 FOR UPDATE`, id).Scan(&active); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if active {
			return ErrProviderActive
		}
		var moving bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM storage_migration_jobs
		  WHERE target_provider_id = $1 AND state IN ('queued', 'running', 'paused', 'cancelling'))`, id).Scan(&moving); err != nil {
			return err
		}
		if moving {
			return ErrProviderMoveTarget
		}
		objects, pending, err := objectCounts(ctx, tx, id)
		if err != nil {
			return err
		}
		var kept int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM storage_migration_items WHERE source_provider_id = $1 AND source_state = 'kept'`,
			id).Scan(&kept); err != nil {
			return err
		}
		if objects > 0 || pending > 0 || kept > 0 {
			return &ProviderInUseError{Objects: objects, PendingDeletion: pending, KeptCopies: kept}
		}
		_, err = tx.Exec(ctx, `DELETE FROM storage_providers WHERE id = $1`, id)
		if isForeignKeyViolation(err) {
			return &ProviderInUseError{Objects: 1}
		}
		return err
	})
}

func objectCounts(ctx context.Context, db database.DBTX, id uuid.UUID) (objects, pending int64, err error) {
	err = db.QueryRow(ctx,
		`SELECT (SELECT count(*) FROM attachments WHERE provider_id = $1),
		        (SELECT count(*) FROM storage_deletion_queue WHERE provider_id = $1)`, id).Scan(&objects, &pending)
	return objects, pending, err
}

// ProviderUsage is what one provider holds, from the database.
type ProviderUsage struct {
	Objects         int64 `json:"objects"`
	Bytes           int64 `json:"bytes"`
	PendingDeletion int64 `json:"pending_deletion"`
}

// Usage returns per-provider object counts and bytes (attachment rows) and
// the number of objects queued for deletion. Providers holding nothing are
// absent from the map.
func (r *StorageProviderRepo) Usage(ctx context.Context) (map[uuid.UUID]ProviderUsage, error) {
	rows, err := r.db.Query(ctx,
		`SELECT provider_id, sum(objects)::bigint, sum(bytes)::bigint, sum(pending)::bigint FROM (
		     SELECT provider_id, count(*) AS objects, COALESCE(sum(size_bytes), 0) AS bytes, 0 AS pending
		       FROM attachments GROUP BY provider_id
		     UNION ALL
		     SELECT provider_id, 0, 0, count(*) FROM storage_deletion_queue GROUP BY provider_id
		 ) u GROUP BY provider_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]ProviderUsage{}
	for rows.Next() {
		var id uuid.UUID
		var u ProviderUsage
		if err := rows.Scan(&id, &u.Objects, &u.Bytes, &u.PendingDeletion); err != nil {
			return nil, err
		}
		out[id] = u
	}
	return out, rows.Err()
}
