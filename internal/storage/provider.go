package storage

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"time"
)

// Provider kinds. Each is a real implementation against the provider's own
// API: the S3-compatible kinds (minio, s3, r2) share the minio-go client,
// azure uses azblob, and gcs calls the Cloud Storage JSON API directly.
const (
	KindMinIO = "minio" // MinIO or another self-hosted S3-compatible store; the bundled default
	KindLocal = "local" // a directory on the API/smtpd host
	KindS3    = "s3"    // Amazon S3
	KindR2    = "r2"    // Cloudflare R2
	KindAzure = "azure" // Azure Blob Storage
	KindGCS   = "gcs"   // Google Cloud Storage
)

// Kinds lists every provider kind, in the order the setup wizard and the
// admin API present them.
var Kinds = []string{KindMinIO, KindS3, KindR2, KindAzure, KindGCS, KindLocal}

// ValidKind reports whether kind names a provider implementation.
func ValidKind(kind string) bool {
	for _, k := range Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

var (
	// ErrNotFound is returned (wrapped) by every provider for a key that does
	// not exist. A deleter treats it as success.
	ErrNotFound = errors.New("object not found")
	// ErrSignedURLUnsupported means the provider, as configured, cannot issue
	// signed download links (local disk, an Azure SAS-token login). Callers
	// stream the object through the API instead.
	ErrSignedURLUnsupported = errors.New("this storage provider cannot issue signed download links")
)

// ObjectInfo describes one stored object.
type ObjectInfo struct {
	Key          string
	Size         int64
	LastModified time.Time
	ContentType  string
}

// KeyError is one failed key of a DeleteMany.
type KeyError struct {
	Key string
	Err error
}

// Provider is one connected object store. Keys are relative to the
// provider's bucket (or container, or directory). Every method is safe for
// concurrent use.
type Provider interface {
	// Kind is one of the Kind* constants.
	Kind() string
	// Put stores r under key. size is the exact length of r, or -1 when it
	// is not known.
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error
	// Get opens key for streaming. The caller closes the reader. A missing
	// key is ErrNotFound, reported before any content is read.
	Get(ctx context.Context, key string) (io.ReadCloser, ObjectInfo, error)
	// Stat describes key, or returns ErrNotFound.
	Stat(ctx context.Context, key string) (ObjectInfo, error)
	// Delete removes key. Removing a key that does not exist succeeds, so
	// deletion is idempotent and safe to retry.
	Delete(ctx context.Context, key string) error
	// DeleteMany removes keys, as Delete does each, and returns the keys
	// that could not be removed.
	DeleteMany(ctx context.Context, keys []string) []KeyError
	// List returns up to limit objects under prefix in key order, starting
	// after the position token names ("" for the beginning), and the token
	// of the next page ("" once the listing is complete). Tokens are opaque
	// and only valid for the same provider and prefix.
	List(ctx context.Context, prefix, token string, limit int) ([]ObjectInfo, string, error)
	// SignedURL returns a time-limited download link for key that makes the
	// browser save it as filename, or ErrSignedURLUnsupported.
	SignedURL(ctx context.Context, key string, expiry time.Duration, filename string) (string, error)
	// ValidateBucket checks that the bucket (container, directory) exists
	// and can be reached with these credentials, creating it first when the
	// provider is configured to.
	ValidateBucket(ctx context.Context) error
}

// DialFunc dials a provider endpoint. Providers whose endpoint an owner
// typed are dialled through the SSRF guard (netguard), which resolves the
// host, refuses internal addresses and connects to the address it checked.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// BuildOptions are the process-level settings a provider is built with.
type BuildOptions struct {
	// Dial, when set, replaces the default dialer for every data-plane
	// connection, and no HTTP proxy is used. Credential discovery (instance
	// metadata, token endpoints) does not go through it: those are fixed,
	// well-known endpoints, and the metadata service is link-local, which the
	// guard refuses by design.
	Dial DialFunc
	// Timeout bounds one HTTP request to the provider (0: no bound beyond
	// the caller's context).
	Timeout time.Duration
}

// httpTransport is the transport a provider's data-plane client uses: the
// default transport, or with opts.Dial a guarded one with no proxy, as the
// webhook dispatcher does.
func httpTransport(opts BuildOptions) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	if opts.Dial != nil {
		t.Proxy = nil
		t.DialContext = opts.Dial
	}
	t.ResponseHeaderTimeout = 60 * time.Second
	return t
}

// deleteEach removes keys one by one; DeleteMany implementations without a
// batch API use it.
func deleteEach(ctx context.Context, p Provider, keys []string) []KeyError {
	var out []KeyError
	for _, k := range keys {
		if err := ctx.Err(); err != nil {
			out = append(out, KeyError{Key: k, Err: err})
			continue
		}
		if err := p.Delete(ctx, k); err != nil {
			out = append(out, KeyError{Key: k, Err: err})
		}
	}
	return out
}

// IsNotFound reports whether err means the object does not exist, which a
// deleter should treat as success.
func IsNotFound(err error) bool {
	return err != nil && errors.Is(err, ErrNotFound)
}
