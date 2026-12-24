package storage

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// The S3-compatible kinds (minio, s3, r2) use minio-go rather than
// aws-sdk-go-v2. minio-go is already the client the bundled MinIO needs, and
// it covers everything these providers require: SigV4 with any region
// (including R2's "auto"), path-style and virtual-host addressing
// (BucketLookupPath / BucketLookupDNS), temporary credentials with a session
// token, and the AWS default credential chain (environment, shared
// credentials file, then the IAM provider, which handles EC2 instance
// profiles over IMDSv2, ECS task roles, EKS Pod Identity and IRSA web
// identity tokens). aws-sdk-go-v2 would add a second S3 client and roughly
// twenty modules for no capability the app uses.

// bucketRaceCodes are the S3 responses to a CreateBucket for a bucket that came
// into existence between our BucketExists check and the create. api and smtpd
// boot at the same time and both run this, so exactly one of them loses that
// race on a first run. The bucket it wanted exists and belongs to us, so the
// only correct reading is success.
var bucketRaceCodes = map[string]bool{
	"BucketAlreadyOwnedByYou": true,
	"BucketAlreadyExists":     true,
}

// s3Provider is an S3-compatible bucket.
type s3Provider struct {
	kind   string
	client *minio.Client
	bucket string
	region string
	create bool
}

func newS3Provider(kind string, cfg ProviderConfig, sec ProviderSecret, opts BuildOptions) (*s3Provider, error) {
	var creds *credentials.Credentials
	switch cfg.AuthMode {
	case AuthDefaultChain:
		// Credential discovery keeps its own default HTTP client: the
		// instance metadata service is link-local, which the data-plane
		// guard refuses by design, and it is not owner input.
		creds = credentials.NewChainCredentials([]credentials.Provider{
			&credentials.EnvAWS{},
			&credentials.FileAWSCredentials{},
			&credentials.IAM{Client: &http.Client{Transport: http.DefaultTransport, Timeout: 10 * time.Second}},
		})
	default:
		creds = credentials.NewStaticV4(cfg.AccessKeyID, sec.SecretAccessKey, sec.SessionToken)
	}
	lookup := minio.BucketLookupAuto
	switch cfg.Addressing {
	case AddressingPath:
		lookup = minio.BucketLookupPath
	case AddressingVirtual:
		lookup = minio.BucketLookupDNS
	}
	host := s3Host(kind, cfg)
	client, err := minio.New(host, &minio.Options{
		Creds:        creds,
		Secure:       cfg.UseSSL,
		Region:       cfg.Region,
		BucketLookup: lookup,
		Transport:    httpTransport(opts),
	})
	if err != nil {
		return nil, fmt.Errorf("create %s client: %w", kind, err)
	}
	return &s3Provider{
		kind: kind, client: client, bucket: cfg.Bucket, region: cfg.Region,
		// The bundled MinIO has always created its bucket on first use.
		create: cfg.CreateBucket || kind == KindMinIO,
	}, nil
}

func (p *s3Provider) Kind() string { return p.kind }

// s3Err maps a missing object to ErrNotFound.
func s3Err(err error) error {
	if err == nil {
		return nil
	}
	switch minio.ToErrorResponse(err).Code {
	case "NoSuchKey", "NoSuchObject":
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	return err
}

func (p *s3Provider) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	_, err := p.client.PutObject(ctx, p.bucket, key, r, size, minio.PutObjectOptions{ContentType: contentType})
	// A bucket this provider may create (the bundled MinIO's) can be missing
	// when the server was not up yet as the process started: create it and
	// retry once, if the body can be replayed.
	if err != nil && p.create && minio.ToErrorResponse(err).Code == "NoSuchBucket" {
		if sk, ok := r.(io.Seeker); ok {
			if _, serr := sk.Seek(0, io.SeekStart); serr == nil {
				if verr := p.ValidateBucket(ctx); verr == nil {
					_, err = p.client.PutObject(ctx, p.bucket, key, r, size, minio.PutObjectOptions{ContentType: contentType})
				}
			}
		}
	}
	return err
}

