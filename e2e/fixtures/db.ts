// The one place the suite writes to the database directly: standing in for
// what a test cannot wait for or cannot make through the API. A domain is
// verified by MX and TXT records the API looks up in public DNS, and the test
// domains (*.e2e.test) cannot have any; an event is dead-lettered only after
// its effects have failed for a day (workers.outbox_max_age); and the API
// creates one organization per install (POST /orgs refuses a second), while
// an install that already holds several (from before that rule) shows the
// organization switcher. Everything else the suite does goes through the
// API, SMTP or the browser.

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

/**
 * Dead-letters the outbox event of a stored email, as a day of failed
 * attempts would: its live update is left pending with the error a Redis
 * outage records. Returns the event id.
 */
export async function deadLetterEmailEvent(emailId: string): Promise<string> {
  let eventId = "";
  await expect
    .poll(
      async () => {
        const r = await db().query("SELECT id, status FROM event_outbox WHERE aggregate_id = $1", [emailId]);
        eventId = r.rows[0]?.id ?? "";
        return r.rows[0]?.status as string | undefined;
      },
      { message: `outbox event of email ${emailId}`, timeout: 30_000 },
    )
    .toBe("done");
  // The payload smtpd wrote, which was cleared when the row completed: what
  // the live update needs to be published again.
  const r = await db().query(
    `UPDATE event_outbox o
        SET status = 'dead', pending = '{realtime}', attempts = 14,
            last_error = 'realtime: dial tcp 10.0.0.9:6379: connect: connection refused',
            completed_at = NULL, created_at = now() - interval '25 hours',
            payload = jsonb_build_object(
              'email_id', e.id, 'inbox_id', i.id, 'inbox_address', i.full_address, 'org_id', o.org_id,
              'user_id', i.created_by, 'from', e.from_address, 'subject', e.subject,
              'realtime', jsonb_build_object('id', e.id, 'email_id', e.id, 'inbox_id', i.id,
                'from_address', e.from_address, 'to_address', e.to_address, 'subject', e.subject,
                'preview', '', 'size_bytes', e.size_bytes, 'has_attachments', e.has_attachments,
                'spam_score', 0, 'is_read', false, 'received_at', e.received_at))
       FROM emails e JOIN inboxes i ON i.id = e.inbox_id
      WHERE o.id = $1 AND e.id = o.aggregate_id`,
    [eventId],
  );
  if (r.rowCount !== 1) throw new Error(`outbox event ${eventId} not found`);
  return eventId;
}

/**
 * Adds an organization row as an install with several organizations holds
 * one: the bare organization, with no members, teams or settings. Its
 * members, teams and everything in it are then made through the API (see
 * World.secondOrg). Returns its id.
 */
export async function insertOrganization(name: string, slug: string): Promise<string> {
  const r = await db().query("INSERT INTO organizations (name, slug) VALUES ($1, $2) RETURNING id", [name, slug]);
  return r.rows[0].id as string;
}
