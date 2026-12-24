package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"sync"
	"time"

	"github.com/minio/minio-go/v7"

	"github.com/amjaradat01/burnerbyte/internal/config"
)

// Backend is the subset of object-storage operations the app uses. Both
// *minio.Client and *LocalFS implement it.
type Backend interface {
	PutObject(ctx context.Context, bucket, key string, reader io.Reader, size int64, opts minio.PutObjectOptions) (minio.UploadInfo, error)
	RemoveObject(ctx context.Context, bucket, key string, opts minio.RemoveObjectOptions) error
	PresignedGetObject(ctx context.Context, bucket, key string, expiry time.Duration, reqParams url.Values) (*url.URL, error)
	BucketExists(ctx context.Context, bucket string) (bool, error)
}

// Manager is a hot-swappable object-storage backend. It implements Backend by
// delegating to the current backend under an RWMutex, so a storage config
// change (Reload) takes effect for all consumers without re-wiring or a restart.
// Reload builds and verifies the new backend before swapping, so a failure
// leaves the existing backend in place.
type Manager struct {
	mu      sync.RWMutex
	backend Backend
	bucket  string
}

// NewManager wraps an initial backend (an *minio.Client or *LocalFS).
func NewManager(initial Backend) *Manager {
	return &Manager{backend: initial}
}

// SetBucket records the bucket the current backend stores objects in.
// Consumers read it through Bucket at use time, so a Reload that changes the
// bucket is picked up without re-wiring them.
func (m *Manager) SetBucket(bucket string) {
	m.mu.Lock()
	m.bucket = bucket
	m.mu.Unlock()
}

// Bucket returns the bucket that goes with the current backend ("" if never
// set, in which case callers fall back to their own configuration).
func (m *Manager) Bucket() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.bucket
}

func (m *Manager) current() Backend {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.backend
}

func (m *Manager) PutObject(ctx context.Context, bucket, key string, reader io.Reader, size int64, opts minio.PutObjectOptions) (minio.UploadInfo, error) {
	return m.current().PutObject(ctx, bucket, key, reader, size, opts)
}

func (m *Manager) RemoveObject(ctx context.Context, bucket, key string, opts minio.RemoveObjectOptions) error {
	return m.current().RemoveObject(ctx, bucket, key, opts)
}

func (m *Manager) PresignedGetObject(ctx context.Context, bucket, key string, expiry time.Duration, reqParams url.Values) (*url.URL, error) {
	return m.current().PresignedGetObject(ctx, bucket, key, expiry, reqParams)
}

func (m *Manager) BucketExists(ctx context.Context, bucket string) (bool, error) {
	return m.current().BucketExists(ctx, bucket)
}

// IsS3 reports whether the current backend is a real S3/MinIO client (as opposed
// to the local-filesystem fallback). Health checks use this to decide whether to
// probe object storage.
func (m *Manager) IsS3() bool {
	_, ok := m.current().(*minio.Client)
	return ok
}

// Reload builds a new S3/MinIO client from cfg (verifying/creating the bucket),
// then swaps it in atomically. On error the existing backend is untouched.
func (m *Manager) Reload(ctx context.Context, cfg config.MinIOConfig) error {
	nc, err := NewS3(ctx, cfg)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.backend = nc
	if cfg.Bucket != "" {
		m.bucket = cfg.Bucket
	}
	m.mu.Unlock()
	return nil
}

// ObjectInfo describes one stored object for listing.
type ObjectInfo struct {
	Key          string
	Size         int64
	LastModified time.Time
}

// objectLister is implemented by backends that can enumerate their objects
// (LocalFS). *minio.Client is handled directly in ListObjects.
type objectLister interface {
	ListObjectsPage(ctx context.Context, bucket, prefix, startAfter string, limit int) ([]ObjectInfo, error)
}

// ListObjects returns up to limit objects under prefix whose keys sort
// strictly after startAfter, in key order. It is the paging primitive for the
// orphan sweeper; pass the last key of one page as startAfter for the next.
func (m *Manager) ListObjects(ctx context.Context, bucket, prefix, startAfter string, limit int) ([]ObjectInfo, error) {
	if limit <= 0 {
		return nil, nil
	}
	switch b := m.current().(type) {
	case *minio.Client:
		lctx, cancel := context.WithCancel(ctx)
		defer cancel() // stops the listing goroutine once we have a page
		var out []ObjectInfo
		for obj := range b.ListObjects(lctx, bucket, minio.ListObjectsOptions{
			Prefix: prefix, Recursive: true, StartAfter: startAfter, MaxKeys: limit,
		}) {
			if obj.Err != nil {
				return nil, obj.Err
			}
			out = append(out, ObjectInfo{Key: obj.Key, Size: obj.Size, LastModified: obj.LastModified})
			if len(out) >= limit {
				break
			}
		}
		return out, nil
	case objectLister:
		return b.ListObjectsPage(ctx, bucket, prefix, startAfter, limit)
	default:
		return nil, fmt.Errorf("storage backend %T cannot list objects", b)
	}
}

// OpenObject opens a stored object for reading and returns its size. The
// API streams attachments through it, so a browser never needs to reach the
// storage endpoint itself (in the bundled compose stack it cannot: MinIO is
// only on the internal network).
func (m *Manager) OpenObject(ctx context.Context, bucket, key string) (io.ReadCloser, int64, error) {
	switch b := m.current().(type) {
	case *minio.Client:
		obj, err := b.GetObject(ctx, bucket, key, minio.GetObjectOptions{})
		if err != nil {
			return nil, 0, err
		}
		// GetObject is lazy; Stat surfaces a missing object or a refused
		// request before anything is written to the client.
		info, err := obj.Stat()
		if err != nil {
			_ = obj.Close()
			return nil, 0, err
		}
		return obj, info.Size, nil
	case *LocalFS:
		return b.OpenObject(bucket, key)
	default:
		return nil, 0, fmt.Errorf("storage backend %T cannot read objects", b)
	}
}

// IsNotFound reports whether err means the object does not exist, which a
// deleter should treat as success.
func IsNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	switch minio.ToErrorResponse(err).Code {
	case "NoSuchKey", "NoSuchObject":
		return true
	}
	return false
}