func (p *s3Provider) Get(ctx context.Context, key string) (io.ReadCloser, ObjectInfo, error) {
	obj, err := p.client.GetObject(ctx, p.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, ObjectInfo{}, s3Err(err)
	}
	// GetObject is lazy; Stat surfaces a missing object or a refused
	// request before anything is written to the client.
	info, err := obj.Stat()
	if err != nil {
		_ = obj.Close()
		return nil, ObjectInfo{}, s3Err(err)
	}
	return obj, ObjectInfo{Key: key, Size: info.Size, LastModified: info.LastModified, ContentType: info.ContentType}, nil
}

func (p *s3Provider) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	info, err := p.client.StatObject(ctx, p.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		return ObjectInfo{}, s3Err(err)
	}
	return ObjectInfo{Key: key, Size: info.Size, LastModified: info.LastModified, ContentType: info.ContentType}, nil
}

func (p *s3Provider) Delete(ctx context.Context, key string) error {
	if err := p.client.RemoveObject(ctx, p.bucket, key, minio.RemoveObjectOptions{}); err != nil && !IsNotFound(s3Err(err)) {
		return err
	}
	return nil
}

// DeleteMany uses the multi-object delete API (up to 1000 keys a request).
func (p *s3Provider) DeleteMany(ctx context.Context, keys []string) []KeyError {
	if len(keys) == 0 {
		return nil
	}
	ch := make(chan minio.ObjectInfo, len(keys))
	for _, k := range keys {
		ch <- minio.ObjectInfo{Key: k}
	}
	close(ch)
	var out []KeyError
	for res := range p.client.RemoveObjectsWithResult(ctx, p.bucket, ch, minio.RemoveObjectsOptions{}) {
		if res.Err != nil && !IsNotFound(s3Err(res.Err)) {
			out = append(out, KeyError{Key: res.ObjectName, Err: res.Err})
		}
	}
	return out
}

func (p *s3Provider) List(ctx context.Context, prefix, token string, limit int) ([]ObjectInfo, string, error) {
	if limit <= 0 {
		return nil, "", nil
	}
	lctx, cancel := context.WithCancel(ctx)
	defer cancel() // stops the listing goroutine once we have a page
	var out []ObjectInfo
	for obj := range p.client.ListObjects(lctx, p.bucket, minio.ListObjectsOptions{
		Prefix: prefix, Recursive: true, StartAfter: token, MaxKeys: limit,
	}) {
		if obj.Err != nil {
			return nil, "", obj.Err
		}
		out = append(out, ObjectInfo{Key: obj.Key, Size: obj.Size, LastModified: obj.LastModified, ContentType: obj.ContentType})
		if len(out) >= limit {
			return out, obj.Key, nil
		}
	}
	return out, "", nil
}

func (p *s3Provider) SignedURL(ctx context.Context, key string, expiry time.Duration, filename string) (string, error) {
	params := url.Values{}
	params.Set("response-content-disposition", ContentDisposition(filename))
	params.Set("response-content-type", "application/octet-stream")
	u, err := p.client.PresignedGetObject(ctx, p.bucket, key, expiry, params)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func (p *s3Provider) ValidateBucket(ctx context.Context) error {
	exists, err := p.client.BucketExists(ctx, p.bucket)
	if err != nil {
		return fmt.Errorf("check bucket %q: %w", p.bucket, err)
	}
	if exists {
		return nil
	}
	if !p.create {
		return fmt.Errorf("bucket %q does not exist", p.bucket)
	}
	if err := p.client.MakeBucket(ctx, p.bucket, minio.MakeBucketOptions{Region: p.region}); err != nil {
		if !bucketRaceCodes[minio.ToErrorResponse(err).Code] {
			return fmt.Errorf("create bucket %q: %w", p.bucket, err)
		}
	}
	return nil
}

// ContentDisposition is `attachment` with the file's name, encoded per
// RFC 6266 / 5987 when it is not plain ASCII. A name that cannot be encoded
// is replaced rather than dropped, so the download still has one.
func ContentDisposition(filename string) string {
	name := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			return '_'
		}
		return r
	}, filename)
	if strings.TrimSpace(name) == "" {
		name = "attachment"
	}
	if v := mime.FormatMediaType("attachment", map[string]string{"filename": name}); v != "" {
		return v
	}
	return `attachment; filename="attachment"`
}
