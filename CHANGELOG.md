# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) loosely, and the project
uses [Semantic Versioning](https://semver.org/spec/v2.0.0.html): `feat:` work
takes a minor bump, `fix:` / `docs:` / `test:` a patch.

## Unreleased

### Changed

- **License changed to the Elastic License 2.0.** BurnerByte is now
  source-available: anyone may use, modify and self-host it, companies
  included, while offering it to third parties as a hosted or managed service
  needs the maintainer's written permission. A `NOTICE` file carries the
  copyright, package metadata, the OpenAPI document and the image labels say
  `Elastic-2.0`, and the images ship the license text. Earlier releases, up to
  and including 1.31.1, remain under Apache-2.0
  (`LICENSES/Apache-2.0.txt`).

## v1.31.1 (December 2026) — Team attachment settings that apply, platform settings that persist, fresh screenshots and cleaner docs

### Changed
- **Documentation describes the current release only.** README, UPGRADING, CONTRIBUTING, DESIGN, PRODUCT, the example configuration files and the OpenAPI descriptions no longer carry release history, and claims that no longer matched the code are corrected (the API runs eleven scheduled jobs and the file mover, not seven workers; toasts appear top right). UPGRADING keeps only the steps each release needs, and the storage provider setup it held is on the documentation site. The in-app storage help links open the storage page of the documentation instead of UPGRADING.md.
- **Example configuration corrected.** The SSO redirect URL in `config.example.yaml` and `.env.example` is `/api/v1/auth/sso/{provider}/callback`, the route the API serves (it read `/api/v1/auth/sso/callback`). `password_policy.bcrypt_cost` is shown as `12`, the built-in default; `.env.example` set `BB_PASSWORD_POLICY_BCRYPT_COST=10`, so a `.env` copied from it used a lower cost than the default. Check your `.env` if it was copied from an earlier example.

### Fixed
- **A team's attachment setting takes effect.** `settings.attachments_enabled` on a team (`PATCH /orgs/{orgId}/teams/{teamId}`, Teams → Settings) was validated and stored but never consulted, so mail kept its attachments whatever the team said. smtpd now resolves attachments most specific first: the domain assignment (this team on this domain), the team, the domain, the organization, then the platform default; `inherit` defers to the next level. Like the assignment-level setting, a team's `attachments_enabled` is controlled by the organization: changing it needs `org.domains.manage` and a team lead gets `403` (sending the current value is not a change). The team settings form shows it read-only to team leads, and the assignment's "inherit" now reads "Inherit from team". Migration 000074 removes a stored team `enabled`, which a team lead could have set while it had no effect and which would otherwise override a domain or organization that turned attachments off; a stored `disabled` is kept and now applies (see UPGRADING.md). The OpenAPI document lists the values the API accepts (`enabled`, `disabled`, `inherit`), not `true`/`false`.
- **The public demo switch survives a restart.** `demo_enabled` saved with `PUT /admin/platform` (Settings → System) was applied at once but never read back at startup, so after a restart the demo went back to `demo.enabled` from the config file or environment. The API now loads the stored platform settings with the same code the update applies them with, so every field comes back as saved, and a saved `demo_enabled` takes precedence over `DEMO_ENABLED` like the other platform settings over theirs. See UPGRADING.md.
- **`PUT /admin/platform` changes only the fields it is sent, and a maximum inbox TTL can be removed for good.** Every field is optional: an absent field keeps its value, `max_inbox_ttl` of `0`, `"0"`, `"0s"` or `""` removes the limit (and stays removed after a restart), and an invalid value answers `400` and changes nothing. Before, a quota or TTL left at `0` or `""` was kept only until the next restart, `password_min_length` below 6 was silently raised, and an unknown time zone or format was accepted. Settings → System sends only the fields you changed. See UPGRADING.md.
- **The screenshot script works with the settings navigation.** `web/scripts/capture-screenshots.mjs` clicked System and Roles tabs that 1.30 replaced with `/settings?section=…` pages, so it stopped at the settings shot. It now opens the sections by address, captures the storage section too, and finds a Playwright installed globally with `npm i -g playwright`, as CONTRIBUTING.md says to install it. The product screenshots are recaptured on 1.31.0.
- **The reconnecting banner uses the design's warning colours.** It was a hard-coded Tailwind amber; it now uses an opaque warning tint (`--warning-tint`), the warning foreground for its text and a spinner icon, so the state is not shown by colour alone.
- **Search matches in the email list use the design's highlight colour.** The `<mark>` tint was a hard-coded Tailwind amber; it is now the warning token's tint, with the text at about 14:1 contrast.

## v1.31.0 (December 2026) — Worker query time limits, batched cleanup and move starts, pgx 5.14 and the old SSO return paths removed

### Security
- **pgx 5.14.0**, the PostgreSQL driver of the API and smtpd, with fixes for three advisories: `sslmode=verify-ca` without a root certificate accepted a publicly trusted certificate for any host name (GHSA-w722-7wvf-5whx), the simple-protocol argument sanitizer could be led to read a string literal as SQL (GHSA-xj8m-whmx-jxhc), and an oversized `CopyFrom` field could inject rows (GHSA-6h54-xp68-7vc5). BurnerByte uses the extended protocol and no `CopyFrom`, so only a database URL with `sslmode=verify-ca` and no `sslrootcert` was exposed; such a connection now also checks the server's host name (see UPGRADING.md). puddle goes to 2.2.4 with it.

### Changed
- **Background workers have a query time limit by default.** `database.worker_statement_timeout` (`BB_DATABASE_WORKER_STATEMENT_TIMEOUT`) now defaults to `5m` instead of `0` (no limit); `0` still turns the limit off. Every statement the API's background workers run was measured on PostgreSQL 16 against a database of 600,000 emails, 300,000 to 400,000 attachments, 400,000 audit entries, 300,000 webhook delivery logs and as many completed outbox events, 290,000 activity buckets and 200,000 sessions. Once the two statements that grew with the backlog were split into batches (below), none took longer than 0.72 seconds, so five minutes leaves a margin of several hundred times and stops only a statement that is stuck. See UPGRADING.md.
- **Breaking: the SSO re-verification return paths `/settings` and `/settings/storage` are removed**, as announced in 1.30.1. `return_to` on `POST /auth/sso/{provider}/reauth` must be exactly `/profile/delete`, `/settings?section=general`, `/settings?section=storage` or `/settings?section=files`; the 1.30.0 values are now refused with `400` like any other unlisted page, and the server no longer rewrites them. The web app has sent only the section form since 1.30.1. A re-verification a 1.30.0 server recorded with one of the old values and this release completes returns to the default, `/profile/delete`. `/settings/storage` remains a web page that forwards old links to the storage section. See UPGRADING.md.

### Fixed
- **A background job stopped by its time limit is reported as such and resumes.** A worker statement cancelled by `database.worker_statement_timeout` is logged at warning level with the job's name (`worker run stopped: a query ran out of time`, and the cancelled statement's own `database: query cancelled` line now carries `job`), not as an error, and the job carries on at its next run: its transaction is rolled back, so no row lock, lease or transaction-scoped advisory lock outlives it. The storage mover, the storage deletion drain and the admin stats broadcast report such a timeout the same way.
- **The expired-email cleanup deletes in batches.** It removed every expired email in one statement, about 1.8 seconds per 100,000 emails with attachments (7.3 seconds for 400,000 emails and 200,000 attachments) and growing with the backlog, all of it lost when the statement was cancelled. It now deletes 1,000 emails a statement, skipping rows another transaction holds, and keeps what it committed; on the same backlog the slowest statement took 0.7 seconds.
- **Starting a storage move resolves its files in batches.** The files a move selects were inserted as its items in one statement, 4.6 seconds for 300,000 files and growing with the selection, so a large enough move could never start within a time limit and would be retried forever. They are now added 20,000 a statement, in creation order, within the same transaction (at most 0.72 seconds a statement on 400,000 files); the catch-up pass that adds files arriving during a move works the same way.
- **The cleanup job no longer hides its errors.** A failure to delete expired sessions or password reset tokens was ignored, and the other steps' failures were only logged; each step still runs when another fails, and the job now reports their errors together. The admin stats broadcast reports a failed query instead of discarding it.

## v1.30.1 (December 2026) — Ingest throughput back, query time limits, server-side user search and safer file moves

