<p align="center">
  <img src="brand/icon-512.png" alt="BurnerByte" width="120" height="120">
</p>

# BurnerByte

[![CI](https://github.com/AmJaradat01/burnerbyte/actions/workflows/ci.yml/badge.svg)](https://github.com/AmJaradat01/burnerbyte/actions/workflows/ci.yml)
[![License: Elastic License 2.0](https://img.shields.io/badge/license-Elastic%202.0-blue.svg)](LICENSE)
[![Source-available](https://img.shields.io/badge/source--available-self--hosted-555.svg)](#license)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Next.js](https://img.shields.io/badge/Next.js-16-black?logo=next.js&logoColor=white)](https://nextjs.org/)
[![Docker](https://img.shields.io/badge/self--hosted-docker-2496ED?logo=docker&logoColor=white)](docker-compose.yml)

Source-available, self-hosted temporary email for teams. Point a domain's MX record at
BurnerByte, and any address on that domain becomes a disposable inbox that
your organization creates, reads and expires under team permissions, with
audit logs, webhooks and an API around it.

![Inbox reader with live email, HTML, plain-text and raw-header views](web/public/screenshots/email.png)

```
                          ┌────────────┐
   Browser ──────────────▶│ Next.js UI │  :3000
                          └─────┬──────┘
                                │ REST + WebSocket
                          ┌─────▼──────┐     ┌────────────┐
                          │   Go API   │────▶│ PostgreSQL │
                          │   :8080    │     ├────────────┤
                          │ + workers  │────▶│   Redis    │
                          └─────┬──────┘     ├────────────┤
                                │            │  Storage   │
   Inbound mail ──────────▶┌────▼───────┐    └─────▲──────┘
   (MX record)             │  Go SMTPD  │──────────┘
                           │   :2525    │  attachments
                           └────────────┘
```

Two Go binaries share one database and scale independently:

- **`cmd/api`** serves the REST API and WebSockets and runs the background
  workers (expiry cleanup, retention, analytics, DNS re-checks, webhook
  maintenance, invite expiry, storage deletion and file moves).
- **`cmd/smtpd`** accepts inbound mail, stores it, and delivers each email's
  webhooks, audit entry and live update through a transactional outbox.

## Quick start

```bash
git clone https://github.com/AmJaradat01/burnerbyte.git
cd burnerbyte
docker compose up -d
```

Open <http://localhost:3000>. The setup wizard creates the platform owner
account and the organization, and configures outbound SMTP, attachment storage
(the bundled MinIO is preselected) and your first domain.

No `.env` is needed (Docker Compose v2.24 or newer). On first boot the
`init-secrets` job generates the JWT signing key, the encryption key and the
Postgres, Redis and MinIO passwords into the `secrets` volume. Services read
them from files, so no secret appears in `docker inspect`. Migrations run
automatically. Any value you set in `.env` wins over the generated one.

The first `up` builds the API, smtpd, web and MinIO images (MinIO is compiled
from source, see [`deploy/minio/Dockerfile`](deploy/minio/Dockerfile)). Allow
5 to 10 minutes on a 4-core machine, 2 GB of free memory, about 3 GB of disk,
and network access to Docker Hub, the Go module proxy, the npm registry and the
Alpine mirrors.

To read a generated value, for example the MinIO console password:

```bash
docker compose run --rm --no-deps --entrypoint cat init-secrets \
  /run/secrets/burnerbyte/minio_root_password
```

Back up the `secrets` volume together with the database. Without the
encryption key, stored SSO, SMTP, storage and webhook secrets cannot be
decrypted.

To receive mail from the internet, point a domain's MX record at the host and
set `SMTPD_PORT=25` in `.env`.

### Production

The generated secrets are safe to expose. The remaining steps depend on your
deployment:

- **TLS.** Terminate HTTPS in front of the API and the web app. Set
  `FRONTEND_URL`, `API_BASE_URL` and `WS_BASE_URL` (`wss://…`) in `.env` and
  rebuild the web image (`docker compose up -d --build`). Set
  `BB_RATE_LIMIT_TRUSTED_PROXIES` to your proxy's address.
- **SMTP STARTTLS.** Set `SMTPD_TLS_DIR` to the host directory with your
  certificate (mounted read-only at `/certs`, readable by uid 1000), and
  `BB_SMTP_TLS_CERT` / `BB_SMTP_TLS_KEY` to the paths under `/certs`.
- **Metrics.** Set `BB_METRICS_TOKEN` so `/metrics` requires a bearer token.
- **Credentials.** Do not copy the development credentials from
  `.env.example` into a real deployment. The API logs a warning at startup
  while Postgres, Redis or MinIO use a published default password.
- **Managed services.** Set `EXTERNAL_DATABASE_URL` and `EXTERNAL_REDIS_URL`
  to use your own PostgreSQL and Redis. The API, smtpd and the migration job
  all use them.
- **Search engines.** Nothing to do: the web app and the API send
  `X-Robots-Tag: noindex` on every response, so an instance is never indexed
  by search engines.

Postgres, Redis and MinIO publish no host ports in `docker-compose.yml`.
[SECURITY.md](SECURITY.md) and the
[production guide](https://burnerbyte.com/docs/self-hosting/production/) cover
hardening in more detail. Upgrade steps are in [UPGRADING.md](UPGRADING.md).

### Running from source

Prerequisites: Go 1.26.12 or newer, Node 26 (`.nvmrc`) with pnpm through
corepack (`npm install --global corepack && corepack enable`), Docker with
Compose v2.24 or newer, and the
[golang-migrate](https://github.com/golang-migrate/migrate) CLI.

```bash
make dev-env        # .env from .env.example, with a generated JWT_SECRET
make docker-infra   # Postgres, Redis and MinIO on 127.0.0.1
make migrate-up     # apply the migrations

make run-api                          # :8080
make run-smtp                         # :2525  (separate terminal)
cd web && pnpm install && pnpm dev    # :3000  (separate terminal)
```

### Web installer

Started with no database configured (no `DATABASE_URL` and no `config.yaml`),
the API binary serves a token-gated installer instead of exiting. It asks for
the database URL, Redis URL, JWT secret and optional encryption key, checks the
connections, writes `config.yaml` (or the path in `BB_CONFIG_PATH`) and
restarts.

```bash
make build
./bin/api          # the log prints http://<host>:8080/install?token=<token>
```

## Features

**Accounts and access**

- Setup wizard: owner account, organization, outbound SMTP, storage, first
  domain, and optionally a team, branding and invites
- Email and password sign-in with refresh tokens, optional httpOnly refresh
  cookies, email verification and password reset
- SSO with OIDC providers configured at runtime, with email-domain routing
- Session list with per-session sign-out and a per-user session limit
- Role-based access control: five built-in roles (org owner, admin and member;
  team lead and member) over 34 permissions, plus custom roles
- Organization invites, in bulk and with team assignment
- Scoped, expiring, rotatable API keys per team

**Mail**

- Inbound SMTP server with a durable spool, connection limits and size limits
- Inboxes with a TTL, renewal and custom aliases; only the creator reads an
  inbox
- Live email delivery over WebSocket, fanned out across API instances through
  Redis
- Search within an inbox by sender, subject and body, with read, attachment
  and date filters
- An inbox list filtered by status, domain, team and unread mail
- Bulk actions on emails, inboxes and domain assignments, with a per-item
  report
- Domains with DNS verification, scheduled re-verification and history

**Storage**

- Attachments on the bundled MinIO, a local directory, AWS S3, Cloudflare R2,
  Azure Blob Storage or Google Cloud Storage
- Several providers at once: one takes new files, and each file is read where
  it was written
- Signed download links where the provider supports them
- One platform owner who changes storage, with password re-entry, audited and
  emailed changes, encrypted credentials and a connection test before saving
- Moving stored files between providers, verified by SHA-256, resumable, and
  with downloads working throughout

**Operations**

- Webhooks with timestamped HMAC-SHA256 signatures, secret rotation, retries,
  delivery logs and automatic disabling
- Audit log with filters and CSV export, plus a platform-wide view
- Analytics from 24 hours to 12 months or a custom range, compared with the
  previous period, with CSV export
- Prometheus metrics, rate limiting, account lockout and a password policy
- AES-256-GCM encryption of stored credentials and webhook secrets
- Runtime settings stored in the database and reloaded across processes
- Optional public demo inbox (`/try`), off by default

**Interface**

- Command palette and keyboard shortcuts
- Real-time notifications
- Per-user timezone and date and time formats
- Page-shaped loading skeletons and clear not-found states
- WCAG AA contrast and reduced-motion support
- Pull-to-refresh on mobile

## API

All endpoints are under `/api/v1`, except `/healthz`, `/readyz` and
`/metrics`. Authenticate with `Authorization: Bearer <token>`, where the token
is a JWT access token or a team API key (`bb_…`).

The OpenAPI document is served at `/api/v1/docs/openapi.json`, with an
interactive viewer at `/api/v1/docs`. It describes all 204 operations on 160
paths. See the [API guide](https://burnerbyte.com/docs/api/) and the
[webhooks guide](https://burnerbyte.com/docs/concepts/webhooks/) for
authentication, errors, pagination, rate limits and signature verification.

## Configuration

Settings resolve in this order: built-in defaults, then `config.yaml`
(optional), then environment variables, then values saved in the admin UI.

Every key has an environment variable: `BB_` plus the key path in upper case
(`smtp.hostname` is `BB_SMTP_HOSTNAME`). `DATABASE_URL`, `REDIS_URL`,
`JWT_SECRET` and `ENCRYPTION_KEY` have no prefix. Secrets also accept a
`<NAME>_FILE` variable that names a file holding the value.

- [`.env.example`](.env.example) lists every variable.
- [`config.example.yaml`](config.example.yaml) shows the file form with
  defaults.
- The [configuration reference](https://burnerbyte.com/docs/self-hosting/configuration/)
  explains each setting.

Mailer, storage, SSO and platform settings can be changed in the admin UI
without a restart. The database and Redis connections cannot, because the
application's own state lives there.

## Project layout

| Path | Contents |
|---|---|
| `cmd/api`, `cmd/smtpd` | The two binaries |
| `internal/` | Go packages: `handler` (HTTP and the OpenAPI document), `service`, `repository`, `auth`, `smtp`, `storage`, `webhook`, `outbox`, `worker`, `config` and others |
| `pkg/randaddr` | Random inbox address generator |
| `migrations/` | PostgreSQL migrations (74), applied with golang-migrate |
| `web/` | Next.js web app |
| `e2e/` | Playwright end-to-end suite |
| `deploy/` | Container entrypoints and the MinIO build |
| `scripts/` | End-to-end runner, migration test, demo seed and the PostgreSQL upgrade script |
| `brand/` | Logo and favicon |

## Tech stack

- **Backend:** Go 1.26, Chi, pgx, go-redis, minio-go, the Azure SDK for Go,
  Prometheus
- **Frontend:** Node 26, Next.js 16, React 19, TypeScript 6, Tailwind CSS 4,
  shadcn/ui, Zustand, TanStack Query, Recharts
- **Data:** PostgreSQL 19 (16 to 19 supported), Redis 8 (Redis 7 and Valkey 8
  also work)
- **Tests:** Go `testing` with `rapid` property tests, Vitest and Testing
  Library, Playwright

## Screenshots

| | |
|---|---|
| ![Sign in](web/public/screenshots/login.png) **Sign in** | ![Home](web/public/screenshots/home.png) **Home**: generate an inbox |
| ![Inbox](web/public/screenshots/inbox.png) **Inbox**: live list with TTL countdown | ![Email](web/public/screenshots/email.png) **Email**: reading a message |
| ![Dashboard](web/public/screenshots/dashboard.png) **Dashboard** | ![Domains](web/public/screenshots/domains.png) **Domains**: DNS verification |
| ![Teams](web/public/screenshots/teams.png) **Teams** | ![Analytics](web/public/screenshots/analytics.png) **Analytics** |
| ![Audit log](web/public/screenshots/audit.png) **Audit log** | ![Settings](web/public/screenshots/settings.png) **Settings** |
| ![Webhooks](web/public/screenshots/webhooks.png) **Webhooks** | ![Roles](web/public/screenshots/roles.png) **Roles** |
| ![API keys](web/public/screenshots/api-keys.png) **API keys** | ![Sessions](web/public/screenshots/sessions.png) **Sessions** |
| ![Storage](web/public/screenshots/storage.png) **Storage** | ![Setup storage](web/public/screenshots/setup-storage.png) **Setup**: choosing attachment storage |

## Documentation

The full documentation is at
**[burnerbyte.com/docs](https://burnerbyte.com/docs)**: installation,
configuration, architecture, concepts, the API, and self-hosting guides. Set
`DOCS_URL` at build time to point the app's documentation links at your own
mirror.

Design guidelines are in [PRODUCT.md](PRODUCT.md) and [DESIGN.md](DESIGN.md).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for the development setup and workflow,
and [SECURITY.md](SECURITY.md) to report a vulnerability. Participation is
governed by the [Code of Conduct](CODE_OF_CONDUCT.md).

## Maintainer

Built and maintained by **Ali Jaradat**
([@amjaradat01](https://github.com/AmJaradat01)). See [AUTHORS](AUTHORS) for
contributors.

## License

BurnerByte is source-available under the
[Elastic License 2.0](LICENSE) (ELv2). You may use, copy, modify and self-host
it, including inside a business. Without written permission you may not
provide it to third parties as a hosted or managed service, or remove its
license notices. See [NOTICE](NOTICE).

**Commercial hosting:** to offer BurnerByte as a service, contact the
maintainer at the address in [AUTHORS](AUTHORS).

Releases up to and including 1.31.1 remain available under the Apache License
2.0 ([text](LICENSES/Apache-2.0.txt)).
