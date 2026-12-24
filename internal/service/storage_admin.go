package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/netguard"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// EndpointGuard is the SSRF policy storage endpoints are checked and dialled
// under. *netguard.Guard implements it (with security.storage_allowed_cidrs).
type EndpointGuard interface {
	ResolveSafe(ctx context.Context, host string) ([]net.IP, error)
	DialContext(timeout time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error)
}

// StorageAlertMailer sends the owner's security alerts. *mailer.Mailer
// implements it.
type StorageAlertMailer interface {
	SendAsync(label, to, subject, templateName string, data any)
}

var (
	// ErrNotPlatformOwner refuses a storage change (or an ownership
	// transfer) by anyone but the platform owner.
	ErrNotPlatformOwner = errors.New("only the platform owner can do this")
	// ErrNoPlatformOwner means setup has not completed, so nobody owns the
	// platform yet.
	ErrNoPlatformOwner = errors.New("the platform has no owner yet; complete setup first")
	// ErrEndpointBlocked refuses an endpoint that resolves to internal
	// address space (loopback, link-local metadata, private ranges not
	// allowed by security.storage_allowed_cidrs).
	ErrEndpointBlocked = errors.New("this endpoint resolves to an internal address, which storage providers may not reach; allow its range with security.storage_allowed_cidrs if it is your own server")
	// ErrStorageIdentityChange refuses to change where a provider stores
	// objects (kind, bucket, account, directory) while it holds objects:
	// they would be stranded on the old store.
	ErrStorageIdentityChange = errors.New("this provider still holds files: its kind, bucket, account and directory cannot change; add a new provider and move the files instead")
	// ErrOwnerTransferSelf refuses a transfer to the current owner.
	ErrOwnerTransferSelf = errors.New("you are already the platform owner")
)

// ProbeFailedError refuses a save or activation whose connection test did
// not pass. Result says which step failed.
type ProbeFailedError struct {
	Result storage.ProbeResult
}

func (e *ProbeFailedError) Error() string { return e.Result.Message }

// StorageProviderInput is a provider's settings as the API takes them.
type StorageProviderInput struct {
	Kind   string                 `json:"kind"`
	Name   string                 `json:"name"`
	Config storage.ProviderConfig `json:"config"`
	Secret storage.ProviderSecret `json:"secret"`
}

// StorageLastTest is the outcome of a provider's last connection test.
type StorageLastTest struct {
	At      time.Time `json:"at"`
	OK      bool      `json:"ok"`
	Message string    `json:"message"`
}

// StorageProviderView is a provider as the API returns it: the non-secret
// settings and, for the secret ones, only which are set.
type StorageProviderView struct {
	ID              uuid.UUID              `json:"id"`
	Kind            string                 `json:"kind"`
	Name            string                 `json:"name"`
	Config          storage.ProviderConfig `json:"config"`
	SecretSet       []string               `json:"secret_set"`
	Active          bool                   `json:"active"`
	ManagedByConfig bool                   `json:"managed_by_config"`
	CreatedBy       *uuid.UUID             `json:"created_by,omitempty"`
	UpdatedBy       *uuid.UUID             `json:"updated_by,omitempty"`
	CreatedAt       time.Time              `json:"created_at"`
	UpdatedAt       time.Time              `json:"updated_at"`
	LastTest        *StorageLastTest       `json:"last_test,omitempty"`
	Usage           postgres.ProviderUsage `json:"usage"`
}

// StorageAdminService manages storage providers and the platform owner.
// Every change is the owner's alone; the handler re-verifies the caller and
// checks the typed confirmation, and this service enforces ownership again
// and performs a real connection test before anything is saved or
// activated.
type StorageAdminService struct {
	repo   *postgres.StorageProviderRepo
	owners *postgres.PlatformOwnerRepo
	users  *postgres.UserRepo
	source *StorageProviderSource
	guard  EndpointGuard
	reload func(ctx context.Context) error
	mailer StorageAlertMailer
}

