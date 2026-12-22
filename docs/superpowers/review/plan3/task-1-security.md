# Plan 3 Task 1: Security review

Commit: `524b40b` build(go): container images for api and worker
Files: `control-plane-go/.dockerignore`, `control-plane-go/cmd/api/Dockerfile`, `control-plane-go/cmd/worker/Dockerfile`
Reviewer: Security (role brief `docs/superpowers/agents/security.md`)

## Tool output

### gitleaks (repo root)
```
$ gitleaks git --redact --no-banner --log-opts=524b40b^!
INF 1 commits scanned.
INF scanned ~1037 bytes (1.04 KB) in 47.4ms
INF no leaks found
EXIT 0
```

### govulncheck (source, control-plane-go)
Exit 3. 11 reachable vulnerabilities. This commit adds no Go code, but the Dockerfiles pin the toolchain that compiles these into the shipped images (see SEC-1).
```
#1  GO-2026-7052 golang.org/x/net@v0.60.0       ReverseProxy trailers CPU
#2  GO-2026-7051 golang.org/x/net@v0.60.0       IDNA CPU                      fixed v0.64.0
#3  GO-2026-7049 net/http@go1.27.2              HTTPS proxy HTTP/2 pooling    fixed go1.27.5
#4  GO-2026-7039 mime/multipart@go1.27.2        Content-Disposition pinning
#5  GO-2026-7038 encoding/json@go1.27.2         unused JSON errors memory     fixed go1.27.5
#6  GO-2026-7037 mime/multipart@go1.27.2        media type parsing allocs
#7  GO-2026-6974 go.opentelemetry.io/otel/trace@v1.46.0
#8  GO-2026-6888 github.com/andybalholm/brotli@v1.2.6
#9  GO-2026-6865 github.com/klauspost/compress@v1.20.1                       fixed v1.20.2
#10 GO-2026-6859 net/http@go1.27.2              HTTP/1 server crash, MaxBytesReader header race  fixed go1.27.4
#11 GO-2026-6809 crypto/x509@go1.27.2           distrust compromised intermediates               fixed go1.27.3
Your code is affected by 11 vulnerabilities from 3 modules and the Go standard library.
```

### govulncheck -mode=binary on binaries extracted from the images
```
api (infrapilot/api:dev)            go1.27.2   13 vulnerabilities, exit 3
docker (worker image, /usr/bin/docker)          go1.22.5   75 vulnerabilities, exit 3
docker-buildx (worker image, cli-plugins)       go1.22.5  140 vulnerabilities, exit 3
  third-party in buildx: x/net@v0.23.0 (11), x/crypto@v0.21.0 (8), grpc@v1.59.0 (2),
  x/text@v0.14.0 (2), klauspost/compress@v1.17.4 (2), docker/docker@v26.0.0 (2+), x/oauth2@v0.11.0 (1),
  docker/cli@v26.0.1 (fixed v29.2.0)
```

### gosec -quiet ./...
```
internal/runtime/logstream.go:61 - G204 (CWE-78): Subprocess launched with variable
internal/runtime/exec.go:26      - G204 (CWE-78): Subprocess launched with variable
Nosec: 6  Issues: 2
```
Both are false positives and predate this commit: `exec.CommandContext(ctx, name, args...)` takes an argv list with no shell, which is the pattern the brief requires. This commit does not touch either file.

npm audit: not applicable (`cp-ui/package.json` unchanged).

## Image inspection (`infrapilot/api:dev`, `infrapilot/worker:dev`)

