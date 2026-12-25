package config

import (
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/spf13/viper"
)

type Config struct {
	Server            ServerConfig            `mapstructure:"server"`
	Database          DatabaseConfig          `mapstructure:"database"`
	Redis             RedisConfig             `mapstructure:"redis"`
	MinIO             MinIOConfig             `mapstructure:"minio"`
	Storage           StorageConfig           `mapstructure:"storage"`
	JWT               JWTConfig               `mapstructure:"jwt"`
	SMTP              SMTPConfig              `mapstructure:"smtp"`
	Mailer            MailerConfig            `mapstructure:"mailer"`
	SSO               SSOConfig               `mapstructure:"sso"`
	CORS              CORSConfig              `mapstructure:"cors"`
	RateLimit         RateLimitConfig         `mapstructure:"rate_limit"`
	Lockout           LockoutConfig           `mapstructure:"lockout"`
	Password          PasswordConfig          `mapstructure:"password_policy"`
	Defaults          DefaultsConfig          `mapstructure:"defaults"`
	EmailVerification EmailVerificationConfig `mapstructure:"email_verification"`
	Logging           LoggingConfig           `mapstructure:"logging"`
	Metrics           MetricsConfig           `mapstructure:"metrics"`
	Workers           WorkersConfig           `mapstructure:"workers"`
	Encryption        EncryptionConfig        `mapstructure:"encryption"`
	Demo              DemoConfig              `mapstructure:"demo"`
	AuthCookie        CookieConfig            `mapstructure:"auth_cookie"`
	Security          SecurityConfig          `mapstructure:"security"`

	// mu guards the runtime-mutable settings groups (Password, Lockout,
	// Defaults, EmailVerification) that PUT /admin/platform updates while
	// request handlers and services read them concurrently. Readers must use
	// the accessors below; the writer applies changes via WriteLocked.
	mu sync.RWMutex
}

// PasswordPolicy returns a consistent snapshot of the password policy.
func (c *Config) PasswordPolicy() PasswordConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Password
}

// LockoutPolicy returns a consistent snapshot of the account-lockout policy.
func (c *Config) LockoutPolicy() LockoutConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Lockout
}

// RuntimeDefaults returns a consistent snapshot of the defaults/limits group.
func (c *Config) RuntimeDefaults() DefaultsConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Defaults
}

// EmailVerificationEnabled reports whether new users must verify their email.
func (c *Config) EmailVerificationEnabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.EmailVerification.Enabled
}

// DemoEnabled reports whether the public demo (try-it) inbox is active.
func (c *Config) DemoEnabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Demo.Enabled
}

// DemoConfigured reports whether the demo assignment/user IDs are set. The
// admin toggle has no effect until they are, so the UI surfaces this.
func (c *Config) DemoConfigured() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Demo.AssignmentID != "" && c.Demo.UserID != ""
}

// WriteLocked applies fn under the write lock so the runtime-mutable groups
// update atomically with respect to readers. fn must not call the read
// accessors above, as it already holds the lock.
func (c *Config) WriteLocked(fn func(*Config)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fn(c)
}

// EncryptionConfig holds the key for encrypting sensitive data at rest (DB).
type EncryptionConfig struct {
	// Key must be exactly 32 bytes (hex-encoded = 64 chars) for AES-256-GCM.
	Key string `mapstructure:"key"`
}

// DemoConfig powers the public "try it" inbox on the landing page. Off by
// default: the public endpoints only activate when Enabled is true and a demo
// AssignmentID + UserID (provisioned by the operator) are set. Demo inboxes are
// created under that user/assignment with a short TTL.
type DemoConfig struct {
	Enabled      bool          `mapstructure:"enabled"`
	AssignmentID string        `mapstructure:"assignment_id"`
	UserID       string        `mapstructure:"user_id"`
	TTL          time.Duration `mapstructure:"ttl"`
	// MaxInboxes caps the demo user's active inboxes; creating one past the
	// cap expires the oldest. The demo user is exempt from the per-user cap.
	MaxInboxes int `mapstructure:"max_inboxes"`
}

type ServerConfig struct {
	Port            int           `mapstructure:"port"`
	BaseURL         string        `mapstructure:"base_url"`
	FrontendURL     string        `mapstructure:"frontend_url"`
	ReadTimeout     time.Duration `mapstructure:"read_timeout"`
	WriteTimeout    time.Duration `mapstructure:"write_timeout"`
	IdleTimeout     time.Duration `mapstructure:"idle_timeout"`
	ShutdownTimeout time.Duration `mapstructure:"shutdown_timeout"`
	MaxBodySize     int64         `mapstructure:"max_body_size"`
}

type DatabaseConfig struct {
	URL             string        `mapstructure:"url"`
	MaxOpenConns    int           `mapstructure:"max_open_conns"`
	MaxIdleConns    int           `mapstructure:"max_idle_conns"`
	ConnMaxLifetime time.Duration `mapstructure:"conn_max_lifetime"`
	// StatementTimeout cancels any statement of the API's requests and of
	// smtpd that runs longer (PostgreSQL's statement_timeout); 0 leaves the
	// server's default.
	StatementTimeout time.Duration `mapstructure:"statement_timeout"`
	// WorkerStatementTimeout is the limit for each statement of the API's
	// background workers (cleanup, retention, analytics and admin stats, the
	// storage mover and deletion queue, the orphan sweep, invite expiry, DNS
	// recheck, webhook maintenance). They work in batches, so each statement
	// is short (under a second on 600,000 emails); the default, 5 minutes,
	// only stops a statement that is stuck. 0 means no limit.
	WorkerStatementTimeout time.Duration `mapstructure:"worker_statement_timeout"`
	// ReportsMaxConns sizes the API's reports pool, which serves the heavy
	// read endpoints (analytics ranges and their export, the audit log and
	// its export, admin system stats, stored files and storage usage) so
	// they cannot take the main pool's connections.
	ReportsMaxConns int `mapstructure:"reports_max_conns"`
	// ReportsStatementTimeout limits each statement of a report, and the
	// whole report request (waiting for a reports connection included).
	ReportsStatementTimeout time.Duration `mapstructure:"reports_statement_timeout"`
}

