package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

// Authentication modes.
const (
	AuthAccessKey         = "access_key"         // minio, s3, r2: access key ID and secret (and an optional session token)
	AuthDefaultChain      = "default_chain"      // s3: environment, shared config files, then the instance/task/web-identity role
	AuthSharedKey         = "shared_key"         // azure: storage account name and key
	AuthSAS               = "sas"                // azure: a SAS token
	AuthConnectionString  = "connection_string"  // azure: a connection string
	AuthDefaultCredential = "default_credential" // azure: azidentity DefaultAzureCredential (managed identity, workload identity, environment)
	AuthServiceAccount    = "service_account"    // gcs: a service-account JSON key
	AuthADC               = "adc"                // gcs: Application Default Credentials (workload identity, metadata server, gcloud)
	AuthNone              = "none"               // gcs: no credentials, for a local emulator given as endpoint
)

// Addressing styles for the S3-compatible kinds.
const (
	AddressingAuto    = "auto"
	AddressingPath    = "path"
	AddressingVirtual = "virtual"
)

// ProviderConfig is the non-secret part of a provider's settings. It is
// stored as plain JSON and returned by the admin API.
type ProviderConfig struct {
	// Bucket is the bucket (S3, R2, MinIO, GCS) or container (Azure).
	Bucket string `json:"bucket,omitempty"`
	// Endpoint overrides the provider's default endpoint: host[:port] or a
	// URL for the S3-compatible kinds (required for minio), the blob service
	// URL for Azure, the JSON API base URL for GCS.
	Endpoint string `json:"endpoint,omitempty"`
	// Region is the S3 region (required for s3). R2 always signs for "auto".
	Region string `json:"region,omitempty"`
	// UseSSL selects https for an S3-compatible endpoint given as host:port.
	UseSSL bool `json:"use_ssl,omitempty"`
	// Addressing is path, virtual or auto (S3-compatible kinds).
	Addressing string `json:"addressing,omitempty"`
	// AuthMode is one of the Auth* constants allowed for the kind.
	AuthMode string `json:"auth_mode,omitempty"`
	// AccessKeyID identifies the key (minio, s3, r2); its secret is in
	// ProviderSecret.
	AccessKeyID string `json:"access_key_id,omitempty"`
	// AccountID is the Cloudflare account ID (r2).
	AccountID string `json:"account_id,omitempty"`
	// Jurisdiction is the R2 jurisdiction: "" (default), "eu" or "fedramp".
	Jurisdiction string `json:"jurisdiction,omitempty"`
	// AccountName is the storage account (azure).
	AccountName string `json:"account_name,omitempty"`
	// ProjectID is the Google Cloud project; only needed to create the
	// bucket (gcs).
	ProjectID string `json:"project_id,omitempty"`
	// Path is the directory objects are stored in (local).
	Path string `json:"path,omitempty"`
	// CreateBucket creates a missing bucket on validation. It needs the
	// create permission, which a least-privilege key does not hold.
	CreateBucket bool `json:"create_bucket,omitempty"`
}

// ProviderSecret is the secret part of a provider's settings. It is stored
// encrypted, never returned by the API and never logged.
type ProviderSecret struct {
	SecretAccessKey    string `json:"secret_access_key,omitempty"`
	SessionToken       string `json:"session_token,omitempty"`
	AccountKey         string `json:"account_key,omitempty"`
	SASToken           string `json:"sas_token,omitempty"`
	ConnectionString   string `json:"connection_string,omitempty"`
	ServiceAccountJSON string `json:"service_account_json,omitempty"`
}

// String keeps a secret out of fmt output even if one is printed by mistake.
func (ProviderSecret) String() string { return "[redacted]" }

// LogValue keeps a secret out of structured logs.
func (ProviderSecret) LogValue() slog.Value { return slog.StringValue("[redacted]") }

// GoString redacts the secret from %#v as well.
func (ProviderSecret) GoString() string { return "storage.ProviderSecret{[redacted]}" }

