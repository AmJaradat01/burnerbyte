import { ApiError } from "@/lib/api";
import { errorMessage } from "@/lib/errors";

/**
 * Storage providers as the API describes them (/admin/storage/*, and the
 * setup wizard's /setup/storage/kinds and /setup/test-storage), and the one
 * settings form both the admin settings and the setup wizard fill in.
 *
 * The kinds endpoint names each kind's settings and, per sign-in method, its
 * secret fields, but not how to label or check them, so the form below is
 * typed per kind and its checks mirror the server's (internal/storage
 * Normalize). The server checks again; these only catch a mistake before a
 * request is spent on it.
 */

export const STORAGE_KINDS = ["minio", "local", "s3", "r2", "azure", "gcs"] as const;
export type StorageKind = (typeof STORAGE_KINDS)[number];

export interface StorageProviderConfig {
  bucket?: string;
  endpoint?: string;
  region?: string;
  use_ssl?: boolean;
  addressing?: string;
  auth_mode?: string;
  access_key_id?: string;
  account_id?: string;
  jurisdiction?: string;
  account_name?: string;
  project_id?: string;
  path?: string;
  create_bucket?: boolean;
}

export const SECRET_FIELDS = [
  "secret_access_key",
  "session_token",
  "account_key",
  "sas_token",
  "connection_string",
  "service_account_json",
] as const;
export type SecretField = (typeof SECRET_FIELDS)[number];
export type StorageProviderSecret = Partial<Record<SecretField, string>>;

export interface StorageUsage {
  objects: number;
  bytes: number;
  pending_deletion: number;
}

export interface StorageLastTest {
  at: string;
  ok: boolean;
  message: string;
}

/** GET /admin/storage/providers: a provider without its secrets. */
export interface StorageProvider {
  id: string;
  kind: StorageKind;
  name: string;
  config: StorageProviderConfig;
  /** The secret fields that hold a value; the values are never returned. */
  secret_set: SecretField[];
  active: boolean;
  managed_by_config: boolean;
  created_at: string;
  updated_at: string;
  last_test?: StorageLastTest | null;
  usage: StorageUsage;
}

/** GET /admin/storage/usage. */
export interface StorageUsageEntry extends StorageUsage {
  id: string;
  name: string;
  kind: StorageKind;
  active: boolean;
}

export interface ProbeStep {
  name: string;
  ok: boolean;
  duration_ms: number;
  error?: string;
}

/** A connection test: check the bucket, put, get, list and delete an object. */
export interface ProbeResult {
  ok: boolean;
  message: string;
  steps: ProbeStep[];
}

export interface StorageAuthMode {
  mode: string;
  label: string;
  secrets: SecretField[];
  description?: string;
}

/** GET /admin/storage/kinds and /setup/storage/kinds. */
export interface StorageKindInfo {
  kind: StorageKind;
  label: string;
  description: string;
  required: string[];
  optional: string[];
  auth_modes: StorageAuthMode[];
  signed_links: boolean;
}

export interface PlatformOwner {
  user_id: string;
  email: string;
  display_name: string;
  since: string;
  assigned_via: "setup" | "oldest_admin" | "transfer";
  previous_user_id?: string | null;
}

export interface OwnerCandidate {
  user_id: string;
  email: string;
  display_name: string;
}

/** The request body of create, test and the setup wizard's storage step. */
export interface StorageProviderInput {
  kind: StorageKind;
  name: string;
  config: StorageProviderConfig;
  secret: StorageProviderSecret;
}

export const KIND_LABELS: Record<StorageKind, string> = {
  minio: "MinIO",
  local: "Local disk",
  s3: "Amazon S3",
  r2: "Cloudflare R2",
  azure: "Azure Blob Storage",
  gcs: "Google Cloud Storage",
};

export function kindLabel(kind: string): string {
  return KIND_LABELS[kind as StorageKind] ?? kind;
}

/** Where the permissions each provider needs are written up. */
export const PROVIDER_DOCS_URL =
  "https://github.com/AmJaradat01/burnerbyte/blob/main/UPGRADING.md#setting-up-each-kind-of-provider";
export const STORAGE_OVERVIEW_DOCS_URL =
  "https://github.com/AmJaradat01/burnerbyte/blob/main/UPGRADING.md#storage-providers-and-the-platform-owner";

