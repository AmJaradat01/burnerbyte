# MinIO for the end-to-end stack, built from the upstream source of the same
# release docker-compose.yml names (RELEASE.2025-09-07T16-13-09Z, and the mc
# release of that time). quay.io/minio/minio refuses anonymous pulls from CI
# runners, so the suite builds the server instead of pulling it. Modules come
# through the Go proxy and are checked against the checksum database.
FROM golang:1.27.5-alpine3.25@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
# RELEASE.2025-09-07T16-13-09Z is commit 07c3a429bfed.
RUN go install github.com/minio/minio@v0.0.0-20250907161309-07c3a429bfed
# RELEASE.2025-08-13T08-35-41Z is commit 7394ce0dd2a8.
RUN go install github.com/minio/mc@v0.0.0-20250813083541-7394ce0dd2a8

FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
COPY --from=build /go/bin/minio /go/bin/mc /usr/bin/
ENTRYPOINT ["/usr/bin/minio"]
