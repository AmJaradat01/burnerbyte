# Upgrading

Release-specific steps that go beyond `git pull && docker compose up -d --build`.
The [CHANGELOG](CHANGELOG.md) lists every change; this page covers only what an
operator has to do.

## 1.31.0

### Breaking changes

- **SSO re-verification no longer accepts `/settings` or
  `/settings/storage` as `return_to`.** 1.30.1 deprecated them; 1.31.0
  removes them. `POST /auth/sso/{provider}/reauth` now answers `400` for
  either, like any other unlisted page. The accepted values are exactly
  `/profile/delete` (the default), `/settings?section=general`,
  `/settings?section=storage` and `/settings?section=files`. The 1.30.1 web
  app already sends only these, so nothing changes for users of the
  bundled web app; an API client that still sends an old value must switch
  to the section form. Upgrade the web app to 1.30.1 or later before (or
  with) the API. A re-verification that a 1.30.0 server started with an old
  value and a 1.31.0 server completes comes back to `/profile/delete`
  instead of the settings page; the user just starts it again there.
  `/settings/storage` stays a web page that forwards bookmarks to the
  storage section.

### Behaviour changes

- **`sslmode=verify-ca` without a root certificate now checks the host
  name.** The PostgreSQL driver (pgx 5.14.0) fixes a vulnerability where
  `verify-ca` with no `sslrootcert` (nor `~/.postgresql/root.crt`) accepted
  any publicly trusted certificate for any host. Such a `DATABASE_URL` or
  `EXTERNAL_DATABASE_URL` now behaves like `verify-full`: if the server's
  certificate does not name the host you connect to, the API and smtpd fail
  to connect. Give the server's CA with `sslrootcert=` to keep `verify-ca`,
  or connect by the name on the certificate. `require`, `verify-full` and
  `verify-ca` with a root certificate are unchanged.

- **Background workers now have a query time limit by default.**
  `database.worker_statement_timeout`
  (`BB_DATABASE_WORKER_STATEMENT_TIMEOUT`) defaults to `5m` instead of `0`.
  PostgreSQL cancels any statement of the API's background workers (cleanup,
  retention, analytics and admin stats, the storage mover, the storage
  deletion queue and orphan sweep, invite expiry, the DNS recheck, webhook
  maintenance) that runs longer. The workers work in batches, so on a
  database of 600,000 emails and 400,000 attachments the slowest of their
  statements took 0.72 seconds; the limit only stops one that is stuck, for
  example waiting on a lock. A cancelled statement is logged at warning
  level with the job's name (`worker run stopped: a query ran out of time`
  and `database: query cancelled ... job=<name>`), its transaction is
  rolled back, and the job carries on at its next run. To keep the old
  behaviour set it to `0`. **Check your configuration:** the 1.30.1
  `.env.example` and `config.example.yaml` set it to `0s` explicitly, so an
  install whose `.env` or `config.yaml` was copied from them keeps no limit
  until that line is removed or changed to `5m`. A value below a few seconds is not recommended: a batch that waits
  briefly for a row a request holds would then be retried on every run.
- **The expired-email cleanup deletes 1,000 emails a statement** instead of
  all of them in one, and **a storage move resolves its files 20,000 a
  statement** when it starts. The first run after downtime takes about as
  long as before in total, but each statement is short, the work already
  committed is kept if the run is interrupted, and neither grows with the
  backlog or the number of stored files. Nothing to do.

## 1.30.1

Run the migrations, then upgrade the API, smtpd and the web app. The new
`database.*` settings below are optional and their defaults fit a typical
install.

- **Migration `000073`** adds a trigram index on `users` (address and display
  name) for searching the user and member lists on the server. It is built
  with `CREATE INDEX CONCURRENTLY`, so sign-ups and profile changes go on
  while it builds; on 200,000 users it took about 6 seconds, and it brought a
  search's count from a full scan (114 ms) to an index scan (under 10 ms). If
  the build is interrupted it leaves an INVALID index: drop it
  (`DROP INDEX CONCURRENTLY idx_users_search_trgm`) and run the migrations
  again.
- **Upgrade the API and smtpd together**, from the same release and the
  same configuration: both apply the new `database.statement_timeout`, and
  smtpd now writes a received email's audit entry in the statement that
  stores the email. Mixed replicas during a rolling upgrade are safe: a
  1.30.1 smtpd completes the outbox rows a 1.30.0 smtpd stored (writing their
  audit entry once), and a 1.30.0 smtpd does nothing more for rows that no
  longer name the audit effect. Upgrade the web app with or after the API:
  its Users & Members search relies on the new `search` parameter.

### Database time limits and a reports pool

