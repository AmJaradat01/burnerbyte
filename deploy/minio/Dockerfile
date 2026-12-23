# MinIO server and client for the bundled stack, built from upstream source.
#
# MinIO no longer publishes free images (quay.io/minio/minio answers 401 to
# anonymous pulls), and minio/minio is no longer maintained: its README says
# so, its source-only releases end at RELEASE.2025-10-15T17-29-55Z, and the
# last code change is from 2025-10-23. This builds the last commit on its
# default branch, and the last commit of minio/mc, and lays the result out
# like the official image (same binaries, entrypoint, command, environment,
# volume and port), so existing data volumes keep working.
#
#   minio  7aac2a2c5b7c882e68c1ce017d8256be2feea27f  2026-02-12T20:18:48Z
#          (last code change 10b0a234, 2025-10-23; includes the fix for
#          CVE-2025-62506, c1a49490, 2025-10-15)
#   mc     77f82e18b5401a65958f1619df6ebb994634bd88  2025-11-06T16:25:29Z
#
# Dependencies: upstream's go.mod pins libraries with known HIGH and CRITICAL
# vulnerabilities that upstream will not fix any more, so the build uses a
# patched dependency set, committed here as minio.go.mod/.sum and
# mc.go.mod/.sum: each vulnerable module raised to the lowest version that
# fixes all of its advisories (higher only where another bumped module
# requires it), then `go mod tidy`. CONTRIBUTING.md has the list and how to
# regenerate them.
#
# Supply chain: build.sh fetches each module at its pinned commit through the
# Go module proxy, and Go checks it and every dependency against the Go
# checksum database (sum.golang.org); the build then fails unless go.mod is
# unchanged and every checksum matches the committed go.sum. Both base images
# are pinned by digest, the same ones the app's Dockerfile uses. The build
# needs proxy.golang.org and sum.golang.org (or a GOPROXY you set), takes a few
# minutes once, and is cached afterwards.

FROM golang:1.27.5-alpine3.25@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build

ARG MINIO_COMMIT=7aac2a2c5b7c882e68c1ce017d8256be2feea27f
ARG MINIO_COMMIT_TIME=2026-02-12T20:18:48Z
ARG MC_COMMIT=77f82e18b5401a65958f1619df6ebb994634bd88
ARG MC_COMMIT_TIME=2025-11-06T16:25:29Z

ENV CGO_ENABLED=0 GOFLAGS=-trimpath GOTOOLCHAIN=local

COPY build.sh minio.go.mod minio.go.sum mc.go.mod mc.go.sum /overlay/
RUN sh /overlay/build.sh minio "$MINIO_COMMIT" "$MINIO_COMMIT_TIME" \
 && sh /overlay/build.sh mc "$MC_COMMIT" "$MC_COMMIT_TIME"

FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS minio

ARG MINIO_COMMIT=7aac2a2c5b7c882e68c1ce017d8256be2feea27f
LABEL org.opencontainers.image.title="MinIO (built from source for BurnerByte)" \
      org.opencontainers.image.revision="${MINIO_COMMIT}" \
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
