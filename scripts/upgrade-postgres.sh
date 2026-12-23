#!/bin/sh
# Upgrades the bundled database of a docker-compose install from the
# PostgreSQL 16 data of BurnerByte 1.27 and earlier to the PostgreSQL major of
# the current docker-compose.yml (19), by dump and restore.
#
#   scripts/upgrade-postgres.sh [-p PROJECT] [--backup-dir DIR] [--skip-space-check]
#
# Run it from the repository directory, after checking out the new release and
# before `docker compose up`. --skip-space-check runs it even when the free
# disk space looks too small for the dump and the new cluster.
#
# It
#
#   1. checks there is room for the dump and the new cluster (about twice the
#      old data directory, plus a margin);
#   2. stops api, smtpd, frontend and postgres (the background workers run
#      inside api);
#   3. starts the old server image on the old `pgdata` volume, with no network,
#      takes an inventory of every database (each table's rows; the tables,
#      indexes, constraints by type, triggers, functions, views, sequences and
#      their last values, extensions; the migration version) and a pg_dumpall
#      with the new server's client (the newer pg_dump is the one PostgreSQL
#      recommends);
#   4. creates the `postgres-data` volume, initialises the new server in it and
#      restores the dump, stopping at the first error;
#   5. takes the same inventory again and fails unless it is identical;
#   6. records the upgrade in postgres-data (postgres-preflight uses it to
#      refuse to start the copy if pgdata is used again after a rollback),
#      stops the temporary servers and prints how to start the stack and how
#      to roll back.
#
# Nothing is deleted. The old volume is only read (the old server replays its
# own WAL on start, as it would on any restart), and the dump, both
# inventories and the restore log are kept in the backup directory. If
# anything fails, the new volume can be removed and the script run again.
#
# docker compose options can also be given through the environment as usual
# (COMPOSE_PROJECT_NAME, COMPOSE_FILE). OLD_POSTGRES_IMAGE overrides the image
# used to read the old data; by default it is the PostgreSQL 16 image 1.27
# shipped, or postgres:<major>-alpine for any other major found there.
set -eu
# Where the shell has it (bash, busybox, recent dash), so a failure on the left
# of a pipe is not hidden (pipes below read all of their input, so none can
# fail on SIGPIPE). The checks below do not rely on it.
# shellcheck disable=SC3040
if (set -o pipefail) 2>/dev/null; then set -o pipefail; fi

# The image docker-compose.yml used up to 1.27.
DEFAULT_OLD_IMAGE=postgres:16-alpine@sha256:e7642ac3e515e24afb33f63eb6a21f3326e4c0ae6110129f5ef206ee48502c93
LEGACY_VOLUME_KEY=pgdata
NEW_VOLUME_KEY=postgres-data
# The upgrade record at the root of postgres-data; deploy/postgres-preflight.sh
# reads it.
MARKER=upgraded-from-pgdata

say() { printf '==> %s\n' "$*"; }
warn() { printf 'upgrade-postgres: %s\n' "$*" >&2; }
die() {
	warn "error: $*"
	exit 1
}

usage() {
	sed -n '2,10p' "$0" | sed 's/^# \{0,1\}//'
	exit "${1:-0}"
}

# q WORD — WORD quoted for a POSIX shell, unless it needs no quoting.
q() {
	case $1 in
	'' | *[!A-Za-z0-9_./:@%+=,-]*)
		printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"
		;;
	*) printf '%s' "$1" ;;
	esac
}

# human KIB — a size in KiB, readably.
human() {
	awk -v k="$1" 'BEGIN {
		if (k >= 1048576) printf "%.1f GiB", k / 1048576
		else if (k >= 1024) printf "%.0f MiB", k / 1024
		else printf "%d KiB", k
	}'
}

