import { describe, it, expect } from "vitest";
import { ApiError } from "@/lib/api";
import { loadOpenAPI, validateBody } from "@/test/openapi-schema";
import {
  azureConnectionStringError,
  buildProviderInput,
  changeKind,
  emptyProviderForm,
  formFromProvider,
  formatBytes,
  inUseFromError,
  parseServiceAccountKey,
  probeFromError,
  providerLocation,
  s3EndpointError,
  secretFieldsFor,
  settingsChanged,
  settingsKey,
  storageErrorMessage,
  validateProviderForm,
  type ProviderForm,
  type StorageKind,
} from "./storage-providers";

const SA_KEY = JSON.stringify({
  type: "service_account",
  project_id: "proj-1",
  client_email: "bb@proj-1.iam.gserviceaccount.com",
  private_key: "-----BEGIN PRIVATE KEY-----\nMIIB\n-----END PRIVATE KEY-----\n",
});

function form(kind: StorageKind, over: Partial<ProviderForm> = {}, secrets: Partial<ProviderForm["secrets"]> = {}): ProviderForm {
  const f = emptyProviderForm(kind, "Primary");
  return { ...f, ...over, secrets: { ...f.secrets, ...secrets } };
}

/** A form of each kind that the server accepts. */
const VALID: Record<StorageKind, ProviderForm> = {
  minio: form("minio", { endpoint: "minio.example.com:9000", bucket: "mail", accessKeyId: "app" }, { secret_access_key: "s3cr3t" }),
  local: form("local", { path: "/srv/burnerbyte" }),
  s3: form("s3", { region: "eu-west-1", bucket: "mail.example", accessKeyId: "AKIA1" }, { secret_access_key: "s3cr3t" }),
  r2: form("r2", { accountId: "0123456789abcdef0123456789abcdef", bucket: "mail", accessKeyId: "r2key" }, { secret_access_key: "s3cr3t" }),
  azure: form("azure", { accountName: "acct01", bucket: "mail" }, { account_key: "a2V5" }),
  gcs: form("gcs", { bucket: "bb_mail" }, { service_account_json: SA_KEY }),
};