// SetFields lists the secret fields that hold a value, for the API's "set"
// indicators.
func (s ProviderSecret) SetFields() []string {
	var out []string
	add := func(name, v string) {
		if v != "" {
			out = append(out, name)
		}
	}
	add("secret_access_key", s.SecretAccessKey)
	add("session_token", s.SessionToken)
	add("account_key", s.AccountKey)
	add("sas_token", s.SASToken)
	add("connection_string", s.ConnectionString)
	add("service_account_json", s.ServiceAccountJSON)
	if out == nil {
		out = []string{}
	}
	return out
}

// IsZero reports whether no secret field is set.
func (s ProviderSecret) IsZero() bool { return s == ProviderSecret{} }

// MergeSecret returns next with every empty field taken from prev: an update
// that leaves a secret out keeps the stored one. The result is then pruned to
// the fields the kind and auth mode use, so switching modes drops the old
// credential rather than keeping it around unused.
func MergeSecret(kind string, cfg ProviderConfig, prev, next ProviderSecret) ProviderSecret {
	pick := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	out := ProviderSecret{
		SecretAccessKey:    pick(next.SecretAccessKey, prev.SecretAccessKey),
		SessionToken:       pick(next.SessionToken, prev.SessionToken),
		AccountKey:         pick(next.AccountKey, prev.AccountKey),
		SASToken:           pick(next.SASToken, prev.SASToken),
		ConnectionString:   pick(next.ConnectionString, prev.ConnectionString),
		ServiceAccountJSON: pick(next.ServiceAccountJSON, prev.ServiceAccountJSON),
	}
	return PruneSecret(kind, cfg, out)
}

// PruneSecret keeps only the secret fields the kind and auth mode use.
func PruneSecret(kind string, cfg ProviderConfig, s ProviderSecret) ProviderSecret {
	var out ProviderSecret
	switch kind {
	case KindMinIO, KindR2:
		out.SecretAccessKey, out.SessionToken = s.SecretAccessKey, s.SessionToken
	case KindS3:
		if cfg.AuthMode == AuthAccessKey {
			out.SecretAccessKey, out.SessionToken = s.SecretAccessKey, s.SessionToken
		}
	case KindAzure:
		switch cfg.AuthMode {
		case AuthSharedKey:
			out.AccountKey = s.AccountKey
		case AuthSAS:
			out.SASToken = s.SASToken
		case AuthConnectionString:
			out.ConnectionString = s.ConnectionString
		}
	case KindGCS:
		if cfg.AuthMode == AuthServiceAccount {
			out.ServiceAccountJSON = s.ServiceAccountJSON
		}
	}
	return out
}

// ValidationError is a configuration a provider cannot be built from. Its
// message names the field and is safe to show.
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

func invalid(format string, args ...any) error {
	return &ValidationError{Msg: fmt.Sprintf(format, args...)}
}

// IsValidationError reports whether err is a *ValidationError.
func IsValidationError(err error) bool {
	var v *ValidationError
	return errors.As(err, &v)
}

var (
	s3BucketRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	azureBucketRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9]|-[a-z0-9]){2,62}$`)
	gcsBucketRE   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,61}[a-z0-9]$`)
	r2AccountRE   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	azureAcctRE   = regexp.MustCompile(`^[a-z0-9]{3,24}$`)
	regionRE      = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
)

// Normalize trims the configuration, fills defaults and checks it, with
// the secret, for kind. It returns the normalized configuration and secret
// (pruned to the fields the auth mode uses). A missing required secret is
// an error unless requireSecret is false (an update that keeps the stored
// one is checked after the merge).
func Normalize(kind string, cfg ProviderConfig, sec ProviderSecret) (ProviderConfig, ProviderSecret, error) {
	trim := func(s *string) { *s = strings.TrimSpace(*s) }
	for _, f := range []*string{&cfg.Bucket, &cfg.Endpoint, &cfg.Region, &cfg.Addressing, &cfg.AuthMode,
		&cfg.AccessKeyID, &cfg.AccountID, &cfg.Jurisdiction, &cfg.AccountName, &cfg.ProjectID, &cfg.Path} {
		trim(f)
	}
	sec.SASToken = strings.TrimPrefix(strings.TrimSpace(sec.SASToken), "?")
	sec.ConnectionString = strings.TrimSpace(sec.ConnectionString)
	sec.ServiceAccountJSON = strings.TrimSpace(sec.ServiceAccountJSON)

	switch kind {
	case KindMinIO, KindS3, KindR2:
		return normalizeS3(kind, cfg, sec)
	case KindAzure:
		return normalizeAzure(cfg, sec)
	case KindGCS:
		return normalizeGCS(cfg, sec)
	case KindLocal:
		if cfg.Path == "" {
			return cfg, sec, invalid("path is required")
		}
		if strings.ContainsRune(cfg.Path, 0) {
			return cfg, sec, invalid("path is not valid")
		}
		cfg.Path = filepath.Clean(cfg.Path)
		if cfg.Path == "/" {
			return cfg, sec, invalid("path must not be the filesystem root")
		}
		return ProviderConfig{Path: cfg.Path}, ProviderSecret{}, nil
	default:
		return cfg, sec, invalid("unknown provider kind %q", kind)
	}
}