/** What each kind's credential must be allowed to do (UPGRADING.md). */
export const KIND_PERMISSIONS: Record<StorageKind, string> = {
  minio: "A user whose policy allows listing the bucket and putting, getting and deleting its objects. The bundled stack's minio-init job creates one for its own bucket.",
  local: "A directory both the API and smtpd processes can write (a shared volume when they run in separate containers). System directories are refused.",
  s3: "s3:ListBucket on the bucket, and s3:PutObject, s3:GetObject, s3:DeleteObject and s3:AbortMultipartUpload on its objects. Add s3:CreateBucket only to let BurnerByte create the bucket.",
  r2: "An R2 API token with Object Read & Write, limited to this bucket (R2 → Manage R2 API Tokens).",
  azure: "With a managed identity, Storage Blob Data Contributor on the container (and Storage Blob Delegator on the account for signed links). A SAS needs the racwdl permissions on the container.",
  gcs: "Storage Object User (roles/storage.objectUser) on the bucket. With ADC, signed links also need Service Account Token Creator on the service account.",
};

/** The flat state of the settings form. Secrets are blank unless typed. */
export interface ProviderForm {
  kind: StorageKind;
  name: string;
  authMode: string;
  bucket: string;
  endpoint: string;
  region: string;
  useSSL: boolean;
  addressing: string;
  accessKeyId: string;
  accountId: string;
  jurisdiction: string;
  accountName: string;
  projectId: string;
  path: string;
  createBucket: boolean;
  secrets: Record<SecretField, string>;
}

export type FormField = Exclude<keyof ProviderForm, "secrets" | "kind"> | SecretField;

const emptySecrets = (): Record<SecretField, string> => ({
  secret_access_key: "",
  session_token: "",
  account_key: "",
  sas_token: "",
  connection_string: "",
  service_account_json: "",
});

/** The sign-in methods of a kind, in the order the server lists them. */
export const AUTH_MODES: Record<StorageKind, { mode: string; label: string; secrets: SecretField[]; description?: string }[]> = {
  minio: [{ mode: "access_key", label: "Access key", secrets: ["secret_access_key", "session_token"] }],
  local: [{ mode: "", label: "None", secrets: [] }],
  s3: [
    { mode: "access_key", label: "Access key", secrets: ["secret_access_key", "session_token"] },
    { mode: "default_chain", label: "Default credential chain", secrets: [],
      description: "Environment variables, the shared credentials file, or the IAM role of the instance, task or pod." },
  ],
  r2: [{ mode: "access_key", label: "R2 API token (access key ID and secret)", secrets: ["secret_access_key"] }],
  azure: [
    { mode: "shared_key", label: "Account key", secrets: ["account_key"] },
    { mode: "sas", label: "SAS token", secrets: ["sas_token"],
      description: "Downloads stream through the API: a SAS token cannot sign new links." },
    { mode: "connection_string", label: "Connection string", secrets: ["connection_string"] },
    { mode: "default_credential", label: "Managed identity / default credential", secrets: [],
      description: "Managed identity, workload identity or environment credentials; links are signed with a user delegation key." },
  ],
  gcs: [
    { mode: "service_account", label: "Service-account JSON key", secrets: ["service_account_json"] },
    { mode: "adc", label: "Application Default Credentials", secrets: [],
      description: "Workload identity, the instance's service account, or GOOGLE_APPLICATION_CREDENTIALS." },
  ],
};

/** Secret fields that may stay empty when the mode uses them. */
const OPTIONAL_SECRETS: ReadonlySet<SecretField> = new Set(["session_token"]);

export function defaultAuthMode(kind: StorageKind): string {
  return AUTH_MODES[kind][0].mode;
}

export function emptyProviderForm(kind: StorageKind, name = ""): ProviderForm {
  return {
    kind,
    name,
    authMode: defaultAuthMode(kind),
    bucket: "",
    endpoint: "",
    region: kind === "s3" ? "us-east-1" : "",
    useSSL: kind !== "minio",
    addressing: "auto",
    accessKeyId: "",
    accountId: "",
    jurisdiction: "",
    accountName: "",
    projectId: "",
    path: "",
    createBucket: false,
    secrets: emptySecrets(),
  };
}

/** Switches the form to another kind, keeping the name and the bucket. */
export function changeKind(form: ProviderForm, kind: StorageKind): ProviderForm {
  const next = emptyProviderForm(kind, form.name);
  next.bucket = form.bucket;
  return next;
}