type RedisConfig struct {
	URL        string `mapstructure:"url"`
	MaxRetries int    `mapstructure:"max_retries"`
}

type MinIOConfig struct {
	// json tags must match the keys persisted in system_config ("storage"), set
	// by the setup wizard and the admin storage editor. Without them, LoadFromDB's
	// json.Unmarshal silently drops AccessKey/SecretKey/UseSSL (the underscore keys
	// do not case-fold to the Go field names), so DB-stored storage credentials
	// would load empty at boot.
	Endpoint  string `mapstructure:"endpoint" json:"endpoint"`
	AccessKey string `mapstructure:"access_key" json:"access_key"`
	SecretKey string `mapstructure:"secret_key" json:"secret_key"`
	Bucket    string `mapstructure:"bucket" json:"bucket"`
	UseSSL    bool   `mapstructure:"use_ssl" json:"use_ssl"`
}

// StorageConfig holds the process-level object-storage settings. The
// providers themselves are configured in the database (admin API and setup
// wizard); minio: is the bootstrap provider of existing installs.
type StorageConfig struct {
	// SignedLinks lets GET /emails/{id}/attachments/{id} answer with a
	// provider-signed, time-limited download link when the attachment's
	// provider can issue one. Off, it always answers with the API's
	// streaming endpoint (/content), for buckets browsers cannot reach.
	SignedLinks bool `mapstructure:"signed_links"`
	// MoveConcurrency is the default number of files a move between
	// providers copies at once (1-32); each move may choose its own.
	MoveConcurrency int `mapstructure:"move_concurrency"`
	// MoveSourceSafetyWindow is the least time a moved file's source copy
	// is kept before it is deleted, so downloads that started on it (a
	// stream, or a signed link issued just before the move) still finish.
	// It is raised to the signed-link lifetime plus a minute when shorter.
	MoveSourceSafetyWindow time.Duration `mapstructure:"move_source_safety_window"`
}

type JWTConfig struct {
	Secret     string        `mapstructure:"secret"`
	AccessTTL  time.Duration `mapstructure:"access_ttl"`
	RefreshTTL time.Duration `mapstructure:"refresh_ttl"`
	// RefreshReuseGrace is how long after a refresh token is rotated a repeat
	// of that same token, from the same client, is still answered (from the
	// session that replaced it) instead of being treated as theft. Browsers
	// legitimately send one refresh cookie twice when two tabs load at once
	// or a session is restored. 0 disables the grace window; values above
	// MaxRefreshReuseGrace are capped. See RefreshGrace.
	RefreshReuseGrace time.Duration `mapstructure:"refresh_reuse_grace"`
}

// MaxRefreshReuseGrace bounds jwt.refresh_reuse_grace. The window exists for
// requests that were already in flight when the token rotated; anything much
// longer only widens the time a copied token stays useful.
const MaxRefreshReuseGrace = time.Minute

// RefreshGrace returns the effective refresh-token reuse grace window:
// never negative and never above MaxRefreshReuseGrace.
func (j JWTConfig) RefreshGrace() time.Duration {
	switch {
	case j.RefreshReuseGrace <= 0:
		return 0
	case j.RefreshReuseGrace > MaxRefreshReuseGrace:
		return MaxRefreshReuseGrace
	}
	return j.RefreshReuseGrace
}

// CookieConfig controls the httpOnly refresh-token cookie issued to browser
// clients that opt into cookie mode on the auth endpoints.
type CookieConfig struct {
	// SameSite is "lax" (default), "strict", or "none". Use "none" only when
	// the frontend and API are served from unrelated domains; it forces the
	// Secure attribute, so it requires HTTPS.
	SameSite string `mapstructure:"same_site"`
}

type SMTPConfig struct {
	Listen    string `mapstructure:"listen"`
	Hostname  string `mapstructure:"hostname"`
	MaxSize   int64  `mapstructure:"max_size"`
	QueueSize int    `mapstructure:"queue_size"`
	Workers   int    `mapstructure:"workers"`
	TLSCert   string `mapstructure:"tls_cert"`
	TLSKey    string `mapstructure:"tls_key"`

	// Connection limits.
	MaxConnections      int           `mapstructure:"max_connections"`        // concurrent sessions, all clients
	MaxConnectionsPerIP int           `mapstructure:"max_connections_per_ip"` // concurrent sessions per client IP
	IdleTimeout         time.Duration `mapstructure:"idle_timeout"`           // max wait for the next command
	DataTimeout         time.Duration `mapstructure:"data_timeout"`           // max duration of one DATA transfer
	SessionTimeout      time.Duration `mapstructure:"session_timeout"`        // max lifetime of a connection
	MaxCommands         int           `mapstructure:"max_commands"`           // commands per session
	MaxRecipients       int           `mapstructure:"max_recipients"`         // RCPT TO per message

	// Protocol limits.
	MaxCommandLine int    `mapstructure:"max_command_line"` // bytes incl. CRLF (RFC 5321 says 512; lenient)
	MaxDataLine    int    `mapstructure:"max_data_line"`    // bytes incl. CRLF (RFC 5321 says 1000; lenient)
	BareLFPolicy   string `mapstructure:"bare_lf_policy"`   // "normalize" (default) or "reject"

	// MIME limits, enforced by a linear pre-scan before the message is
	// accepted, and a time budget for the full parse.
	MaxMIMEDepth int           `mapstructure:"max_mime_depth"`
	MaxMIMEParts int           `mapstructure:"max_mime_parts"`
	ParseTimeout time.Duration `mapstructure:"parse_timeout"`
	ParseWorkers int           `mapstructure:"parse_workers"` // 0 = number of CPUs

	// QueueMaxBytes bounds the total size of accepted messages waiting to be
	// processed; beyond it new messages get 451 (try later).
	QueueMaxBytes int64 `mapstructure:"queue_max_bytes"`

	// Per-inbox storage limits, checked at RCPT and DATA and again at store.
	MaxEmailsPerInbox int   `mapstructure:"max_emails_per_inbox"`
	MaxInboxBytes     int64 `mapstructure:"max_inbox_bytes"`

	// Durable spool: messages are written here (fsynced) before 250 is sent
	// and removed once stored, so an accepted message survives a crash or a
	// database outage. Retried every SpoolRetryInterval, given up (moved to
	// <spool_dir>/failed) after SpoolMaxAge.
	SpoolDir           string        `mapstructure:"spool_dir"`
	SpoolRetryInterval time.Duration `mapstructure:"spool_retry_interval"`
	SpoolMaxAge        time.Duration `mapstructure:"spool_max_age"`

	// SPF TXT lookups used in spam scoring.
	SPFTimeout   time.Duration `mapstructure:"spf_timeout"`
	SPFCacheSize int           `mapstructure:"spf_cache_size"`
	SPFCacheTTL  time.Duration `mapstructure:"spf_cache_ttl"`
}

