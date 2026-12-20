#!/bin/sh
# Exercises every migration in both directions against a scratch database.
#
#   1. Start from an empty schema (down -all).
#   2. Walk up one migration at a time to head. At each step, verify the
#      version, then round-trip the step just applied (down 1, up 1) and verify
#      again — so every .down.sql is run against the exact schema its .up.sql
#      produced, and every .up.sql is shown to re-apply cleanly after it.
#   3. Finish with a full down to empty and a full up to head, the path a
#      fresh install and a full rollback take.
#
# Runs against TEST_DATABASE_URL only, and refuses to run when that is unset or
# equals DATABASE_URL: it drops every table more than once.
set -eu

MIGRATIONS_DIR=${MIGRATIONS_DIR:-migrations}

if [ -z "${TEST_DATABASE_URL:-}" ]; then
	echo "migrate-test: TEST_DATABASE_URL is not set." >&2
	echo "  It must point at a scratch database; this target drops every table in it." >&2
	echo "  e.g. TEST_DATABASE_URL=postgres://burnerbyte:burnerbyte@localhost:5432/burnerbyte_test?sslmode=disable" >&2
	echo "  (create it with: make migrate-test-db)" >&2
	exit 1
fi
if [ -n "${DATABASE_URL:-}" ] && [ "$TEST_DATABASE_URL" = "$DATABASE_URL" ]; then
	echo "migrate-test: TEST_DATABASE_URL equals DATABASE_URL; refusing to drop the development database." >&2
	exit 1
fi
command -v migrate >/dev/null 2>&1 || {
	echo "migrate-test: the golang-migrate CLI is not installed (https://github.com/golang-migrate/migrate)." >&2
	exit 1
}

m() {
	migrate -database "$TEST_DATABASE_URL" -path "$MIGRATIONS_DIR" "$@"
}

# quiet ARGS... — run a migrate step, printing its log only if it fails.
quiet() {
	_log=$(m "$@" 2>&1) || {
		printf '%s\n' "$_log" >&2
		return 1
	}
}

# Current version as a plain number; 0 for an empty schema. Fails on a dirty
# database, which means the last step died half-way.
current_version() {
	_out=$(m version 2>&1) || {
		case $_out in
		*"no migration"*) echo 0; return 0 ;;
		esac
		echo "migrate-test: cannot read version: $_out" >&2
		return 1
	}
	case $_out in
	*dirty*)
		echo "migrate-test: database is dirty: $_out" >&2
		return 1
		;;
	esac
	printf '%s\n' "$_out" | tail -n 1 | tr -d ' '
}

expect_version() {
	_got=$(current_version)
	if [ "$_got" != "$1" ]; then
		echo "migrate-test: expected version $1 after $2, got $_got" >&2
		exit 1
	fi
}

# Versions in apply order, leading zeros stripped ("000007" -> "7").
versions=$(for f in "$MIGRATIONS_DIR"/*.up.sql; do
	b=${f##*/}
	v=${b%%_*}
	v=$(printf '%s' "$v" | sed 's/^0*//')
	echo "${v:-0}"
done | sort -n)
[ -n "$versions" ] || { echo "migrate-test: no migrations in $MIGRATIONS_DIR" >&2; exit 1; }

# Every up needs a down, or the round-trip below cannot be meaningful.
missing=0
for f in "$MIGRATIONS_DIR"/*.up.sql; do
	d=${f%.up.sql}.down.sql
	if [ ! -f "$d" ]; then
		echo "migrate-test: $f has no matching ${d##*/}" >&2
		missing=1
	fi
done
[ "$missing" -eq 0 ] || exit 1

total=$(printf '%s\n' "$versions" | wc -l | tr -d ' ')
head_version=$(printf '%s\n' "$versions" | tail -n 1)

echo "Resetting the test database to an empty schema..."
quiet down -all || {
	echo "migrate-test: 'down -all' failed; if the database is dirty, fix or recreate it (make migrate-test-db)" >&2
	exit 1
}
expect_version 0 "down -all"

echo "Walking $total migrations up one at a time, round-tripping each..."
prev=0
for v in $versions; do
	quiet up 1 || { echo "migrate-test: up to $v failed" >&2; exit 1; }
	expect_version "$v" "up to $v"
	quiet down 1 || { echo "migrate-test: down from $v failed" >&2; exit 1; }
	expect_version "$prev" "down from $v"
	quiet up 1 || { echo "migrate-test: re-applying $v after its down failed" >&2; exit 1; }
	expect_version "$v" "re-applying $v"
	echo "  $v ok"
	prev=$v
done

echo "Full down to empty..."
quiet down -all || { echo "migrate-test: full down failed" >&2; exit 1; }
expect_version 0 "full down"

echo "Full up to head ($head_version)..."
quiet up || { echo "migrate-test: full up failed" >&2; exit 1; }
expect_version "$head_version" "full up"

echo "All $total migrations passed."
