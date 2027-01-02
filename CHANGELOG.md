# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) loosely, and the project
uses [Semantic Versioning](https://semver.org/spec/v2.0.0.html): `feat:` work
takes a minor bump, `fix:` / `docs:` / `test:` a patch.

## v1.33.1 (January 2027) — Web build fix after dependency updates

### Fixed
- The web app's pnpm lockfile is regenerated after combining the Vite and Testing Library dependency updates. `pnpm install --frozen-lockfile` had failed on `develop`, so the web build and the CI jobs that install from the lockfile could not run.

### Changed
- `@testing-library/jest-dom` 6.9.1 → 8.0.0 (test-only dependency).
- `vite` 8.4.4 → 8.4.6, `@vitejs/plugin-react` 6.3.1 → 6.4.0, `@tanstack/react-query` and `@tanstack/react-query-devtools` 5.108.9 → 5.108.10.

## v1.33.0 (December 2026) — Never indexed by search engines, no SEO metadata, and / goes to sign in

### Changed
- **Instances are never indexed by search engines.** The web app sends `X-Robots-Tag: noindex, nofollow, noarchive, nosnippet, noimageindex` on every response (static assets, `/try` and error pages included) and every page carries the matching robots meta tag; the API and the first-run installer send `X-Robots-Tag: noindex, nofollow, noarchive` on every response, including `/api/v1/docs`, `/healthz`, `/readyz`, `/metrics` and signed download links.
- **`/` sends signed-out visitors to the sign-in page**, and a fresh install to `/setup`; signed in, it is the home page as before.
- **`robots.txt` allows crawling and lists no sitemap**, so crawlers can see the noindex; the per-crawler rules are gone.
- **Each page has a plain title**, such as "Sign in — BurnerByte" or "Dashboard — BurnerByte".
- **The sign-in page links to the `/try` demo inbox** while demo mode is on.

### Removed
- **The public landing page at `/`.**
- **Search-engine metadata:** the sitemap, description, keywords, JSON-LD structured data, Open Graph and Twitter card metadata and images, the canonical link, the `/.well-known/api-catalog` document and the `Link` header on `/`.
- **The `NEXT_PUBLIC_SITE_URL` build setting**, which only that metadata used.

## v1.32.1 (December 2026) — No licensing wording in the app's pages

### Changed
- **The app's pages no longer mention licensing.** The license is stated in LICENSE, NOTICE and the README.

## v1.32.0 (December 2026) — Elastic License 2.0, no AGPL code in the web app and a condensed changelog

### Changed
- **License changed to the Elastic License 2.0.** BurnerByte is now source-available: anyone may use, modify and self-host it, companies included; offering it to third parties as a hosted or managed service needs the maintainer's written permission. Package metadata, the OpenAPI document and the image labels say `Elastic-2.0`, a `NOTICE` file carries the copyright, and the images ship the license text. Releases up to and including 1.31.1 remain under Apache-2.0 (`LICENSES/Apache-2.0.txt`; see UPGRADING.md).
- **The session lists parse User-Agents with the MIT-licensed `bowser`** instead of the AGPL-licensed `ua-parser-js`, so no AGPL code ships in the web app; browser, OS and device labels are unchanged.
- **CHANGELOG condensed** to concise, user-facing entries; every release heading is unchanged.

## v1.31.1 (December 2026) — Team attachment settings that apply, platform settings that persist, fresh screenshots and cleaner docs

### Changed
- **Documentation describes the current release only.** Release history moved out of README, UPGRADING, CONTRIBUTING and the OpenAPI descriptions; storage provider setup is on the [documentation site](https://burnerbyte.com/docs), and the in-app storage help links point there.
- **Example configuration corrected.** The SSO redirect URL is `/api/v1/auth/sso/{provider}/callback`, and `.env.example` no longer sets `BB_PASSWORD_POLICY_BCRYPT_COST=10` (the default is `12`); check a `.env` copied from an earlier example.

### Fixed
- **A team's `attachments_enabled` setting now takes effect.** Attachments resolve most specific first: domain assignment, team, domain, organization, platform default (`inherit` defers). Changing a team's value needs `org.domains.manage`. Migration `000074` removes stored team `enabled` values; a stored `disabled` now applies (see UPGRADING.md).
- **`demo_enabled` saved in Settings → System survives a restart** and takes precedence over `DEMO_ENABLED`, like the other platform settings (see UPGRADING.md).
- **`PUT /admin/platform` changes only the fields it is sent.** `max_inbox_ttl` of `0`, `"0"`, `"0s"` or `""` removes the limit permanently, and invalid values (including `password_min_length` below 6 or an unknown time zone) answer `400` (see UPGRADING.md).
- **The screenshot script works with the 1.30 settings navigation**; product screenshots are recaptured.
- **The reconnecting banner and search highlights use the design's warning colours**, with a spinner icon so the banner's state is not shown by colour alone.

## v1.31.0 (December 2026) — Worker query time limits, batched cleanup and move starts, pgx 5.14 and the old SSO return paths removed

### Security
- **pgx 5.14.0** fixes GHSA-w722-7wvf-5whx, GHSA-xj8m-whmx-jxhc and GHSA-6h54-xp68-7vc5. Only a database URL with `sslmode=verify-ca` and no `sslrootcert` was exposed; such connections now also check the host name (see UPGRADING.md).

### Changed
- **`database.worker_statement_timeout` defaults to `5m`** (was `0`, no limit); `0` still disables it (see UPGRADING.md).
- **Breaking: the SSO re-verification return paths `/settings` and `/settings/storage` are removed.** `return_to` on `POST /auth/sso/{provider}/reauth` must be `/profile/delete`, `/settings?section=general`, `/settings?section=storage` or `/settings?section=files`; anything else is `400` (see UPGRADING.md).

### Fixed
- **A background job stopped by its time limit is logged as a warning and resumes at its next run**, with its transaction rolled back so no lock or lease outlives it.
- **Expired-email cleanup deletes in batches** of 1,000, keeping what it committed if cancelled.
- **Starting a large storage move no longer times out**: files are added to the move in batches of 20,000.
- **The cleanup job reports errors** from every step instead of ignoring some of them.

## v1.30.1 (December 2026) — Ingest throughput back, query time limits, server-side user search and safer file moves

### Added
- **Database time limits and a reports pool:** `database.statement_timeout` (30s), `database.worker_statement_timeout` (no limit), `database.reports_max_conns` (5) and `database.reports_statement_timeout` (60s), all as `BB_DATABASE_*`. A timed-out request answers `503` `query_timeout` with `Retry-After`; analytics, audit, stats and storage reports run on their own pool.
- **Server-side user search.** `GET /admin/users` takes `search`, `filter` (`members`, `non_members`, `unverified`, `system_admins`) and `org_id` and returns per-filter `counts`; `GET /orgs/{orgId}/members` takes `search`. Migration `000073` adds a trigram index, built concurrently.
- **API key and webhook lists return a `summary`** of the whole list, so header counts are no longer per page.

### Changed
- **Dependencies updated**, including lucide-react 1.x, TypeScript 6.0, React 19.3, Tailwind CSS 4.3 and the Azure SDK for Go; unused form libraries were removed from the web app.

### Deprecated
- **SSO re-verification return paths `/settings` and `/settings/storage`**: still accepted and rewritten to their `?section=` form in 1.30.x, removed in 1.31.0.

### Fixed
- **smtpd ingest throughput is back to 1.29 levels** (about a fifth was lost in 1.30.0): each email, its attachments, outbox row and audit entry are stored in one durable statement before the `250` reply.
- **Admin system stats are read in one statement**, and query errors are reported instead of falling back to full-table counts.
- **`rate_limit.storage_test` is documented correctly** as per minute per client IP.
- **Storage moves respect their concurrency and bandwidth limits**, and the "move finished" audit entry and owner email are sent even during shutdown.
- **Batched cleanups and the storage deletion queue keep to their batch size** instead of occasionally processing a whole backlog in one statement.
- **SSO re-verification returns to `/settings?section=…` addresses**; `return_to` must be one of the listed pages.
- **Searching Settings → Users & Members finds matches on every page**, not only the 50 loaded.
- **Team and team-member search treats `%`, `_` and `\` literally** and refuses searches over 200 characters with `400`.
- **Pages no longer shift when they finish loading** (API keys, domains, teams, webhooks, audit log, inboxes).

## v1.30.0 (December 2026) — Storage providers (S3, R2, Azure, GCS), a platform owner, moving stored files and an event outbox

### Security
- **Only the platform owner changes storage.** A single platform owner (the setup account, or the oldest system admin on existing installs, chosen by migration `000065`) is the only account that can manage storage providers, move files or transfer the role; other system admins have read access.
- **Storage changes re-verify, confirm, audit and alert:** each needs the owner's password or a fresh SSO sign-in plus a typed confirmation, is audited at critical or warning severity and emailed to the owner. API keys cannot call these endpoints.
- **Storage provider endpoints are checked for SSRF** when saved and on every connection; loopback, link-local and multicast are always refused, private ranges unless listed in `security.storage_allowed_cidrs`.
- **Storage credentials are never returned or logged**; they are encrypted with `encryption.key`, which is required to save one.

### Added
- **Storage providers: AWS S3, Cloudflare R2, Azure Blob Storage, Google Cloud Storage and local disk, besides MinIO**, each with its usual credential methods. Several providers can hold files at once; one is active for new attachments. See the [storage documentation](https://burnerbyte.com/docs) for least-privilege permissions.
- **Signed download links** on every provider that supports them; `storage.signed_links: false` serves every download through the API.
- **Settings → Storage** to add, test, activate and remove providers and transfer the owner role; **Settings → Stored files** to browse every attachment and move files between providers with pause, resume, cancel, retry and a failure report.
- **A resumable, verified file mover** (SHA-256 checked) tuned by `storage.move_concurrency` (4) and `storage.move_source_safety_window` (20 minutes).
- **The setup wizard chooses the storage provider**, tested before it is saved.
- **Storage admin API** under `/admin/storage/` (providers, owner, files, totals, migrations and their actions).
- **Webhook event ids:** every delivery carries `X-BurnerByte-Event-ID` and an `id` in the body, identical across retries; `X-BurnerByte-Delivery-ID` is `<event id>:<webhook id>`.
- **Settings → Event delivery** and `/admin/outbox` endpoints to inspect, retry or discard dead-lettered events, with `workers.outbox_interval` (5s), `workers.outbox_batch_size` (100), `workers.outbox_max_age` (24h) and `workers.outbox_retention` (168h).

### Changed
- **The `minio:` configuration and `BB_MINIO_*` configure the bootstrap provider** ("Bundled storage") until the owner saves it through the API. Existing storage becomes the active provider with nothing to move (see UPGRADING.md).
- **`PUT /admin/config/storage` is retired** (`410`); the `GET` and `POST /admin/infra/test-storage` remain as read-only checks.
- **Settings navigation:** Roles, SSO, Storage, Stored files, Event delivery and System.
- **The platform owner cannot be demoted or deleted** until the role is transferred (`409 platform_owner`).
- **Webhooks are delivered at least once:** receivers should de-duplicate on `X-BurnerByte-Event-ID`.
- **Upgrade the API and smtpd together**, and run migrations `000064` to `000072`; none rewrites `attachments` or `emails`. Check the chosen owner with `GET /api/v1/admin/storage/owner`.

### Fixed
- **Webhooks, audit entries and live updates are no longer lost if smtpd crashes after storing an email**: they go through a transactional outbox (migration `000068`).
- **Received emails are counted once**, not once per API replica.
- **Every webhook retry is recorded in the delivery log again.**
- **General settings no longer autosave while the discard prompt is open.**

## v1.29.0 (December 2026) — Search, bulk actions, analytics ranges, end-to-end tests and installs that start again

### Security
- **Bundled MinIO: CVE-2025-62506 fixed** (a restricted service account or STS session could exceed its inline policy).
- **Bundled MinIO and mc are built against patched Go libraries**, so the image scan reports no HIGH or CRITICAL advisories: grpc 1.83.2 (CVE-2026-33186, CVE-2026-84304, CVE-2026-84445, GHSA-hrxh-6v49-42gf); x/net 0.64.0 (CVE-2026-25681, CVE-2026-27136, CVE-2026-33814, CVE-2026-39821, CVE-2026-46600, CVE-2026-78661, CVE-2026-78669, CVE-2026-97044); x/crypto 0.60.0 (CVE-2025-47913, CVE-2026-39828 to CVE-2026-39832, CVE-2026-39835, CVE-2026-42508, CVE-2026-46595, CVE-2026-46597, CVE-2026-56854); x/text 0.44.0 (CVE-2026-56851, CVE-2026-56852); klauspost/compress 1.20.2 (CVE-2026-63209, CVE-2026-116591); prometheus 0.311.3 (CVE-2026-42151, CVE-2026-42154); amqp091-go 1.13.0 (CVE-2026-77403 to CVE-2026-77408, CVE-2026-77410 to CVE-2026-77412, CVE-2026-79921); thrift 0.24.0 (CVE-2026-41602, CVE-2026-43871, CVE-2026-48586); go-jose 4.1.6 (CVE-2026-34986, CVE-2026-116587); otel/sdk 1.44.0 (CVE-2026-24051, CVE-2026-39883); jsonparser 1.1.2 (CVE-2026-32285); swag/yamlutils 0.27.1 (CVE-2026-85280).

### Added
- **Search and filters inside an inbox.** `GET /inboxes/{id}/emails` takes `q`, `read`, `has_attachments`, `received_from`, `received_before` and `sort`; summaries include `from_name`. The inbox page searches as you type, with filters kept in the URL.
- **An inbox list at `/inboxes`**, with `search`, `status`, `domain_id`, `team_id`, `has_unread` and `sort` on `GET /inboxes`.
- **Bulk actions:** `POST /emails/bulk`, `POST /inboxes/bulk` and `POST /orgs/{orgId}/domains/bulk-assign` / `bulk-unassign`, with per-item results and the same permissions and audit entries as single actions; row selection in the web app.
- **Analytics over a date range compared with the previous period**, via `GET /orgs/{orgId}/analytics/range` and the team equivalent (plus `/export` as CSV). Migration `000063` adds activity rollups, pruned after `BB_WORKERS_ANALYTICS_ACTIVITY_RETENTION` (default two years).
- **`security.webhook_allowed_cidrs`** (`BB_SECURITY_WEBHOOK_ALLOWED_CIDRS`, empty by default) allows webhooks to private ranges; loopback, link-local and multicast stay refused.
- **`GET /emails/{emailId}/attachments/{attachmentId}/content`** streams an attachment through the API.
- **A real 404 page, not-found states, loading skeletons, settings section URLs (`?section=`) and an unsaved-changes prompt.**

### Changed
- **MinIO is built from upstream source** (`deploy/minio`) because the official image can no longer be pulled. The first `docker compose up` compiles it (5 to 10 minutes, about 2 GB of memory, access to `proxy.golang.org`); existing data is unchanged.
- **Email search uses trigram matching** (migration `000062`), finding partial words, addresses and non-Latin text. The migration rewrites `emails` under a lock: about 20 seconds per 50,000 emails, during which mail is not stored, so plan a quiet moment.
- **The web app is light-only and English-only**; `next-themes` and `next-intl` are removed.
- **Deletes and read-state changes are pushed to open pages** as an `emails.changed` event.

### Fixed
- **Fresh installs start again**: MinIO's image no longer pulls anonymously, and `minio-init` failed with the official image (since 1.25.0).
- **Attachments download in the Docker Compose stack**, through the API instead of an unreachable presigned URL.
- **Opening the email verification link while signed in shows the result.**
- **Mail with a very large text body is stored** instead of failing and being retried forever.
- **smtpd could store a received message twice for the same recipient (since 1.25.0)**; each spooled message now has a single owner and a delivery key, so a crash or concurrent scan cannot duplicate or partially store an email.
- **The OpenAPI description of `GET /emails/{emailId}/attachments/{attachmentId}`** correctly says it returns `200` with `{"url": ...}`.
- **Accessibility fixes** from axe-core checks: contrast, labels, keyboard access to member rows and notifications, and larger touch targets.

## v1.28.1 (December 2026) — Safer PostgreSQL upgrades, bounded mail sanitising, atomic sign-in limits and large-org deletes

### Security
- **Web dependencies pinned to patched versions:** `es-toolkit` 1.54.0 (GHSA-mc5p-3gj7-h877) and `postcss-selector-parser` 7.2.1 (GHSA-67xj-gfww-g738).
- **Inline CSS in received mail can no longer stall delivery.** Oversized `style` attributes (over 2 KiB, or past 128 KiB per message) are dropped before parsing, each message is sanitised once with a 30-second deadline, and a timed-out message is stored without styles rather than retried.
- **Sign-in and re-verification attempts are counted before the password is checked**, so concurrent wrong passwords cannot exceed `lockout.max_attempts` or `security.reauth_max_failures`. Refusals while locked are audited as failed logins with reason `account_locked`.

### Added
- **`scripts/upgrade-postgres.sh` checks free disk space** before stopping anything; `--skip-space-check` overrides it.

### Changed
- **Foreign keys to roles and permissions are indexed** (migration `000061_role_fk_indexes`); writes to the small affected tables wait briefly while the indexes are built.

### Fixed
- **`scripts/upgrade-postgres.sh` no longer reports success after an interrupted restore.** It stops at the first error and compares both clusters in full before suggesting the old volume be removed.
- **Upgrading again after a rollback no longer starts on an out-of-date copy**: `postgres-preflight` refuses to start PostgreSQL 19 when `pgdata` has been used since the upgrade. The rollback steps now also remove `postgres-data`.
- **A refused upgrade no longer starts Redis 8** and rewrites `redisdata`; `redis` and `minio` wait for `postgres-preflight`.
- **Commands printed by the upgrade script target the right Compose project** and quote paths.
- **Deleting a very large organization no longer exhausts PostgreSQL's lock table** (`53200`).
- **Failed permission lookups answer `500` instead of a narrower list or `403`.**
- **A slow Redis no longer holds the domain lock while creating an inbox** (250 ms timeout on the routing-key write).
- **A locked expired inbox no longer stalls the cleanup batch.**
- **Deletes and transfers that keep losing to concurrent changes answer `409 concurrent_changes`** instead of `400`/`500`, and the web app explains it; deleting an unknown organization answers `404`.
- **Deactivating the last lead of a team is refused** with `409`; deactivating the last owner answers `409` instead of `400`.

## v1.28.0 (December 2026) — PostgreSQL 19, Redis 8 and Node 26, deadlock-free background deletes and foreign key indexes

### Added
- **`scripts/upgrade-postgres.sh`** moves a Compose install's bundled database from PostgreSQL 16 to 19 by dump and restore, leaving the old volume untouched for rollback.
- **`postgres-preflight`** stops `docker compose up` before PostgreSQL starts when the data on disk belongs to another major version, with upgrade instructions.
- **Valkey 8 can be used as the `redis` service.**

### Changed
- **The bundled database is PostgreSQL 19** (was 16), in a new `postgres-data` volume. Compose installs with the bundled database must run `scripts/upgrade-postgres.sh` once before `docker compose up`; see [UPGRADING.md](UPGRADING.md). PostgreSQL 16 to 19 are supported for external databases.
- **The bundled Redis is Redis 8** (was 7); it reads Redis 7 data, but rolling back requires removing the Redis volume.
- **The frontend is built and run on Node 26** (was 22); source builds need `npm install --global corepack` once.
- **Foreign keys to users and teams are indexed** (migration `000060_fk_indexes`); writes to each small table wait briefly while its index is built.
- **The webhooks page flags an unreadable signing secret** with a "Rotate secret" button.

### Fixed
- **Inviting no longer deadlocks with account deletion**; an invite from an account deleted meanwhile answers `409`.
- **Background cleanups no longer block or deadlock with user-facing deletes**: they skip rows held by other transactions.
- **Deadlocks and serialization failures are retried** for account deletion, invites and background deletes.
- **Webhooks never sign with ciphertext on servers without `ENCRYPTION_KEY`.** A secret that looks encrypted but cannot be opened is reported as `secret_unavailable: true`, its deliveries are skipped, and enabling the webhook answers `409` until the secret is rotated.

## v1.27.2 (December 2026) — Audit fixes, safer deletion locking, re-verification sign-out, UI fixes and new screenshots

### Security
- **Repeated wrong passwords on re-verification sign the session out.** After `security.reauth_max_failures` (`BB_SECURITY_REAUTH_MAX_FAILURES`, default 5, `0` disables) wrong passwords on one session it is revoked, answering `401 session_revoked_reauth` and audited as `user.reauth_session_revoked`.
- **Lockout counters always expire**, so a Redis failure can no longer lock an account or IP out indefinitely.

### Added
- **Scripts to seed demo data and recapture product screenshots** (see CONTRIBUTING.md).

### Changed
- **Product screenshots retaken for v1.27.**

### Fixed
- **Rolling migration `000059` back and forward no longer corrupts webhook signing secrets**; databases already affected on v1.27.0 or v1.27.1 are repaired at startup when `ENCRYPTION_KEY` is set. No new migration is needed.
- **One webhook secret that cannot be encrypted no longer leaves the rest in plaintext.**
- **A brief database error no longer closes live inbox streams for good**; sockets close with `1013` only after three failed re-checks.
- **Permission checks that cannot reach the database answer `500`, not `403`.**
- **Formatted HTML email keeps its look:** a strict allowlist of inline CSS properties survives sanitising, while `url()`, `expression()`, `position`, `@import` and similar stay blocked. Applies to mail received after the upgrade.
- **Creating an inbox can no longer race a deletion and leave mail routed to it**, and mail sent while an inbox is being created is delivered.
- **Deleting an organization, team, domain or account no longer deadlocks** with member changes, and account deletion re-checks last-owner, last-lead and last-admin roles under its locks.
- **Members whose role lacks `org.view` get their own teams** from `GET /orgs/{orgId}/teams`, and pages they cannot use show a "No access" state.
- **The web app stops retrying when it is no longer a member** of the current organization.
- **UI fixes:** session IPs without a netmask, role permission percentages, the sessions table, switch thumbs, analytics storage and totals, equal-period trends, consistent inbox-created counts, no 401 on page load, and the create-inbox picker starting on your own team and remembering your last domain.

## v1.27.1 (December 2026) — Updated Go build image, Go libraries, migrate and CI actions

### Changed
- **The API and smtpd images are built with Go 1.27.5**; building from source still needs Go 1.26.12 or newer.
- **Go libraries updated**, including pgx 5.13.0, chi 5.5.0, go-redis 9.24.1, minio-go 7.4.1 and go-oidc 3.22.0.
- **The Compose `migrate` service uses `migrate/migrate` v4.20.1.** Rebuild with `docker compose build --pull`.

## v1.27.0 (December 2026) — Live session revocation, account protection, webhook secret rotation and inbox lifecycle fixes

### Security
- **Webhook signing secrets are encrypted at rest** with `ENCRYPTION_KEY` (migration `000059`); existing secrets are encrypted at startup. Rolling the migration back deactivates webhooks with encrypted secrets.
- **Accepting an invite checks its allowed sign-in methods** (`allowed_auth`), answering `400` otherwise.
- **smtpd reads encrypted settings**, so give it the same `encryption.key` as the API; it exits if the key is invalid.
- **Members can no longer claim administrative addresses** (`admin@`, `postmaster@`, `abuse@` and others) on an organization's domains, which could be used to obtain TLS certificates. The list is `defaults.reserved_inbox_aliases` (`BB_DEFAULTS_RESERVED_INBOX_ALIASES`).
- **Deleting a domain checks the organization first**, so another organization's inbox count no longer leaks.
- **Password re-verification is locked out like sign-in** (`423 locked` with `Retry-After`), audited as `user.reauth_locked`.
- **Deleting an account no longer orphans organizations, teams or the platform**: it answers `409 account_deletion_blocked` with `blockers` until ownership is handed over.
- **A deleted account's inboxes stop receiving mail immediately**, and its access tokens are revoked.
- **Public read endpoints are rate limited** by `rate_limit.public` (120 per minute per IP).
- **Open WebSockets close when access is withdrawn** (sign-out, password change, revoked key, lost permission and similar), re-checked every `security.ws_revalidate_interval` (30s). Close codes: `4401` session or key ended, `4403` permission lost, `4404` inbox gone, `4410` inbox expired.
- **Sign-out-everywhere no longer misses tokens minted in the same second.**
- **Migrating a user to SSO-only sign-in revokes their access tokens.**

### Added
- **Webhook secret rotation:** `POST /orgs/{orgId}/teams/{teamId}/webhooks/{webhookId}/rotate-secret`, with an optional `overlap` (up to `168h`) during which deliveries carry both signatures.
- **Webhooks expose `disable_after` and `consecutive_failures`**, and the page warns as a webhook nears automatic disabling.
- **`team_name` on `GET /my/domains` entries**, one entry per team assignment.
- **New settings:** `security.ws_revalidate_interval` (30s), `rate_limit.public` (120/min per IP), `rate_limit.api_key` (300/min per key) and `defaults.reserved_inbox_aliases`.

### Changed
- **The `webhook_retry` worker is now `webhook_maintenance`**, still on `workers.webhook_retry_interval`; it encrypts plaintext secrets and clears expired rotation secrets.
- **The web app follows the server's WebSocket close codes.**

### Fixed
- **`GET /orgs/{orgId}/members/me` needs only membership** and returns the role's permissions, so custom roles see the right navigation.
- **A pending invite is never silently replaced**; a repeat invite answers `409` and bulk rows report `already_invited`.
- **Invite-only SSO sign-up considers every pending invite** for the address.
- **`failure_count` on webhooks is a lifetime total**; `consecutive_failures` drives automatic disabling.
- **Extending an inbox respects the team's maximum TTL**, and expired or deactivated inboxes cannot be extended (`409`).
- **`/my/domains` lists only assignments the caller can create inboxes on.**
- **Inbox expiry is atomic and batched**, emitting exactly one `inbox.expired` per removed inbox, and a mass expiry no longer drops webhooks.
- **Deleting a team or organization stops mail to its inboxes at once.**
- **API keys have their own rate limit** (`rate_limit.api_key`) instead of sharing their creator's.
- **Rate-limit counters can no longer refuse a client for good.**
- **The session limit (`max_sessions`) evicts the oldest sessions again.**
- **WebSocket origin checks are case-insensitive on every socket.**

## v1.26.1 (December 2026) — Patched Go toolchain, dependencies and container images

### Security
- **Built with Go 1.26.12**, fixing advisories in `net/http`, `mime/multipart` and `crypto/x509`; contributors need Go 1.26.12 or newer.
- **Go dependencies updated past their advisories:** `golang.org/x/net` 0.65.0, `x/crypto` 0.62.0, `x/text` 0.45.0, `go-jose/v4` 4.1.9 and `klauspost/compress` 1.21.0.
- **API and smtpd images run on Alpine 3.25** with security updates applied at build time.
- **The frontend image no longer ships npm, npx, corepack or yarn**, removing their vulnerable dependency trees. Rebuild with `docker compose build --pull`.

### Fixed
- **The audit CSV export stops when the client disconnects.**
- **The SMTP connection test reports a failure to set its deadline.**

## v1.26.0 (December 2026) — Team-scoped authorization, resilient sessions, team lead UI and contract fixes

### Security
- **A team lead could take over another member's API key.** Only a key's creator may now update or rotate it; other managers may revoke or deactivate it.
- **API keys are capped at their creator's current permissions**, and a key can only grant scopes it holds.
- **Custom team roles now restrict signed-in users** on inbox, email, attachment and inbox WebSocket routes, not only API keys.
- **Invites can no longer grant team roles the inviter could not grant directly.**
- **Creating a team with domains needs `org.domains.manage`.**
- **Transferring a team strips it from pending invites.**
- **Adding a member directly only reaches users who already share an organization** with the actor; others must be invited by email.
- **Mail subjects and bodies are kept out of the audit log.**
- **Webhook deliveries run on a bounded pool:** `defaults.webhook_workers` (16) and `defaults.webhook_queue_size` (1000).
- **SSO sign-in codes and session-limit choices are bound to the browser that started the sign-in** (login CSRF); a mismatch answers `401 login_binding_mismatch`.
- **OIDC sign-ins use PKCE (S256) and a nonce.**
- **Accounts without a password must have signed in recently to delete themselves** (`security.reauth_max_age`, default 10m); otherwise `403 reauth_required`, resolved through `POST /auth/sso/{provider}/reauth`.
- **Registration no longer reveals which addresses have accounts** when email verification is required; `POST /auth/register` returns `user: null` while verification is pending.
- **Deleting an organization needs the same proof of identity as deleting your account**: a password for password accounts, a recent sign-in otherwise. API keys are refused.

### Added
- **`GET /orgs/{orgId}/members/me/teams`** returns the caller's role in each team.
- **Navigation follows your actual permissions**, with organization and team switchers.
- **Team management for team leads:** archive, restore, leave, bulk member changes, assignment editing; system admins can transfer teams and domains between organizations.
- **Domain bulk verify and delete, and DNS verification history.**
- **`/admin/orgs`**, a platform organization list for system admins.
- **Bulk API key revocation and server-side audit export** (CSV or JSON, capped at 10,000 rows with `X-Truncated`).
- **Auto-disabled webhooks show why** and can be re-enabled.
- **`POST /auth/resend-verification`**, limited by `rate_limit.verification_resend`.
- **`has_password` on the user object.**
- **New settings:** `jwt.refresh_reuse_grace` (20s), `security.reauth_max_age` (10m), `defaults.invite_mx_check` (`on`, `off` or `strict`), `defaults.webhook_workers` and `defaults.webhook_queue_size`.

### Changed
- **Members with `org.domains.view` can open the domains pages.**
- **Signing out, revoking a session, the session limit and refresh-token reuse revoke only that session's access tokens**; sign-out-everywhere and password changes stay account-wide. Tokens issued before the upgrade are covered only by account-wide revocation until they expire.
- **`per_page` is capped at 100 on every list** (larger values were silently reset to 20); `GET /orgs/{orgId}/invites` and `GET /my/domains` return the paginated envelope.
- **Migration `000058`** adds session rotation columns; run it before starting the new API.

### Fixed
- **Opening several tabs at once no longer signs the user out everywhere** (regression from v1.25.0).
- **A transient error while confirming the session no longer signs the user out** of the web app.
- **Invites no longer fail with "domain does not exist" when DNS is unreachable**, unless `defaults.invite_mx_check` is `strict`.
- **Resending an invite keeps its team assignments and sign-in methods** (`POST /orgs/{orgId}/invites/{inviteId}/resend`).
- **The setup wizard assigns its domain to its team** and validates input like the regular endpoints.
- **Creating SSO providers works again**, and updates are validated; providers cannot be renamed.
- **Organization settings save after a system admin sets a quota**, and TTL overrides and the logo can be cleared.
- **Team setting overrides can be cleared with `null`.**
- **`PATCH /admin/users/{id}` saves `max_sessions`, `timezone`, `date_format` and `time_format`.**
- **Deactivating a member reports `sessions_status`** instead of a false warning.
- **The dashboard no longer opens the platform stats stream or audit log without permission**, and domain search and filters cover every page.
- **`/auth/sso-status` reports `enforce_sso` for the caller's own organizations.**
- **SSO buttons on the register page work when the API is on another origin.**
- **Saved notifications open their inbox** (`inbox_id` on `GET /notifications`), and the sessions page marks the right session as current (`current: true`).

## v1.25.1 (December 2026) — Clean shutdown, keyword/value database URLs and complete migration rollbacks

### Fixed
- **The API and smtpd wait for background work on shutdown** (within `server.shutdown_timeout`), so emails, webhook deliveries and DNS checks are not cut off mid-way.
- **Keyword/value database URLs work** (`host=db user=app ...`); the migrate CLI still needs the `postgres://` form.
- **Migration rollbacks of `000036`, `000037` and `000044` are complete**; platform audit rows are archived rather than deleted.

## v1.25.0 (December 2026) — Security hardening across auth, tenancy, SMTP, storage, frontend and deployment

### Security
- **Next.js 16.5.3**, clearing three unauthenticated remote code execution advisories, an image-optimizer SSRF and several cache-poisoning issues; `pnpm audit` is clean.
- **Nonce-based Content-Security-Policy** without `'unsafe-inline'` or `'unsafe-eval'` in production.
- **The service worker no longer caches API responses**, which could show a previous user's inboxes on a shared browser.
- **Open redirects fixed** in login and registration redirects.
- **HTML email remote-content detection is stricter**, and links open in a new tab with `noopener noreferrer`.
- **Docker Compose generates its own secrets** on first boot into a `secrets` volume; no secret appears in container environments. A value set in `.env` always wins.
- **api and smtpd use a dedicated MinIO user** instead of the root credential.
- **The API warns at startup about published default passwords.**
- **The development overlay binds infrastructure to 127.0.0.1**, and `.dockerignore` excludes configuration and key files.
- **Images and CI actions are pinned by digest**, and images are scanned with Trivy.
- **API keys can no longer become full sessions** through WebSocket tickets, and are confined to their own team's routes.
- **SSO account pre-hijacking fixed**: automatic linking requires a verified local address, and unverified provider emails no longer drive provisioning.
- **`allowed_domains` and `auto_provision` apply to config-file SSO providers and fail closed.**
- **Login no longer reveals whether an address has an account.**
- **Lockout is per address and IP**, with an account-wide threshold (`lockout.account_max_attempts`) that spares IPs trusted within `lockout.trusted_ip_ttl`.
- **Login CSRF and a refresh-token rotation race are fixed**, and access tokens issued in the same second as a password change are rejected.
- **Request logs no longer contain bearer secrets.**
- **Tenancy fixes:** cross-org domain-assignment IDOR, a permission-cache collision between org and team roles (migration `000053`), role escalation, team membership requiring org membership, and former members losing access immediately (inaccessible resources answer `404`).
- **Team leads can no longer override org-controlled assignment settings.**
- **Unverified domains held by another organization are released** after `workers.unverified_domain_ttl` (7 days).
- **Org quota fields are system-admin only**, and audit logs no longer store email subjects.
- **Deeply nested MIME can no longer pin the SMTP server:** `smtp.max_mime_depth` (10), `smtp.max_mime_parts` (500) and `smtp.parse_timeout`.
- **SMTP protocol limits:** `smtp.max_connections`, `smtp.max_connections_per_ip`, and caps on session lifetime, commands, line length and recipients.
- **Webhook signatures cover a timestamp** (`X-BurnerByte-Signature-V1` over `timestamp.body` with `X-BurnerByte-Timestamp`); redirects are not followed.
- **The SSRF guard blocks more reserved and embedded-IPv4 ranges.**
- **Realtime `email.received` events carry metadata and a 200-character preview only.**

### Added
- **`<NAME>_FILE` variants for every secret-bearing setting** (`DATABASE_URL`, `JWT_SECRET`, `ENCRYPTION_KEY` and others).
- **`smtpd -healthcheck`** and an optional STARTTLS certificate mount (`SMTPD_TLS_DIR`).
- **Configuration keys for every new limit**, documented in `config.example.yaml` and `.env.example`.

### Changed
- **Upgrading:** the first `docker compose up` generates new infrastructure passwords and applies them to existing volumes. It does not create an encryption key for an existing database; set `ENCRYPTION_KEY` and re-save SSO, SMTP and storage settings to encrypt them.
- **MinIO's default root user is `burnerbyte-root`**; api and smtpd sign in as `burnerbyte-app`.
- **Docker deployments need a persistent volume for `smtp.spool_dir`** (Compose provides `smtpd-spool`).

### Fixed
- **Accepted mail survives a restart:** messages are fsynced to `smtp.spool_dir` before `250` and retried per recipient; `smtp.queue_max_bytes`, `smtp.max_emails_per_inbox` and `smtp.max_inbox_bytes` bound the queue and inboxes.
- **Oversize DATA no longer desyncs the SMTP session**; bare LF follows `smtp.bare_lf_policy`.
- **Attachment objects are deleted on every delete path** through a deletion queue (migration `000055`) and an orphan sweep.
- **`docker compose up` on a clean checkout works** without a `.env`, and `.env` settings now reach the api and smtpd containers.
- **The from-source workflow connects**, with credentials aligned across Makefile, examples and Compose; `make dev-env` writes a `.env`.
- **Linking an SSO provider from the profile works** (`POST /auth/sso/{provider}/link`).
- **`security.require_email_verification` is enforced** at registration and refresh.
- **Changing your password keeps your current session** and signs out the others.
- **Email addresses are normalised** (migration `000054`; collisions are reported for an administrator to resolve).
- **Custom roles work end to end** (migration `000052`), and deleting an organization keeps its audit history (migration `000051`).
- **Retention worker:** audit logs kept for `workers.audit_log_retention` (1 year) and webhook delivery logs for `workers.webhook_delivery_retention` (30 days).
- **Webhook retries reach every attempt**, and endpoints are disabled after `defaults.webhook_disable_after` consecutive failures (migration `000056`).
- **DNS verification is downgraded only after `workers.dns_downgrade_threshold` negatives** (migration `000057`).
- **Inbox quotas, limits and last-owner checks are safe under concurrency.**
- **The public demo user is bounded by `demo.max_inboxes`** (200).
- **SPF lookups have a timeout and cache**, the outbound mailer has dial and send timeouts, and storage settings hot-reload.
- **Web app fixes:** credential errors shown correctly, the public `/try` demo, role loading, WebSocket reconnect backoff and keyboard shortcuts.

## v1.24.0 (September 2026) — Documentation moved out of this repository

### Removed
- **The in-app `/docs` site and its MDX sources.** The documentation is published at [burnerbyte.com/docs](https://burnerbyte.com/docs), and the sitemap and robots file no longer list `/docs`.

### Added
- **`DOCS_URL` (`NEXT_PUBLIC_DOCS_URL`)** repoints every "Docs" link, for deployments that mirror the documentation; changing it needs a frontend rebuild.

### Changed
- **Docs links open the external documentation**; the OpenAPI document is still served at `/api/v1/docs/openapi.json`.

## v1.23.1 (September 2026) — Zero advisories; the CI allowlist is gone

### Security
- **`image-size` 2.0.4 clears the last two production dependency advisories**, leaving none at any severity.

## v1.23.0 (September 2026) — Avatars removed; SSO enforced for system admins

### Removed
- **User and team avatars.** They were URLs that the CSP always blocked and that could have been used as tracking pixels. Migration `000050` drops both columns, and the SSO `picture`/`avatar_url` claim mapping is removed.

### Security
- **`security.enforce_sso_for_system_admins`** requires SSO for system admins who have a linked SSO identity, including those in no organization; it fails closed if the identity lookup errors.
- **Organization logos are validated** (https, a host, no credentials) and now display; `img-src` allows `https:`.

## v1.22.0 (September 2026) — Remaining audit items closed; two verification gaps filled

### Security
- **`X-Forwarded-Proto` is resolved through the trusted-proxy list** once `trusted_proxies` is set.
- **`?token=` on WebSocket endpoints is off by default**, behind `security.allow_token_query_param`; browsers use `/ws/ticket`.
- **`security.require_email_verification`** (off by default) refuses password sign-in until the address is confirmed.
- **`metrics.token`** adds an optional bearer token to `/metrics`.
- **`/auth/refresh` and `/auth/logout` check `Origin`**, which matters under `same_site: none`.
- **The default bcrypt cost is 12** (was 10).
- **Deleting a user revokes their API keys** (migration `000049`).

### Changed
- **Invite tokens are stored hashed, as they always were;** migration `000048` renames the column to `token_hash`.

## v1.21.1 (September 2026) — Two findings the audit missed, and one it caused

### Security
- **CSV formula injection in the audit export fixed**: fields starting with `=`, `+`, `-` or `@` are prefixed with an apostrophe.
- **Swagger UI is pinned to 5.29.0 with subresource integrity** instead of a floating CDN range.

### Fixed
- **`/api/v1/docs` renders again** under the API Content-Security-Policy.

## v1.21.0 (September 2026) — Security audit remediation

### Security
- **Client IP headers are trusted only from `trusted_proxies`** (empty by default). Spoofed `True-Client-IP` or `X-Forwarded-For` headers could previously expose `/metrics`, bypass the login rate limit and API key IP allowlists, and falsify audit IPs.
- **The API refuses to start with Compose's former default JWT key**, which allowed anyone to mint admin tokens.
- **Demoting a system admin takes effect immediately.**
- **SSO account linking requires an authenticated session**, with single-use server-side state.
- **Setup connectivity tests and storage connections are protected against DNS rebinding**, and the setup routes are rate limited.
- **The inbox WebSocket compares full origins.**
- **The email CSP is placed first in the document**, so remote stylesheets are blocked.
- **The bcrypt timing equaliser follows `password_policy.bcrypt_cost`.**
- **The first-run installer generates an encryption key**, so stored secrets are encrypted at rest by default.
- **New webhooks must use `https`**, and the API sends a Content-Security-Policy and, over TLS, HSTS.
- **Go dependencies with 18 reachable advisories updated**, including chi 5.3.0, pgx 5.9.2, x/net 0.55.0, go-jose 4.1.4 and Go 1.26.8.
- **Next.js 16.3.5** and other frontend updates clear 57 of 59 production advisories.

### Changed
- **Runtime images use Alpine 3.23**, and every service runs with `no-new-privileges`.

## v1.20.1 (September 2026) — OpenAPI version bump the v1.20.0 release missed

### Fixed
- **`openapi.json` reports the correct `info.version`.**

## v1.20.0 (September 2026) — Private deployment tooling removed; screenshots recaptured

### Removed
- **`Jenkinsfile` and the `deploy/` scripts**, which described one specific deployment. Docker Compose is the supported deployment path; reverse proxy, TLS and host hardening are the operator's responsibility.

### Fixed
- **Product screenshots recaptured** and all wired into the README.

## v1.19.1 (September 2026) — CI fixes found by CI's first real run

### Fixed
- **`pnpm typecheck` works on a clean checkout**, and the frontend Docker build installs dependencies with `--ignore-scripts`.

## v1.19.0 (September 2026) — Migrated to GitHub; public CI

### Changed
- **The project lives at `github.com/AmJaradat01/burnerbyte`**, with the Go module path `github.com/amjaradat01/burnerbyte`. Security reports use GitHub private vulnerability reporting (see SECURITY.md).

### Added
- **Public CI on GitHub Actions**, running on forks without secrets.

## v1.18.0 (September 2026) — Moved to github.com/amjaradat01/burnerbyte; brand marks

### Changed
- **The Go module path is now `github.com/amjaradat01/burnerbyte`.**
- **The favicon and PWA manifest use the product's brand colours.**

### Added
- **Brand marks in `brand/`**: a full lockup and a standalone `B` mark.

## v1.17.1 (September 2026) — About card trimmed; version shows the nearest tag

### Changed
- **The About card in Settings → System shows the version and author only.**
- **The version badge shows the nearest tag**, with `-dirty` for modified builds.

## v1.17.0 (September 2026) — Version stamping in Docker; tighter CI gates

### Fixed
- **Docker builds report their version** (they showed `dev`): both binaries take a `VERSION` build arg, and smtpd logs its version at startup.

## v1.16.1 (September 2026) — Analytics rendering fixes

### Fixed
- **Analytics on a fresh install no longer shows placeholder dashes**, a zero average line or flat bars without an empty-state message.

## v1.16.0 (September 2026) — Attribution, product screenshots, and a CORS port fix

### Added
- **Product screenshots** in the README.
- **Attribution:** `LICENSE` copyright holder, an `AUTHORS` file, and an About card in Settings → System.

### Fixed
- **Setting `FRONTEND_PORT` alone no longer breaks CORS**; the API's `FRONTEND_URL` follows it.

## v1.15.1 (September 2026) — Documentation navigation and contributor guidance

### Changed
- Documentation and contributor guidance maintenance only.

## v1.15.0 (September 2026) — `team.emails.manage` seeded; documentation fully reconciled with the code

### Fixed
- **Three email endpoints were unreachable with any API key** (mark all read, mark read/unread, delete): migration `000047` seeds `team.emails.manage` and grants it to team lead and member.
- **`config.example.yaml` and `.env.example` list every configuration key.**
- **The OpenAPI document lists six missing routes** and no longer marks seven public routes as requiring a token.

## v1.14.1 (September 2026) — Documentation catch-up for v1.14.0

### Changed
- Documentation maintenance only: `EXTERNAL_DATABASE_URL`/`EXTERNAL_REDIS_URL`, `/readyz` fields and the setup `datastores` object are documented.

## v1.14.0 (September 2026) — Setup wizard validates the real password policy; managed databases under Docker

### Added
- **`EXTERNAL_DATABASE_URL` and `EXTERNAL_REDIS_URL`** point the Docker stack (api, smtpd and migrate) at managed instances.
- **`GET /setup/status` reports the datastore targets** (credentials stripped) until setup completes.

### Fixed
- **The setup wizard validates the password against the live password policy** before moving on.
- **A managed database can be used with Docker**; `DATABASE_URL` in `.env` was previously ignored by Compose.

## v1.13.0 (September 2026) — Config env bindings completed; /docs synced to the code

### Fixed
- **Thirteen documented `BB_*` variables were ignored**, including `BB_MAILER_*`, `BB_SSO_*`, `BB_RATE_LIMIT_TRUSTED_PROXIES` and `BB_PASSWORD_POLICY_BCRYPT_COST`.
- **Domains can verify under Docker**: `BB_SMTP_HOSTNAME` is set on the API too.
- **`/readyz` reports PostgreSQL and Redis individually**, and the setup wizard's infrastructure panel works (`API_ORIGIN` added for the frontend).
- **The service worker no longer errors on browser-extension requests.**
- **The OpenAPI document no longer lists three operations that do not exist.**

### Changed
- **Docker Compose frontend build args follow `API_PORT` and `FRONTEND_PORT`.**

## v1.12.1 (September 2026) — MinIO bucket-creation race

### Fixed
- **api and smtpd could end up on different storage backends** on first start, making mail unreadable; `BucketAlreadyOwnedByYou` is now treated as success.

## v1.12.0 (September 2026) — Docker works on a clean checkout; repo prepared for open source

### Fixed
- **The Compose stack starts**: MinIO is pulled from quay.io and pinned, and the frontend image builds with pnpm 10.
- **`BB_MINIO_*` and `BB_SMTP_HOSTNAME` were ignored**, so object storage never engaged under Docker and the SMTP greeting was malformed.
- **`docker compose up` no longer conflicts with services on the host**: PostgreSQL, Redis and MinIO ports are no longer published (use `docker-compose.dev.yml` for local development).
- **smtpd's local storage fallback can write**, and its files persist in a volume.

### Added
- **`docker-compose.dev.yml`** (used by `make docker-infra`), plus `SECURITY.md` and `CODE_OF_CONDUCT.md`.

### Changed
- **The frontend image uses Node 22 LTS.**

### Removed
- **`Dockerfile.smtpd`**, replaced by the multi-stage `smtpd` target.

## v1.11.2 (July 2026) — Expired-inbox race on the home page

### Fixed
- **Opening an inbox that expired after the home page listed it** no longer leads to a dead link.

## v1.11.1 (July 2026) — Webhook validation and stats

### Added
- **Delivery stats on the webhooks list.**

### Fixed
- **Webhook URL validation in the web app matches the API**, so valid URLs are no longer rejected.

## v1.11.0 (July 2026) — Webhooks as a table

### Changed
- **The webhooks page is a table** instead of a card grid.

## v1.10.3 (July 2026) — Footer position

### Fixed
- **The footer sits consistently** in the admin and regular layouts.

## v1.10.2 (July 2026) — DNS record guidance

### Changed
- **Domain DNS instructions use a "Host" label** with the full domain name and an `@` hint, as DNS providers do.

## v1.10.1 (July 2026) — Domain detail polish

### Fixed
- **The verify button is hidden once a domain is verified**, and the DNS name field is corrected.

## v1.10.0 (July 2026) — Teams as a table

### Changed
- **The teams list is a table** instead of a card grid.

## v1.9.0 (July 2026) — Domains as a table

### Changed
- **The domains list is a table** instead of a card grid.

## v1.8.0 (July 2026) — UX review pass

### Changed
- **Dashboard cards, a copy-first inbox layout, an animated address input and row-based lists.**

## v1.7.0 (July 2026) — Dashboard and analytics polish

### Changed
- **Consistency pass across the dashboard and analytics.**

### Security
- **Security fixes from the same review.**

## v1.6.0 (July 2026) — Analytics enhancement

### Added
- **Storage trends, team insights, webhook metrics and domain drill-down** on the analytics dashboard.

## v1.5.0 (July 2026) — UX enhancement batch

### Changed
- **Eleven UX improvements across the product.**

## v1.4.7 (July 2026) — Home page i18n

### Fixed
- **Home page layout on phones**, and the remaining home page strings are translatable.

## v1.4.6 (July 2026) — Non-admin layout fixes

### Fixed
- **Layout gaps, breadcrumbs and the dashboard redirect for non-admin users.**

## v1.4.5 (July 2026) — Address preview

### Added
- **Animated address preview, domain chip, keyboard shortcut and success feedback** when creating an inbox.

## v1.4.4 (July 2026) — QuickCreate layout

### Changed
- **Inbox creation uses an inline chips layout** and shows inbox times.

## v1.4.3 (July 2026) — Post-login redirect

### Fixed
- **Sign-in redirects to `/`** instead of `/dashboard` by default.

## v1.4.2 (July 2026) — Home filters

### Changed
- **The home page filter tabs are removed** and the customize panel is improved.

## v1.4.1 (July 2026) — CI fixes

### Fixed
- CI maintenance only.

## v1.4.0 (July 2026) — Inbox renewal policy

### Added
- **Admin-configurable inbox renewal policy.**

## v1.3.4 (July 2026) — Inbox card states

### Changed
- **Inbox cards show their state visually.**

## v1.3.3 (July 2026) — TTL validation

### Added
- **Inbox TTL is validated in the form** with inline errors.

## v1.3.2 (July 2026) — Landing grid heights

### Fixed
- **Landing page cards have equal heights.**

## v1.3.1 (July 2026) — Expired filter removal

### Removed
- **The always-empty "expired" filter on the home page**; expired inboxes are purged automatically.

## v1.3.0 (July 2026) — Bold pass, second half

### Changed
- **Visual refresh of the inbox, sign-in, profile, domain and team pages.**

## v1.2.9 (July 2026) — Bold pass, first half

### Changed
- **Visual refresh:** typography scale and stronger hierarchy.

## v1.2.8 (July 2026) — Interaction polish

### Changed
- **Interaction polish:** consistent transitions, press feedback, richer empty states, and lighter analytics and dashboard layouts.

## v1.2.7 (July 2026) — Teams review fixes and profile rebuild

### Security
- **Password changes are blocked when SSO is enforced.**

### Changed
- **The profile page is rebuilt**, and Settings gains Demo Mode and Object Storage sections.
- **Team audit entries use corrected severities.**

### Fixed
- **Settings warns before enabling `enforce_sso`**, and Connected Accounts shows only when SSO providers exist.
- **Profile fixes**, including sign-out after revoking all sessions.

## v1.2.6 (June 2026) — Setup wizard polish + SMTP timeout fix

### Fixed
- **The SMTP connection test no longer hangs** on port 587: 10-second timeout and proper STARTTLS.

### Changed
- **The unused branding `footer_text` field is removed**, and the setup review step is redesigned.

## v1.2.5 (June 2026) — Org deletion hardening + branding cleanup

### Added
- **Deleting an organization requires its name and your password** (`DELETE /orgs/:id` body).

### Fixed
- **SSO users can delete their organization**, verified by their active session.

### Changed
- **The unused `primary_color` branding field is removed** from the setup wizard.

## v1.2.4 (June 2026) — Platform administration without an organization

### Changed
- **System admins without an organization are no longer forced into onboarding**; Settings (Roles, SSO, System) and platform-level Audit work without an organization.

## v1.2.3 (June 2026) — Webhooks / API keys no-team empty state

### Changed
- **Webhooks and API keys show a "create your first team" empty state** when the organization has no team.

## v1.2.2 (June 2026) — Force onboarding; no more org dead-ends

### Fixed
- **Users with no organization are always sent to onboarding**, based on their real organization count; the "Skip setup" button is removed.

### Changed
- **Organization pages are hidden until you have one**, and show a "Create organization" empty state.

## v1.2.1 (June 2026) — Design refresh: edge surfaces

### Changed
- **The global error page and setup branding placeholder use the refreshed palette.**

## v1.2.0 (June 2026) — Design system refresh (Refined Workshop Bench)

### Changed
- **Design system refresh:** a cool-neutral palette, soft layered shadows, a deeper indigo accent and a larger headline size. The app stays light-only.

## v1.1.3 (June 2026) — Settings → System tab cohesion

### Changed
- **Settings → System uses consistent section headers**, a single service-health list and a simpler About card. Presentation only.

## v1.1.2 (June 2026) — CORS for custom-domain Docker deployments

### Fixed
- **Docker Compose passes CORS origins to the API**: `BB_CORS_ALLOWED_ORIGINS` defaults to `FRONTEND_URL`, and `CORS_ALLOWED_ORIGINS` accepts a comma-separated list.

## v1.1.1 (June 2026) — Honor BB_CONFIG_PATH on load

### Fixed
- **The API reads its configuration from `BB_CONFIG_PATH`**, so a custom path written by the installer is used on the next start instead of looping back into the installer.

## v1.1.0 (June 2026) — First-run web installer

### Added
- **First-run web installer.** With no database configured, the API starts a browser installer that collects and tests the database URL, Redis URL, JWT secret and optional encryption key, then writes `config.yaml` (mode 0600, path overridable with `BB_CONFIG_PATH`).

### Security
- **The installer is gated by a one-time token printed to the server logs** and never runs on an already-configured instance.

## v1.0.9 (June 2026) — Runtime storage editor with cross-process hot-reload

### Added
- **Object storage can be edited at runtime** (`GET`/`PUT /admin/config/storage`, `POST /admin/infra/test-storage`, Settings → System). Changes are verified before saving and applied live in both the API and smtpd. The bucket remains set by `BB_MINIO_BUCKET`.

### Fixed
- **Storage credentials saved during setup load at startup.**
- **The stored storage configuration is encrypted at rest.**

## v1.0.8 (June 2026) — Runtime mailer editor with hot-reload

### Added
- **Outbound SMTP can be edited at runtime** (`GET`/`PUT /admin/config/mailer`, Settings → System) and applies without a restart. The password is encrypted, never returned, and kept when left empty.

### Changed
- **`POST /admin/infra/test-smtp` tests the current mailer configuration.**

## v1.0.7 (June 2026) — Post-setup SMTP connection test

### Added
- **`POST /admin/infra/test-smtp`** (system admin) checks the configured mailer connection without sending an email, from Settings → System.

## v1.0.6 (June 2026) — Docker stack made runnable

### Fixed
- **`docker compose up` works on a clean checkout:** images no longer copy `config.yaml`, the API's development JWT secret is long enough, and a one-shot `migrate` service applies the schema before the API and smtpd start.

### Changed
- **`ENCRYPTION_KEY` is passed to the API and smtpd** under Docker (secrets were previously stored in plaintext).
- **`NEXT_PUBLIC_*` values are frontend build args**, so changing them needs a rebuild.
- **The API has a `/healthz` healthcheck**, and the frontend waits for it.

## v1.0.5 (June 2026) — Onboarding team step fix

### Fixed
- **The onboarding team step assigns its domain** instead of failing with `400`.

## v1.0.4 (June 2026) — Landing motion layer

### Changed
- **Landing page and `/try` motion**, CSS-only and disabled under `prefers-reduced-motion`.

## v1.0.3 (June 2026) — Env-only configuration defaults

### Fixed
- **Running without `config.yaml` uses the documented defaults**, and every `BB_*` override applies. Before, JWT lifetimes were zero (every request expired), inbox limits blocked creation, and password, lockout and rate-limit policies were off. JWT lifetimes now default to `15m`/`168h`.

## v1.0.2 (June 2026) — Env-only boot

### Fixed
- **The API starts from environment-only configuration**, with defaults for the database pool and worker intervals.
- **`make run-api` and `make run-smtp` load a local `.env`.**

## v1.0.1 (June 2026) — Landing polish

### Changed
- **Landing page refresh:** full-height hero, two primary actions and tighter copy.

## v1.0.0 (June 2026) — First stable release

### Added
- **Multi-organization, multi-team, multi-domain platform** with dynamic RBAC and per-assignment, domain and team settings.
- **SSO (OIDC/OAuth)** with domain-mapping provisioning, invite-only mode and bulk invites.
- **Auth method locks and admin-driven migration** between password and SSO.
- **Disposable inboxes** with TTLs, real-time delivery, attachments, webhooks and API keys.
- **Audit logging and analytics** that survive email deletion, including `GET /admin/audit` for platform events.
- **Inbox search and status filter** on the dashboard.

### Fixed
- **A transient DNS error no longer downgrades a verified domain.**
- **Platform-level audit events are stored** instead of dropped.

### Changed
- **Run migrations through `000044`.**

## v0.48.3 (May 2026)

### Fixed
- **Session limit enforcement is safe under concurrent sign-ins.**
- **Platform settings are validated:** inbox TTLs 0 to 365 days, `password_min_length` up to 128, `lockout_max_attempts` up to 100, `lockout_duration` up to 24h, `max_attachment_size_mb` 0 to 100, and upper bounds for quotas.

## v0.48.2 (May 2026)

### Security
- **SSO state is 256 bits**, and WebSocket origin validation drops an unsafe fallback.

### Fixed
- **The setup wizard validates the admin and invite email addresses** and the display name.

## v0.48.1 (May 2026)

### Security
- **The verify-email endpoint is rate limited.**
- **The SSO callback accepts every configured CORS origin.**

### Fixed
- **Auth lock, unlink and SSO-only errors return their messages**, profile updates return validation errors instead of `500`, and admin user updates validate the display name.

## v0.48.0 (May 2026)

### Security
- **Sign-in no longer leaks account existence through timing.**
- **SSO-only users must re-authenticate to delete their account.**
- **Auth method locks require the matching credential**, and unlinking SSO respects them.
- **Refresh token rotation keeps the SSO provider.**

### Added
- **`password_policy.bcrypt_cost` and `email_verification.ttl` settings.**

### Fixed
- **SSO domain-mapping provisioning is atomic**, and email domain checks are consistent.
- **Display names are required** (up to 200 characters), auth method migrations are audited, and the last sign-in time is recorded.

## v0.47.0 (May 2026)

### Added
- **SSO sign-in shows the session picker** when the session limit is reached, via `GET /auth/login/pending-sessions`.
- **Accurate browser, OS and device detection** in session lists.

## v0.46.0 (April 2026)

### Added
- **Session conflict resolution:** when sign-in hits the session limit, the API answers `409` with a pending token and the active sessions, and `POST /auth/login/resolve` completes the sign-in after the user chooses one to revoke.

### Fixed
- **Every session revocation path invalidates access tokens immediately.**

## v0.45.0 (April 2026)

### Added
- **Session limits:** `max_sessions_per_user` (1 to 100, default 5) with a per-user override (migration `000042`); the oldest sessions are revoked on sign-in, and revoked access tokens are rejected immediately.

### Fixed
- **All platform settings are restored from the database after a restart.**

## v0.24.x (April 2026)

### Added
- **Persistent notifications** (migrations `000027`–`000028`) delivered in real time.
- **Timezone and date-format preferences** (migration `000026`).
- **Domain bulk actions, sorting and health indicators**, and role-appropriate dashboards.

### Changed
- **Graceful shutdown and SMTP DATA timeout**, and single-organization enforcement.

## v0.21.x-v0.22.x (April 2026)

### Added
- **API key scope enforcement** and audit metadata for every action.
- **Analytics by top sender domain.**

### Changed
- **Neutral slate theme with orange accents.**

## v0.18.x-v0.20.x (April 2026)

### Added
- **Roles and permissions management** and expanded audit logging.
- **All-time inbox counter per domain** (migration `000025`).

### Fixed
- **A race in the setup wizard.**

## v0.9.8-v0.17.x (April 2026)

### Added
- **Dynamic RBAC with permission tables** (migration `000024`) and admin user management.
- **AES-256-GCM encryption for sensitive configuration.**

### Security
- **Fifteen hardening fixes** across SSO, SSRF, bcrypt and rate limiting.

## v0.1.0-v0.9.7 (Feb-Mar 2026)

### Added
- **Initial platform:** Go API with PostgreSQL and Redis, Next.js frontend, inbound SMTP server, domains with DNS verification, team-based RBAC, webhooks with retries, API keys and real-time inbox updates.
