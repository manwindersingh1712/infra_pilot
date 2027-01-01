# Plan 5 Task 1: Engineer record

Commit: `df360a9` `feat(go): Plan 5 Task 1, GitHub tables and deployment provenance`. This record stays uncommitted (brief rule 11).

## Built
- `migrations/00008_github.sql`: `GithubInstallation`, `GithubDelivery`, `Service` link columns, `Deployment` trigger/message/author. Tested up, down, up on throwaway databases only.
- `internal/store/github.go`: installations, deliveries, `SetServiceGithub`, `PushTargets`, `PushSeen`, `RecentPushCount`.
- `internal/store/deployments.go`: `QueueDeployment` (used by `deployService`), `SupersedeQueuedPush`, the Q1 rule in `ClaimDeploy`, GitHub ids on `Job` (omitempty).

## Checks (from control-plane-go/)
- `go build ./... && go vet ./...`: exit 0
- `go test -count=1 -race -p 2 ./internal/store/ ./internal/db/ ./internal/api/ ./internal/workflows/`: all ok (store 9.4s, db 15.0s, api 77.9s, workflows 50.0s; replay tests included)
- `golangci-lint run`: 0 issues
- `gosec -quiet -exclude=G204 ./...`: no findings
- `gitleaks git --log-opts=HEAD~1..HEAD`: see the final report

## Deviations and choices
1. `UnlinkInstallation` and `MarkInstallation` are single statements: `Store.InTx` always opens a new pool transaction, so nesting it in the webhook's transaction would not be atomic and could deadlock.
2. `LinkInstallation` lets another user link an installation whose `removedAt` is set (the plan says "when another user holds it").
3. `MarkInstallation(removed)` also nulls the services' installation id (CTO-8). An installation nobody linked is a no-op.
4. `SetServiceGithub`: nil `repoURL` keeps the stored URL. It does not check who owns the installation; Task 4 must call `InstallationForUser` first.
5. The new fields carry JSON tags as the plan names them, so service and deployment responses already show them. Two JSON key-count pins went from 17 to 20.
6. Extra tests: `TestMarkInstallation`, `TestSetServiceGithub`, `TestPushTargetsLock`, `TestPushSeenAndRecentPushCount`, `TestInstallationCascadesOnUserDelete`, `TestClaimDeploySupersedeIsPerService`, `TestGetJobReadsGithubIDs`.

## Open questions
- Q1 counts any newer `deploying` row, including one older than `DeployingStaleAfter` (a killed run). Such a row fails every older push, although it no longer blocks the busy check. Implemented as ruled.
- No setter for `Service.lastPush` is in the Task 1 interface; Task 6 needs one.
- `githubRepoId`/`githubInstallationId` at the top level of service responses: keep them once Task 4 adds the `github` object, or hide them?

## Fix round 1: `1e15175` `fix(go): Plan 5 Task 1 review round`
Finding ids are the review's (`task-1-review.md`) unless marked CTO.

- **T1-1, fixed.** `SupersedeQueuedPush` adds `"createdAt" < LOCALTIMESTAMP(3)`. `createdAt` is never written explicitly in code; its default `CURRENT_TIMESTAMP` and `LOCALTIMESTAMP(3)` are both the transaction start, in the session time zone (UTC, set by `db.Connect`), rounded to milliseconds. Strict `<` instead of the review's `<=`: a transaction that began later can round to the same millisecond and must not be failed; such a tie stays queued and `ClaimDeploy` orders it by id. Test: `TestSupersedeQueuedPushSparesRowsNewerThanTheTransaction`, with and without a manual deploy in between.
- **T1-2, fixed.** `GetJob` and the new `store.ServiceGithubAccess(ctx, serviceID) (repoID, installationID, err)` share one SQL rule: the installation id only when it is not removed, not suspended and linked to the project's owner, else 0. The repo id is always returned. `SetServiceGithub` refuses a missing, removed or foreign installation (`ErrNotFound`); it accepts a suspended one, so auto-deploy can still be changed. Tests: `TestGithubAccessNeedsLiveOwnedInstallation`, `TestLinkRacingDisconnectGivesNoAccess`.
- **Task 5 must:** call `ServiceGithubAccess` in the `Detect` activity (not `GetService`'s stored `GithubInstallationID`), and for builds and detect fail `github_access_revoked` when the repo id is set and the installation is 0. Never clone anonymously then (CTO-8).
- **T1-5, fixed.** `TestClaimDeploySupersededByNewest`, `TestPushTargetsOrderAndRemovedInstallation`. Eight mutations (the three survivors and every new condition) are all killed.
- **T1-6, fixed.** Comments on `ClaimLost`, `SupersedeQueuedPush`, `LinkInstallation`.
- **CTO T1-1, done.** A newer `deploying` row counts only within `DeployingStaleAfter`; `deployed` always counts. Three table rows; CLAUDE.md updated.
- **T1-3, T1-4:** `backlog.md`, no code.

Checks: build and vet exit 0; `go test -count=1 -race -p 2` on store, db, api, workflows all ok; golangci-lint 0 issues; gosec (`~/go/bin/gosec`) exit 0; gitleaks no leaks.

Slip: while diagnosing a slow test run, one `docker exec cp_postgres true` was run against the dev container. It is a no-op and read or changed nothing.