### Fixed
- **smtpd is back to 1.29's ingest throughput.** 1.30.0 stored each received email in a transaction (BEGIN, the insert, COMMIT) and then wrote its `email.received` audit entry as an outbox effect in a transaction of its own, which cost about a fifth of the throughput on small messages. The email, its attachments, its outbox row and its audit entry are now one autocommit statement, still committed durably before the `250` reply, and the existence check, the inbox and its domain assignment are read in one query instead of three. The audit entry is written exactly once, by the statement that stores the email; outbox rows written by 1.30.0 that still name the audit effect are completed without writing it twice. On the ingest benchmark (4 workers, recipients a second) a one-line message went from 968 on 1.30.0 to 1,270 (1.29.0: 1,267) and a typical message from 419 to 478 (1.29.0: 447); see UPGRADING.md.
- **No query can hold a connection indefinitely.** Statements of API requests and smtpd are cancelled after `database.statement_timeout` (30s), and the request answers `503` with code `query_timeout` and a `Retry-After` header instead of a `500`; the cancelled statement is logged at warning level. The API's background workers use `database.worker_statement_timeout` (no limit by default).
- **Reports cannot starve sign-ins and mail of connections.** Analytics ranges and their CSV export, the audit logs and their export, admin system stats, Stored files and its totals, and storage usage run on a pool of their own (`database.reports_max_conns`, 5), each within `database.reports_statement_timeout` (60s) for all of its database work, waiting for a connection included.
- **Admin system stats are read in one statement** from one snapshot instead of twelve queries, without the fallbacks that counted every stored email or summed every email's size when a counter query failed; such an error is now reported.
- **`rate_limit.storage_test` is documented as it works**: per minute per client IP, covering storage connection tests and starting a move. `config.example.yaml`, `.env.example` and UPGRADING.md said per user.
- **A storage move keeps to its concurrency and bandwidth limit.** A worker could claim every waiting file of a job in one go instead of only as many as the job's concurrency leaves free, so it copied them all at once, faster than the bandwidth limit allowed, and files it had claimed but not started were counted as an extra attempt if it stopped. It now claims files with a separate, limited selection and then exactly those.
- **The end of a storage move is always reported.** When the worker stopped (a restart or a deploy) right after finishing a move, the "move finished" audit entry and the email to the platform owner could be lost; they are now sent even while the worker shuts down.
- **Background cleanups and the storage deletion queue keep to their batch size.** The batched deletes of the retention purges and the expired session, invite, API key, password reset and email verification cleanups, and each claim of the storage deletion queue, picked their rows in a sub-select whose limit PostgreSQL does not guarantee, so one statement could delete a whole backlog at once or one drainer lease the whole queue. The rows are now picked once, in a materialized step, and then exactly those are deleted or leased.
- **The API keys page no longer jumps when it finishes loading.** It had two different placeholders: the one shown while the route and the permissions load kept room for the select-all bar above the keys, the one shown while the list loads did not, and the bar itself appeared only when a key could be revoked. Depending on which one was on screen, the key list or the empty state moved by the bar and its gap (62 px). There is now one placeholder (the bar and three keys), the bar is there whenever the page lists keys (select-all turned off when none can be revoked; a "view only" line for someone who may not manage keys), and the empty state starts where the placeholder did and keeps its room, so nothing below it moves either. The summary under the title keeps two lines on phones, as its placeholder does, whatever the team's name.
- **The same on the other pages with a loading placeholder.** Domains hid its search and filters when there were no domains, so the empty state took their place; they now stay. The Domains and Teams summaries showed their "nothing yet" text while loading and then the count, which wrapped differently on a phone and moved everything under the header; they show a placeholder line until the count is known, and a short "No domains yet" / "No teams yet". Webhooks and the audit log keep two summary lines on phones like their placeholders, the inbox list placeholder has the filters' real heights (the selects and the status group were 2 to 4 px short), and every empty state (API keys, webhooks, domains, teams, audit log, inboxes) keeps at least the room of the list placeholder it replaces. A Playwright check records every frame from the placeholder to the loaded page and the browser's layout-shift entries, on a wide screen and a phone, with empty, short and longer-than-a-page lists.
- **An SSO re-verification returns to one style of settings address.** The settings pages that ask for a fresh sign-in now come back to `/settings?section=general` (deleting the organization), `/settings?section=storage` and `/settings?section=files`, the form the settings page uses, instead of `/settings`, the `/settings/storage` redirect page and `/settings?section=files`. `return_to` on `POST /auth/sso/{provider}/reauth` must be exactly one of those values or `/profile/delete` (anything else, including other sections, extra query parameters, other hosts or encodings, is 400, and the callback only redirects to a listed page). `/settings` and `/settings/storage` are deprecated: still accepted for this release, so a re-verification started from a 1.30.0 page (an open tab, or a sign-in a 1.30.0 server recorded and this one completes) comes back to the right section, and rewritten to `/settings?section=general` and `/settings?section=storage`; they will be removed in 1.31.0. `/settings/storage` keeps forwarding old links to the storage section.
- **Searching Settings → Users & Members finds every match, not only those on the page on screen.** The search and the filters (members, no org, unverified) narrowed the 50 users already loaded, so an account on another page was never found (and the counts above the table counted that page). They now run on the server: `GET /admin/users` takes optional `search` (part of the address or name, case-insensitive, or a whole user id; at most 200 characters), `filter` (`members`, `non_members`, `unverified`, `system_admins`) and `org_id` parameters, returns each user's membership in that organization and the size of each filter as `counts`, and `total`/`total_pages` count the matches; `GET /orgs/{orgId}/members` takes the same `search`, under the same permission as the list. The table searches as you type (after a short pause), starts each new search on its first page, keeps the previous rows dimmed while the next ones load, and says "No matching users" when nothing matches. Migration `000073` adds a trigram index on users' addresses and names for it, built without blocking writes. Role changes from the table now also refresh the platform list, which carries the roles.
- **The API key and webhook counts cover the whole list.** "N keys · M active" and "N webhooks · M active, K failing…" counted the page shown (20), not the team's keys or webhooks. The list endpoints now also return a `summary` of the whole list, which the headers show.
- **Searching teams and team members matches what you typed.** The `search` of `GET /orgs/{orgId}/teams` and `GET /orgs/{orgId}/teams/{teamId}/members` treated `%`, `_` and `\` as wildcards, so `50%` or `a_b` matched other names too, and took text of any length. They now match those characters literally, ignore surrounding spaces and refuse a search longer than 200 characters with `400`, like the user and member lists.

### Changed
- **Dependencies updated:** lucide-react 1.x (icons are imported by their 1.x names and look as before; the landing page's GitHub mark, which Lucide no longer ships, is now drawn by the app), TypeScript 6.0 in the web app and the E2E suite, fast-check 5.0 (the property tests await their assertions, and lint rejects an unawaited one), React 19.3, TanStack Query 5.108, Radix UI 1.9, Tailwind CSS 4.3, Recharts 3.11 and the rest of the web app's minor and patch updates, the Azure SDK for Go (azcore 1.24.1, azblob 1.8.4, with pierrec/lz4 4.2.0 replacing a retracted release it pulled in), and golangci-lint-action 10.0 in CI, still running golangci-lint 2.16.0. @hookform/resolvers, react-hook-form and zod were removed from the web app as unused (no form validated through them), along with the unused shadcn form component.
- **Deprecated:** the SSO re-verification return paths `/settings` and `/settings/storage` (`return_to` on `POST /auth/sso/{provider}/reauth`). They are still accepted and rewritten to `/settings?section=general` and `/settings?section=storage` in 1.30.x and will be removed in 1.31.0.

### Added
- `database.statement_timeout`, `database.worker_statement_timeout`, `database.reports_max_conns` and `database.reports_statement_timeout` (`BB_DATABASE_*`), and the `503` `query_timeout` response (`QueryTimeoutError`) in the OpenAPI document.
- `search`, `filter` and `org_id` on `GET /admin/users`, with per-filter `counts` and each user's membership in the response; `search` on `GET /orgs/{orgId}/members`; a `summary` of the whole list on the API key and webhook list endpoints. Migration `000073` adds a trigram index on users' addresses and names, built `CONCURRENTLY`.

## v1.30.0 (December 2026) — Storage providers (S3, R2, Azure, GCS), a platform owner, moving stored files and an event outbox

### Security
- **Only the platform owner changes storage.** Until now any system admin could repoint attachment storage. A new single platform owner (the account that completed setup; on existing installs the setup account, or the oldest system admin if that is not set, recorded by migration `000065`) is now the only account that can add, edit, test, activate or remove storage providers, move stored files, or transfer the role; other system admins can read storage status and browse stored files. The database keeps exactly one owner, always a system admin, safe under concurrent transfers; the owner cannot be demoted or deleted until the role is handed on.
- **Storage changes re-verify, confirm, audit and alert.** Every storage change asks for the owner's password again (or a fresh sign-in with their identity provider, which returns to the page it started on), with the same failure limit as other sensitive actions. Activating and removing a provider and starting a move need the provider's name typed back, pausing, resuming, cancelling or retrying a move and deleting the old copies it kept need the action's word, and a transfer the new owner's email. Each change is audited at critical or warning severity and emailed to the owner; a transfer emails both owners. API keys cannot call these endpoints.
- **Storage provider endpoints are checked for SSRF** when saved and on every connection, including Azure connection strings: loopback, link-local (the cloud metadata service) and multicast are always refused, private ranges unless listed in `security.storage_allowed_cidrs`. A `minio` provider at exactly the MinIO host and port the deployment configures (the bundled MinIO, or another bucket on it) is the deployment's own storage and stays trusted, also after the owner saves the bootstrap provider through the API; any other internal host, including another port of that host, is still refused.
- **Storage credentials are never returned or logged.** The API reports only which secret fields are set; secrets are encrypted with `encryption.key`, and saving one without a key is refused. Errors from a provider are scrubbed of the submitted secrets before they are shown.

### Added
- **Storage providers: AWS S3, Cloudflare R2, Azure Blob Storage, Google Cloud Storage and local disk, besides MinIO.** S3 with access keys or the default credential chain (environment, shared files, EC2/ECS/EKS roles); R2 with an account ID and an R2 API token; Azure with an account key, SAS token, connection string or DefaultAzureCredential (managed identity, workload identity); GCS with a service-account key or Application Default Credentials (workload identity). See UPGRADING.md for each kind's least-privilege permissions.
- **Several providers at once.** Every attachment records the provider it was written to and is read, downloaded and deleted there; one provider is active and takes new attachments, from the API and from smtpd. Activating another provider leaves old attachments readable where they are. A provider is not removed while it is active, holds files, has files waiting to be deleted, is the target of a running move or holds old copies a move kept (the refusal gives the counts).
- **Signed download links on every provider that can sign them** (MinIO, S3, R2, Azure with an account key or user delegation, GCS with a service-account key or IAM signing), with the file name in the link; others are served through the API. `storage.signed_links: false` serves every download through the API.
- **Settings → Storage.** The platform owner sees every provider with its file count, size, files waiting to be deleted and last test, and adds or edits any kind with each of its sign-in methods (S3 access keys or the default chain with an optional session token; R2; Azure account key, SAS, connection string or managed identity; a GCS service-account key pasted or uploaded and read in the browser, or ADC; MinIO; local disk). Fields are checked as the server checks them, a connection test shows each step, and saving needs a passing test of exactly the settings being saved; secrets are never shown, and a blank secret keeps the stored one. Activate and Remove explain what happens, link to Stored files for moving files, and need the name typed back; Remove says why a provider in use cannot go, with its counts. The owner hands the role to a system admin picked from a list, with their email typed back. Other system admins see the page read-only, with the owner named, and user management labels the owner and disables deleting or demoting them, saying why.
- **Settings → Stored files: every stored file, and moving files between providers.** A paged list (keyset, 50 a page) of every attachment with its organization, inbox, email, size, age and provider, filtered by organization, type, provider, age and file name, sorted by date or size, with totals (count and bytes, also per provider). The owner selects rows, a page or every file matching the filters and moves them to another provider whose connection test passed, choosing to delete the old copies once moved (after a safety window), after 1 to 365 days, or to keep them; with how many files at once and an optional bandwidth limit; and optionally including files that arrive while it runs, or making the target the active provider. A panel shows the running move live (files, bytes, rate, time left) with pause, resume, cancel, retry failed and a failure report, and a history lists past moves. "New files only" makes another provider active without moving anything: the same switch as Activate in Settings → Storage, tested, audited and emailed the same way.
- **A resumable mover.** Moves are stored as jobs (`storage_migration_jobs`) with one row per file (`storage_migration_items`: state, attempts, last error, SHA-256). Each API process claims files with `SKIP LOCKED` under a lease, streams each one to the target, reads it back and checks its size and SHA-256, then switches the file over in a transaction that skips it if it was deleted or changed meanwhile, so downloads keep working before, during and after. Failures are retried with backoff (5 attempts); a restart or a crash resumes where it stopped; cancelling stops new copies and leaves moved files moved. Old copies are deleted through the deletion queue on their own provider. `storage.move_concurrency` (default 4) and `storage.move_source_safety_window` (default 20 minutes, never less than the signed-link lifetime plus a minute) tune it.
- **The setup wizard chooses where attachments are stored**: the bundled MinIO (or local directory) is preselected, and any other provider must pass a connection test before the wizard goes on; the wizard explains that its account becomes the platform owner. Through the API, `GET /setup/storage/kinds` lists the kinds, and `/setup/test-storage` and the `storage` step of `/setup/complete` take a provider kind, settings and secret, test it for real and save it as active in the setup transaction. The 1.29 body still works.
- **Storage admin API** under `/admin/storage/`: list, get, create, update (a secret left out keeps the stored one), test unsaved settings (with `provider_id`, a saved provider's stored secret fills the fields left empty) or saved ones (rate-limited, `rate_limit.storage_test`), activate, remove, usage per provider, provider kinds, the platform owner, `owner/candidates` (the system admins the role can go to) and `owner/transfer`. A provider is saved only after a real connection test (bucket check, then put, get, list and delete of a probe object) passes.
- **Stored files API:** `GET /admin/storage/files` (filters, `sort`, `cursor`, `limit`), `/files/totals`, `/files/orgs`, `/files/inboxes`; `GET`/`POST /admin/storage/migrations` (`mode` `move` or `new_files_only`); `GET /admin/storage/migrations/{id}` (progress, with an `ETag` answered by `304` when unchanged); `GET /admin/storage/migrations/{id}/items?state=failed` (the failure report); `POST /admin/storage/migrations/{id}/{pause|resume|cancel|retry|release-sources}`.
- **Webhook event ids.** Every delivery carries `X-BurnerByte-Event-ID` and an `id` in the body, the same on every retry and redelivery of the event, with a byte-identical body, so receivers can de-duplicate. `X-BurnerByte-Delivery-ID` is `<event id>:<webhook id>`. Documented in the README and the OpenAPI document (`WebhookEventPayload`).
- **Settings → Event delivery.** Events whose effects keep failing for `workers.outbox_max_age` are dead-lettered. System administrators see the pending, overdue and dead counts there, in `GET /admin/health` (`event_outbox`) and in `GET /admin/outbox`, list dead-lettered events (`GET /admin/outbox/dead`), and retry or discard them (`POST /admin/outbox/{id}/retry`, `DELETE /admin/outbox/{id}`, audited as `admin.outbox_event_retried` / `admin.outbox_event_discarded`).
- **Outbox settings:** `workers.outbox_interval` (5s), `workers.outbox_batch_size` (100), `workers.outbox_max_age` (24h) and `workers.outbox_retention` (168h; completed events are deleted by the retention worker).
- **Tests:** provider contract tests against MinIO built from `deploy/minio`, R2-style configuration, Azurite and fake-gcs-server in a new CI job, plus real-cloud runs gated on `BB_REALCLOUD_*` credentials; moves between real providers in both directions with crash recovery; and an ingest benchmark, `go test -run '^$' -bench Ingest ./internal/smtp`, that measures smtpd's storing throughput against real PostgreSQL and Redis.

### Changed
- **Settings navigation:** the platform sections are Roles, SSO, Storage, Stored files, Event delivery and System. Event delivery has its own section (`?section=events`) instead of a card under System; System → Object Storage is a read-only summary of the active provider with a link to Storage.
- **The `minio:` configuration and `BB_MINIO_*` configure the bootstrap provider** ("Bundled storage"), as before, until the owner saves its settings through the API; the database copy wins from then on. Whether it is MinIO or the local directory is fixed the first time 1.30 starts. See UPGRADING.md for the order of precedence.
- **`PUT /admin/config/storage` is retired** (410, pointing at `/admin/storage/providers`); `GET /admin/config/storage` and `POST /admin/infra/test-storage` remain as a read-only summary and check of the active provider.
- **The deletion queue and orphan sweep work per provider**: queued deletions are keyed by provider and key and deleted in batches on their own provider, and the sweep pages through every provider in turn, leaving copies a move has in flight or kept alone. Account, organization and inbox deletion and retention remove each file from its own provider.
- **Account deletion lists the platform owner role as a blocker**, and demoting the owner answers 409 `platform_owner`.
- **smtpd stores a received email's notification and analytics counts itself**, in the email's own INSERT with its attachment rows and its outbox event, and the API forwards its live event without recording it again. The API and smtpd must be upgraded together (see Notes).
- The inbox page and the notification center announce a repeated `email.received` live event once.

### Fixed
- **Events lost when smtpd crashed right after storing an email.** A received email's webhooks, audit entry and live update ran after the email was committed, so a crash, a restart or a Redis outage in between lost them for good. They are now written to a transactional outbox (`event_outbox`, migration `000068`) in the same statement as the email, performed right after the commit, and repeated by a worker in every smtpd replica until each has succeeded: webhooks and live updates at least once, the audit entry exactly once. Crash tests cover a crash after the commit, between two effects and before an event is marked done, and Redis being down at publish time.
- **Received emails counted once per API replica.** Every API replica stored its own notification and analytics counts for each received email, so with two replicas the counters doubled, and an event lost on Redis pub/sub was never counted. smtpd now writes them with the email, exactly once; concurrent mail for one organization no longer queues on its counter rows, which are updated moments later from an append-only `email_count_deltas` table.
- **Webhook retries missing from the delivery log.** A unique index on the delivery log's idempotency key made every attempt after the first fail to log. Migration `000068` drops it; each attempt is logged again.
- **General settings no longer save an edit while asking whether to discard it.** The form's two-second autosave kept running while "Discard unsaved changes?" was open, so an answer that took longer saved the edit and "Discard changes" discarded nothing. Autosave now waits for the answer.

### Notes
- Run migrations `000064` to `000072`; none rewrites `attachments` or `emails`. `000064`–`000067` add the providers, the platform owner and the attachments' provider column, foreign key and index; `000068` the event outbox and the count-delta table; `000069`–`000072` the move tables and three indexes on `attachments` built concurrently. On 200,000 attachment rows each took between 0.06 and 1.4 seconds and blocked reads and writes for no more than a few milliseconds; `000068` only creates two tables and drops an index (timings in UPGRADING.md). Run the upgrade when no long transaction is using `attachments`.
- `000065` picks the platform owner on existing installs and prints which account it chose; check it with `GET /api/v1/admin/storage/owner`.
- Upgrade the API and smtpd together: a 1.29 API next to a 1.30 smtpd stores a second notification for every received email and counts it twice.
- Nothing changes for existing storage: it becomes the active provider **Bundled storage** and every attachment is recorded on it. Other providers are added in Settings → Storage; files are moved in Settings → Stored files.
- Webhook receivers may now see an event more than once (at least once delivery): de-duplicate on `X-BurnerByte-Event-ID`.
- New optional settings: `security.storage_allowed_cidrs`, `rate_limit.storage_test`, `storage.signed_links`, `storage.move_concurrency`, `storage.move_source_safety_window` and the `workers.outbox_*` settings above.

## v1.29.0 (December 2026) — Search, bulk actions, analytics ranges, end-to-end tests and installs that start again

### Security
- **Bundled MinIO: CVE-2025-62506 fixed.** The stack ran MinIO RELEASE.2025-09-07T16-13-09Z, in which a service account's or STS session's inline policy was not checked properly, so a restricted credential could be granted more than its policy allowed. MinIO now builds from upstream commit `7aac2a2c` (2026-02-12; its last code change is from 2025-10-23), which includes the fix (`c1a49490`). BurnerByte's own app user has no service accounts or sessions, but anyone who created some on the bundled server was exposed.
- **Bundled MinIO and mc: vulnerable Go libraries replaced.** MinIO is no longer maintained upstream, and its last commits pin libraries with known HIGH and CRITICAL advisories. The image is now built against a patched dependency set (`deploy/minio/*.go.mod`/`*.go.sum`), each module raised to the lowest version that fixes all of its advisories, so the image scan reports none:
  - `google.golang.org/grpc` 1.72.0 (mc 1.74.2) → 1.83.2: CVE-2026-33186, CVE-2026-84304, CVE-2026-84445, GHSA-hrxh-6v49-42gf
  - `golang.org/x/net` 0.39.0 (mc 0.46.0) → 0.64.0: CVE-2026-25681, CVE-2026-27136, CVE-2026-33814, CVE-2026-39821, CVE-2026-46600, CVE-2026-78661, CVE-2026-78669, CVE-2026-97044
  - `golang.org/x/crypto` 0.37.0 (mc 0.43.0) → 0.60.0: CVE-2025-47913, CVE-2026-39828, CVE-2026-39829, CVE-2026-39830, CVE-2026-39831, CVE-2026-39832, CVE-2026-39835, CVE-2026-42508, CVE-2026-46595, CVE-2026-46597, CVE-2026-56854
  - `golang.org/x/text` 0.24.0 (mc 0.30.0) → 0.44.0: CVE-2026-56851, CVE-2026-56852
  - `github.com/klauspost/compress` 1.18.0 → 1.20.2: CVE-2026-63209, CVE-2026-116591
  - `github.com/prometheus/prometheus` 0.303.0 → 0.311.3: CVE-2026-42151, CVE-2026-42154
  - `github.com/rabbitmq/amqp091-go` 1.10.0 → 1.13.0: CVE-2026-77403, CVE-2026-77404, CVE-2026-77405, CVE-2026-77406, CVE-2026-77407, CVE-2026-77408, CVE-2026-77410, CVE-2026-77411, CVE-2026-77412, CVE-2026-79921
  - `github.com/apache/thrift` 0.21.0 → 0.24.0: CVE-2026-41602, CVE-2026-43871, CVE-2026-48586
  - `github.com/go-jose/go-jose/v4` 4.1.0 → 4.1.6: CVE-2026-34986, CVE-2026-116587
  - `go.opentelemetry.io/otel/sdk` 1.35.0 → 1.44.0: CVE-2026-24051, CVE-2026-39883
  - `github.com/buger/jsonparser` 1.1.1 → 1.1.2: CVE-2026-32285
  - `github.com/go-openapi/swag/yamlutils` → 0.27.1: CVE-2026-85280 (pulled in by the newer go-openapi modules)

  Where a bumped module requires a newer version of another, the newer one is used (`x/crypto` 0.60.0 and `x/text` 0.44.0 for `x/net` 0.64.0, `otel/sdk` 1.44.0 for grpc 1.83.2).

### Added
- **Search and filters inside an inbox.** `GET /inboxes/{id}/emails` takes `q` (sender address, display name, subject and body; any substring, case-insensitive, any script, up to 200 characters, `%`, `_` and `\` taken literally), `read` (`true` for read emails only, `false` for unread only), `has_attachments`, `received_from` / `received_before` (RFC 3339, end exclusive) and `sort` (`newest` or `oldest`). Results are paginated on the server with the total for the filter. Summaries now include `from_name`, the sender's display name.
- **The inbox page searches and filters as you type.** A debounced search box, Unread / Read and Attachments chips, a date range picker, a newest / oldest toggle and Clear filters, all kept in the URL so a filtered view survives a reload and can be shared. Matches are highlighted in the sender, subject and snippet; a filtered list that comes back empty says so and offers to clear the filters. New mail that matches appears at once; mail hidden by the filters is announced with a Show all action.
- **An inbox list at `/inboxes`.** Search by address or domain, filter by status (active, expiring soon, which is within 10 minutes of expiry, expired), domain, team and unread mail, and sort by creation, expiry or latest mail. `GET /inboxes` takes the matching `search`, `status` (`active`, `expiring`, `expired`, `all`), `domain_id`, `team_id`, `has_unread` and `sort` parameters (`created_desc`, `created_asc`, `expires_asc`, `expires_desc`, `last_email_desc`, `last_email_asc`), and returns `last_email_at` for each inbox.
- **Bulk actions on emails, inboxes and domains.** `POST /emails/bulk` marks up to 100 emails read or unread or deletes them; `POST /inboxes/bulk` deletes up to 100 inboxes, renews them (by `duration`, or by the organization's renewal policy when it is left out) or marks all their mail read; `POST /orgs/{orgId}/domains/bulk-assign` and `.../bulk-unassign` assign up to 50 domains to a team with an access level, or remove them (with `force` to expire the team's active inboxes on them). Every item is checked with the same permissions as the single-item endpoint and reported on its own as `ok`, `forbidden`, `not_found` or `failed` with a reason, so one refused item does not stop the rest; ids you may not see are reported as `not_found`. Each change is audited as its single-item action would be, with `"bulk": true` in the metadata (`email.deleted`, `inbox.deleted`, `inbox.extended`, `email.all_read`, `domain.assigned`, `domain.unassigned`), and marking emails read or unread records one new `email.bulk_marked` entry per inbox. API keys may call `/emails/bulk` and `/inboxes/bulk` with the `team.emails.manage` scope (marking emails, marking inboxes read) or `team.inboxes.manage` (deleting and renewing inboxes); the domain endpoints are for signed-in users.
- **Selecting several rows in the web app.** Email lists, the inbox list, the home page and the Domains page have a checkbox per row, a select-all checkbox for the page and Shift-click range selection, with a sticky action bar showing the count. Deleting and renewing ask for confirmation with the count; while an action runs the bar shows its progress, and the result is one summary ("13 inboxes renewed, 2 failed") with a Details list of anything that was not processed and why. The Domains page can now assign or unassign selected domains to a team.
- **Analytics over a date range, compared with the period before.** Pick 24 hours, 7, 30 or 90 days, 12 months, or a custom range on a two-month calendar (up to 366 days, inside the retention window). KPI tiles show the change as a percentage ("New" when the previous period had none), coloured by whether a rise is good for that metric, and each chart overlays the previous period as a dashed line with both values in the tooltip. Buckets are hourly, daily, weekly or monthly, chosen by the server from the range length, and fall on the user's time zone. The range lives in the URL, so a view can be bookmarked or shared.
- **`GET /orgs/{orgId}/analytics/range` and `GET /orgs/{orgId}/teams/{teamId}/analytics/range`** take `range` (`24h`, `7d`, `30d`, `90d`, `12m`, `custom`), `from` and `to` (local dates, both included, for `custom`) and `tz` (an IANA zone), and return the totals, the series and the peak hours of the range next to the previous period. A `/export` variant of each returns the series as CSV, one row per bucket beside the matching previous bucket. They need the same analytics permission as the existing views.
- **15-minute activity rollups per organization and team** (`org_activity_buckets`, `team_activity_buckets`, migration `000063`), kept up to date as emails arrive, inboxes are created and storage changes, and backfilled from the existing rollups. They are pruned after `BB_WORKERS_ANALYTICS_ACTIVITY_RETENTION` (default `17544h`, two years; `0` keeps them forever). Reading them, the 12-month view of an org with 180,000 emails takes about 20 ms, against about 190 ms for the same figures from the emails table.
- **A real 404 page.** Unknown addresses are served with HTTP 404 to signed-in and signed-out visitors alike, with a way home (the dashboard, your inboxes or the home page, depending on who is looking), a way back, and the command palette.
- **Not-found states for missing records.** An inbox, email or domain that does not exist, was deleted or belongs to someone else gets an in-page state saying which, with a link to its list, in place of a toast and a redirect; other errors offer a retry.
- **Loading skeletons on every main page** (dashboard, inbox list, an inbox, an email, domains, teams, analytics, audit log, webhooks, API keys, settings, admin), laid out like the page they stand in for on desktop and phone, and announced to screen readers. On the API keys and webhooks placeholders the header actions are as tall as the team select and button they stand in for, the API keys one keeps room for the select-all bar, and on phones for the key summary wrapping to a second line, so the list does not move when the page arrives.
- The demo seed writes 13 months of analytics history.
- **Settings sections have their own URLs.** The settings page shows one section at a time, chosen from a section list on the left on large screens and a "Section" select on smaller ones, and the choice is kept in the URL as `?section=general|users|roles|sso|system`. A reload keeps the section, links can point straight at one (`/settings#sso` works too), and the browser's back and forward buttons step through the sections visited. Sections are shown or hidden by the same permissions as before; a link to a section the viewer may not use opens the first one they may. The settings loading placeholder shows the same section list (or select), with as many rows as the viewer will get, so nothing moves when the page arrives.
- **Unsaved changes are no longer lost by navigating away.** When a settings form has edits (organization settings, platform settings, SMTP, object storage, an SSO provider or its domain mapping, a role being created or edited, a user's details, an invitation or a bulk invitation), switching section, going back or forward, following a link elsewhere in the app, reloading or closing the tab first asks whether to discard them. "Keep editing" leaves everything as it was, including the URL.
- **A browser end-to-end suite** (`e2e/`, Playwright). It drives the whole product as shipped, with nothing mocked: the Go API and smtpd, a production web build, Postgres, Redis, MinIO and a mail sink. Covered: the setup wizard, registration with email verification, sign-in and sign-out, lockout, a session revoked from another device, teams with an invitation accepted in a second browser, role changes and the last-lead refusal, domains, real SMTP mail (HTML, inline CSS, an attachment, Arabic) arriving live and rendered sandboxed, Arabic search, filters and bulk actions with a partial failure, the inbox list, analytics ranges and CSV export, API keys and their revocation, signed webhook deliveries through a secret rotation, the 404 page, the command palette, settings URLs, a phone layout, and axe-core accessibility checks on every main page that fail on serious or critical issues. `make e2e` (or `pnpm e2e` in `e2e/`) builds a throwaway stack from the checkout, runs it and removes it; CI runs it as the `E2E` job.
- **`security.webhook_allowed_cidrs` (`BB_SECURITY_WEBHOOK_ALLOWED_CIDRS`)** lists private or internal ranges that webhooks may be delivered to, for receivers on your own network. It is empty by default, so webhooks still reach public addresses only. Loopback, link-local (cloud metadata), unspecified, multicast and broadcast addresses, and the IPv6 forms that embed an IPv4 address, stay refused whatever it says. The list is checked when a webhook is saved and again on every connection.

### Changed
- **MinIO is built from upstream source.** `docker-compose.yml` builds `burnerbyte-minio:2026-02-12-7aac2a2c.1` from `deploy/minio/Dockerfile` instead of pulling `quay.io/minio/minio`: the last commits of `minio/minio` (`7aac2a2c`, 2026-02-12) and `minio/mc` (`77f82e18`, 2025-11-06), fetched as Go modules and built against the patched dependency set (see Security), with every module verified against the Go checksum database and the result required to match the committed `go.sum`. It runs on the digest-pinned Alpine the app uses and is laid out like the official image (binaries, entrypoint, command, `/data` volume, environment, root user). The on-disk format is unchanged, so existing data volumes are used as they are, and going back to the 2025-09-07 release still reads them. The first `docker compose up` compiles it (a few minutes, once). CI builds it, boots the stack as shipped and checks every service is healthy, and scans the image with Trivy like the others.
- **The web app is light-only, with no theme layer.** `next-themes` is removed: it only ever forced the light theme. Two dark styles had still followed the operating system's colour scheme, the switch thumb and the offline page, so on a dark OS they rendered differently from the rest of the app; they are now always light. Nothing changes on a light OS.
- **The web app is English-only, with no translation layer.** `next-intl` is removed and each string is written in the component that shows it, word for word as before. Pages no longer embed the message catalog, so the initial HTML of `/` is about a third smaller (24.7 KB to 16.1 KB) and the JavaScript it loads is about 13 KB smaller gzipped.
- **Email search uses trigram matching** (migration `000062`). The English full-text vector stemmed words and dropped stop words, so it could not find part of a word, a code fragment, part of an address or text in scripts it does not stem, such as Arabic. A generated `search_text` column (the envelope sender, the From header, the subject and the first 16384 characters of the text body) is indexed with `pg_trgm` together with the inbox id (`btree_gin`), so a search within an inbox is one index scan: a rare term among 25,000 emails in one inbox is found in under a millisecond. The migration rewrites the `emails` table once and builds the index under an exclusive lock: about 4 seconds for the rewrite and 20 seconds for the index per 50,000 emails (163 MB), during which mail delivery to the database waits. Both extensions ship with PostgreSQL's contrib package, which the bundled image and the common managed services include.
- **Deleting emails or inboxes and marking them read are published to open pages** as an `emails.changed` event (stream only, never a notification), so other tabs and other members' views update without a reload.
- The home page uses the bulk endpoint for its Mark read and Delete all actions, asks before deleting, and links to the full inbox list.
- **The analytics page is organized around the selected range**; the all-time figures (top senders, domains, storage) stay below it.
- **One loader at a time.** The route skeleton carries on until the page's first data arrives, and the top progress bar stays hidden while a skeleton is on screen.
- Breadcrumbs are hidden on the 404 page.
- **The settings, API keys and webhooks pages are split into components.** Each settings section is its own component under `web/src/components/settings/`; the API keys and webhooks pages are built from components under `components/api-keys/` and `components/webhooks/`, with their requests and cache updates in `hooks/use-api-keys.ts` and `hooks/use-webhooks.ts`. The Users & Members section is built the same way from components under `components/settings/users/` (the table and its rows, the user dialog's sections, the invite and bulk invite forms with their shared sign-in method and team fields, the pending invites) with its requests in `hooks/use-org-users.ts`. Logic the pages repeated is shared: team selection and paging (`useTeamScopedPage`), optimistic removal from a list page, one-time secret display with copy, permission grouping for scope pickers and the SSO "Test Email" preview. Apart from the settings navigation, what the pages show and send is unchanged; new tests cover the hooks, the section URL state and the unsaved-changes guard.

### Fixed
- **Fresh installs could not start: MinIO failed to pull.** `quay.io/minio/minio` now answers 401 to anonymous pulls (MinIO stopped publishing free images in 2025), so `docker compose up` on a machine without the image cached stopped at the `minio` service. The image is now built from source (see Changed).
- **With MinIO's official image, `minio-init` failed and the API never started (since 1.25.0).** The official image sets `MINIO_ROOT_PASSWORD_FILE=secret_key` for the server, and the init job inherited it, so it looked for a `secret_key` file that does not exist and exited with "secret file secret_key is missing or unreadable"; `api` and `smtpd` wait for `minio-init` to succeed, so they never started. The job now names the stack's secret explicitly.
- **Opening the email verification link while signed in shows the result.** Registration signs the new account in, so the link in the verification mail is usually opened in a signed-in browser. That browser was sent straight on to the home page, and from there to onboarding for an account with no organization, so the "Email verified" confirmation was never seen and, depending on timing, the page could be left before it had used the link. Signed-in users now stay on the verification page, and on success it takes them to the app instead of the sign-in page.
- **The unsaved-changes prompt on the settings page also covers navigation that does not start from a link, and the browser's Back button to another page.** Opening a page from the command palette, opening a notification, switching organization and the buttons on empty, no-access and not-found states now ask first, as links already did; deleting the organization leaves without asking, since nothing is left to save. While a form has edits, Back (or a jump through the Back button's history menu) asks before leaving the page: "Keep editing" keeps the page and its URL, "Discard changes" takes the step. Nothing is held while no form has edits, and saving (including autosave) or discarding leaves browser history exactly as it was, so a later Back needs one press, not two. Choosing a page in the command palette with Enter no longer also answers the prompt that appears.
- **Attachments download in the bundled Docker Compose stack.** The web app fetched a presigned object-storage URL and opened it, and in the compose stack that URL names the internal `minio:9000` host, which a browser cannot reach, so every download failed. A new `GET /emails/{emailId}/attachments/{attachmentId}/content` streams the attachment through the API with the same access checks (including API keys with `team.emails.view`), as `application/octet-stream` with `Content-Disposition: attachment`, `nosniff` and `no-store`, and the web app downloads through it. The presigned-URL endpoint is unchanged.
- **The OpenAPI description of `GET /emails/{emailId}/attachments/{attachmentId}`** said it redirected (302); it returns `200` with the presigned URL as `{"url": ...}`.
- **Accessibility issues found by the new axe-core checks.**
  - Text contrast now reaches 4.5:1. This covers the success, warning, info and destructive colours on their tinted badges and toasts, the sidebar's active item, and secondary text that was faded below the muted colour (command palette group labels, footers, percentages, the email snippet on a selected row, the home page's address and hints).
  - Form fields are labelled: the organization settings, the Date and Time preferences, the Create Team, Add Domain, Create API Key and webhook forms, permission switches, and the home page's domain and lifetime selects.
  - Accessible names now start with the visible text: the analytics range buttons ("24h, Last 24 hours"), the notifications button, which includes its unread count, the mark-read button, and the copy-address buttons.
  - The email reader's HTML, Plain Text and Headers tabs point at real tab panels.
  - The member table in Settings, Users could not be used from the keyboard. A whole row opened the member's details, and a table row cannot be focused or act as a button. The member's name is now that button, and the row's role select, the invitation and member-detail selects, inputs and switches have labels.
  - Notifications in the bell menu were clickable boxes that a keyboard could not reach. Each notification, and each group header, is now a button with a visible focus ring that opens with Enter or Space, and an unread one says so to screen readers. The dismiss button sits beside it, not inside it.
  - Small controls are larger targets: the show-password buttons, the sign-in page links, the home page checkboxes, the dialog close button and the phone's "Back to list".
- **Mail with a very large text body is stored.** Building the full-text vector from the whole body could exceed PostgreSQL's 1 MB `tsvector` limit, which failed the insert, and smtpd retried a message that could never be stored. The search document is now bounded.
- **Marking an email read no longer re-parses its body.** The search vector was rebuilt by a trigger on every update of the row; the generated column is only recomputed when the sender, subject or body changes.
- **SSO provider cards fit on a phone.** The provider name, badges and the Test, Test Email, Edit and Delete buttons shared one row and ran past the card on narrow screens; the buttons now wrap below the name. The settings tab strip, which wrapped its last tab onto a second line on phones, is replaced there by the section select.
- **smtpd could store a received message twice for the same recipient (since 1.25.0).** A message that had just been accepted could also be picked up by a spool scan running at the same moment, most often the scan at startup, but also any periodic scan, so two workers processed it at once. Each stored its own copy for every recipient, and both rewrote the message's spool metadata through the same temporary file. One of those writes failed ("failed to record retry state ... no such file or directory"), and an interleaved write could leave the metadata unreadable, which moved the message to `failed/`. A scan could also queue an outdated copy of a message whose retry had just finished, delivering its stored recipients again and skipping the backoff. Now each spooled message has a single owner. smtpd claims it before it is committed, and a scan claims it before re-reading its current state. Spool files are written through a unique temporary file and fsynced, then renamed, so concurrent writes can no longer collide. Leftover temporary files, in the old and the new naming, are still removed after a minute. Delivery no longer duplicates a recipient after a crash either. Before, a crash between storing a recipient's copy and recording it in the spool stored the copy again on restart. Each spooled message now carries a random delivery key that fixes the stored email's ID per recipient, so a replay finds the existing copy, skips it and sends no second webhook or notification. The replay is recognised before the inbox and quota checks, so a recipient whose inbox has filled up or expired since is not reported as undeliverable. Messages spooled by an older release have no key and are delivered as before. A stored email is now complete or absent. Its attachments are uploaded first, under keys fixed per message, recipient and attachment, so a replay overwrites them rather than adding copies. The email and its attachment rows are then committed in one transaction. Before, a crash after the email was stored left it without some of its attachments. Objects from an attempt that never commits are deleted by the storage orphan sweep. If an attachment cannot be uploaded, the recipient is now retried rather than stored without it. Blocked or oversized attachments are still skipped. The webhook, audit and realtime events follow the commit and fire at most once per stored email; a crash between the commit and the events loses them for that email. Tests reproduce both races deterministically and crash a delivery after the upload, after the commit and before the spool update, checking each time that one complete email results. A stress test checks that every recipient is stored exactly once.

### Notes
- Run migrations: `000062` replaces the email search vector with a trigram index and `000063` adds the analytics activity rollups. `000062` rewrites the `emails` table and builds its index while holding a lock on it: expect about 20 seconds per 50,000 stored emails, during which mail is not stored. Plan the upgrade for a quiet moment on large installs.
- The first `docker compose up` (or `docker compose build`) builds MinIO from source: allow 5 to 10 minutes, about 2 GB of memory and 3 GB of disk, and outbound access to `proxy.golang.org` and `sum.golang.org`. Later starts reuse the image. Existing MinIO data is kept, and the data format is unchanged.
- New optional setting: `security.webhook_allowed_cidrs` (`BB_SECURITY_WEBHOOK_ALLOWED_CIDRS`, empty by default). New analytics retention setting: `BB_WORKERS_ANALYTICS_ACTIVITY_RETENTION` (default two years).
- API clients: the inbox and email list endpoints take new optional query parameters, and new bulk and analytics range endpoints exist. Existing requests behave as before.

## v1.28.1 (December 2026) — Safer PostgreSQL upgrades, bounded mail sanitising, atomic sign-in limits and large-org deletes

### Security
- **Web dependencies with known advisories are pinned to patched versions.** `es-toolkit`, which `recharts` pulls in, moves from 1.44.0 to 1.54.0 (GHSA-mc5p-3gj7-h877, in `compat/template`, which the charts do not use) and `postcss-selector-parser`, which the `shadcn` CLI pulls in, from 7.1.6 to 7.2.1 (GHSA-67xj-gfww-g738), through `pnpm.overrides` within the ranges both packages declare. `pnpm audit` is clean again, dev dependencies included.
- **Inline CSS in received mail can no longer stall delivery.** The HTML sanitiser parsed every `style` attribute with a CSS parser whose cost grew with the square of the attribute's length, and ran once per recipient: an 800 KB style attribute took over a minute, and a message sent to many addresses multiplied it, holding an SMTP worker and retrying from the spool. A linear pre-pass now drops `style` attributes longer than 2 KiB, and every style attribute once a message's styles pass 128 KiB in total, before the parser sees them. The message is sanitised once and shared by all its recipients, and sanitising honours a 30-second deadline; on a timeout the message is stored with its styles stripped, or as escaped text, so it is never retried or dropped. A 4 MiB body of adversarial CSS (one huge declaration, many declarations, many mid-size styles or deep nesting) now takes under 110 ms. Tests bound the time of each shape and a benchmark (`BenchmarkSanitizeHTML`) tracks it.
- **Re-verification attempts are counted before the password is checked.** The per-session limit of wrong passwords (`security.reauth_max_failures`, default 5) was counted after the bcrypt check, so a burst of concurrent wrong attempts on one session could check many more passwords than the limit. Each attempt is now counted atomically before checking; attempts at or above the limit are refused (`401`, code `session_revoked_reauth`) without checking the password, the session is revoked and audited once, when the count first reaches the limit, and a correct password is refused once the session has been signed out meanwhile.
- **Sign-in attempts are counted before the password is checked.** The sign-in lockout checked for a lock, checked the password and then counted the failure, so a burst of concurrent wrong passwords all got a password check, however low `lockout.max_attempts` was. Each attempt is now counted, per IP and per account, in one atomic step before the check, and attempts past the threshold are refused (`423` with `retry_after`, as before) without checking. 40 concurrent wrong passwords from one IP now get exactly `max_attempts` checks. The lockout email and the `user.locked` audit entry are produced once, by the wrong password that set the lock; attempts refused while it lasts are audited as failed logins with reason `account_locked` (previously each refusal also recorded `user.locked`). The per-IP and account-wide rules are unchanged: a correct password clears this IP's count and trusts the IP, and the account-wide lock still spares trusted IPs. Re-verification (password change, account and organization deletion) uses the same path.

### Fixed
- **`scripts/upgrade-postgres.sh` no longer reports success after a restore that was cut off.** The restore ignored psql's exit status and looked only for `ERROR:` in its log, so a restoring server process that was killed (out of memory, a full disk, an administrator) stopped it with `FATAL:` after the rows were in but before the indexes, constraints and triggers were built; every row count matched, the script said the upgrade was complete and suggested removing the old volume. The restore now leaves out only the one expected statement (creating the database role that already exists), stops at the first error and fails on a non-zero exit status or any error, fatal error or lost connection in its log. Both clusters are then compared in full: per database the tables, views, indexes, constraints of each kind, triggers, functions, sequences and their last values, extensions and every table's rows, plus the roles and the migration version and dirty flag. Any difference fails the upgrade, and the commands to remove the old volume are only printed once everything matched.
- **Upgrading again after a rollback no longer starts on an out-of-date copy.** Rolling back as documented kept `postgres-data`; once 1.27 had written to `pgdata`, starting 1.28 again brought up the older PostgreSQL 19 copy, hid everything written since, and `postgres-preflight` suggested removing `pgdata`, the volume holding the newest data. The upgrade script now records in `postgres-data` that the upgrade finished, with a checksum of the old cluster's control file, and `postgres-preflight` refuses to start PostgreSQL 19 when `pgdata` has been used since (or, for copies made by the 1.28.0 script, was written after the copy was created) or when the upgrade did not finish. Its message keeps `pgdata` and points at the upgrade script, which prints the commands that remove the out-of-date copy for that install. The rollback steps in the script's output, UPGRADING.md and the README now remove `postgres-data` as well as `redisdata`.
- **A refused upgrade no longer starts Redis 8.** `redis` and `minio` waited only for `init-secrets`, so on a 1.27 install `docker compose up` could start Redis 8 while `postgres-preflight` was failing; Redis 8 rewrote `redisdata` in a format Redis 7 cannot read, and going back to 1.27 as the message advised left Redis 7 restarting in a loop and the stack down. `init-secrets`, `redis` and `minio` now wait for `postgres-preflight` to succeed, so a refused upgrade changes no data. Fresh installs and `EXTERNAL_DATABASE_URL` are unaffected: the preflight passes for both.
- **Commands printed by the upgrade script target the right install.** They now always name the compose project (from `-p`, `COMPOSE_PROJECT_NAME` or the directory) and include `COMPOSE_FILE` when it is set, and paths are shell-quoted, so a repository path with a space no longer turns the printed `rm -r` into two paths. Removing the new volume after a failed attempt starts with `docker compose down`: the one-shot jobs keep it mounted, and the documented `stop postgres && rm -f postgres` left `docker volume rm` refusing with "volume is in use".
- **Releases no longer get empty notes from a CHANGELOG heading with a backslash.** The release workflow passed the heading to `awk -v`, which processes escape sequences, so a heading containing `\n`, `\t` or `\\` matched nothing; it also read the version's dots in `grep` as wildcards. Headings are now matched as literal strings, the workflow checks the extraction on a sample heading before using it, and an empty section falls back to notes generated by GitHub.
- **Deleting a large organization takes a bounded number of locks.** Deleting an organization, team or domain took one advisory lock per affected user, which on an organization with tens of thousands of members could exhaust PostgreSQL's shared lock table (`53200`). The per-user lock is now striped over 1024 buckets, taken in ascending order everywhere it is taken, so any operation holds at most 1024 of them. Two users whose ids share a bucket now serialise their account deletions and membership changes with each other, which is brief and safe.
- **Failed permission lookups answer `500` instead of narrowing.** Listing teams, updating a domain assignment, listing a user's inboxes and domain assignments, inviting members, checking an API key's team and the scopes an API key may hold treated a database error while checking a permission as "not permitted" and answered a narrower list or a `403`. They now answer `500`. `rbac.HasOrgPermission` and `rbac.OrgRank` are replaced by `rbac.OrgPermission`, which returns the error; `rbac.TeamInOrg` returns one too.
- **A slow Redis no longer holds the domain lock while creating an inbox.** The routing-key write made under the domain's creation lock now has a 250 ms timeout; on a failure the inbox is rolled back and its key removed (bounded at 2 s), keeping the fix for the create-versus-delete race from v1.27.2.
- **One busy expired inbox no longer shortens the cleanup batch.** Rows another transaction holds are skipped and the batch is topped up from the rest, so a locked row cannot stall the expired-inbox cleanup.
- **Giving up on concurrent changes answers `409`.** Deleting or transferring an organization, team or domain, and deleting an account, restart a few times when other requests keep changing the rows they are about to change, then give up. That answered `400` (or `500` when deleting an organization); it now answers `409` with code `concurrent_changes`, documented in the API reference. Nothing was changed and retrying normally succeeds. Deleting an organization that does not exist answers `404`.
- **The web app explains a delete or transfer that lost to concurrent changes** ("Someone else changed this at the same time; try again.") wherever organizations, teams and domains are deleted or transferred, domains unassigned, accounts deleted or members deactivated or removed. Refusals to remove the last owner or last lead show the server's message.
- **Deactivating the last lead of a team is refused.** Deactivating an organization member removed them from every team without the last-lead check that removing them from a team makes, so a team could be left without a lead. It now takes the team-leads locks and answers `409`, naming the teams. Deactivating the last owner answers `409` instead of `400`.

### Added
- **`scripts/upgrade-postgres.sh` checks free disk space before it stops anything.** It measures the old data directory and refuses unless there is room for the dump and the new cluster (twice the size plus a margin where both are on one disk), with a message saying how much is needed where. `--skip-space-check` overrides it.

### Changed
- **Foreign keys to roles and permissions are indexed** (migration `000061_role_fk_indexes`): `org_memberships`, `team_memberships`, `invites` (organization and team roles), `invite_team_assignments` and `role_permissions.permission_id`. Deleting a custom role or permission no longer scans these tables. As with `000060`, writes to each table wait while its index is built; the tables are small. A test now fails if any foreign key to a deletable parent lacks an index.

### Notes
- Run migrations: `000061_role_fk_indexes` adds six indexes. No configuration changes.

## v1.28.0 (December 2026) — PostgreSQL 19, Redis 8 and Node 26, deadlock-free background deletes and foreign key indexes

### Fixed
- **Inviting no longer deadlocks with account deletion.** Inviting an address removes its expired invites to the organization; when the account that sent them was being deleted at the same time (which clears the sender of the same invites), the two could deadlock and the invite, or the deletion, failed. Single and bulk invites now take the sender's per-user lock before removing those invites, in the same order as account deletion. An invite sent by an account that is deleted meanwhile answers `409` instead of an internal error.
- **Background cleanups never block or deadlock with user-facing deletes.** The cleanup, invite-expiry and retention jobs (expired inboxes, sessions, password reset and email verification tokens, API keys, invites, old audit entries and webhook delivery logs) deleted rows that account deletion also updates or removes, in statements that could wait for it while it waited for them; PostgreSQL then aborted one side, and the job waited for its next run or the deletion failed. They now delete in batches that skip rows another transaction holds (`FOR UPDATE SKIP LOCKED`) and leave them for the next run. Expired inboxes whose notifications are being removed by an account deletion are left for the next batch too.
- **Deadlocks and serialization failures are retried.** Account deletion, invites and the background deletes run their whole transaction again, a few times with a random delay, when PostgreSQL aborts it with a deadlock (`40P01`) or serialization failure (`40001`), instead of returning the error.
- **Webhooks never sign with ciphertext on servers without `ENCRYPTION_KEY`.** After `000059` was rolled back and applied again by v1.27.1 or earlier, encrypted signing secrets were flagged as plaintext. v1.27.2 repairs the flag at startup when the key is set; without the key, a re-activated webhook signed its deliveries with the ciphertext. A secret flagged as plaintext that has the exact shape of an encrypted one (184 lowercase hex characters: nonce, ciphertext and tag of a 64-character secret) is now treated as unavailable unless the configured key opens it: its deliveries are skipped and logged, the API reports `secret_unavailable: true`, and turning the webhook on answers `409` asking to rotate the secret or configure `ENCRYPTION_KEY`. Rotating the secret clears the state. Secrets are only ever generated by the server as 64 hexadecimal characters, so a real plaintext secret cannot be mistaken for ciphertext, and storing a plaintext secret of the encrypted shape is refused. With a key, such a value sealed with a different key is reported the same way instead of being used to sign or encrypted a second time.

### Changed
- **The bundled database is PostgreSQL 19** (was 16). Its data lives in a new `postgres-data` volume, mounted at `/var/lib/postgresql` with the cluster in `19/docker`, which is how the official image lays it out since 18; the image refuses the old `/var/lib/postgresql/data` mount even on an empty volume. The application supports PostgreSQL 16 to 19: migrations up and down and the full test suite pass on each, and CI now runs the Go suite on 19 and on 16. An external database (`EXTERNAL_DATABASE_URL`) on any of those keeps working without changes.
- **The bundled Redis is Redis 8** (was 7). It reads the data Redis 7 wrote, so nothing needs doing on upgrade. Password rotation, persistence and the Lua scripts, pub/sub and `SET NX` paths the application uses behave as before. Redis 8 is available under the AGPLv3, RSALv2 or SSPLv1; BurnerByte runs the unmodified official image as a separate service. Valkey 8 passes the same tests and can replace it; see [UPGRADING.md](UPGRADING.md).
- **The frontend is built and run on Node 26** (was 22). `.nvmrc` holds the major for nvm, fnm and CI, `web/package.json` declares `engines.node >=26`, and `@types/node` follows to 26. Node 25 and later no longer bundle corepack, so the image installs a pinned corepack before enabling it; source builds need `npm install --global corepack` once.
- **Foreign keys to users and teams are indexed** (migration `000060_fk_indexes`). Deleting an account or a team, and the per-user locks taken before deleting an organization, team or domain, looked up the rows that point at them in columns without an index: `invites.invited_by` and `team_id`, `api_keys.created_by` and `revoked_by`, `webhooks.created_by`, `domain_assignments.assigned_by`, `sso_providers.default_team_id` and `sso_domain_mappings.team_id`, each a scan of the whole table under the deleting transaction's locks. They now have indexes (partial where the column is mostly empty). golang-migrate runs each migration in a transaction, so the indexes are built without `CONCURRENTLY`: while each one is built, writes to its table wait (reads do not). These tables are small, so the pause is brief; the down migration drops the indexes.
- **The webhooks page explains an unreadable signing secret where it is listed,** with a "Rotate secret" button for those who can manage the webhook. The on switch is disabled until the secret is rotated, and the page header counts these webhooks.
- `scripts/seed-demo.mjs` generates webhook secrets the way the API does (64 hexadecimal characters).

### Added
- **`scripts/upgrade-postgres.sh`** moves a Compose install's database from PostgreSQL 16 to 19 by dump and restore. It stops the app, reads the old volume with the old server image, dumps with PostgreSQL 19's `pg_dumpall`, restores into `postgres-data`, and fails unless every table's row count and the migration version match. The old volume is never changed, so rolling back is checking out the previous release; the dump and both sets of row counts are kept in `backups/`.
- **`postgres-preflight`**, a one-shot Compose job that stops `docker compose up` before postgres starts when the data on disk belongs to another PostgreSQL major, and says how to upgrade it. Without it an existing install would have come up on an empty database.
- **Valkey 8 as the `redis` service.** The Redis entrypoint now starts whichever server the image provides as that image's unprivileged user; with `valkey/valkey:8-alpine` it previously ran as root.

### Notes
- **Upgrading a Docker Compose install with the bundled database:** run `scripts/upgrade-postgres.sh` once after checking out this release and before `docker compose up`. Until then the stack stops at `postgres-preflight` with instructions, and nothing is changed. [UPGRADING.md](UPGRADING.md) covers the steps, the rollback (which needs the Redis volume removed: Redis 7 cannot read Redis 8 data) and the cleanup.
- Run migrations: `000060_fk_indexes` adds eight indexes; writes to each indexed table wait while its index is built. No configuration changes.

## v1.27.2 (December 2026) — Audit fixes, safer deletion locking, re-verification sign-out, UI fixes and new screenshots

### Security
- **Repeated wrong passwords on re-verification sign the session out.** `PUT /auth/me/password`, `DELETE /auth/me` and `DELETE /orgs/{orgId}` already shared the sign-in lockout, but a stolen session could keep guessing below its threshold. After `security.reauth_max_failures` wrong passwords on one session (`BB_SECURITY_REAUTH_MAX_FAILURES`, default 5, `0` disables) the session is revoked through the usual revocation path, so its refresh token stops working and its live sockets close, and the request answers `401` with code `session_revoked_reauth`. The revocation is audited as `user.reauth_session_revoked`. A correct password resets the count. The web app signs the user out and explains why on the sign-in page.
- **Lockout counters always expire.** The failure counter was incremented and given its window in two Redis commands, so a failure between them (or a key left without a TTL) kept an account or IP locked out indefinitely. One script now does both, and repairs a counter that has no TTL.

### Fixed
- **Rolling migration 000059 back and forward again no longer corrupts webhook signing secrets.** The down migration dropped `secret_encrypted` while `webhooks.secret` still held ciphertext, so the next up treated every encrypted secret as plaintext: re-activated webhooks signed deliveries with the ciphertext and failed at every receiver, and the at-rest encryption pass tried to encrypt the ciphertext again, overflowed the column and stopped. The down migration now keeps `secret_encrypted` (v1.26 ignores the column and never rewrites an existing secret), so after upgrading again the deactivated webhooks can be re-activated and sign with their real secret. Databases that were already rolled back and upgraded with v1.27.0 or v1.27.1 are repaired at startup: a secret flagged as plaintext that decrypts with `ENCRYPTION_KEY` is recognised as ciphertext and only its flag is restored, never encrypted twice. No new migration is needed.
- **One webhook secret that cannot be encrypted no longer leaves the rest in plaintext.** The startup and `webhook_maintenance` encryption pass stopped at the first value it could not store, every run. Each value is now handled on its own: a failure is logged with the webhook id, counted and skipped, and every other secret is still encrypted.
- **A brief database error no longer closes live inbox streams for good.** During the periodic re-check of an open inbox socket, a failed query (a timeout, a dropped connection, an exhausted pool) in the team-permission check or the API key's team lookup was reported as a denial, so the socket closed with 4403 or 4404, which clients never retry, and the user was told their role no longer allowed the inbox. A check that cannot be completed is now retried as intended: the socket stays open, and closes with 1013 (try again later) only after three intervals without a completed check. Only a lost permission (4403), a deleted or unreachable inbox (4404) or an expired one (4410) closes it. The upgrade answers such failures with 500 instead of 404.
- **Permission checks that cannot reach the database answer 500, not 403.** The org and team permission, rank and role-grant checks treated any failed lookup as "not a member" or "insufficient permissions". They now report it as `rbac.ErrCheckFailed`, which the API answers with a generic 500; real denials keep their 403 (or 404) and message.
- **Formatted HTML email keeps its look.** Inbound HTML was sanitised with a policy that dropped every `style` attribute, so buttons, colours, spacing and table layouts were lost. A small allowlist of inline CSS properties now survives (colours and background colour, fonts, text alignment and decoration, margins, padding, borders, widths and heights, `display` and table layout), each only when its whole value matches a strict pattern. `url()`, `image-set()`, `expression()`, `var()`, `calc()`, CSS escapes and comments, `position`, `z-index`, `behavior`, `-moz-binding`, `background`/`background-image` and `@import` are refused, and `<style>` elements are still removed. The message is still shown in the same script-less sandboxed frame, with remote images blocked until the reader allows them. Sanitising happens when mail arrives, so only messages received after the upgrade benefit.
- **Session IP addresses no longer show a netmask.** The sessions page listed addresses as `127.0.0.1/32`: the session queries cast the `inet` column with `::text`. They now read `host(ip_address)`, like the audit log already did.
- **Role cards never claim more than 100% of the permissions.** Org roles may also hold team permissions, but the card divided by the org permissions alone, so Owner showed "34/17, 200%". The count, the edit and create dialogs and the comparison now use every permission the role can hold.
- **The sessions table fits its card.** The "Sign out" button of the current session was cut off at 1440px. Columns now give way to the card's width (the IP and last-active time fold under the device name when it is narrow), from phones to wide screens.
- **Switches show their thumb.** The thumb took its size from a `data-size` attribute only the switch's root carries, so it had no size and every switch was a bare coloured pill. On and off are clear again in light and dark themes.
- **Analytics shows storage once.** The org "Storage Used" card read "59.1 MB / 59.1 MB" (both fields carry the same all-time counter) and wrapped; it is now one value, labelled "Storage" as on the dashboard. The "Avg" label no longer sits on top of the bars: it moved to a legend above the chart.
- **Trends compare equal periods.** The dashboard and analytics trend split a series at its midpoint, so a 7-point series compared 3 days with 4. The emails trend on the dashboard is now week over week (the last 7 days against the 7 before, so both cover the same weekdays), and other series compare two equal halves, leaving out the oldest point when the length is odd.
- **The platform overview and the dashboard agree on inboxes created.** Settings, System summed the per-domain counters (which vanish with a deleted domain) while the dashboard reads the per-org counter; the platform total is now the sum of the per-org counters. Its labels now say "Inboxes Created" and "Emails Received".
- **No expected 401 on every page load.** After a reload the access token is gone, so the first request went out without one and the server answered 401 before the client refreshed. When a session is known to exist, the client now refreshes first; a refused refresh still signs out as before.
- **The create-inbox picker starts on your own team.** `/my/domains` was ordered by domain and then team name, so someone in several teams landed on whichever team sorted first. Entries are now grouped by team, the team you joined first leading.
- **Audit log entries are compact rows,** without the card padding that made each one several times taller than its content, and the Email/Name filter's example is `name@example.com`.
- **Analytics shows each org total once.** "Total Emails" repeated the all-time "Emails Received" counter; it is gone, and the live "Active Inboxes" count takes its place. The inbox creation trend now sits on "Inboxes Created", the figure it describes.
- **The create-inbox picker remembers your last domain.** The assignment you last chose is kept in the browser per user and per organization, and used while it is still offered to you; otherwise the picker starts on your first team's domain as before.
- **Creating an inbox can no longer race a removal and leave mail routed to it.** The SMTP routing key was written after the inbox's transaction committed, so a concurrent deletion of the team, organization, account or domain, a member's removal or deactivation, a team transfer or a domain unassignment could finish in between and leave a delivery key for an inbox that no longer exists or is no longer active. Inbox creation now locks the domain, the team's domain assignment and the creator's team membership against deletion, writes the routing key before committing (and removes it if the transaction does not commit), and domain deletion and team transfer lock the rows that inbox creation takes.
- **Mail sent to an inbox while it is being created is delivered.** The routing key is now written before the inbox's transaction commits, and smtpd could process a message before the row was visible and drop it as "inbox not found". Delivery now waits for the inbox creations in progress on that domain to finish and looks again: the message is stored if the inbox was committed, and dropped permanently (logged, never retried from the spool) if it was not.
- **Deleting an organization, team or domain no longer deadlocks with account deletion or member changes.** Deleting an organization, team or domain, unassigning or transferring a domain, and transferring a team removed or expired memberships, assignments and inboxes in a different order from account deletion and member removal or deactivation, and a concurrent pair could fail with a deadlock. They now all take the same per-user locks first, for every user with rows in what they change, and then lock the rows in one order.
- **Deleting an account no longer deadlocks with a member's removal or deactivation.** Account deletion and member removal took the same locks in opposite orders, so running them together for the same user could fail with a deadlock. Both now take them in one order.
- **Account deletion re-checks roles after taking its locks.** The last-owner, last-lead and last-admin checks read the roles before locking them, so a promotion committed in between could leave an organization, a team or the platform without an owner. The roles are now read again under the locks, and the deletion retries with the new locks if they changed.
- **Members whose role lacks `org.view` get their teams.** `GET /orgs/{orgId}/teams` answered such members 403, although it returns only the caller's own teams to roles that cannot manage teams; any member now gets their own teams. The web app sends them from the org landing page to Teams, and org pages opened directly without the permission they need (analytics, domains, settings, audit log) show a "No access" state with a way back instead of failing requests.
- **The web app stops retrying when it is no longer a member of the current organization.** A 403 or 404 from `/orgs/{orgId}/members/me` was retried forever with a "Retrying…" notice. It now drops the role, reloads the organization list and moves to another organization.

### Added
- **`security.reauth_max_failures`** (`BB_SECURITY_REAUTH_MAX_FAILURES`, default 5): wrong passwords on one session's re-verification before the session is revoked. `0` turns it off.
- **Scripts to regenerate the product screenshots.** `scripts/seed-demo.mjs` fills an empty install with fictional demo data through the API and SMTP, and `web/scripts/capture-screenshots.mjs` captures every screen with Playwright at 2880x1800. CONTRIBUTING.md describes how to run them.

### Changed
- **Screenshots retaken for v1.27,** from a running stack. They now also cover webhooks, roles, API keys and sessions, and the README shows the new ones. The demo HTML mail uses inline styles, which now survive sanitising.

### Notes
- No new migrations. The down file of `000059_webhook_secret_encryption` now keeps `secret_encrypted`; databases that already rolled it back and forward on v1.27.0 or v1.27.1 are repaired at startup when `ENCRYPTION_KEY` is set.
- New setting: `security.reauth_max_failures` (`BB_SECURITY_REAUTH_MAX_FAILURES`, default 5, `0` turns it off).
- Inline styles in HTML email are kept only for mail received after the upgrade; mail already stored was sanitised by the older policy.
- `GET /orgs/{orgId}/teams` now answers any member with their own teams, and permission checks that cannot reach the database answer 500 instead of 403.
- Rebuild the images with `docker compose build --pull`.

## v1.27.1 (December 2026) — Updated Go build image, Go libraries, migrate and CI actions

### Changed
- **The API and smtpd images are built with Go 1.27.5** (`golang:1.27.5-alpine3.25`). The `go` directive stays at 1.26.12, so building from source still works with Go 1.26.12 or newer.
- **Go libraries updated:** `pgx` 5.13.0, `chi` 5.5.0, `go-redis` 9.24.1, `minio-go` 7.4.1, `go-oidc` 3.22.0, `golang-jwt` 5.4.0, `golang.org/x/oauth2` 0.37.0, `prometheus/client_golang` 1.25.0, `go.yaml.in/yaml/v3` 3.0.5 and `rapid` 1.3.0, with their indirect dependencies.
- **The Compose `migrate` service uses `migrate/migrate` v4.20.1** (was v4.18.3).
- **CI actions updated:** `actions/checkout` 7.0.1, `actions/setup-go` 7.1.0, `actions/setup-node` 7.2.0, `pnpm/action-setup` 6.1.1 and `golangci/golangci-lint-action` 9.3.0, still pinned by commit.

### Fixed
- **The pgx test doubles implement `Rows.TypeMap`,** which pgx 5.13 added to its interface.

### Notes
- No migrations and no configuration changes. Rebuild the images with `docker compose build --pull`.

## v1.27.0 (December 2026) — Live session revocation, account protection, webhook secret rotation and inbox lifecycle fixes

### Security
- **Webhook signing secrets are encrypted at rest.** They were stored in plaintext, unlike SSO client secrets and the SMTP and storage credentials. With `ENCRYPTION_KEY` set they are now sealed with the same AES-256-GCM key, and existing plaintext secrets are encrypted in place at startup and again by the `webhook_maintenance` worker, so a database dump no longer lets anyone forge deliveries. Without a key they stay in plaintext and the startup warning now names them; a secret that cannot be decrypted (key removed or changed) is never sent unsigned: its webhook is skipped and logged. Migration 000059 adds the columns; rolling it back switches off webhooks whose secret is encrypted, since the older release cannot read it.
- **Accepting an invite checks that invite's allowed sign-in methods.** `allowed_auth` was only enforced when an account was created, so an account created through one organization's invite (or before any invite) could join another organization whose invite excluded the way it signs in. `POST /invites/{token}/accept` now answers 400 unless the account has one of the allowed methods (a password, or a linked identity for the named SSO provider).
- **The SMTP server reads encrypted settings.** `smtpd` never created the encryptor, so storage credentials saved from Settings with `ENCRYPTION_KEY` set could not be read by the process that stores attachments. It now uses the key like the API (and refuses to start with an invalid one).
- **Members can no longer claim administrative addresses on the org's domains.** Anyone whose team role could create inboxes could take `admin@`, `postmaster@`, `hostmaster@`, `webmaster@` or `abuse@` on an org domain, read a certificate authority's domain-validation mail there (CA/Browser Forum BR 3.2.2.4.4) and obtain a TLS certificate for a domain they do not control, or capture its abuse reports. These local parts are now refused for every inbox creation path (signed-in users, API keys, by assignment or by team), case-insensitively, and random addresses never use them. The list is `defaults.reserved_inbox_aliases` (`BB_DEFAULTS_RESERVED_INBOX_ALIASES`): admin, administrator, webmaster, hostmaster, postmaster, abuse, noc, security, root, noreply, no-reply, mailer-daemon and ssl-admin by default. There is deliberately no per-request override, for system admins either; an operator who needs one of these addresses removes it from the list.
- **Deleting a domain checks the organization first.** `DELETE /orgs/{orgId}/domains/{domainId}` counted the active inboxes of any domain id before checking that it belonged to the org, so an admin of one org could read another org's inbox count from the 409, and an unknown id answered 500. Both now answer 404 before anything else is read.
- **Password re-verification is locked out like sign-in.** `PUT /auth/me/password`, `DELETE /auth/me` and `DELETE /orgs/{orgId}` checked the current password with only the 300/min per-user limiter in front, so a stolen access token could guess it at hundreds of attempts a minute, and a hit on the password change took the account over. These checks now use the sign-in lockout, keyed on the account address and client IP: their failures and failed sign-ins share one count (and the same "account locked" email), a correct password clears this IP's failures as a sign-in does, and while locked the password is not checked at all. The answer is `423` with code `locked`, `retry_after` in seconds and `Retry-After`, the same body sign-in now returns, and each refusal is audited as `user.reauth_locked`.
- **Deleting an account no longer orphans organizations, teams or the platform.** `DELETE /auth/me` and `DELETE /admin/users/{userId}` skipped the last-owner and last-lead checks that demoting or removing a member makes, and self-deletion could remove the only system admin. Both now run one guarded flow under the same locks and answer `409 account_deletion_blocked` with `blockers` (organizations to transfer, teams to hand a lead, the admin role) until those are handed over. Clearing the last system admin's flag through `PATCH /admin/users/{userId}` is refused the same way.
- **A deleted account's inboxes stop receiving mail.** They stayed active, with their Redis delivery keys, so SMTP kept storing mail for addresses nobody could read until their TTL ran out. Deletion now expires them in the same transaction, drops their delivery keys so SMTP refuses new mail at once, and leaves the rows to the cleanup worker, which emits `inbox.expired` and removes their mail as for any other expiry. The deleted account's access tokens are revoked immediately.
- **The public read endpoints are rate limited.** `/roles`, the invite preview, `/setup/status`, `/auth/sso-status`, `/try/status` and the API docs had no limiter, and several read the database. They share a per-IP bucket, `rate_limit.public` (default 120 per minute).
- **Open WebSockets now close when access is withdrawn.** The inbox, notification and platform-stats sockets were authorized only at the upgrade and then kept alive by server pings with no limit on their lifetime, so a stolen access token kept streaming new-mail events (sender, recipient, subject, preview) after the account holder signed out everywhere or changed their password, a revoked or disabled API key kept its stream, a member demoted to a role without `team.emails.view` kept theirs, and a demoted system admin kept the platform stats. Every socket now re-checks, with the same rules as the auth middleware, the session or API key it was opened with (the account exists; the token predates no password change, sign-out-everywhere or revocation of its sign-in; the sign-in is still live in the database; the key is not revoked, disabled, rotated, expired or outside its IP allowlist) and the permission its stream needs (the inbox stream re-runs its team-permission check; the stats stream needs the system-admin flag). The check runs when the socket opens, every `security.ws_revalidate_interval` (default 30s), at an API key's own expiry, and at once whenever access changes through the API: sign-out, sign-out everywhere, password change or reset, a revoked session, session-limit eviction, refresh-token reuse, account deletion, admin user edits, SSO/password migration, org member deactivation and role changes, team member removal, role changes, archive, deletion and transfer, domain and assignment removal, inbox deletion, API key revocation, disabling, editing and rotation, and edits to a role's permissions. Changes are announced to every API instance over Redis (`bb:access`). The server closes with 4401 when the session or key has ended, 4403 when the permission was lost, 4404 when the inbox is gone and 4410 when it expired; if it cannot re-validate a socket for three intervals it closes with 1013.
- **Sign-out-everywhere no longer misses tokens minted in the same second.** The user-wide revocation cut-off was stored and compared in whole seconds, so an access token minted earlier in the same second survived it. It is now stored in milliseconds and compared against the token's millisecond `iat_ms`; a token minted at or before the cut-off is rejected by the HTTP middleware, the ticket redemption and the live-socket check alike, which now share one implementation. Cut-offs written by an earlier version are read as the end of their second.
- **Migrating a user to SSO-only sign-in cuts off their existing access tokens** as well as their sessions, instead of leaving them valid until they expire.

### Fixed
- **Members whose role lacks `org.members.view` get their own permissions.** `GET /orgs/{orgId}/members/me` required that permission, so a custom role without it was answered 403 and the web app silently fell back to the built-in member role's permissions, showing or hiding the wrong navigation. The endpoint now needs only membership and returns the role's permission keys with it. If it fails, the app keeps the permissions it already had (or none, so no management navigation) and retries with backoff, showing a notice, instead of guessing.
- **A pending invite is never replaced silently.** The pending-invite check looked at the newest invite for the address across all organizations, so with a newer invite elsewhere a bulk invite deleted this organization's pending invite and recreated it without its team assignments and sign-in methods. Lookups are per organization; a single invite to an address with a pending invite answers 409 (resend or revoke it instead), a bulk invite lists the row as `already_invited` and keeps the invite as it is, and only expired invites are removed. The check is repeated under a per-address lock, and each bulk row has its own savepoint, so one failing row no longer fails every row after it. The users tab explains each skip reason.
- **Invite-only SSO sign-up considers every pending invite for the address.** Only the newest was checked, so someone invited to two organizations could be refused although the other invite allowed their provider.
- **The webhook failure count means one thing.** `failure_count` was reset by every successful delivery and periodically by the `webhook_retry` job, so it was neither a lifetime total nor the streak that disables a webhook, and a dead endpoint could look healthy. It is now the number of failed deliveries since the webhook was created; the streak that counts toward automatic disabling is `consecutive_failures`, reset by a successful delivery.
- **Extending an inbox respects the team's maximum TTL.** Creation capped the TTL with the team's `max_inbox_ttl`, but `POST /inboxes/{id}/extend` used only the assignment, domain, org and platform limits, so a team limited to an hour could extend inboxes to the org's maximum. Creation, extension and `/my/domains` now share one resolver, and `/my/domains` reports the cap and default creation actually applies instead of offering TTLs that are then refused.
- **Expired or deactivated inboxes can no longer be extended.** Extending one set a future expiry on a row smtpd refuses and wrote its routing key back to Redis, so mail was accepted at RCPT and then dropped without a bounce. The request now answers `409`, and the update only matches a live inbox, so one that expires while the request runs is refused too.
- **`/my/domains` lists what the caller can actually use.** It kept one assignment per domain regardless of team state or role and filtered API keys afterwards, so the home page could pick an archived team's assignment, or one where the caller's role lacked `team.inboxes.create`, and an API key could see nothing for a domain its team does have. It now returns one entry per assignment the caller can create inboxes on (active team, role or org fallback granting `team.inboxes.create`, API keys limited to their team in the query) with the team's name, and the home page labels a domain shared by several teams with the team name.
- **Inbox expiry is atomic and batched.** The cleanup worker listed expired inboxes and deleted them in two unbounded statements, so an inbox that expired in between was deleted without its `inbox.expired` webhook, audit entry or notification, and one extended in between was announced as expired and lived on. Expiry is now one `DELETE ... RETURNING` per batch of 500 under `FOR UPDATE SKIP LOCKED`, events go out for exactly the rows removed, an inbox being extended is skipped, and several API replicas never announce the same inbox twice.
- **A mass expiry no longer overflows the webhook queue.** The worker emitted every `inbox.expired` webhook at once into the 1000-slot queue, and the rest were dropped. It now waits for room in the queue (up to two minutes per batch); if the queue stays full it stops and leaves the remaining expired inboxes for its next run instead of deleting them with their events lost. Anything that still cannot be queued is logged and counted.
- **Deleting a team or an organization stops mail to its inboxes at once.** The inboxes went with the team or org, but their Redis routing keys stayed, so smtpd accepted mail for them at RCPT and then discarded it until each key's TTL ran out. The keys are now removed, and the deletion locks the affected assignments or domains so an inbox created concurrently cannot slip past. Archiving a team does not stop its inboxes receiving mail, so it needs no change.
- **API keys no longer share their creator's rate limit.** A CI job polling with one key throttled its creator's browser session and every other key they had made. Each key now has its own bucket, `rate_limit.api_key` (default 300 per minute); signed-in sessions keep the per-user `rate_limit.authenticated` budget.
- **A Redis rate-limit counter can no longer refuse a client for good.** The limiter ran `INCR`, `EXPIRE` and `TTL` as separate calls, so a failure between the first two left a counter without expiry. One Lua script now counts, starts the window and reports the time left atomically, and repairs a counter found without an expiry.
- **The admin users screens and the profile delete page explain a refused deletion,** listing what to hand over, and a locked password attempt says how long to wait.
- **The session limit evicts the oldest sessions again.** The eviction query combined `FOR UPDATE` with a window function, which PostgreSQL refuses, so every eviction failed with a logged warning and a user could sign in past `max_sessions`. The rows are now locked before they are ranked.
- **All three WebSocket origin checks compare origins case-insensitively.** The notification and platform-stats sockets compared the `Origin` header case-sensitively while the inbox socket did not, so an allowlist entry written as `https://App.example.com` refused the browser's lower-case origin on two of the three. They now share one check.

### Added
- **Webhook secret rotation:** `POST /orgs/{orgId}/teams/{teamId}/webhooks/{webhookId}/rotate-secret` (`team.webhooks.manage`) returns a new secret once. With `{"overlap": "24h"}` (up to `168h`) deliveries are signed with both the new and the old secret until the overlap ends, as `X-BurnerByte-Signature-V1: t=…,v1=<new>,v1=<old>`; receivers accept the request when any `v1` entry matches. The webhooks page has a Rotate action with a confirmation, the overlap choice and a one-time display, and its verification panel shows a receiver that handles the list.
- **The webhooks page shows the failure streak against the threshold** ("3 of 20 consecutive failures") and warns as a webhook nears automatic disabling. Webhooks in the API carry `disable_after`, the threshold in force, alongside `consecutive_failures`.
- **Contract tests for request and response bodies.** The bodies of the SSO provider, org and org settings, team, admin user, webhook, invite and own-membership endpoints are component schemas in `openapi.json`; a Go test checks them against the types the handlers use, and a web test validates the bodies the app builds against them. See CONTRIBUTING.md.
- `defaults.reserved_inbox_aliases` (`BB_DEFAULTS_RESERVED_INBOX_ALIASES`, comma-separated).
- `team_name` on `GET /my/domains` entries.
- **Real-Redis integration tests.** With `TEST_REDIS_URL` set, a suite exercises the Lua rate limiter, the lockout's `SET NX` account lock and config-reload pub/sub against a real server; it skips otherwise. CI sets it for the job that already started a Redis service no test used.
- `security.ws_revalidate_interval` (`BB_SECURITY_WS_REVALIDATE_INTERVAL`, default 30s, minimum 1s): how often an open WebSocket re-validates when nothing has been announced.

### Changed
- **The `webhook_retry` worker is now `webhook_maintenance`.** The old job only reset failure counts (it re-sent nothing); the new one encrypts any plaintext signing secrets and clears expired rotation secrets, still on `workers.webhook_retry_interval`.
- **The web app follows the server's close codes on live sockets.** 4403, 4404 and 4410 stop the socket for good. On 4401 the app runs its normal session check (`GET /auth/me`, refreshing on 401): if the session was signed out it goes to the sign-in page, if it is still valid (after the user's own password change, for instance) the socket reconnects with a fresh ticket, and a server that keeps refusing a session the API accepts gets two such retries before the socket stops.

### Notes
- Run migrations before starting the new API: `000059_webhook_secret_encryption` adds secret rotation columns to `webhooks`. Existing plaintext signing secrets are encrypted in place at startup when `encryption.key` is set. Rolling back this migration deactivates webhooks whose secret is encrypted, because older releases cannot read it.
- New settings, all with safe defaults: `security.ws_revalidate_interval` (30s), `rate_limit.public` (120 per minute per IP), `rate_limit.api_key` (300 per minute per key) and `defaults.reserved_inbox_aliases` (admin, administrator, webmaster, hostmaster, postmaster, abuse, noc, security, root, noreply, no-reply, mailer-daemon, ssl-admin).
- The `webhook_retry` job is now `webhook_maintenance`; it keeps the `workers.webhook_retry_interval` setting.
- `GET /my/domains` now returns one entry per team assignment with `team_name`, so a domain shared by several teams appears once per team.
- Live sockets close with 4401 (session or key ended), 4403 (permission lost), 4404 (inbox gone) or 4410 (inbox expired); the web app handles each.
- `smtpd` now reads `encryption.key` and exits if it is invalid; give it the same key as the API.

## v1.26.1 (December 2026) — Patched Go toolchain, dependencies and container images

### Security
- **Built with Go 1.26.12.** Go 1.26.8 carried advisories in `net/http`, `mime/multipart` and `crypto/x509` that the API reaches through the SSO connection test, attachment presigning and the audit export. The `go` directive, the build image and the documented prerequisite move to 1.26.12.
- **Go dependencies updated past their advisories:** `golang.org/x/net` 0.65.0, `golang.org/x/crypto` 0.62.0, `golang.org/x/text` 0.45.0, `github.com/go-jose/go-jose/v4` 4.1.9 and `github.com/klauspost/compress` 1.21.0 (with `x/sys` and `x/sync` following).
- **API and smtpd images run on Alpine 3.25 with its security updates applied.** The pinned Alpine 3.23 base shipped a busybox with heap-overflow and information-disclosure fixes outstanding, and OpenSSL 3.5.9. The images now start from Alpine 3.25 and run `apk upgrade` at build time, so busybox, `ssl_client` and `libcrypto3`/`libssl3` are current. The compose `init-secrets` helper uses the same base.
- **The frontend image no longer ships npm, npx, corepack or yarn.** The server runs as `node server.js` and installs nothing, but the package managers bundled with the Node base image brought their own dependency tree (brace-expansion, cross-spawn, tar, sigstore and others with high-severity advisories) into the image. They are removed from the runtime stage, which also gets `apk upgrade`.

### Fixed
- **The audit CSV export stops when the client goes away** instead of continuing to write rows into a closed connection, and logs the failure.
- **The SMTP connection test reports a failure to set its deadline** instead of continuing without a timeout.
- **The SMTP spool and Redis subscriptions handle cleanup errors explicitly,** and the login lockout uses `SET NX` with a TTL in place of the deprecated `SETNX` call; behaviour is unchanged.
- **The whole tree passes the linter,** not only new code, so manual and scheduled CI runs (which lint everything) are green again.

### Notes
- Rebuild the images to pick up the base-image fixes: `docker compose build --pull`.
- Contributors need Go 1.26.12 or newer; with `GOTOOLCHAIN=auto` (the default) the `go` command downloads it.

## v1.26.0 (December 2026) — Team-scoped authorization, resilient sessions, team lead UI and contract fixes

### Security
- **A team lead could take over another member's API key.** Update and rotate checked only that the key belonged to the team, so anyone holding `team.apikeys.manage` could widen the owner's key, clear its IP allowlist, rotate it and receive a key that acted as the owner, private inboxes included. Only a key's creator may now change or rotate it; other managers may revoke it or switch it off (`{"is_active": false}` alone). The creator can always revoke their own key, whatever their role.
- **API keys are capped at their creator's permissions.** Creating, updating or rotating a key requires the actor to hold every scope in the team right now, and a request made with an API key can only hand out scopes that key holds (and needs `team.apikeys.manage` on the key to manage keys at all), so a narrow key can no longer mint or turn itself into a wide one. Every use re-checks the creator's current team role, so demoting a creator also narrows their keys. `apikey.created` records the key that minted a new one.
- **Custom team roles now restrict signed-in users on the inbox and email routes.** `/inboxes`, `/emails`, attachment downloads (including the local `/files` endpoint) and the inbox WebSocket checked team permissions only for API keys, so a member whose custom role lacked `team.inboxes.create`, `team.inboxes.view`/`manage` or `team.emails.view`/`manage` could still create inboxes on the team's domains and read or delete mail. Every caller is now checked against their team role through the permission cache; the inbox list only covers teams whose role grants view. The seeded lead and member roles hold all of these, so nothing changes for them.
- **Invites can no longer hand out team roles the inviter could not grant.** Team assignments on invites, bulk invites and resends (and the legacy `team_id`/`team_role`) go through the same rule as a direct grant: up to the inviter's own team rank, unless their org role holds `org.teams.manage`. A custom role holding only `org.members.invite` could invite a second address as lead of any team.
- **Creating a team with domains needs `org.domains.manage`,** like assigning them afterwards; `org.teams.create` alone was enough.
- **A pending invite no longer survives a team transfer.** Moving a team to another org strips it from pending invites, revoking those that only assigned it, and accepting an invite skips any team outside the invite's org.
- **Direct add no longer enrols arbitrary accounts.** Outside system admins it only reaches users who already share an organization with the actor, and an unknown user id and a user who may not be added get the same answer, so ids cannot be probed. Invite anyone else by email.
- **Mail content stays out of the audit log.** `email.deleted` stored the deleted message's subject in a platform-wide row; it is now recorded under the inbox's org, named by the inbox address, without the subject. Subject, body and preview keys are stripped from every mail audit action.
- **Webhook deliveries run on a bounded pool.** Each delivery started its own goroutine for up to a minute or more, so an SMTP flood into an inbox with slow webhooks could pile them up without limit. At most `defaults.webhook_workers` (16) deliveries run per process and `defaults.webhook_queue_size` (1000) wait; beyond that a delivery is dropped and logged. Shutdown still waits for queued and running deliveries.
- **SSO sign-in codes and session-limit choices are bound to the browser that started the sign-in.** The one-time `/login?sso_code=` code and the `pending_token` from a session-limit conflict could be redeemed by any browser, so an attacker could finish a sign-in to their own account inside a victim's browser (login CSRF) and then read whatever mail the victim's new inboxes received. The server now sets an httpOnly login-binding cookie (`__Host-bb_login_binding` over HTTPS) and stores only its hash with the code or pending login; redeeming without the same cookie fails with `401 login_binding_mismatch`, and a token issued to a non-browser client can never become a cookie session. Linking a provider from the profile (`POST /auth/sso/{provider}/link`) is unchanged.
- **OIDC sign-ins use PKCE (S256) and a nonce.** The ID token must echo the nonce sent with the sign-in, so an authorization code or ID token from another sign-in cannot be injected or replayed. GitHub (plain OAuth2) is unchanged.
- **Accounts without a password must prove a recent sign-in to delete themselves.** SSO-only accounts confirm by typing their email address, and the session must have signed in within `security.reauth_max_age` (default 10m); otherwise `DELETE /auth/me` answers `403 reauth_required` and `POST /auth/sso/{provider}/reauth` sends them through their identity provider again (`prompt=login`, `max_age=0`, `auth_time` checked). A stolen access token or a session left open on a shared machine is no longer enough to destroy the account.
- **Registration no longer reveals which addresses have accounts.** When email verification is required, registering an address that already exists gets the same `201` "check your inbox" answer as a new one (`user: null`, `tokens: null`), and the owner is emailed that someone tried to register, with links to sign in or reset their password. With verification turned off a new account is still signed in at once, so the answers differ; require verification to close this fully.
- **Deleting an organization needs the same proof of identity as deleting your account.** `DELETE /orgs/{orgId}` accepted an empty password from any account with `sso_provider` set, relying on the access token alone, and let a password account that had linked SSO skip its password. Accounts with a password must now give it (400 when missing, 403 when wrong), whether or not SSO is linked; accounts without one must have signed in or re-authenticated on this session within `security.reauth_max_age`, otherwise the answer is `403 reauth_required` with `max_age_seconds`. API keys are refused. `POST /auth/sso/{provider}/reauth` takes an optional `return_to` (`/profile/delete`, the default, or `/settings`; anything else is 400), kept with the server-side state, so the Settings page can send the user through their identity provider and come back to finish. The Settings danger zone asks for a password based on `has_password` instead of `sso_provider`, and offers the re-authentication when the server asks for it.

### Fixed
- **The home page explains why no domain is available.** It told every member to ask an admin for a domain even when one was assigned but its DNS was not verified yet, and showed Add Domain and the setup wizard to members who cannot add domains. The message now says a domain is usable once it is assigned and verified, and the two actions show only with `org.domains.manage`.
- **Invites no longer fail with "domain does not exist" behind restricted DNS.** A resolver error or timeout was reported as a missing domain. Only a definitive answer (no such domain, or no MX and no A/AAAA record) rejects an invite now; resolver failures accept it and log a warning. `defaults.invite_mx_check` sets the mode: `on` (default), `off`, or `strict` to also reject when DNS fails.
- **Resending an invite keeps its team assignments and allowed sign-in methods.** The users tab re-created the invite from email and role, which deleted the original with everything else on it. `POST /orgs/{orgId}/invites/{inviteId}/resend` re-issues the same invite with a new link and expiry, under the same permission checks as creating it.
- **The setup wizard assigns its domain to the team it creates.** The team step said it would, but nothing did, so a fresh install's first team had no usable domain. The assignment is created in the same transaction with the defaults of a normal assignment (full access, assigned by the admin) and becomes usable as soon as the domain's DNS is verified.
- **The setup wizard validates like the endpoints it stands in for.** The domain name is normalised and checked with the domains endpoint's rule, the logo URLs with the org branding rule (https, no credentials) and the org name with the rename rule. Invites get the invite endpoint's address normalisation and role check; an invalid, duplicate or self-addressed invite now fails setup with a clear message instead of being dropped with a log line.
- **Creating an SSO provider works.** The form sent `default_team_id: ""`, which failed to decode, so every create answered 400. The server now reads `null` or `""` as "no default team", and the form sends `null` and only writable fields. Claim-mapping teams are picked from a list instead of typed as IDs.
- **SSO provider updates are validated.** Update stored whatever it was sent, including a plain-http redirect or a missing issuer. Create and update now share one validation, which also checks roles and that every referenced team exists and is not archived, fills in the member role for a claim mapping that names a team without a role (such a mapping did nothing at sign-in), and refuses renaming a provider, whose name keys its linked identities.
- **Org settings save after a system admin sets a quota.** The General tab sent the whole settings object back, and the server refused any request carrying a quota from a non-system-admin, even unchanged, so every save failed. The server now refuses only an actual quota change (or a new `max_inbox_ttl` above the platform maximum), and the tab sends only the fields that were edited.
- **Org TTL overrides and the logo can be cleared.** An emptied TTL field produced a parse error; `""` (or `"inherit"`) now clears the override. An emptied logo was dropped from the request; it is now sent as `""` and removed. An empty organization name is refused.
- **Lists are no longer cut at 20.** A `per_page` above 100 was silently replaced by the default of 20, so pages asking for 200 showed 20 items as the whole list. It is now clamped to 100 everywhere (one shared helper for the handler, services and repositories), and `total`/`total_pages` tell the client to keep paging. The pending-invite and my-domains lists now carry the same envelope.
- **An org admin editing a member no longer renames themselves.** The Users tab saved another member's name and time settings with `PATCH /auth/me`, which updates the caller. An org admin now sees another member's profile read-only and manages what is theirs to manage, the member's org role; only the viewer's own row edits their own profile.
- **The admin user dialog saves every field it shows.** Clearing the session limit sent `null`, which the server read as "no change", and the timezone and date/time formats were never sent. `PATCH /admin/users/{id}` now takes `max_sessions`, `timezone`, `date_format` and `time_format` with explicit clear semantics (absent: unchanged, `null`: back to the platform default), validates them, and records them in the audit entry.
- **Deactivating a member reports what happened to their sessions.** The endpoint already revoked sessions itself, but only when the user belonged to no other organization, and answered with a bare message, so the UI made its own system-admin-only revoke call: org admins always saw a false "sessions could not be revoked" warning, and system admins signed multi-org users out everywhere. The endpoint now returns `expired_inboxes`, `sessions_revoked` and `sessions_status` (`revoked`, `retained` or `failed`), the second call is gone, and the message matches the result. The deactivate action is gated on `org.members.remove`, the permission the endpoint checks.
- **Clearing a team's max inbox TTL works.** The teams page sends `null`, which decoded like an absent field. A `null` team setting now removes the override (TTLs, `attachments_enabled`, and `max_inboxes_per_domain`, which had no way to be cleared).
- **The dashboard no longer opens the platform stats stream for org admins.** Non-system-admins were refused with a 403 the browser cannot see, and the page reconnected every 5 seconds forever; for system admins, platform-wide totals overwrote the organization's numbers. Org cards now show only the org's analytics, and system admins get a separate "Platform - All organizations" section. The server closes a non-admin's stats WebSocket with code 4403, which the client treats as final, and the client backs off and stops on repeated refusals.
- **The dashboard and audit page no longer request the audit log without permission.** Both called `/orgs/{id}/audit` for users without `org.audit.view` (the dashboard itself needs only `org.analytics.view`) and silently dropped the 403. The requests now run only with that permission, and the dashboard hides the activity widget without it.
- **Domain search and status filters cover every page.** They filtered only the 20 rows already loaded, which showed wrong counts and missed matches; they now use the API's `search` and `status` parameters.
- **The domain page lists assigned teams from the domain itself.** It made one request per team and dropped teams the caller could not list.
- **Clearing a team's max inbox TTL sends `null`**, which the API treats as clearing the value, instead of leaving the old limit in place.
- **Opening several tabs at once no longer signs the user out everywhere.** Tabs that refreshed together presented the same refresh cookie twice, and the second was treated as token theft, revoking the whole session (a regression from v1.25.0; browser session restore triggered it too). The server now answers a repeat of a just-rotated refresh token from the same client within `jwt.refresh_reuse_grace` (default 20s, at most 1m, 0 disables) from the session that replaced it, without starting a second chain; a repeat after the window or from another client still revokes the family. The web app also serialises refreshes across tabs with the Web Locks API, falling back to a localStorage lease.
- **A transient error while confirming the session no longer signs the user out of the UI.** A 429, a 5xx or a network blip on `/auth/me` or on the refresh behind it cleared the user and redirected to /login. Only a definitive 401/403 now ends the session; otherwise the app keeps it, retries with backoff and shows a reconnecting notice. Failed org and team fetches no longer surface as unhandled "rate limit exceeded" page errors or send members to onboarding.
- **`/auth/sso-status` reports `enforce_sso` for the caller.** It reflected whichever organization came first on the instance, so on a multi-org instance users saw another org's SSO policy. With a session it now answers for the caller's own organizations; without one it is `false`.
- **The register page's SSO buttons work when the API is on another origin.** They used a relative `/api/v1/...` link that 404ed; they now use the configured API base.
- **The invite page guides an existing account to sign in.** Its "already registered" fallback could never fire; after "Create account & join" it now explains how to finish whether the address is new or already has an account, and the invite is accepted on sign-in.
- **Saved notifications open their inbox.** The inbox id was stored with each notification but `GET /notifications` never returned it, so clicking a saved notification only marked it read while the toast of a live one could open the inbox. The list now carries `inbox_id` (null when none), and clicking a saved notification opens the inbox. An event without an inbox no longer tries to store the zero id.
- **The sessions page marks the right session as current.** It guessed that the most recently used session was this one, so another device that had just refreshed was labelled "Current" (with no revoke button) while this browser could be revoked as an ordinary session. `GET /auth/sessions` now sets `current: true` on the session behind the access token (its `sid`, or its token family after a refresh), the page shows "Sign out" with a warning for it instead of Revoke, and `DELETE /auth/sessions/{id}` on the current session also clears the refresh cookie. The list is `[]` rather than `null` when empty.

### Added
- `defaults.invite_mx_check`, `defaults.webhook_workers` and `defaults.webhook_queue_size` (`BB_DEFAULTS_INVITE_MX_CHECK`, `BB_DEFAULTS_WEBHOOK_WORKERS`, `BB_DEFAULTS_WEBHOOK_QUEUE_SIZE`).
- **`GET /orgs/{orgId}/members/me/teams` returns the caller's role in each team of an org.** The UI had no way to learn a user's team roles, so it could not show team leads the actions the server already allowed them. Archived teams are included and flagged.
- **Navigation follows the permissions you actually have.** The sidebar, the top nav and the command palette are built from the same rules as the API: org permissions, team roles with the explicit org-level `team.*` fallback, and the system-admin bypass. Members with only view access, and team leads with no org-level grants, now see the pages they can use. There is an organization switcher for users in more than one org and a team switcher on team-scoped pages.
- **Team management for team leads.** Teams can be archived, restored and left, and system admins can transfer them to another org. Members can be added and removed in bulk. Domain assignments can be edited (access level, attachments, max inbox TTL), and a Your inboxes tab lists the caller's inboxes in the team. Each action is gated on the team permission or its org fallback, as on the server. `/teams?team=<id>` opens a team directly.
- **Domain bulk actions, verification history and transfer.** Managers can verify or delete many domains at once, with an option to also delete active inboxes and a report of skipped domains. The detail page shows the DNS check history, and system admins can transfer a domain to another org.
- **Platform organization list for system admins** at `/admin/orgs`, with an Open action to switch into any org.
- **Bulk API key revocation** on the API keys page.
- **Server-side audit export** in CSV or JSON. It uses the current filters and warns when the server capped the result at 10,000 rows. The API now exposes the `X-Truncated` header to the browser through CORS.
- **Webhooks show why they were auto-disabled and can be re-enabled.** The reason, the time and the failure count are shown; re-enabling clears them. The page documents how to verify `X-BurnerByte-Signature-V1` with `X-BurnerByte-Timestamp`.
- **Resend verification email.** `POST /auth/resend-verification` (rate limited by `rate_limit.verification_resend`, default 5 an hour per IP, plus a 2-minute per-address cooldown) always gives the same answer. The login page offers it when a sign-in is refused as unverified, the register page on its check-your-inbox step, and the verify-email page when a link is invalid or expired.
- **`has_password` on the user object**, so the profile and delete pages can tell an SSO-only account from a password account that also has SSO linked.

### Changed
- **Members with `org.domains.view` can open the domains pages.** Both pages required `org.domains.manage`, which the API does not need for reading. Add, verify, delete, settings and bulk actions remain manage-only.
- **API key Edit and Rotate are shown only to the key's creator.** Other managers get Deactivate and Revoke, matching the server's creator-only rule for update and rotate.
- **Lists that must be complete are fetched page by page.** Org, team and domain pickers fetched one capped page and silently missed entries past it; they now follow `total_pages`. Tables are paginated by the server.
- **Signing out, revoking one session, the session limit and refresh-token reuse cut off only that session's access tokens.** Access tokens now carry their session's token family (`fam`), and revocation is recorded per family; previously each of these invalidated every access token the user held on every device until it expired. "Sign out everywhere" and password changes are still account-wide. Access tokens issued before this release carry no family and are only covered by account-wide revocations until they expire.
- **`POST /auth/register` returns `user: null` while verification is pending**, for new and existing addresses alike (see Security).
- Migration `000058` adds `rotated_at`, `replaced_by` and `authenticated_at` to `sessions`.

### Notes
- Run migrations before starting the new API: `000058_session_rotation_grace` adds `rotated_at`, `replaced_by` and `authenticated_at` to `sessions`.
- New settings, all with safe defaults: `jwt.refresh_reuse_grace` (20s), `security.reauth_max_age` (10m), `rate_limit.verification_resend`, `defaults.invite_mx_check` (`on`), `defaults.webhook_workers` (16) and `defaults.webhook_queue_size` (1000).
- Access tokens issued before the upgrade carry no token-family claim, so until they expire (within the access-token lifetime) only account-wide sign-outs revoke them.
- `per_page` is now capped at 100 on every list, and `GET /orgs/{orgId}/invites` and `GET /my/domains` return the paginated envelope.

## v1.25.1 (December 2026) — Clean shutdown, keyword/value database URLs and complete migration rollbacks

### Fixed
- **The API waits for its background work on shutdown.** It cancelled the scheduled workers and exited at once, closing the database pool and Redis client under a cleanup pass or DNS recheck still running. It now waits for them, within `server.shutdown_timeout`.
- **Emails, webhook deliveries and domain auto-verification survive a restart's shutdown.** Verification, password-reset, lockout and invite emails, webhook deliveries and the DNS check after adding a domain ran in untracked goroutines and could be cut off mid-way. Both the API and smtpd now wait for them; if the deadline passes they are told to stop, and the number abandoned is logged. A panic in one is logged rather than crashing the process. A webhook delivery cut short by shutdown no longer counts as a failure towards auto-disabling the endpoint.
- **Keyword/value database URLs work.** `DATABASE_URL=host=db user=app dbname=app ...` failed because the default connect timeout was appended as `?connect_timeout=5`. The timeout is now applied after parsing; a `connect_timeout` in the URL or `PGCONNECT_TIMEOUT` still takes precedence. Parse errors no longer quote the URL, and the setup wizard shows host, port and database for this form too. (The golang-migrate CLI used by `make migrate-*` and the compose `migrate` service still needs the `postgres://` form.)
- **Migration rollbacks are complete.**
  - `000036` down restores the NOT NULL constraints on `api_keys`, `webhooks` and `inboxes.created_by`. A column with rows whose creator was deleted is left nullable, with a `NOTICE`, rather than deleting those rows.
  - `000037` down revokes `org.members.role` from the admin role and removes the team `viewer` role, so roles and grants match a fresh install.
  - `000044` down moves platform-level audit rows to `audit_logs_platform_archive` instead of deleting them, and re-applying `000044` restores them.
- The v1.25.0 notes referred to the email-normalisation migration as 59; it is 54.

## v1.25.0 (December 2026) — Security hardening across auth, tenancy, SMTP, storage, frontend and deployment

### Security
- **Next.js 16.3.5 → 16.5.3.** Clears three unauthenticated remote code execution advisories (`next/og`, server actions, `use cache`), an image-optimizer SSRF, a server-action denial of service and several SSG/ISR cache-poisoning and cross-root-param cache leaks. `eslint-config-next` moves with it. `pnpm audit` and `pnpm audit --prod` both report zero advisories: zod is raised to 4.6.7, sharp, source-map-js and semver are floored with `pnpm.overrides`, and the dev toolchain moves to vitest 5, vite 8, `@vitejs/plugin-react` 6, jsdom 31 and shadcn 4 (dropping the vulnerable MCP SDK / express / hono chain). `vite-tsconfig-paths` is replaced by vite's native `resolve.tsconfigPaths`.
- **Nonce-based Content-Security-Policy.** `script-src` was `'self' 'unsafe-inline' 'unsafe-eval'`, which no injected script would be stopped by. `src/proxy.ts` now issues a fresh nonce per request with `'strict-dynamic'`; `'unsafe-eval'` is only sent in development. The policy moved out of `next.config.mjs` into `src/lib/csp.ts`, and pages are now dynamically rendered, which per-request nonces require.
- **The service worker no longer caches API responses.** Authenticated inbox lists were cached by URL, so the next person on a shared browser could be served the previous user's inboxes, and deleted mail lingered. The worker now ignores `/api/` and every cross-origin request, keeps cache-first static assets and a precached offline page, and its new cache version purges what older versions stored. Sign-out also clears Cache Storage and tells the worker to do the same.
- **Open redirects.** `safeRedirect` could be bypassed with `/\evil.com`, `/\t/evil.com`, `%5C` and encoded-slash variants; it now rejects backslashes and control characters and resolves the target with the URL parser, requiring the same origin. The register page followed `?redirect=` without validating it at all.
- **HTML email links** open in a new, unsandboxed tab with `rel="noopener noreferrer"` (the iframe still has no `allow-scripts` or `allow-same-origin`), and the remote-content check now also catches `srcset`, `<link href>`, `@import`, protocol-relative URLs and entity-quoted `url()`, so the "Load images" banner appears whenever something would load.
- **Docker Compose generates its own secrets.** A one-shot `init-secrets` service creates the JWT signing key, the encryption key (for a new database), and the Postgres, Redis and MinIO passwords on first boot, keeps them in a `secrets` volume, and hands them over as files. No secret is in a container's environment, in `docker inspect`, or on a command line: Postgres and MinIO read `*_FILE`, Redis renders its config from the file instead of `--requirepass`, and migrate/api/smtpd read `DATABASE_URL_FILE`, `JWT_SECRET_FILE` and friends. A value set in `.env` always wins and rotates the stored one; `postgres-sync-password` and `redis-sync-password` apply rotations to running servers and to volumes created by older releases.
- **api and smtpd no longer use the MinIO root credential.** `minio-init` creates the bucket, a policy limited to object access in it, and an application user (`MINIO_APP_USER`) bound to that policy.
- **The API warns at startup when Postgres, Redis or MinIO use a published default password** (the development values in `.env.example`, the old Makefile/CI values, image defaults). It warns rather than refuses, because those are the intended values for a local `make docker-infra` stack.
- **The development overlay binds Postgres, Redis and MinIO to 127.0.0.1** instead of every interface.
- **`.dockerignore` excludes `config.yaml`, `.env`/`.env.*` at any depth, `certs/`, `*.pem` and `*.key`**, which the Go builder's `COPY . .` previously baked into a layer.
- **Images are pinned by digest** (golang, alpine, node, postgres, redis, migrate) and **CI actions by commit SHA**; golang-migrate is checksum-verified in CI and govulncheck is pinned. CI runs with a read-only token, scans the api, smtpd and frontend images with Trivy (fixable HIGH/CRITICAL fail the build), and Dependabot keeps all of it current.
- **API keys can no longer become full sessions.** `POST /ws/ticket` minted a WebSocket ticket for any caller, and the general auth middleware accepted `?ticket=` on every route, so an API key could trade itself for a ticket carrying full user (and admin) rights. Tickets are now 256-bit values bound to the issuing JWT session, issued only to JWT sessions, redeemed only on WebSocket upgrades under `/ws`, and re-checked against session revocation and password changes.
- **API keys are bound to their team.** A key could reach every team, org route and inbox its owner could. Keys are now confined to an allow-list of inbox/email routes and to `/orgs/{orgId}/teams/{teamId}` routes of the key's own team; RBAC, inbox, email, attachment and WebSocket checks reject other teams, and keys without a team or scopes are refused.
- **SSO account pre-hijacking.** A provider identity was linked automatically to any existing account with the same address, so a password account squatted on an unverified address kept working after the real owner signed in with SSO. Automatic linking now requires the local account to have a verified address (or no password and no linked identity); otherwise the owner signs in and links from the profile.
- **Unverified provider emails no longer drive provisioning.** Invite matching, domain-mapping provisioning, `allowed_domains` and account creation all require the provider to have verified the address, and an unverified assertion no longer marks a local account verified.
- **`allowed_domains` and `auto_provision` apply to config-file providers and fail closed.** They were read from the database only, and a lookup error skipped the domain check.
- **Login no longer reveals whether an address has an account.** Unknown address, SSO-only account, auth-method-locked account and wrong password get the same error after the same bcrypt work; SSO enforcement, auth-method locks and unverified email are reported only after a correct password.
- **Lockout is per address and IP.** Failures lock only the offending IP out of the address; an account-wide threshold (`lockout.account_max_attempts`) locks every IP that has not signed in successfully within `lockout.trusted_ip_ttl`. Unknown addresses are throttled like real ones, and attackers can no longer lock users out from anywhere.
- **Login CSRF.** `/auth/login`, `/auth/register`, `/auth/login/resolve` and `/auth/sso/exchange` set the refresh cookie and now carry the same Origin check as refresh and logout.
- **Refresh-token rotation race.** Two concurrent refreshes of one token could both succeed and fork the session. Rotation now revokes conditionally; the loser is treated as token reuse, the family is revoked and the revocation published to live access tokens (also on replay of an already-revoked token).
- **Access tokens issued in the same second as a password change** are rejected (millisecond `iat_ms` claim).
- **Request logs no longer contain bearer secrets**: verification and invite tokens in paths, and SSO codes/state, WebSocket tickets and pending-login tokens in queries, are redacted.
- **Cross-org domain-assignment IDOR.** Unassign, AssignDomain, UpdateAssignment and ListAssignments now require both the team and the domain to belong to the URL's org (404 otherwise); the unassign conflict lists only that assignment's inboxes, and creator emails only to callers who may view members.
- **RBAC role cache keyed by scope.** Org and team roles sharing a name (`member`) collided in the permission cache, so an org member could be treated as a member of any team. Lookups are scope-aware, the org fallback in `RequireTeamPermission` requires an explicit `team.*` permission on the org role (migration 53 grants these to the system owner/admin roles), role changes are pushed to every replica over Redis, and role create/update/delete validate their input and run in a transaction.
- **Role escalation.** Granting an org role requires outranking it (owner only by owners); granting a team role is limited to the actor's own team rank unless their org role holds `org.teams.manage`. Removing team members and deactivating org members require outranking the target.
- **Team membership requires org membership**, with a single error for non-members and unknown accounts so the endpoints cannot probe for registered emails.
- **Former members lose access immediately.** Inbox, email, attachment and WebSocket access require that the caller is still in the team holding the inbox's domain; leaving or being removed from a team, deactivation and transfers expire the affected inboxes. Inaccessible resources answer 404, never 403.
- **Team leads can no longer override org-controlled assignment settings** (`access_level`, `attachments_enabled`); TTL settings at every level are validated and capped by the parent max.
- **Webhook stats** are bound to the team; webhook updates validate events. **Invite revocation** is scoped to the org.
- **Domain squatting.** A name held by another org that never verified ownership (TXT), with no assignments or inboxes, is released after `workers.unverified_domain_ttl` (default 7 days). Verified domains stay unique.
- **Quota fields** (`max_domains`, `max_teams`, `max_inboxes_per_domain`, `max_attachment_size_mb`) in org settings are system-admin only.
- **Audit logs no longer store email subjects** for `email.received`.
- **MIME nesting can no longer pin the SMTP server.** A ~1.4 KB message with 30 unclosed nested multiparts cost the parser more than 20 seconds of CPU. A linear pre-scan now rejects nesting deeper than `smtp.max_mime_depth` (10) or more than `smtp.max_mime_parts` (500) parts with `554 5.6.0` before the message is accepted. Parsing then runs in a bounded worker pool with `smtp.parse_timeout`, and a message that overruns is stored as raw text. enmime is upgraded to v2. The fuzz target runs the pre-scan first and asserts that any message it lets through parses within 5 seconds.
- **SMTP protocol limits.** Global (`smtp.max_connections`) and per-IP (`smtp.max_connections_per_ip`) connection caps, plus caps on session lifetime, command count, command and DATA line length, and recipient count. MAIL `SIZE=` is honoured. Values interpolated into replies are stripped of CR/LF, and STARTTLS refuses pipelined plaintext.
- **Webhook signatures cover a timestamp.** `X-BurnerByte-Signature-V1` is an HMAC-SHA256 over `timestamp.body`, with `X-BurnerByte-Timestamp`, so a captured delivery cannot be replayed indefinitely. The legacy body-only header is still sent. Redirects are no longer followed.
- **SSRF guard ranges.** `netguard` now blocks 0.0.0.0/8, multicast, 240.0.0.0/4, broadcast, NAT64, discard-only, ULA, link-local and site-local IPv6, and private IPv4 embedded in 6to4, Teredo and IPv4-compatible addresses.
- **Realtime events carry metadata only.** `email.received` publishes id, addresses, subject, a 200-character preview, size, attachment flag, spam score and timestamps instead of the full body, headers and attachments. Field names are unchanged, so the frontend needs no edits.

### Fixed
- A wrong password (or a spent SSO code, expired reset or verification token) showed "session expired" and cleared the local session; credential endpoints no longer go through the refresh-and-redirect path, so the server's message reaches the form.
- The public `/try` demo redirected anonymous visitors to `/login`; it is public and rendered without app chrome.
- Org admins were bounced off `/dashboard` on a hard load because the role was published before its permissions. Role and permissions are now committed together, stale results for a previously selected org are discarded, and pages wait for a `roleLoaded` flag before permission-based redirects. `fetchOrgs` also keeps the current org in step with the server, so the settings form stops reporting unsaved changes after a save.
- "Deactivate user" reported success even when revoking the user's sessions was refused (it is a platform-admin endpoint); it now warns that the user may stay signed in and says why. Email read toggles, notification actions and the settings autosave surface server errors instead of swallowing them.
- WebSocket reconnects stacked up and leaked sockets, profile updates tore connections down, and a deleted inbox was retried forever. Both live sockets now use capped exponential backoff, ignore events from replaced sockets, stop on terminal close codes or repeated refused handshakes, and wait for the network when offline.
- The inbox page hijacked arrow keys everywhere. Shortcuts now share one guard that skips editable fields, open dialogs and menus, modifier keys and already-handled events, and only claim a key when the selection moves.
- "Sign out & try again" on an invite for a different address now returns to the invite instead of dropping it.
- `pnpm lint` reports zero warnings; the 27 previous warnings were fixed at the cause (derived state instead of effect-synced state, router navigation instead of `window.location.href`, pure renders).
- **`docker compose up` on a clean checkout crash-looped the API**, because compose fell back to a JWT secret the API refuses by design, and the frontend never started. The quick start now really needs no `.env`.
- **Most `.env` settings never reached the containers.** api and smtpd now load `.env` as an optional `env_file`, so `BB_METRICS_TOKEN`, `BB_RATE_LIMIT_TRUSTED_PROXIES`, `BB_SMTP_TLS_*`, `BB_SECURITY_*`, lockout, password policy, mailer and SSO settings apply. Container connection settings stay fixed in `environment:` so host-mode values cannot leak in.
- **The from-source workflow could not connect.** The Makefile and `.env.example` used `postgres:password@` while compose created `burnerbyte/burnerbyte`, `REDIS_URL` had no password for a Redis that requires one, and `JWT_SECRET` was a rejected placeholder. Credentials are now aligned across the Makefile, `.env.example`, `config.example.yaml`, compose and CI; `JWT_SECRET` is empty with generation instructions, and `make dev-env` writes a `.env` with one generated.
- **`make migrate-up` / `migrate-down` ignored `.env`.** They now load it, with the command line and environment taking precedence.
- **`make migrate-test` only exercised migration 1, against `DATABASE_URL`.** It now requires `TEST_DATABASE_URL`, walks every migration up one step at a time verifying the version and round-tripping each step (down 1, up 1), then runs a full down and a full up; CI runs it too.
- **`.env.example` entries such as `BB_SSO_TENANT_ID=   # azure`** were read by Docker Compose as the literal value `# azure`; the comments moved to their own lines.
- The Postgres healthcheck probes TCP, so it no longer reports ready during first-boot initialisation, when only a temporary socket-only server is running.
- **Linking an SSO provider from the profile page works.** It navigated to the public redirect without credentials, so the link was always refused. The new authenticated `POST /auth/sso/{provider}/link` returns the provider URL; `GET /auth/sso/{provider}?intent=link` now returns 400.
- **`security.require_email_verification`** is enforced at registration (no tokens until verified; the register and invite pages say so) and at refresh.
- **Changing your password keeps your current session** and returns a fresh access token; all other sessions are signed out.
- **A session-limit conflict resolved after SSO sign-in** keeps its SSO provider, so auth-method checks on the new session work.
- **Email addresses are normalised** (trimmed, lower-cased) on every write and lookup, including the setup wizard and team member lookup. Migration 54 normalises existing rows (collisions are reported with `NOTICE` and left for an administrator) and adds a case-insensitive unique index when no duplicates remain.
- **Domain-mapping provisioning is atomic.** Identity and memberships were written outside the transaction that created the user and their errors were discarded.
- **Admins can clear an auth-method lock.** The explicit `null` the UI sends for "any method" was indistinguishable from an absent field.
- **Per-endpoint-class rate limits.** Refresh shared the 10/min login bucket, so normal browsing throttled sign-in. New `rate_limit.register`, `session`, `sso` and `token` budgets; the SSO redirect is now limited too.
- Concurrency: inbox quotas, team/domain limits, and last-owner/last-lead checks run in transactions under advisory locks, so concurrent requests cannot overshoot a limit or leave an org without an owner or a team without a lead.
- The domain-level `max_inboxes_per_domain` is enforced (capped by the org quota), a team's limit counts only its own inboxes, and a count failure fails the request instead of skipping the limit. The default inbox TTL is clamped to the effective max.
- The public demo user is exempt from the 50-inbox per-user cap and bounded instead by `demo.max_inboxes` (default 200), expiring its oldest inboxes.
- ExtendTTL rejects non-positive durations and extends stored emails with the inbox. Inbox search escapes LIKE wildcards.
- Org settings persist `renewal_policy` / `renewal_ttl`.
- Accepting an invite as an existing member, duplicate initial members or domains in CreateTeam, and AcceptInvite team assignments no longer abort the transaction; inviting an existing member is rejected. CreateTeam's initial domains must be verified.
- Domain and team transfers expire inboxes and drop Redis keys before removing assignments, all in one transaction.
- Deleting an org keeps its audit history (migration 51: the FK sets `org_id` to NULL and the rows are stamped with the org's id and name); `org.deleted` is recorded as a platform event.
- Custom roles work end to end: membership and invite roles reference the `roles` table by scope instead of fixed CHECK constraints (migration 52), and deleting an assigned role is refused.
- Retention: a `retention` worker purges audit logs (`workers.audit_log_retention`, default 1 year) and webhook delivery logs (`workers.webhook_delivery_retention`, default 30 days).
- Database errors are logged and answered with a generic 500 instead of being echoed to clients.
- **Attachment objects are deleted on every delete path.** A statement-level trigger on `attachments` queues each removed `storage_key` in `storage_deletion_queue` (migration 000055), whichever cascade removed the row: email, inbox, domain, team or organisation. A worker drains the queue with leasing and backoff (`workers.storage_deletion_interval`). An orphan sweeper (`workers.storage_orphan_sweep_interval`, `workers.storage_orphan_min_age`) removes objects that no row references.
- **Oversize DATA no longer desyncs the session.** The terminator is strictly `CRLF.CRLF` and dot-stuffing is removed. Too-large or overlong data is drained before replying `552`/`500`. Bare LF is normalised or rejected according to `smtp.bare_lf_policy`.
- **Accepted mail survives a restart.** Messages are fsynced to `smtp.spool_dir` before the `250` reply. Delivery state is tracked per recipient, and transient failures are retried with backoff. Entries older than `smtp.spool_max_age` move to `failed/`. Delivery is at-least-once.
- **The queue is bounded by bytes.** When `smtp.queue_max_bytes` is reached the server replies `451 4.3.1` instead of accepting mail and dropping it. Duplicate recipients are collapsed. Per-inbox limits (`smtp.max_emails_per_inbox`, `smtp.max_inbox_bytes`) reply `452` at RCPT time.
- **NUL bytes and invalid UTF-8** in inbound text no longer make the insert fail.
- **SPF lookups** have a timeout (`smtp.spf_timeout`) and an LRU/TTL cache (`smtp.spf_cache_size`, `smtp.spf_cache_ttl`). Transient errors are not cached.
- **Webhook retries reach every attempt.** The delivery budget covers every attempt plus its backoff (1s/5s/25s). Failures are counted atomically, and an endpoint is disabled after `defaults.webhook_disable_after` consecutive failures (migration 000056). Re-activating it clears the counter.
- **DNS verification downgrades.** An authoritative NXDOMAIN or missing record now counts as a negative result, while transient resolver errors are ignored. A record is downgraded only after `workers.dns_downgrade_threshold` consecutive negatives (migration 000057), and lookups are bounded by `workers.dns_lookup_timeout`.
- **Outbound mail cannot hang a caller.** The mailer has a dial timeout (`mailer.dial_timeout`), a whole-send deadline (`mailer.send_timeout`) and context cancellation. Invite emails sent in the background no longer inherit the request context.
- **Storage bucket and attachment size limit hot-reload.** A settings change now reaches the attachment service without a restart.

### Added
- **`<NAME>_FILE` variants for every secret-bearing setting**: `DATABASE_URL`, `REDIS_URL`, `JWT_SECRET`, `ENCRYPTION_KEY`, `BB_MINIO_ACCESS_KEY`, `BB_MINIO_SECRET_KEY`, `BB_MAILER_USERNAME`, `BB_MAILER_PASSWORD`, `BB_SSO_CLIENT_SECRET`, `BB_METRICS_TOKEN`. A non-empty `<NAME>` wins; an unreadable file fails startup.
- **`smtpd -healthcheck`**, which requires a 220 greeting from the local listener; the compose service uses it.
- **Optional STARTTLS certificate mount for smtpd**: `SMTPD_TLS_DIR` is mounted read-only at `/certs`.
- A golangci-lint CI job (v2.16.0, built with Go 1.26; only new issues fail), compose-config and shellcheck checks, and `.github/dependabot.yml`.
- Configuration keys for every limit above, with defaults documented in `config.example.yaml` and `.env.example`.
- The README documents webhook signature verification (`VerifyV1`).

### Changed
- The containers' `appuser` has a fixed uid 1000 (the value it already had), since secret files are owned by it.
- MinIO's default root user is `burnerbyte-root`; api and smtpd sign in as `burnerbyte-app`.
- The README quick start and production-hardening sections, `SECURITY.md` and `CONTRIBUTING.md` describe the generated-secrets setup; the documented Go version is 1.26.8 (from `go.mod`), and the version-stamping description matches the Makefile.
- **Upgrading:** the first `up` generates new infrastructure passwords and applies them to existing volumes. It does not generate an encryption key for an existing database, which may hold plaintext secrets; set `ENCRYPTION_KEY` in `.env` and re-save SSO/SMTP/storage settings to encrypt them.

### Note
- The documentation site should be updated for the SSO linking endpoint, the email-verification behaviour, the new `lockout.*` and `rate_limit.*` settings, and the automatic-linking rules.
- Sessions are global, so deactivating a user revokes their sessions only when they belong to no other org.
- `inboxes.domain_assignment_id` cascades on delete, so unassigning with force and transfers remove the expired inbox rows with the assignment.
- The spool falls back to a temporary directory when `smtp.spool_dir` is not writable, and that directory does not survive a restart. Docker Compose deployments get a persistent `smtpd-spool` volume at `/data/spool`; other container deployments should mount a writable volume at the configured path (default `./data/spool`).

## v1.24.0 (September 2026) — Documentation moved out of this repository

### Removed
- **The in-app documentation site, and the MDX behind it.** `/docs` was served by the frontend from 27 MDX files under `web/content/docs`, rendered by Fumadocs. Both the source and the renderer moved out of this repository, and the docs are now published at [burnerbyte.com/docs](https://burnerbyte.com/docs). Co-location is the usual advice and it did not hold here: migration 50 landed in v1.23.0 and left four pages claiming 49 migrations, in this repository, in the same release. What catches that is a check, not proximity — and the site that publishes the docs is where such a check can run. It now does: dead internal links fail its build, every page must carry complete social metadata, and it warns when the docs fall behind a release here. Three other things follow. The install instructions no longer require a running install to read. Every instance shipped a sitemap advertising sixteen `${BASE_URL}/docs/...` URLs that defaulted to `https://burnerbyte.com` and 404'd, so the app already assumed the docs lived there. And two public instances serving `/docs` were two copies of the same pages competing for the same queries.
- **`fumadocs-ui`, `fumadocs-core`, `fumadocs-mdx`, `shiki` and `@types/mdx`** — 298 entries out of `web/pnpm-lock.yaml`. With them go the `/docs` route, the `/api/search` route handler, `lib/source.ts`, `lib/docs-layout.tsx`, `source.config.ts`, `mdx-components.tsx`, the `fumadocs-mdx` `postinstall` step, the `createMDX` wrapper, the `.source` tsconfig alias and two stylesheets imported into `globals.css`.
- **`sitemap.ts` and `robots.ts` no longer claim `/docs`.** Sixteen sitemap entries and two `allow` rules, all for URLs this app does not serve.
- **`.github/workflows/publish-docs.yml`**, which existed to tell the docs site that docs here had changed. Nothing here changes them now.

### Added
- **`DOCS_URL` (`NEXT_PUBLIC_DOCS_URL`)** repoints every "Docs" link in the app, for a deployment with no outbound internet that mirrors the documentation itself. Threaded through `docker-compose.yml`, `Dockerfile.frontend` and `.env.example`. It is a build arg like the other `NEXT_PUBLIC_*` values, so changing it needs a frontend rebuild.

### Changed
- The sidebar, top navigation, footer and landing page open the documentation externally, with an external-link affordance rather than a `next/link` into a route that no longer exists. The command palette's "Documentation" entry is gone; the `/docs` paths are removed from the app shell's public-path list and the onboarding skip list.
- The `.well-known/api-catalog` `service-doc` link points at the published API reference. The OpenAPI document itself is unchanged and still served at `/api/v1/docs/openapi.json`.

### Note
- A behaviour change here and its documentation are now two pull requests in two repositories, and nothing enforces that they land together. That has to be a habit; it is called out in `README.md` and in `web/src/lib/docs-url.ts`.

## v1.23.1 (September 2026) — Zero advisories; the CI allowlist is gone

### Fixed
- **`image-size` 2.0.4 clears the last two advisories**, taking the production dependency tree to zero at every severity. They were recorded as accepted in v1.23.0 on the grounds that no patched release existed — which came from reading the advisory's own empty `patched_versions` field rather than checking whether a newer version had shipped. One had: the tree was pinned at 2.0.2 and 2.0.4 was current. The reasoning that followed (build-time only, no untrusted input) was true but beside the point, because the premise was wrong.
- **The CI vulnerability gate no longer has an allowlist.** It is removed rather than emptied: an exception that outlives its reason silently swallows the next advisory for the same package, and this one would have hidden every future `image-size` finding. Reinstating one is now a deliberate edit with the reasoning written beside it.

## v1.23.0 (September 2026) — Avatars removed; SSO enforced for system admins

### Removed
- **User and team avatars, entirely.** There was never an upload path: both columns held a URL the user typed in, so this frees no storage. What it removes is a feature that did not work and a privacy hole waiting to open. The frontend CSP is `img-src 'self' data: blob:`, so every external avatar was blocked by the browser and the interface fell back to initials — which is what everyone has actually been looking at. `teams.avatar_url` went further: full plumbing through domain, service, validator and repository, and never rendered anywhere. And `users.avatar_url` was unvalidated, unlike the team one, so relaxing the CSP to make it render would have handed every user a tracking pixel aimed at their colleagues — set the avatar to a host you control and collect the IP of every admin who opens the members list. The product blocks remote images in the mail reader for exactly that reason. Migration 50 drops both columns; the domain types, repositories, services, handlers, OpenAPI schema, profile form, admin user form and the SSO `picture`/`avatar_url` claim mapping all go with them.

### Security
- **`security.enforce_sso_for_system_admins`** closes a gap the org-level setting structurally could not reach. `enforce_sso` joins through `org_memberships`, so a system admin who belongs to no organisation was never evaluated and could always sign in with a password — and that is the account that grants `is_system_admin`, transfers teams between orgs and reads every audit trail. The setup wizard also creates its owner with a password before SSO exists at all. Enforcement applies only once the admin has a linked SSO identity, so it cannot lock the last administrator out of their own deployment, and it fails closed if the identity lookup errors, logging the reason rather than returning it.
- **Organisation logos are validated and actually render.** `logo_url` was unvalidated and blocked by the same CSP as avatars, so branding never appeared. It is kept — an admin setting a logo for their own members is a different trust relationship from any user setting an image other members load — but it now requires https, a host, and no embedded credentials, and `img-src` allows `https:` so it displays.

### Fixed
- Two regressions the change surfaced, both caught by the existing suite. Dropping the column shifted every positional argument after `display_name`, so mocks asserting on hardcoded argument indexes were reading `password_changed_at` where they expected `email_verified`. And the SSO email-verified persistence had been riding on a `userRepo.Update` buried inside the avatar block — the identity-lookup path has its own explicit update, which is what the regression test was guarding all along.

## v1.22.0 (September 2026) — Remaining audit items closed; two verification gaps filled

### Corrected
- **Invite tokens were never stored in plaintext.** The v1.21.1 notes listed that as an open finding; it was wrong. Both the insert and the lookup in `OrgRepo` wrap the value in `HashToken`, so the column has always held a SHA-256 digest. The column was named `token`, which is what the review read. Migration 48 renames it to `token_hash`, matching `password_reset_tokens` and `email_verification_tokens`, so the schema stops misleading the next reader.

### Security
- **`X-Forwarded-Proto` now resolves through the trusted-proxy resolver**, alongside the client IP. The rule is deliberately looser, because the two fail in opposite directions: a forged IP picks the caller's own rate-limit bucket and allowlist entry, while a forged scheme only decides whether the refresh cookie carries `Secure` — and claiming HTTPS makes the response more restrictive, not less. Ignoring the header whenever `trusted_proxies` is unset would have stripped `Secure` from every deployment terminating TLS at an unlisted proxy, so an unlisted peer is disbelieved only once a proxy list exists. An existing cookie test caught the stricter first attempt.
- **`?token=` on the WebSocket endpoints is off by default**, behind `security.allow_token_query_param`. The browser client uses the one-time `/ws/ticket` flow and never needed it; it stays available, rather than being deleted, because it is documented for non-browser clients, and enabling it logs why that is a poor idea.
- **`security.require_email_verification`** refuses password logins until the address is confirmed. Off by default, since enabling it on an existing deployment would lock out every account created beforehand. The check runs after the password, never before — answering "verify your email" to a wrong password would confirm the address exists.
- **`metrics.token`** adds an optional bearer credential to `/metrics`. The loopback/private-address gate still rests on the proxy overwriting inbound `X-Forwarded-For` and `X-Real-IP`; a token rests on nothing but itself. Prometheus sends it via `bearer_token`.
- **A same-origin guard on `/auth/refresh` and `/auth/logout`**, the only two endpoints that act on the refresh cookie. Irrelevant under the default `SameSite=Lax` and necessary under `same_site: none`. It checks `Origin` rather than issuing a token, so non-browser clients — which send none — keep working.
- **bcrypt cost moves from 10 to 12**, now safe to raise because the timing-equalising dummy comparison tracks the configured cost instead of being pinned to `DefaultCost`.
- **Migration 49 revokes a user's API keys when the user is deleted.** The foreign key is `ON DELETE SET NULL`, so a key survived with a null owner and `is_active` still true. Authentication always failed closed, so this was never exploitable — the key simply read as live in any inventory built from the table.

### Verification
Both gaps the audit declared out of scope are now covered.
- **`FuzzReadEnvelope`** exercises the MIME parser and the bluemonday chain — the most exposed untrusted surface in the product, since it runs on anything arriving over SMTP before any authentication. 2.5 million executions produced no panic and nothing that survived the sanitiser as a `<script>`. A parse error is a valid outcome; a panic or a hang would take the daemon down for every tenant.
- **A 34-probe cross-tenant sweep** against a live two-tenant instance covered reads, mutations, inbox and message access, and privilege escalation. Every probe returned 403.

### Changed
- Schema counts in the README and the docs corrected to 49 migrations and 8 triggers. Tables (36) and indexes (74) are unchanged — the rename preserved its indexes — and both were re-counted against a live database rather than assumed.

## v1.21.1 (September 2026) — Two findings the audit missed, and one it caused

### Security
- **CSV formula injection in the audit export.** Every field was written raw. `encoding/csv` quotes a value so it parses back as CSV, but a spreadsheet still reads a leading `=`, `+`, `-` or `@` as a formula — and four exported columns carry attacker-supplied text. `user_agent` is the raw request header, so anyone who can reach the API could plant `=HYPERLINK(...)` or a DDE payload and wait for an administrator to open the export. Fields starting with a formula sigil are now prefixed with an apostrophe, discounting leading whitespace so a tab cannot hide the sigil from a reviewer while Excel still parses it.
- **Swagger UI loaded an unpinned CDN bundle.** `swagger-ui-dist@5` from unpkg, a floating major range with no subresource integrity: the CDN served whatever `@5` resolved to at request time, and a compromised release would have executed arbitrary JavaScript on the API's own origin. Pinned to 5.29.0 with SHA-384 integrity on both the script and the stylesheet.

### Fixed
- The API-wide Content-Security-Policy added in v1.21.0 blocked the Swagger UI's own assets, so `/api/v1/docs` rendered an empty page. The policy is narrowed for that single route rather than loosened everywhere: the CDN is permitted only for the two integrity-pinned assets, and `connect-src` stays `'self'`.

## v1.21.0 (September 2026) — Security audit remediation

A full security audit of the repository produced eighteen findings. All are addressed here; two were confirmed exploitable against a running instance before the fix and verified closed after it.

### Security

- **Client-supplied IP headers were trusted unconditionally.** `chi.middleware.RealIP` rewrote `r.RemoteAddr` from `True-Client-IP`, `X-Real-IP` or `X-Forwarded-For` with no trusted-proxy check — chi's own documentation warns against using it without a reverse proxy, and it carries three IP-spoofing advisories. Running second in the global chain, it handed four controls a value the caller chose: `curl -H 'True-Client-IP: 127.0.0.1' /metrics` returned the full Prometheus dump, and rotating the header per request made the login limiter never fire, so credential stuffing and password-reset mail were unbounded. The API-key IP allowlist was bypassable the same way, and the audit trail recorded whatever source IP an attacker named. The rate limiter's own trusted-proxy logic had always been correct; it simply never ran, because `RemoteAddr` was already rewritten. Resolution now happens once in `internal/clientip`, honours `trusted_proxies` (empty by default — trust nothing), and travels in the request context. `RemoteAddr` is left as the kernel reported it.
- **Compose shipped a working default JWT signing key.** At 45 characters it cleared the `len < 32` startup check, so a deployment that never wrote a `.env` ran a signing key published in this repository and anyone could mint a token with `is_system_admin` set — with no symptom. The API now refuses to boot on it, and a drift test reads the placeholders back out of `docker-compose.yml` and `.env.example` so the list cannot fall behind the files.
- **Demoting a system admin took up to 15 minutes to take effect.** The middleware already loaded the user row for the `password_changed_at` check and took `DisplayName` from it, but read `IsSystemAdmin` from the JWT claim. It reads the row.
- **SSO account linking targeted a user ID held in a client cookie.** The public callback linked whichever account `sso_state` named, with no session to check against; anyone able to write that cookie could bind their own identity-provider account to someone else's. Intent and target now live in Redis keyed by the state value, starting a link requires an authenticated session, state is compared in constant time, and consuming it makes the callback single-use.
- **The setup connectivity tests were rebindable.** Both resolved the host, validated the answer, then handed the hostname to the dialer, which resolved it again. `internal/netguard` factors out the pattern `webhook.Dispatcher` already had right — resolve once, reject internal space, dial the validated literal — and both endpoints, the MinIO transport and the webhook paths share it, along with one blocklist that adds carrier-grade NAT, the benchmarking range and IPv4-mapped IPv6. The setup routes also get the rate limiter they were registered without.
- **The inbox WebSocket compared origin hostnames only**, so an allowlist entry of `https://app.example.com` also admitted `http://app.example.com` and any port on it. It compares full origins now, as the notification and admin sockets always did.
- **The email CSP was spliced in before the sender's own `</head>`**, leaving it after anything already there — and a meta CSP only governs what follows it, so a stylesheet higher in the head still fetched and leaked the reader's IP while the interface reported images as blocked. It is prepended.
- **The bcrypt timing equaliser stopped equalising above cost 10.** The dummy hash was pinned to `bcrypt.DefaultCost` while real checks used the configured cost, so raising `password_policy.bcrypt_cost` turned the defence into the user-enumeration oracle it exists to prevent. It is derived from the resolved cost, with a test asserting the two stay equal.
- **Encryption at rest was opt-in and off by default**, writing SSO client secrets, SMTP passwords and storage credentials verbatim into columns named `*_encrypted`. The first-run installer generates a key.
- Smaller items: `LocalFS.ServeFile` refuses keys that escape the storage root (it had no callers, but read like a supported helper); the `/ws/ticket` handler guards its nil dereference; new webhooks must use `https`; the API sets a Content-Security-Policy and, over TLS only, HSTS.

### Dependencies

- **Go: 18 reachable advisories to zero**, confirmed by `govulncheck`. chi v5.3.0, pgx v5.9.2 (SQL injection via dollar-quoted placeholders), x/net v0.55.0 (`html.Parse` XSS and DoS, reached from inbound SMTP — the most exposed untrusted surface the product has), x/text v0.39.0, go-jose v4.1.4 (a panic reachable from an unauthenticated SSO callback), and the toolchain to 1.26.8 for seven standard-library advisories.
- **Frontend: 59 production advisories to two.** Next.js 16.1.6 to 16.3.5 clears two unauthenticated RCEs, three SSRF classes and six middleware/proxy bypasses; `next-intl` and `ua-parser-js` follow; seven transitive packages no direct upgrade reaches are pinned through pnpm overrides. The two that remain are `image-size`, pulled in by Fumadocs to measure images while building the docs: no patched release exists upstream, and its parser only ever sees images committed to this repository, so there is no untrusted input on that path.

### Added

- A fourth CI job runs `govulncheck` and a production-only `pnpm audit`, weekly as well as per-push, failing on high or critical with `image-size` recorded as a documented exception. Dependencies were the last surface that could rot silently between releases — the config, the OpenAPI spec and the docs already have drift guards.
- Regression tests for every confirmed finding, including a suite asserting no header can change the resolved client IP.

### Changed

- Runtime images move from `alpine:3.20` to `3.23`, matching the builder. Every service gets `no-new-privileges`, and the images built here drop all capabilities. Postgres, Redis and MinIO keep theirs: their entrypoints need `CHOWN`/`SETUID`/`SETGID` to drop privileges, and a blanket `cap_drop` put them in a restart loop.
- `eslint-config-next` 16.3 enables the React Compiler rules, which report 18 pre-existing patterns unrelated to this work. They are set to warn, with a comment recording why, rather than failing CI on an unscheduled refactor.

## v1.20.1 (September 2026) — OpenAPI version bump the v1.20.0 release missed

### Fixed
- `openapi.json` still declared `info.version: 1.19.1` after the v1.20.0 release, which `TestOpenAPIVersionIsCurrent` caught on CI. The release recipe in `CONTRIBUTING.md` listed only "update CHANGELOG.md"; the instruction to bump `info.version` lived thirty lines further down in the API-docs section, where nobody cutting a release would be reading. The recipe now carries the step.

## v1.20.0 (September 2026) — Private deployment tooling removed; screenshots recaptured

### Removed
- **`Jenkinsfile`.** It described one specific production deployment rather than a reusable pipeline: `https://burnerbyte.com` hardcoded as the frontend build args, three Jenkins credential IDs named in plain text (`burnerbyte-deploy-host`, `burnerbyte-deploy-key`, `gitlab-ssh-key`), and an `scp`/`ssh` deploy to a maintainer-held host. No contributor could run it, and publishing it mapped the deploy setup for no benefit. GitHub Actions already covers the verification half.
- **`deploy/` (four scripts).** Same problem: `burnerbyte.com` baked into the Caddy site block and the systemd units, `vps-setup.sh` wired to a specific Infisical project, and `hetzner-setup.sh` provider-specific. The two "generic" and "Hetzner" variants had also forked — 195 lines apart after normalising the provider name away — so they were two runbooks, not one script with an option. Docker Compose is the supported deployment path.

### Changed
- The production guide documents deploying with Compose against external Postgres, Redis and S3 instead of listing scripts that no longer exist, and says plainly that reverse proxy, TLS and host hardening are the operator's to configure.
- `docs/index` lists GitHub Actions under CI; `CONTRIBUTING.md` no longer describes a maintainer-only deploy pipeline; the `Makefile` and `docker-compose.yml` comments no longer name Jenkins or the deploy scripts.

### Fixed
- **The screenshot set was incomplete and stale.** The capture script signed in before its loop started, so the landing page and the sign-in screen were never photographed; `home.png` — the generate-an-inbox screen, the product's primary surface — and `settings.png` were captured but referenced from nowhere. Every existing shot also still showed "GitLab" in the footer and `vdev` in the sidebar. All eleven were recaptured against a clean demo instance with the version stamped, and landing, sign-in, home and settings are now wired into the README gallery, the docs gallery and the quick-start walkthrough. Every file in `web/public/screenshots` is referenced, and every reference resolves.

## v1.19.1 (September 2026) — CI fixes found by CI's first real run

### Fixed
- **`pnpm typecheck` failed on any clean checkout.** Fumadocs generates `.source/` at build time and it is gitignored, so `tsc` could not resolve `fumadocs-mdx:collections/server` unless an earlier build had left the directory behind. The script only ever passed locally for that reason — precisely the "works on my machine" gap it was added to catch. A `postinstall` running `fumadocs-mdx` now generates it after every install, fixing CI, fresh clones, and anyone running typecheck before their first build.
- **That postinstall then broke the Docker build**, which had been passing: the frontend deps stage copies the manifest but not the source, so `fumadocs-mdx` ran without `source.config.ts`. The stage now installs with `--ignore-scripts`; it exists only to produce `node_modules`, and the builder stage regenerates `.source` during `pnpm build` as it always did.
- `pnpm/action-setup` could not find `packageManager`, because the pnpm project lives in `web/` rather than the repository root.

### Added
- `workflow_dispatch` on the CI workflow, so the suite can be re-run from the Actions tab without an empty commit.

## v1.19.0 (September 2026) — Migrated to GitHub; public CI

### Changed
- **The canonical home is now `github.com/AmJaradat01/burnerbyte`.** The Go module path follows as `github.com/amjaradat01/burnerbyte` — deliberately all-lowercase, because module paths are case-sensitive and the module proxy encodes uppercase as `!x`. GitHub resolves either case. Rewritten across 119 files; display URLs use the real `AmJaradat01` casing.
- **Platform wording, not just links.** "GitLab" appeared as prose where re-pointing a URL would not have helped: the landing nav and footer render it as UI text from `en.json`, the landing page imported lucide's `Gitlab` icon, the docs sidebar linked it by name, `CONTRIBUTING.md` said "merge request" throughout, and troubleshooting still carried a GitLab-style `/-/issues` path.
- `SECURITY.md` was rewritten rather than re-pointed: GitHub has no confidential issues, so it now describes private vulnerability reporting and what to do when the Security tab is unavailable.
- Jenkins keeps deployment and now clones from GitHub. Its `credentialsId` still reads `gitlab-ssh-key` and needs a GitHub deploy key configured in Jenkins itself — server-side config, not a repository change.

### Added
- **`.github/workflows/ci.yml`** — the project has never had CI a contributor could run, because Jenkins needs maintainer credentials. The workflow runs `go build`, `go vet` and `go test -race` against real Postgres and Redis services, then `pnpm lint`, `pnpm typecheck`, `pnpm test` and `pnpm build`, then `docker compose build` to prove a clean checkout still produces all three images. No secrets, so it runs on forks. Free and unlimited on public repositories.
- A CI status badge in the README.

## v1.18.0 (September 2026) — Moved to github.com/amjaradat01/burnerbyte; brand marks

### Changed
- **The Go module path is now `github.com/amjaradat01/burnerbyte`.** The project moved out of the `burnerbyte` group into a personal namespace. GitLab redirects the old path, so nothing was broken — but the redirect only holds while the old group exists, and a module path should not point at a namespace someone else could later claim. Rewritten across 106 Go files plus `go.mod`, `.golangci.yml`, the Jenkins checkout URL, `package.json`, README, CONTRIBUTING and the docs: 118 files, 279 references.
- `web/public/favicon.svg` used `#4F46E5` (Tailwind's indigo) rather than the product's `#2459E2`, and `web/public/manifest.json` set a warm `#fafaf8` background where the token is the cool `#F8FAFD` — the same warm/cool inversion already corrected in DESIGN.md.

### Added
- Brand marks in `brand/`: a full lockup (the `B` over the wordmark on the indigo tile) for the repo avatar and README, and the `B` alone for the favicon and PWA icon. Two marks rather than one because the wordmark stops being legible below roughly 48px — the same split the product already makes, where the sidebar collapses `BurnerByte` to `B`. `brand/README.md` covers which to use where, the exact tokens, and how to regenerate the PNGs.

## v1.17.1 (September 2026) — About card trimmed; version shows the nearest tag

### Changed
- The About card in Settings → System links the author's name to x.com/AmJaradat01 and drops the License and Source rows — both were already one click away, leaving the two things the card is actually opened for: the version, and who made it.
- **The version badge read `v1.17.0-1-gcc5c815`.** Accurate but noisy: git-flow tags a release on `main` and back-merges into `develop`, so develop permanently sits one commit past its own tag and `git describe` reports the distance and sha. Builds now take the nearest tag, appending `-dirty` when the tree has uncommitted changes so a modified build cannot claim to be a clean release. Jenkins still overrides `VERSION` with the exact tag it was asked to build.

## v1.17.0 (September 2026) — Version stamping in Docker; tighter CI gates

### Fixed
- **Every Docker build reported `dev`** — the sidebar badge read "vdev". Only the Jenkinsfile passed `-ldflags`, and only for the api binary, so the documented primary install path could never report what it was running. Both binaries now take a `VERSION` build arg; `make build` and `make docker-up` derive it from `git describe --tags --always --dirty`. A bare `docker compose up` still reports `dev`, which is accurate for an unstamped source build.
- `cmd/smtpd` had no version variable at all, so a deployed SMTP server could not say what it was. It now has one and logs it at startup.
- **Jenkinsfile:** `bin/smtpd` was built without the version stamp; the migration step was `|| true`, letting the integration suite run against a stale schema and report a missing column as a code fault; the frontend stage ran `pnpm test` but neither `pnpm lint` nor `pnpm typecheck` (which matters — `next build` only typechecks files in its build graph); and the production hostname was hardcoded inline while `NEXT_PUBLIC_SITE_URL` was never set at all.

### Changed
- Jenkins now runs `go vet` and `go test -race`, matching the Makefile, and checks for `golang-migrate` before migrating so a missing tool names itself instead of surfacing as a confusing test failure. **This fails the pipeline if the agent does not have golang-migrate installed.**
- Versioning is documented in `CONTRIBUTING.md` and in the self-hosting monitoring page; neither mentioned it.

## v1.16.1 (September 2026) — Analytics rendering fixes

### Fixed
- **The KPI strip showed eight dashes on a fresh install.** `MetricCard` drew a minus icon and a literal `--` whenever a trend was null; five of the eight metrics pass null unconditionally, and with no history every one of them is null. It now renders nothing, keeping the row's height so the grid does not shift when real trends arrive.
- **The average reference line collided with the date axis.** It was drawn even when the average was zero, putting it exactly on the x-axis with its `Avg: 0` label over the ticks. A zero average is not a comparison worth drawing, so the line is now conditional.
- **An all-zero date range rendered as a row of flat bars** with no explanation; only a literally empty array reached the "No email data for this period" state.

Screenshots in the README and docs were regenerated afterwards, so they show the fixed UI.

## v1.16.0 (September 2026) — Attribution, product screenshots, and a CORS port fix

### Added
- **Screenshots** of nine pages, captured from a real instance with mail actually delivered over SMTP. A hero shot of the inbox reader in the README and on the docs home, a gallery in the README, and per-page shots through the docs.
- **Attribution** in the places people look for it: `LICENSE` names the copyright holder, a new `AUTHORS` file, Maintainer sections in `README.md` and `CONTRIBUTING.md`, and the `author` / `license` / `repository` fields `web/package.json` was missing.
- An **About card** at the foot of Settings → System showing version, licence, author and source link — the one place in the product where attribution belongs. Not in the sidebar, login or app chrome: BurnerByte is self-hosted, so the product UI belongs to whoever deploys it.

### Fixed
- **Setting `FRONTEND_PORT` alone broke CORS.** The API's `FRONTEND_URL` stayed on `localhost:3000` and `BB_CORS_ALLOWED_ORIGINS` derives from it, so changing the frontend port silently blocked every browser request. The frontend build args already fell through `FRONTEND_PORT`/`API_PORT`; the api service environment did not. Both do now, with defaults unchanged.
- `LICENSE` said "Copyright 2024" while the first commit is February 2026.

## v1.15.1 (September 2026) — Documentation navigation and contributor guidance

### Fixed
- **The docs sidebar listed three sections three times each.** Root `meta.json` declared a `---Label---` separator immediately before the folder of the same name, so every section rendered twice; Getting Started, API Reference and Self-Hosting were also nav links, adding a third. The sidebar drops from about twenty rows to ten.
- The docs home had a card duplicating Installation's href with no anchor, an endpoint count still reading "100+", and two descriptions that no longer matched the code (the settings cascade omitted the team tier; storage did not mention the local-filesystem fallback).

### Changed
- `CONTRIBUTING.md` now states that a new config key needs a line in **both** `config.example.yaml` and `.env.example` (tests enforce it in both directions), that a new route needs an OpenAPI entry (`TestOpenAPIMatchesRouter` enforces it), and that a new permission needs its `role_permissions` grants — the omission that had made three email endpoints unreachable.

## v1.15.0 (September 2026) — `team.emails.manage` seeded; documentation fully reconciled with the code

### Fixed
- **Three email endpoints were unreachable with any API key.** `mark-all-read`, mark read/unread and delete-email gate key callers on the scope `team.emails.manage`, but that permission was never seeded — so no key could hold it and all three answered `403`. Session auth was unaffected. Migration `000047` seeds it and grants it to team lead and member. The scope table in `apikey_test.go` claimed `view` where the handlers said `manage`; because it is a static mapping that never exercises a handler, it passed and hid the gap.
- **`config.example.yaml` was missing 16 registered keys and `.env.example` 28**, including the entire auth-cookie and demo-mode groups — which is how the unregistered-key bugs stayed invisible. Both are now exhaustive.
- **The OpenAPI document was missing six real routes** (all three `/try` endpoints, analytics `domain-series` and team `insights`, webhook `stats`) and marked seven public routes as requiring a bearer token, so generated clients demanded auth for endpoints that take none.

### Added
- Three tests keep the config examples honest: every `SetDefault`/`BindEnv` key in `Load()` is compared against `config.example.yaml` and `.env.example` in both directions, and the example file is loaded to prove it still parses.
- Two tests keep the API reference honest: one diffs the OpenAPI document against the router (162 operations across 122 paths, zero missing, zero phantom), one catches `info.version` going stale as it did for nine releases.

### Changed — documentation reconciled with source across all 27 pages
- `realtime.mdx` claimed the notification centre keeps an in-memory list; it is server-backed. Added the 5-connection per-user cap, the origin checks, the inbox socket's 403/410 ownership and expiry checks, and the Redis cross-process bridge — without which nothing explained how mail received by smtpd reaches a socket held by the API.
- `smtp-pipeline.mdx` placed MIME parsing in the worker pool; it happens in the listener before the queue. Added the 16-extension executable blocklist, the sanitize and spam-score steps, the audit entry, and the protocol limits.
- `workers.mdx` omitted that every job runs once at startup, that a zero interval is skipped, that panics are recovered, and that `admin_stats` short-circuits with no clients.
- `production.mdx` called the frontend a static export and advised running "workers on one instance" — there is no leader election and no flag to start an API without them. Object storage was also missing from the minimal environment.
- `dns.mdx` gave an SPF example that can never pass the check, leaving the indicator permanently red. Documented the exact MX match and the preserve-on-lookup-error behaviour.
- `reverse-proxy.mdx` omitted `X-Forwarded-Proto` on the WebSocket block, and neither sample config cleared `True-Client-IP` — which chi's `RealIP` consults first and which the `/metrics` guard and rate limiter both read. Also documented that `NEXT_PUBLIC_*` are build-time inlined, so TLS needs a frontend rebuild.
- The first-run installer was documented only in the README, though a clean checkout boots straight into it; `installation.mdx` is now its home.
- `troubleshooting.mdx` gained "Domain never verifies", the likeliest setup failure.
- Smaller corrections across settings-cascade, domains, emails, inboxes, api-keys and webhooks; README gained the Files group and the missing Auth/Teams/Analytics/Domains rows, and states the exact endpoint count.

Counts re-derived and consistent everywhere: 47 migrations, 36 tables, 74 indexes, 7 triggers, 7 workers, 5 roles, 34 permissions, 27 frontend routes.

## v1.14.1 (September 2026) — Documentation catch-up for v1.14.0

### Changed
- `EXTERNAL_DATABASE_URL` / `EXTERNAL_REDIS_URL` are now in the README's configuration section, not only in `.env.example` and the Docker page, along with an explanation of why database and Redis are the one pair that cannot be configured from inside the app.
- `monitoring.mdx` documents the per-dependency fields `/readyz` returns, not just the aggregate status.
- The `datastores` object on `GET /setup/status` is documented in `installation.mdx` (with its response shape and rationale) and noted in the API reference, including that it is withheld once setup completes.

Re-verified the rest against the tree: 46 migrations, 36 tables, 74 indexes, 7 workers, five built-in roles, all 27 frontend routes covered, and every pinned version matching `go.mod` and `package.json`.

## v1.14.0 (September 2026) — Setup wizard validates the real password policy; managed databases under Docker

### Fixed
- **The setup wizard let you past step 1 with a password the server would reject.** `canNext()` checked only that the field was non-empty, so a policy-violating password was caught four screens later by `POST /setup/complete`, with the whole form still to re-confirm. The wizard now reads the live policy from the public `GET /auth/sso-status` — the same endpoint `/register` uses — gates Next on it, and validates the email shape.
- The wizard's requirement checklist was hardcoded while the policy is admin-configurable, so its hints could disagree with what the server enforced. Both it and the strength meter are now policy-driven, and `/register` has been refactored onto the same `lib/password-policy.ts`; the two surfaces previously carried separate copies of this logic and had already drifted.
- **A managed database could not be used with Docker.** `docker-compose.yml` hardcoded the internal DSN on `api`, `smtpd` and the `migrate` job, so setting `DATABASE_URL` in `.env` was silently ignored and the only route was editing the compose file.

### Added
- `EXTERNAL_DATABASE_URL` and `EXTERNAL_REDIS_URL` point the Docker stack at managed instances; `api`, `smtpd` and the one-shot `migrate` job all honour them, so the schema is applied to the right database. They are deliberately *not* named `DATABASE_URL` / `REDIS_URL`: `.env` is shared with host-mode `make run-api`, where those point at `localhost`, and `localhost` inside a container is the container itself.
- `GET /setup/status` reports the datastore connection targets with credentials stripped, and the wizard shows them above the admin form. Database and Redis are the two settings the wizard cannot change, and nothing previously said where they came from — so there was no way to confirm you were configuring the intended instance rather than a local Postgres left over from an earlier run. The field is withheld once setup completes, matching the `test-*` endpoints.

## v1.13.0 (September 2026) — Config env bindings completed; /docs synced to the code

### Fixed
- **Thirteen more documented `BB_*` variables were silently ignored** — the same viper failure mode fixed for MinIO/SMTP in v1.12.0. `BB_MAILER_{HOST,USERNAME,PASSWORD,FROM}`, all ten `BB_SSO_*`, `BB_RATE_LIMIT_TRUSTED_PROXIES`, `BB_PASSWORD_POLICY_BCRYPT_COST`, `BB_DEFAULTS_{WEBHOOK_MAX_RETRIES,ANALYTICS_DEFAULT_DAYS,TIMEZONE,DATE_FORMAT,TIME_FORMAT}` and `BB_EMAIL_VERIFICATION_TTL` are all registered and reachable now. Nothing crashed before — consumers defended with `<= 0` fallbacks — but an operator configuring the mailer purely from the environment got silence.
- **No domain could verify under Docker.** `BB_SMTP_HOSTNAME` was set on `smtpd` only, but the API is what runs verification, comparing each domain's MX and SPF records against `smtp.hostname` with an exact match. The API ran on the `localhost` default. Now set on both services.
- **The setup wizard's infrastructure panel never worked.** It read `data.postgres` / `data.redis` from `/readyz`, which returned only `{"status":"ok"}`, and it fetched a relative `/readyz` that hit the Next.js server and 404'd. `/readyz` now probes both dependencies without an early return and reports them individually; the frontend gained `API_ORIGIN` for the root-level health endpoints.
- **Service worker threw on every page load.** It passed browser-extension requests to the Cache API, which only accepts http(s), producing an unhandled `Request scheme 'chrome-extension' is unsupported` rejection.
- `shortcut-help.tsx` advertised a `d` "delete selected email" shortcut with no handler anywhere in the app.
- `openapi.json` declared three operations that do not exist: `DELETE` on an org member (only `PATCH` and a deactivate `POST` are registered), plus `/healthz` and `/readyz`, which are served at the root and therefore 404 under the spec's `/api/v1` server entry.

### Changed
- **`/docs` fact-checked against the source across all 27 files** — roughly 100 corrections. 56 endpoint paths were missing the `/api/v1` prefix the router mounts them under. Counts corrected (46 migrations, 74 indexes, 27 pages, 20 handlers, 23 repositories). Genuinely wrong behaviour fixed: webhook retries (3 attempts at 0s/5s/25s, and no retry limit disables a webhook), the `webhook_retry` and `dns_recheck` and `invite_expiry` worker descriptions, the attachment storage path, inbox privacy (a service-layer ownership check, not a repository filter), and the email iframe sandbox. Two copy-paste snippets that would have failed — the `setup_state` SQL used `gen_random_uuid()` against a BOOLEAN singleton key, and an API-key example passed `"90d"` to a Go duration parser with no day unit.
- `frontend/theming.mdx` had four fabricated token values — including a `--background` on hue 75 (warm amber) where the system is hue 265 (cool indigo) — and an entirely invented elevation table. Both now carry the real values from `globals.css`.
- Documented what was missing: auth cookie, demo mode, `BB_CONFIG_PATH`, the `/metrics` access restriction, and i18n (next-intl ships one locale and no routing middleware).
- `DESIGN.md`'s type scale had drifted from `globals.css` (headline 1.75rem/700 against the shipped 2rem/800) and omitted the display and subhead roles.
- `docker-compose.yml` frontend build args now fall through `API_PORT` / `FRONTEND_PORT`, so changing a port no longer leaves the browser bundle calling the old one.

### Added
- `pnpm typecheck` and `make web-test`. `next build` only typechecks files in its build graph, so type errors confined to `*.test.tsx` passed both lint and the image build.

## v1.12.1 (September 2026) — MinIO bucket-creation race

### Fixed
- **api and smtpd could end up on different storage backends.** Both boot at once and both create the bucket on a first run against an empty MinIO; the process that lost that race read `BucketAlreadyOwnedByYou` as a failure and fell back to local-filesystem attachments while its sibling used MinIO, so mail ingested by one was unreadable by the other. The bucket exists and belongs to us, so that response is now treated as success. Genuine failures such as `AccessDenied` still propagate. Latent until `BB_MINIO_*` binding was fixed in v1.12.0 — before that the endpoint was always empty, so nothing reached the create path.

## v1.12.0 (September 2026) — Docker works on a clean checkout; repo prepared for open source

### Fixed
- **The compose stack could not start.** `minio/minio` no longer exists on Docker Hub. Repointed at quay.io, MinIO's official registry, and pinned a release rather than tracking `latest`.
- **The frontend image failed to build.** `pnpm-workspace.yaml` carries the build-script policy but was never copied into the deps stage, so pnpm 10+ aborted with `ERR_PNPM_IGNORED_BUILDS`; the `2>/dev/null || pnpm install` fallback then hid the real error. The workspace file is copied, the fallback is gone, and `packageManager` pins pnpm to the version that produced the lockfile.
- **`BB_MINIO_*` and `BB_SMTP_HOSTNAME` were silently ignored.** Viper's `AutomaticEnv` only populates a nested key it already knows, and neither group was registered. Object storage never engaged under Docker — it fell back to local-filesystem attachments without surfacing an error — and the SMTP greeting went out as `220  ESMTP BurnerByte`, malformed under RFC 5321.
- **`docker compose up` failed on hosts already running Postgres, Redis or MinIO.** Those services are only reached over the compose network, so the base file no longer publishes 5432/6379/9000 on the host.
- **smtpd's local-storage fallback could not write.** The image never created `/data/attachments`, so the fallback failed as a non-root user.

### Added
- `docker-compose.dev.yml`, an overlay that publishes the infrastructure ports for local development; `make docker-infra` uses it.
- A persistent volume for the local attachment fallback, so those files survive a container recreate.
- `make test`, `make docker-logs`, and `make migrate-test-db`.
- `SECURITY.md`, `CODE_OF_CONDUCT.md`, and `.editorconfig`.
- `TestEnvOverridesReachNestedKeys`, guarding the unregistered-viper-key failure mode.

### Changed
- The frontend image moves to the Node 22 LTS line; Node 20 is end-of-life.
- Integration tests now compare `schema_migrations` against `migrations/` and name the fix, instead of failing deep in a query as `column ... does not exist`.
- README rewritten against the source: endpoint paths carry their `/api/v1` prefix, the Notifications, demo and admin groups are documented, `/` and `/try` are listed, the database figures are corrected to 46 migrations / 36 tables / 74 indexes, RBAC is described as the five seeded roles over 33 permissions, and the GitLab CI claim and dead pipeline badge are replaced with the Jenkins reality.
- CHANGELOG backfilled from v1.2.7 to v1.11.2.
- CONTRIBUTING corrected (Go 1.25, `make docker-infra`, golang-migrate) and given a fork-and-merge-request path for outside contributors.
- `installation.mdx` no longer instructs readers to create a `config.yaml` for a `COPY` removed in v1.0.6.
- DESIGN.md badge tokens no longer specify identical background and text colors, and its dark-theme leftovers are gone. PRODUCT.md and DESIGN.md describe the design patterns they reject rather than naming competitors.
- The landing page reads `prefers-reduced-motion` via `useSyncExternalStore` instead of seeding it from an effect, which rendered once with the wrong value and flashed animation at users who asked for none.
- eslint is clean (was 8 errors, 10 warnings).

### Removed
- `Dockerfile.smtpd`, redundant with the multi-stage `smtpd` target.
- Local tooling from version control — `.kiro/` specs, vendored `.agents/` skills, `.impeccable/`, `skills-lock.json`, and the live-deployment test scripts `.gitignore` already intended to exclude. All remain on disk.
- `.mailmap`, which mapped the commit author to an unrelated employer address and changed nothing else, and the stale `rapid` failure corpora.
- The real production IPv4 and IPv6 printed by `deploy/hetzner-setup.sh`; it now reads the addresses off the host it runs on.

## v1.11.2 (July 2026) — Expired-inbox race on the home page

### Fixed
- Handle the race where an inbox expires between the home page listing it and the user opening it, instead of surfacing a dead link.

## v1.11.1 (July 2026) — Webhook validation and stats

### Added
- Delivery stats surfaced on the webhooks list.

### Fixed
- Frontend webhook URL validation now matches what the backend accepts, so valid URLs stop being rejected client-side.

## v1.11.0 (July 2026) — Webhooks as a table

### Changed
- Rebuilt the webhooks page from a card grid into a table-based layout, with the UX improvements that come with scanning rows rather than cards.

## v1.10.3 (July 2026) — Footer position

### Fixed
- Footer now sits consistently between the admin and regular layouts.

## v1.10.2 (July 2026) — DNS record guidance

### Changed
- Domain detail uses a "Host" label with the full domain name and an `@` hint, matching how DNS providers actually label the field.

## v1.10.1 (July 2026) — Domain detail polish

### Fixed
- Hide the verify button once a domain is verified, correct the DNS Name field, and general UX cleanup on the domain detail page.

## v1.10.0 (July 2026) — Teams as a table

### Changed
- Rebuilt the teams list from a card grid into a table-based view.

### Fixed
- Domain detail page polish and unused-import cleanup.

## v1.9.0 (July 2026) — Domains as a table

### Changed
- Rebuilt the domains list from a card grid into a table-based list view.

## v1.8.0 (July 2026) — UX review pass

### Changed
- Dashboard cards, a copy-first inbox layout, an animated address input, and a row-based list treatment, from a full UX review.

## v1.7.0 (July 2026) — Dashboard and analytics polish

### Changed
- Consistency pass across dashboard and analytics surfaces.

### Security
- Fixes carried in the same review; see the commit range for detail.

## v1.6.0 (July 2026) — Analytics enhancement

### Added
- Storage trends, team insights, webhook metrics, and domain drill-down on the analytics dashboard.

## v1.5.0 (July 2026) — UX enhancement batch

### Changed
- Eleven separate UX improvements shipped together across the product surfaces.

## v1.4.7 (July 2026) — Home page i18n

### Changed
- Moved the remaining hardcoded home-page strings into translations.

### Fixed
- Mobile responsive fix on the home page.

## v1.4.6 (July 2026) — Non-admin layout fixes

### Fixed
- Empty space for non-admin users, breadcrumb behavior, and the dashboard redirect.

## v1.4.5 (July 2026) — Address preview

### Added
- Animated address preview, domain chip, keyboard shortcut, and a success pulse on inbox creation.

## v1.4.4 (July 2026) — QuickCreate layout

### Changed
- Redesigned QuickCreate into an inline chips layout and added inbox time display.

## v1.4.3 (July 2026) — Post-login redirect

### Fixed
- Default post-login redirect goes to `/` instead of `/dashboard`.

## v1.4.2 (July 2026) — Home filters

### Changed
- Removed the filter tabs and improved the customize accordion on the home page.

## v1.4.1 (July 2026) — CI fixes

### Fixed
- Resolved CI test failures and health-check timing in the deploy pipeline.

## v1.4.0 (July 2026) — Inbox renewal policy

### Added
- Admin-configurable inbox renewal policy.

## v1.3.4 (July 2026) — Inbox card states

### Changed
- Inbox cards are visually differentiated by state.

## v1.3.3 (July 2026) — TTL validation

### Added
- Client-side TTL validation with inline error messages.

## v1.3.2 (July 2026) — Landing grid heights

### Fixed
- Equal-height cards in the landing lifecycle and capabilities grids.

## v1.3.1 (July 2026) — Expired filter removal

### Removed
- The expired filter tab on the home page — expired inboxes are auto-purged, so the tab was always empty.

## v1.3.0 (July 2026) — Bold pass, second half

### Changed
- Strengthened the remaining page surfaces: inbox, auth, profile, and domain/team cards.

## v1.2.9 (July 2026) — Bold pass, first half

### Changed
- Visual overhaul: typography scale, stronger hierarchy, and more component presence.

## v1.2.8 (July 2026) — Interaction polish

### Added
- `EmptyState` gained an icon prop, a variant system, and visual composition; contextual icons added to every remaining usage.
- Micro-interactions and press feedback on shared components.

### Changed
- Project-wide transition consistency; step-indicator transitions in the wizards; explicit transition timing on auth pages.
- Analytics progress-bar tracks replaced with inline data rows; dashboard card overload reduced; landing hero depth and section variety improved.
- Profile danger zone, connected-accounts hover, and password strength display.

## v1.2.7 (July 2026) — Teams review fixes and profile rebuild

### Changed
- Rebuilt the profile page against the design system, after reverting an earlier redesign attempt.
- Teams: audit severity corrections, migration cleanup, `BulkRemove` optimization, and full test coverage.
- Settings: Demo Mode section and Save button, Object Storage section, About card removed.

### Fixed
- Render-during-render bug in settings, plus an `enforce_sso` safety warning.
- Profile edge cases: initials, alt text, `fetchMe` error handling, and revoke-all logout.
- Connected Accounts only renders when SSO is enabled and providers exist.

### Security
- Block password changes when SSO is enforced.

## v1.2.6 (June 2026) — Setup wizard polish + SMTP timeout fix

### Fixed
- **SMTP test no longer hangs** — added 10-second connection timeout and proper STARTTLS negotiation to `test-smtp`. Previously port 587 connections could hang indefinitely waiting for the TLS upgrade response.

### Changed
- **Removed dead `footer_text` field from branding** — was never stored by the backend or displayed anywhere. Branding step now has only Logo URL with a live preview.
- **Redesigned the review step** — Required/Optional groupings, primary-colored icons for required items, badge labels, admin name + email on separate lines, and an info note explaining what "Complete Setup" does.

## v1.2.5 (June 2026) — Org deletion hardening + branding cleanup

### Added
- **Password confirmation for org deletion** — the Danger Zone now opens a proper confirmation dialog requiring both the org name and the user's password before deleting. Backend enforces password verification via `DELETE /orgs/:id` body.

### Fixed
- **SSO users (including linked accounts) can delete their org** — previously a user who had a password but now logs in via SSO was blocked because the backend required a password they couldn't provide. Now SSO-authenticated users are verified by their active session; pure password users still must provide their password.

### Changed
- **Removed `primary_color` from setup wizard branding** — the color field was unused in the app. Branding step now has only Logo URL and Footer text.
- **Documentation updated** for v1.2.2–v1.2.4 changes: README, architecture, frontend, RBAC, quick-start, and settings-cascade docs all reflect the onboarding gate, empty states, and platform admin decoupling.

## v1.2.4 (June 2026) — Platform administration without an organization

A system admin can now operate the platform without belonging to an organization, instead of being forced into the org-creation wizard. Regular users are still routed through onboarding.

### Changed
- **System admins are exempt from the forced onboarding redirect.** A zero-org admin is guided by empty-state CTAs rather than trapped in `/onboarding`; non-admins are still redirected (they must create or join an org).
- **The sidebar keeps platform surfaces reachable for a no-org admin** — Settings and Audit show even with no organization (the org-scoped items still appear only once an org exists).
- **Settings is decoupled from the org for platform tabs.** Roles, SSO, and System are available to a system admin with no org; General and Users (org-scoped) appear only when an org is selected, and the default tab falls back to System.
- **Audit serves platform scope without an org.** A no-org admin sees platform-level events directly (the org/platform scope toggle appears only when an org is selected).

### Notes
- The org-creation onboarding, invite acceptance, docs, and account pages remain reachable for everyone with no org; org-scoped pages still show the `NoOrgState` "Create organization" CTA.

## v1.2.3 (June 2026) — Webhooks / API keys no-team empty state

Completes the empty-state work on the two team-scoped pages.

### Changed
- **Webhooks and API keys now use a shared `NoTeamState`** empty state when the org has no team, replacing a bespoke inline message. Since the first team auto-selects, "no current team" means the org genuinely has no teams, so the copy now says to create one ("Webhooks/API keys belong to a team. Create your first team to get started.") with a "Go to Teams" action, matching the `NoOrgState` and `EmptyState` patterns.

## v1.2.2 (June 2026) — Force onboarding; no more org dead-ends

Fixes a state where a signed-in user with no organization landed on org-scoped pages that just said "Select an organization first." with no way forward.

### Fixed
- **The onboarding gate is now server-authoritative.** It was gated on a dismissable `bb_onboarding_done` localStorage flag, which could desync from reality: a user with zero organizations but the flag set was never redirected and got stranded on dead-end pages. The redirect to `/onboarding` now fires purely on the real org count (with `/onboarding`, `/invite`, `/setup`, `/docs`, and `/profile` exempt so account, invite, and docs stay reachable).
- **Removed the "Skip setup" button** on the onboarding org step. With the forced gate it only led to a redirect loop / dead-end (you cannot use an org-scoped app with no org).

### Changed
- **Org-scoped nav is hidden until you have an organization**, so the sidebar never advertises pages that cannot work yet.
- **Every org-scoped page now shows a real empty state** (`NoOrgState`) instead of the bare one-liner: a "Create organization" call to action for admins, or guidance to request an invite for everyone else. Applied to domains, teams, audit, analytics, settings, the dashboard, and the domain detail page.

### Notes
- Platform-level admin surfaces are still coupled to having an organization in the UI; decoupling system-admin pages (so an admin can run the platform with no org of their own) is a separate follow-up if wanted.

## v1.2.1 (June 2026) — Design refresh: edge surfaces

Aligns the two surfaces that intentionally live outside the token system to the refreshed palette, so the new look is consistent everywhere.

### Changed
- **Global error boundary** (`global-error.tsx`): its inline palette (it cannot use tokens, since it renders when the layout/CSS may have failed) now uses the cool near-white background, deeper indigo accent, and cool neutrals of the refreshed system, with the softer corner radius.
- **Setup branding "Primary color" placeholder** updated to the new default indigo (`#2459e2`).

### Notes
- A full project sweep confirmed no other off-token shadows or colors remain (the only other literal hex values are Google's official SSO brand colors, which must stay exact). The v1.2.0 token refresh covers every other surface automatically.

## v1.2.0 (June 2026) — Design system refresh (Refined Workshop Bench)

A project-wide visual refresh, done at the token layer so every surface updates cohesively. The "Workshop Bench" identity and all its rules are intact; this is the elevated, more premium execution of it.

### Changed
- **Cohesive cool-neutral ramp.** Surfaces, text, and lines are now all tinted toward the indigo axis (hue 265) at very low chroma, instead of mixing a warm paper (hue 75) with cool text. Cleaner, more deliberate, more premium, and it finally matches what DESIGN.md always described.
- **Real, soft, layered elevation.** Tailwind's `shadow-*` scale is overridden to soft, two-layer shadows tinted to the indigo axis (never flat black), so cards have genuine depth and floating elements separate clearly. Every hardcoded black shadow in the codebase was migrated onto the scale; clickable cards now lift on hover.
- **A deeper, more confident accent.** Primary indigo moves from `oklch(0.55 0.20 260)` to `oklch(0.52 0.215 264)` (also improves white-on-primary contrast). Borders soften (`0.86` → `0.90`) so cards lean on elevation rather than heavy lines.
- **Sharper type hierarchy.** The headline step grows (`1.5rem` → `1.75rem`, tighter tracking) for clearer page presence; the corner radius softens slightly (`0.625rem` → `0.7rem`).

### Notes
- Light-only is preserved; the amber reservation (sidebar active + chart-1), the five-series chart palette, and the semantic colors are unchanged. Token-driven, so no component rewrites were needed beyond migrating shadows and adding hover lifts. DESIGN.md updated to document the refined system.

## v1.1.3 (June 2026) — Settings → System tab cohesion

A product-UI polish pass on the admin System tab, aligning it to the "Workshop Bench" design system so the whole surface reads as one governance panel.

### Changed
- **One section-header vocabulary.** Every section (Platform overview, Platform Settings, About, Service health, Email, Object storage) now uses the same `CardHeader` + icon-chip title + description via a shared `SectionHeading`, replacing three ad-hoc header treatments (headerless, in-card chip, above-card chip). Card padding and rhythm are now consistent across the tab.
- **Service health is one card, not a grid of cards.** The per-service cards became a single divided status list (icon, name, state, latency), removing the implicit nested-card layout; a degraded service now colors its status text, not just an icon.
- **About no longer nests bordered boxes inside a card** (a design-system violation); it is a clean divided definition list. Removed a redundant summary line that restated the stats grid below it. Storage health now shows the correct disk icon.

### Notes
- Presentational only; no API or behavior changes. Tokens-only colors, tabular figures on numerics, status never carried by color alone.

## v1.1.2 (June 2026) — CORS for custom-domain Docker deployments

### Fixed
- **docker-compose now passes CORS origins to the API.** The compose API service never set `BB_CORS_ALLOWED_ORIGINS`, so a deployment on a real domain was stuck at the `http://localhost:3000` default and the browser was blocked by CORS (and WebSocket origin checks) until the operator hand-edited the compose file. It now defaults to `FRONTEND_URL` (so setting your frontend URL is enough) and accepts a comma-separated `CORS_ALLOWED_ORIGINS` override for multiple origins. A test guards that the comma-separated env value parses into the origin list.

## v1.1.1 (June 2026) — Honor BB_CONFIG_PATH on load

### Fixed
- **`config.Load` now reads `BB_CONFIG_PATH`.** The first-run installer writes its `config.yaml` to `BB_CONFIG_PATH` (default `./config.yaml`), but `Load` only searched `.` and `/etc/burnerbyte`, so a custom `BB_CONFIG_PATH` produced a file the next boot never read, leaving the database unconfigured and looping back into the installer. `Load` now uses the explicit file when `BB_CONFIG_PATH` is set (and tolerates it not existing yet on first boot). This also lets operators point at a config file in any location. A round-trip test (installer write to `BB_CONFIG_PATH`, then `config.Load`) guards it.

## v1.1.0 (June 2026) — First-run web installer

Completes the infrastructure-setup work. The database and Redis are hard bootstrap dependencies (the app, and its own setup state, cannot run without them), so they cannot be configured from the in-app setup wizard. This adds the missing piece: a guarded, two-phase boot that configures them from a browser.

### Added
- **First-run web installer (`internal/installer`).** When the API binary starts with no database configured (`DATABASE_URL` unset and no `config.yaml`), it boots into a token-gated installer instead of exiting. It collects the database URL, Redis URL, JWT secret, and optional encryption key; verifies the connections; writes `config.yaml` (0600, secrets included); and re-execs into normal boot (falling back to a clean exit so a restart-policy supervisor starts a fresh, configured process).
- The installer serves a self-contained page (no framework, since nothing else is up yet) with connection testing and one-click secret generation. The write target is `./config.yaml`, overridable with `BB_CONFIG_PATH`.

### Security
- Every installer endpoint is gated by a 256-bit one-time token printed to the server logs (constant-time comparison). An already-configured instance never enters installer mode, so the installer can never repoint a live deployment's datastore. Docker and systemd deployments set `DATABASE_URL` in the environment and skip the installer entirely.

### Notes
- This closes the infrastructure-setup track: read-only health (v1.0.7), runtime mailer editor (v1.0.8), runtime storage editor with cross-process hot-reload (v1.0.9), and now the first-run installer. Database and Redis connection settings remain file/env-based by design; everything else is editable at runtime from the admin UI.

## v1.0.9 (June 2026) — Runtime storage editor with cross-process hot-reload

Object storage (S3/MinIO) can now be edited from the admin UI after setup, and the change is applied live in every process.

### Added
- **`GET` / `PUT /admin/config/storage` and `POST /admin/infra/test-storage` (system admin).** Edit the endpoint, access key, secret key, and TLS at runtime. On save the new config is **verified (connect + bucket) before it is persisted**, so bad credentials are rejected without disturbing the running backend.
- **Cross-process hot-reload.** A new hot-swappable `storage.Manager` wraps the object-storage backend; on save, a reload is broadcast over Redis (`internal/cfgsync`) and **both the API and the SMTP ingest server rebuild their clients live**, so incoming-mail attachments keep landing where the API serves them from. No restart needed.
- An **Object storage (S3/MinIO)** editor in Settings → System, beside the mailer editor and health panel.

### Fixed
- **Storage credentials saved during setup now load at boot.** `config.MinIOConfig` had no JSON tags, so `LoadFromDB`'s unmarshal silently dropped `access_key` / `secret_key` / `use_ssl` (the underscore keys did not case-fold to the Go field names). DB-stored storage configured via the setup wizard loaded with empty credentials, breaking S3 auth. Added the matching JSON tags.
- **The stored `storage` config is now encrypted at rest.** `storage` was missing from the `system_config` encrypted-key set, so the S3 secret key was stored in plaintext; it is now encrypted (backward-compatible with existing plaintext rows).

### Notes
- The bucket is read-only at runtime (changing it would strand existing attachments); set it via `BB_MINIO_BUCKET` at deploy time. DB and Redis connection settings remain env/config-only. Remaining from the infrastructure-setup work: the guarded first-run web installer.

## v1.0.8 (June 2026) — Runtime mailer editor with hot-reload

Outbound SMTP can now be changed after setup, from the admin UI, and the change takes effect immediately.

### Added
- **`GET` / `PUT /admin/config/mailer` (system admin).** Edit host, port, username, password, from-address, and TLS at runtime. Saving persists to the database (password encrypted at rest via the existing `system_config` encryptor) and **hot-reloads the live mailer through `Mailer.Reconfigure`, so no restart is needed**. The mailer is the only sender in the system (the SMTP ingest server receives, it does not send), so there is no cross-process reload to coordinate.
- An **Email (SMTP)** editor in Settings → System: load, edit, save, and test in one place, beside the existing service-health panel.

### Changed
- The password is never returned by the API; `GET` exposes only `has_password`, and an empty password on `PUT` preserves the stored secret.
- `POST /admin/infra/test-smtp` now tests the live mailer config (`Mailer.Config()`), so it reflects unsaved-then-saved edits rather than only the boot-time value.

### Notes
- Storage (S3/MinIO) is next: it is written by both the API and the SMTP ingest server, so its runtime editor needs a cross-process reload signal (and `storage` should be added to the encrypted-config key set, which it is not yet). DB and Redis remain env/config-only by design.

## v1.0.7 (June 2026) — Post-setup SMTP connection test

First slice of the infrastructure-setup work. The admin System tab already shows live Postgres/Redis/MinIO health; this adds the one missing piece, verifying outbound email after setup.

### Added
- **`POST /admin/infra/test-smtp` (system admin).** Opens a connection to the currently configured mailer (authenticating if credentials are set) and reports success, a message, and the round-trip time. It does not send an email. Surfaced as an "Email delivery → Test connection" action in Settings → System, alongside the existing service-health panel.
- Unlike the setup wizard's test (which is unauthenticated and refuses private IPs to prevent SSRF), the admin test dials directly: a system admin is trusted and may legitimately point the mailer at an internal relay. The shared `smtpDialTest` helper is now used by both paths.

### Notes
- This is the read-only / verification half of the infrastructure-setup work. Still planned: a runtime editor + hot-reload for storage and SMTP config (today they are set once during setup and loaded at boot), and a guarded first-run web installer for the DB/Redis bootstrap. DB and Redis connection settings remain env/config-only by design (they are required before the app, and the wizard's own state, can exist).

## v1.0.6 (June 2026) — Docker stack made runnable

Audited the container setup end to end and fixed the issues that prevented `docker compose up` from working on a clean checkout. The Jenkins (binary + systemd) deploy path is unaffected.

### Fixed
- **Image build no longer fails on `COPY config.yaml`.** That file is gitignored and absent on a clean checkout, so every image build broke. Removed from the API, SMTP, and `Dockerfile.smtpd` images; the binaries boot from environment variables (every key has had a registered default since v1.0.3). Mount a file at `/etc/burnerbyte/config.yaml` to override via file instead.
- **API boots under compose.** The compose `JWT_SECRET` default was 23 characters; the API refuses to start below 32, so a clean `docker compose up` crash-looped. The dev default is now a clearly-insecure 46-character placeholder.
- **Schema is now migrated.** Compose had no migration step, so the API ran against an empty database. Added a one-shot `migrate` service (pinned `migrate/migrate:v4.18.3`, the version the deploy scripts use); the API and SMTP server wait for it via `service_completed_successfully`. `up` is idempotent, so re-running the stack is safe.

### Changed
- **API healthcheck** on `/healthz`; the frontend now waits for the API to be healthy before starting.
- **`ENCRYPTION_KEY` is passed through** to the API and SMTP services (previously absent, so SSO/SMTP/storage secrets were always stored in plaintext under Docker). Unified on the unprefixed `ENCRYPTION_KEY` var in `.env.example`.
- **`NEXT_PUBLIC_*` are now frontend build args.** They are inlined into the client bundle at build time, so the previous runtime `environment:` entry had no effect; `API_BASE_URL` / `WS_BASE_URL` / `FRONTEND_URL` now flow through `build.args`.
- **Docs and tooling.** README split into "full stack in Docker" and "local development" paths; added a `make docker-infra` target (infra only); documented `REDIS_PASSWORD`, `SMTP_HOSTNAME`, `WS_BASE_URL`, and `SMTPD_PORT=25` (real inbound mail) in `.env.example`.

### Notes
- The MinIO bucket is auto-created by the app on first boot; the MinIO healthcheck (`mc ready local`) is MinIO's official probe. Base image tags, the `migrate/migrate` tag, and `CGO_ENABLED=0` builds were all verified. Custom-domain deployments still need CORS/WS origins and TLS configured manually.

## v1.0.5 (June 2026) — Onboarding team step fix

### Fixed
- **Onboarding wizard: team creation + domain assignment.** The `POST /orgs/:id/teams` response is wrapped as `{ "team": ... }`, but the wizard read the team ID off the wrapper. The ID came back `undefined`, so the follow-up domain assignment called `/teams/undefined/domains` and failed with a 400, breaking the team step of first-run setup. The client now reads `res.team`. The sibling steps (organization, domain, inbox) return flat objects and were already correct.

## v1.0.4 (June 2026) — Landing motion layer

A restrained, token-based motion pass over the public landing and `/try` surfaces (the marketing surfaces governed by the vendored design-audit skill). The product app UI is unchanged.

### Changed
- **Entrance and scroll-reveal motion.** Above-the-fold hero content now rises in on load with a short stagger; the lifecycle, capabilities, ownership, and closing-CTA sections reveal as they scroll into view. Implemented purely in CSS (an on-load keyframe plus `animation-timeline: view()` for the scroll reveals), so there is no JavaScript scroll listener, no added dependency, no flash of hidden content, and unsupported browsers simply render the static layout.
- **Tactile interaction states.** Primary CTAs press down on `:active` and their arrow nudges right on hover; lifecycle cells and capability rows tint on hover, with capability icons lighting to the brand accent. The deploy terminal in the ownership section gains a blinking cursor.
- **Depth.** A faint dotted datasheet backdrop behind the hero (tinted to the foreground token and masked to fade out) and a subtle brand-tinted veil behind the closing CTA, both well under the accent budget.
- **Accessibility.** Every animation is gated on `prefers-reduced-motion: no-preference` and collapses to the static, fully visible layout under reduced motion. Colors stay on the OKLCH design tokens; no hardcoded values were introduced.

## v1.0.3 (June 2026) — Env-only configuration defaults

Completes the 12-factor boot story started in v1.0.2. Every operational config key now has a sane default registered in code, so the binary runs correctly with secrets in the environment and **no `config.yaml`**, and every `BB_*` override actually applies.

### Fixed
- **JWT lifetimes default to sane values.** Without a config file, `jwt.access_ttl` / `jwt.refresh_ttl` unmarshalled to `0`: login returned `200` with `expires_in: 0` and an access token whose `exp` equalled `iat`, so every subsequent authenticated request was rejected as expired, and the refresh cookie was a session cookie with no `Max-Age`. They now default to `15m` / `168h`.
- **Inbox limits and TTLs default correctly.** `defaults.*` keys (`default_inbox_ttl`, `max_inbox_ttl`, `max_inboxes_per_domain`, `max_domains`, `max_teams`, attachment size, reset/invite/presigned/webhook/analytics TTLs) were `0` in env-only mode, where `0` means "block all inbox creation," not "use the documented value." They now mirror `config.example.yaml`.
- **Security policies on by default.** `password_policy.*`, `lockout.*`, and `rate_limit.*` now default to the documented hardened values (8-char policy with all character classes, 5-attempt lockout for 15m, rate limiting enabled) instead of permissive zero values.
- **Server timeouts, CORS, logging, and metrics** all carry their documented defaults rather than zero/empty.

### Why
viper's `AutomaticEnv` + `Unmarshal` only populates a nested key it already knows about (via `SetDefault`, a config file, or `BindEnv`). An unregistered nested key is silently left at its zero value and its `BB_*` override is ignored. Registering the full default set fixes both the zero-value behavior and env-override pickup.

### Tests
- `TestEnvOnlyDefaults` guards the env-only path: asserts JWT TTLs are non-zero with refresh outlasting access, inbox limits are usable, and policy/server/worker defaults are populated.

## v1.0.2 (June 2026) — Env-only boot

### Fixed
- Boot from an env-only configuration: registered defaults for the database connection pool (`max_open_conns`/`max_idle_conns`/`conn_max_lifetime`) so the pool no longer fails to build at `MaxSize=0`, and for the background-worker intervals so workers no longer log "invalid interval, skipping" and stop.
- `make run-api` / `make run-smtp` now source a local `.env` before `go run`, so `cp .env.example .env` is enough to run the stack locally (the binary itself never auto-loads `.env`).

## v1.0.1 (June 2026) — Landing polish

### Changed
- Reworked the public landing page against an anti-slop design audit: full-height hero on `100dvh`, a focused two-action hero (instead of three), and copy with no em dashes across the rendered UI and i18n catalog.
- Vendored the design-audit skill into the repo (`.agents/skills/taste-skill/`, tracked in `skills-lock.json`) so the landing/marketing surfaces have a repeatable review pass.

## v1.0.0 (June 2026) — First stable release

BurnerByte reaches 1.0: a self-hosted, multi-team temporary email platform that an enterprise security team can adopt and defend. This release consolidates the platform and hardens the core.

### Platform
- Multi-org, multi-team, multi-domain with dynamic RBAC (org owner/admin/member, team lead/member) and per-assignment, per-domain, per-team settings cascades.
- SSO (OIDC/OAuth) with domain-mapping auto-provisioning, invite-only mode with per-invite allowed auth methods, and bulk invites with multi-team assignment.
- Auth lifecycle: per-user auth-method lock, admin-driven migration between password and SSO, and session binding that revokes mismatched sessions on refresh.
- Disposable inboxes with a TTL cascade, real-time delivery, attachments, plus webhooks and API keys for integration.
- Audit logging, analytics that survive email deletion, and a compliance posture built on accountability.

### Highlights in this release
- Inbox search and a status filter (active / expired / all) on the dashboard.
- System-admin platform audit view (`GET /admin/audit`) for org-less events: registration, login, password reset, account deletion, session revocation.
- Reliability: domain DNS rechecks no longer downgrade a verified domain on a transient lookup error; platform-level audit events now persist (they were previously dropped by a NOT NULL `org_id` constraint).
- UI: design-system-aligned SSO provider cards (semantic status badge, copyable redirect URL), consistent empty states across surfaces, and tabular figures on the analytics page.
- Testing: property-based tests for auth lock/migration, domain status/validation, and audit classification; DB-integration tests for analytics persistence, invite flows, and platform audit; a reusable react-query frontend test harness.

### Notes
- Database migrations through `000044` — run `migrate up` on deploy.
- API surface documented in `internal/handler/docs/openapi.json` (now v1.0.0).

## v0.48.3 (May 2026)
- Fix: session revocation race condition — RevokeOldestExceeding uses FOR UPDATE SKIP LOCKED
- Validation: platform settings upper bounds for all numeric fields
- Validation: inbox TTL range validation (0-365 days) for default_inbox_ttl and max_inbox_ttl
- Validation: password_min_length capped at 128, lockout_max_attempts at 100, lockout_duration at 24h
- Validation: max_attachment_size_mb (0-100), max_domains/max_teams (0-10000), max_inboxes_per_domain (0-100000)

## v0.48.2 (May 2026)
- Security: SSO state parameter increased from 128 to 256 bits (OWASP recommendation)
- Security: WebSocket origin validation removes unsafe fallback comparison path
- Validation: setup wizard validates admin email format and DisplayName
- Validation: setup wizard validates invite email format (skips invalid with warning)

## v0.48.1 (May 2026)
- Security: rate limiting added to verify-email endpoint (was unprotected)
- Security: SSOCallback origin validation now accepts all valid CORS origins
- Fix: writeServiceError handles auth lock, unlink, and SSO-only error messages correctly
- Fix: UpdateProfile handler surfaces validation errors instead of generic 500
- Validation: admin UpdateUser now validates DisplayName via auth.ValidateDisplayName
- Audit: added severity/category entries for admin.auth_migrated, admin.auth_method_lock_changed, user.login_session_conflict

## v0.48.0 (May 2026)
- Security: fix timing attack in Login — dummy bcrypt comparison on user-not-found path
- Security: fix DeleteAccount bypass for SSO-only users (now requires re-auth)
- Security: SetAuthMethodLock validates user has required credentials before locking
- Security: Refresh token rotation now carries forward SSOProviderName
- Security: UnlinkSSOIdentity checks AuthMethodLock before allowing unlink
- Fix: createAndProvisionFromMappings wrapped in transaction for atomicity
- Fix: SSOLogin email domain validation uses net/mail.ParseAddress consistently
- Config: configurable bcrypt cost via password_policy.bcrypt_cost
- Config: configurable email verification TTL via email_verification.ttl
- Validation: DisplayName required and capped at 200 characters
- Audit: MigrateToSSO and MigrateToPassword now log auth method changes
- Tracking: LastLoginAt updated on successful Login and SSOLogin
- Refactor: extracted shared enforceSessionLimit, extractEmailDomain, isDomainAllowed helpers

## v0.47.0 (May 2026)
- SSO session conflict dialog: SSO login now shows the same interactive session picker as password login when limit is reached
- SSO callback redirects to login page with pending token instead of silently auto-revoking
- New GET /auth/login/pending-sessions endpoint for fetching session list from pending token
- PendingLoginStore.Peek() for non-consuming token reads (SSO redirect flow)
- ua-parser-js integration: accurate browser, OS, and device type detection in session displays
- Device-type icons (desktop/mobile/tablet) in SessionConflictDialog and Sessions page
- Falls back to auto-revoke if Redis unavailable during SSO conflict detection

## v0.46.0 (April 2026)
- Session conflict resolution: interactive dialog when login hits session limit
- Two-phase login flow: 409 Conflict with pending token + active sessions list
- User picks which session to revoke via dialog, or cancels to keep all sessions
- POST /auth/login/resolve endpoint to complete login after user's choice
- PendingLoginStore: Redis-backed, single-use tokens with 5-min TTL
- SSO login retains auto-revoke behavior unchanged
- Race condition handling with fresh pending tokens on concurrent logins
- Frontend SessionConflictDialog with device info, IP, last active time
- Docs: removed outdated BUILDPLAN.md, TODO.md, web/README.md
- Docs: synced MDX docs with session limits config and conflict resolution API
- Fix: revocation cache now marked on all session revocation paths (user, admin, bulk)
- Fix: Redis fallback in Login() — auto-revokes oldest session when Redis is unavailable
- Fix: OpenAPI spec updated with /auth/login/resolve endpoint and 409 schemas

## v0.45.0 (April 2026)
- Session limits: configurable max active sessions per user (platform default + per-user override)
- Migration 000042: nullable max_sessions column on users table
- Admin platform settings: max_sessions_per_user (1-100, default 5)
- Admin user management: per-user session limit override
- Best-effort enforcement: oldest sessions auto-revoked on login when limit exceeded
- Immediate session invalidation: Redis-based revocation cache rejects old access tokens instantly
- Frontend: Session Limits section in Platform Settings, Session Limit field in User Detail Dialog
- Fix: LoadFromDB now restores all platform settings (max_sessions_per_user, inbox TTLs, quotas) from DB on restart

## v0.24.x (April 2026)
- Domains page: 6 UI enhancements (bulk actions, sort/filter, DNS copy, health indicator)
- Infrastructure: graceful shutdown, SMTP DATA timeout, chart gap filling
- RBAC page guards on admin-only pages
- Role-appropriate dashboard for members vs admins
- Persistent notifications with DB storage (migration 027-028)
- Real-time email notifications via Redis pub/sub bridge
- Single-org enforcement (4-layer protection)
- Premium auth pages (two-column layout, password strength, confirm password)
- Timezone/date-format user preferences (migration 026)

## v0.21.x-v0.22.x (April 2026)
- Neutral slate theme with orange accents
- Design system alignment (typography, shadows, transitions)
- All audit records enriched with metadata (35 actions)
- API key scope enforcement
- Analytics: top sender domains, UUID validation, error propagation

## v0.18.x-v0.20.x (April 2026)
- Full CRUD for Roles & Permissions
- Comprehensive audit logging (12 new actions)
- Auth page header/footer
- Setup TOCTOU race condition fix
- Unified UI elements across all pages
- Domain detail two-column layout
- All-time inbox counter per domain (migration 025)

## v0.9.8-v0.17.x (April 2026)
- Routing & auth fixes (redirect loops, invite acceptance)
- Security hardening (15 fixes: SSO, SSRF, bcrypt, rate limiting)
- Admin users management
- Dynamic RBAC with permissions tables (migration 024)
- AES-256-GCM encryption for sensitive config
- Enhanced notification center and command palette
- MDX documentation sync

## v0.1.0-v0.9.7 (Feb-Mar 2026)
- Initial platform: Go backend (chi, pgx, Redis)
- Next.js 16 frontend with shadcn/ui
- SMTP inbound server
- Domain management with DNS verification
- Team-based organization with RBAC
- Webhook system with retry
- API key authentication
- Real-time WebSocket inbox updates
