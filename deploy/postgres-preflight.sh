#!/bin/sh
# Refuses to start the bundled postgres on data from another major version,
# on an unfinished upgrade, or on an upgraded copy that is older than the data
# it was copied from.
#
# Releases up to 1.27 kept PostgreSQL 16 data at the root of the `pgdata`
# volume. From 1.28 the server is PostgreSQL 19 and its data lives in the
# `postgres-data` volume, under <major>/docker as the official image lays it
# out. A data directory is tied to the major version that created it, and
# without this check an existing install would either start an empty database
# next to its real one or, had the old volume been mounted, crash-loop with
# "database files are incompatible with server".
#
# scripts/upgrade-postgres.sh copies pgdata into postgres-data and records, in
# postgres-data/upgraded-from-pgdata, whether it finished and a checksum of
# pgdata's control file as it was copied. PostgreSQL rewrites that file at
# every start, checkpoint and stop, so a different checksum means the old
# cluster ran again after the copy (a rollback to 1.27 that was then used),
# and starting the copy would hide everything written since. Upgrades made by
# the 1.28.0 script have no record; for those, a control file newer than the
# copy's cluster means the same.
#
# Runs as the postgres user of the image (uid 70) with both volumes mounted
# read-only, and exits non-zero with instructions, so `docker compose up`
# stops before postgres, redis, minio or anything else that writes data starts.
#
# Exit status: 0 nothing to do, 1 the data needs upgrading, 2 the upgraded copy
# is older than pgdata, 3 the upgrade did not finish.
set -eu

LOG_TAG=postgres-preflight
# shellcheck source=deploy/lib.sh
. "$(dirname "$0")/lib.sh"

# PG_MAJOR is set by the official image this job runs from, the same image as
# the postgres service.
: "${PG_MAJOR:?PG_MAJOR is not set; run this from the postgres image}"
: "${PGROOT:=/var/lib/postgresql}"
: "${LEGACY_PGDATA:=/legacy/pgdata}"
# Written by scripts/upgrade-postgres.sh; keep the two in step.
MARKER=$PGROOT/upgraded-from-pgdata

if [ -n "${EXTERNAL_DATABASE_URL:-}" ]; then
	log "EXTERNAL_DATABASE_URL is set; the bundled postgres is not used, nothing to check"
	exit 0
fi

# banner LINE... — a block on stderr that stands out in `docker compose logs`.
banner() {
	printf '[%s] %s\n' "$LOG_TAG" '************************************************************************' >&2
	for _l in "$@"; do
		printf '[%s] %s\n' "$LOG_TAG" "$_l" >&2
	done
	printf '[%s] %s\n' "$LOG_TAG" '************************************************************************' >&2
}

# marker_get KEY — a value from the upgrade record.
marker_get() {
	sed -n "s/^$1=//p" "$MARKER" | head -n 1
}

utc() {
	date -u -d "@$1" '+%Y-%m-%d %H:%M:%S UTC' 2>/dev/null || printf '%s' "$1"
}

# legacy_used_after_upgrade — succeeds, printing when, if the pgdata cluster
# was started or written after postgres-data was created from it.
legacy_used_after_upgrade() {
	_ctl=$LEGACY_PGDATA/global/pg_control
	[ -r "$_ctl" ] || return 1
	_seen=$(utc "$(stat -c %Y "$_ctl")")
	if [ -r "$MARKER" ]; then
		_want=$(marker_get legacy_pg_control_sha256)
		[ -n "$_want" ] || return 1
		_have=$(sha256sum "$_ctl" | cut -d ' ' -f 1)
		[ "$_have" != "$_want" ] || return 1
		printf 'it was last written at %s, after the upgrade copied it at %s' \
			"$_seen" "$(marker_get upgraded_at)"
		return 0
	fi
	# No record: upgraded by 1.28.0's script, which stopped the old server
	# before it created the new cluster, so a later control file means the old
	# server ran again.
	_new=$PGROOT/$PG_MAJOR/docker/PG_VERSION
	_lt=$(stat -c %Y "$_ctl")
	_nt=$(stat -c %Y "$_new")
	[ "$_lt" -gt "$_nt" ] || return 1
	printf 'it was last written at %s, after the PostgreSQL %s copy was created at %s' \
		"$_seen" "$PG_MAJOR" "$(utc "$_nt")"
}

if [ -s "$PGROOT/$PG_MAJOR/docker/PG_VERSION" ]; then
	if [ -e "$MARKER" ] && [ "$(marker_get state)" != complete ]; then
		banner \
			"The PostgreSQL $PG_MAJOR data in the postgres-data volume is from an upgrade" \
			"that did not finish (started $(marker_get started_at)), so it may be" \
			"missing tables, indexes or constraints. postgres has not been started" \
			"and no data has been changed. The pgdata volume is untouched." \
			"" \
			"Run the upgrade again. From the repository directory:" \
			"  scripts/upgrade-postgres.sh" \
			"It prints the commands that remove the unfinished copy for this install;" \
			"run it again after them." \
			"Or check out the previous release to keep running on it for now."
		exit 3
	fi
	if [ -s "$LEGACY_PGDATA/PG_VERSION" ]; then
		if why=$(legacy_used_after_upgrade); then
			banner \
				"The pre-1.28 database in the pgdata volume was used after it was" \
				"upgraded: $why." \
				"This usually means 1.27 was started again after a rollback." \
				"pgdata therefore holds your newest data, and the PostgreSQL $PG_MAJOR copy" \
				"in the postgres-data volume is out of date: starting it would hide" \
				"everything written since. postgres has not been started and no data" \
				"has been changed." \
				"" \
				"Keep the pgdata volume. To upgrade again, from the repository directory:" \
				"  scripts/upgrade-postgres.sh" \
				"It prints the commands that remove the out-of-date copy for this" \
				"install; run it again after them to upgrade pgdata. Or check out the" \
				"previous release to keep running on it for now."
			exit 2
		fi
		log "PostgreSQL $PG_MAJOR data found. The pre-1.28 volume (pgdata) is still present"
		log "and unchanged since the upgrade; remove it once you no longer need it for a"
		log "rollback (see UPGRADING.md)."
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

banner \
	"This release runs PostgreSQL $PG_MAJOR, but the existing database is" \
	"  $found." \
	"PostgreSQL cannot open a data directory from another major version, so" \
	"postgres, redis and minio have not been started and no data has been" \
	"changed." \
	"" \
	"Upgrade the data first. From the repository directory:" \
	"  scripts/upgrade-postgres.sh" \
	"It stops the app, dumps the old cluster with the old server, restores it" \
	"into PostgreSQL $PG_MAJOR in a new volume and compares every table's rows" \
	"and every index, constraint, trigger and sequence. The old volume is left" \
	"untouched for a rollback." \
	"See UPGRADING.md for details, or check out the previous release to keep" \
	"running on the old version for now."
exit 1
