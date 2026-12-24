package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// The provider contract: one suite, run against every provider kind. Local
// disk always runs. The others run against real emulators when their
// endpoint is set (CI's "Storage providers" job sets them all):
//
//	TEST_STORAGE_S3_ENDPOINT     MinIO (built by deploy/minio/build.sh), host:port;
//	                             with TEST_STORAGE_S3_ACCESS_KEY / _SECRET_KEY.
//	                             Runs the minio kind, the s3 kind (custom endpoint,
//	                             us-east-1, path-style) and the r2 kind (R2-style
//	                             config: account ID, region "auto", endpoint override).
//	TEST_STORAGE_AZURITE_ENDPOINT  Azurite blob service URL, e.g.
//	                             http://127.0.0.1:10000/devstoreaccount1 (well-known key)
//	TEST_STORAGE_GCS_ENDPOINT    fake-gcs-server, e.g. http://127.0.0.1:4443
//
// Real-cloud runs are separate (realcloud_test.go) and only run with
// credentials present.

type contractCase struct {
	name string
	kind string
	cfg  ProviderConfig
	sec  ProviderSecret
	// signing is how signed links behave: "get" (the emulator serves them,
	// so the test fetches one) or "unsupported" (local disk; GCS without a
	// key, as against the emulator: signing with a key is tested in
	// gcs_test.go).
	signing string
}

func uniqueBucket(prefix string) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

// AzuriteAccountKey is Azurite's documented development-account key.
const azuriteAccountKey = "Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq/K1SZFPTOtr/KBHBeksoGMGw=="

func contractCases(t *testing.T) []contractCase {
	cases := []contractCase{{
		name: "local", kind: KindLocal, signing: "unsupported", cfg: ProviderConfig{Path: t.TempDir()},
	}}
	if ep := os.Getenv("TEST_STORAGE_S3_ENDPOINT"); ep != "" {
		ak, sk := os.Getenv("TEST_STORAGE_S3_ACCESS_KEY"), os.Getenv("TEST_STORAGE_S3_SECRET_KEY")
		cases = append(cases,
			contractCase{name: "minio", kind: KindMinIO, signing: "get", cfg: ProviderConfig{
				Endpoint: ep, Bucket: uniqueBucket("bb-minio"), AccessKeyID: ak, CreateBucket: true,
			}, sec: ProviderSecret{SecretAccessKey: sk}},
			contractCase{name: "s3", kind: KindS3, signing: "get", cfg: ProviderConfig{
				Endpoint: "http://" + ep, Region: "us-east-1", Addressing: AddressingPath, Bucket: uniqueBucket("bb-s3"),
				AuthMode: AuthAccessKey, AccessKeyID: ak, CreateBucket: true,
			}, sec: ProviderSecret{SecretAccessKey: sk}},
			contractCase{name: "r2", kind: KindR2, signing: "get", cfg: ProviderConfig{
				AccountID: "0123456789abcdef0123456789abcdef", Endpoint: "http://" + ep, Addressing: AddressingPath,
				Bucket: uniqueBucket("bb-r2"), AccessKeyID: ak, CreateBucket: true,
			}, sec: ProviderSecret{SecretAccessKey: sk}},
		)
	}
	if ep := os.Getenv("TEST_STORAGE_AZURITE_ENDPOINT"); ep != "" {
		cases = append(cases,
			contractCase{name: "azure-shared-key", kind: KindAzure, signing: "get", cfg: ProviderConfig{
				Endpoint: ep, AccountName: "devstoreaccount1", AuthMode: AuthSharedKey, Bucket: uniqueBucket("bb-az"), CreateBucket: true,
			}, sec: ProviderSecret{AccountKey: azuriteAccountKey}},
			contractCase{name: "azure-connection-string", kind: KindAzure, signing: "get", cfg: ProviderConfig{
				AuthMode: AuthConnectionString, Bucket: uniqueBucket("bb-azcs"), CreateBucket: true,
			}, sec: ProviderSecret{ConnectionString: "DefaultEndpointsProtocol=http;AccountName=devstoreaccount1;AccountKey=" +
				azuriteAccountKey + ";BlobEndpoint=" + ep + ";"}},
		)
	}
	if ep := os.Getenv("TEST_STORAGE_GCS_ENDPOINT"); ep != "" {
		cases = append(cases, contractCase{name: "gcs", kind: KindGCS, signing: "unsupported", cfg: ProviderConfig{
			Endpoint: ep, AuthMode: AuthNone, Bucket: uniqueBucket("bb-gcs"), ProjectID: "test-project", CreateBucket: true,
		}})
	}
	return cases
}

