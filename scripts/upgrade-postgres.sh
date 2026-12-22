#!/bin/sh
# Upgrades the bundled database of a docker-compose install from the
# PostgreSQL 16 data of BurnerByte 1.27 and earlier to the PostgreSQL major of
# the current docker-compose.yml (19), by dump and restore.
#
#   scripts/upgrade-postgres.sh [-p PROJECT] [--backup-dir DIR]
#
# Run it from the repository directory, after checking out the new release and
# before `docker compose up`. It
#
#   1. stops api, smtpd, frontend and postgres (the background workers run
#      inside api);
#   2. starts the old server image on the old `pgdata` volume, with no network,
#      counts the rows of every table and takes a pg_dumpall with the new
#      server's client (the newer pg_dump is the one PostgreSQL recommends);
#   3. creates the `postgres-data` volume, initialises the new server in it and
#      restores the dump;
#   4. counts every table again and fails unless every count matches;
#   5. stops the temporary servers and prints how to start the stack and how
#      to roll back.
#
# Nothing is deleted. The old volume is only read (the old server replays its
# own WAL on start, as it would on any restart), and the dump and both sets of
# row counts are kept in the backup directory. If anything fails, the new
# volume can be removed and the script run again.
#
# docker compose options can also be given through the environment as usual
# (COMPOSE_PROJECT_NAME, COMPOSE_FILE). OLD_POSTGRES_IMAGE overrides the image
# used to read the old data; by default it is the PostgreSQL 16 image 1.27
# shipped, or postgres:<major>-alpine for any other major found there.
set -eu

# The image docker-compose.yml used up to 1.27.
DEFAULT_OLD_IMAGE=postgres:16-alpine@sha256:e7642ac3e515e24afb33f63eb6a21f3326e4c0ae6110129f5ef206ee48502c93
LEGACY_VOLUME_KEY=pgdata
NEW_VOLUME_KEY=postgres-data

say() { printf '==> %s\n' "$*"; }
warn() { printf 'upgrade-postgres: %s\n' "$*" >&2; }
die() {
	warn "error: $*"
	exit 1
}

usage() {
	sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'
	exit "${1:-0}"
}

backup_dir=
# How to call compose in the instructions printed at the end.
dc_hint="docker compose"
while [ $# -gt 0 ]; do
	case $1 in
	-p | --project-name)
		[ $# -ge 2 ] || usage 2
		COMPOSE_PROJECT_NAME=$2
		export COMPOSE_PROJECT_NAME
		dc_hint="docker compose -p $2"
		shift 2
		;;
	--backup-dir)
		[ $# -ge 2 ] || usage 2
		backup_dir=$2
		shift 2
		;;
	-h | --help) usage 0 ;;
	*)
		warn "unknown argument: $1"
		usage 2
		;;
	esac
done

command -v docker >/dev/null 2>&1 || die "docker is not installed"
docker compose version >/dev/null 2>&1 || die "docker compose (v2) is not available"

dc() { docker compose "$@"; }

config=$(dc config) || die "docker compose config failed; run this from the repository directory"
project=$(printf '%s\n' "$config" | sed -n 's/^name: *//p' | head -n 1)
[ -n "$project" ] || die "cannot tell the compose project name"

# compose_env SERVICE NAME — a value from the resolved environment of SERVICE.
compose_env() {
	dc config "$1" 2>/dev/null |
		sed -n "s/^ *$2: *//p" | head -n 1 | sed -e 's/^"\(.*\)"$/\1/' -e "s/^'\(.*\)'$/\1/"
}

pg_user=$(compose_env postgres POSTGRES_USER)
pg_db=$(compose_env postgres POSTGRES_DB)
[ -n "$pg_user" ] || pg_user=burnerbyte
[ -n "$pg_db" ] || pg_db=burnerbyte
if [ -n "$(compose_env init-secrets EXTERNAL_DATABASE_URL)" ]; then
	die "EXTERNAL_DATABASE_URL is set: the bundled postgres is not in use, so there is nothing to upgrade here"
fi

new_image=$(dc config --images | grep -E '^(docker\.io/)?(library/)?postgres:' | head -n 1)
[ -n "$new_image" ] || die "cannot find the postgres image in docker-compose.yml"

# volume KEY — the docker volume compose uses for the volume named KEY.
volume() {
	_v=$(docker volume ls -q \
		--filter "label=com.docker.compose.project=$project" \
		--filter "label=com.docker.compose.volume=$1")
	printf '%s\n' "${_v:-${project}_$1}" | head -n 1
}
legacy_vol=$(volume "$LEGACY_VOLUME_KEY")
new_vol=$(volume "$NEW_VOLUME_KEY")
secrets_vol=$(volume secrets)

docker volume inspect "$legacy_vol" >/dev/null 2>&1 ||
	die "volume $legacy_vol does not exist: no pre-1.28 database to upgrade (project \"$project\"; use -p if it has another name)"
docker volume inspect "$secrets_vol" >/dev/null 2>&1 ||
	die "volume $secrets_vol does not exist; was this install started with docker compose?"

