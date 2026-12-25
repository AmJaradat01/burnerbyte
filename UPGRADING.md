# Upgrading

This page lists the steps a release needs beyond the usual upgrade:

```bash
git pull && docker compose up -d --build
```

The Docker stack runs migrations automatically. From source, run
`make migrate-up` before starting the new binaries. Unless a section says
otherwise, upgrade the API and smtpd together, and the web app with or after
the API. The [CHANGELOG](CHANGELOG.md) lists every change.

When you skip releases, follow the steps of every release in between, oldest
first.

## 1.33.0

- **`/` no longer shows a public landing page.** Signed-out visitors are sent
  to `/login` (and a fresh install to `/setup`); signed in, `/` is the home
  page as before. Point any link you published at `/login` instead. The
  sign-in page links to `/try` while demo mode is on.
- **No instance is indexed by search engines.** The web app, the API and the
  installer send an `X-Robots-Tag: noindex` header on every response, pages
  carry a matching robots meta tag, and `robots.txt` allows crawling with no
  sitemap so crawlers see the noindex. `/sitemap.xml`,
  `/.well-known/api-catalog` and the social-card images now answer `404`.
  Nothing to configure.
- **`NEXT_PUBLIC_SITE_URL` is gone.** The web image no longer takes it as a
  build argument; remove it from your build if you set it. `FRONTEND_URL` is
  unchanged.

## 1.32.0

- **License changed to the Elastic License 2.0.** BurnerByte is now
  source-available under the Elastic License 2.0 instead of Apache-2.0.
  Nothing changes for self-hosters: running BurnerByte on your own
  infrastructure, for yourself or inside your company, stays free, and so do
  copying and modifying it. Offering BurnerByte to third parties as a hosted
  or managed service now needs written permission from the maintainer
  (see [AUTHORS](AUTHORS)). Releases up to and including 1.31.1 remain under
  Apache-2.0. The images now carry the `LICENSE` and `NOTICE` files in
  `/usr/share/licenses/burnerbyte`. No configuration or data steps.

## 1.31.1

- **Team attachment settings now apply.** A team's `attachments_enabled`
  takes effect, after the domain assignment's and before the domain's and
  organization's. Migration 000074 removes every stored team value of
  `enabled` (a team lead could have set it while it did nothing); stored
  `disabled` values are kept and now stop attachments for that team's
  inboxes. Review your teams' attachment settings after upgrading.
- **Only org admins change a team's attachment setting.** Changing a team's
  `attachments_enabled` requires `org.domains.manage`; a team lead gets `403`
  for it. Team leads keep the other team settings.
- **A saved `demo_enabled` overrides `DEMO_ENABLED`.** Platform settings saved
  in Settings → System are now all restored at startup, the demo switch
  included, and win over the config file and environment. Check the demo
  switch in Settings → System after upgrading.
- **`PUT /admin/platform` changes only the fields it is sent.** Absent fields
  keep their value, `max_inbox_ttl` of `0` or `""` removes the limit, and an
  out-of-range value (a quota of `0`, `password_min_length` below 6) is
  refused with `400` instead of being adjusted. Upgrade the web app with the
  API.
- **Check `BB_PASSWORD_POLICY_BCRYPT_COST`.** Older copies of `.env.example`
  set it to `10`; the default is `12`. If your `.env` came from one, remove
  the line or set `12`. Existing password hashes keep working.

## 1.31.0

- **SSO re-verification `return_to`.** `POST /auth/sso/{provider}/reauth`
  accepts only `/profile/delete` (the default), `/settings?section=general`,
  `/settings?section=storage` and `/settings?section=files`. Anything else,
  including `/settings` and `/settings/storage`, is refused with `400`. API
  clients that send the old values must switch. The bundled web app sends the
  new values from 1.30.1, so upgrade the web app to 1.30.1 or later before or
  with the API.
- **`sslmode=verify-ca` without a root certificate now checks the host
  name.** A `DATABASE_URL` or `EXTERNAL_DATABASE_URL` with `verify-ca` and no
  `sslrootcert` now behaves like `verify-full`. If the server certificate does
  not name the host you connect to, the API and smtpd cannot connect. Add
  `sslrootcert=<CA file>`, or connect by the name on the certificate.
- **Background workers have a 5-minute statement limit by default**
  (`database.worker_statement_timeout`, `BB_DATABASE_WORKER_STATEMENT_TIMEOUT`).
  A cancelled statement is logged as a warning and the job continues on its
  next run. If your `.env` or `config.yaml` was copied from the 1.30.1
  examples, it sets this to `0s` (no limit): remove the line or set `5m`. Set
  `0` to keep no limit.

## 1.30.1