/** The form for editing a saved provider: its settings, every secret blank. */
export function formFromProvider(p: Pick<StorageProvider, "kind" | "name" | "config">): ProviderForm {
  const c = p.config;
  const f = emptyProviderForm(p.kind, p.name);
  return {
    ...f,
    authMode: c.auth_mode ?? f.authMode,
    bucket: c.bucket ?? "",
    endpoint: c.endpoint ?? "",
    region: c.region ?? (p.kind === "s3" ? "" : f.region),
    useSSL: c.use_ssl ?? false,
    addressing: c.addressing || "auto",
    accessKeyId: c.access_key_id ?? "",
    accountId: c.account_id ?? "",
    jurisdiction: c.jurisdiction ?? "",
    accountName: c.account_name ?? "",
    projectId: c.project_id ?? "",
    path: c.path ?? "",
    createBucket: c.create_bucket ?? false,
  };
}

/** The secret fields the form's kind and sign-in method use. */
export function secretFieldsFor(form: Pick<ProviderForm, "kind" | "authMode">): SecretField[] {
  return AUTH_MODES[form.kind].find((m) => m.mode === form.authMode)?.secrets ?? [];
}

/** Which non-secret settings the form shows for its kind and sign-in method. */
export function visibleFields(form: Pick<ProviderForm, "kind" | "authMode">): FormField[] {
  switch (form.kind) {
    case "minio":
      return ["endpoint", "useSSL", "bucket", "accessKeyId", "region", "addressing", "createBucket"];
    case "local":
      return ["path"];
    case "s3":
      return ["region", "bucket", ...(form.authMode === "access_key" ? (["accessKeyId"] as FormField[]) : []), "endpoint", "addressing", "createBucket"];
    case "r2":
      return ["accountId", "bucket", "accessKeyId", "jurisdiction", "createBucket"];
    case "azure":
      return form.authMode === "connection_string"
        ? ["bucket", "createBucket"]
        : ["accountName", "bucket", "endpoint", "createBucket"];
    case "gcs":
      return ["bucket", "projectId", "endpoint", "createBucket"];
  }
}

const S3_BUCKET = /^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$/;
const AZURE_CONTAINER = /^[a-z0-9](?:[a-z0-9]|-[a-z0-9]){2,62}$/;
const GCS_BUCKET = /^[a-z0-9][a-z0-9._-]{1,61}[a-z0-9]$/;
const R2_ACCOUNT = /^[0-9a-f]{32}$/;
const AZURE_ACCOUNT = /^[a-z0-9]{3,24}$/;
const REGION = /^[a-z0-9-]{1,32}$/;
const IPV4 = /^\d{1,3}(\.\d{1,3}){3}$/;
const SYSTEM_DIRS = ["/proc", "/sys", "/dev", "/boot", "/etc", "/bin", "/sbin", "/usr", "/lib", "/lib64"];

/** An http(s) URL with a host, and no credentials or query. */
function httpURL(raw: string): URL | null {
  try {
    const u = new URL(raw);
    if ((u.protocol !== "http:" && u.protocol !== "https:") || !u.host || u.username || u.password || u.search) return null;
    return u;
  } catch {
    return null;
  }
}