// NewStorageAdminService wires the service. reload broadcasts a provider
// change to every process (cfgsync "storage"), which rebuilds its registry.
func NewStorageAdminService(repo *postgres.StorageProviderRepo, owners *postgres.PlatformOwnerRepo, users *postgres.UserRepo,
	source *StorageProviderSource, guard EndpointGuard, reload func(ctx context.Context) error, mailer StorageAlertMailer) *StorageAdminService {
	if guard == nil {
		guard = &netguard.Guard{}
	}
	return &StorageAdminService{repo: repo, owners: owners, users: users, source: source, guard: guard, reload: reload, mailer: mailer}
}

// Owner returns the platform owner.
func (s *StorageAdminService) Owner(ctx context.Context) (*postgres.PlatformOwner, error) {
	o, err := s.owners.Get(ctx)
	if errors.Is(err, postgres.ErrNotFound) {
		return nil, ErrNoPlatformOwner
	}
	return o, err
}

// TransferCandidates lists the system admins the owner role can be handed
// to.
func (s *StorageAdminService) TransferCandidates(ctx context.Context) ([]postgres.OwnerCandidate, error) {
	return s.owners.TransferCandidates(ctx)
}

// IsOwner reports whether userID is the platform owner.
func (s *StorageAdminService) IsOwner(ctx context.Context, userID uuid.UUID) (bool, error) {
	return s.owners.IsOwner(ctx, userID)
}

// RequireOwner returns ErrNotPlatformOwner unless userID is the owner.
func (s *StorageAdminService) RequireOwner(ctx context.Context, userID uuid.UUID) error {
	ok, err := s.owners.IsOwner(ctx, userID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotPlatformOwner
	}
	return nil
}

func (s *StorageAdminService) view(ctx context.Context, row *postgres.StorageProviderRow, usage map[uuid.UUID]postgres.ProviderUsage) (StorageProviderView, error) {
	rec, err := s.source.Record(ctx, row)
	if err != nil {
		return StorageProviderView{}, err
	}
	v := StorageProviderView{
		ID: row.ID, Kind: rec.Kind, Name: row.Name, Config: rec.Config, SecretSet: rec.Secret.SetFields(),
		Active: row.Active, ManagedByConfig: row.ManagedByConfig, CreatedBy: row.CreatedBy, UpdatedBy: row.UpdatedBy,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, Usage: usage[row.ID],
	}
	if row.LastTestAt != nil {
		lt := &StorageLastTest{At: *row.LastTestAt}
		if row.LastTestOK != nil {
			lt.OK = *row.LastTestOK
		}
		if row.LastTestMessage != nil {
			lt.Message = *row.LastTestMessage
		}
		v.LastTest = lt
	}
	return v, nil
}

// List returns every provider with its usage.
func (s *StorageAdminService) List(ctx context.Context) ([]StorageProviderView, error) {
	rows, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	usage, err := s.repo.Usage(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]StorageProviderView, 0, len(rows))
	for _, row := range rows {
		v, err := s.view(ctx, row, usage)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Get returns one provider.
func (s *StorageAdminService) Get(ctx context.Context, id uuid.UUID) (*StorageProviderView, error) {
	row, err := s.repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	usage, err := s.repo.Usage(ctx)
	if err != nil {
		return nil, err
	}
	v, err := s.view(ctx, row, usage)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// StorageUsageEntry is one provider's usage.
type StorageUsageEntry struct {
	ID     uuid.UUID `json:"id"`
	Name   string    `json:"name"`
	Kind   string    `json:"kind"`
	Active bool      `json:"active"`
	postgres.ProviderUsage
}

// Usage returns object counts and bytes per provider, from the database.
func (s *StorageAdminService) Usage(ctx context.Context) ([]StorageUsageEntry, error) {
	views, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]StorageUsageEntry, 0, len(views))
	for _, v := range views {
		out = append(out, StorageUsageEntry{ID: v.ID, Name: v.Name, Kind: v.Kind, Active: v.Active, ProviderUsage: v.Usage})
	}
	return out, nil
}

