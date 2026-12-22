#!/bin/sh
# Refuses to start the bundled postgres on data from another major version.
#
# Releases up to 1.27 kept PostgreSQL 16 data at the root of the `pgdata`
# volume. From 1.28 the server is PostgreSQL 19 and its data lives in the
# `postgres-data` volume, under <major>/docker as the official image lays it
# out. A data directory is tied to the major version that created it, and
# without this check an existing install would either start an empty database
# next to its real one or, had the old volume been mounted, crash-loop with
# "database files are incompatible with server".
#
# Runs as the postgres user of the image (uid 70) with both volumes mounted
# read-only, and exits non-zero with instructions, so `docker compose up`
# stops before postgres starts.
set -eu

LOG_TAG=postgres-preflight
# shellcheck source=deploy/lib.sh
. "$(dirname "$0")/lib.sh"

# PG_MAJOR is set by the official image this job runs from, the same image as
# the postgres service.
: "${PG_MAJOR:?PG_MAJOR is not set; run this from the postgres image}"
: "${PGROOT:=/var/lib/postgresql}"
: "${LEGACY_PGDATA:=/legacy/pgdata}"

if [ -n "${EXTERNAL_DATABASE_URL:-}" ]; then
	log "EXTERNAL_DATABASE_URL is set; the bundled postgres is not used, nothing to check"
	exit 0
fi

if [ -s "$PGROOT/$PG_MAJOR/docker/PG_VERSION" ]; then
	if [ -s "$LEGACY_PGDATA/PG_VERSION" ]; then
		log "PostgreSQL $PG_MAJOR data found. The pre-1.28 volume (pgdata) is still present;"
		log "remove it once you no longer need it for a rollback (see UPGRADING.md)."
	else
		log "PostgreSQL $PG_MAJOR data found"
	fi
	exit 0
fi

found=
if [ -s "$LEGACY_PGDATA/PG_VERSION" ]; then
	found="PostgreSQL $(cat "$LEGACY_PGDATA/PG_VERSION") in the pgdata volume (BurnerByte 1.27 and earlier)"
fi
for f in "$PGROOT"/*/docker/PG_VERSION; do
	[ -s "$f" ] || continue
	v=$(cat "$f")
	found="${found:+$found; }PostgreSQL $v in the postgres-data volume"
done

if [ -z "$found" ]; then
	log "no existing data; postgres will initialise a new PostgreSQL $PG_MAJOR cluster"
	exit 0
fi

cat >&2 <<EOF
[$LOG_TAG] ************************************************************************
[$LOG_TAG] This release runs PostgreSQL $PG_MAJOR, but the existing database is
[$LOG_TAG]   $found.
[$LOG_TAG] PostgreSQL cannot open a data directory from another major version, so
[$LOG_TAG] postgres has not been started and nothing has been changed.
[$LOG_TAG]
[$LOG_TAG] Upgrade the data first. From the repository directory:
[$LOG_TAG]   scripts/upgrade-postgres.sh
[$LOG_TAG] It stops the app, dumps the old cluster with the old server, restores it
[$LOG_TAG] into PostgreSQL $PG_MAJOR in a new volume and checks every table's row
[$LOG_TAG] count. The old volume is left untouched for a rollback.
[$LOG_TAG] See UPGRADING.md for details, or check out the previous release to keep
[$LOG_TAG] running on the old version for now.
[$LOG_TAG] ************************************************************************
EOF
exit 1