backup_dir=
space_check=true
while [ $# -gt 0 ]; do
	case $1 in
	-p | --project-name)
		[ $# -ge 2 ] || usage 2
		COMPOSE_PROJECT_NAME=$2
		export COMPOSE_PROJECT_NAME
		shift 2
		;;
	--backup-dir)
		[ $# -ge 2 ] || usage 2
		backup_dir=$2
		shift 2
		;;
	--skip-space-check)
		space_check=false
		shift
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
project=$(printf '%s\n' "$config" | sed -n 's/^name: *//p' | sed -n 1p)
[ -n "$project" ] || die "cannot tell the compose project name"

# How to call compose in the instructions printed for later: always with the
# project resolved now (from -p, COMPOSE_PROJECT_NAME or the directory), and
# with COMPOSE_FILE if it is set, so they act on this install from any shell.
dc_hint="docker compose -p $(q "$project")"
if [ -n "${COMPOSE_FILE:-}" ]; then
	dc_hint="COMPOSE_FILE=$(q "$COMPOSE_FILE") $dc_hint"
fi

# compose_env SERVICE NAME — a value from the resolved environment of SERVICE.
compose_env() {
	dc config "$1" 2>/dev/null |
		sed -n "s/^ *$2: *//p" | sed -n 1p | sed -e 's/^"\(.*\)"$/\1/' -e "s/^'\(.*\)'$/\1/"
}

pg_user=$(compose_env postgres POSTGRES_USER)
pg_db=$(compose_env postgres POSTGRES_DB)
[ -n "$pg_user" ] || pg_user=burnerbyte
[ -n "$pg_db" ] || pg_db=burnerbyte
if [ -n "$(compose_env init-secrets EXTERNAL_DATABASE_URL)" ]; then
	die "EXTERNAL_DATABASE_URL is set: the bundled postgres is not in use, so there is nothing to upgrade here"
fi

new_image=$(dc config --images | grep -E '^(docker\.io/)?(library/)?postgres:' | sed -n 1p)
[ -n "$new_image" ] || die "cannot find the postgres image in docker-compose.yml"

# volume KEY — the docker volume compose uses for the volume named KEY.
volume() {
	_v=$(docker volume ls -q \
		--filter "label=com.docker.compose.project=$project" \
		--filter "label=com.docker.compose.volume=$1")
	printf '%s\n' "${_v:-${project}_$1}" | sed -n 1p
}
legacy_vol=$(volume "$LEGACY_VOLUME_KEY")
new_vol=$(volume "$NEW_VOLUME_KEY")
secrets_vol=$(volume secrets)
redis_vol=$(volume redisdata)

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

# down, not only postgres: the one-shot jobs mount the volume too, and docker
# refuses to remove a volume any container (even a stopped one) still uses.
remove_new_hint="$dc_hint down && docker volume rm $(q "$new_vol")"

if docker volume inspect "$new_vol" >/dev/null 2>&1; then
	if [ -n "$(peek "$new_vol" "$new_major/docker/PG_VERSION")" ]; then
		# Let postgres-preflight, which decides whether postgres may start
		# on it, say what the cluster there is.
		deploy_dir=$(cd "$(dirname "$0")/../deploy" && pwd)
		rc=0
		docker run --rm --network none --user 70:70 \
			-v "$deploy_dir:/deploy:ro" \
			-v "$legacy_vol:/legacy/pgdata:ro" \
			-v "$new_vol:/var/lib/postgresql:ro" \
			--entrypoint sh "$new_image" /deploy/postgres-preflight.sh >/dev/null 2>&1 || rc=$?
		case $rc in
		0) die "volume $new_vol already holds the upgraded PostgreSQL $new_major cluster, and $legacy_vol has not been used since: there is nothing to upgrade. Start the stack with
    $dc_hint up -d" ;;
		2) die "volume $new_vol holds a PostgreSQL $new_major copy that is OUT OF DATE: $legacy_vol was used after it was made (most likely 1.27 ran again after a rollback), so $legacy_vol holds the newest data. Keep $legacy_vol. Remove the out-of-date copy with
    $remove_new_hint
and run this script again." ;;
		3) die "volume $new_vol holds a PostgreSQL $new_major cluster from an upgrade that did not finish. $legacy_vol is untouched. Remove the unfinished copy with
    $remove_new_hint