// normalizeInput validates the settings and checks every host the provider
// would connect to against the SSRF guard.
func (s *StorageAdminService) normalizeInput(ctx context.Context, in StorageProviderInput) (StorageProviderInput, error) {
	in.Kind = strings.TrimSpace(in.Kind)
	in.Name = strings.TrimSpace(in.Name)
	if !storage.ValidKind(in.Kind) {
		return in, &storage.ValidationError{Msg: "kind must be one of " + strings.Join(storage.Kinds, ", ")}
	}
	cfg, sec, err := storage.Normalize(in.Kind, in.Config, in.Secret)
	if err != nil {
		return in, err
	}
	in.Config, in.Secret = cfg, sec
	if err := s.CheckEndpoints(ctx, in.Kind, cfg, sec); err != nil {
		return in, err
	}
	return in, nil
}

// CheckEndpoints resolves each host the provider connects to and refuses
// internal addresses. The dialer checks again on every connection, so a DNS
// record changed after this check cannot redirect a request.
func (s *StorageAdminService) CheckEndpoints(ctx context.Context, kind string, cfg storage.ProviderConfig, sec storage.ProviderSecret) error {
	if kind == storage.KindLocal {
		return checkLocalPath(cfg.Path)
	}
	if s.trusted(kind, cfg) {
		return nil
	}
	for _, host := range storage.Hosts(kind, cfg, sec) {
		if _, err := s.guard.ResolveSafe(ctx, host); err != nil {
			var blocked *netguard.ErrBlocked
			if errors.As(err, &blocked) {
				return ErrEndpointBlocked
			}
			return &storage.ValidationError{Msg: fmt.Sprintf("cannot resolve %s", host)}
		}
	}
	return nil
}

// trusted reports whether settings point at the MinIO server the
// deployment configured, which is dialled without the SSRF guard.
func (s *StorageAdminService) trusted(kind string, cfg storage.ProviderConfig) bool {
	return s.source != nil && s.source.TrustedEndpoint(kind, cfg)
}

// checkLocalPath refuses kernel and device filesystems as a storage
// directory.
func checkLocalPath(p string) error {
	abs := p
	if !strings.HasPrefix(abs, "/") {
		return nil
	}
	for _, bad := range []string{"/proc", "/sys", "/dev", "/boot", "/etc", "/bin", "/sbin", "/usr", "/lib", "/lib64"} {
		if abs == bad || strings.HasPrefix(abs, bad+"/") {
			return &storage.ValidationError{Msg: "path must not be inside " + bad}
		}
	}
	return nil
}

// build constructs a provider from settings an API caller supplied: dialled
// through the guard.
func (s *StorageAdminService) build(ctx context.Context, kind string, cfg storage.ProviderConfig, sec storage.ProviderSecret, trusted bool) (storage.Provider, error) {
	opts := storage.BuildOptions{Timeout: 30 * time.Second}
	if !trusted && kind != storage.KindLocal {
		opts.Dial = s.guard.DialContext(10 * time.Second)
	}
	return storage.Build(ctx, kind, cfg, sec, opts)
}

// probe builds the provider and tests it for real.
func (s *StorageAdminService) probe(ctx context.Context, kind string, cfg storage.ProviderConfig, sec storage.ProviderSecret, trusted bool) storage.ProbeResult {
	p, err := s.build(ctx, kind, cfg, sec, trusted)
	if err != nil {
		msg := storage.Redactor(sec)(err.Error())
		return storage.ProbeResult{Message: "The settings could not be used: " + msg,
			Steps: []storage.ProbeStep{{Name: "connect", Error: msg}}}
	}
	if c, ok := p.(interface{ Close() error }); ok {
		defer func() { _ = c.Close() }()
	}
	return storage.Probe(ctx, p, storage.Redactor(sec))
}

