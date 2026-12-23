# Contributing to BurnerByte

Thanks for taking the time. This page covers the development setup, how changes
get proposed, and the conventions the codebase follows.

By participating you agree to the [Code of Conduct](CODE_OF_CONDUCT.md). For
security problems, follow [SECURITY.md](SECURITY.md) instead of opening a public
issue.

## Development setup

### Prerequisites

- Go 1.26.12+ (the `go` directive in `go.mod` is `1.26.12`)
- Node.js 26 (the version in `.nvmrc`; `web/package.json` requires `>=26`) with
  pnpm. The pnpm version is pinned by the `packageManager` field and installed
  by corepack, which Node 25 and later no longer bundle:
  `npm install --global corepack && corepack enable`
- Docker and Docker Compose v2.24+
- [golang-migrate](https://github.com/golang-migrate/migrate) CLI, for the
  `migrate-*` make targets

### Getting started

```bash
git clone https://github.com/AmJaradat01/burnerbyte.git
cd burnerbyte

# .env from the template, with a generated JWT_SECRET. Its Postgres, Redis and
# MinIO credentials are fixed development values that docker-infra uses.
make dev-env

# Infrastructure only — postgres, redis and minio, with their ports published
# on 127.0.0.1. (`make docker-up` would run the whole stack including the API,
# which you are about to run yourself.)
make docker-infra    # the first run builds MinIO from source: a few minutes, once

make migrate-up

make run-api                          # :8080
make run-smtp                         # :2525   (separate terminal)
cd web && pnpm install && pnpm dev    # :3000   (separate terminal)
```

To check a change against the packaged stack instead, `docker compose up -d
--build` runs everything in containers.

### Running tests

```bash
make test                     # go test -race ./...
make migrate-test-db          # create + migrate the TEST_DATABASE_URL database
make migrate-test             # every migration up/down/up step by step, then full down and up (TEST_DATABASE_URL)
make lint                     # golangci-lint

cd web && pnpm test           # vitest
cd web && pnpm lint           # eslint
cd web && pnpm typecheck      # tsc --noEmit
```

Integration tests that need a real Redis (the Lua rate limiter, the lockout's
`SET NX`, config-reload pub/sub) skip unless `TEST_REDIS_URL` is set, e.g.
`TEST_REDIS_URL=redis://localhost:6379/0 make test`. They use keys of their
own and never flush the server.

`make web-test` runs all three. `pnpm typecheck` is not redundant with the
build: `next build` only typechecks files in its build graph, so type errors
confined to `*.test.tsx` pass both the build and lint.

Go tests include [`rapid`](https://github.com/flyingmutant/rapid) property
tests. When one fails it writes a reproduction file under `testdata/rapid/`;
those are local debugging artifacts and are not committed.

### End-to-end tests

`e2e/` holds a Playwright suite that drives the real product in a browser: the
Go API and smtpd, a production build of the web app, Postgres, Redis, MinIO, and
[Mailpit](https://mailpit.axllent.org) catching the mail the platform sends.
Nothing is mocked. Mail arrives over SMTP, webhooks are delivered to a receiver
the test starts, and accessibility is checked with axe-core on every main page.

```bash
(cd e2e && pnpm install && pnpm exec playwright install chromium)   # once
make e2e                      # or: cd e2e && pnpm e2e
make e2e ARGS="tests/auth.spec.ts --project=desktop"
```

`make e2e` builds the stack from your checkout with Docker Compose
(`docker-compose.yml` plus `e2e/docker-compose.e2e.yml`), runs the suite, saves
the container logs to `e2e/.stack/logs/` and removes the stack and its volumes.
Every run starts from an empty database: the first test completes the setup
wizard. The HTML report is in `e2e/playwright-report/`
(`cd e2e && pnpm report`).

To iterate faster, `E2E_MODE=local` builds api and smtpd with `go build` and
the web app with `next build` on your machine and keeps only the data services
in containers. Bring the stack up once, then rerun tests against it:

```bash
E2E_MODE=local scripts/e2e.sh up
E2E_MODE=local scripts/e2e.sh test tests/inbox-mail.spec.ts
E2E_MODE=local scripts/e2e.sh down
```

`scripts/e2e.sh` lists the ports it uses and the variables that change them.
Tests run in parallel. Each builds its own team, users, verified domain and
inboxes, so none depends on another or on their order. Retries are off
locally; CI allows one and records a trace for it. The domain verification step
is done with a database update from the test fixtures (`e2e/fixtures/db.ts`),
because the suite has no DNS to verify against. The product has no backdoor
for it. Webhook deliveries go to a private address that the stack allows through
`BB_SECURITY_WEBHOOK_ALLOWED_CIDRS`, over TLS with a CA the script creates.

### Product screenshots

The images in `web/public/screenshots/` (used by the README, by file name)
are captured from a running stack filled with fictional
demo data. Two scripts do it:

- `scripts/seed-demo.mjs` fills an empty install with an organization
  "Acme": six members across four teams, a custom org role and a custom team
  role, three domains, inboxes with received mail (plain text, HTML, a PDF
  attachment) sent through smtpd, two webhooks (one healthy with a secret
  rotation in progress, one in a failure streak), API keys, sign-ins from
  several devices and 13 months of analytics history. What a local stack cannot
  produce on its own (DNS verification of the demo domains, past analytics
  and webhook deliveries) it writes to the database with `psql`.
- `web/scripts/capture-screenshots.mjs` signs in as the seeded owner and
  saves each screen at 1440x900, device scale factor 2 (2880x1800 PNGs).
  It needs [Playwright](https://playwright.dev) with Chromium, which is not
  a dependency of the web app (`npm i -g playwright && npx playwright install
  chromium`).

Use a fresh database: the seed refuses to run once setup is complete.

The demo uses `.test` and `example` domains, which do not resolve, so two
deliberate safety checks would refuse parts of it. The seed works around
them without changing the app:

- **Webhooks:** creating one resolves the target host (to refuse private
  and unresolvable addresses). The seed tries the API first and, when that
  is refused, inserts the webhook row directly with a plaintext secret; the
  API encrypts it at its next start when `ENCRYPTION_KEY` is set. Delivery
  history is inserted too, since deliveries to the demo hosts cannot happen.
  It then rotates the healthy webhook's secret through the API.
- **Invites:** inviting checks that the address's domain has MX records, so
  the seed sends none. Members are registered through `/auth/register` and
  added to the org directly through the members API instead.
- **Domains** are marked verified (MX and TXT) in the database once the API
  has recorded its first verification attempt.

```bash
# 1. Infrastructure and an empty, migrated database (see "Getting started").
#    In .env (run-api sources it, so it wins over the command line), set
#      BB_RATE_LIMIT_ENABLED=false          the seed signs in more often than
#                                           the login limit allows
#      BB_WORKERS_ANALYTICS_INTERVAL=30s    the cached platform overview
#                                           (Settings, System) catches up soon
#                                           after seeding, not within 5 minutes
#    and put them back afterwards.
make docker-infra && make migrate-up
make run-api                                   # :8080
make run-smtp                                  # :2525  (separate terminal)
# The setup wizard points outgoing mail at 127.0.0.1:1025 (MAILER_HOST /
# MAILER_PORT); run any local SMTP sink there, e.g. Mailpit, so verification
# mails have somewhere to go.

# 2. A production build of the web app (no dev overlay).
cd web && pnpm install && pnpm build && pnpm start   # :3000  (separate terminal)

# 3. Seed, then capture (from the repository root).
set -a && . ./.env && set +a
node scripts/seed-demo.mjs
node web/scripts/capture-screenshots.mjs             # all shots
node web/scripts/capture-screenshots.mjs home email  # or only some
```

Every demo account uses the password `Demo-Passw0rd!` (local only; override
with `SEED_PASSWORD` and `DEMO_PASSWORD`). Both scripts list their other
settings (API and web URLs, SMTP address, output directory) at the top.
Wait half a minute after seeding for the platform overview, then capture
soon after: inbox countdowns and "x minutes ago" labels are
live, and the background DNS check marks the demo domains unverified again
after a couple of hourly runs. The capture script reports any failed request
or console error it saw; look at every image before committing it.

## Proposing a change

External contributors work through a fork:

1. Fork the project on GitHub and clone your fork.
2. Branch from `develop`, never from `main`:
   `git checkout -b feature/short-description develop`
3. Commit using the conventional-commit prefixes below.
4. Push to your fork and open a **pull request against `develop`**, describing
   what changed and how you verified it.

Please keep a pull request to one coherent change, and include tests for
behavior you add or fix.

### Commit messages

| Prefix | Use for |
|---|---|
| `feat:` | new functionality |
| `fix:` | bug fixes |
| `docs:` | documentation only |
| `test:` | tests only |
| `refactor:` | restructuring with no behavior change |
| `perf:` | performance work |
| `build:` / `ci:` | build system, Docker, or pipeline changes |
| `chore:` | maintenance that fits nothing above |

## Branching model

The project follows git-flow (the AVH edition of the `git flow` tool):

- `main` — released code only, every commit tagged (currently in the `v1.x`
  line)
- `develop` — integration branch; everything lands here first
- `feature/*` — branched from `develop`, merged back with `--no-ff`
- `release/*` — branched from `develop`, merged into both `main` and `develop`
- `hotfix/*` — branched from `main` for urgent fixes

### Releases (maintainers only)

Releases are cut with the `git flow` tool rather than by hand:

```bash
git flow release start X.Y.Z
# update CHANGELOG.md
# bump info.version in internal/handler/docs/openapi.json to X.Y.Z
# commit both
GIT_MERGE_AUTOEDIT=no git flow release finish -m "vX.Y.Z - one-line description" X.Y.Z
git push origin main develop vX.Y.Z
```

`feat:` changes take a minor bump; `fix:`, `test:` and `docs:` take a patch.

Pushing the tag is optional. When `main` receives a merge commit whose subject
is `Merge branch 'release/X.Y.Z'` or `Merge branch 'hotfix/X.Y.Z'`, the
[Release workflow](.github/workflows/release.yml) creates the annotated tag
`vX.Y.Z` on it (if it does not exist yet) and publishes a GitHub release
titled `vX.Y.Z — <title>`, taking the title and the notes from the
`## vX.Y.Z (...) — <title>` section of CHANGELOG.md. A tag pushed together
with `main` is kept as it is, and only the release is published.

Pass the real message to `-m`. git-flow appends the tag name, so
`-m "v1.4.0 - Thing"` produces the tag message `v1.4.0 - Thing v1.4.0`,
which is the convention this repository already uses — there is no need to
delete and recreate the tag afterwards. A placeholder here is not harmless:
git-flow back-merges the tag into `develop`, so whatever you pass ends up
quoted in that merge commit, and from there in the description of any merge
request opened from `develop`.

#### One-time signing setup

Commits and tags are signed with an SSH key (`gpg.format = ssh`). Two settings
are needed locally, and skipping them corrupts release commit messages rather
than failing loudly:

```bash
# Let git verify SSH signatures. Without this, merging a signed tag records
# the literal line "gpg verification failed." in the merge commit message —
# git could not verify, not the signature being bad.
printf '%s %s\n' "you@example.com" "$(cat ~/.ssh/id_ed25519.pub)" > ~/.ssh/allowed_signers
chmod 600 ~/.ssh/allowed_signers
git config --global gpg.ssh.allowedSignersFile ~/.ssh/allowed_signers

# Strip comment lines from commit messages. GIT_MERGE_AUTOEDIT=no skips the
# editor, and with it the cleanup pass that would normally remove them — so
# the commented-out signature block git adds when merging a signed tag gets
# committed as message body.
git config commit.cleanup strip
```

The second one means a message line starting with `#` is dropped, so write
issue references inline (`fixes #123`) rather than at the start of a line.

## Continuous integration

Every pull request runs `.github/workflows/ci.yml` on GitHub Actions: `go build`,
`go vet` and `go test -race` against real Postgres and Redis services, then
`pnpm lint`, `pnpm typecheck`, `pnpm test` and `pnpm build`, and finally a
`docker compose build` to prove a clean checkout still produces every image
(api, smtpd, frontend and MinIO), followed by a boot of the stack as shipped
with every service checked healthy. Each image, MinIO included, is scanned with
Trivy, and the end-to-end suite runs against the compose stack. It needs no
secrets, so it runs on forks too.

Run `make test`, `make web-test` and `make lint` locally and CI should be a
formality.

### MinIO

MinIO no longer publishes free images, and upstream is no longer maintained:
the `minio/minio` README says so, its source-only releases end at
RELEASE.2025-10-15T17-29-55Z, and its last code change is from 2025-10-23
(`minio/mc`'s last commit is from 2025-11-06). `deploy/minio/Dockerfile`
therefore builds the last commit of each and patches their dependencies
itself; nobody upstream will. Dependabot keeps the base images current; the
MinIO commits and the dependency set are ours to maintain:

| | commit | date |
|---|---|---|
| `minio/minio` | `7aac2a2c5b7c882e68c1ce017d8256be2feea27f` | 2026-02-12 |
| `minio/mc` | `77f82e18b5401a65958f1619df6ebb994634bd88` | 2025-11-06 |

`deploy/minio/build.sh` downloads each module at its commit, replaces its
`go.mod` with `minio.go.mod` or `mc.go.mod`, builds from an empty `go.sum` so
Go checks every module against sum.golang.org, and fails unless the result
matches the committed `go.mod` and `.go.sum`.

When the image scan reports a new advisory, or to move to a newer commit:

1. Start from upstream's `go.mod` at the commit (`go mod download -json
   github.com/minio/minio@<pseudo-version>` prints the directory).
2. `go get` each vulnerable module at the lowest version that fixes all of its
   advisories (the scan prints them; take a higher one only where Go says
   another module requires it), then `go mod tidy`. Do this with the Go
   version of the build image.
3. Copy `go.mod`/`go.sum` to `deploy/minio/<name>.go.mod`/`.go.sum`, update
   the commit and its UTC time in the Dockerfile, and raise the image tag in
   `docker-compose.yml` and `scripts/e2e.sh` (the `.N` suffix counts
   dependency revisions of one commit), so existing installs rebuild.
4. Run upstream's tests for what the bumps touch, as a non-root user (some
   check permission errors, which root never gets):
   `go test ./internal/...` and, in `cmd`, at least
   `-run 'Test(API|Object|Bucket|PutObject|GetObject|CopyObject|HeadObject|DeleteObject|ListObjects|Multipart|PostPolicy|IAM|Policy|Sig|Signature|Presign|Auth|Notification|STS|SSE|Compress|Encrypt|Erasure|XL|Format|Disk)'`;
   `go test ./...` for mc. Known failures that are not ours:
   `internal/http` `TestNewHTTPListener` needs IPv6, and `internal/grid`'s
   test file fails `go vet` once the `go` directive is 1.26 (run it with
   `-vet=off`).
5. Prove an existing volume still opens: write attachments with the previous
   image, switch, check the objects, their ETags and the app's downloads, and
   say in UPGRADING.md whether going back is safe.

## Code style

- **Go** — `gofmt` and `golangci-lint` (see `.golangci.yml`) must both be clean.
- **TypeScript** — the ESLint config in `web/`.
- **API responses** use `snake_case` JSON; timestamps are RFC 3339.
- **Configuration** — every new config key needs a `SetDefault` (or `BindEnv`)
  registration in `internal/config/config.go`, plus a line in **both**
  `config.example.yaml` and `.env.example`. Viper silently ignores a `BB_*`
  override for a nested key it does not already know, so an unregistered key
  means the documented value is never applied — and a key absent from the
  examples is effectively undocumented. Tests in `internal/config` diff all
  three against each other in both directions and will fail if any drifts.
- **Routes** — a new endpoint needs a matching entry in
  `internal/handler/docs/openapi.json`. `TestOpenAPIMatchesRouter` diffs the
  document against the route registrations and fails on a missing or phantom
  operation. Bump `info.version` in the release commit; a test checks it against
  the newest `CHANGELOG.md` heading.
- **Request and response bodies** — a body whose shape matters to a client
  belongs in `components.schemas` of `openapi.json`, referenced from the
  operation, not inlined. Two contract tests keep the schemas honest:
  `TestOpenAPISchemasMatchGoTypes` (`internal/handler/openapi_contract_test.go`)
  checks each schema listed in `schemaContracts` against the Go type the
  handler decodes or encodes, so every documented property must be a JSON
  field of that type with a compatible JSON type (`nullable` needs a pointer
  or `json.RawMessage`), and every JSON field must be documented unless listed
  in `notInSchema`; `web/src/lib/openapi-contract.test.ts` validates the
  bodies the web app's request builders produce against the same schemas,
  treating an undocumented property as an error because the server's decoder
  would drop it silently. When you add or change a body, add its schema and
  Go type to `schemaContracts`, keep `web/src/types` in step, build the web
  body in a pure function under `web/src/lib/`, and add a case for it to the
  web contract test.
- **Migrations** — created with `make migrate-create`; always write a matching
  `.down.sql`, and verify with `make migrate-test`. A new permission also needs
  its `role_permissions` grants, or the scope it gates becomes unreachable.
- **Versioning** — both binaries carry `main.Version`, stamped at build time with
  `-ldflags`. `make build` and `make docker-up` derive it from the nearest tag
  (`git describe --tags --abbrev=0`, not the full describe, because git-flow
  leaves develop one merge commit past its tag), with `-dirty` appended when the
  tree has uncommitted changes; `VERSION=...` overrides it. A plain
  `docker compose up` or a bare
  `go build` reports `dev`, which is what an unstamped source build is. It
  surfaces in the sidebar badge, Settings → System, `GET /api/v1/admin/version`,
  and the smtpd startup log.
- **Editors** — an `.editorconfig` is provided; enable EditorConfig support.

## Maintainer

BurnerByte is maintained by Ali Jaradat, who reviews pull requests. Open an
issue first for anything large so the approach can be agreed before you build it.

## License

By contributing, you agree that your contributions are licensed under the
Apache License 2.0 — see [LICENSE](LICENSE).