and run this script again." ;;
		*) die "volume $new_vol already holds a PostgreSQL $new_major cluster. If it is from an earlier, failed attempt, remove it with
    $remove_new_hint
and run this script again." ;;
		esac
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
created_backup_dir=false
[ -d "$backup_dir" ] || created_backup_dir=true
mkdir -p "$backup_dir"
backup_dir=$(cd "$backup_dir" && pwd)
dump=$backup_dir/dumpall.sql

# Disk space, before anything is stopped. The dump goes to the backup
# directory and is about as large as the data without its indexes; the new
# cluster goes where docker keeps volumes and is about as large as the old
# one. Both are bounded by the old data directory's size, so ask for that
# twice where they share a file system (once each otherwise), plus a margin.
if [ "$space_check" = true ]; then
	# df -Pk: "Filesystem 1024-blocks Used Available Capacity Mounted-on".
	size_k=$(docker run --rm --network none --user 70:70 -v "$legacy_vol:/v:ro" --entrypoint du \
		"$new_image" -sk /v | awk 'NR == 1 { print $1 }')
	vol_df=$(docker run --rm --network none -v "$legacy_vol:/v:ro" --entrypoint df \
		"$new_image" -Pk /v | awk 'NR == 2 { print $2, $4 }')
	host_df=$(df -Pk "$backup_dir" | awk 'NR == 2 { print $2, $4 }')
	[ -n "$size_k" ] && [ -n "$vol_df" ] && [ -n "$host_df" ] ||
		die "cannot measure the disk space (pass --skip-space-check to upgrade without checking)"
	vol_total=${vol_df% *}
	vol_free=${vol_df#* }
	host_total=${host_df% *}
	host_free=${host_df#* }
	# Margin: a tenth of the data, and at least 256 MiB.
	margin=$((size_k / 10))
	[ "$margin" -ge 262144 ] || margin=262144
	short=
	if [ "$vol_total" = "$host_total" ]; then
		# Same size: taken to be the same file system.
		need=$((2 * size_k + 2 * margin))
		[ "$host_free" -ge "$need" ] ||
			short="the dump and the new cluster need about $(human "$need") on the disk that holds both $backup_dir and the docker volumes, which has $(human "$host_free") free"
	else
		need=$((size_k + margin))
		[ "$host_free" -ge "$need" ] ||
			short="the dump needs about $(human "$need") in $backup_dir, which has $(human "$host_free") free"
		[ "$vol_free" -ge "$need" ] ||
			short="${short:+$short; }the new cluster needs about $(human "$need") where docker keeps volumes, which has $(human "$vol_free") free"
	fi
	if [ -n "$short" ]; then
		if [ "$created_backup_dir" = true ]; then rmdir "$backup_dir" 2>/dev/null || true; fi
		die "not enough free disk space. The old data directory ($legacy_vol) holds $(human "$size_k"): $short. Nothing has been stopped or changed. Free some space, or put the dump on another disk with --backup-dir; --skip-space-check runs the upgrade anyway."
	fi
	say "Disk space:   $(human "$size_k") of data; enough free space"
fi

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
# the container's socket as the superuser, unaligned output, stopping at the
# first error.
psql_in() {
	printf '%s\n' "$3" |
		docker exec -i "$1" psql -X -q -At -v ON_ERROR_STOP=1 -h /var/run/postgresql -U "$pg_user" -d "$2" -f -
}

# Objects outside the system schemas.
USER_NS="n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\\_%'"

# The per-database part of the inventory, one "<db> <what> <value>" line each.
# NOT NULL constraints are left out of the constraint counts: PostgreSQL 18 and
# later record them in pg_constraint, earlier releases do not, and the column
# definitions they come from are compared through the restore's success. The
# function count leaves out functions that belong to an extension. Extensions
# are compared by name only: the dump does not pin their versions, so the new
# server installs its own default (pgcrypto is 1.3 on 16 and 1.4 on 19); the
# versions on both sides are kept in the backup directory.
INVENTORY_SQL="
SELECT current_database() || ' ' || line FROM (
	SELECT 'schemas ' || count(*) FROM pg_namespace n WHERE $USER_NS
	UNION ALL
	SELECT 'tables ' || count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p') AND $USER_NS
	UNION ALL
	SELECT 'views ' || count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind = 'v' AND $USER_NS
	UNION ALL
	SELECT 'materialized-views ' || count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind = 'm' AND $USER_NS
	UNION ALL
	SELECT 'indexes ' || count(*) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace WHERE $USER_NS
	UNION ALL
	SELECT 'indexes-invalid ' || count(*) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE (NOT i.indisvalid OR NOT i.indisready) AND $USER_NS
	UNION ALL
	SELECT 'constraints ' || t.contype || ' ' || count(co.oid)
		FROM (VALUES ('p'), ('u'), ('f'), ('c'), ('x'), ('t')) t(contype)
		LEFT JOIN (pg_constraint co JOIN pg_namespace n ON n.oid = co.connamespace AND $USER_NS)
			ON co.contype::text = t.contype
		GROUP BY t.contype
	UNION ALL
	SELECT 'triggers ' || count(*) FROM pg_trigger tg JOIN pg_class c ON c.oid = tg.tgrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace WHERE NOT tg.tgisinternal AND $USER_NS
	UNION ALL
	SELECT 'functions ' || count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE $USER_NS AND NOT EXISTS (SELECT 1 FROM pg_depend d
			WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e')
	UNION ALL
	SELECT 'sequences ' || count(*) FROM pg_sequences s JOIN pg_namespace n ON n.nspname = s.schemaname
		WHERE $USER_NS
	UNION ALL
	SELECT 'sequence ' || quote_ident(s.schemaname) || '.' || quote_ident(s.sequencename) || ' last_value='
		|| coalesce(s.last_value::text, 'unset')
		FROM pg_sequences s JOIN pg_namespace n ON n.nspname = s.schemaname WHERE $USER_NS
	UNION ALL
	SELECT 'extension ' || extname FROM pg_extension
) inventory(line)"

# ROWS_SQL — one statement per table that prints "<db> rows <table> <count>".
ROWS_SQL="SELECT format('SELECT %L || '' rows '' || %L || '' '' || count(*) FROM %I.%I',
	current_database(), quote_ident(schemaname) || '.' || quote_ident(tablename), schemaname, tablename)
	FROM pg_tables t JOIN pg_namespace n ON n.nspname = t.schemaname WHERE $USER_NS ORDER BY 1 \\gexec"

# inventory CONTAINER FILE — write the inventory of the cluster to FILE,
# sorted; fails if any query fails.
inventory() {
	_raw=$2.unsorted
	: >"$_raw"
	psql_in "$1" postgres "SELECT 'cluster roles ' || count(*) FROM pg_roles WHERE rolname NOT LIKE 'pg\\_%'" >>"$_raw" || return 1
	_dbs=$(psql_in "$1" postgres "SELECT datname FROM pg_database WHERE datallowconn AND NOT datistemplate ORDER BY 1") || return 1
	[ -n "$_dbs" ] || return 1
	: >"$2.extensions"
	for _db in $_dbs; do
		psql_in "$1" "$_db" "$INVENTORY_SQL" >>"$_raw" || return 1
		psql_in "$1" "$_db" "SELECT current_database() || ' ' || extname || ' ' || extversion FROM pg_extension ORDER BY extname" >>"$2.extensions" || return 1
		psql_in "$1" "$_db" "$ROWS_SQL" >>"$_raw" || return 1
	done
	_has=$(psql_in "$1" "$pg_db" "SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename = 'schema_migrations'") || return 1
	if [ "$_has" = 1 ]; then
		psql_in "$1" "$pg_db" "SELECT current_database() || ' schema_migrations version=' || version || ' dirty=' || dirty FROM schema_migrations" >>"$_raw" || return 1
	fi
	LC_ALL=C sort "$_raw" >"$2" || return 1
	rm -f "$_raw"
}

# field FILE WHAT — the value of "<pg_db> WHAT <value>" in an inventory.
field() {
	awk -v db="$pg_db" -v what="$2" '$1 == db && $2 == what { print $3; exit }' "$1"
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

say "Taking an inventory of the old cluster"
inventory "$old_ctr" "$backup_dir/inventory-old.txt" || die "could not take the inventory of the old cluster"
tables=$(grep -c '^[^ ]* rows ' "$backup_dir/inventory-old.txt" || true)
say "  $tables tables, $(field "$backup_dir/inventory-old.txt" indexes) indexes in $pg_db"

say "Dumping with pg_dumpall $new_major"
docker run --rm --network none --user 70:70 -v "$old_sock:/var/run/postgresql" \
	--entrypoint pg_dumpall "$new_image" -h /var/run/postgresql -U "$pg_user" >"$dump" ||
	die "pg_dumpall failed"
tail -n 5 "$dump" | grep 'PostgreSQL database cluster dump complete' >/dev/null || die "the dump in $dump is incomplete"
say "  $(wc -c <"$dump" | tr -d ' ') bytes in $dump"

say "Stopping PostgreSQL $old_major"
docker stop -t 60 "$old_ctr" >/dev/null
docker rm "$old_ctr" >/dev/null
# The old cluster's control file as the server left it. PostgreSQL rewrites it
# whenever the cluster starts or stops, so postgres-preflight can tell from it
# whether the old cluster ran again after this copy (see the record below).
legacy_ctl_sum=$(docker run --rm --network none --user 70:70 -v "$legacy_vol:/v:ro" --entrypoint sh \
	"$new_image" -c 'sha256sum /v/global/pg_control' | cut -d ' ' -f 1)
[ -n "$legacy_ctl_sum" ] || die "cannot read the old cluster's control file"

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

# record CONTENT — write the upgrade record into postgres-data, atomically.
record() {
	docker exec -u 70:70 -e "M=$1" "$new_ctr" sh -c \
		'umask 022 && printf "%s\n" "$M" >/var/lib/postgresql/.'"$MARKER"'.tmp &&
		mv /var/lib/postgresql/.'"$MARKER"'.tmp /var/lib/postgresql/'"$MARKER"
}
started_at=$(date -u '+%Y-%m-%d %H:%M:%S UTC')
# Until the checks below pass, the record says the copy is unfinished, and
# postgres-preflight refuses to start postgres on it.
record "state=incomplete
started_at=$started_at" || die "cannot write the upgrade record into $new_vol"

say "Restoring"
# pg_dumpall always emits CREATE ROLE for the superuser the new cluster was
# initialised with. That one statement, in the roles section before the first
# \connect, is the only one left out; everything else must succeed, and
# psql stops at the first error.
role_stmt=$(printf '%s\n' "SELECT format('CREATE ROLE %I;', :'u')" |
	docker exec -i "$new_ctr" psql -X -q -At -v ON_ERROR_STOP=1 -v "u=$pg_user" \
		-h /var/run/postgresql -U "$pg_user" -d postgres -f -) ||
	die "cannot connect to the new server"
filter_rc=$backup_dir/.filter-status
rc=0
{
	_frc=0
	SKIP=$role_stmt awk '
		!done && $0 == ENVIRON["SKIP"] { done = 1; next }
		/^\\connect / { done = 1 }
		{ print }
	' "$dump" || _frc=$?
	echo "$_frc" >"$filter_rc"
} | docker exec -i "$new_ctr" psql -X -q -v ON_ERROR_STOP=1 -h /var/run/postgresql -U "$pg_user" -d postgres \
	>"$backup_dir/restore.log" 2>&1 || rc=$?
frc=$(cat "$filter_rc" 2>/dev/null || echo unknown)
rm -f "$filter_rc"
restore_failed() {
	tail -n 20 "$backup_dir/restore.log" >&2
	die "the restore failed: $1 (full log: $backup_dir/restore.log). The new cluster is incomplete and the stack will not start on it. $legacy_vol is untouched; remove the new volume with
    $remove_new_hint
and run the script again once the cause is fixed."
}
[ "$frc" = 0 ] || restore_failed "reading the dump failed (status $frc)"
[ "$rc" = 0 ] || restore_failed "psql exited with status $rc"
# Belt and braces: psql stops at the first error, but a lost connection must
# never pass.
if grep -E 'ERROR:|FATAL:|PANIC:|connection to server was lost|server closed the connection' \
	"$backup_dir/restore.log" >/dev/null; then
	restore_failed "the log reports an error"
fi

say "Updating planner statistics"
docker exec "$new_ctr" vacuumdb -q -h /var/run/postgresql -U "$pg_user" --all --analyze-only ||
	die "vacuumdb failed; the restore may be incomplete. $legacy_vol is untouched; remove the new volume with
    $remove_new_hint
and run the script again."

say "Taking an inventory of the new cluster"
inventory "$new_ctr" "$backup_dir/inventory-new.txt" ||
	die "could not take the inventory of the new cluster. $legacy_vol is untouched; remove the new volume with
    $remove_new_hint
and run the script again."
if ! diff -u "$backup_dir/inventory-old.txt" "$backup_dir/inventory-new.txt" >"$backup_dir/inventory.diff"; then
	cat "$backup_dir/inventory.diff" >&2
	die "the old and new clusters differ (see above; - is the old cluster, + the new one). The new cluster is incomplete and the stack will not start on it. $legacy_vol is untouched; remove the new volume with
    $remove_new_hint
and run the script again."
fi
inv=$backup_dir/inventory-new.txt
say "  identical: every table's rows, and the tables, indexes, constraints, triggers,"
say "  functions, views, sequences and extensions of every database"
say "  $pg_db: $(field "$inv" tables) tables, $(field "$inv" indexes) indexes, $(field "$inv" triggers) triggers, $(field "$inv" sequences) sequences"
for t in users organizations teams inboxes emails attachments domains webhooks audit_logs; do
	awk -v db="$pg_db" -v t="public.$t" '$1 == db && $2 == "rows" && $3 == t { printf "     %s: %s rows\n", $3, $4 }' "$inv"
done
grep "^$pg_db schema_migrations " "$inv" | sed "s/^$pg_db /     /" || true
psql_in "$new_ctr" postgres "SELECT version()" >"$backup_dir/new-version.txt"

record "state=complete
started_at=$started_at
upgraded_at=$(date -u '+%Y-%m-%d %H:%M:%S UTC')
from_major=$old_major
to_major=$new_major
legacy_volume=$legacy_vol
legacy_pg_control_sha256=$legacy_ctl_sum" || die "cannot write the upgrade record into $new_vol"

say "Stopping the temporary PostgreSQL $new_major server"
docker stop -t 60 "$new_ctr" >/dev/null

cat <<EOF

PostgreSQL $old_major -> $new_major upgrade complete: the new cluster matches the old one.

Start the stack:
    $dc_hint up -d

Kept:
    $legacy_vol (volume, untouched): the PostgreSQL $old_major data
    $(q "$backup_dir"): the dump, both inventories and the restore log.
    The dump holds every row and the role's password hash; keep it private.

To roll back (anything written after the upgrade is lost):
    $dc_hint down    # never with -v, which removes every volume
    docker volume rm $(q "$new_vol") $(q "$redis_vol")
    git checkout <the previous release, e.g. v1.27.2>
    $dc_hint up -d
The previous release reads $legacy_vol, which this script did not change.
$new_vol goes because it is out of date as soon as the previous release
writes to $legacy_vol (1.28 refuses to start on it then), and $redis_vol
because Redis 7 cannot read the files Redis 8 writes.

Only once 1.28 has run long enough that you will not roll back, reclaim the space:
    docker volume rm $legacy_vol
    rm -r $(q "$backup_dir")
EOF
