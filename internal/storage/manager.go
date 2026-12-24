package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Record is one configured provider as the registry builds it: the row of
// storage_providers with its secret decrypted (or, for the provider managed
// by the configuration file, the settings resolved from it).
type Record struct {
	ID              uuid.UUID
	Kind            string
	Name            string
	Config          ProviderConfig
	Secret          ProviderSecret
	Active          bool
	ManagedByConfig bool
	// Trusted providers (the one from config.yaml / BB_MINIO_*) are dialled
	// without the SSRF guard: the operator, not an API caller, chose the
	// endpoint, and the bundled MinIO is on a private network.
	Trusted bool
}

// fingerprint identifies the settings a provider was built from, so Reload
// rebuilds only providers whose settings changed.
func (r Record) fingerprint() string {
	b, _ := json.Marshal(struct {
		K string
		C ProviderConfig
		S ProviderSecret
		T bool
	}{r.Kind, r.Config, r.Secret, r.Trusted})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// RecordSource loads the configured providers. *service.StorageProviderSource
// implements it over the database.
type RecordSource interface {
	LoadProviders(ctx context.Context) ([]Record, error)
}

// ErrUnknownProvider is returned for a provider id the registry does not
// hold.
var ErrUnknownProvider = errors.New("unknown storage provider")

// ErrNoActiveProvider means no provider is active (or the active one could
// not be built), so nothing can be stored.
var ErrNoActiveProvider = errors.New("no active storage provider")

type entry struct {
	rec Record
	p   Provider
	err error // the last build error, when p is nil or stale
	fp  string
}

// Manager is the registry of connected providers. Every stored object
// records which provider holds it; reads, downloads and deletes go to that
// provider and new writes go to the active one. Reload rebuilds the set
// from the RecordSource without a restart: api and smtpd call it when the
// admin API broadcasts a change (cfgsync key "storage"). A provider whose
// rebuild fails keeps its previous client.
type Manager struct {
	mu      sync.RWMutex
	src     RecordSource
	dial    DialFunc
	entries map[uuid.UUID]*entry
	active  uuid.UUID
}

// NewManager builds an empty registry over src. dial is the guarded dialer
// for providers whose endpoint an API caller chose (nil: no guard, for
// tests).
func NewManager(src RecordSource, dial DialFunc) *Manager {
	return &Manager{src: src, dial: dial, entries: map[uuid.UUID]*entry{}}
}

// Register adds a provider built elsewhere (tests, tools). active makes it
// the provider new writes go to.
func (m *Manager) Register(id uuid.UUID, p Provider, active bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries[id] = &entry{rec: Record{ID: id, Kind: p.Kind(), Active: active}, p: p}
	if active {
		m.active = id
	}
}

// Reload loads the provider records and rebuilds the providers whose
// settings changed. Building does no network I/O; the bucket of each newly
// built provider is then checked (and the bundled MinIO's created) with a
// short timeout, and a failure is logged, not fatal: the provider is still
// used, and its operations fail until it is reachable.
func (m *Manager) Reload(ctx context.Context) error {
	if m.src == nil {
		return nil
	}
	recs, err := m.src.LoadProviders(ctx)
	if err != nil {
		return fmt.Errorf("load storage providers: %w", err)
	}
	m.mu.RLock()
	old := make(map[uuid.UUID]*entry, len(m.entries))
	for id, e := range m.entries {
		old[id] = e
	}
	m.mu.RUnlock()

	next := make(map[uuid.UUID]*entry, len(recs))
	var built []*entry
	var closers []io.Closer
	active := uuid.Nil
	for _, rec := range recs {
		fp := rec.fingerprint()
		if e, ok := old[rec.ID]; ok && e.fp == fp && e.p != nil {
			next[rec.ID] = &entry{rec: rec, p: e.p, fp: fp}
		} else {
			opts := BuildOptions{}
			if !rec.Trusted {
				opts.Dial = m.dial
			}
			p, berr := Build(ctx, rec.Kind, rec.Config, rec.Secret, opts)
			switch {
			case berr == nil:
				ne := &entry{rec: rec, p: p, fp: fp}
				next[rec.ID] = ne
				built = append(built, ne)
				if ok && e.p != nil {
					if c, isCloser := e.p.(io.Closer); isCloser {
						closers = append(closers, c)
					}
				}
			case ok && e.p != nil:
				slog.Error("storage provider rebuild failed; keeping the previous client",
					"provider_id", rec.ID, "kind", rec.Kind, "error", Redactor(rec.Secret)(berr.Error()))
				next[rec.ID] = &entry{rec: rec, p: e.p, fp: e.fp, err: berr}
			default:
				slog.Error("storage provider could not be built",
					"provider_id", rec.ID, "kind", rec.Kind, "error", Redactor(rec.Secret)(berr.Error()))
				next[rec.ID] = &entry{rec: rec, err: berr, fp: fp}
			}
		}
		if rec.Active {
			active = rec.ID
		}
	}
	for id, e := range old {
		if _, ok := next[id]; !ok && e.p != nil {
			if c, isCloser := e.p.(io.Closer); isCloser {
				closers = append(closers, c)
			}
		}
	}

	m.mu.Lock()
	m.entries = next
	m.active = active
	m.mu.Unlock()

	for _, c := range closers {
		_ = c.Close()
	}
	for _, e := range built {
		vctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if verr := e.p.ValidateBucket(vctx); verr != nil {
			slog.Warn("storage provider bucket check failed",
				"provider_id", e.rec.ID, "kind", e.rec.Kind, "error", Redactor(e.rec.Secret)(verr.Error()))
		}
		cancel()
	}
	return nil
}

// Active returns the provider new objects are written to.
func (m *Manager) Active() (uuid.UUID, Provider, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.entries[m.active]
	if m.active == uuid.Nil || !ok {
		return uuid.Nil, nil, ErrNoActiveProvider
	}
	if e.p == nil {
		return uuid.Nil, nil, fmt.Errorf("%w: %w", ErrNoActiveProvider, e.err)
	}
	return m.active, e.p, nil
}

// Provider returns the provider with this id.
func (m *Manager) Provider(id uuid.UUID) (Provider, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.entries[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownProvider, id)
	}
	if e.p == nil {
		return nil, fmt.Errorf("storage provider %s is unavailable: %w", id, e.err)
	}
	return e.p, nil
}

// IDs lists every provider id the registry holds, in a stable order.
func (m *Manager) IDs() []uuid.UUID {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]uuid.UUID, 0, len(m.entries))
	for id := range m.entries {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

// Status describes one registered provider for health checks.
type Status struct {
	ID     uuid.UUID
	Kind   string
	Name   string
	Active bool
	Err    error
}

// Statuses reports every registered provider.
func (m *Manager) Statuses() []Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Status, 0, len(m.entries))
	for id, e := range m.entries {
		s := Status{ID: id, Kind: e.rec.Kind, Name: e.rec.Name, Active: id == m.active}
		if e.p == nil {
			s.Err = e.err
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID.String() < out[j].ID.String() })
	return out
}
