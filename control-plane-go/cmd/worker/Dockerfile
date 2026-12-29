# syntax=docker/dockerfile:1
FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/root/.cache/go-build --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/worker ./cmd/worker

# Railpack builds repos without a Dockerfile. Its own stage, so the final image
# gains only the two binaries, not bash or curl. Both binaries take their arch
# from TARGETARCH (one source), so a later FROM --platform=$BUILDPLATFORM still
# installs the target's binaries.
# - railpack: RAILPACK_VERSION must equal the config default (config_test).
#   install-railpack.sh checks the asset against the release's checksums.txt
#   AND against RAILPACK_SHA256_* pinned here (SEC-6: a replaced release fails).
# - mise: the version Railpack pins (railpack core/mise/version.txt), equal to
#   build.RailpackMiseVersion (cmd/worker startup_test). Railpack would download
#   it into /tmp at prepare time, unverified; the worker's /tmp is a noexec
#   tmpfs. So the image bakes it, verified against MISE_SHA256_* (copied from
#   that mise release's SHASUMS256.txt), and worker startup links it where
#   Railpack looks (RAILPACK_MISE_BIN, CTO-1).
# Bumping Railpack: see the runbook (prod-compose.md, "Railpack toolchain") for
# every value that changes together.
FROM alpine:3.23 AS railpack
RUN apk add --no-cache bash curl
ARG RAILPACK_VERSION=0.46.2
ARG RAILPACK_SHA256_AMD64=95342c705a29a0bed31108d03726dbdfb9d4e128464926e13430ce2cf3ebca6c
ARG RAILPACK_SHA256_ARM64=0b78b33ae8c3331a8442a0956959dea3b5febda0de1525d8c088c7544c779984
ARG MISE_VERSION=2026.12.12
ARG MISE_SHA256_AMD64=c5aa34194e0c71f0b6d405f7a1582dfac14026a53289a97757e10e670577411a
ARG MISE_SHA256_ARM64=bbd0bebac1ebd8a21a2bdc6e6b2727bbcb8ccaae7a28962e5f10c7dcb70df05b
ARG TARGETARCH
COPY scripts/install-railpack.sh /usr/local/bin/install-railpack.sh
RUN set -eu; \
    case "${TARGETARCH:?TARGETARCH is not set: build with BuildKit}" in \
      amd64) rp_sum="$RAILPACK_SHA256_AMD64"; mise_arch=x64; mise_sum="$MISE_SHA256_AMD64" ;; \
      arm64) rp_sum="$RAILPACK_SHA256_ARM64"; mise_arch=arm64; mise_sum="$MISE_SHA256_ARM64" ;; \
      *) echo "unsupported architecture: $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    RAILPACK_TARGET_ARCH="$TARGETARCH" install-railpack.sh "$RAILPACK_VERSION" /out "$rp_sum"; \
    asset="mise-v${MISE_VERSION}-linux-${mise_arch}-musl.tar.gz"; \
    curl --fail --silent --show-error --location --proto '=https' --tlsv1.2 \
      --connect-timeout 20 --max-time 300 --retry 2 -o "/tmp/$asset" \
      "https://github.com/jdx/mise/releases/download/v${MISE_VERSION}/$asset"; \
    echo "$mise_sum  /tmp/$asset" | sha256sum -c -; \
    mkdir -p /tmp/mise; \
    tar -xzf "/tmp/$asset" -C /tmp/mise mise/bin/mise; \
    test -f /tmp/mise/mise/bin/mise && test ! -L /tmp/mise/mise/bin/mise; \
    install -m 0755 /tmp/mise/mise/bin/mise "/out/mise-${MISE_VERSION}"; \
    rm -rf /tmp/mise "/tmp/$asset"

# The worker drives the host's Docker through /var/run/docker.sock (mounted in
# compose). That access is root-equivalent on the host: see spec §12.
FROM alpine:3.23
ARG MISE_VERSION=2026.12.12
RUN apk add --no-cache docker-cli docker-cli-buildx git ca-certificates tini
COPY --from=build /out/worker /usr/local/bin/worker
COPY --from=railpack --chown=root:root --chmod=0755 /out/railpack /usr/local/bin/railpack
COPY --from=railpack --chown=root:root --chmod=0755 /out/mise-${MISE_VERSION} /opt/railpack/mise-${MISE_VERSION}
ENV RAILPACK_MISE_BIN=/opt/railpack/mise-${MISE_VERSION}
# tini is PID 1 so orphaned git/buildx children are reaped, not left as zombies.
ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/worker"]