- **Every statement of an API request and of smtpd has a time limit**,
  `database.statement_timeout` (`BB_DATABASE_STATEMENT_TIMEOUT`, `30s`).
  PostgreSQL cancels a statement that runs longer, and the API answers
  `503` with code `query_timeout` and a `Retry-After` header instead of a
  `500`; the statement is logged at warning level (`database: query
  cancelled: it ran out of time`, with the pool, the elapsed time and the
  statement's text without its values). `0` leaves the server's default.
  Single requests that do a lot of work in one statement are the ones to
  watch: deleting an organization, team, domain or account cascades to its
  inboxes, emails and attachments in one statement, which on PostgreSQL 16
  took about half a second per 10,000 emails, so 30 seconds covers an
  organization with several hundred thousand stored emails. Raise the limit
  if you delete larger ones.
- **Background workers have their own limit**,
  `database.worker_statement_timeout` (`BB_DATABASE_WORKER_STATEMENT_TIMEOUT`,
  `0`: no limit, as before). The retention purges, the expired-email cleanup
  (one statement for all expired emails), the storage mover, the deletion
  queue and the orphan sweep can legitimately run long, for example after
  downtime; set a limit only if you prefer a sweep to fail and retry on its
  next run over running long. smtpd's outbox worker and count folder work
  in batches (100 events, 500 completions, 1,000 counts a statement) and
  stay within `database.statement_timeout`.
- **Reports run on a pool of their own.** The heavy read endpoints, the
  analytics range and its CSV export (organization and team), the audit log
  list and export and the platform audit list, admin system stats, the
  Stored files list and its totals, and storage usage, take connections from
  a second pool, `database.reports_max_conns` (`BB_DATABASE_REPORTS_MAX_CONNS`,
  `5`), so that a burst of reports waits for those instead of taking the
  connections sign-ins and mail need. Each report has
  `database.reports_statement_timeout` (`BB_DATABASE_REPORTS_STATEMENT_TIMEOUT`,
  `60s`) for all of its database work, waiting for a reports connection
  included, and answers `503 query_timeout` past it; the response then has
  `server.write_timeout` more to be sent, also when the report took longer
  than the server's write timeout. The exports read their rows (at most
  10,000 audit entries, one row per bucket of an analytics range) before
  sending the first byte, so this deadline bounds the whole export and a
  slow download never holds a database connection. `0` connections runs
  reports on the main pool, still within their deadline.
- **Connections.** The API opens up to `database.max_open_conns` plus
  `database.reports_max_conns` connections (30 by default) and smtpd up to
  `database.max_open_conns`; make sure PostgreSQL's `max_connections` covers
  every replica.
- **Migrations are not limited**: the `migrate` job connects on its own,
  without these settings. Do not put `statement_timeout` into
  `DATABASE_URL` (or `EXTERNAL_DATABASE_URL`), which the migration job
  shares; use the settings above.
- **Admin system stats** (`GET /admin/stats` and the live admin dashboard)
  are read in one statement instead of twelve, without the fallbacks that
  counted every stored email or summed every email's size when a counter
  query failed: an error is now reported as one.

### API changes

