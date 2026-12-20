package worker

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

type queuedKey struct {
	attempts int
	lastErr  string
	due      time.Time
}

// fakeQueue mimics storage_deletion_queue semantics in memory.
type fakeQueue struct {
	mu         sync.Mutex
	items      map[string]*queuedKey
	referenced map[string]bool // keys that still have an attachment row
}

func newFakeQueue(keys ...string) *fakeQueue {
	q := &fakeQueue{items: map[string]*queuedKey{}, referenced: map[string]bool{}}
	for _, k := range keys {
		q.items[k] = &queuedKey{due: time.Now().Add(-time.Second)}
	}
	return q
}

func (q *fakeQueue) Claim(_ context.Context, limit int, lease time.Duration) ([]postgres.StorageDeletionItem, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var keys []string
	for k, it := range q.items {
		if !it.due.After(time.Now()) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []postgres.StorageDeletionItem
	for _, k := range keys {
		if len(out) == limit {
			break
		}
		q.items[k].due = time.Now().Add(lease)
		out = append(out, postgres.StorageDeletionItem{StorageKey: k, Attempts: q.items[k].attempts})
	}
	return out, nil
}

func (q *fakeQueue) Complete(_ context.Context, keys []string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, k := range keys {
		delete(q.items, k)
	}
	return nil
}

func (q *fakeQueue) Fail(_ context.Context, key, lastErr string, retryAt time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if it, ok := q.items[key]; ok {
		it.attempts++
		it.lastErr = lastErr
		it.due = retryAt
	}
	return nil
}

func (q *fakeQueue) Enqueue(_ context.Context, keys []string) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, k := range keys {
		if _, ok := q.items[k]; !ok {
			q.items[k] = &queuedKey{due: time.Now()}
			n++
		}
	}
	return n, nil
}

func (q *fakeQueue) FilterOrphans(_ context.Context, keys []string) ([]string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []string
	for _, k := range keys {
		if _, queued := q.items[k]; !queued && !q.referenced[k] {
			out = append(out, k)
		}
	}
	return out, nil
}

// fakeObjects is an in-memory object store with injectable failures.
type fakeObjects struct {
	mu      sync.Mutex
	objects map[string]time.Time // key -> last modified
	failFor map[string]int       // key -> remaining failures
	buckets []string
}

func (f *fakeObjects) RemoveObject(_ context.Context, bucket, key string, _ minio.RemoveObjectOptions) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.buckets = append(f.buckets, bucket)
	if f.failFor[key] > 0 {
		f.failFor[key]--
		return errors.New("storage unavailable")
	}
	delete(f.objects, key)
	return nil
}

func (f *fakeObjects) ListObjects(_ context.Context, _, prefix, after string, limit int) ([]storage.ObjectInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keys []string
	for k := range f.objects {
		if k > after && len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) > limit {
		keys = keys[:limit]
	}
	out := make([]storage.ObjectInfo, 0, len(keys))
	for _, k := range keys {
		out = append(out, storage.ObjectInfo{Key: k, LastModified: f.objects[k]})
	}
	return out, nil
}

func TestStorageDeletionDrainsQueue(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour)
	objs := &fakeObjects{objects: map[string]time.Time{}, failFor: map[string]int{}}
	var keys []string
	for i := 0; i < 250; i++ {
		k := fmt.Sprintf("attachments/e%03d/a/f", i)
		keys = append(keys, k)
		objs.objects[k] = old
	}
	// One key already gone from storage: removal must still complete it.
	keys = append(keys, "attachments/missing/a/f")
	q := newFakeQueue(keys...)

	bucket := "b1"
	job := StorageDeletionJob(q, objs, func() string { return bucket }, StorageDeletionConfig{BatchSize: 40})
	if err := job(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(q.items) != 0 {
		t.Fatalf("%d keys left in the queue", len(q.items))
	}
	if len(objs.objects) != 0 {
		t.Fatalf("%d objects left in storage", len(objs.objects))
	}
	for _, b := range objs.buckets {
		if b != "b1" {
			t.Fatalf("removed from bucket %q", b)
		}
	}
}

