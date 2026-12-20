# ── Build stage ──
# Base images are pinned by digest so a rebuild cannot silently pick up a
# different image under the same tag; Dependabot proposes digest updates. The
# tag is kept alongside for readability and is not what gets pulled.
FROM golang:1.26.8-alpine3.23@sha256:a8fa79c5bd40d880b52bd3b6d7669ecdcfd00e85facdd427d279efb5ddd79cb1 AS builder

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
FROM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2 AS api
# uid 1000 is fixed rather than "next free" because docker-compose.yml's
# init-secrets chowns the secret files to it, and existing attachment volumes
# are already owned by it.
RUN apk add --no-cache ca-certificates tzdata && adduser -D -H -u 1000 appuser
COPY --from=builder /bin/api /usr/local/bin/api
COPY migrations /migrations
RUN mkdir -p /data/attachments && chown appuser:appuser /data/attachments
USER appuser
EXPOSE 8080
ENTRYPOINT ["api"]

# ── SMTP image ──
FROM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2 AS smtpd
RUN apk add --no-cache ca-certificates tzdata && adduser -D -H -u 1000 appuser
COPY --from=builder /bin/smtpd /usr/local/bin/smtpd
# Same local-storage fallback as the api image: if MinIO is unreachable at boot
# the binary falls back to ./data/attachments, which must be writable by appuser.
# /data/spool holds accepted mail until it is stored (smtp.spool_dir); compose
# mounts a named volume there so it survives restarts and image upgrades.
RUN mkdir -p /data/attachments /data/spool && chown appuser:appuser /data/attachments /data/spool
USER appuser
EXPOSE 2525
ENTRYPOINT ["smtpd"]