- **For API clients, all additive:** `GET /admin/users` takes optional
  `search`, `filter` and `org_id` parameters and adds `counts` (and, with
  `org_id`, each row's `org_role`, `membership_id` and `member_created_at`);
  `GET /orgs/{orgId}/members` takes `search`; the API key and webhook lists
  add a `summary` of the whole list. Without the new parameters the lists
  are what they were. A `search` longer than 200 characters is refused
  with 400, on these lists and on the team list and team member list,
  whose `search` now also matches `%`, `_` and `\` literally.
- **Deprecated SSO return paths.** `return_to` on `POST /auth/sso/{provider}/reauth` now names settings pages
  as `/settings?section=general`, `/settings?section=storage` and
  `/settings?section=files`, matched exactly. The 1.30.0 values `/settings`
  and `/settings/storage` are still accepted (and come back to the general
  and storage sections) so re-verifications started before the upgrade
  finish where they began; they will be refused from 1.31.0, so send the
  new values.

## 1.30

1.30 adds storage providers besides MinIO, a platform owner who alone
changes storage, moving stored files between providers, and an event
outbox that makes a received email's webhooks, audit entry and live update
survive a crash. In short:

- **Migrations `000064` to `000072`** run with the `migrate` service as
  usual. None rewrites `attachments` or `emails`; on 200,000 attachment rows
  each took between 0.06 and 1.4 seconds and held up reads and writes for a
  few milliseconds at most (see "Migrations and locking" below). Run the
  upgrade when no long transaction or report is using `attachments`.
- **The platform owner is picked for you** by `000065` (the account that
  completed setup, or the oldest system admin); check who it is after the
  upgrade (see "The platform owner" below).
- **Upgrade the API and smtpd together**, the API first or both at once: a
  1.29 API next to a 1.30 smtpd stores a second notification for every
  received email and counts it twice (see "Events of received mail go
  through an outbox").
- **Storage keeps working as before**: what you use today becomes the active
  provider **Bundled storage**. Other providers are added under **Settings →
  Storage**, and files are moved between them under **Settings → Stored
  files**.
- **Webhook receivers** may now receive an event more than once and should
  de-duplicate on the new `X-BurnerByte-Event-ID` header.

### Storage providers and the platform owner

Nothing to do to keep working as before: the storage you use today becomes
the provider named **Bundled storage**, every existing attachment is recorded
as stored on it, and it stays active. What changes is who can change storage,
and how.

**The platform owner.** Storage is now changed by one account, the platform
owner, not by every system admin. Migration `000065` picks it:

1. the account that completed the setup wizard (`setup_state.completed_by`),
   if it is still a system admin (recorded as `assigned_via = setup`);
2. otherwise the oldest system admin by creation time (recorded as
   `oldest_admin`; the migration prints which account it chose as a
   `NOTICE`);
3. no one, if setup was never completed. The account that completes the
   wizard becomes the owner.

Check who it is with `GET /api/v1/admin/storage/owner`, or in SQL:

```sql
SELECT u.email, o.assigned_via, o.since FROM platform_owner o JOIN users u ON u.id = o.user_id;
```

The owner hands the role to another system admin with
`POST /api/v1/admin/storage/owner/transfer` (their password, and the new
owner's email typed back); both are emailed and the change is audited
(`admin.platform_owner_transferred`). The database keeps exactly one owner,
always a system admin: the owner cannot be demoted or deleted until the role
has been transferred (account deletion lists it as a blocker), and of two
transfers started at once one wins and the other is refused with
`owner_changed`. Other system admins keep read access to storage: the
provider list, usage, the owner and the read-only connection check.

**Settings → Storage** is where the owner does all of this in the web app:
the providers with their usage and last test, a form for each kind and
sign-in method with a connection test that shows each step (saving needs a
passing test of exactly those settings), Activate and Remove with the name
typed back, and Transfer ownership. Other system admins see the same page
read-only, naming the owner, and user management labels the owner and says
why they cannot be deleted or demoted. Editing a saved provider tests the
changed settings with its stored secret, so a secret need not be typed again
(`provider_id` on `POST /admin/storage/providers/test`), and `GET
/admin/storage/owner/candidates` lists the system admins the role can go to.

**Every change is protected.** Adding, editing, activating and removing a
provider, and transferring the owner role, need the owner's password again
(the same re-verification and failure limit as password changes,
`security.reauth_max_failures`). Activating and removing also need the
provider's name typed back, and a transfer the new owner's email. Each change
is audited (`admin.storage_provider_created`, `_updated`, `_activated`,
`_removed`, critical severity) and the owner is emailed. Credentials are
encrypted with `encryption.key` (saving a credential without one is refused),
never returned by the API (only which secret fields are set), and never
logged. A provider is saved only after a real connection test passes: the
bucket is checked, and a small object under `.burnerbyte-probe/` is written,
read back, found in a listing and deleted. Tests are rate-limited
(`rate_limit.storage_test`, 10 per minute per client IP).

**Endpoints are checked for SSRF.** A provider's endpoint (and an Azure
connection string's endpoints) must resolve to public addresses, checked
when it is saved and again on every connection. Loopback, link-local
(including the cloud metadata service) and multicast are always refused;
private ranges only when listed in `security.storage_allowed_cidrs`
(`BB_SECURITY_STORAGE_ALLOWED_CIDRS`). This is not applied to the bootstrap
provider while it is configured by file or environment (you chose that
address), nor to a `minio` provider pointing at exactly the MinIO endpoint
the deployment configures (see below), nor to local-disk providers, whose
path may not be a system directory.

**The API.** Everything is under `/api/v1/admin/storage/` (the full reference
is the OpenAPI document):

| Call | Who |
|---|---|
| `GET providers`, `GET providers/{id}`, `GET usage`, `GET kinds`, `GET owner` | any system admin |
| `POST providers` (`kind`, `name`, `config`, `secret`, `password`) | owner |
| `PATCH providers/{id}` (any of `name`, `kind`, `config`, `secret`; a secret field left out keeps the stored one) | owner |
| `POST providers/test` (unsaved settings), `POST providers/{id}/test` | owner |
| `POST providers/{id}/activate` (`password`, `confirm`: the name) | owner |
| `DELETE providers/{id}` (`password`, `confirm`) | owner |
| `POST owner/transfer` (`user_id`, `password`, `confirm`: the new owner's email) | owner |

`PUT /admin/config/storage`, the 1.29 storage editor, now answers `410 Gone`
and points at these endpoints; `GET /admin/config/storage` and
`POST /admin/infra/test-storage` remain as a read-only summary and check of
the active provider. API keys cannot call any of them.

**Several providers at once.** Exactly one provider is active and receives
new attachments. Every attachment records the provider it was written to,
and is read, downloaded and deleted there, whichever provider is active now.
So activating a new provider does not move or break old attachments; they
stay where they are until they expire. A provider cannot be removed while it
is active, holds attachments, or has objects waiting to be deleted from it
(the refusal gives the counts). Existing files can be moved between
providers under **Settings → Stored files** (see "Moving stored files"
below). Downloads use a short-lived signed link straight to the provider
where it can sign one, and otherwise go through the API
(`/emails/{id}/attachments/{aid}/content`); set `storage.signed_links: false`
(`BB_STORAGE_SIGNED_LINKS=false`) to always serve through the API, for example
when browsers cannot reach the provider.

**Configuration file or database: which wins.** The `minio:` section and
`BB_MINIO_*` keep configuring the bootstrap provider, as before, and changes
there apply at the next start. Whether it is MinIO (an endpoint is
configured) or the local `./data/attachments` directory (none is) is decided
the first time 1.30 starts and recorded, so a later change of configuration
cannot make the app look for existing objects on a different kind of store.
Settings the 1.29 editor saved in the database (the `storage` row of
`system_config`) still apply on top of the file. Once the owner saves the
bootstrap provider's settings through the API, the database copy wins from
then on and the `minio:` section is no longer read for it. Its endpoint
stays trusted all the same when it is exactly the MinIO host and port the
deployment configures (`minio.endpoint`, `BB_MINIO_ENDPOINT`): the bundled
MinIO on the internal Docker network keeps working without listing that
network in `storage_allowed_cidrs`, and so does any provider of kind `minio`
added for that same server (another bucket on it, for example). Any other
internal host, including another port of the same host, is still refused
unless its range is listed in `storage_allowed_cidrs`. Every
other provider lives only in the database. A change made through the API is
broadcast, and the API and smtpd processes rebuild their clients without a
restart.

**The setup wizard** chooses the first provider in its Object Storage step:
the bundled storage is selected, and any other kind must pass a connection
test before the wizard goes on. Through the API, `GET
/api/v1/setup/storage/kinds` lists the kinds, and
`/setup/test-storage` and the `storage` step of `/setup/complete` take
`{kind, name, config, secret}`. Leaving the step out, or `kind: bundled`,
keeps the bundled storage. Any other choice is SSRF-checked and tested before
anything is written, and is saved and activated in the same transaction that
completes setup. The 1.29 body (`endpoint`, `access_key`, `secret_key`,
`bucket`, `use_ssl`) is still accepted.

### Setting up each kind of provider

Each provider needs a bucket (container, for Azure) that exists. Turning on
`create_bucket` lets BurnerByte create it, which needs a broader permission
than the ones below; it is simpler to create the bucket yourself. Keep the
bucket private: downloads are signed per request. Use a bucket for
BurnerByte alone, since the orphan sweep deletes objects under
`attachments/` that no attachment refers to. The permissions below are what
BurnerByte uses: check, put, get, list and delete objects, and sign
download links.

**MinIO** (`kind: minio`): `endpoint` (`host:port` or a URL), `use_ssl`,
`bucket`, `access_key_id` and `secret.secret_access_key`. A least-privilege
MinIO policy is the S3 one below with your bucket name; the bundled stack's
`minio-init` job already creates such a user.

**Local disk** (`kind: local`): `path`, a directory the API and smtpd
processes can both write (on a shared volume when they run in separate
containers). System directories (`/proc`, `/sys`, `/dev`, `/etc`, `/boot`,
`/bin`, `/sbin`, `/lib`, `/lib64`, `/usr`) are refused. Downloads always go through the
API.

**AWS S3** (`kind: s3`): `region`, `bucket`, and either `auth_mode:
access_key` with `access_key_id`, `secret.secret_access_key` (and
`secret.session_token` for temporary keys), or `auth_mode: default_chain`,
which uses the environment (`AWS_ACCESS_KEY_ID`...), the shared credentials
file, then the role of the EC2 instance, ECS task or EKS service account
(IRSA). `endpoint` is only for S3-compatible services; `addressing` is
`auto` (virtual-hosted, path-style for dotted names), `path` or `virtual`.
The policy:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "BurnerByteBucket",
      "Effect": "Allow",
      "Action": ["s3:ListBucket"],
      "Resource": "arn:aws:s3:::YOUR-BUCKET"
    },
    {
      "Sid": "BurnerByteObjects",
      "Effect": "Allow",
      "Action": ["s3:PutObject", "s3:GetObject", "s3:DeleteObject", "s3:AbortMultipartUpload"],
      "Resource": "arn:aws:s3:::YOUR-BUCKET/*"
    }
  ]
}
```

`s3:ListBucket` also covers the bucket check (`HeadBucket`), and
`s3:DeleteObject` the batch delete; `s3:AbortMultipartUpload` lets a failed
upload of a large attachment clean up its parts. Add `s3:CreateBucket` only if you turn on
`create_bucket`. With SSE-KMS, the role also needs `kms:GenerateDataKey` and
`kms:Decrypt` on the key.

**Cloudflare R2** (`kind: r2`): `account_id` (the 32-character ID in the
dashboard), `bucket`, `access_key_id` and `secret.secret_access_key` from an
R2 API token, and optionally `jurisdiction` (`eu` or `fedramp`) for a bucket
created in one. The endpoint is
`https://<account_id>.r2.cloudflarestorage.com` and the region `auto`; you do
not enter them. Create the token under **R2 → Manage R2 API Tokens** with the
**Object Read & Write** permission, limited to the BurnerByte bucket. Signed
download links go to the account endpoint, so no public bucket or custom
domain is needed.

**Azure Blob Storage** (`kind: azure`): `account_name`, `bucket` (the
container), and one `auth_mode`:

- `shared_key`: `secret.account_key`. Simple, but the key grants the whole
  account; prefer the others.
- `sas`: `secret.sas_token`, a service SAS on the container with the read,
  add, create, write, delete and list permissions (`racwdl`), HTTPS only.
  Download links then go through the API, since a SAS cannot sign new ones.
  Renew the token before it expires (edit the provider with the new one).
- `connection_string`: `secret.connection_string`; its `BlobEndpoint` is
  SSRF-checked.
- `default_credential`: azidentity's DefaultAzureCredential (managed identity,
  workload identity, or the `AZURE_*` environment variables). Assign the
  identity **Storage Blob Data Contributor** on the container. Signed links
  use a user delegation key, which needs the
  `Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action`
  permission at the storage account (it is in **Storage Blob Delegator**);
  without it downloads go through the API.

