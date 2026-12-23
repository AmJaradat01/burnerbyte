package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
)

// LocalFS implements the subset of minio.Client methods used by AttachmentService,
// storing files on the local filesystem. Use for development/testing without MinIO.
type LocalFS struct {
	basePath string
	baseURL  string // e.g. "http://localhost:8080/api/v1/files"
}

// NewLocalFS creates a local filesystem storage backend.
// basePath is where files are stored on disk.
// baseURL is the public URL prefix for serving files (the API will serve them).
func NewLocalFS(basePath, baseURL string) (*LocalFS, error) {
	if err := os.MkdirAll(basePath, 0755); err != nil {
		return nil, fmt.Errorf("create storage dir: %w", err)
	}
	return &LocalFS{basePath: basePath, baseURL: baseURL}, nil
}

// PutObject stores a file on the local filesystem.
func (l *LocalFS) PutObject(_ context.Context, bucket, key string, reader io.Reader, _ int64, _ minio.PutObjectOptions) (minio.UploadInfo, error) {
	fullPath := filepath.Join(l.basePath, bucket, key)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
		return minio.UploadInfo{}, err
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return minio.UploadInfo{}, err
	}
	if err := os.WriteFile(fullPath, data, 0644); err != nil {
		return minio.UploadInfo{}, err
	}
	return minio.UploadInfo{Key: key, Size: int64(len(data))}, nil
}

// RemoveObject deletes a file from the local filesystem. Like S3, removing a
// key that does not exist succeeds, so deletion is idempotent and safe to
// retry. Directories left empty by the removal are pruned up to (not
// including) the bucket directory, so per-email directories do not pile up.
func (l *LocalFS) RemoveObject(_ context.Context, bucket, key string, _ minio.RemoveObjectOptions) error {
	root, fullPath, err := l.resolve(bucket, key)
	if err != nil {
		return err
	}
	if err := os.Remove(fullPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for dir := filepath.Dir(fullPath); dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil { // fails (harmlessly) once a directory is not empty
			break
		}
	}
	return nil
}

// resolve maps bucket/key to a path, refusing keys that escape the bucket.
func (l *LocalFS) resolve(bucket, key string) (root, full string, err error) {
	base, err := filepath.Abs(l.basePath)
	if err != nil {
		return "", "", err
	}
	root = filepath.Join(base, filepath.Clean("/"+bucket))
	full = filepath.Join(root, filepath.Clean("/"+key))
	if full == root || !strings.HasPrefix(full, root+string(filepath.Separator)) {
		return "", "", fmt.Errorf("storage key escapes the bucket")
	}
	return root, full, nil
}

// ListObjectsPage lists up to limit files under prefix whose keys sort after
// startAfter, in key order. Directories entirely before startAfter are
// skipped without being read.
func (l *LocalFS) ListObjectsPage(ctx context.Context, bucket, prefix, startAfter string, limit int) ([]ObjectInfo, error) {
	base, err := filepath.Abs(l.basePath)
	if err != nil {
		return nil, err
	}
	root := filepath.Join(base, filepath.Clean("/"+bucket))
	var out []ObjectInfo
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			if errors.Is(werr, fs.ErrNotExist) {
				return nil
			}
			return werr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." {
			return nil
		}
		key := filepath.ToSlash(rel)
		if d.IsDir() {
			dirPrefix := key + "/"
			// Every key below this directory starts with dirPrefix; if the
			// cursor is past all of them, or the directory cannot contain the
			// prefix, skip it entirely.
			if startAfter > dirPrefix && !strings.HasPrefix(startAfter, dirPrefix) {
				return filepath.SkipDir
			}
			if !strings.HasPrefix(dirPrefix, prefix) && !strings.HasPrefix(prefix, dirPrefix) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasPrefix(key, prefix) || key <= startAfter {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		out = append(out, ObjectInfo{Key: key, Size: info.Size(), LastModified: info.ModTime()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// PresignedGetObject returns a URL to download the file.
// For local storage, this returns a direct URL to the API file-serving endpoint.
func (l *LocalFS) PresignedGetObject(_ context.Context, bucket, key string, _ time.Duration, _ url.Values) (*url.URL, error) {
	// Serve via the API's /files endpoint with the storage key as a query param
	u, err := url.Parse(l.baseURL)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("key", filepath.Join(bucket, key))
	u.RawQuery = q.Encode()
	return u, nil
}

// BucketExists always returns true for local storage.
func (l *LocalFS) BucketExists(_ context.Context, _ string) (bool, error) {
	return true, nil
}

// MakeBucket is a no-op for local storage.
func (l *LocalFS) MakeBucket(_ context.Context, _ string, _ minio.MakeBucketOptions) error {
	return nil
}

// GetObject reads a file from local storage.
func (l *LocalFS) GetObject(_ context.Context, bucket, key string, _ minio.GetObjectOptions) (io.ReadCloser, error) {
	fullPath := filepath.Join(l.basePath, bucket, key)
	data, err := os.ReadFile(fullPath)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

// OpenObject opens a stored file for streaming and returns its size. The
// key comes from the database, never from a request, but is still kept
// inside the storage root.
func (l *LocalFS) OpenObject(bucket, key string) (io.ReadCloser, int64, error) {
	base, err := filepath.Abs(l.basePath)
	if err != nil {
		return nil, 0, err
	}
	resolved, err := filepath.Abs(filepath.Join(base, bucket, filepath.Clean("/"+key)))
	if err != nil {
		return nil, 0, err
	}
	if !strings.HasPrefix(resolved, base+string(filepath.Separator)) {
		return nil, 0, fmt.Errorf("invalid key")
	}
	f, err := os.Open(resolved)
	if err != nil {
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return f, info.Size(), nil
}

// ServeFile reads the file bytes for a given key, refusing any key that
// escapes the storage root. It previously joined the key onto basePath with
// no containment check, so "../../etc/passwd" read whatever it liked. It had
// no callers — the /files route builds its own check — but it read like a
// supported helper, which is how that kind of hole gets reintroduced.
func (l *LocalFS) ServeFile(key string) ([]byte, error) {
	base, err := filepath.Abs(l.basePath)
	if err != nil {
		return nil, err
	}
	resolved, err := filepath.Abs(filepath.Join(base, filepath.Clean("/"+key)))
	if err != nil {
		return nil, err
	}
	if resolved != base && !strings.HasPrefix(resolved, base+string(filepath.Separator)) {
		return nil, fmt.Errorf("storage key escapes the storage root")
	}
	return os.ReadFile(resolved)
}
