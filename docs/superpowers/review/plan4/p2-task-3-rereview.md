# Plan 4 P2-3 fix round: Staff + Security re-review

Commit: `55d27f5` (squashed; pre-squash `082d624`) (parent `4435f7b`), squashed P2-3 with the fix round for SEC-1, SEC-2, STAFF-1..5, PROD-1, PROD-2 (`p2-task-3-{security,staff,product}.md`).

## Checks run (from `control-plane-go/`)
- `go test -race -count=1 ./internal/workflows/`: ok (10.0 s)
- `go test -short -count=1 ./internal/runtime/`: ok (13.0 s)
- `go vet ./internal/workflows/ ./internal/runtime/`: clean
- Read-only: no dev DB or stack touched; no `.env` read.

## Closure of the earlier findings
- **SEC-1 / STAFF-2 (stale snapshot takes the domain): closed.** `Activities.ownedDomain` re-reads the service with `Store.GetJob` (which filters `s."deletedAt" IS NULL`) before the alias is added. `ErrNotFound` (deleted, or deployment gone) → `""`, INFO; slug differs from the start snapshot → `""`, INFO; equal → the domain. With `""` neither the alias nor `ReleaseAlias` happens, and `INFRAPILOT_*` keep the snapshot (as the rename note says). A pre-P2-2 job gets its slug from the store in `withIdentity`, so the compare is store against store and passes; correct.
  - **Store error → retryable failure: accepted.** A DB blip is transient and RunContainer retries; failing open (use the snapshot) would bring STAFF-2 back; failing to `""` would silently drop the domain from a correct deploy. The error text carries no value.
  - Residual (accepted, no finding): a rename landing between the `GetJob` read and `ReleaseAlias` (milliseconds) can still move the domain once; the next deploy of the new owner corrects it. Same owner and project.
- **SEC-2 / STAFF-1 (stranded container): closed for the reconnect step.** `Docker.reconnect` runs on `context.WithTimeout(context.WithoutCancel(ctx), 30s)`, 3 tries 2 s apart (the backoff select ends early on the 30 s deadline), "no such" counts as done (container or network gone: nothing to restore). On failure: `slog.Error` with `serviceId`, `container`, `command` (`docker network connect --alias … <net> <ctr>`) and the same command in the returned error. The command holds only the network name, a validated container id and aliases re-checked with `checkAlias` (`svc-<id>`, `<slug>.internal`): no variable value, no CRLF; fine in a log line and in Temporal history. See RR-2 for the remaining window.
- **STAFF-3: closed.** `TestDeployPassesStartIdentityToBuild` runs `DeployWorkflow` in the test env and asserts the exact `BuildInput{DeploymentID, ServiceName, Slug}`; reverting the `deploy.go` line fails it.
- **STAFF-4: closed.** One merged `BuildInput` comment, accurate.
- **STAFF-5: closed.** `withIdentity` logs WARN with `deploymentId` and the error when the fallback read fails; shared by `systemVars` and `runContainer`.
- **Tests.** `TestRunContainerSlugChangedOrDeleted` (renamed, deleted) asserts aliases `[svc-<id>]` only, the env domain is the snapshot, and no `release` call. The changed assertion in `TestRenameMidDeployUsesStartSnapshot` now expects `svc-<id>` only plus the snapshot `INFRAPILOT_PRIVATE_DOMAIN`, consistent with the new rule, and still checks the legacy (no-slug) BuildInput path reads the store. `TestReleaseAliasReconnect` covers retry-after-failure, persistent failure (error names the manual command, exactly `reconnectAttempts` connects) and the "is not connected" skip.
- **PROD-1: closed.** The Networking row always shows the second muted line with the exact ruled wording ("Active once the service is deployed under this name. If it was last deployed before private domains were added, or renamed since, deploy it again."). `renameNote` idle text keeps "on the next deploy".
- **PROD-2: closed.** `NameSection` calls `onSlugChanged(updated.slug)` after a rename; the parent updates `loaded.slug`, so the row and the Name help show the same stored slug. `NameSection` seeds `saved.slug` from the prop only while it is undefined, so the prop update does not disturb its own old→new message.
- **CLAUDE.md bullet:** accurate against the code (snapshot, re-read rule, detached reconnect 30 s / 3 tries, ERROR line with the command, retryable failed release, the UI line, no workflow version).

## Findings

[RR-1] severity: low
where: control-plane-go/internal/runtime/privnet_test.go `TestReleaseAliasReconnect` (first case)
problem: The test does not prove the reconnect is detached from the activity's cancel. `testutil.FakeRunner.Run` ignores its context, so if `context.WithoutCancel` were removed from `reconnect` the cancelled-ctx case would still reach two connects and pass.
evidence: `func (f *FakeRunner) Run(_ context.Context, …)`; the handler checks the outer `ctx.Err()`, not the context passed to `Run`.
fix: in this test wrap the runner with one that records `ctx.Err()` of the context it receives for `network connect` and assert it is nil after the cancel (or a small `Runner` stub in the test that fails a connect run on a done context).

[RR-2] severity: low
where: control-plane-go/internal/runtime/privnet.go `ReleaseAlias` (the `docker network disconnect` call)
problem: The disconnect itself runs on the activity ctx. If a teardown cancel or the activity deadline lands while that command is in flight, the runner kills the CLI and returns an error, but the daemon may already have applied the disconnect. `ReleaseAlias` then returns the error without a reconnect and without the ERROR line; the next attempt's `ps --filter network=` no longer lists the container, so the original STAFF-1 stranding can still occur in this narrow window (same owner and project; availability only).
evidence: `if _, err := d.R.Run(ctx, "", "docker", "network", "disconnect", network, id); err != nil { … return nil, err }`.
fix: run the disconnect on the same detached, bounded context as the reconnect (create `rctx` before the disconnect and use it for the pair), or on a disconnect error other than "no such"/"is not connected" still call `reconnect` (a reconnect of a still-connected container fails harmlessly and "already exists" can be treated as done). Either is a few lines; acceptable to defer to the backlog with the container reconciler.

## Verdict
All required fixes landed and are tested; the re-read rule and its retryable store-error behaviour are accepted; the reconnect leaks nothing. Two low, non-blocking findings (a test that does not pin the detached context, and a narrow stranding window on the disconnect call itself), both within one owner's own project.

RESULT (Staff): APPROVE (low: 2, non-blocking)
RESULT (Security): CLEAN for the fix round (RR-2 low residual, same owner; fix or backlog before P2-5 publishes `<slug>.internal` connection strings)