// TestUnsaved tests settings that have not been saved.
func (s *StorageAdminService) TestUnsaved(ctx context.Context, in StorageProviderInput) (storage.ProbeResult, error) {
	in, err := s.normalizeInput(ctx, in)
	if err != nil {
		return storage.ProbeResult{}, err
	}
	return s.probe(ctx, in.Kind, in.Config, in.Secret, s.trusted(in.Kind, in.Config)), nil
}

// TestEdit tests settings meant to replace a saved provider's, before they
// are saved: a secret field left empty takes the stored value, exactly as
// Update merges it, so an edit can be tested without the credential being
// typed again. The stored secret is never returned.
func (s *StorageAdminService) TestEdit(ctx context.Context, id uuid.UUID, in StorageProviderInput) (storage.ProbeResult, error) {
	row, err := s.repo.Get(ctx, id)
	if err != nil {
		return storage.ProbeResult{}, err
	}
	cur, err := s.source.Record(ctx, row)
	if err != nil {
		return storage.ProbeResult{}, err
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = cur.Kind
	}
	pre, _, _ := storage.Normalize(kind, in.Config, storage.ProviderSecret{})
	in.Kind = kind
	in.Secret = storage.MergeSecret(kind, pre, cur.Secret, in.Secret)
	return s.TestUnsaved(ctx, in)
}

// savedRecord loads a provider's settings as the registry would use them.
func (s *StorageAdminService) savedRecord(ctx context.Context, id uuid.UUID) (*postgres.StorageProviderRow, storage.Record, error) {
	row, err := s.repo.Get(ctx, id)
	if err != nil {
		return nil, storage.Record{}, err
	}
	rec, err := s.source.Record(ctx, row)
	if err != nil {
		return nil, storage.Record{}, err
	}
	if !rec.Trusted {
		if err := s.CheckEndpoints(ctx, rec.Kind, rec.Config, rec.Secret); err != nil {
			return nil, storage.Record{}, err
		}
	}
	return row, rec, nil
}

// TestSaved tests a saved provider and records the outcome.
func (s *StorageAdminService) TestSaved(ctx context.Context, id uuid.UUID) (storage.ProbeResult, error) {
	_, rec, err := s.savedRecord(ctx, id)
	if err != nil {
		return storage.ProbeResult{}, err
	}
	res := s.probe(ctx, rec.Kind, rec.Config, rec.Secret, rec.Trusted)
	if err := s.repo.SetTestResult(ctx, id, res.OK, res.Message); err != nil {
		return res, err
	}
	return res, nil
}

// Create saves a new (inactive) provider after its connection test passes.
func (s *StorageAdminService) Create(ctx context.Context, actor uuid.UUID, in StorageProviderInput) (*StorageProviderView, storage.ProbeResult, error) {
	if err := s.RequireOwner(ctx, actor); err != nil {
		return nil, storage.ProbeResult{}, err
	}
	if in.Name == "" {
		return nil, storage.ProbeResult{}, &storage.ValidationError{Msg: "name is required"}
	}
	in, err := s.normalizeInput(ctx, in)
	if err != nil {
		return nil, storage.ProbeResult{}, err
	}
	res := s.probe(ctx, in.Kind, in.Config, in.Secret, s.trusted(in.Kind, in.Config))
	if !res.OK {
		return nil, res, &ProbeFailedError{Result: res}
	}
	row, err := rowFromInput(in)
	if err != nil {
		return nil, res, err
	}
	row.CreatedBy = &actor
	if err := s.repo.Create(ctx, row, time.Now(), res.Message); err != nil {
		return nil, res, err
	}
	s.broadcast(ctx)
	v, err := s.Get(ctx, row.ID)
	return v, res, err
}