func normalizeS3(kind string, cfg ProviderConfig, sec ProviderSecret) (ProviderConfig, ProviderSecret, error) {
	cfg.Bucket = strings.ToLower(cfg.Bucket)
	if !s3BucketRE.MatchString(cfg.Bucket) || strings.Contains(cfg.Bucket, "..") || net.ParseIP(cfg.Bucket) != nil {
		return cfg, sec, invalid("bucket must be 3-63 lowercase letters, digits, dots or hyphens, starting and ending with a letter or digit")
	}
	if cfg.Addressing == "" {
		cfg.Addressing = AddressingAuto
	}
	switch cfg.Addressing {
	case AddressingAuto, AddressingPath, AddressingVirtual:
	default:
		return cfg, sec, invalid("addressing must be auto, path or virtual")
	}
	if cfg.Endpoint != "" {
		host, secure, err := parseS3Endpoint(cfg.Endpoint, cfg.UseSSL)
		if err != nil {
			return cfg, sec, err
		}
		cfg.Endpoint, cfg.UseSSL = host, secure
	}
	cfg.Region = strings.ToLower(cfg.Region)
	if cfg.Region != "" && !regionRE.MatchString(cfg.Region) {
		return cfg, sec, invalid("region is not valid")
	}
	switch kind {
	case KindMinIO:
		if cfg.Endpoint == "" {
			return cfg, sec, invalid("endpoint is required")
		}
		cfg.AuthMode = AuthAccessKey
	case KindS3:
		if cfg.Region == "" {
			return cfg, sec, invalid("region is required")
		}
		if cfg.AuthMode == "" {
			cfg.AuthMode = AuthAccessKey
		}
		if cfg.AuthMode != AuthAccessKey && cfg.AuthMode != AuthDefaultChain {
			return cfg, sec, invalid("auth_mode must be access_key or default_chain")
		}
		if cfg.Endpoint == "" {
			cfg.UseSSL = true
		}
	case KindR2:
		cfg.AccountID = strings.ToLower(cfg.AccountID)
		if !r2AccountRE.MatchString(cfg.AccountID) {
			return cfg, sec, invalid("account_id must be the 32-character Cloudflare account ID")
		}
		switch cfg.Jurisdiction {
		case "", "eu", "fedramp":
		default:
			return cfg, sec, invalid("jurisdiction must be empty, eu or fedramp")
		}
		cfg.AuthMode = AuthAccessKey
		cfg.Region = "auto"
		if cfg.Endpoint == "" {
			cfg.UseSSL = true
		}
	}
	if cfg.AuthMode == AuthAccessKey {
		if cfg.AccessKeyID == "" {
			return cfg, sec, invalid("access_key_id is required")
		}
		if sec.SecretAccessKey == "" {
			return cfg, sec, invalid("secret_access_key is required")
		}
	} else {
		cfg.AccessKeyID = ""
	}
	return keepFields(cfg, "bucket", "endpoint", "region", "use_ssl", "addressing", "auth_mode", "access_key_id",
			"account_id", "jurisdiction", "create_bucket"),
		PruneSecret(kind, cfg, sec), nil
}