- **Migration `000073`** builds a search index on `users` with
  `CREATE INDEX CONCURRENTLY`, so writes continue while it builds. If the
  build is interrupted, run
  `DROP INDEX CONCURRENTLY idx_users_search_trgm;` and migrate again.
- **Database time limits.** New settings, all optional:

  | Setting | Default | Purpose |
  |---|---|---|
  | `database.statement_timeout` | `30s` | Limit for each statement of an API request or of smtpd. A timeout answers `503 query_timeout`. |
  | `database.worker_statement_timeout` | `0` (1.31.0: `5m`) | Limit for each statement of the background workers. |
  | `database.reports_max_conns` | `5` | Separate connection pool for the heavy read endpoints (analytics ranges, audit logs and exports, admin stats, stored files, storage usage). |
  | `database.reports_statement_timeout` | `60s` | Limit for a whole report request. |

  Raise `statement_timeout` if you delete organizations with several hundred
  thousand stored emails: the delete runs as one statement.
- **Check `max_connections`.** Each API process opens up to
  `database.max_open_conns` plus `database.reports_max_conns` connections (30
  by default), and each smtpd up to `database.max_open_conns`. PostgreSQL's
  `max_connections` must cover every replica.
- **Do not put `statement_timeout` in `DATABASE_URL`.** The migration job
  shares that URL and must run without a limit. Use the settings above.
- **API changes (additive).** `GET /admin/users` accepts `search`, `filter`
  and `org_id`; `GET /orgs/{orgId}/members` accepts `search`; the API key and
  webhook lists return a `summary`. A `search` longer than 200 characters is
  refused with `400`.

## 1.30.0

1.30.0 adds storage providers, a platform owner, moving stored files and an
event outbox for received mail.

- **Run the upgrade when no long transaction or report is using the
  `attachments` table.** Migrations `000064` to `000072` do not rewrite
  `attachments` or `emails`, but `000064` takes a brief exclusive lock on
  `attachments`. If an index build in `000067`, `000070`, `000071` or `000072`
  is interrupted, drop the invalid index concurrently
  (`idx_attachments_provider_id`, `idx_attachments_created`,
  `idx_attachments_size` or `idx_attachments_filename_trgm`) and migrate
  again.
- **Upgrade the API before or together with smtpd.** A 1.29 API next to a
  1.30 smtpd stores a second notification for every received email and counts
  it twice.
- **Check the platform owner.** Only the platform owner can change storage.
  Migration `000065` picks the account that completed setup, or else the
  oldest system admin. Check who it is with `GET /api/v1/admin/storage/owner`
  or under **Settings → Storage**, and transfer the role there if needed.
- **Storage keeps working.** Your current storage becomes the active provider
  **Bundled storage**. The `minio:` settings (`BB_MINIO_*`) keep configuring
  it until the owner saves its settings in the app; from then on the database
  copy is used.
- **Storage API.** `PUT /admin/config/storage` now answers `410`. Manage
  storage with `/admin/storage/providers`.
- **Private storage endpoints.** A provider endpoint on a private network
  must be listed in `security.storage_allowed_cidrs`
  (`BB_SECURITY_STORAGE_ALLOWED_CIDRS`). The bundled MinIO is allowed without
  it.
