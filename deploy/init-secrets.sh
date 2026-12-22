#!/bin/sh
# init-secrets — first-boot secret generation for the docker-compose stack.
#
# Runs as a one-shot service before everything else. For each secret it
#
#   1. writes the value from the environment, if the operator set one in .env
#      (so .env always wins, and changing it there rotates the secret);
#   2. otherwise keeps the value already in the secrets volume;
#   3. otherwise generates one from /dev/urandom.
#
# Consumers never see a secret in their environment: postgres, minio and the
# api/smtpd read *_FILE paths, redis renders its config from the file. Values
# are never logged.
#
# The encryption key is the one exception to (3): enabling encryption on a
# database that already holds plaintext SSO secrets would make them
# undecryptable, so a key is generated only for a brand-new database.
set -eu

LOG_TAG=init-secrets
# shellcheck source=deploy/lib.sh
. "$(dirname "$0")/lib.sh"

SECRETS_DIR=${SECRETS_DIR:-/run/secrets/burnerbyte}
# The database volumes, mounted read-only, to tell a fresh install from an
# upgrade: pgdata from 1.27 and earlier (data at its root) and postgres-data
# from 1.28 (data under <major>/docker).
PGDATA_PROBE=${PGDATA_PROBE:-/probe/pgdata}
PGROOT_PROBE=${PGROOT_PROBE:-/probe/postgres}
# Owners of the files. api/smtpd run as appuser (uid 1000, Dockerfile); the
# postgres image's entrypoint re-reads POSTGRES_PASSWORD_FILE after dropping to
# the postgres user (uid 70 in the alpine image). Everything else is read as
# root by its consumer.
APP_UID=${APP_UID:-1000}
POSTGRES_UID=${POSTGRES_UID:-70}

POSTGRES_USER=${POSTGRES_USER:-burnerbyte}
POSTGRES_DB=${POSTGRES_DB:-burnerbyte}

umask 077
mkdir -p "$SECRETS_DIR"
# Traversable so each consumer can reach its own 0400 file; listing reveals
# only names.
chmod 0755 "$SECRETS_DIR"

rand_hex() {
	od -An -v -tx1 -N"$1" /dev/urandom | tr -d ' \n'
}

# put FILE VALUE OWNER — atomically replace FILE with VALUE, mode 0400.
put() {
	_tmp="$1.tmp.$$"
	printf '%s' "$2" >"$_tmp"
	chown "$3" "$_tmp"
	chmod 0400 "$_tmp"
	mv -f "$_tmp" "$1"
}

# resolve NAME OVERRIDE BYTES OWNER — apply the precedence described above.
# Prints nothing; sets RESOLVED to the final value.
resolve() {
	_file="$SECRETS_DIR/$1"
	if [ -n "$2" ]; then
		if [ -f "$_file" ] && [ "$(cat "$_file")" = "$2" ]; then
			log "$1: from environment (unchanged)"
		else
			# Keep the outgoing value so services that cannot be re-keyed
			# from a file at start-up alone (a running redis, minio's root
			# login) can still be reached once to apply the new one.
			if [ -s "$_file" ]; then
				put "$_file.previous" "$(cat "$_file")" 0
				log "$1: from environment (rotated)"
			else
				log "$1: from environment"
			fi
			put "$_file" "$2" "$4"
		fi
		RESOLVED=$2
	elif [ -s "$_file" ]; then
		chown "$4" "$_file"
		chmod 0400 "$_file"
		RESOLVED=$(cat "$_file")
		log "$1: kept existing"
	else
		RESOLVED=$(rand_hex "$3")
		put "$_file" "$RESOLVED" "$4"
		log "$1: generated"
	fi
}

existing_database() {
	[ -n "${EXTERNAL_DATABASE_URL:-}" ] && return 0
	[ -f "$PGDATA_PROBE/PG_VERSION" ] && return 0
	for _v in "$PGROOT_PROBE"/*/docker/PG_VERSION; do
		[ -f "$_v" ] && return 0
	done
	return 1
}

# ── Application secrets ──
resolve jwt_secret "${JWT_SECRET:-}" 32 "$APP_UID"

enc_file="$SECRETS_DIR/encryption_key"
if [ -n "${ENCRYPTION_KEY:-}" ]; then
	resolve encryption_key "$ENCRYPTION_KEY" 32 "$APP_UID"
elif [ -f "$enc_file" ]; then
	# Present, possibly deliberately empty from an earlier upgrade run.
	chown "$APP_UID" "$enc_file"
	chmod 0400 "$enc_file"
	if [ -s "$enc_file" ]; then
		log "encryption_key: kept existing"
	else
		log "encryption_key: not set — SSO, SMTP and storage secrets and webhook signing secrets are stored UNENCRYPTED; set ENCRYPTION_KEY in .env (openssl rand -hex 32)"
	fi
elif existing_database; then
	put "$enc_file" "" "$APP_UID"
	log "encryption_key: NOT generated — this database predates init-secrets and may hold plaintext secrets that a new key could not read."
	log "encryption_key: set ENCRYPTION_KEY in .env (openssl rand -hex 32) and re-save SSO/SMTP/storage settings to encrypt them"
else
	resolve encryption_key "" 32 "$APP_UID"
fi

# ── Infrastructure credentials ──
resolve postgres_password "${POSTGRES_PASSWORD:-}" 24 "$POSTGRES_UID"
pg_password=$RESOLVED
resolve redis_password "${REDIS_PASSWORD:-}" 24 0
redis_password=$RESOLVED
# MinIO requires at least 8 characters for both secrets.
resolve minio_root_password "${MINIO_ROOT_PASSWORD:-}" 24 0
[ "${#RESOLVED}" -ge 8 ] || die "MINIO_ROOT_PASSWORD must be at least 8 characters"
resolve minio_app_password "${MINIO_APP_PASSWORD:-}" 24 "$APP_UID"
[ "${#RESOLVED}" -ge 8 ] || die "MINIO_APP_PASSWORD must be at least 8 characters"

# ── Connection strings for api, smtpd and migrate ──
# Rebuilt every run so they always match the passwords above. An external
# database or Redis replaces the bundled one entirely.
if [ -n "${EXTERNAL_DATABASE_URL:-}" ]; then
	database_url=$EXTERNAL_DATABASE_URL
	log "database_url: EXTERNAL_DATABASE_URL"
else
	database_url="postgres://$(urlencode "$POSTGRES_USER"):$(urlencode "$pg_password")@postgres:5432/$(urlencode "$POSTGRES_DB")?sslmode=disable"
	log "database_url: bundled postgres"
fi
put "$SECRETS_DIR/database_url" "$database_url" "$APP_UID"

if [ -n "${EXTERNAL_REDIS_URL:-}" ]; then
	redis_url=$EXTERNAL_REDIS_URL
	log "redis_url: EXTERNAL_REDIS_URL"
else
	redis_url="redis://:$(urlencode "$redis_password")@redis:6379/0"
	log "redis_url: bundled redis"
fi
put "$SECRETS_DIR/redis_url" "$redis_url" "$APP_UID"

log "secrets ready in $SECRETS_DIR"