`endpoint` overrides `https://<account>.blob.core.windows.net` (sovereign
clouds).

**Google Cloud Storage** (`kind: gcs`): `bucket`, and one `auth_mode`:

- `service_account`: `secret.service_account_json`, a key of a service
  account. Signed links are signed with the key.
- `adc`: Application Default Credentials (GKE workload identity, the
  metadata server of a VM, `GOOGLE_APPLICATION_CREDENTIALS`). Signed links use
  the IAM `signBlob` API, which needs **Service Account Token Creator** on the
  service account itself; without it downloads go through the API.

Grant the service account **Storage Object User**
(`roles/storage.objectUser`) on the bucket: create, get, list and delete
objects, nothing at project level. `project_id` is needed only with
`create_bucket`, which also needs `storage.buckets.create`.

### Moving stored files

**Settings → Stored files** is for system admins: every stored
file (email attachments) with its organization, inbox, size, age and the
provider it is on, filtered by organization, type, provider, age and file
name, with totals. Other system admins can browse it; only the platform
owner moves files or changes where new files go.

**New files only.** Makes another provider active without moving anything:
new files go there, old files stay and keep working where they are. It is
the same switch as Activate under **Settings → Storage**: the provider's
saved settings are tested again first, and it is audited
(`admin.storage_provider_activated`, with the provider that was active
before) and emailed exactly as an activation. The move history keeps an
entry for it too (`admin.storage_migration_new_files_only`).

