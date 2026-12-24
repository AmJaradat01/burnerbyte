# Upgrading

Release-specific steps that go beyond `git pull && docker compose up -d --build`.
The [CHANGELOG](CHANGELOG.md) lists every change; this page covers only what an
operator has to do.

## 1.30

### Events of received mail go through an outbox (migration 000068)

Migration 000068 adds the `event_outbox` and `email_count_deltas` tables and
drops the unique index on `webhook_delivery_logs.idempotency_key` (it kept
every retry after the first attempt out of the delivery log). The `migrate`
service applies it; nothing has to be backfilled.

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
- **Dead-lettered events** are listed under **Settings → System → Event
  delivery** and counted in `GET /admin/health`; nothing is dead-lettered
  unless effects keep failing for `workers.outbox_max_age`.
- **Going back** to 1.29: roll back the migration (`migrate down 1`) after
  stopping smtpd; counts recorded but not yet folded into the counters (at
  most a few seconds' worth) are dropped with their table.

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
