package storage

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// REAL-CLOUD TESTS. These run the provider contract against real AWS S3,
// Cloudflare R2, Azure Blob Storage and Google Cloud Storage accounts, and
// only when that provider's credentials are in the environment; without them
// each is skipped and says which variables it needs. They write, read and
// delete objects under a random prefix of an existing bucket you choose (the
// bucket is not created or deleted), so point them at a scratch bucket.
//
//	S3:    BB_REALCLOUD_S3_BUCKET, BB_REALCLOUD_S3_REGION, and either
//	       BB_REALCLOUD_S3_ACCESS_KEY_ID + BB_REALCLOUD_S3_SECRET_ACCESS_KEY
//	       or BB_REALCLOUD_S3_DEFAULT_CHAIN=1 (instance role, env, profile)
//	R2:    BB_REALCLOUD_R2_ACCOUNT_ID, BB_REALCLOUD_R2_BUCKET,
//	       BB_REALCLOUD_R2_ACCESS_KEY_ID, BB_REALCLOUD_R2_SECRET_ACCESS_KEY
//	Azure: BB_REALCLOUD_AZURE_ACCOUNT, BB_REALCLOUD_AZURE_CONTAINER, and
//	       BB_REALCLOUD_AZURE_ACCOUNT_KEY or BB_REALCLOUD_AZURE_DEFAULT_CREDENTIAL=1
//	GCS:   BB_REALCLOUD_GCS_BUCKET, and BB_REALCLOUD_GCS_SERVICE_ACCOUNT_FILE
//	       or BB_REALCLOUD_GCS_ADC=1

func realCloud(t *testing.T, need ...string) {
	t.Helper()
	for _, v := range need {
		if os.Getenv(v) == "" {
			t.Skipf("real-cloud test: set %v to run it against a real account", need)
		}
	}
}

func runRealCloud(t *testing.T, kind string, cfg ProviderConfig, sec ProviderSecret) {
	t.Helper()
	cfg, sec, err := Normalize(kind, cfg, sec)
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	p, err := Build(context.Background(), kind, cfg, sec, BuildOptions{Timeout: 2 * time.Minute})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	// A prefix of its own, so a shared scratch bucket is left as found.
	runContract(t, prefixed{Provider: p, prefix: "bb-realcloud-" + uniqueBucket("run") + "/"}, "get")
}

func TestRealCloudS3(t *testing.T) {
	realCloud(t, "BB_REALCLOUD_S3_BUCKET", "BB_REALCLOUD_S3_REGION")
	cfg := ProviderConfig{Bucket: os.Getenv("BB_REALCLOUD_S3_BUCKET"), Region: os.Getenv("BB_REALCLOUD_S3_REGION")}
	var sec ProviderSecret
	if os.Getenv("BB_REALCLOUD_S3_DEFAULT_CHAIN") == "1" {
		cfg.AuthMode = AuthDefaultChain
	} else {
		realCloud(t, "BB_REALCLOUD_S3_ACCESS_KEY_ID", "BB_REALCLOUD_S3_SECRET_ACCESS_KEY")
		cfg.AuthMode, cfg.AccessKeyID = AuthAccessKey, os.Getenv("BB_REALCLOUD_S3_ACCESS_KEY_ID")
		sec.SecretAccessKey = os.Getenv("BB_REALCLOUD_S3_SECRET_ACCESS_KEY")
	}
	runRealCloud(t, KindS3, cfg, sec)
}

func TestRealCloudR2(t *testing.T) {
	realCloud(t, "BB_REALCLOUD_R2_ACCOUNT_ID", "BB_REALCLOUD_R2_BUCKET", "BB_REALCLOUD_R2_ACCESS_KEY_ID", "BB_REALCLOUD_R2_SECRET_ACCESS_KEY")
	runRealCloud(t, KindR2, ProviderConfig{
		AccountID: os.Getenv("BB_REALCLOUD_R2_ACCOUNT_ID"), Bucket: os.Getenv("BB_REALCLOUD_R2_BUCKET"),
		AccessKeyID: os.Getenv("BB_REALCLOUD_R2_ACCESS_KEY_ID"),
	}, ProviderSecret{SecretAccessKey: os.Getenv("BB_REALCLOUD_R2_SECRET_ACCESS_KEY")})
}

