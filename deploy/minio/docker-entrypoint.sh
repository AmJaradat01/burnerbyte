#!/bin/sh
# The official MinIO image's entrypoint: arguments that do not start with
# "minio" are passed to the server, so `command: server /data` works as it did
# with quay.io/minio/minio. (Its deprecated MINIO_USERNAME switch is left out.)
set -e
if [ "${1}" != "minio" ] && [ -n "${1}" ]; then
	set -- minio "$@"
fi
exec "$@"