type MailerConfig struct {
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
	From     string `mapstructure:"from"`
	TLS      bool   `mapstructure:"tls"`
	// DialTimeout bounds the TCP connect to the relay; SendTimeout bounds the
	// whole transaction (connect, TLS, SMTP dialogue, DATA). Zero means the
	// mailer's built-in defaults (10s / 30s).
	DialTimeout time.Duration `mapstructure:"dial_timeout" json:"dial_timeout,omitempty"`
	SendTimeout time.Duration `mapstructure:"send_timeout" json:"send_timeout,omitempty"`
}

type SSOConfig struct {
	Provider     string `mapstructure:"provider" json:"provider"`
	ClientID     string `mapstructure:"client_id" json:"client_id"`
	ClientSecret string `mapstructure:"client_secret" json:"client_secret"`
	RedirectURL  string `mapstructure:"redirect_url" json:"redirect_url"`
	TenantID     string `mapstructure:"tenant_id" json:"tenant_id,omitempty"`
	IssuerURL    string `mapstructure:"issuer_url" json:"issuer_url,omitempty"`
	// Auto-provisioning
	AutoProvision   bool   `mapstructure:"auto_provision" json:"auto_provision"`
	DefaultOrgRole  string `mapstructure:"default_org_role" json:"default_org_role,omitempty"`
	DefaultTeamRole string `mapstructure:"default_team_role" json:"default_team_role,omitempty"`
	AllowedDomains  string `mapstructure:"allowed_domains" json:"allowed_domains,omitempty"` // comma-separated
}

type CORSConfig struct {
	AllowedOrigins []string `mapstructure:"allowed_origins"`
	AllowedMethods []string `mapstructure:"allowed_methods"`
	AllowedHeaders []string `mapstructure:"allowed_headers"`
	MaxAge         int      `mapstructure:"max_age"`
}

type RateLimitConfig struct {
	Enabled         bool `mapstructure:"enabled"`
	Authenticated   int  `mapstructure:"authenticated"`
	Unauthenticated int  `mapstructure:"unauthenticated"`
	Login           int  `mapstructure:"login"`
	ForgotPassword  int  `mapstructure:"forgot_password"`
	// Per-endpoint-class budgets for the public auth routes, each counted in
	// its own bucket so one class can't exhaust another (refreshing on every
	// page load used to eat the login budget).
	Register int `mapstructure:"register"` // per IP per hour
	Session  int `mapstructure:"session"`  // refresh + logout, per IP per minute
	SSO      int `mapstructure:"sso"`      // SSO redirect/callback/exchange/link, per IP per minute
	Token    int `mapstructure:"token"`    // email verification + password reset, per IP per minute
	// VerificationResend limits "resend verification email" requests, per IP
	// per hour. Each address is also limited to one mail per few minutes
	// regardless of how many IPs ask.
	VerificationResend int `mapstructure:"verification_resend"`
	// Public limits the unauthenticated read endpoints (role definitions,
	// invite preview, setup/SSO/demo status, API docs), per IP per minute,
	// in a bucket of their own.
	Public int `mapstructure:"public"`
	// StorageTest limits storage connection tests (each writes, reads and
	// deletes an object on a remote store), per IP per minute.
	StorageTest int `mapstructure:"storage_test"`
	// APIKey is the budget of each API key, per key per minute. Every key
	// has its own bucket, separate from its creator's sessions (which use
	// Authenticated) and from the creator's other keys.
	APIKey         int      `mapstructure:"api_key"`
	TrustedProxies []string `mapstructure:"trusted_proxies"`
}

type LockoutConfig struct {
	// MaxAttempts is the number of failed passwords from one client IP that
	// locks that IP out of the address for Duration.
	MaxAttempts int           `mapstructure:"max_attempts"`
	Duration    time.Duration `mapstructure:"duration"`
	// AccountMaxAttempts is the number of failures across all IPs that locks
	// the address for every IP without a recent successful sign-in.
	// 0 means 4 × MaxAttempts.
	AccountMaxAttempts int `mapstructure:"account_max_attempts"`
	// TrustedIPTTL is how long a successful sign-in exempts its IP from the
	// account-wide lock.
	TrustedIPTTL time.Duration `mapstructure:"trusted_ip_ttl"`
}

