package storage

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestNormalizePerKind(t *testing.T) {
	ok := []struct {
		kind string
		cfg  ProviderConfig
		sec  ProviderSecret
		want func(ProviderConfig) bool
	}{
		{KindMinIO, ProviderConfig{Endpoint: "https://minio.example.com", Bucket: "Mail", AccessKeyID: "ak"}, ProviderSecret{SecretAccessKey: "sk"},
			func(c ProviderConfig) bool {
				return c.Endpoint == "minio.example.com" && c.UseSSL && c.Bucket == "mail"
			}},
		{KindS3, ProviderConfig{Region: "eu-west-1", Bucket: "bb-mail", AuthMode: AuthDefaultChain, AccessKeyID: "ignored"}, ProviderSecret{SecretAccessKey: "dropped"},
			func(c ProviderConfig) bool { return c.AccessKeyID == "" && c.UseSSL && c.AuthMode == AuthDefaultChain }},
		{KindR2, ProviderConfig{AccountID: "0123456789ABCDEF0123456789abcdef", Bucket: "bbm", AccessKeyID: "ak", Region: "us-east-1"}, ProviderSecret{SecretAccessKey: "sk"},
			func(c ProviderConfig) bool {
				return c.Region == "auto" && c.AccountID == "0123456789abcdef0123456789abcdef"
			}},
		{KindAzure, ProviderConfig{AccountName: "MyAccount1", Bucket: "mail"}, ProviderSecret{AccountKey: "a2V5"},
			func(c ProviderConfig) bool { return c.AuthMode == AuthSharedKey && c.AccountName == "myaccount1" }},
		{KindAzure, ProviderConfig{AuthMode: AuthConnectionString, Bucket: "mail", AccountName: "dropped"},
			ProviderSecret{ConnectionString: "AccountName=acct;AccountKey=a2V5;EndpointSuffix=core.windows.net"},
			func(c ProviderConfig) bool { return c.AccountName == "" }},
		{KindGCS, ProviderConfig{Bucket: "bb_mail", AuthMode: AuthADC}, ProviderSecret{},
			func(c ProviderConfig) bool { return c.AuthMode == AuthADC }},
		{KindLocal, ProviderConfig{Path: "/srv/bb/../bb/attachments/", Bucket: "dropped"}, ProviderSecret{},
			func(c ProviderConfig) bool { return c.Path == "/srv/bb/attachments" && c.Bucket == "" }},
	}
	for _, tc := range ok {
		cfg, _, err := Normalize(tc.kind, tc.cfg, tc.sec)
		if err != nil {
			t.Errorf("%s %+v: %v", tc.kind, tc.cfg, err)
			continue
		}
		if !tc.want(cfg) {
			t.Errorf("%s: normalized to %+v", tc.kind, cfg)
		}
	}

	bad := []struct {
		kind, want string
		cfg        ProviderConfig
		sec        ProviderSecret
	}{
		{KindMinIO, "endpoint is required", ProviderConfig{Bucket: "bbm", AccessKeyID: "a"}, ProviderSecret{SecretAccessKey: "s"}},
		{KindMinIO, "endpoint must not have a path", ProviderConfig{Endpoint: "http://h/x", Bucket: "bbm", AccessKeyID: "a"}, ProviderSecret{SecretAccessKey: "s"}},
		{KindS3, "region is required", ProviderConfig{Bucket: "bbm", AccessKeyID: "a"}, ProviderSecret{SecretAccessKey: "s"}},
		{KindS3, "bucket must be", ProviderConfig{Bucket: "Bad_Bucket", Region: "us-east-1"}, ProviderSecret{}},
		{KindS3, "secret_access_key is required", ProviderConfig{Bucket: "bbm", Region: "us-east-1", AccessKeyID: "a"}, ProviderSecret{}},
		{KindR2, "account_id", ProviderConfig{AccountID: "nope", Bucket: "bbm", AccessKeyID: "a"}, ProviderSecret{SecretAccessKey: "s"}},
		{KindAzure, "container must be", ProviderConfig{Bucket: "a--b", AccountName: "acct"}, ProviderSecret{AccountKey: "k"}},
		{KindAzure, "sas_token is required", ProviderConfig{Bucket: "mail", AccountName: "acct", AuthMode: AuthSAS}, ProviderSecret{}},
		{KindAzure, "connection_string", ProviderConfig{Bucket: "mail", AuthMode: AuthConnectionString}, ProviderSecret{ConnectionString: "garbage"}},
		{KindGCS, "service-account JSON key", ProviderConfig{Bucket: "bbm"}, ProviderSecret{ServiceAccountJSON: `{"type":"authorized_user"}`}},
		{KindGCS, "only for an emulator", ProviderConfig{Bucket: "bbm", AuthMode: AuthNone}, ProviderSecret{}},
		{KindLocal, "path is required", ProviderConfig{}, ProviderSecret{}},
		{"ftp", "unknown provider kind", ProviderConfig{}, ProviderSecret{}},
	}
	for _, tc := range bad {
		_, _, err := Normalize(tc.kind, tc.cfg, tc.sec)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !IsValidationError(err) {
			t.Errorf("%s %+v: err %v, want a validation error containing %q", tc.kind, tc.cfg, err, tc.want)
		}
	}
}