- `docker history --no-trunc`: the api image has distroless base layers plus one `COPY /out/api /out/migrate` layer. The worker image has the alpine 3.20.10 rootfs, one `apk add` layer and one `COPY /out/worker` layer. No `ENV`, `ARG` or `LABEL` carries a value. The build stage, which holds the full context, is not in either final image.
- `Config.Env`: only `PATH` (and `SSL_CERT_FILE` on the api image). `Config.User`: api `nonroot:nonroot`; worker empty, which means root.
- Embedded-secret check: I extracted `api`, `migrate` and `worker`, ran `strings` on them, and grepped for each value in `control-plane-go/.env` without printing any values. DATABASE_URL, REDIS_URL, AWS keys, ENV_ENCRYPTION_KEY and AMQP_URL: 0 hits. One value matched in `api` and `worker`: the local JWT_SECRET. It is the known placeholder listed at `internal/config/config.go:75` (`placeholderSecrets`), which the config refuses, so it is not a leak. No PEM private keys. No `/Users/...` paths (`-trimpath` works).
- `.dockerignore` keeps `control-plane-go/.env` out of the context. No other `.env*`, `*.pem`, `*.key` or `id_*` files exist under `control-plane-go/` today. The repo `.git` sits outside the context root.

## Findings

[SEC-1] severity: medium
where: control-plane-go/cmd/api/Dockerfile:2, control-plane-go/cmd/worker/Dockerfile:2
problem: The build stage pins `golang:1.27.2-alpine`, so both images ship Go 1.27.2 stdlib code with known, reachable vulnerabilities. Fixed releases exist up to go1.27.5. The API is the internet-facing component. GO-2026-6859 (HTTP/1 server crash from a MaxBytesReader header race) affects a server that wraps request bodies in `http.MaxBytesReader`, and the API does exactly that at `internal/api/respond.go:35`. GO-2026-6809 (x509 trust of compromised intermediates) affects every outbound TLS call. `go.mod`'s `go 1.27.2` line is only a minimum, so a later 1.27.x builds the same code.
evidence: `go version` on the extracted binaries prints `go1.27.2` for api, migrate and worker. govulncheck (source) lists #3, #5, #10 and #11 as stdlib issues fixed in go1.27.3 to go1.27.5. govulncheck -mode=binary on `api` reports 13.
fix: Build with `golang:1.27.5-alpine` or later, ideally pinned by digest (see SEC-4). Bump `go.mod` to `go 1.27.5` too, so local builds and CI cannot drop back. Separately, bump golang.org/x/net to >= v0.64.0 and klauspost/compress to >= v1.20.2, and check brotli and otel for fixed versions. Those module bumps predate this commit, so a follow-up task is fine.

[SEC-2] severity: medium
where: control-plane-go/cmd/worker/Dockerfile:11-12
problem: `alpine:3.20` freezes the worker's tools at docker-cli 26.1.5 and docker-cli-buildx 0.14.0, both built with go1.22.5 (2024). The host daemon is 29.8.2. govulncheck finds 75 known vulnerabilities in the `docker` binary and 140 in `docker-buildx`. buildx 0.14.0 is also below 0.21.3, the fix for CVE-2025-0495 (credentials leaking into OpenTelemetry traces through cache attributes). Most of these are server-side or Windows-only and cannot be reached from a CLI that talks to a local socket and a local registry, which is why this is medium and not high. The larger concern: per Alpine's release schedule, the 3.20 branch reached end of support on 2026-04-01. That leaves `git` 2.45.4 without future security fixes, and git is the tool that parses untrusted tenant repositories (spec §5). The large API gap (client 26 against daemon 29, buildx 0.14 driving a current BuildKit) is also a correctness risk for the `--builder cp-builder --push` path.
evidence: `cat /etc/alpine-release` gives 3.20.10. `docker --version` gives 26.1.5. `docker buildx version` gives v0.14.0. `git --version` gives 2.45.4. `go version` on the docker and buildx binaries gives go1.22.5. The govulncheck -mode=binary counts are listed above.
fix: Move to `alpine:3.23` (a supported branch whose docker-cli and buildx are current majors) and re-run Step 2 to confirm `docker buildx version` is >= 0.21.3 and that a real `buildx build --push` works against the 29.x daemon. To match the daemon exactly, an alternative is to copy the static binaries from official images pinned by digest, for example `COPY --from=docker:29-cli /usr/local/bin/docker /usr/local/bin/docker` and the buildx plugin from `docker/buildx-bin`, and keep only `git ca-certificates` from apk. Do not pin to the 3.20 versions: that branch gets no updates.

