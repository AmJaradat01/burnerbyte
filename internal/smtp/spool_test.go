package smtp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func tempFiles(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, "*"+tempSuffix))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// Concurrent writers of one path each use their own temp file: none of them
// fails, and the file always holds one complete write. With a shared
// <path>.tmp they truncated, interleaved and renamed each other's file.
func TestWriteFileSyncConcurrentWritersNeverCollide(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.json")
	const writers, rounds = 8, 50
	payload := func(w, r int) []byte {
		raw, _ := json.Marshal(map[string]any{"writer": w, "round": r, "pad": bytes.Repeat([]byte{'a'}, 64*w)})
		return raw
	}
	var wg sync.WaitGroup
	errs := make(chan error, writers*rounds)
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				if err := writeFileSync(path, payload(w, r)); err != nil {
					errs <- err
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent write failed: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Writer, Round int }
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("file is not one complete write: %v: %q", err, raw)
	}
	if !bytes.Equal(raw, payload(got.Writer, got.Round)) {
		t.Fatal("file content does not match the write it claims to be")
	}
	if left := tempFiles(t, dir); len(left) != 0 {
		t.Fatalf("temp files left behind: %v", left)
	}
}

// A write that cannot be renamed into place removes its temp file.
func TestWriteFileSyncFailureRemovesTempFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.json")
	// A non-empty directory where the file should go makes the rename fail.
	if err := os.MkdirAll(filepath.Join(path, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeFileSync(path, []byte("{}")); err == nil {
		t.Fatal("rename onto a non-empty directory must fail")
	}
	if left := tempFiles(t, dir); len(left) != 0 {
		t.Fatalf("temp file left behind: %v", left)
	}
}

// List removes temp files left by interrupted writes once they are old
// enough not to be a write in progress, in both the current
// (<name>.<random>.tmp) and the pre-1.29.0 (<name>.tmp) naming. Committed
// messages are untouched.
func TestSpoolListRemovesStaleTempFiles(t *testing.T) {
	dir := t.TempDir()
	sp, err := OpenSpool(dir)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := sp.Write(SpoolMeta{From: "a@b.test", Recipients: []string{"r@ok.test"}}, []byte(simpleMsg))
	if err != nil {
		t.Fatal(err)
	}
	if left := tempFiles(t, dir); len(left) != 0 {
		t.Fatalf("a successful write leaves no temp file: %v", left)
	}

	old := time.Now().Add(-time.Hour)
	mk := func(name string, aged bool) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("partial"), 0o600); err != nil {
			t.Fatal(err)
		}
		if aged {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}
	staleMeta := mk(meta.ID+".json.123456789"+tempSuffix, true)
	staleEml := mk("20200101T000000-aa.eml.987654321"+tempSuffix, true)
	legacy := mk(meta.ID+".json"+tempSuffix, true)
	young := mk(meta.ID+".json.555"+tempSuffix, false)

	metas, err := sp.List(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(metas) != 1 || metas[0].ID != meta.ID {
		t.Fatalf("committed message must still be listed: %+v", metas)
	}
	for _, p := range []string{staleMeta, staleEml, legacy} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("stale temp file %s not removed", filepath.Base(p))
		}
	}
	if _, err := os.Stat(young); err != nil {
		t.Errorf("a young temp file may be a write in progress and must be kept: %v", err)
	}
}

// UpdateMeta replaces the metadata completely, and a message survives
// reopening the spool (a restart).
func TestSpoolUpdateMetaReplacesAtomically(t *testing.T) {
	dir := t.TempDir()
	sp, err := OpenSpool(dir)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := sp.Write(SpoolMeta{From: "a@b.test", Recipients: []string{"x@ok.test", "y@ok.test"}}, []byte(simpleMsg))
	if err != nil {
		t.Fatal(err)
	}
	meta.Delivered = []string{"x@ok.test"}
	meta.Attempts = 3
	if err := sp.UpdateMeta(meta); err != nil {
		t.Fatal(err)
	}
	sp2, err := OpenSpool(dir)
	if err != nil {
		t.Fatal(err)
	}
	metas, err := sp2.List(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(metas) != 1 || metas[0].Attempts != 3 || fmt.Sprint(metas[0].pending()) != "[y@ok.test]" {
		t.Fatalf("reopened spool: %+v", metas)
	}
}
