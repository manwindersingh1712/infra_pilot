# Plan 4 P2-3 (private networking, `<slug>.internal`): Staff review

Commit: `55d27f5` (squashed; pre-squash `45a198a`). Engineer record: `p2-task-3.md`. Task: plan 4 "Task 3 (P2-3)" (SEC-2 alias release, digit-leading labels, PROD-5, STAFF-3 one slug source).

## Checks run
- `go build ./...`: ok. `go vet ./internal/runtime/ ./internal/workflows/`: ok. `golangci-lint run ./internal/runtime/... ./internal/workflows/...`: 0 issues.
- `go test -short -count=1 ./internal/runtime/ ./internal/workflows/`: ok. Replay tests (`-run Replay`, the four `deploy_history*.json` + detect histories): ok.
- `TestDockerIntegrationPrivateDomain` (Docker 29.8.2, API 1.56): PASS in 4.5 s; afterwards 0 `cp-it-pd*` containers and 0 networks left.
- Throwaway probe (own network `cp-staffrev-<pid>`, removed): a **stopped** container can be `network disconnect`ed and `network connect --alias`ed; the new alias set survives `docker start`. After `disconnect`, `docker ps -a --filter network=<net>` no longer lists the container (basis of STAFF-1). On Docker 29 `Aliases` holds only the explicit aliases (the name and short id are in `DNSNames`); on Docker 25 the short id was in `Aliases` and would be re-added as an explicit alias, which is harmless.

## Findings

[STAFF-1] severity: medium
where: control-plane-go/internal/runtime/privnet.go:79-87
problem: A failure between `network disconnect` and `network connect` leaves the stale container off the project network for good. The reconnect runs on the activity's ctx, so a heartbeat timeout, a teardown cancel, a worker crash or any non-"no such" connect error after the disconnect returns an error; the activity retry then cannot find the container (`ps --filter network=` no longer lists it, verified above), so it is never reconnected. For the "renamed, not redeployed" case that container is a live service: it loses `svc-<id>` and its `cp-<id>` name on the network, so its public route through nginx and every internal caller fail (502) until that service redeploys. The activity error says only "release private domain: reconnect …".
evidence: probe above; code path `if _, err := d.R.Run(ctx, …args…); err != nil && !errContains(err, "no such") { return nil, fmt.Errorf("reconnect …") }` after the disconnect already happened.
fix: run the reconnect on `context.WithoutCancel(ctx)` with its own short timeout (e.g. 30 s), retry it a couple of times inside ReleaseAlias, and log at ERROR with service id, container id and network when it still fails (an operator line: `docker network connect --alias svc-<id> <net> <ctr>`). Optionally make the next run self-heal: before `ps`, look up containers labelled with the project (`cp.projectId`) that are running but not on the network. Add a unit test for the reconnect-error path (and the "is not connected" skip, also untested). Document the residual in CLAUDE.md.

[STAFF-2] severity: medium
where: control-plane-go/internal/workflows/activities.go:881-893 (with `withIdentity`, the STAFF-3 snapshot)
problem: The snapshot slug can be stale by the time `RunContainer` runs, and `ReleaseAlias` then takes the domain away from the service that owns the slug now. Sequence: service A (`api`) starts a deploy (snapshot slug `api`, build takes minutes); the owner renames A to `web` and creates B named `api` (slug freed by the rename, uniqueness is only among live rows); B (e.g. a managed Redis, no build) deploys in seconds and holds `api.internal`; A's `RunContainer` releases `api.internal` from B and attaches it to A's new container. `api.internal` now answers A's app, silently, until B redeploys. Same owner and project, so not a tenant boundary, but it is exactly the rename-and-reuse flow SEC-2 is about, run in the wrong direction. The STAFF-3 snapshot is right for the env vars; it must not be authoritative for taking an alias from another container.
evidence: `ReleaseAlias(ctx, in.Network, domain, job.ServiceID)` releases any holder whose `cp.serviceId != keep`, with `domain` from the snapshot; no check of the store's current slug.
fix: in `runContainer`, read the service's current slug once (`GetJob`/a slug lookup) before the release; when it differs from the snapshot, skip the domain alias and the release for this deployment (keep the snapshot env, log INFO "renamed during deploy; private domain applies on the next deploy"), so the rename rule "takes effect on the next deploy" holds both ways. Test: rename + another service taking the old slug between LoadJob and RunContainer → no release, alias `svc-<id>` only.

