#!/bin/sh
# Provisions object storage for the application with least privilege:
#
#   * creates the attachments bucket;
#   * creates a policy that allows object read/write/delete in that bucket
#     only — no other bucket, no admin API, no bucket deletion or policy
#     changes;
#   * creates (or updates the secret of) an application user bound to it.
#
# api and smtpd then use that user, so a leaked application credential cannot
# read other buckets or reconfigure the server, and the root credential never
# leaves the minio and minio-init containers. Idempotent: safe on every boot.
set -eu

LOG_TAG=minio-init
# shellcheck source=deploy/lib.sh
. "$(dirname "$0")/lib.sh"

: "${MINIO_ENDPOINT:=http://minio:9000}"
: "${MINIO_ROOT_USER:?MINIO_ROOT_USER is required}"
: "${MINIO_ROOT_PASSWORD_FILE:=/run/secrets/burnerbyte/minio_root_password}"
: "${MINIO_APP_USER:=burnerbyte-app}"
: "${MINIO_APP_PASSWORD_FILE:=/run/secrets/burnerbyte/minio_app_password}"
: "${MINIO_BUCKET:=burnerbyte}"
POLICY=burnerbyte-attachments-rw

case $MINIO_BUCKET in
*[!a-z0-9.-]* | '') die "MINIO_BUCKET '$MINIO_BUCKET' is not a valid bucket name" ;;
esac
[ "$MINIO_APP_USER" != "$MINIO_ROOT_USER" ] || die "MINIO_APP_USER must differ from MINIO_ROOT_USER"

root_password=$(read_secret "$MINIO_ROOT_PASSWORD_FILE")
app_password=$(read_secret "$MINIO_APP_PASSWORD_FILE")

MC_CONFIG_DIR=$(mktemp -d)
export MC_CONFIG_DIR
trap 'rm -rf "$MC_CONFIG_DIR"' EXIT

# Credentials through MC_HOST_<alias> rather than `mc alias set`, so they are
# neither written to an mc config file nor placed on a command line.
scheme=${MINIO_ENDPOINT%%://*}
hostport=${MINIO_ENDPOINT#*://}
use_root() {
	MC_HOST_bb="$scheme://$(urlencode "$MINIO_ROOT_USER"):$(urlencode "$1")@$hostport"
	export MC_HOST_bb
}
use_root "$root_password"

tries=0
until mc ready bb >/dev/null 2>&1; do
	tries=$((tries + 1))
	[ "$tries" -lt 30 ] || die "minio at $MINIO_ENDPOINT did not become ready"
	sleep 2
done

# MinIO reads its root password only at start, so after MINIO_ROOT_PASSWORD is
# changed in .env a still-running server accepts only the previous one until
# its container is recreated. Provision with the previous password in that
# case rather than failing, and say what applies the new one.
if ! mc admin info bb >/dev/null 2>&1; then
	previous_file="$MINIO_ROOT_PASSWORD_FILE.previous"
	[ -s "$previous_file" ] || die "minio rejected the root credentials; check MINIO_ROOT_USER"
	use_root "$(read_secret "$previous_file")"
	mc admin info bb >/dev/null 2>&1 || die "minio rejected both the current and the previous root password"
	log "minio still runs with the previous root password; apply the new one with: docker compose up -d --force-recreate minio"
fi

mc mb --ignore-existing "bb/$MINIO_BUCKET" >/dev/null
log "bucket $MINIO_BUCKET present"

policy_file="$MC_CONFIG_DIR/policy.json"
cat >"$policy_file" <<JSON
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": [
        "s3:GetBucketLocation",
        "s3:ListBucket",
        "s3:ListBucketMultipartUploads"
      ],
      "Resource": ["arn:aws:s3:::$MINIO_BUCKET"]
    },
    {
      "Effect": "Allow",
      "Action": [
        "s3:GetObject",
        "s3:PutObject",
        "s3:DeleteObject",
        "s3:AbortMultipartUpload",
        "s3:ListMultipartUploadParts"
      ],
      "Resource": ["arn:aws:s3:::$MINIO_BUCKET/*"]
    }
  ]
}
JSON
# `policy create` replaces an existing policy of the same name, so a bucket
# rename in .env is picked up on the next boot.
mc admin policy create bb "$POLICY" "$policy_file" >/dev/null
log "policy $POLICY scoped to bucket $MINIO_BUCKET"

# `user add` on an existing user updates its secret, keeping it in step with
# the secrets volume. mc offers no stdin form for the secret; this container
# is single-purpose and exits immediately, so the window is this process only.
mc admin user add bb "$MINIO_APP_USER" "$app_password" >/dev/null

# Attaching an already-attached policy is an error in mc, so check first.
if mc admin user info bb "$MINIO_APP_USER" --json |
	grep -Eq "\"policyName\": *\"([^\"]*,)?$POLICY(,[^\"]*)?\""; then
	log "user $MINIO_APP_USER already bound to $POLICY"
else
	mc admin policy attach bb "$POLICY" --user "$MINIO_APP_USER" >/dev/null
	log "user $MINIO_APP_USER bound to $POLICY"
fi
