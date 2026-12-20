#!/bin/sh
# Applies a rotated Redis password to the running server.
#
# redis renders its password from the secrets volume only when its container
# starts, and compose does not recreate a running container just because
# init-secrets rewrote a file. Without this job, changing REDIS_PASSWORD in
# .env would leave redis on the old password and api/smtpd (which read the new
# one) locked out until someone restarted redis by hand.
#
# If the current password already works there is nothing to do. Otherwise the
# previous one (kept by init-secrets as redis_password.previous) is used once to
# CONFIG SET the new password. The value is fed to redis-cli on stdin (-x) and
# authentication goes through REDISCLI_AUTH, so neither appears on a command
# line. A later restart of redis picks the new password up from the file.
set -eu

LOG_TAG=redis-sync-password
# shellcheck source=deploy/lib.sh
. "$(dirname "$0")/lib.sh"

: "${REDIS_HOST:=redis}"
: "${REDIS_PASSWORD_FILE:=/run/secrets/burnerbyte/redis_password}"
previous_file="$REDIS_PASSWORD_FILE.previous"

current=$(read_secret "$REDIS_PASSWORD_FILE")

auth_ok() {
	[ "$(REDISCLI_AUTH="$1" redis-cli -h "$REDIS_HOST" ping 2>/dev/null)" = "PONG" ]
}

if auth_ok "$current"; then
	log "password is in sync"
	exit 0
fi

[ -s "$previous_file" ] || die "redis rejects the current password and no previous password is recorded; restart redis (docker compose up -d --force-recreate redis)"
previous=$(read_secret "$previous_file")
auth_ok "$previous" || die "redis rejects both the current and the previous password; restart redis (docker compose up -d --force-recreate redis)"

printf '%s' "$current" | REDISCLI_AUTH="$previous" redis-cli -h "$REDIS_HOST" -x CONFIG SET requirepass >/dev/null
auth_ok "$current" || die "CONFIG SET requirepass did not take effect"
log "rotated the running server to the new password"
