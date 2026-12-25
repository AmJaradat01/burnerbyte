export interface User {
  id: string;
  email: string;
  display_name: string;
  sso_provider?: string;
  /** Whether the account has a password. Accounts created through SSO have
   *  none: they confirm sensitive actions by re-authenticating with their
   *  identity provider instead. sso_provider alone cannot tell, since a
   *  password account may also have SSO linked. */
  has_password?: boolean;
  is_system_admin: boolean;
  email_verified: boolean;
  timezone?: string;
  date_format?: string;
  time_format?: string;
  auth_method_lock?: string;
  max_sessions?: number | null;
  last_login_at?: string;
  created_at: string;
  updated_at: string;
}

export interface TokenPair {
  access_token: string;
  /** Absent in cookie mode, where it arrives as an httpOnly cookie instead. */
  refresh_token?: string;
  expires_in: number;
}

export interface Organization {
  id: string;
  name: string;
  slug: string;
  logo_url?: string;
  settings: OrgSettings;
  created_at: string;
  updated_at: string;
}

export interface OrgSettings {
  attachments_enabled?: boolean;
  default_inbox_ttl?: string;
  max_inbox_ttl?: string;
  max_attachment_size_mb?: number;
  max_domains?: number;
  max_teams?: number;
  max_inboxes_per_domain?: number;
  enforce_sso?: boolean;
  renewal_policy?: string;
  renewal_ttl?: string;
}

export interface Team {
  id: string;
  org_id: string;
  name: string;
  slug: string;
  description?: string;
  is_archived?: boolean;
  archived_at?: string;
  settings?: { attachments_enabled?: string; max_inbox_ttl?: string; default_inbox_ttl?: string; max_inboxes_per_domain?: number };
  created_at: string;
  member_count: number;
  domain_count: number;
  active_inboxes: number;
}

export interface Domain {
  id: string;
  org_id: string;
  domain_name: string;
  mx_verified: boolean;
  txt_verified: boolean;
  verification_record?: string;
  mx_target?: string;
  dns_last_checked_at?: string;
  settings?: { attachments_enabled?: string };
  created_at: string;
  active_inboxes: number;
  inboxes_created_count: number;
  team_count: number;
  status?: string;
  /** Teams the domain is assigned to; returned by GET /domains/{id} only. */
  assignments?: { team_id: string; team_name: string; access_level: string }[];
}

export interface DomainVerificationRecord {
  id: string;
  domain_id: string;
  checked_at: string;
  mx_result: boolean;
  txt_result: boolean;
  spf_result: boolean;
  trigger_source: string;
  error_details?: string;
}

export interface DomainAssignment {
  id: string;
  team_id: string;
  domain_id: string;
  domain_name?: string;
  /** Set by GET /my/domains, which lists a domain once per team it is assigned to. */
  team_name?: string;
  access_level: string;
  settings: { attachments_enabled?: string; max_inbox_ttl?: string };
  default_ttl?: string;
  max_ttl?: string;
  created_at: string;
}

export interface Inbox {
  id: string;
  domain_assignment_id: string;
  domain_id: string;
  created_by: string;
  address: string;
  full_address: string;
  is_active: boolean;
  expires_at: string;
  created_at: string;
  original_ttl?: string;
  domain_name?: string;
  email_count: number;
  unread_count: number;
  org_id?: string;
  team_id?: string;
  /** When the newest stored email arrived; absent while the inbox is empty. */
  last_email_at?: string;
}

export interface EmailSummary {
  id: string;
  from_address: string;
  /** Display name from the From header, when it has one. */
  from_name?: string;
  subject?: string;
  snippet: string;
  has_attachments: boolean;
  is_read: boolean;
  size_bytes: number;
  received_at: string;
}

export interface Email {
  id: string;
  inbox_id: string;
  from_address: string;
  to_address: string;
  subject?: string;
  body_text?: string;
  body_html?: string;
  has_attachments: boolean;
  size_bytes: number;
  is_read: boolean;
  received_at: string;
  attachments?: Attachment[];
}

export interface Attachment {
  id: string;
  email_id: string;
  filename: string;
  content_type: string;
  size_bytes: number;
}

export interface Webhook {
  id: string;
  team_id: string;
  created_by?: string;
  url: string;
  events: string[];
  active: boolean;
  /**
   * Lifetime number of deliveries that failed after every retry. Never
   * reset, so it is not a health signal: use consecutive_failures.
   */
  failure_count: number;
  /** Deliveries that exhausted their retries since the last success. */
  consecutive_failures: number;
  /** Consecutive failures that auto-disable the webhook; 0 means never. */
  disable_after: number;
  /** Set when the dispatcher disabled the webhook automatically. */
  disabled_reason?: string;
  disabled_at?: string;
  last_status?: number;
  last_attempt_at?: string;
  /** When the signing secret was last rotated. */
  secret_rotated_at?: string;
  /** While set, deliveries are also signed with the previous secret. */
  previous_secret_expires_at?: string;
  /** The stored secret cannot be read on this server (encrypted with a key it lacks, or ciphertext that lost its encryption flag); deliveries are skipped and the webhook cannot be turned on until the secret is rotated. */
  secret_unavailable?: boolean;
  /** Only in the responses of create and rotate-secret. */
  secret?: string;
  created_at: string;
  updated_at?: string;
}

/** POST /orgs/{orgId}/teams/{teamId}/webhooks */
export interface CreateWebhookInput {
  url: string;
  events: string[];
}

/** PATCH /orgs/{orgId}/teams/{teamId}/webhooks/{webhookId} */
export interface UpdateWebhookInput {
  url?: string;
  events?: string[];
  active?: boolean;
}