**Moving files.** Select rows, a page, or every file matching the filters
(the filter is resolved to a list of files when the move starts; "also move
matching files that arrive while it runs" picks up later ones before it
finishes). Choose a target whose connection test passed (it is tested again
before the move starts), what happens to the old copies, how many files to
copy at once (`storage.move_concurrency`, default 4, at most 32) and an
optional bandwidth limit; then type the target's name and your password (an
account without a password signs in again with its identity provider).
Each file is streamed to the target, read back and checked against the
source's size and SHA-256, and only then switched over, in a transaction
that skips it if the file was deleted or changed meanwhile (its copy on the
target is then queued for deletion). Downloads keep working throughout:
before the switch from the old provider, after it from the new one. A file
that fails is retried with backoff (5 attempts); the failure report lists
each file with its last error, and "Retry failed" queues them again. The move
can be paused, resumed or cancelled; cancelling stops new copies, and files
already moved stay moved. Progress (files, bytes, rate and time left) is
polled every two seconds with an ETag. Only one move runs at a time. The
mover runs in every API process, claims files with `SKIP LOCKED` and a
lease, and resumes after a restart or a crash; a file is never copied by two
processes at once.

**Old copies.** Delete them once each file is moved (still after a safety
window, `storage.move_source_safety_window`, default 20 minutes and never
less than the signed-link lifetime plus a minute, so links already handed
out keep working), after a number of days (1 to 365), or keep them. Deletion
goes through the existing deletion queue on the old provider. Kept copies
are listed with the move and can be deleted from its details later; while
any remain, that provider cannot be removed (the refusal counts them), and
neither can a provider an active move is copying to.

Every start, pause, resume, cancel, retry, deletion of kept copies and the
end of each move is audited (`admin.storage_migration_*`) and emailed to the
owner. The API is under `/admin/storage/files` and
`/admin/storage/migrations` (see the OpenAPI document); starting a move is
rate-limited like connection tests (`rate_limit.storage_test`).

### Events of received mail go through an outbox

smtpd now stores a received email, its attachment rows (on the active
storage provider), its notification, a record of its analytics counts and an
outbox row naming its webhook and live-update events in one INSERT
statement, so they commit together; from 1.30.1 the same statement also
writes the `email.received` audit entry, which 1.30.0 wrote as a third
outbox event. It performs the events right after the
commit, and a worker in every smtpd replica repeats whatever a crash, a
restart or a Redis outage left undone. Migration `000068` adds the
`event_outbox` and `email_count_deltas` tables and drops the unique index on
`webhook_delivery_logs.idempotency_key` (it kept every retry after the first
attempt out of the delivery log); nothing has to be backfilled.

- **Deploy the API and smtpd together.** smtpd now writes a received email's
  notification and analytics counts itself and marks its live event as
  already stored; the 1.30 API forwards such events without recording them
  again. A 1.29 API next to a 1.30 smtpd would store a second notification
  and count the email twice, so upgrade the API before or with smtpd.
- **New settings**, all optional (defaults in brackets):
  `workers.outbox_interval` (`BB_WORKERS_OUTBOX_INTERVAL`, 5s): how often each
  smtpd replica looks for events the first attempt did not finish;
  `workers.outbox_batch_size` (100); `workers.outbox_max_age` (24h): how long
  an event's effects are retried before it is dead-lettered;
  `workers.outbox_retention` (168h): how long completed events are kept.
- **Webhook receivers.** Deliveries carry a new `X-BurnerByte-Event-ID`
  header and an `id` in the body; the same event can arrive more than once
  and always carries the same id, so de-duplicate on it.
  `X-BurnerByte-Delivery-ID` is now `<event id>:<webhook id>`.
- **Dead-lettered events** are listed under **Settings → Event delivery**
  and counted in `GET /admin/health`; nothing is dead-lettered unless
  effects keep failing for `workers.outbox_max_age`.