type PasswordConfig struct {
	MinLength        int  `mapstructure:"min_length"`
	RequireUppercase bool `mapstructure:"require_uppercase"`
	RequireLowercase bool `mapstructure:"require_lowercase"`
	RequireNumber    bool `mapstructure:"require_number"`
	RequireSpecial   bool `mapstructure:"require_special"`
	BcryptCost       int  `mapstructure:"bcrypt_cost"`
}

type DefaultsConfig struct {
	AttachmentsEnabled  bool          `mapstructure:"attachments_enabled"`
	AllowRegistration   bool          `mapstructure:"allow_registration"`
	DefaultInboxTTL     time.Duration `mapstructure:"default_inbox_ttl"`
	MaxInboxTTL         time.Duration `mapstructure:"max_inbox_ttl"`
	MaxAttachmentSizeMB int           `mapstructure:"max_attachment_size_mb"`
	MaxDomains          int           `mapstructure:"max_domains"`
	MaxTeams            int           `mapstructure:"max_teams"`
	MaxInboxesPerDomain int           `mapstructure:"max_inboxes_per_domain"`
	EnforceSSO          bool          `mapstructure:"enforce_sso"`
	PasswordResetTTL    time.Duration `mapstructure:"password_reset_ttl"`
	InviteExpiryTTL     time.Duration `mapstructure:"invite_expiry_ttl"`
	// InviteMXCheck controls the DNS check on an invitee's email domain:
	// "on" (default) rejects a domain that definitively has no MX and no
	// A/AAAA record, and accepts with a logged warning when the resolver
	// fails or times out; "strict" also rejects on resolver failure; "off"
	// skips the lookup.
	InviteMXCheck     string        `mapstructure:"invite_mx_check"`
	PresignedURLTTL   time.Duration `mapstructure:"presigned_url_ttl"`
	WebhookTimeout    time.Duration `mapstructure:"webhook_timeout"`
	WebhookMaxRetries int           `mapstructure:"webhook_max_retries"`
	// WebhookDisableAfter deactivates a webhook after this many consecutive
	// deliveries that exhausted every retry (0 = never auto-disable).
	WebhookDisableAfter int `mapstructure:"webhook_disable_after"`
	// WebhookWorkers caps concurrent webhook deliveries per process, and
	// WebhookQueueSize how many more may wait; beyond that new deliveries
	// are dropped and logged.
	WebhookWorkers       int           `mapstructure:"webhook_workers"`
	WebhookQueueSize     int           `mapstructure:"webhook_queue_size"`
	AnalyticsCacheTTL    time.Duration `mapstructure:"analytics_cache_ttl"`
	AnalyticsDefaultDays int           `mapstructure:"analytics_default_days"`
	Timezone             string        `mapstructure:"timezone"`
	DateFormat           string        `mapstructure:"date_format"`
	TimeFormat           string        `mapstructure:"time_format"`
	MaxSessionsPerUser   int           `mapstructure:"max_sessions_per_user"`
	// ReservedInboxAliases are local parts no inbox may use on any domain,
	// whether chosen or generated: the administrative mailboxes certificate
	// authorities send domain-validation mail to (CA/Browser Forum Baseline
	// Requirements 3.2.2.4.4) and the role mailboxes of RFC 2142, among
	// others. Matching is case-insensitive. An empty list reserves nothing.
	ReservedInboxAliases []string `mapstructure:"reserved_inbox_aliases"`
}

// DefaultReservedInboxAliases is the default for
// defaults.reserved_inbox_aliases. Whoever receives mail at these addresses
// can obtain TLS certificates for the domain (admin, administrator,
// webmaster, hostmaster, postmaster: CA/B BR 3.2.2.4.4), receives abuse and
// security reports for it (RFC 2142: abuse, noc, security) or impersonates
// the mail system itself (root, mailer-daemon, noreply).
var DefaultReservedInboxAliases = []string{
	"abuse", "admin", "administrator", "hostmaster", "mailer-daemon",
	"no-reply", "noc", "noreply", "postmaster", "root", "security",
	"ssl-admin", "webmaster",
}

type EmailVerificationConfig struct {
	Enabled bool          `mapstructure:"enabled"`
	TTL     time.Duration `mapstructure:"ttl"`
}

type LoggingConfig struct {
	Level  string `mapstructure:"level"`
	Format string `mapstructure:"format"`
}

