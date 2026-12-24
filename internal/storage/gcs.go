package storage

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"cloud.google.com/go/compute/metadata"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// Google Cloud Storage is reached over its JSON API with plain HTTP rather
// than through cloud.google.com/go/storage: the client library links gRPC,
// OpenTelemetry and their dependencies into both binaries (it doubled the
// API binary), for the six calls used here. Credentials come from
// golang.org/x/oauth2/google, which the SSO code already uses.

const (
	gcsDefaultBase = "https://storage.googleapis.com"
	// gcsScope covers the object calls; cloud-platform is requested with
	// Application Default Credentials so the same token can call IAM
	// signBlob to sign download links.
	gcsScope      = "https://www.googleapis.com/auth/devstorage.read_write"
	gcsCloudScope = "https://www.googleapis.com/auth/cloud-platform"
	gcsSignAlgo   = "GOOG4-RSA-SHA256"
	// gcsMaxExpiry is the longest a V4 signed URL may be valid.
	gcsMaxExpiry = 7 * 24 * time.Hour
)

// gcsProvider is one Google Cloud Storage bucket.
type gcsProvider struct {
	http      *http.Client // data requests, through the guarded transport
	base      string       // scheme://host of the JSON API, no trailing slash
	name      string
	projectID string
	create    bool

	// Signing: locally with a service-account key, or through IAM signBlob
	// with Application Default Credentials.
	accessID   string
	privateKey *rsa.PrivateKey
	adc        bool
	iam        *http.Client // signBlob requests (Google's fixed endpoint)
}

func newGCSProvider(_ context.Context, cfg ProviderConfig, sec ProviderSecret, opts BuildOptions) (*gcsProvider, error) {
	// Credentials are created with a background context: the token source
	// keeps it for every later refresh, which must outlive the request that
	// built the provider.
	bg := context.Background()
	p := &gcsProvider{base: gcsDefaultBase, name: cfg.Bucket, projectID: cfg.ProjectID, create: cfg.CreateBucket}
	if cfg.Endpoint != "" {
		u, err := url.Parse(cfg.Endpoint)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, invalid("endpoint must be an http(s) URL")
		}
		p.base = u.Scheme + "://" + u.Host
	}
	transport := httpTransport(opts)
	var rt http.RoundTripper = transport
	switch cfg.AuthMode {
	case AuthServiceAccount:
		creds, err := google.CredentialsFromJSONWithType(bg, []byte(sec.ServiceAccountJSON), google.ServiceAccount, gcsScope)
		if err != nil {
			return nil, invalid("service_account_json could not be read: %v", err)
		}
		if err := p.loadKey([]byte(sec.ServiceAccountJSON)); err != nil {
			return nil, err
		}
		// Token requests go to Google's fixed token endpoint with the
		// default client; only data requests use the guarded transport.
		rt = &oauth2.Transport{Source: creds.TokenSource, Base: transport}
	case AuthADC:
		creds, err := google.FindDefaultCredentials(bg, gcsCloudScope)
		if err != nil {
			return nil, fmt.Errorf("application default credentials: %w", err)
		}
		p.adc = true
		// A key file named by GOOGLE_APPLICATION_CREDENTIALS signs locally;
		// otherwise links are signed by IAM as the attached service account.
		_ = p.loadKey(creds.JSON)
		rt = &oauth2.Transport{Source: creds.TokenSource, Base: transport}
		p.iam = &http.Client{Transport: &oauth2.Transport{Source: creds.TokenSource}, Timeout: 30 * time.Second}
	case AuthNone:
	default:
		return nil, invalid("unknown auth_mode %q", cfg.AuthMode)
	}
	p.http = &http.Client{Transport: rt, Timeout: opts.Timeout}
	return p, nil
}