/** host[:port], or an http(s) URL with no path, query or credentials. */
export function s3EndpointError(raw: string): string | null {
  if (raw.includes("://")) {
    const u = httpURL(raw);
    if (!u) return "Enter host:port or an http(s) URL.";
    if ((u.pathname !== "" && u.pathname !== "/") || u.hash) return "The endpoint must not have a path, query or credentials.";
    return null;
  }
  if (/[/?#@ ]/.test(raw)) return "Enter host:port or an http(s) URL.";
  return null;
}

/** Checks an Azure connection string the way the server parses it. */
export function azureConnectionStringError(raw: string): string | null {
  const kv: Record<string, string> = {};
  for (const part of raw.trim().replace(/;+$/, "").split(";")) {
    const i = part.indexOf("=");
    if (i < 0) return "This is not an Azure storage connection string.";
    kv[part.slice(0, i).trim()] = part.slice(i + 1).trim();
  }
  if (!kv.BlobEndpoint && !kv.AccountName) return "The connection string needs AccountName or BlobEndpoint.";
  if (kv.BlobEndpoint && !httpURL(kv.BlobEndpoint)) return "The connection string has an invalid BlobEndpoint.";
  if ((!kv.AccountName || !kv.AccountKey) && !kv.SharedAccessSignature) {
    return "The connection string needs AccountKey or SharedAccessSignature.";
  }
  return null;
}

/** What a pasted or uploaded service-account key holds, or why it is not one. */
export function parseServiceAccountKey(raw: string): { ok: true; clientEmail: string; projectId: string } | { ok: false; error: string } {
  let key: unknown;
  try {
    key = JSON.parse(raw);
  } catch {
    return { ok: false, error: "This is not valid JSON." };
  }
  const k = key as { type?: unknown; client_email?: unknown; private_key?: unknown; project_id?: unknown };
  if (k?.type !== "service_account" || typeof k.client_email !== "string" || !k.client_email || typeof k.private_key !== "string" || !k.private_key) {
    return { ok: false, error: "This is not a service-account JSON key (type service_account, with client_email and private_key)." };
  }
  return { ok: true, clientEmail: k.client_email, projectId: typeof k.project_id === "string" ? k.project_id : "" };
}

export interface ValidateOptions {
  /** The secret fields the saved provider already holds (editing). */
  secretSet?: readonly string[];
  /** The name is optional (the setup wizard names it after the kind). */
  nameOptional?: boolean;
}

/**
 * Field-level checks mirroring the server's. Returns a message per field
 * that is wrong; an empty object when the form can be sent.
 */
export function validateProviderForm(form: ProviderForm, opts: ValidateOptions = {}): Partial<Record<FormField, string>> {
  const errs: Partial<Record<FormField, string>> = {};
  const t = (s: string) => s.trim();
  if (!opts.nameOptional && !t(form.name)) errs.name = "Give the provider a name.";
  else if (t(form.name).length > 100) errs.name = "Use at most 100 characters.";

  const has = (f: SecretField) => t(form.secrets[f]) !== "" || (opts.secretSet ?? []).includes(f);
  for (const f of secretFieldsFor(form)) {
    if (!OPTIONAL_SECRETS.has(f) && !has(f)) errs[f] = "Required.";
  }

  const bucket = t(form.bucket);
  switch (form.kind) {
    case "minio":
    case "s3":
    case "r2": {
      const b = bucket.toLowerCase();
      if (!S3_BUCKET.test(b) || b.includes("..") || IPV4.test(b)) {
        errs.bucket = "3-63 lowercase letters, digits, dots or hyphens, starting and ending with a letter or digit.";
      }
      const ep = t(form.endpoint);
      if (form.kind === "minio" && !ep) errs.endpoint = "Required.";
      else if (ep && form.kind !== "r2") {
        const e = s3EndpointError(ep);
        if (e) errs.endpoint = e;
      }
      const region = t(form.region).toLowerCase();
      if (form.kind === "s3" && !region) errs.region = "Required.";
      else if (region && form.kind !== "r2" && !REGION.test(region)) errs.region = "Lowercase letters, digits and hyphens, such as eu-west-1.";
      if (form.kind === "r2") {
        if (!R2_ACCOUNT.test(t(form.accountId).toLowerCase())) errs.accountId = "The 32-character account ID from the Cloudflare dashboard.";
        if (!["", "eu", "fedramp"].includes(form.jurisdiction)) errs.jurisdiction = "Default, EU or FedRAMP.";
      }
      if ((form.kind !== "s3" || form.authMode === "access_key") && !t(form.accessKeyId)) errs.accessKeyId = "Required.";
      break;
    }
    case "azure": {
      if (!AZURE_CONTAINER.test(bucket)) errs.bucket = "3-63 lowercase letters, digits or single hyphens, starting with a letter or digit.";
      if (form.authMode === "connection_string") {
        const cs = t(form.secrets.connection_string);
        if (cs) {
          const e = azureConnectionStringError(cs);
          if (e) errs.connection_string = e;
        }
      } else {
        const ep = t(form.endpoint);
        if (ep && !httpURL(ep)) errs.endpoint = "The blob service URL, such as https://account.blob.core.windows.net.";
        const acct = t(form.accountName).toLowerCase();
        if (!AZURE_ACCOUNT.test(acct) && (!ep || !acct)) errs.accountName = "The 3-24 character storage account name (lowercase letters and digits).";
      }
      break;
    }
    case "gcs": {
      if (!GCS_BUCKET.test(bucket) || bucket.startsWith("goog") || bucket.includes("google")) {
        errs.bucket = "3-63 lowercase letters, digits, dots, hyphens or underscores, starting and ending with a letter or digit.";
      }
      const ep = t(form.endpoint);
      if (ep && !httpURL(ep)) errs.endpoint = "An http(s) URL.";
      let keyProject = "";
      if (form.authMode === "service_account" && t(form.secrets.service_account_json)) {
        const k = parseServiceAccountKey(t(form.secrets.service_account_json));
        if (!k.ok) errs.service_account_json = k.error;
        else keyProject = k.projectId;
      }
      if (form.createBucket && !t(form.projectId) && !keyProject) errs.projectId = "Needed to create the bucket.";
      break;
    }
    case "local": {
      const p = t(form.path);
      if (!p) errs.path = "Required.";
      else if (p.includes("\0")) errs.path = "This path is not valid.";
      else if (p.replace(/\/+$/, "") === "") errs.path = "Not the filesystem root.";
      else {
        const bad = SYSTEM_DIRS.find((d) => p === d || p.startsWith(d + "/"));
        if (bad) errs.path = `Not inside ${bad}.`;
      }
      break;
    }
  }
  return errs;
}

/** The settings as the API takes them: only the kind's fields, and only typed secrets. */
export function buildProviderInput(form: ProviderForm): StorageProviderInput {
  const t = (s: string) => s.trim();
  const config: StorageProviderConfig = {};
  const shown = new Set(visibleFields(form));
  const set = <K extends keyof StorageProviderConfig>(k: K, v: StorageProviderConfig[K]) => {
    if (v !== "" && v !== false && v !== undefined) config[k] = v;
  };
  if (form.kind !== "local" && form.kind !== "minio" && form.kind !== "r2") set("auth_mode", form.authMode);
  if (form.kind === "minio" || form.kind === "r2") set("auth_mode", "access_key");
  if (shown.has("bucket")) set("bucket", form.kind === "azure" || form.kind === "gcs" ? t(form.bucket) : t(form.bucket).toLowerCase());
  if (shown.has("endpoint")) set("endpoint", t(form.endpoint));
  if (shown.has("useSSL")) set("use_ssl", form.useSSL);
  if (shown.has("region")) set("region", t(form.region).toLowerCase());
  if (shown.has("addressing") && form.addressing !== "auto") set("addressing", form.addressing);
  if (shown.has("accessKeyId")) set("access_key_id", t(form.accessKeyId));
  if (shown.has("accountId")) set("account_id", t(form.accountId).toLowerCase());
  if (shown.has("jurisdiction")) set("jurisdiction", form.jurisdiction);
  if (shown.has("accountName")) set("account_name", t(form.accountName).toLowerCase());
  if (shown.has("projectId")) set("project_id", t(form.projectId));
  if (shown.has("path")) set("path", t(form.path));
  if (shown.has("createBucket")) set("create_bucket", form.createBucket);
  const secret: StorageProviderSecret = {};
  for (const f of secretFieldsFor(form)) {
    const v = t(form.secrets[f]);
    if (v) secret[f] = v;
  }
  return { kind: form.kind, name: t(form.name), config, secret };
}

/**
 * A key for the settings a connection test checked: the same key means the
 * same settings. The secret values are part of what was tested, so they are
 * in it; the key lives only in memory.
 */
export function settingsKey(form: ProviderForm): string {
  const { name: _name, ...rest } = buildProviderInput(form);
  void _name;
  return JSON.stringify(rest);
}

/** Whether an edit changes the settings (anything beyond the name). */
export function settingsChanged(original: ProviderForm, form: ProviderForm): boolean {
  return settingsKey(original) !== settingsKey(form);
}

/** The probe steps in the server's order, named for people. */
export const STEP_LABELS: Record<string, string> = {
  connect: "Connect",
  bucket: "Check the bucket",
  put: "Write a test object",
  get: "Read it back",
  list: "Find it in a listing",
  delete: "Delete it",
};

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 1024) return `${Math.max(0, bytes || 0)} B`;
  const units = ["KB", "MB", "GB", "TB", "PB"];
  let v = bytes / 1024;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(v < 10 ? 1 : 0)} ${units[i]}`;
}

/** Where a provider keeps files, for the list: never a secret. */
export function providerLocation(p: Pick<StorageProvider, "kind" | "config">): string {
  const c = p.config;
  switch (p.kind) {
    case "local":
      return c.path ?? "";
    case "r2":
      return [c.bucket, c.account_id ? `account ${c.account_id}${c.jurisdiction ? ` (${c.jurisdiction})` : ""}` : ""].filter(Boolean).join(" · ");
    case "azure":
      return [c.bucket, c.account_name || c.endpoint].filter(Boolean).join(" · ");
    default:
      return [c.bucket, c.endpoint || c.region].filter(Boolean).join(" · ");
  }
}

/** The sign-in method of a saved provider, for the list. */
export function authModeLabel(kind: StorageKind, mode: string | undefined): string {
  const modes = AUTH_MODES[kind] ?? [];
  return modes.find((m) => m.mode === (mode ?? modes[0]?.mode))?.label ?? mode ?? "";
}

function code(err: unknown): string | undefined {
  return err instanceof ApiError ? (err.data as { code?: string } | undefined)?.code : undefined;
}

/** The connection test a refused save or activation carried (422 storage_test_failed). */
export function probeFromError(err: unknown): ProbeResult | null {
  if (code(err) !== "storage_test_failed") return null;
  return ((err as ApiError).data as { test?: ProbeResult }).test ?? null;
}

/** The counts a refused removal carried (409 provider_in_use). */
export function inUseFromError(err: unknown): { objects: number; pendingDeletion: number } | null {
  if (code(err) !== "provider_in_use") return null;
  const d = (err as ApiError).data as { objects?: number; pending_deletion?: number };
  if (d.objects === undefined && d.pending_deletion === undefined) return null;
  return { objects: d.objects ?? 0, pendingDeletion: d.pending_deletion ?? 0 };
}

function plural(n: number, one: string, many = `${one}s`): string {
  return `${n.toLocaleString()} ${n === 1 ? one : many}`;
}

/** A clear message for a refused storage request. */
export function storageErrorMessage(err: unknown, fallback = "Something went wrong. Try again."): string {
  if (!(err instanceof ApiError)) return errorMessage(err, fallback);
  const data = (err.data ?? {}) as { code?: string; retry_after?: number; objects?: number; pending_deletion?: number };
  switch (data.code) {
    case "not_platform_owner":
      return "Only the platform owner can change storage. Ask them to make this change, or to transfer the owner role to you.";
    case "endpoint_blocked":
    case "private_address":
      return "This endpoint resolves to an internal address, which storage providers may not reach. If it is your own server, allow its network with security.storage_allowed_cidrs (BB_SECURITY_STORAGE_ALLOWED_CIDRS).";
    case "invalid_settings":
      return `Check the settings: ${err.message}.`;
    case "storage_test_failed":
      return "The connection test failed, so nothing was saved. See which step failed below.";
    case "password_required":
      return "Enter your password to confirm.";
    case "confirmation_mismatch":
      return err.message.includes("email") ? "The email address you typed does not match the new owner's." : "The name you typed does not match the provider's name.";
    case "provider_in_use":
      return data.objects !== undefined || data.pending_deletion !== undefined
        ? `This provider still holds ${plural(data.objects ?? 0, "file")} and ${plural(data.pending_deletion ?? 0, "file")} waiting to be deleted. Move its files to another provider from Stored files, then remove it.`
        : "This provider still holds files, so where it stores them (kind, bucket, account or directory) cannot change. Add a new provider and move the files instead.";
    case "provider_active":
      return "This is the active provider. Activate another provider first.";
    case "name_taken":
      return "A storage provider with this name already exists. Choose another name.";
    case "encryption_key_required":
      return "The server has no encryption key, so it cannot store credentials. Set encryption.key (ENCRYPTION_KEY) and restart it.";
    case "owner_changed":
      return "The platform owner changed while this was being saved. Reload the page and try again.";
    case "not_system_admin":
      return "The new owner must be a system admin.";
    case "locked": {
      const s = data.retry_after ?? 0;
      return `Too many wrong passwords. Try again in ${s >= 60 ? plural(Math.ceil(s / 60), "minute") : plural(Math.max(1, s), "second")}.`;
    }
    case "reauth_required":
      return "For your security, sign in with your identity provider again, then repeat the change.";
  }
  if (err.status === 429) {
    const s = data.retry_after;
    return `Too many connection tests in a short time. Wait ${s ? plural(s, "second") : "a minute"} and try again.`;
  }
  if (err.status === 403 && /incorrect password/i.test(err.message)) return "That password is not correct.";
  if (err.status === 404) return "This storage provider no longer exists. Reload the page.";
  return errorMessage(err, fallback);
}