new_major=$(docker run --rm --network none --entrypoint sh "$new_image" -c 'printf %s "$PG_MAJOR"')
[ -n "$new_major" ] || die "cannot read PG_MAJOR from $new_image"

# peek VOLUME PATH — print a file from a volume, or nothing. Runs as the
# image's postgres user, which owns the data directories.
peek() {
	docker run --rm --network none --user 70:70 -v "$1:/v:ro" --entrypoint sh "$new_image" \
		-c "cat '/v/$2' 2>/dev/null || true"
}

old_major=$(peek "$legacy_vol" PG_VERSION)
[ -n "$old_major" ] || die "volume $legacy_vol holds no PostgreSQL data directory"
[ "$old_major" != "$new_major" ] || die "volume $legacy_vol already holds PostgreSQL $new_major data"

if docker volume inspect "$new_vol" >/dev/null 2>&1; then
	if [ -n "$(peek "$new_vol" "$new_major/docker/PG_VERSION")" ]; then
		die "volume $new_vol already holds a PostgreSQL $new_major cluster. If it is from an earlier, failed attempt, remove it with
    $dc_hint stop postgres && $dc_hint rm -f postgres && docker volume rm $new_vol
and run this script again."
	fi
fi

if [ -n "${OLD_POSTGRES_IMAGE:-}" ]; then
	old_image=$OLD_POSTGRES_IMAGE
elif [ "$old_major" = 16 ]; then
	old_image=$DEFAULT_OLD_IMAGE
else
	old_image=postgres:$old_major-alpine
fi

ts=$(date -u +%Y%m%dT%H%M%SZ)
[ -n "$backup_dir" ] || backup_dir=backups/postgres-$old_major-to-$new_major-$ts
umask 077
mkdir -p "$backup_dir"
backup_dir=$(cd "$backup_dir" && pwd)
dump=$backup_dir/dumpall.sql

old_ctr=$project-pgupgrade-old
new_ctr=$project-pgupgrade-new
old_sock=${project}_pgupgrade-old-socket
new_sock=${project}_pgupgrade-new-socket

cleanup() {
	docker stop -t 60 "$old_ctr" "$new_ctr" >/dev/null 2>&1 || true
	docker rm -f "$old_ctr" "$new_ctr" >/dev/null 2>&1 || true
	docker volume rm -f "$old_sock" "$new_sock" >/dev/null 2>&1 || true
}
trap cleanup EXIT
trap 'exit 130' INT TERM

say "Project:      $project"
say "From:         PostgreSQL $old_major in volume $legacy_vol ($old_image)"
say "To:           PostgreSQL $new_major in volume $new_vol ($new_image)"
say "Backup:       $backup_dir"

say "Stopping api, smtpd, frontend and postgres"
dc stop api smtpd frontend postgres >/dev/null 2>&1 || true
# Every container that still has the old volume mounted, running or not, must
# be stopped: two servers on one data directory corrupt it.
users=$(docker ps -q --filter "volume=$legacy_vol")
[ -z "$users" ] || die "containers still running with $legacy_vol mounted: $(echo "$users" | tr '\n' ' ')"

# wait_ready CONTAINER — wait until the server accepts TCP connections on its
# loopback. The image's first-boot initialisation runs a temporary server on
# the socket only, so a socket check could succeed moments before it stops.
wait_ready() {
	_i=0
	until docker exec "$1" pg_isready -q -h 127.0.0.1 -U "$pg_user" >/dev/null 2>&1; do
		_i=$((_i + 1))
		if [ "$_i" -gt 120 ] || [ "$(docker inspect -f '{{.State.Running}}' "$1" 2>/dev/null)" != true ]; then
			docker logs --tail 30 "$1" >&2 2>&1 || true
			die "$1 did not become ready"
		fi
		sleep 1
	done
}

# psql_in CONTAINER DB SQL — run SQL (which may use psql meta-commands) over
# the container's socket as the superuser, unaligned output.
psql_in() {
	printf '%s\n' "$3" |
		docker exec -i "$1" psql -X -q -At -v ON_ERROR_STOP=1 -h /var/run/postgresql -U "$pg_user" -d "$2" -f -
}

# counts CONTAINER — "db.schema.table count" for every table in every
# non-template database, sorted, plus the migration version.
counts() {
	for _db in $(psql_in "$1" postgres "SELECT datname FROM pg_database WHERE datallowconn AND NOT datistemplate ORDER BY 1"); do
		psql_in "$1" "$_db" "SELECT format('SELECT %L || '' '' || count(*) FROM %I.%I', current_database() || '.' || schemaname || '.' || tablename, schemaname, tablename)
			FROM pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema') ORDER BY 1 \\gexec"
	done | LC_ALL=C sort
	if psql_in "$1" "$pg_db" "SELECT 1 FROM pg_tables WHERE tablename = 'schema_migrations'" | grep -q 1; then
		psql_in "$1" "$pg_db" "SELECT 'schema_migrations version=' || version || ' dirty=' || dirty FROM schema_migrations"
	fi
}

