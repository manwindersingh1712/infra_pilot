# Plan 5 Task 1: combined Security + Staff review (2027-01-01)

Commit `df360a9`, reviewed in an isolated worktree. Testcontainers only. No commits. All local mutations and probes were reverted.

## Commands (from `control-plane-go/`)
- `go test -count=1 -race -p 2 ./internal/store/ ./internal/db/ ./internal/api/ ./internal/workflows/`: all ok (5.6s, 9.4s, 44.5s, 31.9s; replay tests included)
- `go vet ./...`: clean. `golangci-lint run`: 0 issues. `gosec -quiet -exclude=G204 ./...`: exit 0, no findings
- `gitleaks git --log-opts=HEAD~1..HEAD`: no leaks. `govulncheck ./...`: no vulnerabilities. `go.mod`/`go.sum` unchanged

## Findings

### [T1-1] severity: medium (Staff). Two concurrent deliveries can fail the newest push
where: `control-plane-go/internal/store/deployments.go:91` (`SupersedeQueuedPush`), with `:46` (`insertDeployment`)

problem: `createdAt` defaults to `CURRENT_TIMESTAMP`, the transaction's start, while the service lock (`PushTargets`) is taken later. `SupersedeQueuedPush` fails every queued push row, including one that is newer than the caller by the Q1 order. The two rules then disagree.

failure scenario: A's webhook transaction starts and runs `RecordDelivery`. B's starts later, takes the lock first, queues B and commits. A then gets the lock, marks B failed and queues A. A deploys; the service stays on the older commit, and B's warning says it was superseded by a "newer" push.

With a manual deploy M created between A and B, both pushes are lost. Reproduced:
```
aaaaaaaaaa failed [Superseded by a newer deployment.]     39.812
main       deploying []                                   39.834
bbbbbbbbbb failed [Superseded by a newer push (aaaaaaa).]  39.858
```
fix: add `AND "createdAt" <= LOCALTIMESTAMP(3)` to the `SupersedeQueuedPush` UPDATE. The caller's own row will carry that same timestamp, so this applies the Q1 order. Tried locally: A is lost, B wins, and the store suite passes. Add the interleaved-transactions case as a test. Needed before Task 6 calls it.

### [T1-2] severity: medium (Security, tenant isolation). A service can keep an installation that now belongs to another user
where: `control-plane-go/internal/store/github.go:165` (`SetServiceGithub`), `:104` (`UnlinkInstallation`), `:128` (`MarkInstallation`), `:56-58` (comment); `control-plane-go/internal/store/deployments.go` (`GetJob`)

problem: `UnlinkInstallation` is one statement with one snapshot, so it misses a service link that is committed while it waits or runs. `SetServiceGithub` accepts a removed installation and another user's installation. `LinkInstallation` lets another user take a removed one (deviation 2) because "removing one already nulled it on every service", which does not hold under this race. `GetJob` returns the id without checking the owner or `removedAt`.

failure scenario: user A links a service while disconnecting the installation in a second request. The service keeps installation 100. User B then links 100. `GetJob` for A's deployment still returns 100 (reproduced), so Task 5 would mint a clone token from B's installation for A's build. Without B, A's service keeps private access after the disconnect. Webhook deploys are safe: `PushTargets` filters `removedAt`, and the caller compares owners. No token is minted today, so nothing is exploitable until Task 5.

fix: enforce it where the id is read. In `GetJob`, join `"Project" p` and `LEFT JOIN "GithubInstallation" i ON i."installationId" = s."githubInstallationId" AND i."userId" = p."ownerUserId" AND i."removedAt" IS NULL`, and return `COALESCE(i."installationId", 0)`. Repo id set with installation 0 is already Task 5's `github_access_revoked` case. Tried locally: a foreign installation gives 0, and the store suite passes.

Also:
- Task 5's `Detect` reads `GetService` and needs the same check (one shared store helper).
- Put the live-and-owned condition into `SetServiceGithub`'s WHERE, so a Task 4 mistake cannot link a foreign installation.
- Correct the `LinkInstallation` comment.

Locking in `SetServiceGithub` alone is not enough, because of the unlink's snapshot. Fix before Task 5.

### [T1-3] severity: low (Staff). `PushTargets` can deadlock with other multi-service updates
where: `control-plane-go/internal/store/github.go:192`; `control-plane-go/internal/api/canvas.go:98`

problem: `PushTargets` locks in id order. The canvas save updates services in request-body order in one transaction. `UnlinkInstallation`, `MarkInstallation` and `RemoveReposFromInstallation` lock in scan order.

failure scenario: two services build the same repo and branch (a monorepo), and the canvas is saved as a push arrives. Reproduced with the canvas updates: `push: ERROR: deadlock detected (SQLSTATE 40P01)`. The webhook then answers 500, and GitHub does not redeliver on its own, so the push is lost.