func TestRealCloudAzure(t *testing.T) {
	realCloud(t, "BB_REALCLOUD_AZURE_ACCOUNT", "BB_REALCLOUD_AZURE_CONTAINER")
	cfg := ProviderConfig{AccountName: os.Getenv("BB_REALCLOUD_AZURE_ACCOUNT"), Bucket: os.Getenv("BB_REALCLOUD_AZURE_CONTAINER")}
	var sec ProviderSecret
	if os.Getenv("BB_REALCLOUD_AZURE_DEFAULT_CREDENTIAL") == "1" {
		cfg.AuthMode = AuthDefaultCredential
	} else {
		realCloud(t, "BB_REALCLOUD_AZURE_ACCOUNT_KEY")
		cfg.AuthMode, sec.AccountKey = AuthSharedKey, os.Getenv("BB_REALCLOUD_AZURE_ACCOUNT_KEY")
	}
	runRealCloud(t, KindAzure, cfg, sec)
}

func TestRealCloudGCS(t *testing.T) {
	realCloud(t, "BB_REALCLOUD_GCS_BUCKET")
	cfg := ProviderConfig{Bucket: os.Getenv("BB_REALCLOUD_GCS_BUCKET")}
	var sec ProviderSecret
	if os.Getenv("BB_REALCLOUD_GCS_ADC") == "1" {
		cfg.AuthMode = AuthADC
	} else {
		realCloud(t, "BB_REALCLOUD_GCS_SERVICE_ACCOUNT_FILE")
		b, err := os.ReadFile(os.Getenv("BB_REALCLOUD_GCS_SERVICE_ACCOUNT_FILE"))
		if err != nil {
			t.Fatal(err)
		}
		cfg.AuthMode, sec.ServiceAccountJSON = AuthServiceAccount, string(b)
	}
	runRealCloud(t, KindGCS, cfg, sec)
}

// prefixed confines a provider to keys under prefix, so a real-cloud run
// touches only its own objects in a shared bucket. Keys are reported back
// without the prefix, so the contract suite sees what it wrote.
type prefixed struct {
	Provider
	prefix string
}

func (p prefixed) Put(ctx context.Context, key string, r io.Reader, size int64, ct string) error {
	return p.Provider.Put(ctx, p.prefix+key, r, size, ct)
}

func (p prefixed) Get(ctx context.Context, key string) (io.ReadCloser, ObjectInfo, error) {
	r, info, err := p.Provider.Get(ctx, p.prefix+key)
	info.Key = strings.TrimPrefix(info.Key, p.prefix)
	return r, info, err
}

func (p prefixed) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	info, err := p.Provider.Stat(ctx, p.prefix+key)
	info.Key = strings.TrimPrefix(info.Key, p.prefix)
	return info, err
}

func (p prefixed) Delete(ctx context.Context, key string) error {
	return p.Provider.Delete(ctx, p.prefix+key)
}

func (p prefixed) DeleteMany(ctx context.Context, keys []string) []KeyError {
	full := make([]string, len(keys))
	for i, k := range keys {
		full[i] = p.prefix + k
	}
	errs := p.Provider.DeleteMany(ctx, full)
	for i := range errs {
		errs[i].Key = strings.TrimPrefix(errs[i].Key, p.prefix)
	}
	return errs
}

func (p prefixed) List(ctx context.Context, prefix, token string, limit int) ([]ObjectInfo, string, error) {
	// Listing tokens are opaque and are passed through unchanged.
	page, next, err := p.Provider.List(ctx, p.prefix+prefix, token, limit)
	for i := range page {
		page[i].Key = strings.TrimPrefix(page[i].Key, p.prefix)
	}
	return page, next, err
}

func (p prefixed) SignedURL(ctx context.Context, key string, expiry time.Duration, filename string) (string, error) {
	return p.Provider.SignedURL(ctx, p.prefix+key, expiry, filename)
}

// The real-cloud harness itself (the prefix wrapper) passes the contract, so
// a real-cloud failure is the provider's and not the harness's.
func TestRealCloudHarnessOnLocalDisk(t *testing.T) {
	l, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runContract(t, prefixed{Provider: l, prefix: "bb-realcloud-x/"}, "unsupported")
}