describe("validateProviderForm", () => {
  it("accepts a complete form of every kind", () => {
    for (const k of Object.keys(VALID) as StorageKind[]) expect(validateProviderForm(VALID[k]), k).toEqual({});
  });

  it("requires a name unless the setup wizard names it", () => {
    const f = { ...VALID.local, name: " " };
    expect(validateProviderForm(f).name).toBeTruthy();
    expect(validateProviderForm(f, { nameOptional: true })).toEqual({});
  });

  it("checks S3-style buckets, endpoints and regions as the server does", () => {
    expect(validateProviderForm({ ...VALID.s3, bucket: "ab" }).bucket).toBeTruthy();
    expect(validateProviderForm({ ...VALID.s3, bucket: "a..b" }).bucket).toBeTruthy();
    expect(validateProviderForm({ ...VALID.s3, bucket: "192.168.1.1" }).bucket).toBeTruthy();
    // The server lowercases the bucket first.
    expect(validateProviderForm({ ...VALID.s3, bucket: "Mail" }).bucket).toBeUndefined();
    expect(validateProviderForm({ ...VALID.s3, region: "" }).region).toBe("Required.");
    expect(validateProviderForm({ ...VALID.s3, region: "eu west" }).region).toBeTruthy();
    expect(validateProviderForm({ ...VALID.minio, endpoint: "" }).endpoint).toBe("Required.");
    expect(validateProviderForm({ ...VALID.minio, endpoint: "https://minio.example.com/path" }).endpoint).toBeTruthy();
    expect(validateProviderForm({ ...VALID.minio, endpoint: "user@host:9000" }).endpoint).toBeTruthy();
    expect(validateProviderForm({ ...VALID.minio, endpoint: "https://minio.example.com" }).endpoint).toBeUndefined();
  });

  it("requires the key ID and secret for access keys, but not for S3's default chain", () => {
    expect(validateProviderForm({ ...VALID.s3, accessKeyId: "" }).accessKeyId).toBe("Required.");
    expect(validateProviderForm(form("s3", { region: "us-east-1", bucket: "mail", accessKeyId: "AKIA" })).secret_access_key).toBe("Required.");
    const chain = form("s3", { region: "us-east-1", bucket: "mail", authMode: "default_chain" });
    expect(validateProviderForm(chain)).toEqual({});
    // The session token is optional.
    expect(validateProviderForm(VALID.s3).session_token).toBeUndefined();
  });

  it("keeps a stored secret when editing: blank is not missing", () => {
    const edit = form("minio", { endpoint: "minio:9000", bucket: "mail", accessKeyId: "app" });
    expect(validateProviderForm(edit).secret_access_key).toBe("Required.");
    expect(validateProviderForm(edit, { secretSet: ["secret_access_key"] })).toEqual({});
  });

  it("checks the R2 account ID and jurisdiction", () => {
    expect(validateProviderForm({ ...VALID.r2, accountId: "abc" }).accountId).toBeTruthy();
    expect(validateProviderForm({ ...VALID.r2, accountId: "0123456789ABCDEF0123456789ABCDEF" }).accountId).toBeUndefined();
    expect(validateProviderForm({ ...VALID.r2, jurisdiction: "us" }).jurisdiction).toBeTruthy();
  });

  it("checks Azure per sign-in method", () => {
    expect(validateProviderForm({ ...VALID.azure, bucket: "ma--il" }).bucket).toBeTruthy();
    expect(validateProviderForm({ ...VALID.azure, accountName: "x" }).accountName).toBeTruthy();
    const sas = form("azure", { authMode: "sas", accountName: "acct01", bucket: "mail" });
    expect(validateProviderForm(sas).sas_token).toBe("Required.");
    const cs = form("azure", { authMode: "connection_string", bucket: "mail" }, { connection_string: "nonsense" });
    expect(validateProviderForm(cs).connection_string).toBeTruthy();
    const csOK = form("azure", { authMode: "connection_string", bucket: "mail" }, { connection_string: "DefaultEndpointsProtocol=https;AccountName=acct01;AccountKey=a2V5;EndpointSuffix=core.windows.net" });
    expect(validateProviderForm(csOK)).toEqual({});
    // Managed identity needs no secret.
    expect(validateProviderForm(form("azure", { authMode: "default_credential", accountName: "acct01", bucket: "mail" }))).toEqual({});
  });

  it("checks GCS buckets, keys and the project needed to create a bucket", () => {
    expect(validateProviderForm({ ...VALID.gcs, bucket: "google-mail" }).bucket).toBeTruthy();
    expect(validateProviderForm({ ...VALID.gcs, bucket: "goog-mail" }).bucket).toBeTruthy();
    const bad = form("gcs", { bucket: "bb_mail" }, { service_account_json: '{"type":"user"}' });
    expect(validateProviderForm(bad).service_account_json).toMatch(/service-account/);
    const adc = form("gcs", { bucket: "bb_mail", authMode: "adc", createBucket: true });
    expect(validateProviderForm(adc).projectId).toBeTruthy();
    // The key's own project is enough.
    expect(validateProviderForm({ ...VALID.gcs, createBucket: true }).projectId).toBeUndefined();
  });

  it("refuses the filesystem root and system directories for local disk", () => {
    expect(validateProviderForm(form("local", { path: "" })).path).toBe("Required.");
    expect(validateProviderForm(form("local", { path: "/" })).path).toBeTruthy();
    expect(validateProviderForm(form("local", { path: "/etc/bb" })).path).toBe("Not inside /etc.");
    expect(validateProviderForm(form("local", { path: "/usr" })).path).toBe("Not inside /usr.");
    expect(validateProviderForm(form("local", { path: "/usrdata" })).path).toBeUndefined();
  });
});