type SecurityConfig struct {
	// AllowTokenQueryParam re-enables "?token=<jwt>" on the WebSocket
	// endpoints. The browser client uses the one-time ?ticket= flow instead;
	// a token in a URL lands in reverse-proxy access logs and browser
	// history, so this is off unless a non-browser client still needs it.
	AllowTokenQueryParam bool `mapstructure:"allow_token_query_param"`
	// RequireEmailVerification refuses password logins until the address has
	// been confirmed. Off by default: turning it on for an existing
	// deployment would lock out every account created before verification
	// was enforced.
	RequireEmailVerification bool `mapstructure:"require_email_verification"`
	// EnforceSSOForSystemAdmins closes the gap that org-scoped enforce_sso
	// structurally cannot reach.
	//
	// The org-level check joins through org_memberships, so a system admin
	// who belongs to no organisation is never evaluated and can always sign
	// in with a password — and that is the account which can grant
	// is_system_admin, transfer teams between orgs and read every audit
	// trail. The setup wizard also creates its owner with a password before
	// SSO exists at all, so the bootstrap credential is permanent.
	//
	// With this on, any account carrying is_system_admin must use SSO once it
	// has a linked identity. An admin with no linked identity is still let
	// through, deliberately: locking the only administrator out of their own
	// deployment is a worse failure than the one being prevented.
	EnforceSSOForSystemAdmins bool `mapstructure:"enforce_sso_for_system_admins"`
	// ReauthMaxAge is how recently an account without a password must have
	// signed in (or re-authenticated with its identity provider) to perform
	// an irreversible action such as deleting the account. Password accounts
	// confirm such actions with the password instead.
	ReauthMaxAge time.Duration `mapstructure:"reauth_max_age"`
	// WSRevalidateInterval is how often an open WebSocket re-checks the
	// session or API key it was opened with and the permission its stream
	// needs, closing the socket once either is gone. Revocations made
	// through the API (sign-out, password change, key revocation, role
	// changes) close sockets at once; this bounds how long anything else,
	// such as a key reaching its expiry or a change made directly in the
	// database, can go unnoticed.
	WSRevalidateInterval time.Duration `mapstructure:"ws_revalidate_interval"`
	// ReauthMaxFailures revokes the session after this many wrong passwords
	// in a row, within the lockout window, when confirming a password
	// change, an account deletion or an organization deletion. The lockout
	// alone throttles guessing per IP; this ends the session a stolen access
	// token rides on. 0 disables it.
	ReauthMaxFailures int `mapstructure:"reauth_max_failures"`
	// WebhookAllowedCIDRs lets webhooks reach these ranges of internal
	// address space (private, carrier-grade NAT, unique-local), for a
	// receiver on the deployment's own network. Empty by default: every
	// internal address is refused. Loopback, link-local (the cloud metadata
	// service), multicast and broadcast can never be listed. Each entry is a
	// CIDR or a single address.
	WebhookAllowedCIDRs []string `mapstructure:"webhook_allowed_cidrs"`
	// StorageAllowedCIDRs lets storage providers added through the admin
	// API or the setup wizard reach these ranges of internal address space
	// (a self-hosted MinIO on the deployment's network). Empty by default:
	// every internal address is refused. Loopback and link-local (the cloud
	// metadata service) can never be listed. The bootstrap provider from
	// config.yaml's minio: section is the operator's own setting and is not
	// restricted.
	StorageAllowedCIDRs []string `mapstructure:"storage_allowed_cidrs"`
}

// WSRevalidateEvery returns security.ws_revalidate_interval, defaulting to
// 30 seconds and never below one second.
func (s SecurityConfig) WSRevalidateEvery() time.Duration {
	switch {
	case s.WSRevalidateInterval <= 0:
		return 30 * time.Second
	case s.WSRevalidateInterval < time.Second:
		return time.Second
	}
	return s.WSRevalidateInterval
}

// ReauthWindow returns security.reauth_max_age, defaulting to 10 minutes.
func (s SecurityConfig) ReauthWindow() time.Duration {
	if s.ReauthMaxAge <= 0 {
		return 10 * time.Minute
	}
	return s.ReauthMaxAge
}

type MetricsConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	Path    string `mapstructure:"path"`
	// Token, when set, is required as a bearer credential on /metrics in
	// addition to the loopback/private-address check. The address check alone
	// depends on the reverse proxy overwriting inbound X-Forwarded-For and
	// X-Real-IP; a token does not depend on anyone's proxy configuration.
	// Prometheus supports this natively via scrape_config.bearer_token.
	Token string `mapstructure:"token"`
}

type WorkersConfig struct {
	DNSRecheckInterval time.Duration `mapstructure:"dns_recheck_interval"`
	CleanupInterval    time.Duration `mapstructure:"cleanup_interval"`
	// WebhookRetryInterval schedules the webhook maintenance job (secret
	// encryption and rotation clean-up); the name predates it.
	WebhookRetryInterval time.Duration `mapstructure:"webhook_retry_interval"`
	ReconcilerInterval   time.Duration `mapstructure:"reconciler_interval"`
	AnalyticsInterval    time.Duration `mapstructure:"analytics_interval"`

	// RetentionInterval is how often the retention job runs. Each of the
	// durations below is a retention window; 0 disables that purge.
	RetentionInterval time.Duration `mapstructure:"retention_interval"`
	// AuditLogRetention: audit log rows older than this are deleted.
	AuditLogRetention time.Duration `mapstructure:"audit_log_retention"`
	// WebhookDeliveryRetention: webhook delivery logs older than this are deleted.
	WebhookDeliveryRetention time.Duration `mapstructure:"webhook_delivery_retention"`
	// AnalyticsActivityRetention: the 15-minute activity rollups behind the
	// analytics range view are deleted after this long, and custom ranges
	// must lie inside the window. A non-zero value below 366 days is raised
	// to 366 days so the 12-month preset always fits.
	AnalyticsActivityRetention time.Duration `mapstructure:"analytics_activity_retention"`
	// UnverifiedDomainTTL: a domain whose ownership (TXT) was never verified,
	// and which holds no assignments or inboxes, is released after this long
	// so the name can be claimed by an organization that can prove ownership.
	UnverifiedDomainTTL time.Duration `mapstructure:"unverified_domain_ttl"`
	// DNSDowngradeThreshold is how many consecutive negative DNS checks
	// (record missing, not matching, or NXDOMAIN) the background recheck
	// needs before it downgrades a verified record. Transient failures
	// (timeouts, SERVFAIL) never count. 1 disables the hysteresis.
	DNSDowngradeThreshold int `mapstructure:"dns_downgrade_threshold"`
	// DNSLookupTimeout bounds each individual MX/TXT lookup.
	DNSLookupTimeout time.Duration `mapstructure:"dns_lookup_timeout"`

	// StorageDeletionInterval is how often the storage_deletion job drains
	// storage_deletion_queue (objects of deleted attachments).
	StorageDeletionInterval time.Duration `mapstructure:"storage_deletion_interval"`
	// StorageOrphanSweepInterval is how often the orphan sweeper scans a
	// bounded slice of object storage for objects with no attachment row.
	StorageOrphanSweepInterval time.Duration `mapstructure:"storage_orphan_sweep_interval"`
	// StorageOrphanMinAge: objects younger than this are never treated as
	// orphans (an upload precedes its row insert by a moment).
	StorageOrphanMinAge time.Duration `mapstructure:"storage_orphan_min_age"`

	// The event outbox (smtpd): the webhook, audit and realtime events of a
	// stored email are performed right after the commit; the outbox worker
	// repeats whatever a crash or an outage left undone.
	//
	// OutboxInterval is how often smtpd's outbox worker looks for events
	// still to perform.
	OutboxInterval time.Duration `mapstructure:"outbox_interval"`
	// OutboxBatchSize is how many events one look takes.
	OutboxBatchSize int `mapstructure:"outbox_batch_size"`
	// OutboxMaxAge: an event whose effects still fail after this long is
	// dead-lettered (listed for system admins, who can retry or discard it).
	OutboxMaxAge time.Duration `mapstructure:"outbox_max_age"`
	// OutboxRetention: completed events are deleted after this long by the
	// retention job (0 = keep forever).
	OutboxRetention time.Duration `mapstructure:"outbox_retention"`
}

