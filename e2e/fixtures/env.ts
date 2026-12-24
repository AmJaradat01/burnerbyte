// Where the stack under test lives. scripts/e2e.sh sets every value for both
// of its modes (docker compose and local binaries); the defaults match the
// compose mode so `pnpm test` works against a stack brought up by hand with
// `scripts/e2e.sh up`.

function env(name: string, fallback: string): string {
  const v = process.env[name];
  return v && v.trim() !== "" ? v.trim() : fallback;
}

/** The production Next server. */
export const WEB_URL = env("E2E_WEB_URL", "http://localhost:3300").replace(/\/$/, "");
/** The API's /api/v1 base. */
export const API_URL = env("E2E_API_URL", "http://localhost:8380/api/v1").replace(/\/$/, "");
/** The inbound SMTP listener (smtpd), as the test process reaches it. */
export const SMTP_HOST = env("E2E_SMTP_HOST", "127.0.0.1");
export const SMTP_PORT = Number(env("E2E_SMTP_PORT", "2625"));
/** Mailpit's HTTP API: the outbound mail sink the API sends through. */
export const MAILPIT_URL = env("E2E_MAILPIT_URL", "http://localhost:8325").replace(/\/$/, "");
/** The outbound SMTP relay as the API reaches it (entered in the setup wizard). */
export const MAILER_HOST = env("E2E_MAILER_HOST", "mailpit");
export const MAILER_PORT = Number(env("E2E_MAILER_PORT", "1025"));
/** The database the API uses; only the fixtures' DNS stand-in writes to it. */
export const DATABASE_URL = env(
  "E2E_DATABASE_URL",
  "postgres://burnerbyte:burnerbyte-e2e@127.0.0.1:5732/burnerbyte?sslmode=disable",
);
/** Address the API dials to reach the webhook receiver this suite starts. */
export const WEBHOOK_HOST = env("E2E_WEBHOOK_HOST", "");
/** TLS certificate and key the receiver serves (issued for WEBHOOK_HOST by
 *  a CA the API trusts). */
export const WEBHOOK_TLS_CERT = env("E2E_WEBHOOK_TLS_CERT", "");
export const WEBHOOK_TLS_KEY = env("E2E_WEBHOOK_TLS_KEY", "");

/** The stack's MinIO at the endpoint the API and smtpd are configured with
 *  (trusted as the deployment's own storage, so no private range has to be
 *  allowed), with credentials that may create buckets: the second storage
 *  provider the suite adds through the settings UI. */
export const STORAGE_ENDPOINT = env("E2E_STORAGE_ENDPOINT", "minio:9000");
export const STORAGE_ACCESS_KEY = env("E2E_STORAGE_ACCESS_KEY", "bbe2e-root");
export const STORAGE_SECRET_KEY = env("E2E_STORAGE_SECRET_KEY", "bbe2e-root-secret");

/** One password for every account the suite creates. Meets the default policy. */
export const PASSWORD = "E2e-Passw0rd!";

/** A second bucket for moving stored files between providers, as the API
 *  reaches it (the bundled MinIO's address, so it counts as the deployment's
 *  own storage), with credentials allowed to write to it. */
export const ARCHIVE_ENDPOINT = env("E2E_ARCHIVE_ENDPOINT", "minio:9000");
export const ARCHIVE_BUCKET = env("E2E_ARCHIVE_BUCKET", "burnerbyte-archive");
export const ARCHIVE_ACCESS_KEY = env("E2E_ARCHIVE_ACCESS_KEY", "bbe2e-archive");
export const ARCHIVE_SECRET_KEY = env("E2E_ARCHIVE_SECRET_KEY", "bbe2e-archive-secret");