describe("buildProviderInput", () => {
  it("sends only the kind's settings and only the secrets the sign-in method uses", () => {
    const f = { ...VALID.s3, path: "/ignored", accountName: "ignored", secrets: { ...VALID.s3.secrets, account_key: "ignored" } };
    expect(buildProviderInput(f)).toEqual({
      kind: "s3",
      name: "Primary",
      config: { auth_mode: "access_key", region: "eu-west-1", bucket: "mail.example", access_key_id: "AKIA1" },
      secret: { secret_access_key: "s3cr3t" },
    });
  });

  it("leaves blank secrets out, so an update keeps the stored ones", () => {
    const edit = formFromProvider({ kind: "minio", name: "Bundled", config: { endpoint: "minio:9000", bucket: "mail", access_key_id: "app", use_ssl: false } });
    expect(buildProviderInput(edit).secret).toEqual({});
    expect(Object.values(edit.secrets).every((v) => v === "")).toBe(true);
  });

  it("switching the sign-in method drops the other method's secret", () => {
    const f = form("azure", { accountName: "acct01", bucket: "mail", authMode: "sas" }, { account_key: "a2V5", sas_token: "sv=1&sig=x" });
    expect(buildProviderInput(f).secret).toEqual({ sas_token: "sv=1&sig=x" });
    expect(secretFieldsFor(f)).toEqual(["sas_token"]);
  });

  it("builds bodies the API documents", () => {
    const doc = loadOpenAPI();
    for (const f of Object.values(VALID)) {
      const input = buildProviderInput(f);
      expect(validateBody(doc, "StorageProviderInput", input)).toEqual([]);
      expect(validateBody(doc, "StorageProviderCreateInput", { ...input, password: "pw" })).toEqual([]);
      expect(validateBody(doc, "StorageProviderTestInput", { ...input, provider_id: "6f1c2a8e-4b1d-4c2e-9f3a-1b2c3d4e5f60" })).toEqual([]);
      expect(validateBody(doc, "StorageProviderUpdateInput", { name: input.name, kind: input.kind, config: input.config, secret: input.secret, password: "pw" })).toEqual([]);
      expect(validateBody(doc, "SetupStorageInput", input)).toEqual([]);
    }
    expect(validateBody(doc, "StorageConfirmInput", { password: "pw", confirm: "Primary" })).toEqual([]);
    expect(validateBody(doc, "PlatformOwnerTransferInput", { user_id: "6f1c2a8e-4b1d-4c2e-9f3a-1b2c3d4e5f60", password: "pw", confirm: "a@b.c" })).toEqual([]);
  });
});

describe("settings keys", () => {
  it("changes with the settings and secrets, not the name", () => {
    const a = VALID.minio;
    expect(settingsKey({ ...a, name: "Other" })).toBe(settingsKey(a));
    expect(settingsKey({ ...a, bucket: "other" })).not.toBe(settingsKey(a));
    expect(settingsKey({ ...a, secrets: { ...a.secrets, secret_access_key: "new" } })).not.toBe(settingsKey(a));
    const orig = formFromProvider({ kind: "minio", name: "A", config: { endpoint: "minio:9000", bucket: "mail", access_key_id: "app" } });
    expect(settingsChanged(orig, { ...orig, name: "B" })).toBe(false);
    expect(settingsChanged(orig, { ...orig, useSSL: true })).toBe(true);
  });

  it("changing the kind keeps the name and bucket only", () => {
    const next = changeKind(VALID.s3, "gcs");
    expect(next).toMatchObject({ kind: "gcs", name: "Primary", bucket: "mail.example", authMode: "service_account", accessKeyId: "" });
    expect(next.secrets.secret_access_key).toBe("");
  });
});