[STAFF-3] severity: low
where: control-plane-go/internal/workflows/deploy.go:369; tests
problem: Nothing tests that the workflow actually passes `ServiceName`/`Slug` into `BuildInput`. `TestRenameMidDeployUsesStartSnapshot` calls `BuildImage` with the fields filled by hand; reverting the one-line `deploy.go` change keeps every test green and silently brings STAFF-3 back.
fix: a workflow-env test (activities mocked or the real ones with fakes) that renames the service after `LoadJob` and asserts the `BuildImage` input (or the build spec's `INFRAPILOT_PRIVATE_DOMAIN`) carries the start slug.

[STAFF-4] severity: low
where: control-plane-go/internal/workflows/activities.go:178-183
problem: The old doc line "BuildInput carries only the deployment ID: the repo URL may embed a token…" was kept above the new paragraph and is now false.
fix: merge into one comment: the deployment id plus the start name/slug; the repo URL (may embed a token) is still read from the store, never put in history.

[STAFF-5] severity: low
where: control-plane-go/internal/workflows/vars.go `withIdentity`; RunContainer
problem: when the store read fails for a slug-less (pre-P2-2) job, the container silently gets no private domain and no release; no log line. Only an in-flight pre-P2-2 history can hit it, so impact is tiny.
fix: log WARN with deployment id when the fallback read fails.

[STAFF-6] severity: low (note, no change required)
where: privnet.go ReleaseAlias
problem: the released container's IP changes on reconnect; nginx caches resolutions for `valid=10s`, so the stale (renamed) service's public URL can 502 for up to ~10 s. One `docker inspect` per container on the network per deploy (could be one batched inspect). Acceptable; mention the blip next to Decision 1 in CLAUDE.md (it says "a brief network blip", fine).

## Rulings on the Engineer's decisions and open items
1. **Drop, not fail (SEC-2):** agree. Failing would let a never-redeployed renamed service block the slug's new owner forever. Conditional on STAFF-1 (the drop must not be able to strand the stale container) and STAFF-2 (only drop from a service that no longer owns the slug). Security has the final word on the policy.
2. **Own containers not released:** agree; matches `svc-<id>` overlap semantics, and managed DBs retire the old container before the new one runs, so a DB never has two holders.
3. **Stopped containers count (`ps -a`):** agree; verified that disconnect/connect on a stopped container works and persists across `start`.
4. **No `GetVersion`:** agree. Replay compares command type and activity type/ID, not inputs; the replay histories pass. An in-flight pre-P2-3 history keeps its recorded `BuildImage` input (deployment id only) on retry and reads the store; `RunInput` is unchanged, and the new worker adds the alias inside the activity. Mixed workers: an old worker ignores the extra JSON fields. No workflow command changed.
5. **Release failure retryable, no tenant line:** agree (daemon problem, not the tenant's settings), with STAFF-1's ERROR log for the stranded case.

Open items: the Connect tab staying on `svc-<id>` is P2-5's scope, agree. "No domain until the next deploy" for services deployed before P2-3: documented in CLAUDE.md; a UI line is Product's call (suggest "applies from the next deploy" in the Networking row; the row also says "the port the app listens on", which reads oddly for a managed DB). Integration test written after the implementation: acceptable, the unit tests were red first.

Other focus points: `checkAlias` replaces `checkName` for aliases only; `svc-<id>` still passes. nginx reattach at startup is unaffected (nginx carries no `cp.serviceId` label and never holds a `.internal` alias, so ReleaseAlias skips it; the unit test covers the nginx-shaped row). Pre-deploy and probe containers join without aliases. Activity retry of ReleaseAlias itself is idempotent (a released container no longer holds the alias). CLAUDE.md bullet is accurate; add the STAFF-1/STAFF-2 behaviour once fixed.

RESULT: CHANGES REQUESTED (2 medium, 4 low)
