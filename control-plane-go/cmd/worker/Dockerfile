# syntax=docker/dockerfile:1
FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/root/.cache/go-build --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/worker ./cmd/worker

# The worker drives the host's Docker through /var/run/docker.sock (mounted in
# compose). That access is root-equivalent on the host: see spec §12.
FROM alpine:3.23
RUN apk add --no-cache docker-cli docker-cli-buildx git ca-certificates tini
COPY --from=build /out/worker /usr/local/bin/worker
# tini is PID 1 so orphaned git/buildx children are reaped, not left as zombies.
ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/worker"]
