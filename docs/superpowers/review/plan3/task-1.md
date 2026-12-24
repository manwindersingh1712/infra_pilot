# Plan 3 Task 1: container images for the API and the worker

- Engineer commit: `524b40b` build(go): container images for api and worker. Deviation: `golang:1.27.2-alpine` instead of `golang:1.24-alpine` (go.mod requires 1.27.2).
- Reviews (round 1): Security `task-1-security.md` (REQUEST CHANGES: 2 medium, 2 low), Staff `task-1-staff.md` (CHANGES REQUESTED: 2 medium, 4 low), Verifier `task-1-verifier.md` (PASS: Step 2 checks, API image against throwaway Postgres/Redis/ClickHouse with migrate up, worker image against throwaway Temporal with the host socket, full suite 19/19 ok, live stack healthy).
- Environment before the task (2026-12-22): Docker Desktop was hung and the disk 98% full; with the user's approval the orchestrator ran `go clean -cache` (5.4 GB), quit Docker and killed only the stuck `com.docker.backend`, restarted Docker, `docker compose up -d` in `control-plane/`, and restarted the Go API, worker and UI (all were dead). Data intact, `/readyz` ok.

## Triage (orchestrator)
Fix round 1 (fresh Engineer):
- SEC-1 (medium) go1.27.2 stdlib vulns (GO-2026-6859 HTTP/1 crash): raise go.mod and the build image to the latest 1.27.x.
- SEC-1b (medium) reachable third-party vulns reported by govulncheck (x/net, klauspost/compress, brotli, otel): bump to fixed versions. Pre-existing, but they ship in the new images.
- SEC-2 / STAFF-1 (medium) `alpine:3.20` EOL; old docker-cli/buildx/git: move to `alpine:3.23`, prove buildx against the 29.x daemon.
- STAFF-2 (medium) no PID-1 reaper in the worker: tini.
- SEC-3 / STAFF-6 (low, fixed because cheap) `.dockerignore` patterns only match at the root; add `**/` forms, key files, root build outputs.
- STAFF-5 (low, fixed because cheap) BuildKit cache mounts.
Backlog: SEC-4 digest pinning; STAFF-3, STAFF-4 and the Verifier notes are carried to Task 3 (backlog "Plan 3 Task 1").

## Fix round 1 (fresh Engineer)
Commits: `594e6f5` Go 1.27.5 (SEC-1), `21aeec7` alpine:3.23 (SEC-2, STAFF-1), `be32e4b` tini (STAFF-2), `4c8fa9a` x/net v0.64.0, otel v1.47.0, brotli v1.2.7, klauspost/compress v1.20.2 (SEC-1b), `e8fe659` .dockerignore (SEC-3, STAFF-6), `ec44516` cache mounts (STAFF-5). Engineer evidence: govulncheck `No vulnerabilities found.` (exit 0), `golangci-lint` 0 issues, gosec clean, `go test -race -p 2 ./...` 19/19 ok, Step 2 re-run (docker 29.5.2, buildx v0.30.1, git 2.52.1, `nonroot:nonroot`, API exits on missing DATABASE_URL), tini is PID 1 and reaps an orphan, throwaway buildx docker-container builder with the EnsureBuilder driver options builds against daemon 29.8.2, the build context holds no `.env`, `/api` binary, `infra/` or `_test.go`.

## Re-check (orchestrator, 2026-12-23)
Small diff, so the orchestrator re-checked instead of re-dispatching (precedent: Plan 1 session log). Read the full `524b40b..ec44516` Dockerfile/.dockerignore diff: matches the accepted findings, nothing else. Closed the open push question: from inside `infrapilot/worker:dev` with the host socket, a throwaway builder `p3t1orc-builder` ran `buildx build --load` and `docker push localhost:5099/p3t1push:1` to a throwaway `registry:2` (`digest: sha256:3d1a…`, registry tag list `["1"]`), the same `--load` + `docker push` path `internal/worker/build/builder.go:207-214` uses; builder, registry and image removed. Live stack `/readyz` ok throughout.

**Result: Task 1 DONE.** No open critical/high/medium. Lows in backlog "Plan 3 Task 1".