func TestStorageDeletionRetriesWithBackoff(t *testing.T) {
	objs := &fakeObjects{objects: map[string]time.Time{"k1": time.Now(), "k2": time.Now()}, failFor: map[string]int{"k1": 2}}
	q := newFakeQueue("k1", "k2")
	cfg := StorageDeletionConfig{BaseBackoff: time.Hour, MaxBackoff: 4 * time.Hour}
	job := StorageDeletionJob(q, objs, func() string { return "b" }, cfg)

	if err := job(context.Background()); err != nil {
		t.Fatal(err)
	}
	it := q.items["k1"]
	if it == nil || it.attempts != 1 || it.lastErr != "storage unavailable" {
		t.Fatalf("failed key must stay queued with the error recorded: %+v", it)
	}
	if d := time.Until(it.due); d < 59*time.Minute || d > 61*time.Minute {
		t.Fatalf("first retry should be ~1h out, got %v", d)
	}
	if _, ok := q.items["k2"]; ok {
		t.Fatal("successful key must be dequeued")
	}

	// Not due yet: a second run does nothing.
	_ = job(context.Background())
	if q.items["k1"].attempts != 1 {
		t.Fatal("a key must not be retried before its backoff elapses")
	}

	// Make it due; second failure doubles the backoff.
	q.items["k1"].due = time.Now().Add(-time.Second)
	_ = job(context.Background())
	if d := time.Until(q.items["k1"].due); d < 119*time.Minute {
		t.Fatalf("second retry should be ~2h out, got %v", d)
	}
	q.items["k1"].due = time.Now().Add(-time.Second)
	_ = job(context.Background())
	if _, ok := q.items["k1"]; ok {
		t.Fatal("key should be removed once storage recovers")
	}
}

func TestDeletionBackoffCaps(t *testing.T) {
	if d := deletionBackoff(0, time.Minute, time.Hour); d != time.Minute {
		t.Fatalf("got %v", d)
	}
	if d := deletionBackoff(3, time.Minute, time.Hour); d != 8*time.Minute {
		t.Fatalf("got %v", d)
	}
	if d := deletionBackoff(50, time.Minute, time.Hour); d != time.Hour {
		t.Fatalf("got %v", d)
	}
}

func TestStorageDeletionSkipsWithoutBucket(t *testing.T) {
	q := newFakeQueue("k")
	job := StorageDeletionJob(q, &fakeObjects{objects: map[string]time.Time{}}, func() string { return "" }, StorageDeletionConfig{})
	if err := job(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(q.items) != 1 {
		t.Fatal("nothing should be dequeued without a bucket")
	}
}

func TestOrphanSweepEnqueuesOnlyOldUnreferencedObjects(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour)
	objs := &fakeObjects{objects: map[string]time.Time{
		"attachments/a/1/orphan.bin":     old,
		"attachments/b/1/referenced.bin": old,
		"attachments/c/1/fresh.bin":      time.Now(), // just uploaded, row not inserted yet
		"other/ignored.bin":              old,
	}}
	q := newFakeQueue()
	q.referenced["attachments/b/1/referenced.bin"] = true

	job := OrphanSweepJob(objs, q, func() string { return "b" }, OrphanSweepConfig{PageSize: 1})
	if err := job(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(q.items) != 1 || q.items["attachments/a/1/orphan.bin"] == nil {
		t.Fatalf("queued %v, want only the old orphan", q.items)
	}
}

func TestOrphanSweepIsBoundedAndResumes(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour)
	objs := &fakeObjects{objects: map[string]time.Time{}}
	for i := 0; i < 25; i++ {
		objs.objects[fmt.Sprintf("attachments/%02d/x", i)] = old
	}
	q := newFakeQueue()
	job := OrphanSweepJob(objs, q, func() string { return "b" }, OrphanSweepConfig{PageSize: 5, MaxPerRun: 10})

	_ = job(context.Background())
	if len(q.items) != 10 {
		t.Fatalf("first run should examine at most 10 objects, queued %d", len(q.items))
	}
	_ = job(context.Background())
	_ = job(context.Background())
	if len(q.items) != 25 {
		t.Fatalf("three runs should cover all 25 objects, queued %d", len(q.items))
	}
}

// End to end with the real local-filesystem backend behind the Manager.
func TestStorageDeletionWithLocalBackend(t *testing.T) {
	l, err := storage.NewLocalFS(t.TempDir(), "http://x/files")
	if err != nil {
		t.Fatal(err)
	}
	m := storage.NewManager(l)
	m.SetBucket("bucket")
	ctx := context.Background()
	for _, k := range []string{"attachments/e/1/a.txt", "attachments/e/2/b.txt"} {
		if _, err := m.PutObject(ctx, "bucket", k, strings.NewReader("hi"), 2, minio.PutObjectOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	q := newFakeQueue("attachments/e/1/a.txt", "attachments/e/2/b.txt")
	if err := StorageDeletionJob(q, m, m.Bucket, StorageDeletionConfig{})(ctx); err != nil {
		t.Fatal(err)
	}
	left, err := m.ListObjects(ctx, "bucket", "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 || len(q.items) != 0 {
		t.Fatalf("objects left %v, queue %v", left, q.items)
	}
}