// parseS3Endpoint accepts host[:port] or an http(s) URL with no path.
func parseS3Endpoint(raw string, useSSL bool) (string, bool, error) {
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return "", false, invalid("endpoint must be host[:port] or an http(s) URL")
		}
		if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil || u.Fragment != "" {
			return "", false, invalid("endpoint must not have a path, query or credentials")
		}
		return u.Host, u.Scheme == "https", nil
	}
	if strings.ContainsAny(raw, "/?#@ ") {
		return "", false, invalid("endpoint must be host[:port] or an http(s) URL")
	}
	return raw, useSSL, nil
}

func normalizeAzure(cfg ProviderConfig, sec ProviderSecret) (ProviderConfig, ProviderSecret, error) {
	if !azureBucketRE.MatchString(cfg.Bucket) {
		return cfg, sec, invalid("container must be 3-63 lowercase letters, digits or single hyphens, starting with a letter or digit")
	}
	if cfg.AuthMode == "" {
		cfg.AuthMode = AuthSharedKey
	}
	if cfg.Endpoint != "" {
		u, err := url.Parse(cfg.Endpoint)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" {
			return cfg, sec, invalid("endpoint must be the blob service URL, e.g. https://account.blob.core.windows.net")
		}
		cfg.Endpoint = strings.TrimRight(u.String(), "/")
	}
	switch cfg.AuthMode {
	case AuthSharedKey, AuthSAS, AuthDefaultCredential:
		cfg.AccountName = strings.ToLower(cfg.AccountName)
		if !azureAcctRE.MatchString(cfg.AccountName) && (cfg.Endpoint == "" || cfg.AccountName == "") {
			return cfg, sec, invalid("account_name must be the 3-24 character storage account name")
		}
		if cfg.AuthMode == AuthSharedKey && sec.AccountKey == "" {
			return cfg, sec, invalid("account_key is required")
		}
		if cfg.AuthMode == AuthSAS && sec.SASToken == "" {
			return cfg, sec, invalid("sas_token is required")
		}
	case AuthConnectionString:
		if sec.ConnectionString == "" {
			return cfg, sec, invalid("connection_string is required")
		}
		if _, err := parseAzureConnectionString(sec.ConnectionString); err != nil {
			return cfg, sec, err
		}
		cfg.AccountName, cfg.Endpoint = "", ""
	default:
		return cfg, sec, invalid("auth_mode must be shared_key, sas, connection_string or default_credential")
	}
	return keepFields(cfg, "bucket", "endpoint", "auth_mode", "account_name", "create_bucket"),
		PruneSecret(KindAzure, cfg, sec), nil
}

func normalizeGCS(cfg ProviderConfig, sec ProviderSecret) (ProviderConfig, ProviderSecret, error) {
	if !gcsBucketRE.MatchString(cfg.Bucket) || strings.HasPrefix(cfg.Bucket, "goog") || strings.Contains(cfg.Bucket, "google") {
		return cfg, sec, invalid("bucket must be 3-63 lowercase letters, digits, dots, hyphens or underscores, starting and ending with a letter or digit")
	}
	if cfg.AuthMode == "" {
		cfg.AuthMode = AuthServiceAccount
	}
	switch cfg.AuthMode {
	case AuthServiceAccount:
		if sec.ServiceAccountJSON == "" {
			return cfg, sec, invalid("service_account_json is required")
		}
		var key struct {
			Type        string `json:"type"`
			ClientEmail string `json:"client_email"`
			PrivateKey  string `json:"private_key"`
			ProjectID   string `json:"project_id"`
		}
		if err := json.Unmarshal([]byte(sec.ServiceAccountJSON), &key); err != nil || key.Type != "service_account" || key.ClientEmail == "" || key.PrivateKey == "" {
			return cfg, sec, invalid("service_account_json must be a service-account JSON key")
		}
		if cfg.ProjectID == "" {
			cfg.ProjectID = key.ProjectID
		}
	case AuthADC:
	case AuthNone:
		if cfg.Endpoint == "" {
			return cfg, sec, invalid("auth_mode none is only for an emulator; set its endpoint")
		}
	default:
		return cfg, sec, invalid("auth_mode must be service_account or adc")
	}
	if cfg.Endpoint != "" {
		u, err := url.Parse(cfg.Endpoint)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" {
			return cfg, sec, invalid("endpoint must be an http(s) URL")
		}
		cfg.Endpoint = strings.TrimRight(u.String(), "/")
	}
	if cfg.CreateBucket && cfg.ProjectID == "" {
		return cfg, sec, invalid("project_id is required to create the bucket")
	}
	return keepFields(cfg, "bucket", "endpoint", "auth_mode", "project_id", "create_bucket"),
		PruneSecret(KindGCS, cfg, sec), nil
}