say "Starting PostgreSQL $old_major on the old data (no network)"
docker volume create "$old_sock" >/dev/null
docker run -d --name "$old_ctr" --network none \
	-v "$legacy_vol:/var/lib/postgresql/data" \
	-v "$old_sock:/var/run/postgresql" \
	-e PGDATA=/var/lib/postgresql/data \
	"$old_image" >/dev/null
wait_ready "$old_ctr"
psql_in "$old_ctr" postgres "SELECT version()" >"$backup_dir/old-version.txt"

say "Counting rows in the old cluster"
counts "$old_ctr" >"$backup_dir/counts-old.txt"
tables=$(grep -vc '^schema_migrations ' "$backup_dir/counts-old.txt" || true)
say "  $tables tables"

say "Dumping with pg_dumpall $new_major"
docker run --rm --network none --user 70:70 -v "$old_sock:/var/run/postgresql" \
	--entrypoint pg_dumpall "$new_image" -h /var/run/postgresql -U "$pg_user" >"$dump"
tail -n 5 "$dump" | grep -q 'PostgreSQL database cluster dump complete' || die "the dump in $dump is incomplete"
say "  $(wc -c <"$dump" | tr -d ' ') bytes in $dump"

say "Stopping PostgreSQL $old_major"
docker stop -t 60 "$old_ctr" >/dev/null
docker rm "$old_ctr" >/dev/null

say "Initialising PostgreSQL $new_major in $new_vol"
if ! docker volume inspect "$new_vol" >/dev/null 2>&1; then
	# Labelled as compose labels its own volumes, so `docker compose up`
	# adopts it instead of warning that it was created outside compose.
	docker volume create \
		--label "com.docker.compose.project=$project" \
		--label "com.docker.compose.volume=$NEW_VOLUME_KEY" \
		--label "com.docker.compose.version=$(docker compose version --short)" \
		"$new_vol" >/dev/null
fi
docker volume create "$new_sock" >/dev/null
# POSTGRES_DB=postgres: the dump creates the application database itself.
docker run -d --name "$new_ctr" --network none \
	-v "$new_vol:/var/lib/postgresql" \
	-v "$new_sock:/var/run/postgresql" \
	-v "$secrets_vol:/run/secrets/burnerbyte:ro" \
	-e POSTGRES_USER="$pg_user" \
	-e POSTGRES_DB=postgres \
	-e POSTGRES_PASSWORD_FILE=/run/secrets/burnerbyte/postgres_password \
	"$new_image" >/dev/null
wait_ready "$new_ctr"

say "Restoring"
# Not ON_ERROR_STOP: pg_dumpall always emits CREATE ROLE for the superuser
# the new cluster was initialised with. Every other error fails the upgrade.
docker exec -i "$new_ctr" psql -X -q -h /var/run/postgresql -U "$pg_user" -d postgres \
	<"$dump" >"$backup_dir/restore.log" 2>&1 || true
unexpected=$(grep 'ERROR:' "$backup_dir/restore.log" | grep -v "ERROR:  role \"$pg_user\" already exists" || true)
if [ -n "$unexpected" ]; then
	printf '%s\n' "$unexpected" | head -n 20 >&2
	die "the restore reported errors (full log: $backup_dir/restore.log). $legacy_vol is untouched; remove $new_vol and run the script again once the cause is fixed."
fi

say "Updating planner statistics"
docker exec "$new_ctr" vacuumdb -q -h /var/run/postgresql -U "$pg_user" --all --analyze-only

say "Counting rows in the new cluster"
counts "$new_ctr" >"$backup_dir/counts-new.txt"
if ! diff -u "$backup_dir/counts-old.txt" "$backup_dir/counts-new.txt" >"$backup_dir/counts.diff"; then
	cat "$backup_dir/counts.diff" >&2
	die "row counts differ between the old and new clusters (see above). $legacy_vol is untouched; remove $new_vol and run the script again."
fi
say "  all $tables tables match"
for t in users organizations teams inboxes emails attachments domains webhooks audit_logs; do
	grep "\.public\.$t " "$backup_dir/counts-new.txt" | sed 's/^/     /' || true
done
grep '^schema_migrations ' "$backup_dir/counts-new.txt" | sed 's/^/     /' || true
psql_in "$new_ctr" postgres "SELECT version()" >"$backup_dir/new-version.txt"

say "Stopping the temporary PostgreSQL $new_major server"
docker stop -t 60 "$new_ctr" >/dev/null

cat <<EOF

PostgreSQL $old_major -> $new_major upgrade complete.

Start the stack:
    $dc_hint up -d

Kept:
    $legacy_vol (volume, untouched): the PostgreSQL $old_major data
    $backup_dir: the dump, row counts and restore log.
    The dump holds every row and the role's password hash; keep it private.

To roll back (changes made after the upgrade are lost):
    $dc_hint down    # never with -v, which removes the volumes
    docker volume rm $(volume redisdata)    # Redis 7 cannot read Redis 8 data
    git checkout <the previous release, e.g. v1.27.2>
    $dc_hint up -d
The previous release reads $legacy_vol, which this script did not change.
Remove $new_vol as well before running this script again.

Once the upgrade is confirmed, reclaim the space:
    docker volume rm $legacy_vol
    rm -r $backup_dir
EOF
