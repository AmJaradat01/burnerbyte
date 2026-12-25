# ── Build stage ──
# Base images are pinned by digest so a rebuild cannot silently pick up a
# different image under the same tag; Dependabot proposes digest updates. The
# tag is kept alongside for readability and is not what gets pulled.
FROM golang:1.27.5-alpine3.25@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder

RUN apk add --no-cache git

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# Stamped into main.Version and surfaced by GET /api/v1/admin/version, the
# sidebar badge and Settings → System. .dockerignore excludes .git, so the build
# cannot run `git describe` itself; docker-compose and the Makefile pass it in.
# A bare `docker build` with no --build-arg reports "dev", which is accurate.
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -ldflags "-X main.Version=${VERSION}" -o /bin/api ./cmd/api
RUN CGO_ENABLED=0 go build -ldflags "-X main.Version=${VERSION}" -o /bin/smtpd ./cmd/smtpd

# ── API image ──
# No config.yaml is baked in: the binary boots fully from environment variables
# (every operational key has a registered default since v1.0.3), and config.yaml
# is gitignored/per-deployment, so copying it would break the build on a clean
# checkout. Mount one at /etc/burnerbyte/config.yaml to override via file instead.
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS api
# uid 1000 is fixed rather than "next free" because docker-compose.yml's
# init-secrets chowns the secret files to it, and existing attachment volumes
# are already owned by it. `apk upgrade` applies Alpine security fixes released
# after the pinned base image (busybox, OpenSSL), so a rebuild ships them
# without waiting for a new digest.
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates tzdata && adduser -D -H -u 1000 appuser
COPY --from=builder /bin/api /usr/local/bin/api
# The license terms travel with every image (the Elastic License 2.0 requires
# that anyone who gets a copy also gets the terms).
LABEL org.opencontainers.image.licenses="Elastic-2.0"
COPY LICENSE NOTICE /usr/share/licenses/burnerbyte/
COPY migrations /migrations
RUN mkdir -p /data/attachments && chown appuser:appuser /data/attachments
USER appuser
EXPOSE 8080
ENTRYPOINT ["api"]

# ── SMTP image ──
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS smtpd
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates tzdata && adduser -D -H -u 1000 appuser
COPY --from=builder /bin/smtpd /usr/local/bin/smtpd
LABEL org.opencontainers.image.licenses="Elastic-2.0"
COPY LICENSE NOTICE /usr/share/licenses/burnerbyte/
# /data/attachments is the default directory of local-disk attachment storage
# (./data/attachments from the working directory /), writable by appuser.
# /data/spool holds accepted mail until it is stored (smtp.spool_dir); compose
# mounts a named volume there so it survives restarts and image upgrades.
RUN mkdir -p /data/attachments /data/spool && chown appuser:appuser /data/attachments /data/spool
USER appuser
EXPOSE 2525
ENTRYPOINT ["smtpd"]
