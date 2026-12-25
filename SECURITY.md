# Security Policy

## Supported versions

Security fixes land on the latest release. If you are running an older tag,
upgrade before reporting — the issue may already be fixed.

## Reporting a vulnerability

**Please do not open a public issue for a security problem.**

Use GitHub's private vulnerability reporting:

1. Go to the **Security** tab on the repository.
2. Choose **Report a vulnerability**.

That opens a private advisory visible only to you and the maintainer. If the tab
is not available to you, open a normal issue saying only that you have a
security report — with no detail — and you will be invited to a private
advisory.

Include as much of the following as you can:

- What the issue is and which component is affected (`cmd/api`, `cmd/smtpd`,
  the frontend, a migration, the Docker setup).
- The version or commit you tested against.
- Steps to reproduce, ideally a minimal request sequence or script.
- What an attacker gains — data read, privilege escalated, availability lost.

You can expect an acknowledgement within a few days and a status update as the
fix progresses. Please give us a reasonable window to ship a fix before
disclosing publicly.

## Scope

In scope: authentication and session handling, the RBAC permission model,
tenant isolation between organizations and teams, inbox access control, SMTP
ingest handling, webhook signing, API key scoping, encryption of stored
secrets, and injection or traversal issues anywhere in the codebase.

Out of scope: findings that require a misconfigured deployment the project
documents against — notably running with a published `JWT_SECRET` (the API
refuses to start on the ones in this repository), an unset `ENCRYPTION_KEY`, the
development infrastructure credentials from `.env.example` (the API logs a
warning when it detects them), an exposed `/metrics` endpoint, or infrastructure
ports published to a public interface. The Docker Compose stack generates its
own secrets on first boot, so none of these apply to it unless an operator sets
them.

## Hardening a deployment

With Docker Compose, the `init-secrets` service generates the JWT signing key,
the encryption key (for a new database), and the Postgres, Redis and MinIO
passwords on first boot, and the services read them from files rather than
their environment. api and smtpd use a MinIO user limited to the attachments
bucket, not the root credential. Before exposing BurnerByte to a network:

- Do not reuse the development credentials in `.env.example`: delete them from
  `.env` so they are generated, or set your own.
- Outside Compose, set `JWT_SECRET` to at least 32 random bytes
  (`openssl rand -hex 32`) and set `ENCRYPTION_KEY`; without it, SSO client
  secrets and SMTP and storage credentials are stored unencrypted. Prefer the
  `<NAME>_FILE` variants with your platform's secret store.
- Back up the Compose `secrets` volume with the database; losing the
  encryption key makes stored credentials unreadable.
- Use `sslmode=require` or `verify-full` in `EXTERNAL_DATABASE_URL` /
  `DATABASE_URL` for any database reached over a network.
- Terminate TLS in front of the API and frontend, set `CORS_ALLOWED_ORIGINS`
  to your real origins and `BB_RATE_LIMIT_TRUSTED_PROXIES` to your proxy.
- Set `BB_METRICS_TOKEN`, and enable STARTTLS for smtpd (`SMTPD_TLS_DIR`,
  `BB_SMTP_TLS_CERT`, `BB_SMTP_TLS_KEY`).
- Keep Postgres, Redis and MinIO off public interfaces. The base
  `docker-compose.yml` publishes no host ports for them, and the development
  overlay binds them to 127.0.0.1.

The [security guide](https://burnerbyte.com/docs/self-hosting/security/)
covers this in more detail.