func rowFromInput(in StorageProviderInput) (*postgres.StorageProviderRow, error) {
	cfgJSON, err := json.Marshal(in.Config)
	if err != nil {
		return nil, err
	}
	row := &postgres.StorageProviderRow{Kind: in.Kind, Name: in.Name, Config: cfgJSON}
	if !in.Secret.IsZero() {
		secJSON, err := json.Marshal(in.Secret)
		if err != nil {
			return nil, err
		}
		row.Secret = secJSON
	}
	return row, nil
}

// StorageProviderUpdate changes a provider. Name alone renames it; Kind and
// Config replace its settings (a secret left empty keeps the stored one).
type StorageProviderUpdate struct {
	Name   *string                 `json:"name,omitempty"`
	Kind   string                  `json:"kind,omitempty"`
	Config *storage.ProviderConfig `json:"config,omitempty"`
	Secret storage.ProviderSecret  `json:"secret"`
}

// Update changes a provider's name and/or settings. New settings must pass
// a connection test before they are saved. The provider managed by the
// configuration file becomes managed in the database once its settings are
// saved here. Where a provider stores objects (kind, bucket, account,
// directory) cannot change while it holds any.
func (s *StorageAdminService) Update(ctx context.Context, actor, id uuid.UUID, up StorageProviderUpdate) (*StorageProviderView, *storage.ProbeResult, error) {
	if err := s.RequireOwner(ctx, actor); err != nil {
		return nil, nil, err
	}
	row, err := s.repo.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	name := row.Name
	if up.Name != nil {
		name = strings.TrimSpace(*up.Name)
		if name == "" {
			return nil, nil, &storage.ValidationError{Msg: "name must not be empty"}
		}
	}
	if up.Config == nil && up.Kind == "" && up.Secret.IsZero() {
		if err := s.repo.Rename(ctx, id, name, actor); err != nil {
			return nil, nil, err
		}
		s.broadcast(ctx)
		v, err := s.Get(ctx, id)
		return v, nil, err
	}
	cur, err := s.source.Record(ctx, row)
	if err != nil {
		return nil, nil, err
	}
	kind := up.Kind
	if kind == "" {
		kind = cur.Kind
	}
	cfg := cur.Config
	if up.Config != nil {
		cfg = *up.Config
	}
	// Keep the stored secret for fields left empty; when the auth mode
	// changes, Normalize then prunes what the new mode does not use.
	pre, _, _ := storage.Normalize(kind, cfg, storage.ProviderSecret{})
	sec := storage.MergeSecret(kind, pre, cur.Secret, up.Secret)
	in, err := s.normalizeInput(ctx, StorageProviderInput{Kind: kind, Name: name, Config: cfg, Secret: sec})
	if err != nil {
		return nil, nil, err
	}
	if identityChanged(cur.Kind, cur.Config, in.Kind, in.Config) {
		usage, err := s.repo.Usage(ctx)
		if err != nil {
			return nil, nil, err
		}
		if u := usage[id]; u.Objects > 0 || u.PendingDeletion > 0 {
			return nil, nil, ErrStorageIdentityChange
		}
	}
	res := s.probe(ctx, in.Kind, in.Config, in.Secret, s.trusted(in.Kind, in.Config))
	if !res.OK {
		return nil, &res, &ProbeFailedError{Result: res}
	}
	nrow, err := rowFromInput(in)
	if err != nil {
		return nil, &res, err
	}
	nrow.ID, nrow.UpdatedBy = id, &actor
	if err := s.repo.Update(ctx, nrow, time.Now(), res.Message); err != nil {
		return nil, &res, err
	}
	s.broadcast(ctx)
	v, err := s.Get(ctx, id)
	return v, &res, err
}

// identityChanged reports whether new settings point at a different store
// than the old ones.
func identityChanged(oldKind string, o storage.ProviderConfig, newKind string, n storage.ProviderConfig) bool {
	if oldKind != newKind {
		return true
	}
	return o.Bucket != n.Bucket || o.Path != n.Path || o.AccountID != n.AccountID ||
		o.AccountName != n.AccountName || o.Jurisdiction != n.Jurisdiction
}

