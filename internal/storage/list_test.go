package storage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minio/minio-go/v7"
)

func putLocal(t *testing.T, l *LocalFS, bucket, key string) {
	t.Helper()
	if _, err := l.PutObject(context.Background(), bucket, key, strings.NewReader("x"), 1, minio.PutObjectOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestLocalRemoveObjectIsIdempotentAndPrunes(t *testing.T) {
	dir := t.TempDir()
	l, _ := NewLocalFS(dir, "http://x/files")
	ctx := context.Background()
	putLocal(t, l, "b", "attachments/e1/a1/f.txt")
	putLocal(t, l, "b", "attachments/e2/a2/g.txt")

	if err := l.RemoveObject(ctx, "b", "attachments/e1/a1/f.txt", minio.RemoveObjectOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "b", "attachments", "e1")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("empty per-email directories should be pruned")
	}
	if _, err := os.Stat(filepath.Join(dir, "b", "attachments", "e2", "a2", "g.txt")); err != nil {
		t.Fatal("sibling object must survive pruning")
	}
	if _, err := os.Stat(filepath.Join(dir, "b")); err != nil {
		t.Fatal("the bucket directory itself must never be pruned")
	}
	// Removing again (a retried queue item) succeeds.
	if err := l.RemoveObject(ctx, "b", "attachments/e1/a1/f.txt", minio.RemoveObjectOptions{}); err != nil {
		t.Fatalf("second remove should be a no-op, got %v", err)
	}
	if err := l.RemoveObject(ctx, "b", "../../etc/passwd", minio.RemoveObjectOptions{}); err != nil {
		// Clean("/"+key) confines the key, so this resolves inside the bucket and is simply missing.
		t.Fatalf("confined traversal key should be a harmless miss, got %v", err)
	}
}

func TestLocalListObjectsPaginates(t *testing.T) {
	dir := t.TempDir()
	l, _ := NewLocalFS(dir, "http://x/files")
	var want []string
	for i := 0; i < 7; i++ {
		k := fmt.Sprintf("attachments/e%d/a/file%d.bin", i, i)
		putLocal(t, l, "b", k)
		want = append(want, k)
	}
	putLocal(t, l, "b", "other/zz.bin")

	m := NewManager(l)
	var got []string
	cursor := ""
	pages := 0
	for {
		page, err := m.ListObjects(context.Background(), "b", "attachments/", cursor, 3)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, o := range page {
			got = append(got, o.Key)
			if o.LastModified.IsZero() {
				t.Fatal("LastModified must be populated")
			}
		}
		if len(page) < 3 {
			break
		}
		cursor = page[len(page)-1].Key
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("listing mismatch:\n got %v\nwant %v", got, want)
	}
	if pages != 3 {
		t.Fatalf("expected 3 pages, got %d", pages)
	}
}

func TestManagerBucketFollowsReloadState(t *testing.T) {
	m := NewManager(&fakeBackend{})
	if m.Bucket() != "" {
		t.Fatal("bucket should start unset")
	}
	m.SetBucket("one")
	if m.Bucket() != "one" {
		t.Fatalf("Bucket() = %q", m.Bucket())
	}
}

func TestIsNotFound(t *testing.T) {
	if !IsNotFound(fs.ErrNotExist) || !IsNotFound(fmt.Errorf("wrap: %w", os.ErrNotExist)) {
		t.Fatal("ErrNotExist must be not-found")
	}
	if !IsNotFound(minio.ErrorResponse{Code: "NoSuchKey"}) {
		t.Fatal("S3 NoSuchKey must be not-found")
	}
	if IsNotFound(errors.New("access denied")) || IsNotFound(nil) {
		t.Fatal("other errors are not not-found")
	}
}

func TestListObjectsUnsupportedBackend(t *testing.T) {
	if _, err := NewManager(&fakeBackend{}).ListObjects(context.Background(), "b", "", "", 5); err == nil {
		t.Fatal("a backend that cannot list must say so")
	}
}
