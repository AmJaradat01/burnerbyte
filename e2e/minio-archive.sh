#!/bin/sh
# The e2e stack's second MinIO bucket, for moving stored files between two
# providers: a bucket and a user whose policy is limited to it, on the
# bundled MinIO. Throwaway values from scripts/e2e.sh; not for deployments.
set -eu

LOG_TAG=minio-archive
. /deploy/lib.sh

: "${MINIO_ENDPOINT:=http://minio:9000}"
: "${MINIO_ROOT_USER:?}"
: "${MINIO_ROOT_PASSWORD_FILE:=/run/secrets/burnerbyte/minio_root_password}"
: "${ARCHIVE_BUCKET:?}"
: "${ARCHIVE_USER:?}"
: "${ARCHIVE_PASSWORD:?}"
POLICY=e2e-archive-rw

MC_CONFIG_DIR=$(mktemp -d)
export MC_CONFIG_DIR
trap 'rm -rf "$MC_CONFIG_DIR"' EXIT

scheme=${MINIO_ENDPOINT%%://*}
hostport=${MINIO_ENDPOINT#*://}
MC_HOST_bb="$scheme://$(urlencode "$MINIO_ROOT_USER"):$(urlencode "$(read_secret "$MINIO_ROOT_PASSWORD_FILE")")@$hostport"
export MC_HOST_bb

tries=0
until mc ready bb >/dev/null 2>&1; do
	tries=$((tries + 1))
	[ "$tries" -lt 30 ] || die "minio at $MINIO_ENDPOINT did not become ready"
	sleep 2
done

mc mb --ignore-existing "bb/$ARCHIVE_BUCKET" >/dev/null
cat >"$MC_CONFIG_DIR/policy.json" <<JSON
{
  "Version": "2012-10-17",
  "Statement": [
    { "Effect": "Allow", "Action": ["s3:GetBucketLocation", "s3:ListBucket", "s3:ListBucketMultipartUploads"],
      "Resource": ["arn:aws:s3:::$ARCHIVE_BUCKET"] },
    { "Effect": "Allow", "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts"],
      "Resource": ["arn:aws:s3:::$ARCHIVE_BUCKET/*"] }
  ]
}
JSON
mc admin policy create bb "$POLICY" "$MC_CONFIG_DIR/policy.json" >/dev/null
mc admin user add bb "$ARCHIVE_USER" "$ARCHIVE_PASSWORD" >/dev/null
if ! mc admin user info bb "$ARCHIVE_USER" --json | grep -q "\"policyName\": *\"[^\"]*$POLICY"; then
	mc admin policy attach bb "$POLICY" --user "$ARCHIVE_USER" >/dev/null
fi
log "bucket $ARCHIVE_BUCKET and user $ARCHIVE_USER ready"