// Activate makes a provider the one new files are written to, after a
// connection test of its saved settings passes. Files already stored stay
// on their providers.
func (s *StorageAdminService) Activate(ctx context.Context, actor, id uuid.UUID) (*StorageProviderView, storage.ProbeResult, error) {
	if err := s.RequireOwner(ctx, actor); err != nil {
		return nil, storage.ProbeResult{}, err
	}
	_, rec, err := s.savedRecord(ctx, id)
	if err != nil {
		return nil, storage.ProbeResult{}, err
	}
	res := s.probe(ctx, rec.Kind, rec.Config, rec.Secret, rec.Trusted)
	_ = s.repo.SetTestResult(ctx, id, res.OK, res.Message)
	if !res.OK {
		return nil, res, &ProbeFailedError{Result: res}
	}
	if err := s.repo.Activate(ctx, id, actor); err != nil {
		return nil, res, err
	}
	s.broadcast(ctx)
	v, err := s.Get(ctx, id)
	return v, res, err
}

// Remove deletes a provider. The active provider, and any provider that
// still holds files or files waiting to be deleted, are refused.
func (s *StorageAdminService) Remove(ctx context.Context, actor, id uuid.UUID) error {
	if err := s.RequireOwner(ctx, actor); err != nil {
		return err
	}
	if err := s.repo.Delete(ctx, id); err != nil {
		return err
	}
	s.broadcast(ctx)
	return nil
}

func (s *StorageAdminService) broadcast(ctx context.Context) {
	if s.reload != nil {
		_ = s.reload(ctx)
	}
}

// TransferOwnership hands the platform owner role from actor to the system
// admin `to`. Both are emailed.
func (s *StorageAdminService) TransferOwnership(ctx context.Context, actor, to uuid.UUID) (*postgres.PlatformOwner, error) {
	if err := s.RequireOwner(ctx, actor); err != nil {
		return nil, err
	}
	if actor == to {
		return nil, ErrOwnerTransferSelf
	}
	target, err := s.users.GetByID(ctx, to)
	if err != nil {
		return nil, err
	}
	if !target.IsSystemAdmin {
		return nil, postgres.ErrOwnerMustBeAdmin
	}
	if err := s.owners.Transfer(ctx, actor, to); err != nil {
		return nil, err
	}
	return s.Owner(ctx)
}

// OwnerTransferNotice is what the ownership-transfer emails say.
type OwnerTransferNotice struct {
	OldEmail, OldName string
	NewEmail, NewName string
	IP                string
}

// NotifyOwnerTransfer emails the previous and the new owner.
func (s *StorageAdminService) NotifyOwnerTransfer(n OwnerTransferNotice) {
	if s.mailer == nil {
		return
	}
	data := map[string]string{
		"OldOwner": nameAndEmail(n.OldName, n.OldEmail),
		"NewOwner": nameAndEmail(n.NewName, n.NewEmail),
		"When":     time.Now().UTC().Format("2006-01-02 15:04 UTC"),
		"IP":       n.IP,
	}
	s.mailer.SendAsync("owner-transfer-old", n.OldEmail, "You are no longer the BurnerByte platform owner", "owner_transferred.html", withRole(data, "previous"))
	s.mailer.SendAsync("owner-transfer-new", n.NewEmail, "You are now the BurnerByte platform owner", "owner_transferred.html", withRole(data, "new"))
}

func withRole(data map[string]string, role string) map[string]string {
	out := make(map[string]string, len(data)+1)
	for k, v := range data {
		out[k] = v
	}
	out["Role"] = role
	return out
}

func nameAndEmail(name, email string) string {
	if name == "" {
		return email
	}
	return name + " <" + email + ">"
}

// StorageNotice is one storage change the owner is alerted to.
type StorageNotice struct {
	Action   string // e.g. "added", "updated", "activated", "removed"
	Provider string // the provider's name
	Kind     string
	Actor    string // who did it
	IP       string
}

