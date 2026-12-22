# Upgrading

Release-specific steps that go beyond `git pull && docker compose up -d --build`.
The [CHANGELOG](CHANGELOG.md) lists every change; this page covers only what an
operator has to do.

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

and `docker compose logs postgres-preflight` says what it found. Nothing has
been changed at that point: postgres was not started, and the old volume was
only read.

### Upgrading the database

1. Back up as you normally would: the `secrets` volume and the database. The
   script also keeps a full dump, but an independent backup costs little.
2. Check out the new release, from the repository directory:

   ```bash
   git fetch --tags && git checkout v1.28.0
   ```

3. Run the upgrade. It needs Docker and about twice the database's size in free
   disk space; it takes as long as a dump and a restore of your data.

   ```bash
   scripts/upgrade-postgres.sh
   ```

   Pass `-p <project>` if the stack runs under a project name other than the
   directory's, and `--backup-dir <dir>` to choose where the dump goes (default
   `backups/postgres-16-to-19-<timestamp>/`).

4. Start the stack and check it:

   ```bash
   docker compose up -d --build
   docker compose ps
   ```

   `postgres-preflight` should have exited with 0, and `api`, `smtpd` and
   `postgres` should be healthy. Sign in and open an inbox.

The script:

1. stops `api` (which also runs the background workers), `smtpd`, `frontend`
   and `postgres`, and refuses to continue while any container still has the
   old volume mounted;
2. starts the PostgreSQL 16 image on the old volume with no network, counts the
   rows of every table, and dumps the whole cluster with PostgreSQL 19's
   `pg_dumpall`;
3. creates `postgres-data`, initialises PostgreSQL 19 in it with the role and
   password from the `secrets` volume, and restores the dump;
4. updates planner statistics, counts every table again and stops with an
   error unless every count and the migration version match;
5. stops its temporary containers and prints the next steps.

It never deletes anything. If it fails, the old volume is unchanged and the
stack can be started on the previous release again (see Rolling back). To try
again, remove the new volume first: the script refuses to restore into a volume
that already holds a cluster.

```bash
docker compose stop postgres && docker compose rm -f postgres
docker volume rm <project>_postgres-data
```

The backup directory holds the dump (every row, and the database role's
password hash), both sets of row counts and the restore log. It is created
readable by its owner only, and `backups/` is ignored by git and by the Docker
build context. Delete it once you no longer need it.

### Rolling back

The previous release still reads the old `pgdata` volume, which the upgrade did
not change. Anything written after the upgrade is not carried back.

```bash
docker compose down               # never with -v: that deletes the volumes
docker volume rm <project>_redisdata
git checkout v1.27.2
docker compose up -d --build
```

Redis 7 cannot read the files Redis 8 writes, hence the second line. Redis
holds only short-lived state (caches that are rebuilt from the database,
rate-limit and lockout counters, sign-in and WebSocket tickets, and the marks
that cut off revoked access tokens before they expire). Leaving the stack down
for one access-token lifetime (`jwt.access_ttl`, 15 minutes by default) before
starting it again keeps a token revoked just before the rollback from working.

### Cleaning up

Once 1.28 has run long enough that you will not roll back:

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
