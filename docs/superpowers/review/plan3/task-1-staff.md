# Plan 3 Task 1: Staff review

Commit: `524b40b` (build(go): container images for api and worker)
Reviewer: Staff engineer (role brief `docs/superpowers/agents/staff.md`)
Date: 2026-12-22

## What I checked

- Diff against the task text (plan 3 lines 22-97) and spec §11/§12 (lines 163-164, 235). The three files match the task text byte for byte apart from the build image tag.
- `go build -p 2 ./... && go vet -p 2 ./...` from `control-plane-go/`: OK. `golangci-lint run ./...`: `0 issues.`
- Every binary the worker executes: `grep exec.Command|CommandContext|.Run(ctx, ..., "<bin>")` over `cmd/` and `internal/`. The worker runs only `git` (`cmd/worker/main.go:67`, `internal/worker/build/builder.go:119`) and `docker` (21 call sites in `internal/runtime`, plus `docker logs -f` in `internal/runtime/logstream.go:61`, and `docker buildx ...` in `builder.go:62-69,197`). `nc` runs inside the `PROBE_IMAGE` container, not the worker. git is https-only (`gitSafe`, `builder.go:51`), so no `ssh` is needed; `ca-certificates` covers https clones. `--env-file` (`docker.go:270`) is read by the CLI inside the worker container, so its `/tmp` temp file works. The build context is streamed by the buildx client, so `BUILD_WORKDIR` inside the container is fine. Migrations are `//go:embed *.sql` (`migrations/embed.go:6`), so the distroless `migrate` binary needs no files.
- Ran the engineer's existing `infrapilot/worker:dev` against the host socket (read-only, then a throwaway builder): Alpine 3.20.10, git 2.45.4 (meets the 2.30 floor), docker client 26.1.5 / API 1.45 against daemon 29.8.2 (API 1.56, min 1.40), buildx v0.14.0, uid 0, no `tini`.
- **buildx 0.14 + docker-container driver works against this daemon.** Inside the worker image I ran the exact `EnsureBuilder` command under a throwaway name (`staffrev-t1`, memory/cpu driver opts, `--bootstrap`), then `docker buildx build --builder staffrev-t1 --load -t staffrev-t1:test .` on a two-line Dockerfile: the builder booted, the tarball was sent and imported, and the image showed up in the host daemon. Then I deleted the client-side instance metadata and ran `create` again while the BuildKit container still existed: `recreate-ok`. Cleaned up afterwards (`buildx rm`, `rmi`); nothing left behind. (Side effect: the run refreshed `moby/buildkit:buildx-stable-1` from the registry.)
- Newer Alpine package versions (pulled `alpine:3.23` and `alpine:3.25`, about 4 MB each, removed afterwards): 3.23 ships docker-cli 29.5.2, docker-cli-buildx 0.30.1, git 2.52.1, tini 0.19.0. 3.25 ships docker-cli 29.10.2, buildx 0.39.1, git 2.56.1, tini 0.19.0.

## Engineer's deviations

- `golang:1.27.2-alpine` instead of `1.24-alpine`: **justified.** `go.mod` says `go 1.27.2`. A 1.24 image would either download the toolchain at build time (`GOTOOLCHAIN=auto`, which needs network and gives a different binary than the one cached) or fail. The plan text is stale here.
- Runtime `alpine:3.20`: see STAFF-1 (move it).
- Worker runs as root: accepted, see STAFF-6.
- Tags, not digests: accepted for now, see STAFF-6.

## Findings