func TestHosts(t *testing.T) {
	cases := []struct {
		kind string
		cfg  ProviderConfig
		sec  ProviderSecret
		want string
	}{
		{KindS3, ProviderConfig{Region: "eu-west-1"}, ProviderSecret{}, "s3.eu-west-1.amazonaws.com"},
		{KindS3, ProviderConfig{Region: "eu-west-1", Endpoint: "10.0.0.5:9000"}, ProviderSecret{}, "10.0.0.5"},
		{KindR2, ProviderConfig{AccountID: "abc"}, ProviderSecret{}, "abc.r2.cloudflarestorage.com"},
		{KindR2, ProviderConfig{AccountID: "abc", Jurisdiction: "eu"}, ProviderSecret{}, "abc.eu.r2.cloudflarestorage.com"},
		{KindAzure, ProviderConfig{AccountName: "acct", AuthMode: AuthSharedKey}, ProviderSecret{}, "acct.blob.core.windows.net"},
		{KindAzure, ProviderConfig{AuthMode: AuthConnectionString}, ProviderSecret{ConnectionString: "AccountName=a;AccountKey=k;BlobEndpoint=http://169.254.169.254/x"}, "169.254.169.254"},
		{KindGCS, ProviderConfig{}, ProviderSecret{}, "storage.googleapis.com"},
		{KindGCS, ProviderConfig{Endpoint: "http://[::1]:4443"}, ProviderSecret{}, "::1"},
	}
	for _, tc := range cases {
		got := Hosts(tc.kind, tc.cfg, tc.sec)
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("Hosts(%s, %+v) = %v, want %s", tc.kind, tc.cfg, got, tc.want)
		}
	}
	if h := Hosts(KindLocal, ProviderConfig{Path: "/x"}, ProviderSecret{}); len(h) != 0 {
		t.Errorf("local has no hosts, got %v", h)
	}
}

func TestMergeAndPruneSecret(t *testing.T) {
	prev := ProviderSecret{SecretAccessKey: "old", SessionToken: "tok"}
	got := MergeSecret(KindS3, ProviderConfig{AuthMode: AuthAccessKey}, prev, ProviderSecret{})
	if got.SecretAccessKey != "old" || got.SessionToken != "tok" {
		t.Fatalf("an empty update keeps the stored secret: %+v", got)
	}
	got = MergeSecret(KindS3, ProviderConfig{AuthMode: AuthAccessKey}, prev, ProviderSecret{SecretAccessKey: "new"})
	if got.SecretAccessKey != "new" {
		t.Fatalf("a new secret replaces the old one: %+v", got)
	}
	got = MergeSecret(KindS3, ProviderConfig{AuthMode: AuthDefaultChain}, prev, ProviderSecret{})
	if !got.IsZero() {
		t.Fatalf("switching to the default chain drops the stored key: %+v", got)
	}
	got = MergeSecret(KindAzure, ProviderConfig{AuthMode: AuthSAS}, ProviderSecret{AccountKey: "k"}, ProviderSecret{SASToken: "sv=1"})
	if got.AccountKey != "" || got.SASToken != "sv=1" {
		t.Fatalf("azure mode switch: %+v", got)
	}
	if f := (ProviderSecret{AccountKey: "k", SASToken: "s"}).SetFields(); strings.Join(f, ",") != "account_key,sas_token" {
		t.Fatalf("SetFields = %v", f)
	}
	if f := (ProviderSecret{}).SetFields(); f == nil || len(f) != 0 {
		t.Fatalf("SetFields of nothing must be an empty list, got %#v", f)
	}
}

