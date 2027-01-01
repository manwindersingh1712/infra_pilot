# Plan 4 P2-3: private networking (`<slug>.internal`), Security review

Commit: `55d27f5` (squashed; pre-squash `45a198a`) ("feat(go): Plan 4 P2-3, private networking (<slug>.internal)"). Engineer record: `p2-task-3.md`. Rulings: decisions.md "2026-12-31 Plan 4 P2-1 rulings (CTO)", ruling 5 (SEC-2).

## Tools (from `control-plane-go/`)
- `gosec -quiet ./internal/runtime/... ./internal/workflows/...`: 4 issues, all pre-existing G204 in the `Runner` itself (`exec.go:95,123,166`, `logstream.go:65`); none in the files this commit adds or changes.
- `gitleaks detect --no-banner --log-opts="45a198a^!"`: no leaks found. (Pre-squash commit ids; squashed into `55d27f5`.)
- `govulncheck ./...` (alarm 180): No vulnerabilities found. `go.mod`/`go.sum` unchanged; `cp-ui/package.json` unchanged (no npm audit needed).
- `go test -count=1 ./internal/runtime/ -run 'PrivateDomain|Alias|ReleaseAlias' -v`: `TestDockerIntegrationPrivateDomain` (real Docker, 5.0 s), `TestRunSpecAliasValidation`, `TestReleaseAlias`, `TestReleaseAliasErrors` PASS. Container and network counts on the host were the same before and after (13 / 14): the test cleaned up.
- `go test -count=1 -short ./internal/workflows/`: ok.

## What was checked
1. **Drop vs fail (SEC-2).** Drop is accepted. `ReleaseAlias` only lists containers on `cp-proj-<projectId>` (`docker ps --filter network=<name>`: Docker matches the exact name or an ID prefix, and `cp-proj-…` is not hex), and only acts on a container that holds the alias in `NetworkSettings.Networks[<that exact name>]`. A project network has one owner, so the containers that can be released are the same owner's (a renamed-not-redeployed or deleted service). The only foreign container on every project network is `cp_nginx`; it has no `cp.serviceId` label and never holds a `<slug>.internal` alias (it is connected without aliases), so it is skipped (`held=false`). The unit test covers nginx being left alone. No cross-tenant hijack or disruption path found.
2. **Label spoofing.** `owner` comes from the `cp.serviceId` label. A tenant image can carry `LABEL cp.serviceId=…`, but `containerLabels(job)` passes `--label cp.serviceId=<id>` at run, which overrides image labels; pre-deploy containers get the same label; probe containers use `PROBE_IMAGE`. A tenant cannot make its container look like the keep-service.
3. **Argument injection.** `network` through `checkName`, `alias` through `checkAlias` (first character alphanumeric, so never a flag), `keepServiceID` through `ValidServiceID`, every container id from `ps` through `containerIDRE` (`^[0-9a-f]{12,64}$`), and every re-added alias through `checkAlias` before the first docker call that changes anything. The inspect format string is constant. All through `Runner`, argv only, no shell. OK.
4. **`checkAlias`.** DNS labels `[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?`, ≤ 253 total, leading digit accepted (ruling 5). `Slugify` only produces `[a-z0-9-]`, trimmed, ≤ 40, never empty, so every stored slug passes. `svc-<id>` still passes (it replaced `checkName` for aliases).
5. **Case-insensitive match.** `strings.EqualFold` on ASCII-only aliases (both sides went through `checkAlias`/our own spec); Unicode folding (e.g. the Kelvin sign) cannot arise. Slugs are lowercase anyway. OK.
6. **Bare slug.** Only `svc-<id>` and `PrivateDomain(slug)` (always contains `.internal`) are added; the workflow test asserts the bare slug is never an alias. Because of the dot the domain cannot shadow `svc-<id>`, `cp-<id>`, `cp-pre-*`, `cp-probe-*` or `cp_nginx`.
7. **Managed DBs.** Get the domain too; their old container is retired before the new one runs, and the own service's containers are never released. OK.
8. **DNS on 127.0.0.11.** Aliases are per network: another project's network cannot resolve `api.internal` (integration test case 1). A two-label `<slug>.internal` cannot shadow `host.docker.internal`, `gateway.docker.internal` or GCP's `metadata.google.internal` (three labels). A lookup of a `.internal` name no container holds is forwarded to the host resolver, as any other name already is (no new exposure).
9. **Logging.** The INFO line carries service id, deployment id, domain and container id; no values.
10. **Deploy race, own service.** Two deploys of the same service both keep their own holders (as `svc-<id>` today). Integration test case 4 covers a redeploy releasing nothing.

