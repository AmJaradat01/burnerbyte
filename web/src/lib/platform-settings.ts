/** The editable platform settings (GET /admin/platform without demo_configured). */
export interface PlatformSettingsForm {
  allow_registration: boolean;
  email_verification: boolean;
  password_min_length: number;
  password_require_upper: boolean;
  password_require_lower: boolean;
  password_require_number: boolean;
  password_require_special: boolean;
  lockout_max_attempts: number;
  lockout_duration_mins: number;
  timezone: string;
  date_format: string;
  time_format: string;
  default_inbox_ttl: string;
  max_inbox_ttl: string;
  max_attachment_size_mb: number;
  max_domains: number;
  max_teams: number;
  max_inboxes_per_domain: number;
  max_sessions_per_user: number;
  demo_enabled: boolean;
}

export const PLATFORM_SETTINGS_KEYS: (keyof PlatformSettingsForm)[] = [
  "allow_registration", "email_verification",
  "password_min_length", "password_require_upper", "password_require_lower", "password_require_number", "password_require_special",
  "lockout_max_attempts", "lockout_duration_mins",
  "timezone", "date_format", "time_format",
  "default_inbox_ttl", "max_inbox_ttl",
  "max_attachment_size_mb", "max_domains", "max_teams", "max_inboxes_per_domain",
  "max_sessions_per_user", "demo_enabled",
];

/**
 * The PUT /admin/platform body: only the fields the user changed. The API
 * keeps every field the body leaves out, so a setting another admin changed
 * meanwhile is not overwritten with this form's stale copy. An empty max
 * inbox TTL is sent as "" and removes the limit.
 */
export function platformSettingsPatch(before: PlatformSettingsForm, after: PlatformSettingsForm): Partial<PlatformSettingsForm> | null {
  const body: Partial<Record<keyof PlatformSettingsForm, unknown>> = {};
  for (const k of PLATFORM_SETTINGS_KEYS) {
    const a = typeof after[k] === "string" ? (after[k] as string).trim() : after[k];
    const b = typeof before[k] === "string" ? (before[k] as string).trim() : before[k];
    if (a !== b) body[k] = a;
  }
  return Object.keys(body).length > 0 ? (body as Partial<PlatformSettingsForm>) : null;
}