// loadKey takes the signing identity from a service-account key file.
func (p *gcsProvider) loadKey(raw []byte) error {
	var key struct {
		Type        string `json:"type"`
		ClientEmail string `json:"client_email"`
		PrivateKey  string `json:"private_key"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &key) != nil || key.Type != "service_account" {
		return invalid("service_account_json is not a service-account key")
	}
	block, _ := pem.Decode([]byte(key.PrivateKey))
	if block == nil {
		return invalid("service_account_json has no private key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		parsed, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	}
	rk, ok := parsed.(*rsa.PrivateKey)
	if err != nil || !ok {
		return invalid("service_account_json's private key is not an RSA key")
	}
	p.accessID, p.privateKey = key.ClientEmail, rk
	return nil
}

func (p *gcsProvider) Kind() string { return KindGCS }

// gcsError is the JSON API's error body.
type gcsError struct {
	Status  int
	Message string
}

func (e *gcsError) Error() string { return fmt.Sprintf("gcs: %d %s", e.Status, e.Message) }

// do sends req and returns the response for a 2xx status; any other status
// becomes a *gcsError (wrapping ErrNotFound for 404).
func (p *gcsProvider) do(req *http.Request) (*http.Response, error) {
	res, err := p.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return res, nil
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	msg := strings.TrimSpace(string(body))
	if json.Unmarshal(body, &parsed) == nil && parsed.Error.Message != "" {
		msg = parsed.Error.Message
	}
	ge := &gcsError{Status: res.StatusCode, Message: msg}
	if res.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %w", ErrNotFound, ge)
	}
	return nil, ge
}

func (p *gcsProvider) objectURL(key string) string {
	return p.base + "/storage/v1/b/" + url.PathEscape(p.name) + "/o/" + url.PathEscape(key)
}

// gcsObject is the part of the JSON API's object resource used here.
type gcsObject struct {
	Name        string    `json:"name"`
	Size        string    `json:"size"`
	ContentType string    `json:"contentType"`
	Updated     time.Time `json:"updated"`
}

func (o gcsObject) info() ObjectInfo {
	size, _ := strconv.ParseInt(o.Size, 10, 64)
	return ObjectInfo{Key: o.Name, Size: size, LastModified: o.Updated, ContentType: o.ContentType}
}

// Put uploads the object in one request. An unknown size is spooled to a
// temporary file first, since a single-request upload needs its length.
func (p *gcsProvider) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	if size < 0 {
		f, err := os.CreateTemp("", "bb-gcs-upload-*")
		if err != nil {
			return err
		}
		defer func() { _ = f.Close(); _ = os.Remove(f.Name()) }()
		if size, err = io.Copy(f, r); err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		r = f
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	u := p.base + "/upload/storage/v1/b/" + url.PathEscape(p.name) + "/o?uploadType=media&name=" + url.QueryEscape(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, io.NopCloser(r))
	if err != nil {
		return err
	}
	req.ContentLength = size
	if size == 0 {
		req.Body = http.NoBody
	}
	req.Header.Set("Content-Type", contentType)
	res, err := p.do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, res.Body)
	return res.Body.Close()
}

func (p *gcsProvider) Get(ctx context.Context, key string) (io.ReadCloser, ObjectInfo, error) {
	info, err := p.Stat(ctx, key)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.objectURL(key)+"?alt=media", nil)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	res, err := p.do(req)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	return res.Body, info, nil
}

func (p *gcsProvider) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.objectURL(key), nil)
	if err != nil {
		return ObjectInfo{}, err
	}
	res, err := p.do(req)
	if err != nil {
		return ObjectInfo{}, err
	}
	defer res.Body.Close()
	var o gcsObject
	if err := json.NewDecoder(res.Body).Decode(&o); err != nil {
		return ObjectInfo{}, fmt.Errorf("gcs: object metadata: %w", err)
	}
	return o.info(), nil
}

func (p *gcsProvider) Delete(ctx context.Context, key string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, p.objectURL(key), nil)
	if err != nil {
		return err
	}
	res, err := p.do(req)
	if err != nil {
		if IsNotFound(err) {
			return nil
		}
		return err
	}
	return res.Body.Close()
}

// DeleteMany deletes with a few requests in flight.
func (p *gcsProvider) DeleteMany(ctx context.Context, keys []string) []KeyError {
	return deleteParallel(ctx, p, keys, 8)
}

// list returns up to limit objects under prefix whose names sort after
// startOffset (inclusive).
func (p *gcsProvider) list(ctx context.Context, prefix, startOffset string, limit int) ([]gcsObject, error) {
	q := url.Values{
		"maxResults": {strconv.Itoa(limit)},
		"fields":     {"items(name,size,contentType,updated)"},
	}
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	if startOffset != "" {
		q.Set("startOffset", startOffset)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.base+"/storage/v1/b/"+url.PathEscape(p.name)+"/o?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	res, err := p.do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var page struct {
		Items []gcsObject `json:"items"`
	}
	if err := json.NewDecoder(res.Body).Decode(&page); err != nil {
		return nil, fmt.Errorf("gcs: list: %w", err)
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
	}
	return page.Items, nil
}

// List pages with startOffset: the token is the last key returned, and the
// next page starts just after it.
func (p *gcsProvider) List(ctx context.Context, prefix, token string, limit int) ([]ObjectInfo, string, error) {
	if limit <= 0 {
		return nil, "", nil
	}
	start := ""
	if token != "" {
		start = token + "\x00"
	}
	items, err := p.list(ctx, prefix, start, limit)
	if err != nil {
		return nil, "", err
	}
	out := make([]ObjectInfo, len(items))
	for i, o := range items {
		out[i] = o.info()
	}
	if len(out) < limit {
		return out, "", nil
	}
	return out, out[len(out)-1].Key, nil
}

// SignedURL issues a V4 signed URL for a GET of key, signed locally with the
// service-account key, or with Application Default Credentials through the
// IAM signBlob API as the attached service account.
func (p *gcsProvider) SignedURL(ctx context.Context, key string, expiry time.Duration, filename string) (string, error) {
	if p.privateKey == nil && !p.adc {
		return "", ErrSignedURLUnsupported
	}
	if expiry <= 0 || expiry > gcsMaxExpiry {
		return "", fmt.Errorf("gcs: signed URL expiry must be between 1s and 7 days")
	}
	email := p.accessID
	if p.privateKey == nil {
		if !metadata.OnGCE() {
			return "", ErrSignedURLUnsupported
		}
		var err error
		if email, err = metadata.EmailWithContext(ctx, "default"); err != nil {
			return "", fmt.Errorf("gcs: service account for signing: %w", err)
		}
	}
	u, err := url.Parse(p.base)
	if err != nil {
		return "", err
	}
	query := map[string]string{
		"response-content-disposition": ContentDisposition(filename),
		"response-content-type":        "application/octet-stream",
	}
	link, toSign := gcsSigningRequest(u.Scheme, u.Host, p.name, key, email, time.Now().UTC(), expiry, query)
	var sig []byte
	if p.privateKey != nil {
		sum := sha256.Sum256([]byte(toSign))
		sig, err = rsa.SignPKCS1v15(nil, p.privateKey, crypto.SHA256, sum[:])
	} else {
		sig, err = p.signBlob(ctx, email, []byte(toSign))
	}
	if err != nil {
		return "", fmt.Errorf("gcs: sign URL: %w", err)
	}
	return link + "&X-Goog-Signature=" + hex.EncodeToString(sig), nil
}

// gcsSigningRequest builds a V4 signed GET URL without its signature, and
// the string to sign, as documented in "Signing process for V4 signed URLs"
// (path-style: /bucket/object on the API host).
func gcsSigningRequest(scheme, host, bucket, key, email string, now time.Time, expiry time.Duration, extra map[string]string) (string, string) {
	stamp := now.Format("20060102T150405Z")
	scope := now.Format("20060102") + "/auto/storage/goog4_request"
	params := map[string]string{
		"X-Goog-Algorithm":     gcsSignAlgo,
		"X-Goog-Credential":    email + "/" + scope,
		"X-Goog-Date":          stamp,
		"X-Goog-Expires":       strconv.Itoa(int(expiry / time.Second)),
		"X-Goog-SignedHeaders": "host",
	}
	for k, v := range extra {
		params[k] = v
	}
	names := make([]string, 0, len(params))
	for k := range params {
		names = append(names, k)
	}
	sort.Strings(names)
	var q strings.Builder
	for i, k := range names {
		if i > 0 {
			q.WriteByte('&')
		}
		q.WriteString(rfc3986(k, false) + "=" + rfc3986(params[k], false))
	}
	path := "/" + rfc3986(bucket, true) + "/" + rfc3986(key, true)
	canonical := strings.Join([]string{
		http.MethodGet, path, q.String(), "host:" + host + "\n", "host", "UNSIGNED-PAYLOAD",
	}, "\n")
	sum := sha256.Sum256([]byte(canonical))
	toSign := strings.Join([]string{gcsSignAlgo, stamp, scope, hex.EncodeToString(sum[:])}, "\n")
	return scheme + "://" + host + path + "?" + q.String(), toSign
}

// rfc3986 percent-encodes everything but the unreserved characters (and '/'
// in a path).
func rfc3986(s string, path bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'A' <= c && c <= 'Z', 'a' <= c && c <= 'z', '0' <= c && c <= '9', c == '-', c == '.', c == '_', c == '~':
			b.WriteByte(c)
		case c == '/' && path:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// signBlob signs payload as the service account email through the IAM
// Credentials API (the account needs Service Account Token Creator on
// itself).
func (p *gcsProvider) signBlob(ctx context.Context, email string, payload []byte) ([]byte, error) {
	body, _ := json.Marshal(map[string]string{"payload": base64.StdEncoding.EncodeToString(payload)})
	u := "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/" + url.PathEscape(email) + ":signBlob"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := p.iam.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("signBlob: %d %s", res.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		SignedBlob string `json:"signedBlob"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(out.SignedBlob)
}

// ValidateBucket lists one object: it proves the bucket exists and the
// login may list it (which the orphan sweep needs) without the
// storage.buckets.get permission a least-privilege role lacks.
func (p *gcsProvider) ValidateBucket(ctx context.Context) error {
	_, err := p.list(ctx, "", "", 1)
	if err == nil {
		return nil
	}
	if !IsNotFound(err) {
		return fmt.Errorf("check bucket %q: %w", p.name, err)
	}
	if !p.create {
		return fmt.Errorf("bucket %q does not exist", p.name)
	}
	if p.projectID == "" {
		return fmt.Errorf("bucket %q does not exist, and creating it needs project_id", p.name)
	}
	body, _ := json.Marshal(map[string]string{"name": p.name})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.base+"/storage/v1/b?project="+url.QueryEscape(p.projectID), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := p.do(req)
	if err != nil {
		var ge *gcsError
		if errors.As(err, &ge) && ge.Status == http.StatusConflict {
			return nil
		}
		return fmt.Errorf("create bucket %q: %w", p.name, err)
	}
	return res.Body.Close()
}