## Findings

[SEC-1] severity: low
where: control-plane-go/internal/workflows/activities.go (runContainer, `withIdentity(ctx, in.Job)` then `ReleaseAlias`)
problem: The domain comes from the deploy's start snapshot (STAFF-3), and `ReleaseAlias` drops it from every other service. A deploy that started before its service was renamed away from `api` (or before the service was deleted, until the teardown cancels it) still runs `RunContainer` with `api.internal` and releases it from the service that now owns `api` and has already deployed. Result: `api.internal` points at the renamed (or soon-removed) service until the new owner redeploys; for a deleted service, after its teardown removes the container, nothing answers. Clients of the new owner (including, after P2-5/P2-6, connection strings built on `<slug>.internal`) would reach the wrong container. Both services belong to the same owner and project, so this is a self-inflicted integrity/availability problem, not cross-tenant.
evidence: `job := a.withIdentity(ctx, in.Job)` → `domain := PrivateDomain(job.Slug)` → `a.Docker.ReleaseAlias(ctx, in.Network, domain, job.ServiceID)`; nothing compares `job.Slug` with the service's current slug or its deleted state before releasing.
fix: Inside `runContainer`, before `ReleaseAlias`, read the service's current slug and deleted flag once (a store read inside the activity, no workflow version needed). If the service is deleted or its current slug differs from the snapshot, do not add the domain and do not release (log INFO; the container keeps `svc-<id>`, and its `INFRAPILOT_PRIVATE_DOMAIN` is stale until the next deploy, which the rename note already says). Add a unit test: snapshot slug `api`, current slug `web` → no release, no domain alias.

[SEC-2] severity: low
where: control-plane-go/internal/runtime/privnet.go (ReleaseAlias, disconnect then connect)
problem: If `docker network disconnect` succeeds and the reconnect fails with anything other than "no such" (daemon error, context cancelled by a teardown or the activity timeout between the two calls), the stale container is left off the project network, and the error fails the attempt. The retry's `docker ps --filter network=` no longer lists it, so nothing ever reconnects it: that service loses `svc-<id>` and its nginx route answers 502 until it is redeployed. Same owner only; availability.
evidence: `if _, err := d.R.Run(ctx, "", "docker", args...); err != nil && !errContains(err, "no such") { return nil, fmt.Errorf("reconnect …") }` with no compensation; `ctx` is the activity context for both calls.
fix: Run the reconnect on a short disconnected context (e.g. `context.WithoutCancel(ctx)` with a 30 s timeout) so a cancel between the two calls cannot strand the container, and on a reconnect failure log WARN with the container id (and say so in the returned error) so the operator can reconnect it. Optional: retry the reconnect once.

## Notes (no finding)
- Drop-not-fail is the right choice: failing would let a never-redeployed renamed service block the new owner's deploys indefinitely. The cost (a brief disconnect of the stale container, IP change; nginx re-resolves at request time) is confined to the owner's own project.
- `ps -a` (stopped holders count) is correct: a stopped stale container with a restart policy would otherwise regain the alias on restart.
- A slug that somehow fails `checkAlias` would make `ReleaseAlias` return a retryable error before `Run`'s non-retryable `ErrInvalidSpec`; unreachable with `Slugify`, so not a finding.

## Verdict
Design approved (drop, not fail). No cross-tenant path, no injection, the bare slug is never added, tests pass and clean up. Two low findings, both within one owner's own project; either can be fixed in this task's fix round or deferred to the backlog (owner: Engineer, before P2-5 publishes `<slug>.internal` connection strings).

RESULT: FINDINGS (low: 2)