- **Webhook receivers.** An event can now arrive more than once. De-duplicate
  on the `X-BurnerByte-Event-ID` header (or the body's `id`).
  `X-BurnerByte-Delivery-ID` is now `<event id>:<webhook id>`.
- **New optional outbox settings:** `workers.outbox_interval` (`5s`),
  `workers.outbox_batch_size` (`100`), `workers.outbox_max_age` (`24h`) and
  `workers.outbox_retention` (`168h`).

To set up S3, R2, Azure or GCS, see
[Storage](https://burnerbyte.com/docs/concepts/storage/) for the settings and
permissions each provider needs.

### Rolling back to 1.29

1. Make **Bundled storage** the active provider again, and move every file
   back to it under **Settings → Stored files**. Check with
   `GET /admin/storage/usage`. 1.29 cannot find attachments stored on other
   providers.
2. Stop smtpd.
3. Run the down migrations to `000063` with the 1.30 migration files.
   Events still in the outbox and storage settings saved in the app are
   dropped.
4. Start the 1.29 API and smtpd together.

## 1.29.0

- **MinIO is built from source.** The first build after upgrading compiles
  MinIO, which adds a few minutes once and needs `proxy.golang.org` and
  `sum.golang.org` (or your `GOPROXY`). The existing `miniodata` volume is
  used as it is, and going back to the previous image is safe.
- **Migration `000062` rewrites the `emails` table** to replace its search
  index, under an exclusive lock. Plan for about 25 seconds per 50,000 stored
  emails. During that time smtpd waits to store new mail (retrying from its
  spool) and inbox pages wait to load; nothing is lost.
- **PostgreSQL extensions.** The migration needs `pg_trgm` and `btree_gin`.
  With `EXTERNAL_DATABASE_URL`, the database user must be allowed to create
  them, or an administrator creates them first.
- **Migration `000063`** fills the new analytics tables from existing data.
  Expect it to take about as long as a scan of `daily_email_stats`.

## 1.28: PostgreSQL 19, Redis 8, Node 26

| Component | 1.27 | 1.28 | Supported |
|---|---|---|---|
| PostgreSQL (bundled) | 16 | 19 | 16, 17, 18 and 19 |
| Redis (bundled) | 7 | 8 | Redis 7 and 8, Valkey 8 |
| Node.js (web image, source builds) | 22 | 26 | 26 |

Who has to act:

- **Docker Compose with the bundled database:** upgrade the database once
  with `scripts/upgrade-postgres.sh`, as described below.
- **Docker Compose with `EXTERNAL_DATABASE_URL`:** nothing. Your server can
  stay on PostgreSQL 16 to 19.
- **Running from source:** install Node 26 and corepack
  (`npm install --global corepack && corepack enable`).

Redis needs no action: Redis 8 reads the data Redis 7 wrote.

If you start 1.28 without upgrading the database, `docker compose up` stops at
the `postgres-preflight` job before anything writes data, and
`docker compose logs postgres-preflight` explains why.

### Upgrading the database

1. Back up the `secrets` volume and the database.
2. Check out the new release:

   ```bash
   git fetch --tags && git checkout v1.28.1
   ```

3. Run the upgrade. It needs free disk space of about twice the old data
   directory and takes as long as a dump and restore of your data.

   ```bash
   scripts/upgrade-postgres.sh
   ```

   Pass `-p <project>` if the stack runs under another Compose project name,
   and `--backup-dir <dir>` to choose where the dump goes (default
   `backups/postgres-16-to-19-<timestamp>/`).

4. Start the stack and check that `api`, `smtpd` and `postgres` are healthy:

   ```bash
   docker compose up -d --build
   docker compose ps
   ```

The script stops the application, dumps the PostgreSQL 16 data from the
`pgdata` volume, restores it into PostgreSQL 19 in a new `postgres-data`
volume, and compares row counts and schema objects between the two. It stops
at the first error and never deletes anything: the old volume stays untouched.
To retry after a failure, remove the new volume first:

```bash
docker compose down
docker volume rm <project>_postgres-data
```

The backup directory holds a full dump, including password hashes. It is
readable by its owner only. Delete it when you no longer need it.

### Rolling back

```bash
docker compose down               # never with -v: that deletes the volumes
docker volume rm <project>_postgres-data <project>_redisdata
git checkout v1.27.2
docker compose up -d --build
```

Data written after the upgrade is not carried back. After a rollback,
`pgdata` holds your newest data; to upgrade again, run
`scripts/upgrade-postgres.sh` again. `postgres-preflight` refuses to start an
out-of-date PostgreSQL 19 copy.

Redis 7 cannot read files written by Redis 8, which is why `redisdata` is
removed. Redis holds only short-lived state. To make sure a token revoked just
before the rollback stays revoked, keep the stack down for one access-token
lifetime (`jwt.access_ttl`, 15 minutes by default).

### Cleaning up

Once you will not roll back:

```bash
docker volume rm <project>_pgdata
rm -r backups/postgres-16-to-19-*
```

### Redis 8 licence and Valkey

Redis 8 is available under the AGPLv3, RSALv2 or SSPLv1. BurnerByte runs the
unmodified official `redis` image as a separate service and does not include
or link Redis code.

[Valkey](https://valkey.io) 8 (BSD-licensed) works as a drop-in replacement.
Add a `docker-compose.override.yml`:

```yaml
services:
  redis:
    image: valkey/valkey:8-alpine
  redis-sync-password:
    image: valkey/valkey:8-alpine
```

Valkey 8 cannot read files written by Redis 8, so switch on an empty volume:
stop `redis`, remove `<project>_redisdata`, then run `docker compose up -d`.
An external Redis or Valkey works through `EXTERNAL_REDIS_URL`.

## 1.25.0: generated secrets

From 1.25.0, Docker Compose generates its secrets on first boot. The first
`up` after upgrading generates new Postgres, Redis and MinIO passwords and
applies them to the existing volumes. It does not generate an encryption key
for an existing database, because a new key could not decrypt values already
stored in plaintext. Set `ENCRYPTION_KEY` in `.env`, then save the SSO, SMTP
and storage settings again to encrypt them.