```
[STAFF-1] severity: medium
where: control-plane-go/cmd/worker/Dockerfile:11
problem: The runtime base is alpine:3.20. Alpine 3.20 reached end of support on
  2026-04-01, so it gets no more security fixes. Its docker-cli 26.1.5 and buildx 0.14.0
  are also long past upstream support. The worker is the most privileged process in the
  system (it holds the Docker socket), and it is the one image built on an unpatched base.
evidence: Inside the image: `cat /etc/alpine-release` -> 3.20.10; `docker version` ->
  client 26.1.5 API 1.45; `docker buildx version` -> v0.14.0. alpine:3.23 and alpine:3.25
  both exist (checked with `buildx imagetools inspect`). 3.23 ships docker-cli 29.5.2 and
  buildx 0.30.1; 3.25 ships docker-cli 29.10.2 and buildx 0.39.1. It works today: I
  tested buildx 0.14 with the docker-container driver against daemon 29.8.2 and it builds
  and loads fine. So this is medium, not high. But API 1.45 is close to the floor that
  newer daemons raise, and the gap grows with every host daemon update.
fix: `FROM alpine:3.23` (supported until about Nov 2027; docker-cli 29.5.x is close to
  the host's 29.8.2) or `alpine:3.25` (the newest; its client 29.10 is newer than the host
  daemon, and API negotiation handles that). Either works. Prefer 3.23 unless you want
  the longest support window. Re-run Step 2 and the in-container
  `docker buildx create ... --bootstrap` check. Update spec §15 line 304 ("alpine ships
  >= 2.39") only if the version changes there.
```

```
[STAFF-2] severity: medium
where: control-plane-go/cmd/worker/Dockerfile:14
problem: Nothing reaps zombies in the worker container. The Go worker is PID 1 and does
  not reap orphaned grandchildren. When a ctx is cancelled or a step times out,
  exec.CommandContext SIGKILLs only the direct child (internal/runtime/exec.go:26):
  `git`, or the `docker` CLI. Their children are then orphaned: git-remote-https under
  git clone/fetch, and the docker-buildx plugin process under `docker buildx build`
  (the docker CLI runs plugins as a child process). The kernel moves them to PID 1.
  When they exit, they stay as zombies for the life of the container. On the host (Plan
  1/2) launchd/systemd reaped them; in the container nothing does. Cancel and timeouts
  are normal paths here (teardown cancels deploys, git steps have 5-minute timeouts,
  push has 10 minutes), so zombies pile up. An orphaned buildx client can also keep
  driving a build after its activity was cancelled.
evidence: `which tini` in the image -> not found; ENTRYPOINT is the worker binary
  directly. builder.go:115-127 and :203-208 (step timeouts); logstream.go:61 (`docker
  logs -f`, killed on stream stop).
fix: `RUN apk add --no-cache ... tini` and
  `ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/worker"]`. Or set `init: true` on
  the worker service in Task 3's compose. The image fix is better, because it also
  covers `docker run` outside compose. The API image does not need this (it starts no
  child processes).
```

```
[STAFF-3] severity: low
where: control-plane-go/cmd/worker/Dockerfile:11-14 (consumed by Task 3 compose, plan lines 238-254)
problem: buildx keeps builder metadata on the client side, in /root/.docker/buildx. In
  the container that store does not persist, and it is separate from the host's. So
  after every container recreate, `docker buildx inspect cp-builder` fails and
  EnsureBuilder runs `buildx create` again (builder.go:61-69). That works: buildx reuses
  the existing `buildx_buildkit_cp-builder0` container and its state volume, so the
  cache survives. But a changed BUILDER_MEMORY/BUILDER_CPUS never takes effect, because
  the driver opts apply only when the container is created. Every restart also logs
  "creating buildx builder", which is misleading.
evidence: Inside the image: `docker buildx inspect cp-builder` -> `ERROR: no builder
  "cp-builder" found`. The host has `cp-builder` (endpoint desktop-linux, inactive) and
  volume `buildx_buildkit_cp-builder0_state`. My test deleted the instance metadata and
  ran `create` again with the container still there: `recreate-ok`.
fix: In Task 3, mount a named volume at `/root/.docker` (or set `BUILDX_CONFIG=/buildx`
  on a volume). Note in the runbook that changing the builder limits needs
  `docker buildx rm cp-builder` (or `docker rm -f buildx_buildkit_cp-builder0`) first.
  No Dockerfile change is needed.
