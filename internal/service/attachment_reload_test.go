package service

import (
	"context"
	"io"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/minio/minio-go/v7"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// recordingBackend is a storage.Backend that records the bucket of each call.
type recordingBackend struct {
	mu      sync.Mutex
	buckets []string
}

func (r *recordingBackend) note(b string) {
	r.mu.Lock()
	r.buckets = append(r.buckets, b)
	r.mu.Unlock()
}
func (r *recordingBackend) PutObject(_ context.Context, b, _ string, _ io.Reader, _ int64, _ minio.PutObjectOptions) (minio.UploadInfo, error) {
	r.note(b)
	return minio.UploadInfo{}, nil
}
func (r *recordingBackend) RemoveObject(_ context.Context, b, _ string, _ minio.RemoveObjectOptions) error {
	r.note(b)
	return nil
}
func (r *recordingBackend) PresignedGetObject(_ context.Context, b, _ string, _ time.Duration, _ url.Values) (*url.URL, error) {
	r.note(b)
	return &url.URL{}, nil
}
func (r *recordingBackend) BucketExists(context.Context, string) (bool, error) { return true, nil }

// After a storage hot-reload changes the bucket, uploads must go to the new
// bucket, and an admin change to the size cap must apply without a restart.
func TestAttachmentServiceFollowsLiveStorageConfig(t *testing.T) {
	db := &mockDBTX{execHandler: func(string, ...any) (pgconn.CommandTag, error) { return pgconn.CommandTag{}, nil }}
	backend := &recordingBackend{}
	mgr := storage.NewManager(backend)
	mgr.SetBucket("boot-bucket")

	svc := NewAttachmentService(postgres.NewAttachmentRepo(db), postgres.NewEmailRepo(db), postgres.NewInboxRepo(db),
		mgr, config.MinIOConfig{Bucket: "boot-bucket"}, 1, time.Minute)
	limit := 1
	svc.SetMaxSizeMBSource(func() int { return limit })

	ctx := context.Background()
	if err := svc.PutAttachment(ctx, &domain.Attachment{ID: uuid.New(), EmailID: uuid.New(), Filename: "a.txt", ContentType: "text/plain"}, []byte("x")); err != nil {
		t.Fatal(err)
	}
	mgr.SetBucket("reloaded-bucket") // what Manager.Reload does on a bucket change
	if err := svc.PutAttachment(ctx, &domain.Attachment{ID: uuid.New(), EmailID: uuid.New(), Filename: "b.txt", ContentType: "text/plain"}, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(backend.buckets, ","); got != "boot-bucket,reloaded-bucket" {
		t.Fatalf("buckets used = %s", got)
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