// A secret printed or logged by mistake shows nothing.
func TestSecretNeverPrinted(t *testing.T) {
	sec := ProviderSecret{SecretAccessKey: "AKIA-very-secret-value"}
	for _, s := range []string{fmt.Sprint(sec), fmt.Sprintf("%v %+v %s %#v", sec, sec, sec, sec)} {
		if strings.Contains(s, "very-secret") {
			t.Fatalf("secret printed: %s", s)
		}
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "secret", sec)
	if strings.Contains(buf.String(), "very-secret") {
		t.Fatalf("secret logged: %s", buf.String())
	}
	red := Redactor(ProviderSecret{SASToken: "sv=2024&sig=abcdEFGH"})("GET https://a.blob.core.windows.net/c/k?sv=2024&sig=abcdEFGH failed; other sig=zzzz&x=1")
	if strings.Contains(red, "abcdEFGH") || strings.Contains(red, "zzzz") {
		t.Fatalf("Redactor left a signature: %s", red)
	}
}

func TestLocalRefusesEscapesAndHidesTempFiles(t *testing.T) {
	dir := t.TempDir()
	l, err := NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := l.Put(ctx, "../outside.txt", strings.NewReader("x"), 1, ""); err != nil {
		t.Fatalf("a key is confined to the directory, so this lands inside it: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "outside.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("a key escaped the storage directory")
	}
	if _, err := l.resolve(""); err == nil {
		t.Fatal("the root itself is not a key")
	}
	if err := os.WriteFile(filepath.Join(dir, ".upload-123"), []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	page, _, err := l.List(ctx, "", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range page {
		if strings.Contains(o.Key, ".upload-") {
			t.Fatalf("temporary upload listed: %s", o.Key)
		}
	}
	if err := l.Put(ctx, "attachments/e/a/f.txt", strings.NewReader("abc"), 5, ""); err == nil {
		t.Fatal("a short body must fail the upload")
	}
	if _, err := l.Stat(ctx, "attachments/e/a/f.txt"); !IsNotFound(err) {
		t.Fatalf("a failed upload must leave nothing under the key: %v", err)
	}
	put(t, l, "attachments/e1/a1/f.txt", "x")
	if err := l.Delete(ctx, "attachments/e1/a1/f.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "attachments")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("empty directories are pruned after a delete")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal("the root is never pruned")
	}
}

// GCS signs links locally with a service-account key: a V4 signature, the
// download disposition and the requested expiry. (The emulator run has no
// key; this needs no network.)
func TestGCSSignedURLWithServiceAccountKey(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	sa, _ := json.Marshal(map[string]string{
		"type": "service_account", "project_id": "p", "private_key_id": "1", "private_key": string(pemKey),
		"client_email": "bb@p.iam.gserviceaccount.com", "client_id": "1", "token_uri": "https://oauth2.googleapis.com/token",
	})
	cfg, sec, err := Normalize(KindGCS, ProviderConfig{Bucket: "bb-mail"}, ProviderSecret{ServiceAccountJSON: string(sa)})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ProjectID != "p" {
		t.Fatalf("project ID is taken from the key: %+v", cfg)
	}
	p, err := Build(context.Background(), KindGCS, cfg, sec, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	link, err := p.SignedURL(context.Background(), "attachments/e/a/Q1 report.pdf", 15*time.Minute, "Q1 report.pdf")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Host != "storage.googleapis.com" || u.Path != "/bb-mail/attachments/e/a/Q1 report.pdf" || q.Get("X-Goog-Algorithm") != "GOOG4-RSA-SHA256" ||
		q.Get("X-Goog-Expires") != "900" || !strings.Contains(q.Get("response-content-disposition"), "Q1 report.pdf") {
		t.Fatalf("signed URL %s", link)
	}
	// The signature verifies with the key's public half over the string to
	// sign rebuilt from the link's own parameters.
	stamp, err := time.Parse("20060102T150405Z", q.Get("X-Goog-Date"))
	if err != nil {
		t.Fatal(err)
	}
	_, toSign := gcsSigningRequest("https", u.Host, "bb-mail", "attachments/e/a/Q1 report.pdf", "bb@p.iam.gserviceaccount.com", stamp, 900*time.Second,
		map[string]string{"response-content-disposition": q.Get("response-content-disposition"), "response-content-type": q.Get("response-content-type")})
	sig, err := hex.DecodeString(q.Get("X-Goog-Signature"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(toSign))
	if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
		t.Fatalf("signature does not verify: %v", err)
	}
}

// The canonical request and string to sign follow Google's V4 signing
// process exactly (checked against the documented layout, written out by
// hand here).
func TestGCSV4CanonicalRequest(t *testing.T) {
	now := time.Date(2026, 12, 24, 1, 2, 3, 0, time.UTC)
	link, toSign := gcsSigningRequest("https", "storage.googleapis.com", "bb-mail", "attachments/e/a/Q1 report.pdf",
		"bb@p.iam.gserviceaccount.com", now, 15*time.Minute, map[string]string{"response-content-type": "application/octet-stream"})
	query := "X-Goog-Algorithm=GOOG4-RSA-SHA256" +
		"&X-Goog-Credential=bb%40p.iam.gserviceaccount.com%2F20261224%2Fauto%2Fstorage%2Fgoog4_request" +
		"&X-Goog-Date=20261224T010203Z&X-Goog-Expires=900&X-Goog-SignedHeaders=host" +
		"&response-content-type=application%2Foctet-stream"
	if want := "https://storage.googleapis.com/bb-mail/attachments/e/a/Q1%20report.pdf?" + query; link != want {
		t.Fatalf("link\n got %s\nwant %s", link, want)
	}
	canonical := "GET\n/bb-mail/attachments/e/a/Q1%20report.pdf\n" + query + "\nhost:storage.googleapis.com\n\nhost\nUNSIGNED-PAYLOAD"
	sum := sha256.Sum256([]byte(canonical))
	if want := "GOOG4-RSA-SHA256\n20261224T010203Z\n20261224/auto/storage/goog4_request\n" + hex.EncodeToString(sum[:]); toSign != want {
		t.Fatalf("string to sign\n got %q\nwant %q", toSign, want)
	}
}

// fakeSource feeds Manager.Reload.
type fakeSource struct {
	recs []Record
	err  error
}

func (f *fakeSource) LoadProviders(context.Context) ([]Record, error) { return f.recs, f.err }

func TestManagerReload(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	src := &fakeSource{recs: []Record{
		{ID: a, Kind: KindLocal, Config: ProviderConfig{Path: t.TempDir()}, Active: true, Trusted: true},
		{ID: b, Kind: KindLocal, Config: ProviderConfig{Path: t.TempDir()}, Trusted: true},
	}}
	m := NewManager(src, nil)
	if _, _, err := m.Active(); !errors.Is(err, ErrNoActiveProvider) {
		t.Fatalf("before Reload: %v", err)
	}
	if err := m.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	id, pa, err := m.Active()
	if err != nil || id != a {
		t.Fatalf("Active = %s, %v", id, err)
	}
	if len(m.IDs()) != 2 {
		t.Fatalf("IDs = %v", m.IDs())
	}
	pb, err := m.Provider(b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Provider(uuid.New()); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("unknown provider: %v", err)
	}

	// Activation moves; unchanged settings keep their client.
	src.recs[0].Active, src.recs[1].Active = false, true
	if err := m.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if id, p, _ := m.Active(); id != b || p != pb {
		t.Fatalf("after activation: active %s, same client %v", id, p == pb)
	}
	if p, _ := m.Provider(a); p != pa {
		t.Fatal("an unchanged provider must keep its client")
	}

	// A provider whose new settings cannot be built keeps its old client.
	src.recs[0].Kind, src.recs[0].Config = KindMinIO, ProviderConfig{}
	if err := m.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p, err := m.Provider(a); err != nil || p != pa {
		t.Fatalf("failed rebuild: %v, kept %v", err, p == pa)
	}
	var sawErr bool
	for _, s := range m.Statuses() {
		sawErr = sawErr || (s.ID == a && s.Err == nil)
	}
	if !sawErr {
		t.Fatal("a provider that still serves must report healthy")
	}

	// A provider removed from the database leaves the registry.
	src.recs = src.recs[1:]
	if err := m.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Provider(a); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("removed provider still registered: %v", err)
	}

	// A failing source leaves everything as it was.
	src.err = errors.New("db down")
	if err := m.Reload(context.Background()); err == nil {
		t.Fatal("Reload must report a source failure")
	}
	if id, _, err := m.Active(); err != nil || id != b {
		t.Fatalf("after failed reload: %s %v", id, err)
	}
}

// The default credential chain builds without credentials present; the
// lookup happens on the first request.
func TestS3DefaultChainBuilds(t *testing.T) {
	cfg, sec, err := Normalize(KindS3, ProviderConfig{Region: "us-east-1", Bucket: "bb-mail", AuthMode: AuthDefaultChain}, ProviderSecret{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Build(context.Background(), KindS3, cfg, sec, BuildOptions{}); err != nil {
		t.Fatal(err)
	}
}
