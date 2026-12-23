package smtp

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SpoolMeta is the envelope and delivery state of a spooled message. It is
// stored next to the raw message as <id>.json and rewritten atomically as
// recipients are delivered, so a retry never stores a message twice for a
// recipient that already has it.
type SpoolMeta struct {
	ID          string    `json:"id"`
	From        string    `json:"from"`
	Recipients  []string  `json:"recipients"`
	Delivered   []string  `json:"delivered,omitempty"`
	RemoteIP    string    `json:"remote_ip"`
	ReceivedAt  time.Time `json:"received_at"`
	Size        int64     `json:"size"`
	Attempts    int       `json:"attempts"`
	NextAttempt time.Time `json:"next_attempt"`
	LastError   string    `json:"last_error,omitempty"`
	// DeliveryKey is a secret random value fixed when the message is
	// spooled. The processor derives each recipient's stored email ID from
	// it, so storing a recipient again (after a crash between the store and
	// the metadata update) finds the first copy instead of adding a second.
	// It is never shown to the sender, unlike the spool ID in the 250
	// reply, so the email IDs it yields cannot be predicted. Messages
	// spooled before it existed have none and are stored without the check.
	DeliveryKey string `json:"delivery_key,omitempty"`
}

// pending returns the recipients not yet delivered.
func (m *SpoolMeta) pending() []string {
	done := make(map[string]bool, len(m.Delivered))
	for _, d := range m.Delivered {
		done[d] = true
	}
	var out []string
	for _, r := range m.Recipients {
		if !done[r] {
			out = append(out, r)
		}
	}
	return out
}

// Spool is a directory of accepted messages awaiting storage.
//
// Write ordering makes a message's presence unambiguous: the raw message is
// written to a temp file, fsynced and renamed to <id>.eml; then the metadata
// is written the same way to <id>.json, and the directory is fsynced. The
// .json is the commit record: a .eml without one is an interrupted write
// from before the 250 reply and is discarded on recovery.
type Spool struct {
	dir       string
	failedDir string
}

// OpenSpool creates (if needed) and opens a spool directory.
func OpenSpool(dir string) (*Spool, error) {
	if dir == "" {
		return nil, errors.New("spool directory not configured")
	}
	failed := filepath.Join(dir, "failed")
	if err := os.MkdirAll(failed, 0o700); err != nil {
		return nil, fmt.Errorf("create spool dir: %w", err)
	}
	// Prove the directory is writable now rather than at the first message.
	probe := filepath.Join(dir, ".probe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		return nil, fmt.Errorf("spool dir not writable: %w", err)
	}
	_ = os.Remove(probe)
	return &Spool{dir: dir, failedDir: failed}, nil
}

// Dir returns the spool directory.
func (s *Spool) Dir() string { return s.dir }

func newSpoolID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return time.Now().UTC().Format("20060102T150405") + "-" + hex.EncodeToString(b[:])
}

func newDeliveryKey() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func validSpoolID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c != '-' {
			return false
		}
	}
	return true
}

func (s *Spool) emlPath(id string) string  { return filepath.Join(s.dir, id+".eml") }
func (s *Spool) metaPath(id string) string { return filepath.Join(s.dir, id+".json") }

// tempSuffix ends the name of every file the spool writes before renaming it
// into place. List removes old ones: they are writes a crash interrupted.
const tempSuffix = ".tmp"

// writeFileSync writes data to path via a temp file, fsync and rename. The
// temp file has a unique name (<name>.<random>.tmp, in the same directory so
// the rename is atomic), so two writers of the same path can never write
// into, truncate or rename each other's temp file: the last rename wins and
// the file always holds one complete write. The caller fsyncs the directory.
func writeFileSync(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*"+tempSuffix)
	if err != nil {
		return err
	}
	tmp := f.Name()
	// On failure the temp file is removed; the write's own error is the one
	// worth reporting.
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// Write durably stores a new message and returns its metadata. A caller
// that must own the message before it becomes visible to List sets meta.ID
// (from newSpoolID) first; otherwise a new ID is assigned.
func (s *Spool) Write(meta SpoolMeta, data []byte) (SpoolMeta, error) {
	if meta.ID == "" {
		meta.ID = newSpoolID()
	}
	if meta.DeliveryKey == "" {
		meta.DeliveryKey = newDeliveryKey()
	}
	meta.Size = int64(len(data))
	if err := writeFileSync(s.emlPath(meta.ID), data); err != nil {
		return meta, fmt.Errorf("spool message: %w", err)
	}
	if err := s.writeMeta(meta); err != nil {
		// A message without metadata is never replayed, so removing it is
		// best-effort; the metadata error is the one to report.
		_ = os.Remove(s.emlPath(meta.ID))
		return meta, err
	}
	syncDir(s.dir)
	return meta, nil
}

// UpdateMeta atomically and durably replaces a message's metadata.
func (s *Spool) UpdateMeta(meta SpoolMeta) error {
	if err := s.writeMeta(meta); err != nil {
		return err
	}
	syncDir(s.dir)
	return nil
}

func (s *Spool) writeMeta(meta SpoolMeta) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	if err := writeFileSync(s.metaPath(meta.ID), raw); err != nil {
		return fmt.Errorf("spool metadata: %w", err)
	}
	return nil
}

