// The one place the suite writes to the database directly: standing in for
// DNS. A domain is verified by MX and TXT records the API looks up in public
// DNS, and the test domains (*.e2e.test) cannot have any. Everything else the
// suite does goes through the API, SMTP or the browser.

import { expect } from "@playwright/test";
import pg from "pg";
import { DATABASE_URL } from "./env";

let pool: pg.Pool | undefined;

function db(): pg.Pool {
  pool ??= new pg.Pool({ connectionString: DATABASE_URL, max: 2 });
  return pool;
}

export async function closeDb() {
  await pool?.end();
  pool = undefined;
}

/**
 * Marks a domain's MX, TXT and SPF records verified, as a successful DNS check
 * would. Adding a domain starts a DNS check in the background that records
 * its (negative) result; waiting for that record first keeps it from
 * overwriting the verified state afterwards.
 */
export async function markDomainVerified(domainId: string): Promise<void> {
  await expect
    .poll(
      async () => {
        const r = await db().query(
          "SELECT count(*)::int AS n FROM domain_verification_history WHERE domain_id = $1 AND trigger_source = 'auto_create'",
          [domainId],
        );
        return r.rows[0].n as number;
      },
      { message: `initial DNS check of domain ${domainId}`, timeout: 30_000 },
    )
    .toBeGreaterThan(0);
  const r = await db().query(
    `UPDATE domains SET mx_verified = TRUE, txt_verified = TRUE, spf_verified = TRUE,
            mx_negative_checks = 0, txt_negative_checks = 0, spf_negative_checks = 0,
            dns_last_checked_at = now()
      WHERE id = $1`,
    [domainId],
  );
  if (r.rowCount !== 1) throw new Error(`domain ${domainId} not found`);
}
