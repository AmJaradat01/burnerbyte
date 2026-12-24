package service

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// staticSource is a storage.RecordSource whose records a test changes.
type staticSource struct{ recs []storage.Record }

func (s *staticSource) LoadProviders(context.Context) ([]storage.Record, error) { return s.recs, nil }

// After the active provider changes (an owner's activation, applied by a
// reload), uploads go to the new provider and record it, objects already
// stored stay where they are, and an admin change to the size cap applies
// without a restart.
func TestAttachmentServiceFollowsTheActiveProvider(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	src := &staticSource{recs: []storage.Record{
		{ID: a, Kind: storage.KindLocal, Config: storage.ProviderConfig{Path: t.TempDir()}, Active: true, Trusted: true},
		{ID: b, Kind: storage.KindLocal, Config: storage.ProviderConfig{Path: t.TempDir()}, Trusted: true},
	}}
	mgr := storage.NewManager(src, nil)
	ctx := context.Background()
	if err := mgr.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	db := &mockDBTX{}
	svc := NewAttachmentService(postgres.NewAttachmentRepo(db), postgres.NewEmailRepo(db), postgres.NewInboxRepo(db), mgr, 1, time.Minute)
	limit := 1
	svc.SetMaxSizeMBSource(func() int { return limit })

	first := &domain.Attachment{ID: uuid.New(), EmailID: uuid.New(), Filename: "a.txt", ContentType: "text/plain"}
	if err := svc.PutAttachment(ctx, first, []byte("x")); err != nil {
		t.Fatal(err)
	}
	src.recs[0].Active, src.recs[1].Active = false, true
	if err := mgr.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	second := &domain.Attachment{ID: uuid.New(), EmailID: uuid.New(), Filename: "b.txt", ContentType: "text/plain"}
	if err := svc.PutAttachment(ctx, second, []byte("y")); err != nil {
		t.Fatal(err)
	}
	if first.ProviderID != a || second.ProviderID != b {
		t.Fatalf("providers recorded: %s, %s; want %s, %s", first.ProviderID, second.ProviderID, a, b)
	}
	pa, _ := mgr.Provider(a)
	pb, _ := mgr.Provider(b)
	if _, err := pa.Stat(ctx, first.StorageKey); err != nil {
		t.Fatalf("first object not on provider A: %v", err)
	}
	if _, err := pb.Stat(ctx, second.StorageKey); err != nil {
		t.Fatalf("second object not on provider B: %v", err)
	}
	if _, err := pb.Stat(ctx, first.StorageKey); !storage.IsNotFound(err) {
		t.Fatal("activating B must not move A's objects")
	}

	// RemoveAttachments deletes each object from its own provider.
	svc.RemoveAttachments(ctx, []*domain.Attachment{first, second})
	if _, err := pa.Stat(ctx, first.StorageKey); !storage.IsNotFound(err) {
		t.Fatalf("first object survived RemoveAttachments: %v", err)
	}
	if _, err := pb.Stat(ctx, second.StorageKey); !storage.IsNotFound(err) {
		t.Fatalf("second object survived RemoveAttachments: %v", err)
	}

	big := make([]byte, 2*1024*1024)
	if err := svc.PutAttachment(ctx, &domain.Attachment{ID: uuid.New(), EmailID: uuid.New(), Filename: "big.bin", ContentType: "application/octet-stream"}, big); err == nil {
		t.Fatal("2MB must be rejected with a 1MB cap")
	}
	limit = 3
	if err := svc.PutAttachment(ctx, &domain.Attachment{ID: uuid.New(), EmailID: uuid.New(), Filename: "big.bin", ContentType: "application/octet-stream"}, big); err != nil {
		t.Fatalf("raising the live cap must take effect immediately: %v", err)
	}
}

// With no active provider loaded, uploads fail instead of going anywhere.
func TestAttachmentServiceWithoutActiveProvider(t *testing.T) {
	db := &mockDBTX{}
	svc := NewAttachmentService(postgres.NewAttachmentRepo(db), postgres.NewEmailRepo(db), postgres.NewInboxRepo(db),
		storage.NewManager(nil, nil), 1, time.Minute)
	err := svc.PutAttachment(context.Background(), &domain.Attachment{ID: uuid.New(), EmailID: uuid.New(), Filename: "a.txt"}, []byte("x"))
	if err == nil {
		t.Fatal("upload without an active provider must fail")
	}
}