func TestProviderContract(t *testing.T) {
	for _, tc := range contractCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			cfg, sec, err := Normalize(tc.kind, tc.cfg, tc.sec)
			if err != nil {
				t.Fatalf("Normalize: %v", err)
			}
			p, err := Build(context.Background(), tc.kind, cfg, sec, BuildOptions{Timeout: 60 * time.Second})
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			runContract(t, p, tc.signing)
		})
	}
}

func put(t *testing.T, p Provider, key, body string) {
	t.Helper()
	if err := p.Put(context.Background(), key, strings.NewReader(body), int64(len(body)), "text/plain"); err != nil {
		t.Fatalf("Put %s: %v", key, err)
	}
}

func getAll(t *testing.T, p Provider, key string) (string, ObjectInfo) {
	t.Helper()
	r, info, err := p.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("Get %s: %v", key, err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read %s: %v", key, err)
	}
	return string(b), info
}

func runContract(t *testing.T, p Provider, signing string) {
	ctx := context.Background()

	t.Run("bucket", func(t *testing.T) {
		if err := p.ValidateBucket(ctx); err != nil {
			t.Fatalf("ValidateBucket (creates it): %v", err)
		}
		if err := p.ValidateBucket(ctx); err != nil {
			t.Fatalf("ValidateBucket on an existing bucket: %v", err)
		}
	})

	t.Run("put get stat", func(t *testing.T) {
		key := "attachments/e1/a1/report.csv"
		put(t, p, key, "a,b\n1,2\n")
		body, info := getAll(t, p, key)
		if body != "a,b\n1,2\n" || info.Size != int64(len(body)) {
			t.Fatalf("Get = %q (size %d)", body, info.Size)
		}
		st, err := p.Stat(ctx, key)
		if err != nil || st.Size != int64(len(body)) || st.LastModified.IsZero() {
			t.Fatalf("Stat = %+v, %v", st, err)
		}
		// Deterministic keys: a second upload of the same attachment
		// overwrites it.
		put(t, p, key, "replaced")
		if body, _ := getAll(t, p, key); body != "replaced" {
			t.Fatalf("overwrite: got %q", body)
		}
	})

	t.Run("missing objects", func(t *testing.T) {
		if _, err := p.Stat(ctx, "attachments/none/none/missing.txt"); !IsNotFound(err) {
			t.Fatalf("Stat missing: %v, want not found", err)
		}
		if _, _, err := p.Get(ctx, "attachments/none/none/missing.txt"); !IsNotFound(err) {
			t.Fatalf("Get missing: %v, want not found", err)
		}
		if err := p.Delete(ctx, "attachments/none/none/missing.txt"); err != nil {
			t.Fatalf("Delete missing must succeed: %v", err)
		}
	})

	t.Run("unknown size and unusual names", func(t *testing.T) {
		key := "attachments/e2/a2/Résumé (final) #1.txt"
		body := "contenu"
		if err := p.Put(ctx, key, strings.NewReader(body), -1, "text/plain; charset=utf-8"); err != nil {
			t.Fatalf("Put with unknown size: %v", err)
		}
		if got, _ := getAll(t, p, key); got != body {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("large object", func(t *testing.T) {
		data := make([]byte, 6<<20+123)
		_, _ = rand.Read(data)
		key := "attachments/e3/a3/big.bin"
		if err := p.Put(ctx, key, bytes.NewReader(data), int64(len(data)), "application/octet-stream"); err != nil {
			t.Fatalf("Put large: %v", err)
		}
		r, info, err := p.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		r.Close()
		if err != nil || !bytes.Equal(got, data) || info.Size != int64(len(data)) {
			t.Fatalf("large round trip: %d bytes (size %d), err %v", len(got), info.Size, err)
		}
	})

	t.Run("list pages", func(t *testing.T) {
		var want []string
		for i := 0; i < 7; i++ {
			k := fmt.Sprintf("listing/e%d/a/file%d.bin", i, i)
			put(t, p, k, "x")
			want = append(want, k)
		}
		put(t, p, "listing-other/zz.bin", "x")
		var got []string
		token, pages := "", 0
		for {
			page, next, err := p.List(ctx, "listing/", token, 3)
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			pages++
			for _, o := range page {
				got = append(got, o.Key)
				if o.LastModified.IsZero() {
					t.Fatalf("LastModified missing for %s", o.Key)
				}
			}
			if next == "" {
				break
			}
			token = next
			if pages > 10 {
				t.Fatal("listing does not end")
			}
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("listing mismatch:\n got %v\nwant %v", got, want)
		}
	})

	t.Run("delete and delete many", func(t *testing.T) {
		put(t, p, "del/one.txt", "1")
		if err := p.Delete(ctx, "del/one.txt"); err != nil {
			t.Fatal(err)
		}
		if err := p.Delete(ctx, "del/one.txt"); err != nil {
			t.Fatalf("second Delete must be a no-op: %v", err)
		}
		if _, err := p.Stat(ctx, "del/one.txt"); !IsNotFound(err) {
			t.Fatalf("deleted object still there: %v", err)
		}
		keys := []string{"del/m1.txt", "del/m2.txt", "del/m3.txt"}
		for _, k := range keys {
			put(t, p, k, k)
		}
		if errs := p.DeleteMany(ctx, append(keys, "del/never-existed.txt")); len(errs) != 0 {
			t.Fatalf("DeleteMany: %v", errs)
		}
		for _, k := range keys {
			if _, err := p.Stat(ctx, k); !IsNotFound(err) {
				t.Fatalf("%s survived DeleteMany: %v", k, err)
			}
		}
	})

	t.Run("signed link", func(t *testing.T) {
		key := "attachments/e4/a4/invoice.pdf"
		put(t, p, key, "%PDF-1.7 test")
		link, err := p.SignedURL(ctx, key, 5*time.Minute, "invoice.pdf")
		if signing == "unsupported" {
			if !errors.Is(err, ErrSignedURLUnsupported) {
				t.Fatalf("SignedURL = %q, %v; want ErrSignedURLUnsupported", link, err)
			}
			return
		}
		if err != nil {
			t.Fatalf("SignedURL: %v", err)
		}
		resp, err := http.Get(link)
		if err != nil {
			t.Fatalf("GET signed link: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK || string(body) != "%PDF-1.7 test" {
			t.Fatalf("signed link: %d %q", resp.StatusCode, body)
		}
		if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, "invoice.pdf") {
			t.Fatalf("signed link Content-Disposition = %q", cd)
		}
	})

	t.Run("probe", func(t *testing.T) {
		res := Probe(ctx, p, nil)
		if !res.OK {
			t.Fatalf("Probe failed: %+v", res)
		}
		names := []string{}
		for _, s := range res.Steps {
			names = append(names, s.Name)
		}
		if strings.Join(names, ",") != "bucket,put,get,list,delete" {
			t.Fatalf("probe steps = %v", names)
		}
		page, _, err := p.List(ctx, ProbePrefix, "", 10)
		if err != nil || len(page) != 0 {
			t.Fatalf("probe left objects behind: %v %v", page, err)
		}
	})
}

// The bundled MinIO's bucket is created on the first upload when it did not
// exist yet (the server was still starting when the process loaded it).
func TestMinIOCreatesMissingBucketOnFirstUpload(t *testing.T) {
	ep := os.Getenv("TEST_STORAGE_S3_ENDPOINT")
	if ep == "" {
		t.Skip("TEST_STORAGE_S3_ENDPOINT not set")
	}
	cfg, sec, err := Normalize(KindMinIO, ProviderConfig{Endpoint: ep, Bucket: uniqueBucket("bb-late"),
		AccessKeyID: os.Getenv("TEST_STORAGE_S3_ACCESS_KEY")}, ProviderSecret{SecretAccessKey: os.Getenv("TEST_STORAGE_S3_SECRET_KEY")})
	if err != nil {
		t.Fatal(err)
	}
	p, err := Build(context.Background(), KindMinIO, cfg, sec, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Put(context.Background(), "attachments/e/a/f.txt", strings.NewReader("hello"), 5, "text/plain"); err != nil {
		t.Fatalf("first upload into a missing bucket: %v", err)
	}
	if body, _ := getAll(t, p, "attachments/e/a/f.txt"); body != "hello" {
		t.Fatalf("got %q", body)
	}
}