- **Throughput.** smtpd does more per email than before (the notification
  and the counts were written by every API replica until now, and the
  outbox row and its completion are new). In 1.30.0 that cost about a fifth
  of the tiny-message throughput; 1.30.1 stores the email, its
  attachments, the outbox row and the audit entry in one autocommit
  statement and reads the inbox in one query, which brings smtpd back to
  1.29's throughput. With the ingest benchmark (`go test -run '^$' -bench
  Ingest ./internal/smtp`, 3 recipients a message, PostgreSQL 16 and Redis
  on the same 4-CPU machine, 200,000 inboxes and emails in the database,
  median of four alternating rounds, in recipients a second):

  | Message | Workers | 1.29.0 | 1.30.0 | 1.30.1 |
  |---|---|---|---|---|
  | one line | 1 | 272 | 205 | 329 |
  | one line | 4 | 1,267 | 968 | 1,270 |
  | typical (4 KB text, 12 KB HTML) | 1 | 141 | 123 | 152 |
  | typical (4 KB text, 12 KB HTML) | 4 | 447 | 419 | 478 |

  The API no longer writes a notification or counts per received email.
  If smtpd falls behind, raise `smtp.workers` or run another smtpd replica.

### Migrations and locking

`000064` creates `storage_providers` with the bootstrap provider, and adds
`provider_id` to `attachments` and `storage_deletion_queue`; `000065` creates
`platform_owner` and picks the owner; `000066` validates the attachments
foreign key; `000067` builds `idx_attachments_provider_id` with `CREATE INDEX
CONCURRENTLY`. None rewrites `attachments`: the column is added with a
constant default (a catalog change), the foreign key is added `NOT VALID` and
validated in its own migration under a lock that does not block reads or
writes, and the index is built concurrently.

Measured on PostgreSQL 16 with 200,000 attachment rows (20,000 emails), while
a reader and a writer hit `attachments` every 5 ms; three runs, times include
starting the `migrate` command:

| Migration | Took | Longest read wait | Longest write wait |
|---|---|---|---|
| 000064 | 66–101 ms | 10 ms | 9 ms |
| 000065 | 110–118 ms | 8 ms | 10 ms |
| 000066 | 180–193 ms | 3 ms | 9 ms |
| 000067 | 135–262 ms | 12 ms | 12 ms |

The only exclusive lock (`000064`'s `ALTER TABLE attachments`) is held for
milliseconds, but it has to wait for transactions already using the table, and
queries queue behind it while it waits: run the upgrade when no long
transaction or report is running against `attachments`. If `000067` is
interrupted it leaves an invalid index: `DROP INDEX CONCURRENTLY
idx_attachments_provider_id;` and run the migrations again.

`000068` creates the two outbox tables, empty, and drops one index of
`webhook_delivery_logs`: it took 26 ms and holds no lock on `attachments` or
`emails`.

`000069` creates `storage_migration_jobs` and `storage_migration_items` and
replaces the attachments deletion trigger function so that deleting a file
also releases any old copy a move kept; it does not touch the rows of
`attachments`. `000070` to `000072` build three indexes for the Stored files
page with `CREATE INDEX CONCURRENTLY`: `(created_at, id)`, `(size_bytes, id)`
and a trigram index on `filename` (`pg_trgm`, already used since 1.29). On
the same 200,000 rows `000069` took 83–99 ms, `000070` 0.3–1.4 s, `000071`
0.1–0.3 s and `000072` 0.06–0.7 s, without blocking reads or writes. An
interrupted build leaves an invalid index: drop it concurrently
(`idx_attachments_created`, `idx_attachments_size` or
`idx_attachments_filename_trgm`) and run the migrations again.

### Rolling back

Before going back to 1.29, make the bootstrap provider active again and make
sure every attachment is on it (`GET /admin/storage/usage`; Stored files can
move them back): the down
migration of `000064` drops the provider columns, and 1.29 looks for every attachment on
its one configured backend, so attachments on other providers would no longer
be found (their objects are left in place). Then run the down migrations to
`000063` with the 1.30 `migrate` files (stop smtpd first: counts it recorded
but had not yet folded into the counters, at most a few seconds' worth, and
events still in the outbox are dropped with their tables), and start the
1.29 API and smtpd together. Its storage editor works again from the
`minio:` settings; settings saved through the 1.30 API are dropped with the
table.

### Testing against real clouds

The provider contract suite runs in CI against MinIO, R2-style configuration
on MinIO, Azurite and fake-gcs-server. To run it against real accounts, set
the variables listed in `internal/storage/realcloud_test.go`
(`BB_REALCLOUD_S3_*`, `BB_REALCLOUD_R2_*`, `BB_REALCLOUD_AZURE_*`,
`BB_REALCLOUD_GCS_*`) and run `go test -run RealCloud ./internal/storage/`.
They write and delete objects under a random prefix of a bucket you name.

## 1.29

### MinIO is built from source

Nothing to do. MinIO no longer publishes free images, and
`quay.io/minio/minio` now refuses anonymous pulls, so the stack builds MinIO
from upstream source (`deploy/minio/Dockerfile`). The first
`docker compose up -d --build` after upgrading compiles it, which adds a few
minutes once; it needs `proxy.golang.org` and `sum.golang.org` (or a `GOPROXY`
you set) during the build.

- **Version.** The server moves from RELEASE.2025-09-07T16-13-09Z to the last
  upstream commit (`7aac2a2c`, 2026-02-12), which fixes CVE-2025-62506, and is
  built against patched libraries (see the CHANGELOG). `minio --version` now
  reads `DEVELOPMENT.2026-02-12T20-18-48Z`: upstream stopped tagging releases,
  and that is what its own build reports for an untagged commit.
- **Your data.** The on-disk format is the same (`format.json` xl-single v1,
  erasure format v3, object metadata XL2 v1.3), and upstream did not change
  the storage code in between, so the existing `miniodata` volume is used as
  it is: no data moves and file ownership does not change (root, as before).
  Upgrading a volume with attachments kept every object, ETag and checksum,
  and the app downloads them as before.
- **Going back.** Safe: the 2025-09-07 release reads a volume the new build
  has written to, including objects written after the upgrade. To go back,
  check out 1.28.x; its compose file still names the quay.io image, so you
  need that image cached or an equivalent build.
- **`minio-init`.** If it ever failed with "secret file secret_key is missing"
  (with the official image it did on every start since 1.25.0, and the API did
  not start), that is fixed: the job now names the stack's root password file.

To stop using the bundled MinIO, point storage at AWS S3 or another
S3-compatible service under **Settings → System → Object Storage**. Objects
already in MinIO stay there: copy them across first (for example with
`mc mirror`) if old attachments must stay downloadable. The bundled service
keeps running, unused.

### Email search index

Nothing to do beyond the usual upgrade, but plan for a short pause in mail
storage. Migration `000062` replaces the English full-text vector on `emails`
with a trigram index: it adds a generated column, which rewrites the table, and
builds the index, both under an exclusive lock on `emails`. Measured on
PostgreSQL 16: about 4 seconds for the rewrite and 20 seconds for the index per
50,000 stored emails. While it runs, smtpd waits to store mail (and retries
from its spool if it waits too long) and inbox pages wait to load; nothing is
lost. The migration needs the `pg_trgm` and `btree_gin` extensions, which ship
with PostgreSQL's contrib package (included in the bundled image and in the
common managed services); with `EXTERNAL_DATABASE_URL`, the database user must
be allowed to create them, or an administrator creates them first.

### Analytics activity rollups

Nothing to do by hand. Migration 000063 adds `org_activity_buckets` and
`team_activity_buckets` and fills them from the existing daily and hourly
rollups as part of the normal `migrate` step, so the new date-range view
shows history from the first page load.

- The backfill reads each rollup table once; on large installs expect the
  migration to take about as long as a scan of `daily_email_stats`.
- Emails keep their hour where `hourly_email_stats` has one. Older figures
  (inboxes, storage, team activity) only have a day, so they are placed at
  12:00 UTC of that day: daily, weekly and monthly views are exact, while the
  24-hour view shows that history at noon.
- The new rows are pruned after `BB_WORKERS_ANALYTICS_ACTIVITY_RETENTION`
  (default `17544h`, two years; `0` keeps them forever). A custom range cannot
  start before that window.
- Rolling back with `make migrate-down` (one step) drops both tables; the older
  analytics views do not read them.

## 1.28: PostgreSQL 19, Redis 8, Node 26

| Component | 1.27 | 1.28 | Supported |
|---|---|---|---|
| PostgreSQL (bundled) | 16 | 19 | 16, 17, 18 and 19 |
| Redis (bundled) | 7 | 8 | Redis 7 and 8, Valkey 8 |
| Node.js (frontend image, source builds) | 22 | 26 | 26 |

### Who has to do something

- **Docker Compose with the bundled database** (the default): the database has
  to be upgraded once, with `scripts/upgrade-postgres.sh`, before the new stack
  starts. The steps are below.
- **Docker Compose with `EXTERNAL_DATABASE_URL`**: nothing. The application runs
  on PostgreSQL 16 to 19, so your server can stay where it is.
- **Running from source**: install Node 26 (`.nvmrc`). Node 25 and later no
  longer bundle corepack, so install it once with
  `npm install --global corepack && corepack enable`; it then provides the pnpm
  version pinned in `web/package.json`.

Redis needs no action: Redis 8 reads the data Redis 7 wrote.

### Why the database needs a step

A PostgreSQL data directory can only be opened by the major version that
created it. Up to 1.27 the bundled server was PostgreSQL 16, with its data at
the root of the `pgdata` volume. From 1.28 it is PostgreSQL 19, and its data
lives in a new `postgres-data` volume, under `19/docker`, the layout the
official image uses since 18.

If you start 1.28 without upgrading, `docker compose up` stops with

```
service "postgres-preflight" didn't complete successfully: exit 1
```

and `docker compose logs postgres-preflight` says what it found. No data has
been changed at that point: `postgres-preflight` runs before anything else,
and `init-secrets`, `postgres`, `redis` and `minio` wait for it to succeed, so
none of them started and the old volume was only read. The containers of the
previous release were stopped (compose replaced them with the new release's,
unstarted), so the stack is down until you either upgrade the database or
check out the previous release and run `docker compose up -d` again, which
brings it back on its own data. Up to 1.28.0, `redis` could start before the
preflight failed and leave data Redis 7 cannot read; if `redis` restarts in a
loop with `Can't handle RDB format version` after going back, remove
`<project>_redisdata` (see Rolling back for what it holds).

