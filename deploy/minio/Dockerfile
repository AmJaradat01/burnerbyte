# MinIO server and client for the bundled stack, built from upstream source.
#
# MinIO no longer publishes free images: quay.io/minio/minio answers 401 to
# anonymous pulls. This builds the same release the stack used to pull,
# RELEASE.2025-09-07T16-13-09Z, with the mc release of that time, and lays the
# result out like the official image (same binaries, entrypoint, command,
# environment, volume and port), so existing data volumes keep working.
#
# Supply chain: the sources are fetched as Go modules at pinned commits and
# checked against the Go checksum database (sum.golang.org), which records
# the hash of every published module version; a tampered download fails the
# build. Both base images are pinned by digest, the same ones the app's
# Dockerfile uses. The build needs proxy.golang.org and sum.golang.org (or a
# GOPROXY you set), takes a few minutes once, and is cached afterwards.
#
# To move to another release, change the four values below together: the
# commit a release tag points at is `git ls-remote https://github.com/minio/minio
# 'refs/tags/RELEASE.<date>^{}'` (and the same for minio/mc).

FROM golang:1.27.5-alpine3.25@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build

ARG MINIO_RELEASE=RELEASE.2025-09-07T16-13-09Z
ARG MINIO_COMMIT=07c3a429bfed433e49018cb0f78a52145d4bedeb
ARG MC_RELEASE=RELEASE.2025-08-13T08-35-41Z
ARG MC_COMMIT=7394ce0dd2a80935aded936b09fa12cbb3cb8096

ENV CGO_ENABLED=0 GOFLAGS=-trimpath GOTOOLCHAIN=local

# A module version for a commit is v0.0.0-<UTC commit time>-<12-char hash>;
# the release tag encodes that time. The -X flags are the ones MinIO's own
# release build sets (buildscripts/gen-ldflags.go), so `minio --version`,
# the console and update checks report the release, not "DEVELOPMENT".
RUN set -eu; \
    modver() { t=$(echo "$1" | sed -E 's/^RELEASE\.([0-9]{4})-([0-9]{2})-([0-9]{2})T([0-9]{2})-([0-9]{2})-([0-9]{2})Z$/\1\2\3\4\5\6/'); echo "v0.0.0-$t-$(echo "$2" | cut -c1-12)"; }; \
    isotime() { echo "$1" | sed -E 's/^RELEASE\.([0-9-]{10})T([0-9]{2})-([0-9]{2})-([0-9]{2})Z$/\1T\2:\3:\4Z/'; }; \
    flags() { echo "-s -w -X github.com/minio/$1/cmd.Version=$(isotime "$2") -X github.com/minio/$1/cmd.CopyrightYear=$(echo "$2" | cut -c9-12) -X github.com/minio/$1/cmd.ReleaseTag=$2 -X github.com/minio/$1/cmd.CommitID=$3 -X github.com/minio/$1/cmd.ShortCommitID=$(echo "$3" | cut -c1-12)"; }; \
    go install -ldflags "$(flags minio "$MINIO_RELEASE" "$MINIO_COMMIT")" "github.com/minio/minio@$(modver "$MINIO_RELEASE" "$MINIO_COMMIT")"; \
    go install -ldflags "$(flags mc "$MC_RELEASE" "$MC_COMMIT")" "github.com/minio/mc@$(modver "$MC_RELEASE" "$MC_COMMIT")"; \
    mkdir -p /licenses; \
    cp "$(go env GOMODCACHE)/github.com/minio/minio@$(modver "$MINIO_RELEASE" "$MINIO_COMMIT")/LICENSE" /licenses/LICENSE; \
    cp "$(go env GOMODCACHE)/github.com/minio/minio@$(modver "$MINIO_RELEASE" "$MINIO_COMMIT")/CREDITS" /licenses/CREDITS; \
    /go/bin/minio --version; /go/bin/mc --version

FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS minio

ARG MINIO_RELEASE=RELEASE.2025-09-07T16-13-09Z
LABEL org.opencontainers.image.title="MinIO (built from source for BurnerByte)" \
      org.opencontainers.image.version="${MINIO_RELEASE}" \
      org.opencontainers.image.source="https://github.com/minio/minio" \
      org.opencontainers.image.licenses="AGPL-3.0-only"

# As in the official image. The *_FILE names are relative to /run/secrets;
# a variable set by the deployment (the stack sets MINIO_ROOT_PASSWORD_FILE)
# overrides them. MC_CONFIG_DIR keeps mc's config out of the data volume.
ENV MINIO_ACCESS_KEY_FILE=access_key \
    MINIO_SECRET_KEY_FILE=secret_key \
    MINIO_ROOT_USER_FILE=access_key \
    MINIO_ROOT_PASSWORD_FILE=secret_key \
    MINIO_KMS_SECRET_KEY_FILE=kms_master_key \
    MINIO_CONFIG_ENV_FILE=config.env \
    MC_CONFIG_DIR=/tmp/.mc

# Alpine security fixes released after the pinned base (busybox, OpenSSL),
# as in the app images.
RUN apk upgrade --no-cache
COPY --from=build /go/bin/minio /go/bin/mc /usr/bin/
COPY --from=build /licenses/ /licenses/
COPY docker-entrypoint.sh /usr/bin/docker-entrypoint.sh

EXPOSE 9000
VOLUME ["/data"]

# Runs as root, as the official image does, so a data volume it wrote keeps
# its ownership and permissions.
ENTRYPOINT ["/usr/bin/docker-entrypoint.sh"]
CMD ["minio"]
