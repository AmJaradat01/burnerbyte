<p align="center">
  <img src="brand/icon-512.png" alt="BurnerByte" width="120" height="120">
</p>

# BurnerByte

[![CI](https://github.com/AmJaradat01/burnerbyte/actions/workflows/ci.yml/badge.svg)](https://github.com/AmJaradat01/burnerbyte/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Next.js](https://img.shields.io/badge/Next.js-16-black?logo=next.js&logoColor=white)](https://nextjs.org/)
[![Docker](https://img.shields.io/badge/self--hosted-docker-2496ED?logo=docker&logoColor=white)](docker-compose.yml)

Self-hosted temporary email platform. Your own domains, your own database, your
own disposable inboxes — with teams, roles, audit logs and webhooks around them.

Most disposable-inbox services are someone else's server holding your test mail.
BurnerByte is the same idea run on infrastructure you control: point a domain's
MX at it, and any address on that domain becomes an inbox you can create, read,
and expire under organization and team permissions.

![Inbox reader — live email delivered over WebSocket, with HTML, plain-text and raw-header views](web/public/screenshots/email.png)

```
                          ┌────────────┐
   Browser ──────────────▶│ Next.js UI │  :3000
                          └─────┬──────┘
                                │ REST + WebSocket
                          ┌─────▼──────┐     ┌────────────┐
                          │   Go API   │────▶│ PostgreSQL │
                          │   :8080    │     ├────────────┤
                          │ Chi router │────▶│   Redis    │
                          │ + 7 workers│     ├────────────┤
                          └─────┬──────┘     │ MinIO / S3 │
                                │            └─────▲──────┘
   Inbound mail ──────────▶┌────▼───────┐          │
   (MX record)             │  Go SMTPD  │──────────┘
                           │   :2525    │  attachments
                           └────────────┘
```

Two binaries that scale independently and share the same database:

- **`cmd/api`** — HTTP API, WebSocket hub, and seven background workers
- **`cmd/smtpd`** — SMTP ingest server that accepts inbound mail and performs
  each stored email's webhooks, audit entry and live update at least once

## Quick start

```bash
git clone https://github.com/AmJaradat01/burnerbyte.git
cd burnerbyte
docker compose up -d
```

Open <http://localhost:3000> and the setup wizard walks you through creating the
platform owner account, the organization, outbound SMTP, where attachments are
stored (the bundled MinIO is chosen already), and your first domain.

The wizard's **Test Connection** buttons will not connect to hosts on a private
network that you type in, such as an SMTP relay on your LAN (the bundled
storage, configured by the install, can be tested).
Until setup is complete those endpoints answer anyone, so they refuse private
addresses rather than let the wizard probe your internal network. The wizard
shows such a host as "Not tested here"; the settings are still saved, and you
can test them from **Settings → System** once you are signed in as the admin.

The first `docker compose up` builds the images: the API, the SMTP server, the
web app and MinIO, which is compiled from its pinned upstream source because
MinIO no longer publishes free images (see
[`deploy/minio/Dockerfile`](deploy/minio/Dockerfile)). Expect it to take about
5 to 10 minutes on a 4-core machine, with 2 GB of free memory and about 3 GB
of disk for the build, and network access to Docker Hub, the Go module proxy
(`proxy.golang.org`, `sum.golang.org`), the npm registry and the Alpine
package mirrors. Later `up`s reuse the built images.

That works on a clean checkout with no `.env` at all (Docker Compose v2.24 or
newer). On first boot a one-shot `init-secrets` container generates every secret
the stack needs — the JWT signing key, the encryption key for stored
credentials, and the Postgres, Redis and MinIO passwords — into a `secrets`
volume, where they persist across restarts and rebuilds. Postgres, Redis and
MinIO come up alongside the app, schema migrations run automatically, and
`minio-init` creates the attachments bucket plus an application user whose
access is limited to that bucket. Nothing secret appears in `docker inspect` or
in a process list: services read their secrets from files (`*_FILE`).

To choose a value yourself, put it in `.env`; it always wins over the generated
one, and changing it later rotates it on the next `docker compose up -d`
(running Postgres and Redis are re-keyed in place; MinIO's root password applies
when its container is recreated). To read a generated value — for example the
MinIO console login:

```bash
docker compose run --rm --no-deps --entrypoint cat init-secrets \
  /run/secrets/burnerbyte/minio_root_password
```

Back up the `secrets` volume together with the database: without
`encryption_key`, stored SSO, SMTP and storage credentials cannot be decrypted.

To receive real mail from the internet, point a domain's MX record at the host
and set `SMTPD_PORT=25` in `.env` (binding port 25 may require root).

### Production hardening

The generated defaults are safe to expose; what remains is deployment-specific:

- **TLS.** Terminate HTTPS in front of the API and frontend, then set
  `FRONTEND_URL`, `API_BASE_URL` and `WS_BASE_URL` (`wss://…`) in `.env` and
  rebuild the frontend (`docker compose up -d --build`).
  `BB_RATE_LIMIT_TRUSTED_PROXIES` must list your proxy's address, or every
  client shares the proxy's rate-limit bucket.
- **SMTP STARTTLS.** Set `SMTPD_TLS_DIR` to the host directory holding your
  certificate (mounted read-only at `/certs`), and `BB_SMTP_TLS_CERT` /
  `BB_SMTP_TLS_KEY` to the paths under `/certs`; the files must be readable by
  uid 1000.
- **Metrics.** Set `BB_METRICS_TOKEN` so `/metrics` needs a bearer token rather
  than relying on proxy header hygiene.
- **Credentials.** Do not copy the development credentials in `.env.example`
  into a real deployment — delete those lines and let them be generated. The
  API logs a warning at startup while Postgres, Redis or MinIO use a published
  default password.
- **Upgrading from 1.27 or earlier.** 1.28 runs PostgreSQL 19 instead of 16,
  in a new `postgres-data` volume. Run `scripts/upgrade-postgres.sh` once before
  `docker compose up`: it checks there is enough free disk space, dumps the old
  database, restores it into PostgreSQL 19 stopping at the first error, checks
  that every table's rows and every index, constraint, trigger and sequence
  match, and leaves the old volume untouched for a rollback. Until then
  `docker compose up` stops at the `postgres-preflight` job, before anything
  writes data, and says why. A rollback removes `postgres-data` and
  `redisdata` and keeps `pgdata`, which then holds the newest data;
  `postgres-preflight` refuses to start an upgraded copy that `pgdata` has
  moved on from. [UPGRADING.md](UPGRADING.md) has the details, the rollback
  and the Redis 8 notes.
- **Upgrading from a release before generated secrets.** The first `up` after
  upgrading generates new Postgres/Redis/MinIO passwords and applies them to the
  existing volumes. It does *not* generate an encryption key for an existing
  database (one could not decrypt values already stored in plaintext); set
  `ENCRYPTION_KEY` in `.env` and re-save SSO, SMTP and storage settings to
  encrypt them.
- **Network.** Postgres, Redis and MinIO publish no host ports in
  `docker-compose.yml`; the dev overlay publishes them on `127.0.0.1` only.

Every `BB_*` setting in `.env` (lockout, password policy, mailer, SSO, security
switches) is passed to the api and smtpd containers.

### Running from source

```bash
make dev-env        # .env from .env.example, with a generated JWT_SECRET
make docker-infra   # postgres + redis + minio on 127.0.0.1, dev credentials from .env
make migrate-up     # needs the golang-migrate CLI; reads DATABASE_URL from .env

make run-api                          # :8080
make run-smtp                         # :2525   (separate terminal)
cd web && pnpm install && pnpm dev    # :3000   (separate terminal)
```

`.env.example` carries fixed development credentials for Postgres, Redis and
MinIO so the host-mode URLs in it match what `make docker-infra` creates.

Prerequisites: Go 1.26.12+ (the `go` directive in `go.mod`), Node 26 (`.nvmrc`)
with pnpm through corepack (Node 25 and later no longer bundle it:
`npm install --global corepack && corepack enable`),
Docker with Compose v2.24+, and
[golang-migrate](https://github.com/golang-migrate/migrate) for the `migrate-*`
targets.

### First-run web installer

Starting the API binary with no database configured (`DATABASE_URL` unset and no
`config.yaml`) boots a token-gated installer instead of exiting. It collects the
database URL, Redis URL, JWT secret and optional encryption key, verifies the
connections, writes `config.yaml`, and restarts into normal operation.

```bash
make build
./bin/api          # logs print: open http://<host>:8080/install?token=<token>
```

`BB_CONFIG_PATH` changes where `config.yaml` is written. Database and Redis are
the only settings that must be supplied this way — everything else is configured
from inside the app. Docker and systemd deployments set `DATABASE_URL` and
`REDIS_URL` (or `DATABASE_URL_FILE` / `REDIS_URL_FILE`) in the environment, which
skips the installer entirely.

## Features

**Accounts and access**

- One-time setup wizard: owner account, organization, outbound SMTP, storage
  provider, first domain, and optionally a team, branding, and invites
- Email/password auth with refresh tokens, optional httpOnly refresh cookies,
  email verification, and password reset
- SSO via OIDC — providers configured at runtime by a system admin, with
  email-domain mappings that route users to the right provider automatically
- Session management: list active sessions, revoke one or all, and a
  configurable per-user session cap with conflict resolution at login
- Role-based access control: five built-in roles (org **owner**, **admin**,
  **member**; team **lead**, **member**) over 34 permissions, plus custom roles
  a system admin can define
- System admins operate the platform without belonging to any organization;
  everyone else without one is redirected into `/onboarding`
- Org invites, including bulk invites and direct team assignment on accept
- Scoped, rotatable API keys per team

**Mail**

- Inbound SMTP server with a bounded worker queue and configurable max size
- Inboxes with TTLs, extension, and custom aliases — only the creator can read
  an inbox, enforced in the service layer
- Real-time email delivery over WebSocket, fanned out across API instances via
  Redis pub/sub
- Attachments on the bundled MinIO, a local directory, AWS S3, Cloudflare R2,
  Azure Blob Storage or Google Cloud Storage, several at once: one provider
  takes new files and every file is read and deleted where it was written.
  Signed download links where the provider supports them, and size/enable
  policies that cascade from platform to org to team
- A single platform owner who alone changes storage, with the password asked
  again, the provider's name typed back for destructive changes, every change
  audited and emailed, credentials encrypted and never returned, provider
  endpoints checked against SSRF, and a real connection test before anything
  is saved. **Settings → Storage** lists the providers with their usage and
  last test, adds and edits every kind with each sign-in method, shows each
  step of a connection test, and hands the owner role on; other system admins
  see it read-only
- **Settings → Stored files** lists every attachment with its organization, type,
  size, age and provider, filtered and paged on the server, from which the
  platform owner moves files between providers: each file is copied, read
  back and checked by SHA-256 before it switches over, downloads keep working
  throughout, and moves resume after a restart and can be paused, cancelled
  or retried, with the old copies deleted at once, after N days, or kept
- Domain management with DNS verification, re-verification on a schedule, and a
  recorded verification history
- Search inside an inbox across sender, display name, subject and body (any
  language, any substring), with read, attachment and date filters, matches
  highlighted, and the filters kept in the URL
- An inbox list (`/inboxes`) filtered by address, status (active, expiring soon,
  expired), domain, team and unread mail, sorted by creation, expiry or latest
  mail
- Bulk actions with a per-item report: mark emails read or unread, delete
  emails, delete, renew or mark inboxes read (up to 100 per request), and
  assign or unassign domains to a team (up to 50)

**Operations**

- Webhooks with HMAC-SHA256 signatures, automatic retry, delivery logs and stats
- Audit logging with filtering and CSV export, plus a platform-wide audit view
- Analytics over any range from 24 hours to 12 months, or a custom range,
  compared with the previous period and exportable as CSV, backed by
  15-minute rollup tables and a cached aggregation worker
- Prometheus metrics at `/metrics`, restricted to loopback and private addresses
- Rate limiting, account lockout, and a configurable password policy
- AES-256-GCM encryption at rest for SSO, SMTP and storage credentials and
  webhook signing secrets
- Runtime configuration from the database with hot reload across processes via
  Redis pub/sub — no restart to change mailer, storage, SSO or platform settings
- Seven background workers: `cleanup`, `reconciler`, `dns_recheck`,
  `webhook_maintenance`, `analytics`, `invite_expiry`, `admin_stats`
- Optional public demo mode (`/try`), disabled by default

**Interface**

- Command palette with keyboard shortcuts and recent actions
- Persistent notifications delivered in real time
- Per-user timezone and date/time format preferences
- Contextual empty states on every org- and team-scoped page
- Loading skeletons shaped like each page, a real 404 page, and not-found
  states for deleted or unknown inboxes, emails and domains
- Light-only by design — no theme provider and no dark styles
- OKLCH semantic color tokens, WCAG AA contrast, reduced-motion support
- Pull-to-refresh on mobile
- Links out to the documentation at [burnerbyte.com/docs](https://burnerbyte.com/docs), or a mirror you set with `DOCS_URL`
- English-only UI, with strings written directly in the components

## API

Everything lives under `/api/v1` except `/healthz`, `/readyz` and `/metrics`,
which are served at the root. 204 operations across 160 paths, in these groups:

| Group | Base path |
|---|---|
| Setup | `/setup/status`, `/setup/complete`, `/setup/test-smtp`, `/setup/test-storage`, `/setup/storage/kinds` |
| Auth | `/auth/register`, `/auth/login`, `/auth/login/resolve`, `/auth/login/pending-sessions`, `/auth/refresh`, `/auth/logout`, `/auth/me`, `/auth/me/password`, `/auth/datetime-settings`, `/auth/forgot-password`, `/auth/reset-password`, `/auth/verify-email/{token}`, `/auth/resend-verification` |
| Sessions | `/auth/sessions`, `/auth/sessions/{id}` |
| SSO | `/auth/sso/{provider}`, `/auth/sso/{provider}/callback`, `/auth/sso/{provider}/link`, `/auth/sso/{provider}/reauth`, `/auth/sso/exchange`, `/auth/sso-status`, `/auth/me/sso`, `/auth/me/sso/{provider}` |
| Orgs | `/orgs`, `/orgs/{orgId}`, `/orgs/{orgId}/settings` |
| Members | `/orgs/{orgId}/members` (`?search=`), `.../members/add`, `.../members/me`, `.../members/me/teams`, `.../members/search`, `.../members/{userId}`, `.../members/{userId}/deactivate` |
| Invites | `/orgs/{orgId}/invites`, `.../invites/bulk`, `.../invites/{inviteId}`, `.../invites/{inviteId}/resend`, `/invites/{token}/preview`, `/invites/{token}/accept` |
| Domains | `/orgs/{orgId}/domains`, `.../{domainId}/verify`, `.../{domainId}/impact`, `.../{domainId}/transfer`, `.../{domainId}/verification-history`, `.../bulk-verify`, `.../bulk-delete`, `.../bulk-assign`, `.../bulk-unassign` |
| Teams | `/orgs/{orgId}/teams` (`?search=`), `.../{teamId}/archive`, `.../{teamId}/restore`, `.../{teamId}/leave`, `.../{teamId}/impact`, `.../{teamId}/transfer`, `.../{teamId}/inboxes`, `.../{teamId}/members` (`?search=`), `.../{teamId}/members/bulk-add`, `.../{teamId}/members/bulk-remove` |
| Domain assignments | `/my/domains`, `/orgs/{orgId}/teams/{teamId}/domains`, `.../domains/{domainId}` |
| Inboxes | `/inboxes` (`?search=`, `status=`, `domain_id=`, `team_id=`, `has_unread=`, `sort=`), `/inboxes/{id}`, `/inboxes/{id}/extend`, `/inboxes/bulk` |
| Emails | `/inboxes/{id}/emails` (`?q=`, `read=`, `has_attachments=`, `received_from=`, `received_before=`, `sort=`), `/inboxes/{id}/emails/mark-all-read`, `/emails/{id}`, `/emails/{id}/attachments/{aid}`, `/emails/bulk` |
| Files | `/files?key=` — download links issued for local-disk attachments before 1.30, served through the attachment's own provider |
| Webhooks | `/orgs/{orgId}/teams/{teamId}/webhooks`, `.../{webhookId}/deliveries`, `.../{webhookId}/stats`, `.../{webhookId}/rotate-secret` |
| API keys | `/orgs/{orgId}/teams/{teamId}/api-keys`, `.../{keyId}/rotate`, `.../bulk-revoke` |
| Analytics | `/orgs/{orgId}/analytics`, `.../emails-per-day`, `.../insights`, `.../domain-series`, `.../range`, `.../range/export`, and the team-scoped `/orgs/{orgId}/teams/{teamId}/analytics{,/emails-per-day,/insights,/range,/range/export}` |
| Audit | `/orgs/{orgId}/audit`, `/orgs/{orgId}/audit/export` |
| Notifications | `/notifications`, `/notifications/mark-all-read`, `/notifications/{id}`, `/notifications/{id}/read` |
| Roles | `/roles` |
| Demo | `/try/status`, `/try/inbox`, `/try/inbox/{id}/emails` |
| Admin | `/admin/stats`, `/admin/orgs`, `/admin/users` (`?search=`, `filter=`, `org_id=`), `/admin/users/{userId}/sessions`, `/admin/users/{userId}/migrate-auth`, `/admin/health`, `/admin/audit`, `/admin/version`, `/admin/platform`, `/admin/roles`, `/admin/roles/{roleId}`, `/admin/config/{mailer,storage}`, `/admin/infra/test-{smtp,storage}`, `/admin/sso/*` |
| Storage | `/admin/storage/providers`, `.../providers/test`, `.../providers/{id}`, `.../providers/{id}/test`, `.../providers/{id}/activate`, `/admin/storage/usage`, `/admin/storage/kinds`, `/admin/storage/owner`, `/admin/storage/owner/candidates`, `/admin/storage/owner/transfer` |
| Stored files | `/admin/storage/files`, `/admin/storage/files/{totals,orgs,inboxes}`, `/admin/storage/migrations`, `.../migrations/{id}`, `.../migrations/{id}/items`, `.../migrations/{id}/{pause,resume,cancel,retry,release-sources}` |
| Event delivery | `/admin/outbox`, `/admin/outbox/dead`, `/admin/outbox/{id}`, `/admin/outbox/{id}/retry` |
| WebSocket | `/ws/ticket`, `/ws/inboxes/{id}`, `/ws/notifications`, `/ws/admin-stats` |
| Docs | `/docs`, `/docs/openapi.json` |
| Health | `/healthz`, `/readyz`, `/metrics` (root, not under `/api/v1`) |

The served OpenAPI document at `/api/v1/docs/openapi.json` is the authoritative
per-endpoint reference.

### Webhook delivery and signature verification

Each event is `POST`ed as JSON (`{"id", "event", "timestamp", "data"}`) with
these headers:

| Header | Meaning |
|---|---|
| `X-BurnerByte-Event` | Event name, e.g. `email.received` |
| `X-BurnerByte-Event-ID` | The event's id, also the body's `id`. The same on every retry and every redelivery of the event; de-duplicate on it |
| `X-BurnerByte-Delivery-ID` | `<event id>:<webhook id>`: the same on every attempt and redelivery of the event to this webhook |
| `X-BurnerByte-Timestamp` | Unix seconds at which this attempt was signed |
| `X-BurnerByte-Signature-V1` | `v1=` + hex HMAC-SHA256 of `timestamp + "." + body`, keyed with the webhook secret. During a secret rotation's overlap window: a comma-separated list, `v1=<new>,v1=<old>` |
| `X-BurnerByte-Signature` | Legacy: hex HMAC-SHA256 of the body only, with the current secret. Kept for existing receivers; it does not cover the timestamp, so it cannot prevent replay |

To verify: recompute `HMAC-SHA256(secret, X-BurnerByte-Timestamp + "." + raw_body)`,
compare it in constant time with the hex after each `v1=` entry, accept the
request if any entry matches, and reject it if the timestamp is more than a
few minutes from your clock. Use the raw request bytes, not re-serialised
JSON.

```python
import hmac, hashlib, time
def verify(secret: bytes, ts: str, body: bytes, header: str, tolerance=300) -> bool:
    if abs(time.time() - int(ts)) > tolerance:
        return False
    want = hmac.new(secret, ts.encode() + b"." + body, hashlib.sha256).hexdigest()
    sigs = [e.strip()[3:] for e in header.split(",") if e.strip().startswith("v1=")]
    return any(hmac.compare_digest(want, s) for s in sigs)
```

**Delivery is at least once.** An event can reach your endpoint more than
once: failed attempts are retried, and smtpd sends an `email.received` event
again when a crash or a restart cut its delivery short (see below). Every copy
carries the same event id and a byte-identical body (`timestamp` is when the
event happened, the email's receive time for `email.received`), so keep the
ids you have handled for a day or so and ignore repeats.

**Rotating the secret.** `POST /api/v1/orgs/{orgId}/teams/{teamId}/webhooks/{webhookId}/rotate-secret`
(same permission as managing the webhook, `team.webhooks.manage`) returns the
new secret once. With `{"overlap": "24h"}` (1m to 168h) the old secret keeps
signing next to the new one until `previous_secret_expires_at`, so a receiver
that accepts any matching `v1=` entry can switch secrets inside the window
without rejecting an event. Without an overlap the old secret stops at once.
A receiver that compares the whole header against a single signature rejects
deliveries during an overlap; rotate such a receiver without one.

**Storage.** Signing secrets are encrypted at rest with `encryption.key`, like
SSO, SMTP and storage secrets; without a key they are stored in plaintext and
the API warns at startup. Secrets stored before a key was set are encrypted in
place at startup and by the `webhook_maintenance` worker, without changing
their value. The smtpd process needs the same key to sign deliveries.

Any `2xx` is success. Redirects are not followed — a `3xx` counts as a failed
attempt — so the configured URL must answer directly. A delivery makes
`1 + defaults.webhook_max_retries` attempts (backoff 1s, 5s, 25s, then 25s);
after `defaults.webhook_disable_after` consecutive failed deliveries (default
20) the webhook is deactivated and `disabled_reason` records why.
`consecutive_failures` and `disable_after` on the webhook show how close it
is; a success or re-activating it resets the streak. `failure_count` is the
lifetime number of failed deliveries and is never reset.

**Where a webhook may point.** URLs must use `https`, and both the API (when
the webhook is saved) and the delivery dialer refuse a host that resolves
into internal address space: private, carrier-grade NAT, unique-local,
loopback, link-local and so on. The dialer connects to the address it
checked, so a DNS answer that changes later cannot redirect a delivery. A
receiver on your own private network can be allowed with
`security.webhook_allowed_cidrs` (`BB_SECURITY_WEBHOOK_ALLOWED_CIDRS`, e.g.
`10.20.0.0/16`); set it on both the API and smtpd. Loopback, link-local
(including the cloud metadata service), multicast and broadcast can never be
listed.

### Events of received mail

When smtpd stores an email it also has to fire its webhooks, record
`email.received` in the audit log and push the live update to open inboxes.
These used to run after the email was committed, so a crash or a Redis outage
in between lost them. They now go through a transactional outbox:

1. The email, its notification, a record of its analytics counts and an
   `event_outbox` row naming the pending effects (`webhook`, `audit`,
   `realtime`) are written in one statement and commit together.
2. Right after the commit smtpd performs the effects and marks the row done:
   on the normal path nothing waits for the worker.
3. A worker in every smtpd replica (`workers.outbox_interval`, default 5s)
   claims rows the first attempt did not finish, with `FOR UPDATE SKIP LOCKED`
   and a lease that outlasts a webhook's retries, so replicas never run the
   same row at once. A failed effect is retried with exponential backoff
   (5s doubling up to 10 minutes); only the effects still pending are
   repeated.
4. A row whose effects still fail after `workers.outbox_max_age` (default
   24h) is dead-lettered. System administrators see the pending, overdue and
   dead counts in `GET /admin/health` (`event_outbox`) and under **Settings →
   Event delivery**, where dead-lettered events can be retried once
   the cause is fixed or discarded (`GET /admin/outbox/dead`,
   `POST /admin/outbox/{id}/retry`, `DELETE /admin/outbox/{id}`, both audited).
5. Completed rows are deleted after `workers.outbox_retention` (default 7
   days) by the API's retention worker.

What each effect guarantees:

| Effect | Guarantee |
|---|---|
| Webhook | At least once, with a stable event id (see above) |
| Audit entry | Exactly once: it is stored under the event id |
| Live update | At least once; the web app ignores a repeated event |
| Notification, analytics counters | Exactly once: written in the email's transaction (the counts are folded into the counters moments later) |

## Frontend routes

| Route | Description |
|---|---|
| `/` | Landing page |
| `/try` | Public demo inbox (only when demo mode is enabled) |
| `/setup` | One-time setup wizard |
| `/login`, `/register` | Authentication |
| `/forgot-password`, `/reset-password`, `/verify-email` | Account recovery and verification |
| `/invite` | Accept an organization invitation |
| `/onboarding` | Create or join an organization |
| `/dashboard` | Organization overview |
| `/inboxes`, `/inboxes/[id]` | Inbox list and live email reader |
| `/email/[emailId]` | Email detail |
| `/domains`, `/domains/[domainId]` | Domains and DNS verification |
| `/teams` | Teams and domain assignments |
| `/webhooks`, `/api-keys` | Integrations |
| `/audit`, `/analytics` | Audit log and analytics (`?range=7d`, or `?range=custom&from=…&to=…`) |
| `/settings` | Organization settings, members, roles, SSO, system config; one section at a time, linkable as `/settings?section=general\|users\|roles\|sso\|system` |
| `/profile`, `/profile/sessions`, `/profile/delete` | Account management |
| `/admin` | Platform administration |

## Screenshots

| | |
|---|---|
| ![Landing](web/public/screenshots/landing.png) **Landing** — what a signed-out visitor sees | ![Sign in](web/public/screenshots/login.png) **Sign in** — email and password, or SSO when configured |
| ![Home](web/public/screenshots/home.png) **Home** — generate an inbox, then watch the grid | ![Inbox](web/public/screenshots/inbox.png) **Inbox** — live list with TTL countdown and renew |
| ![Dashboard](web/public/screenshots/dashboard.png) **Dashboard** — volume, activity and storage at a glance | ![Domains](web/public/screenshots/domains.png) **Domains** — DNS verification state per domain |
| ![Teams](web/public/screenshots/teams.png) **Teams** — members, domains and inbox counts | ![Analytics](web/public/screenshots/analytics.png) **Analytics** — time series, peak hours, top senders |
| ![Audit log](web/public/screenshots/audit.png) **Audit log** — filterable trail with CSV export | ![Settings](web/public/screenshots/settings.png) **Settings** — org, members, roles, SSO and system config |
| ![Webhooks](web/public/screenshots/webhooks.png) **Webhooks** — signed deliveries, health and failure streaks | ![Roles](web/public/screenshots/roles.png) **Roles** — built-in and custom roles with their permissions |
| ![API keys](web/public/screenshots/api-keys.png) **API keys** — scoped, expiring keys per team | ![Sessions](web/public/screenshots/sessions.png) **Sessions** — every signed-in device, revocable one by one |
| ![Storage](web/public/screenshots/storage.png) **Storage** — providers, usage and the platform owner | ![Setup storage](web/public/screenshots/setup-storage.png) **Setup** — choosing where attachments are stored |

## Tech stack

- **Backend** — Go 1.26, Chi v5, pgx/pgxpool, go-redis, minio-go (MinIO, S3,
  R2), Azure SDK for Go (azblob, azidentity), Prometheus; Google Cloud Storage
  through its JSON API with golang.org/x/oauth2
- **Frontend** — Node 26, Next.js 16.5, React 19.3, TypeScript 6, Tailwind CSS 4,
  shadcn/ui, Zustand, TanStack Query, Recharts
- **Docs** — [burnerbyte.com/docs](https://burnerbyte.com/docs)
- **Storage** — PostgreSQL 19 (16 to 19 supported), Redis 8 (Redis 7 and
  Valkey 8 also work; licences in [UPGRADING.md](UPGRADING.md#redis-8-licence-and-valkey)),
  MinIO, local disk, AWS S3, Cloudflare R2, Azure Blob Storage or Google Cloud
  Storage
- **Tests** — Go `testing` with `rapid` property tests; Vitest and Testing
  Library on the frontend

## Database

73 migrations produce 45 tables, 119 indexes and 13 triggers. Migrations are
applied by the `migrate` service in Docker, or by `make migrate-up` locally.

<details>
<summary>Tables</summary>

`users`, `organizations`, `org_memberships`, `teams`, `team_memberships`,
`domains`, `domain_assignments`, `domain_verification_history`, `inboxes`,
`emails`, `attachments`, `webhooks`, `webhook_delivery_logs`, `api_keys`,
`audit_logs`, `invites`, `invite_team_assignments`, `sessions`, `setup_state`,
`password_reset_tokens`, `email_verification_tokens`, `system_configs`, `roles`,
`permissions`, `role_permissions`, `notifications`, `sso_providers`,
`sso_domain_mappings`, `user_sso_identities`, `hourly_email_stats`,
`daily_email_stats`, `daily_team_email_stats`, `daily_domain_email_stats`,
`daily_sender_domain_stats`, `org_analytics_counters`, `team_analytics_counters`,
`org_activity_buckets`, `team_activity_buckets`, `storage_deletion_queue`,
`storage_providers`, `platform_owner`, `storage_migration_jobs`, `storage_migration_items`,
`event_outbox`, `email_count_deltas`

</details>

## Configuration

Configuration resolves in this order: defaults → `config.yaml` (optional) →
environment variables → values stored in the database by the admin UI.

Every key can be set from the environment: `BB_`-prefixed variables map onto the
config tree (`BB_SMTP_HOSTNAME` → `smtp.hostname`), and `DATABASE_URL`,
`REDIS_URL`, `JWT_SECRET` and `ENCRYPTION_KEY` are read unprefixed. Secret-bearing
variables also accept a `<NAME>_FILE` form naming a file that holds the value
(`JWT_SECRET_FILE`, `DATABASE_URL_FILE`, `ENCRYPTION_KEY_FILE`, `REDIS_URL_FILE`,
`BB_MINIO_ACCESS_KEY_FILE`, `BB_MINIO_SECRET_KEY_FILE`, `BB_MAILER_USERNAME_FILE`,
`BB_MAILER_PASSWORD_FILE`, `BB_SSO_CLIENT_SECRET_FILE`, `BB_METRICS_TOKEN_FILE`),
for Docker and Kubernetes secrets; a non-empty `<NAME>` wins over it. See
[`.env.example`](.env.example) for the full list and
[`config.example.yaml`](config.example.yaml) for the file form. Mailer, storage,
SSO and platform settings can also be changed at runtime from the admin UI and
take effect without a restart.

The bundled MinIO is a convenience too: to keep attachments in AWS S3,
Cloudflare R2, Azure Blob Storage, Google Cloud Storage or another MinIO, add
it under **Settings → Storage** as the platform owner and activate it (or
choose it in the setup wizard). Files already stored stay where they are; the
bundled MinIO keeps serving them.

The bundled Postgres and Redis containers are a convenience, not a requirement.
To run against managed instances, set `EXTERNAL_DATABASE_URL` and
`EXTERNAL_REDIS_URL` in `.env` — the API, the SMTP server and the migration job
all honour them, so the schema is applied to your database. They are named
distinctly because `.env` is shared with the from-source workflow, where
`DATABASE_URL` points at `localhost` — which inside a container is the container
itself.

Every database statement has a time limit. An API request's or smtpd's
statement that runs longer than `database.statement_timeout` (30 seconds by
default) is cancelled by PostgreSQL and the API answers `503` with code
`query_timeout` and a `Retry-After` header, instead of a server error. The
API's background workers use `database.worker_statement_timeout` (5 minutes by
default; `0` for no limit): they work in small batches, so each of their
statements takes well under a second, and one cancelled by the limit is logged
as a warning with the worker's name and picked up again on the worker's next
run. The heavy read
endpoints (analytics ranges and their CSV export, the audit logs and their
export, admin system stats, Stored files and its totals, storage usage) run
as reports on a small pool of their own, `database.reports_max_conns` (5)
connections, each report within `database.reports_statement_timeout` (60
seconds) as a whole, so a burst of reports cannot take the connections that
sign-ins and mail need. Migrations run with the `migrate` tool on their own
connection and are not limited; keep `statement_timeout` out of
`DATABASE_URL`, which the migration job shares.

Database and Redis are the only settings that cannot be changed from inside the
app: the setup wizard's own state lives in that database, so the connection has
to be resolved before the process can serve anything. The wizard shows which
instance it is connected to, with credentials stripped.

## Documentation

**[burnerbyte.com/docs](https://burnerbyte.com/docs)** — installation, Docker,
the configuration reference, architecture, RBAC, domains, inboxes, webhooks, API
keys, SSO, the settings cascade, production hardening, reverse proxy, DNS setup,
monitoring, and troubleshooting.

Each page states which release it has been checked against. Spotted something
wrong or out of date? Open an issue in this repository.

Earlier releases served the docs from the app itself at `/docs`, rendered from
MDX in this repository. Publishing them instead means they are readable before
you have an instance to read them on, indexed once rather than once per
deployment, and this image no longer carries a documentation renderer, a syntax
highlighter and a search endpoint it used for nothing else.

Set `DOCS_URL` to repoint every "Docs" link in the app at a mirror you host. It
is a build arg like the other `NEXT_PUBLIC_*` values, so rebuild the frontend
image after changing it.

**When you change behaviour, update the docs in the other repo in the same
change.** They are no longer in this tree, which makes that a habit rather than
something the diff reminds you of.

Steps for upgrading between releases that need more than a rebuild are in
[UPGRADING.md](UPGRADING.md).

Design documentation lives in [`PRODUCT.md`](PRODUCT.md) (users, principles) and
[`DESIGN.md`](DESIGN.md) (palette, typography, components).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for the development setup and branching
model, and [SECURITY.md](SECURITY.md) to report a vulnerability. Participation is
governed by the [Code of Conduct](CODE_OF_CONDUCT.md).

## Maintainer

Built and maintained by **Ali Jaradat** ([@amjaradat01](https://github.com/AmJaradat01)).
See [AUTHORS](AUTHORS) for the full list of contributors.

## License

Apache 2.0 — see [LICENSE](LICENSE).