### Upgrading the database

1. Back up as you normally would: the `secrets` volume and the database. The
   script also keeps a full dump, but an independent backup costs little.
2. Check out the new release, from the repository directory:

   ```bash
   git fetch --tags && git checkout v1.28.1
   ```

3. Run the upgrade. It needs Docker and free disk space of about twice the
   old data directory's size; it takes as long as a dump and a restore of your
   data.

   ```bash
   scripts/upgrade-postgres.sh
   ```

   Pass `-p <project>` if the stack runs under a project name other than the
   directory's, and `--backup-dir <dir>` to choose where the dump goes (default
   `backups/postgres-16-to-19-<timestamp>/`). The commands it prints at the
   end name the project explicitly, so they work from any shell.

4. Start the stack and check it:

   ```bash
   docker compose up -d --build
   docker compose ps
   ```

   `postgres-preflight` should have exited with 0, and `api`, `smtpd` and
   `postgres` should be healthy. Sign in and open an inbox.

The script:

1. measures the old data directory and, before stopping anything, refuses
   unless the disk that receives the dump and the one that holds Docker's
   volumes have room for it (twice the size, plus a tenth and at least
   256 MiB, where they are the same disk). `--skip-space-check` overrides
   this;
2. stops `api` (which also runs the background workers), `smtpd`, `frontend`
   and `postgres`, and refuses to continue while any container still has the
   old volume mounted;
