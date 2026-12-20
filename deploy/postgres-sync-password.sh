#!/bin/sh
# Makes the database role's password match the secrets volume.
#
# POSTGRES_PASSWORD_FILE only takes effect when the data directory is first
# initialised. Without this job, a volume created by an older release (with the
# old "burnerbyte" fallback) or a password changed in .env afterwards would
# leave api, smtpd and migrate unable to log in. It connects over the shared
# unix socket, where the official image trusts local connections, so it needs
# no old password, and it is idempotent.
set -eu

LOG_TAG=postgres-sync-password
# shellcheck source=deploy/lib.sh
. "$(dirname "$0")/lib.sh"

: "${POSTGRES_USER:=burnerbyte}"
: "${POSTGRES_DB:=burnerbyte}"
: "${POSTGRES_PASSWORD_FILE:=/run/secrets/burnerbyte/postgres_password}"
: "${PGSOCKET_DIR:=/var/run/postgresql}"

password=$(read_secret "$POSTGRES_PASSWORD_FILE")

# The password travels as a psql variable on stdin-fed SQL, quoted by psql
# itself (:'pw'), so no value can break out of the literal.
printf '%s\n' 'ALTER ROLE :"role" WITH PASSWORD :'"'"'pw'"'"';' |
	psql -X -q -v ON_ERROR_STOP=1 \
		-h "$PGSOCKET_DIR" -U "$POSTGRES_USER" -d "$POSTGRES_DB" \
		-v role="$POSTGRES_USER" -v pw="$password" >/dev/null

log "password for role $POSTGRES_USER is in sync"