func Load() (*Config, error) {
	v := viper.New()

	// An explicit BB_CONFIG_PATH wins (this is also where the first-run installer
	// writes, so write and read stay consistent); otherwise search the
	// conventional locations.
	if p := strings.TrimSpace(os.Getenv("BB_CONFIG_PATH")); p != "" {
		v.SetConfigFile(p)
	} else {
		v.SetConfigName("config")
		v.SetConfigType("yaml")
		v.AddConfigPath(".")
		v.AddConfigPath("/etc/burnerbyte")
	}

	v.SetEnvPrefix("BB")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	// Defaults — mirror config.example.yaml so the binary is fully usable in an
	// env-only / 12-factor deployment (secrets + DATABASE_URL in the environment,
	// no config.yaml). This is also why every operational key is registered here:
	// viper's AutomaticEnv + Unmarshal only populate a nested key that is already
	// known to viper (via SetDefault, a config file, or BindEnv). An unregistered
	// nested key is silently left at its zero value, and any BB_* override for it
	// is ignored. A missing default is therefore not "use the documented value" —
	// it is 0/"" (e.g. a JWT TTL of 0 mints tokens that expire the instant they
	// are issued, and a max_inboxes_per_domain of 0 blocks all inbox creation).
	// DATABASE_URL / REDIS_URL / JWT_SECRET / ENCRYPTION_KEY are intentionally not
	// defaulted: they are deployment secrets bound to env and validated on boot.

	// Server
	v.SetDefault("server.port", 8080)
	v.SetDefault("server.base_url", "http://localhost:8080")
	v.SetDefault("server.frontend_url", "http://localhost:3000")
	v.SetDefault("server.read_timeout", "30s")
	v.SetDefault("server.write_timeout", "30s")
	v.SetDefault("server.idle_timeout", "120s")
	v.SetDefault("server.shutdown_timeout", "15s")
	v.SetDefault("server.max_body_size", 1048576) // 1 MB

	// Connection pool — without these an env-only deployment fails on MaxSize=0.
	v.SetDefault("database.max_open_conns", 25)
	v.SetDefault("database.max_idle_conns", 5)
	v.SetDefault("database.conn_max_lifetime", "5m")
	v.SetDefault("database.statement_timeout", "30s")
	v.SetDefault("database.worker_statement_timeout", "5m")
	v.SetDefault("database.reports_max_conns", 5)
	v.SetDefault("database.reports_statement_timeout", "60s")
	v.SetDefault("redis.max_retries", 3)

	// JWT lifetimes — without these tokens carry exp == iat (expires_in: 0) and
	// every authenticated request is rejected the moment the token is minted.
	v.SetDefault("jwt.access_ttl", "15m")
	v.SetDefault("jwt.refresh_ttl", "168h")
	v.SetDefault("jwt.refresh_reuse_grace", "20s")
	v.SetDefault("auth_cookie.same_site", "lax")

	// SMTP ingest (cmd/smtpd)
	v.SetDefault("smtp.listen", "0.0.0.0:2525")
	// hostname is announced in the 220 greeting and every HELO/EHLO reply, which
	// RFC 5321 requires to carry a domain. Left unregistered it unmarshalled to
	// "", emitting a malformed "220  ESMTP BurnerByte" that strict MTAs reject;
	// "localhost" is a valid placeholder that deployments override via
	// BB_SMTP_HOSTNAME (docker-compose sets it) or smtp.hostname in config.yaml.
	v.SetDefault("smtp.hostname", "localhost")
	v.SetDefault("smtp.max_size", 26214400) // 25 MB
	v.SetDefault("smtp.queue_size", 1000)
	v.SetDefault("smtp.workers", 4)
	v.SetDefault("smtp.tls_cert", "")
	v.SetDefault("smtp.tls_key", "")
	v.SetDefault("smtp.max_connections", 100)
	v.SetDefault("smtp.max_connections_per_ip", 10)
	v.SetDefault("smtp.idle_timeout", "5m")
	v.SetDefault("smtp.data_timeout", "10m")
	v.SetDefault("smtp.session_timeout", "30m")
	v.SetDefault("smtp.max_commands", 1000)
	v.SetDefault("smtp.max_recipients", 100)
	v.SetDefault("smtp.max_command_line", 4096)
	v.SetDefault("smtp.max_data_line", 4096)
	v.SetDefault("smtp.bare_lf_policy", "normalize")
	v.SetDefault("smtp.max_mime_depth", 10)
	v.SetDefault("smtp.max_mime_parts", 500)
	v.SetDefault("smtp.parse_timeout", "10s")
	v.SetDefault("smtp.parse_workers", 0)
	v.SetDefault("smtp.queue_max_bytes", 268435456) // 256 MB
	v.SetDefault("smtp.max_emails_per_inbox", 1000)
	v.SetDefault("smtp.max_inbox_bytes", 104857600) // 100 MB
	v.SetDefault("smtp.spool_dir", "./data/spool")
	v.SetDefault("smtp.spool_retry_interval", "1m")
	v.SetDefault("smtp.spool_max_age", "72h")
	v.SetDefault("smtp.spf_timeout", "2s")
	v.SetDefault("smtp.spf_cache_size", 10000)
	v.SetDefault("smtp.spf_cache_ttl", "10m")

	// Object storage (MinIO / S3-compatible). Registered purely so BB_MINIO_*
	// overrides are honoured: viper's AutomaticEnv ignores any BB_* value whose
	// nested key it does not already know, so before these were registered an
	// env-only deployment (docker-compose included) silently ran with an empty
	// endpoint and fell back to local-filesystem attachments. endpoint and the
	// credentials stay empty by default — an unset endpoint is the deliberate
	// signal to use local storage, and pointing it at localhost:9000 would turn
	// that into a dial timeout on every boot.
	v.SetDefault("minio.endpoint", "")
	v.SetDefault("minio.access_key", "")
	v.SetDefault("minio.secret_key", "")
	v.SetDefault("minio.bucket", "burnerbyte")
	v.SetDefault("minio.use_ssl", false)
	// Outbound mailer. host/username/password/from are deployment-specific and
	// stay empty, but they must still be registered: viper drops a BB_* override
	// for any nested key it does not already know, so .env.example's
	// BB_MAILER_HOST and friends were silently discarded and the only way to
	// configure the mailer was config.yaml or the setup wizard.
	v.SetDefault("mailer.host", "")
	v.SetDefault("mailer.port", 587)
	v.SetDefault("mailer.username", "")
	v.SetDefault("mailer.password", "")
	v.SetDefault("mailer.from", "")
	v.SetDefault("mailer.tls", true)
	v.SetDefault("mailer.dial_timeout", "10s")
	v.SetDefault("mailer.send_timeout", "30s")

	// SSO/OIDC. Same reason as the mailer: the admin UI is the normal way to set
	// these (they persist to system_config and are overlaid at boot), but the
	// documented BB_SSO_* variables have to resolve for an env-only deployment.
	v.SetDefault("sso.provider", "")
	v.SetDefault("sso.client_id", "")
	v.SetDefault("sso.client_secret", "")
	v.SetDefault("sso.redirect_url", "")
	v.SetDefault("sso.tenant_id", "")
	v.SetDefault("sso.issuer_url", "")
	v.SetDefault("sso.auto_provision", false)
	v.SetDefault("sso.default_org_role", "")
	v.SetDefault("sso.default_team_role", "")
	v.SetDefault("sso.allowed_domains", "")

	// CORS
	v.SetDefault("cors.allowed_origins", []string{"http://localhost:3000"})
	v.SetDefault("cors.allowed_methods", []string{"GET", "POST", "PATCH", "PUT", "DELETE", "OPTIONS"})
	v.SetDefault("cors.allowed_headers", []string{"Authorization", "Content-Type", "X-Request-ID"})
	v.SetDefault("cors.max_age", 86400)

	// Rate limiting (per minute)
	v.SetDefault("rate_limit.enabled", true)
	v.SetDefault("rate_limit.authenticated", 300)
	v.SetDefault("rate_limit.unauthenticated", 60)
	v.SetDefault("rate_limit.login", 10)
	v.SetDefault("rate_limit.forgot_password", 3)
	v.SetDefault("rate_limit.register", 10)
	v.SetDefault("rate_limit.session", 60)
	v.SetDefault("rate_limit.sso", 30)
	v.SetDefault("rate_limit.token", 10)
	v.SetDefault("rate_limit.verification_resend", 5)
	v.SetDefault("rate_limit.public", 120)
	v.SetDefault("rate_limit.storage_test", 10)
	v.SetDefault("rate_limit.api_key", 300)
	// CIDRs whose X-Forwarded-For is trusted for client-IP resolution.
	v.SetDefault("rate_limit.trusted_proxies", []string{})

	// Account lockout
	v.SetDefault("lockout.max_attempts", 5)
	v.SetDefault("lockout.duration", "15m")
	v.SetDefault("lockout.account_max_attempts", 20)
	v.SetDefault("lockout.trusted_ip_ttl", "720h")

	// Password policy
	v.SetDefault("password_policy.min_length", 8)
	v.SetDefault("password_policy.require_uppercase", true)
	v.SetDefault("password_policy.require_lowercase", true)
	v.SetDefault("password_policy.require_number", true)
	v.SetDefault("password_policy.require_special", true)
	// bcrypt.DefaultCost. auth.HashPassword already falls back to it when the
	// value is out of range, so this only makes BB_PASSWORD_POLICY_BCRYPT_COST
	// actually reachable.
	v.SetDefault("password_policy.bcrypt_cost", 12)

	// Platform defaults / limits
	v.SetDefault("defaults.attachments_enabled", true)
	v.SetDefault("defaults.allow_registration", true)
	v.SetDefault("defaults.default_inbox_ttl", "10m")
	v.SetDefault("defaults.max_inbox_ttl", "24h")
	v.SetDefault("defaults.max_attachment_size_mb", 25)
	v.SetDefault("defaults.max_domains", 10)
	v.SetDefault("defaults.max_teams", 50)
	v.SetDefault("defaults.max_inboxes_per_domain", 100)
	v.SetDefault("defaults.enforce_sso", false)
	v.SetDefault("defaults.max_sessions_per_user", 5)
	v.SetDefault("defaults.password_reset_ttl", "1h")
	v.SetDefault("defaults.invite_expiry_ttl", "48h")
	v.SetDefault("defaults.invite_mx_check", "on")
	v.SetDefault("defaults.reserved_inbox_aliases", DefaultReservedInboxAliases)
	v.SetDefault("defaults.presigned_url_ttl", "15m")
	v.SetDefault("defaults.webhook_timeout", "10s")
	v.SetDefault("defaults.analytics_cache_ttl", "2h")
	// The consumers of these three already fall back when they read zero, so
	// registering them changes no behaviour — it only makes the documented
	// BB_DEFAULTS_* overrides take effect at all.
	v.SetDefault("defaults.webhook_max_retries", 3)
	v.SetDefault("defaults.webhook_disable_after", 20)
	v.SetDefault("defaults.webhook_workers", 16)
	v.SetDefault("defaults.webhook_queue_size", 1000)
	v.SetDefault("defaults.analytics_default_days", 30)
	v.SetDefault("defaults.timezone", "UTC")
	v.SetDefault("defaults.date_format", "YYYY-MM-DD")
	v.SetDefault("defaults.time_format", "24h")

	v.SetDefault("email_verification.enabled", true)
	v.SetDefault("email_verification.ttl", "24h")

	// Logging / metrics
	v.SetDefault("logging.level", "info")
	v.SetDefault("logging.format", "json")
	v.SetDefault("security.allow_token_query_param", false)
	v.SetDefault("security.require_email_verification", false)
	v.SetDefault("security.enforce_sso_for_system_admins", false)
	v.SetDefault("security.reauth_max_age", "10m")
	v.SetDefault("security.ws_revalidate_interval", "30s")
	v.SetDefault("security.reauth_max_failures", 5)
	v.SetDefault("security.webhook_allowed_cidrs", []string{})
	v.SetDefault("security.storage_allowed_cidrs", []string{})
	v.SetDefault("storage.signed_links", true)
	v.SetDefault("storage.move_concurrency", 4)
	v.SetDefault("storage.move_source_safety_window", "20m")
	v.SetDefault("metrics.enabled", true)
	v.SetDefault("metrics.path", "/metrics")
	v.SetDefault("metrics.token", "")

	// Background-worker intervals — unregistered they unmarshal to 0 and the
	// worker logs "invalid interval, skipping" instead of running.
	v.SetDefault("workers.dns_recheck_interval", "1h")
	v.SetDefault("workers.cleanup_interval", "5m")
	v.SetDefault("workers.webhook_retry_interval", "1m")
	v.SetDefault("workers.reconciler_interval", "1m")
	v.SetDefault("workers.analytics_interval", "5m")
	v.SetDefault("workers.retention_interval", "6h")
	v.SetDefault("workers.audit_log_retention", "8760h")
	v.SetDefault("workers.webhook_delivery_retention", "720h")
	v.SetDefault("workers.analytics_activity_retention", "17544h")
	v.SetDefault("workers.unverified_domain_ttl", "168h")
	v.SetDefault("workers.dns_downgrade_threshold", 2)
	v.SetDefault("workers.dns_lookup_timeout", "5s")
	v.SetDefault("workers.storage_deletion_interval", "1m")
	v.SetDefault("workers.storage_orphan_sweep_interval", "1h")
	v.SetDefault("workers.storage_orphan_min_age", "24h")
	v.SetDefault("workers.outbox_interval", "5s")
	v.SetDefault("workers.outbox_batch_size", 100)
	v.SetDefault("workers.outbox_max_age", "24h")
	v.SetDefault("workers.outbox_retention", "168h")

	// Map specific env vars to config keys
	v.BindEnv("database.url", "DATABASE_URL")
	v.BindEnv("redis.url", "REDIS_URL")
	v.BindEnv("jwt.secret", "JWT_SECRET")
	// Bind explicitly: without it, viper's AutomaticEnv + Unmarshal won't pick up
	// this nested key in env-only deployments (no config file), silently leaving
	// credential encryption off and storing SSO/SMTP/storage secrets in plaintext.
	v.BindEnv("encryption.key", "ENCRYPTION_KEY")
	v.BindEnv("demo.enabled", "DEMO_ENABLED")
	v.BindEnv("demo.assignment_id", "DEMO_ASSIGNMENT_ID")
	v.BindEnv("demo.user_id", "DEMO_USER_ID")
	v.BindEnv("demo.ttl", "DEMO_TTL")
	v.BindEnv("demo.max_inboxes", "DEMO_MAX_INBOXES")
	v.BindEnv("server.port", "API_PORT")
	v.BindEnv("server.base_url", "API_BASE_URL")
	v.BindEnv("server.frontend_url", "FRONTEND_URL")
	v.BindEnv("logging.level", "LOG_LEVEL")
	v.BindEnv("logging.format", "LOG_FORMAT")

	// <NAME>_FILE variants of the secret-bearing variables above. Applied
	// after the bindings so the precedence rules in applyFileSecrets hold.
	if err := applyFileSecrets(v); err != nil {
		return nil, err
	}

	if err := v.ReadInConfig(); err != nil {
		// A missing config file is fine: env + defaults drive the config, and the
		// first-run installer writes one. Tolerate both the search-path "not found"
		// and an explicit BB_CONFIG_PATH that does not exist yet (first boot).
		_, notFound := err.(viper.ConfigFileNotFoundError)
		if !notFound && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, err
	}

	return &cfg, nil
}

// publishedDefaultJWTSecrets are development fallbacks that ship in the
// repository. They are long enough to satisfy the minimum-length check, so
// without an explicit test an operator who never wrote a .env would run a
// public signing key and never see a symptom.
var publishedDefaultJWTSecrets = []string{
	"dev-insecure-jwt-secret-change-me-min-32-chars",
	"change-me-to-a-random-64-char-string",
}

// IsPublishedDefaultJWTSecret reports whether the configured signing key is
// one of the placeholders committed to this repository.
func IsPublishedDefaultJWTSecret(secret string) bool {
	for _, known := range publishedDefaultJWTSecrets {
		if secret == known {
			return true
		}
	}
	return false
}
