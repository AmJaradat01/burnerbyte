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

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

type queuedKey struct {
	attempts int
	lastErr  string
	due      time.Time
}

type pk struct {
	provider uuid.UUID
	key      string
}

// fakeQueue mimics storage_deletion_queue semantics in memory: one row per
// (provider, key).
type fakeQueue struct {
	mu         sync.Mutex
	items      map[pk]*queuedKey
	referenced map[pk]bool // objects that still have an attachment row
}

func newFakeQueue(provider uuid.UUID, keys ...string) *fakeQueue {
	q := &fakeQueue{items: map[pk]*queuedKey{}, referenced: map[pk]bool{}}
	for _, k := range keys {
		q.items[pk{provider, k}] = &queuedKey{due: time.Now().Add(-time.Second)}
	}
	return q
}

func (q *fakeQueue) item(provider uuid.UUID, key string) *queuedKey {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.items[pk{provider, key}]
}

func (q *fakeQueue) Claim(_ context.Context, limit int, lease time.Duration) ([]postgres.StorageDeletionItem, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var keys []pk
	for k, it := range q.items {
		if !it.due.After(time.Now()) {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].provider != keys[j].provider {
			return keys[i].provider.String() < keys[j].provider.String()
		}
		return keys[i].key < keys[j].key
	})
	var out []postgres.StorageDeletionItem
	for _, k := range keys {
		if len(out) == limit {
			break
		}
		q.items[k].due = time.Now().Add(lease)
		out = append(out, postgres.StorageDeletionItem{ProviderID: k.provider, StorageKey: k.key, Attempts: q.items[k].attempts})
	}
	return out, nil
}

func (q *fakeQueue) Complete(_ context.Context, provider uuid.UUID, keys []string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, k := range keys {
		delete(q.items, pk{provider, k})
	}
	return nil
}

func (q *fakeQueue) Fail(_ context.Context, provider uuid.UUID, key, lastErr string, retryAt time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if it, ok := q.items[pk{provider, key}]; ok {
		it.attempts++
		it.lastErr = lastErr
		it.due = retryAt
	}
	return nil
}

func (q *fakeQueue) Enqueue(_ context.Context, provider uuid.UUID, keys []string) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, k := range keys {
		if _, ok := q.items[pk{provider, k}]; !ok {
			q.items[pk{provider, k}] = &queuedKey{due: time.Now()}
			n++
		}
	}
	return n, nil
}

func (q *fakeQueue) FilterOrphans(_ context.Context, provider uuid.UUID, keys []string) ([]string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []string
	for _, k := range keys {
		if _, queued := q.items[pk{provider, k}]; !queued && !q.referenced[pk{provider, k}] {
			out = append(out, k)
		}
	}
	return out, nil
}

// fakeObjects is an in-memory provider with injectable failures. Methods the
// jobs do not use are left to the embedded nil interface.
type fakeObjects struct {
	storage.Provider
	mu      sync.Mutex
	objects map[string]time.Time // key -> last modified
	failFor map[string]int       // key -> remaining failures
}

func newFakeObjects() *fakeObjects {
	return &fakeObjects{objects: map[string]time.Time{}, failFor: map[string]int{}}
}

func (f *fakeObjects) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.objects)
}

func (f *fakeObjects) Kind() string { return "fake" }

func (f *fakeObjects) DeleteMany(_ context.Context, keys []string) []storage.KeyError {
	f.mu.Lock()
	defer f.mu.Unlock()
	var errs []storage.KeyError
	for _, k := range keys {
		if f.failFor[k] > 0 {
			f.failFor[k]--
			errs = append(errs, storage.KeyError{Key: k, Err: errors.New("storage unavailable")})
			continue
		}
		delete(f.objects, k)
	}
	return errs
}