[SEC-3] severity: low
where: control-plane-go/.dockerignore:1-5
problem: `.dockerignore` patterns are anchored to the context root, unlike `.gitignore`. `.env` and `.env.*` exclude only top-level files, so a nested `.env` (for example `scripts/.env` or `internal/x/.env.local`) would be sent to the daemon and copied into the build stage by `COPY . .`. The list also has no patterns for key material or stray binaries. The untracked 28 MB `control-plane-go/api` binary (Oct 12) is in the context today. It never reaches the final image, but it sits in the build-stage layer and the build cache.
evidence: `git status --ignored` in control-plane-go lists `!! .env` and `!! api`. `bin/` is excluded, but the stray binary is at the root.
fix: Use recursive patterns and cover common secret files:
```
**/.env
**/.env.*
**/*.pem
**/*.key
**/id_rsa*
**/.DS_Store
bin/
infra/
/api
/worker
/migrate
**/*_test.go
```
An allow-list style also works and is safer long-term: start with `*`, then add `!go.mod`, `!go.sum`, `!cmd/`, `!internal/` and `!migrations/`.

[SEC-4] severity: low
where: control-plane-go/cmd/api/Dockerfile:1-2,10; control-plane-go/cmd/worker/Dockerfile:1-2,11
problem: Base images (`golang:1.27.2-alpine`, `gcr.io/distroless/static-debian12:nonroot`, `alpine:3.20`) and the BuildKit frontend (`# syntax=docker/dockerfile:1`) are referenced by mutable tags. A re-tag upstream, or a compromised registry mirror, changes what is built without any change in the repo, and builds are not reproducible.
evidence: No `@sha256:` appears in any of the three `FROM` lines or the syntax line.
fix: Pin each reference by digest (`FROM alpine:3.23@sha256:...`, `# syntax=docker/dockerfile:1@sha256:...`) and let Renovate or Dependabot (the docker ecosystem) propose digest bumps, so pinned images still get security updates. This is acceptable as a Plan 3 follow-up, but it should be in place before production use.

## Answers to the engineer's open questions

- **Go base 1.27.2:** change it. See SEC-1. Use 1.27.5 or later. The go.mod minimum does not force the exact patch.
- **alpine:3.20 vs 3.23, or pin:** move to 3.23 (or copy the official docker:29 CLI and buildx binaries). See SEC-2. Pinning 3.20 package versions keeps an unsupported branch.
- **Worker runs as root:** accepted. No change required. Any code execution in the worker reaches the mounted Docker socket, which is root on the host (spec §12), and a non-root user would still need the socket's group to work. That control buys almost nothing. Tenant isolation rests on BuildKit, `os.OpenRoot` and the git hardening from spec §5, which do not depend on the container user. Revisit when the build and run hosts split (Phase 6). Optional hardening when compose lands (Task 2+): mount the socket and give the worker `read_only: true`, `cap_drop: [ALL]` and `security_opt: [no-new-privileges:true]`, with only `BUILD_WORKDIR` and the nginx routes directory writable.
- **Tag vs digest:** digest plus a bot. See SEC-4. Low severity.
- **API image:** good. It is distroless static, runs as `nonroot:nonroot`, has no shell or package manager, and contains only `api` and `migrate`. `EXPOSE 8080` is metadata only. Note for the compose task: the API binds all interfaces outside development, which is correct inside a container, but the default `API_METRICS_ADDR=127.0.0.1:9090` will be unreachable from outside the container. If metrics are exposed, keep that port off the public interface.

RESULT: FINDINGS (critical 0, high 0, medium 2, low 2)

**Verdict: REQUEST CHANGES.** Fix SEC-1 (Go >= 1.27.5) and SEC-2 (a supported Alpine, or the official docker 29 CLI and current buildx), then re-run Step 2. SEC-3 is a quick fix worth bundling. SEC-4 can be a tracked follow-up. No secrets are committed or baked into either image.