fix: Task 6 retries the whole webhook transaction on 40P01 (2-3 tries; the rolled-back `RecordDelivery` makes this safe). Sorting the canvas positions by id is a cheap extra.

### [T1-4] severity: low (Staff). A retried `MarkBuilt` can revive a superseded row
where: `control-plane-go/internal/store/deployments.go:281`; `control-plane-go/internal/workflows/activities.go:671`

failure scenario (by reading, not run): `MarkBuilt` commits (`queued`) but the activity's result is lost. A push supersedes the row (`failed`). The retry writes `queued` again, and the old commit deploys while carrying a "Superseded" warning. The newer push still deploys after it, so the final state is right.

fix: backlog, or let `MarkBuilt` skip a `failed` row. The CTO ruled `MarkBuilt` unchanged, so this needs a CTO decision. The `SupersedeQueuedPush` comment "it never claims a row superseded here" should not promise more than holds.

### [T1-5] severity: low (Staff). Three behaviours have no failing test
where: `control-plane-go/internal/store/deployments_test.go`, `github_test.go`

These mutations survived the store suite:
- `supersededBy` naming the oldest winner instead of the newest (the `ORDER BY … DESC`): no case has two winners.
- `PushTargets` without `ORDER BY s."id"`.
- `PushTargets` without `i."removedAt" IS NULL` (the guard that keeps T1-2 out of the webhook).

fix: add a claim case with a newer push and an even newer manual deployment; a target list with two matching services that asserts id order; a target whose installation has `removedAt` set directly.

### [T1-6] severity: low (Staff). Stale comment
where: `control-plane-go/internal/store/deployments.go:150`

`ClaimLost` is documented as "the row is gone, not queued, or its service is deleted". It now also means "overtaken by a newer deployment, and marked failed". Update the comment.

## Mutation results
19 mutations, 16 killed. Killed:
- Claim rule: manual rows losing, `deploying` or `deployed` not counting, `building` counting, retired winners ignored, id tie-break dropped, busy check first, no service lock.
- `SupersedeQueuedPush`: `building` rows or manual rows included.
- `PushTargets`: no lock, `FOR UPDATE`.
- `PushSeen` ignoring failed rows; no owner check in link or unlink; `RemoveReposFromInstallation` on any installation.

Survivors: T1-5.

## Checked, no finding
- **Migration 00008:** matches the plan. Constant defaults mean no table rewrite; the CHECK and FK need one scan each of small tables. Existing rows read `manual`, false or null. Down restores the 00007 schema and keeps `repoUrl`. Two operational notes:
  - It takes ACCESS EXCLUSIVE on `Service`, then `Deployment`. An old worker's claim locks in the other order, so run it with the API and worker stopped at the gate. A deadlock would roll it back cleanly.
  - Down then up loses `trigger='push'`, and with it `PushSeen`'s replay history.
- **Foreign keys:** deleting a user cascades to installations and nulls the services' id. `Service."githubInstallationId"` has no index; fine at this size.
- **ClaimDeploy:** follows Q1 on every point, including the order relative to the deleted and busy checks. A retry after the commit stays `ClaimLost` with one warning. Lock order is service, then deployment; no cycle with `SupersedeQueuedPush`, `MarkBuilt` or teardown.
- **QueueDeployment:** row and event are in `deployService`'s one transaction, with the same event types and payload as before.
- **Replay:** concurrent `RecordDelivery` calls for one id wait on the primary key. `PushSeen` runs as its own statement after the lock, so it sees the other delivery's commit. The per-installation cap can be exceeded slightly by parallel pushes to different services; acceptable.
- **Workflow compatibility:** the `Job` ids are `omitempty`, no command changes, replay tests pass.
- **Responses:** the new fields appear only on owner-checked routes and hold no credential.
- **CLAUDE.md:** accurate.

## Deviations
1. Single statements: accepted for atomicity; see T1-2 for the snapshot limit.
2. Another user may link a removed installation: accepted, once T1-2 is fixed.
3. `removed` nulls the services' id: correct (CTO-8).
4. Owner check left to the caller: not accepted as is (T1-2).
5. Fields already in responses: accepted.
6. Extra tests: accepted.

## Engineer's open questions
- A stale `deploying` winner (over 4 h) fails only pushes older than itself. Harmless; keep as ruled.
- `lastPush` setter: add it in Task 6.
- Top-level `githubRepoId`/`githubInstallationId`: drop them from the JSON once Task 4 adds the `github` object, so there is one shape.

## Verdicts
- Security: RESULT: FINDINGS (1 medium: T1-2)
- Staff: RESULT: CHANGES REQUESTED (1 medium: T1-1; 4 low: T1-3, T1-4, T1-5, T1-6)

Fix T1-1, T1-2, T1-5 and T1-6 in this task's fix round. T1-3 goes to Task 6, T1-4 to the backlog or the CTO.
