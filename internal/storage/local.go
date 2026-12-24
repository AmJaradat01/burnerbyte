package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Local stores objects as files under a directory on this host. api and
// smtpd must share the directory (the same host, or a shared volume) for
// attachments received by one to be readable by the other. It has no signed
// links: downloads are streamed through the API.
type Local struct {
	root string // absolute
}

// NewLocal creates (if needed) and opens the directory root.
func NewLocal(root string) (*Local, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("storage path: %w", err)
	}
	return &Local{root: abs}, nil
}

// Root is the absolute directory objects are stored in.
func (l *Local) Root() string { return l.root }

func (l *Local) Kind() string { return KindLocal }

// resolve maps key to a path inside the root, refusing keys that escape it.
func (l *Local) resolve(key string) (string, error) {
	full := filepath.Join(l.root, filepath.Clean("/"+key))
	if full == l.root || !strings.HasPrefix(full, l.root+string(filepath.Separator)) {
		return "", fmt.Errorf("storage key escapes the storage directory")
	}
	return full, nil
}

// Put writes the object to a temporary file and renames it into place, so a
// reader never sees a partial file and an interrupted write leaves nothing
// under the key.
func (l *Local) Put(ctx context.Context, key string, r io.Reader, size int64, _ string) error {
	full, err := l.resolve(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(full), ".upload-*")
	if err != nil {
		return err
	}
	err = func() error {
		n, err := io.Copy(tmp, readerWithContext(ctx, r))
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		if size >= 0 && n != size {
			return fmt.Errorf("short write: %d of %d bytes", n, size)
		}
		if err := os.Chmod(tmp.Name(), 0o644); err != nil {
			return err
		}
		return os.Rename(tmp.Name(), full)
	}()
	if err != nil {
		_ = os.Remove(tmp.Name())
		l.prune(filepath.Dir(full))
	}
	return err
}

// prune removes dir and its parents while they are empty, up to (not
// including) the root.
func (l *Local) prune(dir string) {
	for ; dir != l.root && strings.HasPrefix(dir, l.root+string(filepath.Separator)); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil { // fails (harmlessly) once a directory is not empty
			return
		}
	}
}

func (l *Local) Get(_ context.Context, key string) (io.ReadCloser, ObjectInfo, error) {
	full, err := l.resolve(key)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, ObjectInfo{}, localErr(err)
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		if err == nil {
			err = fmt.Errorf("%w: %s is not a file", ErrNotFound, key)
		}
		return nil, ObjectInfo{}, localErr(err)
	}
	return f, l.info(key, st), nil
}

func (l *Local) info(key string, st fs.FileInfo) ObjectInfo {
	return ObjectInfo{Key: key, Size: st.Size(), LastModified: st.ModTime(),
		ContentType: mime.TypeByExtension(filepath.Ext(key))}
}

func (l *Local) Stat(_ context.Context, key string) (ObjectInfo, error) {
	full, err := l.resolve(key)
	if err != nil {
		return ObjectInfo{}, err
	}
	st, err := os.Stat(full)
	if err != nil {
		return ObjectInfo{}, localErr(err)
	}
	if !st.Mode().IsRegular() {
		return ObjectInfo{}, fmt.Errorf("%w: %s is not a file", ErrNotFound, key)
	}
	return l.info(key, st), nil
}

func localErr(err error) error {
	if errors.Is(err, fs.ErrNotExist) && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	return err
}

// Delete removes the file. Directories left empty by the removal are pruned
// up to (not including) the root, so per-email directories do not pile up.
func (l *Local) Delete(_ context.Context, key string) error {
	full, err := l.resolve(key)
	if err != nil {
		return err
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	l.prune(filepath.Dir(full))
	return nil
}

func (l *Local) DeleteMany(ctx context.Context, keys []string) []KeyError {
	return deleteEach(ctx, l, keys)
}

// List lists files under prefix in key order after the key token names.
// Directories entirely before the token are skipped without being read.
// Temporary upload files are not listed.
func (l *Local) List(ctx context.Context, prefix, token string, limit int) ([]ObjectInfo, string, error) {
	if limit <= 0 {
		return nil, "", nil
	}
	var out []ObjectInfo
	err := filepath.WalkDir(l.root, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			if errors.Is(werr, fs.ErrNotExist) {
				return nil
			}
			return werr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(l.root, path)
		if err != nil || rel == "." {
			return nil
		}
		key := filepath.ToSlash(rel)
		if d.IsDir() {
			dirPrefix := key + "/"
			if token > dirPrefix && !strings.HasPrefix(token, dirPrefix) {
				return filepath.SkipDir
			}
			if !strings.HasPrefix(dirPrefix, prefix) && !strings.HasPrefix(prefix, dirPrefix) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasPrefix(key, prefix) || key <= token ||
			strings.HasPrefix(d.Name(), ".upload-") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		out = append(out, l.info(key, info))
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	if len(out) > limit {
		out = out[:limit]
		return out, out[limit-1].Key, nil
	}
	return out, "", nil
}

// SignedURL: local files have no signed links; the API streams them.
func (l *Local) SignedURL(context.Context, string, time.Duration, string) (string, error) {
	return "", ErrSignedURLUnsupported
}

// ValidateBucket creates the directory and checks it is a writable
// directory.
func (l *Local) ValidateBucket(context.Context) error {
	if err := os.MkdirAll(l.root, 0o755); err != nil {
		return fmt.Errorf("create storage directory: %w", err)
	}
	st, err := os.Stat(l.root)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", l.root)
	}
	f, err := os.CreateTemp(l.root, ".upload-check-*")
	if err != nil {
		return fmt.Errorf("storage directory is not writable: %w", err)
	}
	_ = f.Close()
	return os.Remove(f.Name())
}

// readerWithContext stops a copy once ctx is done.
func readerWithContext(ctx context.Context, r io.Reader) io.Reader {
	return ctxReader{ctx: ctx, r: r}
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