// spoolIDOf returns the message ID a spool file name belongs to:
// <id>.eml, <id>.json and their temp files <id>.json.<random>.tmp.
func spoolIDOf(name string) string {
	id, _, _ := strings.Cut(name, ".")
	return id
}

// ReadMeta loads a message's current metadata. A message that has been
// removed or parked since it was listed reports fs.ErrNotExist.
func (s *Spool) ReadMeta(id string) (SpoolMeta, error) {
	var m SpoolMeta
	if !validSpoolID(id) {
		return m, fmt.Errorf("invalid spool id %q", id)
	}
	raw, err := os.ReadFile(s.metaPath(id))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("spool metadata %s: %w", id, err)
	}
	if m.ID != id {
		return m, fmt.Errorf("spool metadata %s names message %q", id, m.ID)
	}
	return m, nil
}

// ReadData loads a spooled message.
func (s *Spool) ReadData(id string) ([]byte, error) {
	if !validSpoolID(id) {
		return nil, fmt.Errorf("invalid spool id %q", id)
	}
	return os.ReadFile(s.emlPath(id))
}

// Remove deletes a fully processed message (metadata first, so a crash in
// between leaves an uncommitted .eml that recovery discards).
func (s *Spool) Remove(id string) error {
	if err := os.Remove(s.metaPath(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Remove(s.emlPath(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// MoveToFailed parks a message that could not be stored within the retry
// window, for an operator to inspect or re-inject.
func (s *Spool) MoveToFailed(meta SpoolMeta) error {
	_ = s.UpdateMeta(meta)
	if err := os.Rename(s.emlPath(meta.ID), filepath.Join(s.failedDir, meta.ID+".eml")); err != nil {
		return err
	}
	return os.Rename(s.metaPath(meta.ID), filepath.Join(s.failedDir, meta.ID+".json"))
}

// List returns the metadata of every committed message and discards
// interrupted writes (temp files, and .eml files with no metadata older
// than a minute — a younger one may be mid-Write).
//
// busy, if not nil, reports messages that a worker owns right now: List
// neither returns nor cleans up their files, since the owner may be
// writing, removing or parking them (MoveToFailed moves the .eml before the
// .json, so for a moment the metadata has no message next to it). The
// snapshot can still be stale by the time the caller acts on it; a caller
// that claims a listed message re-reads it with ReadMeta first.
func (s *Spool) List(busy func(id string) bool) ([]SpoolMeta, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			have[strings.TrimSuffix(e.Name(), ".json")] = true
		}
	}
	var out []SpoolMeta
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			continue
		}
		if busy != nil && busy(spoolIDOf(name)) {
			continue
		}
		info, _ := e.Info()
		old := info != nil && time.Since(info.ModTime()) > time.Minute
		switch {
		case strings.HasSuffix(name, tempSuffix):
			// <name>.<random>.tmp, or <name>.tmp from releases before
			// 1.29.0. A young one may be a write in progress.
			if old {
				_ = os.Remove(filepath.Join(s.dir, name))
			}
		case strings.HasSuffix(name, ".eml"):
			id := strings.TrimSuffix(name, ".eml")
			if !have[id] && old {
				slog.Warn("smtp spool: discarding uncommitted message", "id", id)
				_ = os.Remove(filepath.Join(s.dir, name))
			}
		case strings.HasSuffix(name, ".json"):
			raw, err := os.ReadFile(filepath.Join(s.dir, name))
			if err != nil {
				continue
			}
			var m SpoolMeta
			if err := json.Unmarshal(raw, &m); err != nil || !validSpoolID(m.ID) {
				slog.Error("smtp spool: unreadable metadata, moving aside", "file", name, "error", err)
				_ = os.Rename(filepath.Join(s.dir, name), filepath.Join(s.failedDir, name))
				continue
			}
			if _, err := os.Stat(s.emlPath(m.ID)); err != nil {
				slog.Error("smtp spool: metadata without message, removing", "id", m.ID)
				_ = os.Remove(filepath.Join(s.dir, name))
				continue
			}
			out = append(out, m)
		}
	}
	return out, nil
}