describe("parsers", () => {
  it("reads who a service-account key belongs to", () => {
    expect(parseServiceAccountKey(SA_KEY)).toEqual({ ok: true, clientEmail: "bb@proj-1.iam.gserviceaccount.com", projectId: "proj-1" });
    expect(parseServiceAccountKey("{").ok).toBe(false);
  });
  it("checks endpoints and connection strings", () => {
    expect(s3EndpointError("minio:9000")).toBeNull();
    expect(s3EndpointError("ftp://x")).toBeTruthy();
    expect(azureConnectionStringError("BlobEndpoint=https://x.blob.core.windows.net;SharedAccessSignature=sv=1")).toBeNull();
    expect(azureConnectionStringError("AccountName=acct")).toMatch(/AccountKey/);
  });
});

describe("display", () => {
  it("formats sizes and locations without secrets", () => {
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(1536)).toBe("1.5 KB");
    expect(formatBytes(5 * 1024 * 1024 * 1024)).toBe("5.0 GB");
    expect(providerLocation({ kind: "minio", config: { bucket: "mail", endpoint: "minio:9000" } })).toBe("mail · minio:9000");
    expect(providerLocation({ kind: "local", config: { path: "/srv/bb" } })).toBe("/srv/bb");
    expect(providerLocation({ kind: "r2", config: { bucket: "mail", account_id: "abc", jurisdiction: "eu" } })).toBe("mail · account abc (eu)");
  });
});

describe("storageErrorMessage", () => {
  const err = (status: number, data: Record<string, unknown>, message = "x") => new ApiError(message, status, data);

  it("explains each refusal", () => {
    expect(storageErrorMessage(err(403, { code: "not_platform_owner" }))).toMatch(/Only the platform owner/);
    expect(storageErrorMessage(err(400, { code: "endpoint_blocked" }))).toMatch(/internal address.*storage_allowed_cidrs/);
    expect(storageErrorMessage(err(400, { code: "private_address" }))).toMatch(/internal address/);
    expect(storageErrorMessage(err(400, { code: "invalid_settings" }, "bucket must be 3-63"))).toBe("Check the settings: bucket must be 3-63.");
    expect(storageErrorMessage(err(429, { retry_after: 42 }, "rate limit exceeded"))).toMatch(/Wait 42 seconds/);
    expect(storageErrorMessage(err(423, { code: "locked", retry_after: 600 }))).toMatch(/10 minutes/);
    expect(storageErrorMessage(err(403, {}, "incorrect password"))).toBe("That password is not correct.");
    expect(storageErrorMessage(err(409, { code: "provider_in_use", objects: 3, pending_deletion: 1 }))).toMatch(/3 files and 1 file waiting/);
    expect(storageErrorMessage(err(409, { code: "provider_active" }))).toMatch(/Activate another provider first/);
    expect(storageErrorMessage(err(409, { code: "name_taken" }))).toMatch(/already exists/);
    expect(storageErrorMessage(err(400, { code: "confirmation_mismatch" }, "type the provider's name exactly to confirm"))).toMatch(/provider's name/);
    expect(storageErrorMessage(err(400, { code: "confirmation_mismatch" }, "type the new owner's email address exactly to confirm"))).toMatch(/email address/);
    expect(storageErrorMessage(new Error("boom"))).toBe("boom");
  });

  it("pulls the probe steps and in-use counts out of a refusal", () => {
    const test = { ok: false, message: "The put step failed: denied", steps: [{ name: "bucket", ok: true, duration_ms: 3 }, { name: "put", ok: false, duration_ms: 5, error: "denied" }] };
    expect(probeFromError(err(422, { code: "storage_test_failed", test }))).toEqual(test);
    expect(probeFromError(err(400, { code: "invalid_settings" }))).toBeNull();
    expect(inUseFromError(err(409, { code: "provider_in_use", objects: 2, pending_deletion: 0 }))).toEqual({ objects: 2, pendingDeletion: 0 });
    expect(inUseFromError(err(409, { code: "provider_in_use" }))).toBeNull();
  });
});
