#!/bin/sh
# Starts redis with its password taken from a file instead of the command
# line. `redis-server --requirepass X` puts X in the process table and in
# `docker inspect`; a config file written at start-up, readable only by the
# redis user, puts it nowhere else.
set -eu

LOG_TAG=redis
# shellcheck source=deploy/lib.sh
. "$(dirname "$0")/lib.sh"

: "${REDIS_PASSWORD_FILE:=/run/secrets/burnerbyte/redis_password}"
conf=/usr/local/etc/redis/redis.conf

password=$(read_secret "$REDIS_PASSWORD_FILE")
# redis.conf double-quoted strings honour \\ and \" escapes.
escaped=$(printf '%s' "$password" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g')

# The directory stays traversable for the redis user; the file itself is 0600.
mkdir -p "$(dirname "$conf")"
chmod 0755 "$(dirname "$conf")"
umask 077
{
	echo '# Generated at container start by deploy/redis-entrypoint.sh.'
	echo 'bind * -::*'
	echo 'protected-mode yes'
	echo 'port 6379'
	echo 'dir /data'
	printf 'requirepass "%s"\n' "$escaped"
} >"$conf"
# The official redis image runs redis-server as the redis user; the Valkey
# image (a drop-in alternative, see UPGRADING.md) runs valkey-server as
# valkey. Its entrypoint drops privileges only for valkey-server, so the
# server is named exactly as each image expects.
if command -v valkey-server >/dev/null 2>&1; then
	server=valkey-server
	owner=valkey
else
	server=redis-server
	owner=redis
fi
# The image's entrypoint drops to that user before starting the server.
chown "$owner:$owner" "$conf" 2>/dev/null || true

exec docker-entrypoint.sh "$server" "$conf" "$@"