func (f *fakeObjects) List(_ context.Context, prefix, token string, limit int) ([]storage.ObjectInfo, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keys []string
	for k := range f.objects {
		if k > token && strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	next := ""
	if len(keys) > limit {
		keys = keys[:limit]
		next = keys[limit-1]
	}
	out := make([]storage.ObjectInfo, 0, len(keys))
	for _, k := range keys {
		out = append(out, storage.ObjectInfo{Key: k, LastModified: f.objects[k]})
	}
	return out, next, nil
}

// fakeProviders is the registry the jobs see.
type fakeProviders struct {
	ids []uuid.UUID
	set map[uuid.UUID]storage.Provider
}

func providersOf(pairs ...any) *fakeProviders {
	fp := &fakeProviders{set: map[uuid.UUID]storage.Provider{}}
	for i := 0; i < len(pairs); i += 2 {
		id := pairs[i].(uuid.UUID)
		fp.ids = append(fp.ids, id)
		if p, ok := pairs[i+1].(storage.Provider); ok && p != nil {
			fp.set[id] = p
		}
	}
	return fp
}

func (f *fakeProviders) IDs() []uuid.UUID { return f.ids }

func (f *fakeProviders) Provider(id uuid.UUID) (storage.Provider, error) {
	if p, ok := f.set[id]; ok {
		return p, nil
	}
	return nil, storage.ErrUnknownProvider
}

func TestStorageDeletionDrainsQueue(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour)
	objs := newFakeObjects()
	pid := uuid.New()
	var keys []string
	for i := 0; i < 250; i++ {
		k := fmt.Sprintf("attachments/e%03d/a/f", i)
		keys = append(keys, k)
		objs.objects[k] = old
	}
	// One key already gone from storage: removal must still complete it.
	keys = append(keys, "attachments/missing/a/f")
	q := newFakeQueue(pid, keys...)

	job := StorageDeletionJob(q, providersOf(pid, objs), StorageDeletionConfig{BatchSize: 40})
	if err := job(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(q.items) != 0 {
		t.Fatalf("%d keys left in the queue", len(q.items))
	}
	if objs.count() != 0 {
		t.Fatalf("%d objects left in storage", objs.count())
	}
}

// Each queued object is deleted from the provider that holds it, and the
// same key on two providers is two separate objects.
func TestStorageDeletionRoutesPerProvider(t *testing.T) {
	a, b := newFakeObjects(), newFakeObjects()
	ida, idb := uuid.New(), uuid.New()
	a.objects["attachments/x/1/f"] = time.Now()
	a.objects["attachments/keep/1/f"] = time.Now()
	b.objects["attachments/x/1/f"] = time.Now()
	b.objects["attachments/y/1/f"] = time.Now()
	q := newFakeQueue(ida, "attachments/x/1/f")
	_, _ = q.Enqueue(context.Background(), idb, []string{"attachments/y/1/f"})

	if err := StorageDeletionJob(q, providersOf(ida, a, idb, b), StorageDeletionConfig{})(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.objects["attachments/x/1/f"]; ok {
		t.Fatal("provider A's object was not deleted")
	}
	if _, ok := b.objects["attachments/x/1/f"]; !ok {
		t.Fatal("the same key on provider B was deleted, but only A's was queued")
	}
	if _, ok := b.objects["attachments/y/1/f"]; ok {
		t.Fatal("provider B's queued object was not deleted")
	}
	if len(q.items) != 0 {
		t.Fatalf("queue left: %v", q.items)
	}
}

// An item whose provider is not connected (removed from the registry while
// being reconfigured, or failing to build) stays queued with backoff.
func TestStorageDeletionKeepsItemsOfUnavailableProvider(t *testing.T) {
	gone := uuid.New()
	q := newFakeQueue(gone, "attachments/z/1/f")
	if err := StorageDeletionJob(q, providersOf(gone, nil), StorageDeletionConfig{BaseBackoff: time.Hour})(context.Background()); err != nil {
		t.Fatal(err)
	}
	it := q.item(gone, "attachments/z/1/f")
	if it == nil || it.attempts != 1 || !strings.Contains(it.lastErr, "unknown storage provider") {
		t.Fatalf("item must stay queued with the error recorded: %+v", it)
	}
}

func TestStorageDeletionRetriesWithBackoff(t *testing.T) {
	pid := uuid.New()
	objs := newFakeObjects()
	objs.objects["k1"], objs.objects["k2"] = time.Now(), time.Now()
	objs.failFor["k1"] = 2
	q := newFakeQueue(pid, "k1", "k2")
	cfg := StorageDeletionConfig{BaseBackoff: time.Hour, MaxBackoff: 4 * time.Hour}
	job := StorageDeletionJob(q, providersOf(pid, objs), cfg)

	if err := job(context.Background()); err != nil {
		t.Fatal(err)
	}
	it := q.item(pid, "k1")
	if it == nil || it.attempts != 1 || it.lastErr != "storage unavailable" {
		t.Fatalf("failed key must stay queued with the error recorded: %+v", it)
	}
	if d := time.Until(it.due); d < 59*time.Minute || d > 61*time.Minute {
		t.Fatalf("first retry should be ~1h out, got %v", d)
	}
	if q.item(pid, "k2") != nil {
		t.Fatal("successful key must be dequeued")
	}

	// Not due yet: a second run does nothing.
	_ = job(context.Background())
	if q.item(pid, "k1").attempts != 1 {
		t.Fatal("a key must not be retried before its backoff elapses")
	}

	// Make it due; second failure doubles the backoff.
	q.item(pid, "k1").due = time.Now().Add(-time.Second)
	_ = job(context.Background())
	if d := time.Until(q.item(pid, "k1").due); d < 119*time.Minute {
		t.Fatalf("second retry should be ~2h out, got %v", d)
	}
	q.item(pid, "k1").due = time.Now().Add(-time.Second)
	_ = job(context.Background())
	if q.item(pid, "k1") != nil {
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

func TestOrphanSweepEnqueuesOnlyOldUnreferencedObjects(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour)
	pid := uuid.New()
	objs := newFakeObjects()
	objs.objects = map[string]time.Time{
		"attachments/a/1/orphan.bin":     old,
		"attachments/b/1/referenced.bin": old,
		"attachments/c/1/fresh.bin":      time.Now(), // just uploaded, row not inserted yet
		"other/ignored.bin":              old,
	}
	q := newFakeQueue(pid)
	q.referenced[pk{pid, "attachments/b/1/referenced.bin"}] = true

	job := OrphanSweepJob(providersOf(pid, objs), q, OrphanSweepConfig{PageSize: 1})
	if err := job(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(q.items) != 1 || q.item(pid, "attachments/a/1/orphan.bin") == nil {
		t.Fatalf("queued %v, want only the old orphan", q.items)
	}
}

// Every provider is swept, an object is an orphan only if no row points at
// it on that provider, and orphans are queued for their own provider.
func TestOrphanSweepCoversEveryProvider(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour)
	a, b := newFakeObjects(), newFakeObjects()
	ida, idb := uuid.New(), uuid.New()
	a.objects["attachments/m/1/f"] = old // row on A: kept
	b.objects["attachments/m/1/f"] = old // same key on B, no row there: orphan
	b.objects["attachments/n/1/f"] = old
	q := newFakeQueue(ida)
	q.referenced[pk{ida, "attachments/m/1/f"}] = true

	if err := OrphanSweepJob(providersOf(ida, a, idb, b), q, OrphanSweepConfig{})(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(q.items) != 2 || q.item(idb, "attachments/m/1/f") == nil || q.item(idb, "attachments/n/1/f") == nil {
		t.Fatalf("queued %v, want B's two objects", q.items)
	}
}

func TestOrphanSweepIsBoundedAndResumes(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour)
	pid := uuid.New()
	objs := newFakeObjects()
	for i := 0; i < 25; i++ {
		objs.objects[fmt.Sprintf("attachments/%02d/x", i)] = old
	}
	q := newFakeQueue(pid)
	job := OrphanSweepJob(providersOf(pid, objs), q, OrphanSweepConfig{PageSize: 5, MaxPerRun: 10})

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

// End to end with the real local-disk provider behind the Manager.
func TestStorageDeletionWithLocalBackend(t *testing.T) {
	l, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pid := uuid.New()
	m := storage.NewManager(nil, nil)
	m.Register(pid, l, true)
	ctx := context.Background()
	for _, k := range []string{"attachments/e/1/a.txt", "attachments/e/2/b.txt"} {
		if err := l.Put(ctx, k, strings.NewReader("hi"), 2, "text/plain"); err != nil {
			t.Fatal(err)
		}
	}
	q := newFakeQueue(pid, "attachments/e/1/a.txt", "attachments/e/2/b.txt")
	if err := StorageDeletionJob(q, m, StorageDeletionConfig{})(ctx); err != nil {
		t.Fatal(err)
	}
	left, _, err := l.List(ctx, "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 || len(q.items) != 0 {
		t.Fatalf("objects left %v, queue %v", left, q.items)
	}
}