3. starts the PostgreSQL 16 image on the old volume with no network, takes an
   inventory of it, and dumps the whole cluster with PostgreSQL 19's
   `pg_dumpall`;
4. creates `postgres-data`, initialises PostgreSQL 19 in it with the role and
   password from the `secrets` volume, and restores the dump. Only the one
   statement every such restore repeats (creating the database role, which
   already exists) is left out; the restore stops at the first error, and a
   failed or interrupted restore fails the upgrade;
5. updates planner statistics, takes the same inventory of the new cluster and
   stops with an error unless the two are identical. The inventory covers, for
   every database, each table's row count and the number of tables, views,
   indexes (and invalid indexes), constraints of each kind (primary key,
   unique, foreign key, check, exclusion), triggers, functions, sequences with
   each one's last value, the installed extensions, and the migration version
   and dirty flag;
6. records the upgrade in `postgres-data` (see Rolling back), stops its
   temporary containers and prints the next steps, with the exact commands
   for this install.

Until every check has passed, `postgres-data` is marked as an unfinished
upgrade, and `postgres-preflight` will not start PostgreSQL 19 on it. The
script never deletes anything. If it fails, the old volume is unchanged and
the stack can be started on the previous release again (see Rolling back).
To try again, remove the new volume first: the script refuses to restore into
a volume that already holds a cluster, and prints these commands with your
project's name filled in:

```bash
docker compose down     # the one-shot jobs keep the volume mounted
docker volume rm <project>_postgres-data
```

The backup directory holds the dump (every row, and the database role's
password hash), both inventories, the extension versions and the restore log.
It is created readable by its owner only, and `backups/` is ignored by git and
by the Docker build context. Delete it once you no longer need it.

### Rolling back

The previous release still reads the old `pgdata` volume, which the upgrade did
not change. Anything written after the upgrade is not carried back.

```bash
docker compose down               # never with -v: that deletes the volumes
docker volume rm <project>_postgres-data <project>_redisdata
git checkout v1.27.2
docker compose up -d --build
```

`postgres-data` goes because it is out of date as soon as 1.27 writes to
`pgdata`; to move to 1.28 again later, run `scripts/upgrade-postgres.sh`
again, which copies the newest data. Keep `pgdata`: after a rollback it is the
volume with your newest data.

If `postgres-data` is kept, 1.28.1 and later notice: the upgrade records a
checksum of the old cluster's control file, which PostgreSQL rewrites whenever
the cluster starts or stops, and `postgres-preflight` refuses to start the
PostgreSQL 19 copy once `pgdata` has been used since (for copies made by the
1.28.0 script, which kept no record, when `pgdata` was written after the copy
was created). It says so in `docker compose logs postgres-preflight`, and
`scripts/upgrade-postgres.sh` then prints the commands that remove the
out-of-date copy before upgrading again. 1.28.0 would have started on the
copy and hidden everything written since the rollback.

Redis 7 cannot read the files Redis 8 writes, hence `redisdata`. Redis
holds only short-lived state (caches that are rebuilt from the database,
rate-limit and lockout counters, sign-in and WebSocket tickets, and the marks
that cut off revoked access tokens before they expire). Leaving the stack down
for one access-token lifetime (`jwt.access_ttl`, 15 minutes by default) before
starting it again keeps a token revoked just before the rollback from working.

### Cleaning up

Once 1.28 has run long enough that you will not roll back (and not after a
rollback: then `pgdata` is the volume with your newest data):

```bash
docker volume rm <project>_pgdata
rm -r backups/postgres-16-to-19-*
```

The `pgdata` volume stays declared in `docker-compose.yml`, so a fresh install
gets an empty one; it is only read, to detect data from earlier releases.

### Redis 8 licence, and Valkey

Redis 8 is available under the AGPLv3, RSALv2 or SSPLv1, at the user's choice.
BurnerByte uses the unmodified official `redis` image, as a separate service it
talks to over the network; it does not include or link Redis code.

[Valkey](https://valkey.io) 8, a BSD-licensed fork, works as a drop-in
replacement: the application's test suite and the Compose stack pass on
`valkey/valkey:8-alpine`. To use it, add a `docker-compose.override.yml`:

```yaml
services:
  redis:
    image: valkey/valkey:8-alpine
  redis-sync-password:
    image: valkey/valkey:8-alpine
```

Switch on an empty volume: Valkey 8 cannot read the files Redis 8 writes. Stop
`redis`, remove `<project>_redisdata`, then `docker compose up -d`; the same
note about revoked tokens as under Rolling back applies. An external Redis or
Valkey works through `EXTERNAL_REDIS_URL` as before.