// NotifyStorageChange emails the owner about a change to object storage.
func (s *StorageAdminService) NotifyStorageChange(ctx context.Context, n StorageNotice) {
	if s.mailer == nil {
		return
	}
	owner, err := s.owners.Get(ctx)
	if err != nil {
		return
	}
	s.mailer.SendAsync("storage-alert", owner.Email, "Object storage changed: "+n.Provider+" "+n.Action, "storage_changed.html", map[string]string{
		"Action":   n.Action,
		"Provider": n.Provider,
		"Kind":     n.Kind,
		"Actor":    n.Actor,
		"IP":       n.IP,
		"When":     time.Now().UTC().Format("2006-01-02 15:04 UTC"),
	})
}

// DefaultProviderName is the name a provider chosen without one gets.
func DefaultProviderName(kind string) string {
	switch kind {
	case storage.KindMinIO:
		return "MinIO"
	case storage.KindLocal:
		return "Local disk"
	case storage.KindS3:
		return "Amazon S3"
	case storage.KindR2:
		return "Cloudflare R2"
	case storage.KindAzure:
		return "Azure Blob Storage"
	case storage.KindGCS:
		return "Google Cloud Storage"
	}
	return kind
}

// PrepareSetupProvider validates and tests the storage the setup wizard
// chose, under the same rules as the admin API (SSRF guard, real connection
// test). The result is saved by SaveSetupProvider in setup's transaction.
func (s *StorageAdminService) PrepareSetupProvider(ctx context.Context, in StorageProviderInput) (StorageProviderInput, storage.ProbeResult, error) {
	if strings.TrimSpace(in.Name) == "" {
		in.Name = DefaultProviderName(strings.TrimSpace(in.Kind))
	}
	in, err := s.normalizeInput(ctx, in)
	if err != nil {
		return in, storage.ProbeResult{}, err
	}
	res := s.probe(ctx, in.Kind, in.Config, in.Secret, s.trusted(in.Kind, in.Config))
	if !res.OK {
		return in, res, &ProbeFailedError{Result: res}
	}
	return in, res, nil
}

// SaveSetupProvider stores the provider PrepareSetupProvider tested, in tx,
// and makes it the active one. The bootstrap provider stays listed,
// inactive; the owner can remove it once it holds nothing.
func (s *StorageAdminService) SaveSetupProvider(ctx context.Context, tx pgx.Tx, in StorageProviderInput, res storage.ProbeResult, actor uuid.UUID) (uuid.UUID, error) {
	repo := s.repo.WithTx(tx)
	row, err := rowFromInput(in)
	if err != nil {
		return uuid.Nil, err
	}
	row.CreatedBy = &actor
	if err := repo.Create(ctx, row, time.Now(), res.Message); err != nil {
		return uuid.Nil, err
	}
	if err := repo.Activate(ctx, row.ID, actor); err != nil {
		return uuid.Nil, err
	}
	return row.ID, nil
}

// TestBootstrap tests the bootstrap provider (the bundled MinIO, or the
// directory, configured in config.yaml / BB_MINIO_*), for the setup
// wizard's "bundled" choice. Its settings are the operator's own, so they
// are not subject to the SSRF guard. Nothing is recorded.
func (s *StorageAdminService) TestBootstrap(ctx context.Context) (storage.ProbeResult, string, error) {
	row, err := s.repo.Get(ctx, postgres.BootstrapStorageProviderID)
	if err != nil {
		return storage.ProbeResult{}, "", err
	}
	rec, err := s.source.Record(ctx, row)
	if err != nil {
		return storage.ProbeResult{}, "", err
	}
	return s.probe(ctx, rec.Kind, rec.Config, rec.Secret, rec.Trusted), rec.Kind, nil
}

// Broadcast tells every process to reload its storage providers.
func (s *StorageAdminService) Broadcast(ctx context.Context) { s.broadcast(ctx) }
