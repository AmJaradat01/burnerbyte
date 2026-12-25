# Contributing to BurnerByte

Thank you for helping. This guide covers the development setup, how to propose
a change, and the conventions the codebase follows.

By participating you agree to the [Code of Conduct](CODE_OF_CONDUCT.md). To
report a security problem, follow [SECURITY.md](SECURITY.md) instead of
opening a public issue.

## Development setup

### Prerequisites

- Go 1.26.12 or newer (the `go` directive in `go.mod`)
- Node.js 26 (`.nvmrc`) with pnpm. corepack installs the pnpm version pinned
  in `web/package.json`; Node 25 and later do not bundle corepack, so install
  it once: `npm install --global corepack && corepack enable`
- Docker with Docker Compose v2.24 or newer
- The [golang-migrate](https://github.com/golang-migrate/migrate) CLI

### Getting started

```bash
git clone https://github.com/AmJaradat01/burnerbyte.git
cd burnerbyte

make dev-env         # .env from .env.example, with a generated JWT_SECRET
make docker-infra    # Postgres, Redis and MinIO on 127.0.0.1 (the first run builds MinIO)
make migrate-up

make run-api                          # :8080
make run-smtp                         # :2525  (separate terminal)
cd web && pnpm install && pnpm dev    # :3000  (separate terminal)
```

`.env.example` holds fixed development credentials that match what
`make docker-infra` creates. To run the whole stack in containers instead, use
`docker compose up -d --build` (or `make docker-up`).

### Make targets

| Target | What it does |
|---|---|
| `make dev-env` | Create `.env` from `.env.example` with a generated `JWT_SECRET` |
| `make docker-infra` | Start Postgres, Redis and MinIO with ports on 127.0.0.1 |
| `make docker-up` / `make docker-down` | Start or stop the full stack |
| `make docker-logs` | Follow the stack's logs |
| `make run-api` / `make run-smtp` | Run the API or smtpd from source, with `.env` loaded |
| `make build` | Build `bin/api` and `bin/smtpd` with the version stamped |
| `make migrate-up` / `make migrate-down` | Apply all migrations, or roll back one |
| `make migrate-create` | Create a new numbered migration pair |
| `make migrate-test-db` | Create and migrate the `TEST_DATABASE_URL` database |
| `make migrate-test` | Step every migration up, down and up again, then run a full down and up |
| `make test` | `go test -race ./...` |
| `make lint` | `golangci-lint run ./...` |
| `make web-test` | Web tests, lint and typecheck |
| `make e2e` | The Playwright end-to-end suite |

### Running tests

```bash
make migrate-test-db     # once: create and migrate the test database
make test
make lint
make web-test            # or in web/: pnpm test, pnpm lint, pnpm typecheck
```

Tests that need a database read `TEST_DATABASE_URL`. Tests that need a real
Redis skip unless `TEST_REDIS_URL` is set, for example
`TEST_REDIS_URL=redis://localhost:6379/0 make test`. They use their own keys
and never flush the server.

Run `pnpm typecheck` even when the build passes: `next build` does not check
test files.

Go tests include [`rapid`](https://github.com/flyingmutant/rapid) property
tests. A failing one writes a reproduction file under `testdata/rapid/`; do
not commit it.

### End-to-end tests

`e2e/` holds a Playwright suite that drives the real product: the Go API and
smtpd, a production build of the web app, Postgres, Redis, MinIO and
[Mailpit](https://mailpit.axllent.org) for outgoing mail. Nothing is mocked,
and every main page is checked with axe-core.

```bash
(cd e2e && pnpm install && pnpm exec playwright install chromium)   # once
make e2e
make e2e ARGS="tests/auth.spec.ts --project=desktop"
```

`make e2e` builds the stack from your checkout with Docker Compose
(`docker-compose.yml` plus `e2e/docker-compose.e2e.yml`), runs the suite,
saves container logs to `e2e/.stack/logs/` and removes the stack. Every run
starts from an empty database. The HTML report is in `e2e/playwright-report/`
(`cd e2e && pnpm report`).

To iterate faster, `E2E_MODE=local` builds the API, smtpd and web app on your
machine and runs only the data services in containers:

```bash
E2E_MODE=local scripts/e2e.sh up
E2E_MODE=local scripts/e2e.sh test tests/inbox-mail.spec.ts
E2E_MODE=local scripts/e2e.sh down
```

`scripts/e2e.sh` lists the ports it uses and the variables that change them.
Each test creates its own team, users, domain and inboxes, so tests run in
parallel and in any order. The suite has no DNS, so the fixtures mark test
domains verified directly in the database (`e2e/fixtures/db.ts`).

### Product screenshots

The images in `web/public/screenshots/` are captured from a local stack filled
with fictional demo data:

- `scripts/seed-demo.mjs` fills an empty install with an organization, members,
  teams, custom roles, domains, inboxes with mail, webhooks, API keys,
  sessions and 13 months of analytics. The demo domains do not resolve, so it
  writes what the API cannot create for them (domain verification, webhook
  rows and delivery history, past analytics) directly with `psql`.
- `web/scripts/capture-screenshots.mjs` signs in as the seeded owner and saves
  each screen at 1440x900 with a device scale factor of 2. It needs
  [Playwright](https://playwright.dev) with Chromium
  (`npm i -g playwright && npx playwright install chromium`).

The seed refuses to run once setup is complete, so start from an empty
database:

```bash
# 1. In .env, set these for the session (put them back afterwards):
#      BB_RATE_LIMIT_ENABLED=false          the seed signs in often
#      BB_WORKERS_ANALYTICS_INTERVAL=30s    the platform overview catches up quickly
make docker-infra && make migrate-up
make run-api                                   # :8080
make run-smtp                                  # :2525  (separate terminal)
# Run a local SMTP sink such as Mailpit on 127.0.0.1:1025 for outgoing mail.

# 2. A production build of the web app.
cd web && pnpm install && pnpm build && pnpm start   # :3000  (separate terminal)

# 3. Seed, then capture, from the repository root.
set -a && . ./.env && set +a
node scripts/seed-demo.mjs
node web/scripts/capture-screenshots.mjs             # all screens
node web/scripts/capture-screenshots.mjs home email  # or some
```

Every demo account uses the password `Demo-Passw0rd!` (override with
`SEED_PASSWORD` and `DEMO_PASSWORD`). Both scripts list their other settings
at the top. Wait about 30 seconds after seeding, then capture: countdowns and
relative times are live, and the hourly DNS check eventually marks the demo
domains unverified. Look at every image before committing it.

## Proposing a change

1. Fork the repository and clone your fork.
2. Branch from `develop`: `git checkout -b feature/short-description develop`
3. Commit with the prefixes below.
4. Push to your fork and open a pull request against `develop`, describing
   what changed and how you tested it.

Keep a pull request to one coherent change and include tests for behaviour
you add or fix. For anything large, open an issue first so the approach can be
agreed before you build it.

### Commit messages

| Prefix | Use for |
|---|---|
| `feat:` | New functionality |
| `fix:` | Bug fixes |
| `docs:` | Documentation only |
| `test:` | Tests only |
| `refactor:` | Restructuring with no behaviour change |
| `perf:` | Performance work |
| `build:` / `ci:` | Build system, Docker or pipeline changes |
| `chore:` | Maintenance that fits nothing above |

## Code conventions

- **Go:** `gofmt` and `golangci-lint` (`.golangci.yml`) must be clean.
- **TypeScript:** the ESLint config in `web/`.
- **API responses:** `snake_case` JSON and RFC 3339 timestamps.
- **Configuration:** register every new key with a default in
  `internal/config/config.go`, and add it to both `config.example.yaml` and
  `.env.example`. Without a registered default, a `BB_*` override of a nested
  key is ignored. Tests in `internal/config` check that the three agree.
- **Routes:** every endpoint needs an entry in
  `internal/handler/docs/openapi.json`. A test compares the document with the
  router and fails on a missing or extra operation.
- **Request and response bodies:** define bodies in `components.schemas` of
  `openapi.json` and reference them from the operation. Add the schema and its
  Go type to `schemaContracts` in `internal/handler/openapi_contract_test.go`,
  which checks the schema against the Go type. Build the matching web request
  body in a pure function under `web/src/lib/`, keep `web/src/types` in step,
  and add a case to `web/src/lib/openapi-contract.test.ts`.
- **Migrations:** create them with `make migrate-create`, always write the
  `.down.sql`, and verify with `make migrate-test`. A new permission needs its
  `role_permissions` grants.
- **Versioning:** both binaries carry `main.Version`, set at build time.
  `make build` and `make docker-up` use the nearest tag, with `-dirty` when the
  tree has uncommitted changes; `VERSION=...` overrides it. A plain
  `go build` or `docker compose up` reports `dev`. The version appears in the
  sidebar, under **Settings → System**, in `GET /api/v1/admin/version` and in
  the smtpd startup log.
- **Editors:** enable EditorConfig support (`.editorconfig`).

## Branching model

The project uses git-flow:

- `main`: released code; every release is tagged
- `develop`: the integration branch; all changes land here first
- `feature/*`: branched from `develop`, merged back with `--no-ff`
- `release/*`: branched from `develop`, merged into `main` and `develop`
- `hotfix/*`: branched from `main` for urgent fixes

### Releases (maintainers)

```bash
git flow release start X.Y.Z
# update CHANGELOG.md, and info.version in internal/handler/docs/openapi.json
# commit both
GIT_MERGE_AUTOEDIT=no git flow release finish -m "vX.Y.Z - one-line description" X.Y.Z
git push origin main develop vX.Y.Z
```

`feat:` changes take a minor version bump; `fix:`, `test:` and `docs:` take a
patch. A test checks `info.version` against the newest CHANGELOG heading.

When `main` receives a merge commit titled `Merge branch 'release/X.Y.Z'` or
`Merge branch 'hotfix/X.Y.Z'`, the
[Release workflow](.github/workflows/release.yml) creates the tag `vX.Y.Z` if
it does not exist and publishes a GitHub release with the title and notes from
the matching `## vX.Y.Z (...) — <title>` section of CHANGELOG.md.

Pass the real release message to `-m`: git-flow appends the tag name to it and
quotes it in the merge commit back into `develop`.

Commits and tags are signed with an SSH key. Configure git once so that
signed merges and `GIT_MERGE_AUTOEDIT=no` produce clean commit messages:

```bash
# Let git verify SSH signatures when merging a signed tag.
printf '%s %s\n' "you@example.com" "$(cat ~/.ssh/id_ed25519.pub)" > ~/.ssh/allowed_signers
chmod 600 ~/.ssh/allowed_signers
git config --global gpg.ssh.allowedSignersFile ~/.ssh/allowed_signers

# Remove comment lines (such as the signature block of a merged tag) from messages.
git config commit.cleanup strip
```

With `commit.cleanup strip`, a message line starting with `#` is dropped, so
write issue references inline (`fixes #123`).

## Continuous integration

Every push to `main` or `develop` and every pull request runs
`.github/workflows/ci.yml`. It needs no secrets, so it runs on forks too. The
jobs are:

- **Go** on PostgreSQL 16 and 19: build, vet, `go test -race` with real
  Postgres and Redis, and a round trip of every migration
- **Storage providers:** the provider contract suite against MinIO,
  Azurite and fake-gcs-server
- **Lint:** golangci-lint on the whole tree
- **Web:** lint, typecheck, tests and a production build
- **Docker:** validates the Compose files, runs shellcheck on the
  deployment scripts, builds every image and boots the stack as shipped
- **E2E:** the Playwright suite against the Compose stack
- **Image scan:** Trivy on the api, smtpd, frontend and MinIO images
- **Vulnerabilities:** govulncheck and `pnpm audit`

Run `make test`, `make lint` and `make web-test` before you push.

### Testing storage against real clouds

To run the provider suite against real accounts, set the variables listed in
`internal/storage/realcloud_test.go` (`BB_REALCLOUD_S3_*`,
`BB_REALCLOUD_R2_*`, `BB_REALCLOUD_AZURE_*`, `BB_REALCLOUD_GCS_*`) and run
`go test -run RealCloud ./internal/storage/`. The tests write and delete
objects under a random prefix of the bucket you name.

## Maintaining the MinIO build

MinIO no longer publishes free images or maintains its source.
`deploy/minio/Dockerfile` builds the last upstream commit of each project, and
this repository maintains their dependencies:

| Project | Commit | Date |
|---|---|---|
| `minio/minio` | `7aac2a2c5b7c882e68c1ce017d8256be2feea27f` | 2026-02-12 |
| `minio/mc` | `77f82e18b5401a65958f1619df6ebb994634bd88` | 2025-11-06 |

`deploy/minio/build.sh` downloads each module at its commit, replaces its
`go.mod` with `minio.go.mod` or `mc.go.mod`, builds from an empty `go.sum` so
Go verifies every module against sum.golang.org, and fails unless the result
matches the committed `.go.mod` and `.go.sum` files.

When the image scan reports a new advisory, or to move to a newer commit:

1. Start from upstream's `go.mod` at the commit
   (`go mod download -json github.com/minio/minio@<pseudo-version>` prints its
   directory).
2. Raise each vulnerable module with `go get` to the lowest version that fixes
   all of its advisories, then run `go mod tidy`. Use the Go version of the
   build image.
3. Copy the result to `deploy/minio/<name>.go.mod` and `<name>.go.sum`, update
   the commit and its UTC time in the Dockerfile, and raise the image tag in
   `docker-compose.yml` and `scripts/e2e.sh` (the `.N` suffix counts
   dependency revisions of one commit) so existing installs rebuild.
4. Run upstream's tests for the affected code as a non-root user:
   `go test ./internal/...` and the relevant tests in `cmd` for minio,
   `go test ./...` for mc. `internal/http` `TestNewHTTPListener` needs IPv6,
   and `internal/grid` needs `-vet=off`.
5. Check that an existing volume still opens: write attachments with the
   previous image, switch, and check the objects, their ETags and downloads in
   the app. Note in UPGRADING.md whether going back is safe.

## Licensing of contributions

BurnerByte is source-available under the [Elastic License 2.0](LICENSE). By
submitting a contribution, you agree that it is licensed under the Elastic
License 2.0, and that the maintainer may also license it under other terms,
including commercial licenses. You confirm that you have the right to submit
it on those terms.
