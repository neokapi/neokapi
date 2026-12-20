# Bowrain function runner: runs hosted function modules with no credentials.
# The image holds one static binary and the CA bundle, nothing else: no
# shell, no package manager, no writable directory. ECS runs it with a
# read-only root filesystem and every capability dropped
# (bowrain-infra modules/function-runner).
#
# Build: docker build -f bowrain/docker/function-runner/Dockerfile .

# ── Stage 1: Build the runner binary ─────────────────────────────────────
FROM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder
WORKDIR /src

# Module downloads, as the server and worker images take them, so the layer
# is shared.
COPY go.work go.mod go.sum ./
COPY host/go.mod host/go.sum ./host/
COPY cli/go.mod cli/go.sum ./cli/
COPY kapi/go.mod kapi/go.sum ./kapi/
COPY apps/kapi-desktop/go.mod apps/kapi-desktop/go.sum ./apps/kapi-desktop/
COPY bowrain/go.mod bowrain/go.sum ./bowrain/
COPY bowrain/core/go.mod bowrain/core/go.sum ./bowrain/core/
COPY bowrain/plugin/go.mod bowrain/plugin/go.sum ./bowrain/plugin/
RUN export GOWORK=off \
    && go mod download \
    && cd bowrain && go mod download

COPY . .

ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown
RUN --mount=type=cache,target=/root/.cache/go-build \
    cd bowrain && CGO_ENABLED=0 go build -trimpath \
    -ldflags="-s -w -X github.com/neokapi/neokapi/core/version.Version=${VERSION} -X github.com/neokapi/neokapi/core/version.Commit=${COMMIT} -X github.com/neokapi/neokapi/core/version.BuildDate=${BUILD_DATE}" \
    -o /out/function-runner ./cmd/function-runner

# ── Stage 2: The CA bundle, for the presigned HTTPS blob URLs ────────────
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS certs
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates

# ── Stage 3: Runtime ─────────────────────────────────────────────────────
FROM scratch
COPY --from=certs /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=builder /out/function-runner /function-runner
# The fixed unprivileged id the task definition names.
USER 10001:10001
EXPOSE 8090
ENTRYPOINT ["/function-runner"]