// keepFields zeroes every field of cfg not named, so a kind's stored config
// carries only what it uses.
func keepFields(cfg ProviderConfig, names ...string) ProviderConfig {
	keep := map[string]bool{}
	for _, n := range names {
		keep[n] = true
	}
	var out ProviderConfig
	if keep["bucket"] {
		out.Bucket = cfg.Bucket
	}
	if keep["endpoint"] {
		out.Endpoint = cfg.Endpoint
	}
	if keep["region"] {
		out.Region = cfg.Region
	}
	if keep["use_ssl"] {
		out.UseSSL = cfg.UseSSL
	}
	if keep["addressing"] {
		out.Addressing = cfg.Addressing
	}
	if keep["auth_mode"] {
		out.AuthMode = cfg.AuthMode
	}
	if keep["access_key_id"] {
		out.AccessKeyID = cfg.AccessKeyID
	}
	if keep["account_id"] {
		out.AccountID = cfg.AccountID
	}
	if keep["jurisdiction"] {
		out.Jurisdiction = cfg.Jurisdiction
	}
	if keep["account_name"] {
		out.AccountName = cfg.AccountName
	}
	if keep["project_id"] {
		out.ProjectID = cfg.ProjectID
	}
	if keep["path"] {
		out.Path = cfg.Path
	}
	if keep["create_bucket"] {
		out.CreateBucket = cfg.CreateBucket
	}
	return out
}

// r2Host is the S3 API host of an R2 account.
func r2Host(cfg ProviderConfig) string {
	if cfg.Jurisdiction != "" {
		return cfg.AccountID + "." + cfg.Jurisdiction + ".r2.cloudflarestorage.com"
	}
	return cfg.AccountID + ".r2.cloudflarestorage.com"
}

// s3Host is the host the S3 client connects to.
func s3Host(kind string, cfg ProviderConfig) string {
	if cfg.Endpoint != "" {
		return cfg.Endpoint
	}
	switch kind {
	case KindR2:
		return r2Host(cfg)
	case KindS3:
		return "s3." + cfg.Region + ".amazonaws.com"
	}
	return ""
}

// Hosts returns the hosts (without ports) a provider built from cfg and sec
// connects to for data. The admin API checks each with the SSRF guard
// before it saves the settings; the guarded dialer checks again on every
// connection.
func Hosts(kind string, cfg ProviderConfig, sec ProviderSecret) []string {
	var raw string
	switch kind {
	case KindMinIO, KindS3, KindR2:
		raw = s3Host(kind, cfg)
	case KindAzure:
		raw = azureServiceURL(cfg, sec)
	case KindGCS:
		raw = cfg.Endpoint
		if raw == "" {
			raw = "https://storage.googleapis.com"
		}
	default:
		return nil
	}
	if raw == "" {
		return nil
	}
	if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil {
			return []string{u.Hostname()}
		}
		return nil
	}
	if h, _, err := net.SplitHostPort(raw); err == nil {
		return []string{h}
	}
	return []string{raw}
}

// Build constructs the provider for kind from a normalized configuration.
// It does no I/O beyond reading local credential files; ValidateBucket and
// Probe reach the provider.
func Build(ctx context.Context, kind string, cfg ProviderConfig, sec ProviderSecret, opts BuildOptions) (Provider, error) {
	switch kind {
	case KindMinIO, KindS3, KindR2:
		return newS3Provider(kind, cfg, sec, opts)
	case KindAzure:
		return newAzureProvider(cfg, sec, opts)
	case KindGCS:
		return newGCSProvider(ctx, cfg, sec, opts)
	case KindLocal:
		return NewLocal(cfg.Path)
	default:
		return nil, invalid("unknown provider kind %q", kind)
	}
}