```

```
[STAFF-4] severity: low (forward to Task 3)
where: internal/workflows/activities.go:290-296, internal/workflows/teardown.go:259-262 (image consumer, not this diff)
problem: Inside the container, the legacy-volume code checks LEGACY_VOLUME_ROOT in the
  worker container's filesystem (dirExists, os.OpenRoot), but CopyIntoVolume
  (docker.go:366) passes the same path to the host daemon as a bind-mount source. The
  container has no /tmp/cp-volumes, so the Node-era Redis data copy and the purge both
  do nothing, and nothing is logged.
evidence: config.go:184 defaults to /tmp/cp-volumes. Task 3's compose mounts neither
  that path nor sets LEGACY_VOLUME_ROOT.
fix: Task 3 should do one of two things. Either bind-mount the host directory at the
  same path (`/tmp/cp-volumes:/tmp/cp-volumes`), or set `LEGACY_VOLUME_ROOT: ""` and
  record in the cutover doc that every Node-era Redis service was redeployed under Go
  first (which copies the data).
```

```
[STAFF-5] severity: low
where: control-plane-go/cmd/api/Dockerfile:5-8, control-plane-go/cmd/worker/Dockerfile:5-7
problem: The layering is right. `COPY go.mod go.sum` + `go mod download` runs before
  `COPY . .`, and the two Dockerfiles are identical up to that point, so they share the
  module layer. But the Go build cache is not kept between builds, so any source change
  recompiles every dependency (Temporal SDK, pgx, ClickHouse). On a tight-disk dev host
  that is minutes per rebuild.
evidence: no `--mount=type=cache` on the build RUN lines; `# syntax=docker/dockerfile:1`
  already enables it.
fix (optional): `RUN --mount=type=cache,target=/root/.cache/go-build \
  --mount=type=cache,target=/go/pkg/mod CGO_ENABLED=0 go build ...`. The
  `go mod download` layer can stay as it is.
```

```
[STAFF-6] severity: low
where: control-plane-go/.dockerignore:1-5; Dockerfiles FROM lines
problem / judgement:
  - `.dockerignore`: excluding `infra/` and `**/*_test.go` is right. No //go:embed points
    at test files (the only embed is migrations/*.sql). Task 3 bind-mounts
    `./infra/nginx/conf.d/routes`, where the worker writes route files as root, so
    leaving infra/ out of the context avoids cache churn and unreadable-file build
    errors. One gap: `.env` and `.env.*` match only at the context root (the patterns
    are root-anchored). That is fine today, because the only env file is
    control-plane-go/.env, but a nested `.env` would get into the build stage. scripts/
    and api/ go into the context too; that is harmless but useless.
  - Worker as root: accepted. The Docker socket already gives root on the host (spec
    §12). A non-root user would need the socket's GID, which differs by host (root:root
    on Docker Desktop), and it would not reduce the real privilege. The Dockerfile
    comment says so; keep it.
  - Tags, not digests: accepted for this task, as long as the work is tracked.
fix: Use `**/.env` and `**/.env.*` in .dockerignore (optionally also `scripts/`). Add
  "pin golang/alpine/distroless base images to digests (with a renovate-style bump)"
  to the backlog item Task 3 already adds for `temporalio/*`.
```

## Not findings (checked, fine)

- API image: distroless static includes CA certs and tzdata. The `nonroot:nonroot` user, `EXPOSE 8080`, and `migrate` shipped next to the API all match the task. The metrics address is overridden to 0.0.0.0 by Task 3.
- `CGO_ENABLED=0 -trimpath -ldflags="-s -w"`: static binaries that run on distroless and Alpine.
- The worker shells out only to binaries the image provides (git, docker, docker buildx), and the startup git check (>= 2.30) passes with 2.45.4.
- The image change does not affect Temporal determinism, SQL boundaries or Node compatibility.

RESULT: CHANGES REQUESTED (0 critical, 0 high, 2 medium, 4 low)