/** POST /orgs/{orgId}/teams/{teamId}/webhooks/{webhookId}/rotate-secret */
export interface RotateWebhookSecretInput {
  /** Go duration, e.g. "24h"; omitted for no overlap. */
  overlap?: string;
}

export interface APIKey {
  id: string;
  team_id: string;
  name: string;
  key_prefix: string;
  description?: string;
  scopes: string[];
  is_active: boolean;
  allowed_ips?: string[];
  request_count?: number;
  last_used_at?: string;
  last_used_ip?: string;
  expires_at?: string;
  revoked_at?: string;
  created_at: string;
  /** User id of the key's creator; only they may edit or rotate it. */
  created_by: string;
  created_by_email?: string;
  created_by_name?: string;
  raw_key?: string;
}

export interface AuditEntry {
  id: string;
  actor_id: string;
  actor_email?: string;
  action: string;
  resource_type: string;
  resource_id: string;
  metadata?: Record<string, unknown>;
  ip_address?: string;
  created_at: string;
}

export interface Session {
  id: string;
  user_id: string;
  ip_address?: string;
  user_agent?: string;
  sso_provider_name?: string;
  last_used_at: string;
  expires_at: string;
  created_at: string;
  /** Set by the server on the session this request was made with. */
  current?: boolean;
}

export interface PaginatedResponse<T> {
  data: T[];
  total: number;
  page: number;
  per_page: number;
  total_pages: number;
}

/** A row of GET /admin/users: the user, with their membership in the
 *  organization asked for (org_id) when they are a member. */
export interface AdminUser extends User {
  org_role?: string;
  membership_id?: string;
  member_created_at?: string;
}

/** Size of each filter of the platform user list over the users the search
 *  matches; members and non_members only when an org_id was given. */
export interface UserListCounts {
  members?: number;
  non_members?: number;
  unverified: number;
  system_admins: number;
}

/** GET /admin/users: a page of the users matching search and filter; total
 *  and total_pages count every match. */
export interface AdminUserList extends PaginatedResponse<AdminUser> {
  counts: UserListCounts;
}

/** A team's API keys by state, over the whole list rather than the page. */
export interface APIKeySummary {
  active: number;
  inactive: number;
}

/** A team's webhooks by state, over all of them rather than the page. */
export interface WebhookSummary {
  active: number;
  failing: number;
  auto_disabled: number;
  secret_unavailable: number;
}

/** What deactivating a member did to their sign-in sessions. */
export type SessionsStatus = "revoked" | "retained" | "failed";

/** Response of POST /orgs/{orgId}/members/{userId}/deactivate. */
export interface DeactivateMemberResponse {
  message: string;
  expired_inboxes: number;
  sessions_revoked: boolean;
  sessions_status: SessionsStatus;
}

/** What must be handed over before an account can be deleted: the 409
 *  (code "account_deletion_blocked") answer of DELETE /auth/me and
 *  DELETE /admin/users/{userId}. */
export interface AccountDeletionBlockers {
  /** Organizations the account is the last owner of. */
  orgs: { id: string; name: string }[];
  /** Teams the account is the last lead of. */
  teams: { id: string; name: string; org_id: string; org_name: string }[];
  /** The account is the only system admin. */
  last_system_admin: boolean;
  /** The account is the platform owner. */
  platform_owner: boolean;
}

/** 423 (code "locked") answer to a password attempt refused by the lockout:
 *  sign-in, password change, account or organization deletion. */
export interface LockedErrorBody {
  error: string;
  code: "locked";
  /** Seconds until attempts are accepted again. */
  retry_after: number;
}

/** Body of PATCH /admin/users/{userId}: omit a field to leave it alone;
 *  null clears an override back to the platform default. */
export interface AdminUserPatch {
  display_name?: string;
  is_system_admin?: boolean;
  email_verified?: boolean;
  auth_method_lock?: "sso" | "password" | null;
  max_sessions?: number | null;
  timezone?: string | null;
  date_format?: string | null;
  time_format?: string | null;
}

export interface Membership {
  id: string;
  user_id: string;
  role: string;
  email?: string;
  display_name?: string;
  created_at: string;
  last_login_at?: string;
}

export interface AnalyticsStats {
  total_inboxes: number;
  active_inboxes: number;
  total_emails: number;
  total_domains: number;
  total_teams?: number;
  total_members?: number;
  storage_used_bytes?: number;
  top_sender_domains?: { domain: string; count: number }[];
  total_emails_received?: number;
  total_inboxes_created?: number;
  total_storage_bytes?: number;
}

export interface EmailsPerDay {
  date: string;
  count: number;
}

export interface SystemStats {
  total_users: number;
  total_teams: number;
  total_emails: number;
  total_inboxes: number;
  total_domains: number;
  active_inboxes: number;
  total_sessions: number;
  total_inboxes_created: number;
  storage_used_bytes: number;
  total_webhooks: number;
  total_api_keys: number;
}

export interface Invite {
  id: string;
  org_id: string;
  email: string;
  org_role: string;
  allowed_auth?: string[];
  team_id?: string;
  team_name?: string;
  team_role?: string;
  team_assignments?: { team_id: string; team_name: string; team_role: string }[];
  expires_at: string;
  created_at: string;
}

/** A team membership of the signed-in user (GET /orgs/{id}/members/me/teams). */
export type { MyTeamRole } from "@/lib/permissions";

/** Outcome of one id in a bulk request. */
export type BulkItemStatus = "ok" | "forbidden" | "not_found" | "failed";

export interface BulkItemResult {
  id: string;
  status: BulkItemStatus;
  error?: string;
}

/** Response of the bulk endpoints: one result per distinct id, in request order. */
export interface BulkResult {
  action: string;
  results: BulkItemResult[];
  ok: number;
  forbidden: number;
  not_found: number;
  failed: number;
}
