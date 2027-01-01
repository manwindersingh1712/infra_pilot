# Plan 4 Task 8 Staff review: `PORT` injection and target port

Reviewer: Staff. Scope: `408200a` (squashed into `9b081a0`) (warning cap/truncate/dedupe), `a1d4113` (squashed into `9b081a0`) (PORT injection, target port, `ExposedPorts`), records `4c85424` (squashed into `9b081a0`), `2ac4f43` (squashed into `9b081a0`). Read against the Task 8 text (incl. Task 5 carry-forwards), `task-8.md` and `task-8-product.md`.

## Commands (from `control-plane-go/`, HEAD `2ac4f43` (squashed into `9b081a0`))

```
go build ./... && go vet ./...     ok
golangci-lint run ./...            0 issues.
go test -count=1 -p 2 -run 'TestAddDeploymentWarning|TestRunContainer|TestDeployNodeEnvFollowsBuildProviders|TestDeployWorkflowReplay|TestParseExposedPorts|TestDetectContainerPortAndPull|TestRejectsUnsafeArgumentsBeforeDocker' ./internal/store/ ./internal/workflows/ ./internal/runtime/
ok  infrapilot/internal/store      2.467s
ok  infrapilot/internal/workflows  2.303s
ok  infrapilot/internal/runtime    0.316s
```

Not re-run: `-race`, the full suite, the real check (Engineer's numbers in `task-8.md`).

## What I checked

- **Replay safety: confirmed.** `deploy.go` is untouched. `RunInput`, `RunResult`, `WaitInput`, `RouteInput`, `DeployedInput` and `store.Job` are byte-identical to the parent (the only `activities.go` struct diff is a comment on `ActivityConfig.DefaultContainerPort`, which never crosses an activity boundary). The new behaviour reads `RunInput.Job.Settings`/`.Providers`, already carried since Task 5. The warning write and the extra `docker image inspect` live inside `RunContainer`. No `GetVersion` needed; `TestDeployWorkflowReplay` passes on both histories.
- **Container port used consistently.** `RunContainer` returns `spec.ContainerPort` in `RunResult.ContainerPort`; `deploy.go:214` (`WaitInput.Port`), `:222` (`RouteInput.Port`) and `:236` (`DeployedInput.ContainerPort`) all take it from there, and `RevertRoute` (`activities.go:875`) restores from the stored `Deployment.containerPort`. So the TCP probe, the nginx route and the stored row agree for app/image, legacy and managed. Managed DBs are in the earlier `Managed[...]` branch and untouched; `postgres`/`mysql` (in `IsManaged`, not yet in `Managed`) still fail on the `job.Image == nil` check before any of the new code.
- **`targetPort` range.** Only the dashboard supplies it (`svcconfig.Merge` passes `nil` for the repo side) and the column has `CHECK ("targetPort" BETWEEN 1 AND 65535)`, so `appContainerPort` returning `*target` unchecked is safe.
- **Error mapping.** `invalid_port_variable` is a `temporal.NewNonRetryableApplicationError` of type `InvalidPortVariable`, raised in `RunContainer` before `spec.Validate`, before the pull and before any docker call (test asserts `calls` is empty); the message has no value and no cause. The workflow's default failure path marks the row `failed` and removes the (non-existent) container. Correct, but see STAFF-1 on visibility.
- **`AddDeploymentWarning` CTE.** A data-modifying CTE runs to completion even though the outer `SELECT` does not read it (Postgres semantics), so the `RETURNING 1` is only decoration. The outer `EXISTS` sees the pre-update snapshot, which is fine because it asks only whether the row exists. Under READ COMMITTED two concurrent appends at 19 warnings serialize on the row lock and the second re-evaluates `jsonb_array_length < 20` / `@>` on the new row version, so neither the cap nor the dedupe can be overrun by a race. `left()` counts characters (test with `é` proves the cut is on a character boundary); dedupe compares the truncated text, which is the right key. `"warnings"` is `NOT NULL DEFAULT '[]'` and only the store writes it, so `jsonb_array_length` cannot hit a non-array. Full/duplicate leaves `updatedAt` alone. The one existing caller is the new one; the behaviour change (dedupe) is safe.
- **`ExposedPorts` vs `DetectContainerPort`.** Deviation 2 is justified: the plan's "different single port" needs the whole set, and `DetectContainerPort` returned only the minimum. `parseExposedPorts` now sorts and `slices.Compact`s, so `80/tcp`+`80/udp` count once and `DetectContainerPort` returns the same value as before (`ports[0]` is the old `slices.Min`). Option-injection guard (`checkImage`) is applied and has its own test row.
- **`NODE_ENV` / `PORT` env.** `merge(base, env)`: the owner's `PORT`/`NODE_ENV` win over the injected ones, as planned. `appPort, err = ...` reuses the outer `err` deliberately; fine.
- **Tests.** The 15-row table covers every branch of `appContainerPort`, the warning predicate (none, same, one other, several, target set) and the legacy fallbacks; the invalid-PORT test covers sign, space, decimal, zero, overflow and 20-digit values and checks the value is not echoed; the workflow test proves the build's providers reach the real `RunContainer` (Task 1 STAFF-1). Assertions are specific; no sleeps; store tests use testcontainers and skip under `-short` like the rest of the package.
- **Docs.** The `.claude/CLAUDE.md` paragraph matches the code (precedence, digits-only 1..65535, 8080 default, `PORT` not overriding the owner's, EXPOSE warning only without a target port, `NODE_ENV` rule, legacy rule, 20 x 500 with dedupe) and the `DEFAULT_CONTAINER_PORT` note is right. If PROD-1 rewords the warning, the quoted sentence there must change too (STAFF-5).

## Findings

```
[STAFF-1] severity: medium (carry-forward; plan gap, not an Engineer defect)
where: activities.go appContainerPort (invalid_port_variable); deploy.go markFailed path
problem: A deploy-phase non-retryable error is invisible to the owner. The deployment row becomes `failed` with no reason (MarkFailed takes only the ID), and no `[error]` log line is written (Task 7's `[error]` lines cover build failures only). The reason lives only in the Temporal UI and the worker log. Task 12's plan maps `invalid_port_variable` in `humanizeApiError`, which assumes an API response carries the code; today nothing does.
evidence: deploy.go:128-158 (markFailed(deploymentID) only); grep for `[error]` writers: only the build sink (activities.go:298).
fix: two parts. (a) Concur with PROD-3: Task 11 refuses a bad `PORT` on `POST /services/:id/env` for app/image services (same parsePort rule, 400 `invalid_port_variable`), which is where the UI mapping actually applies. (b) Keep the worker check as the backstop, and before Task 12 give deploy-phase non-retryable failures (`invalid_port_variable`, `InvalidSpec`, later `predeploy_failed`) one `[error]` system/build log line with the fixed sentence, mirroring Task 7 PROD-2, so the deployment view can say why it failed. CTO to place (b), most naturally in Task 10 alongside `predeploy_failed`.
```

```
[STAFF-2] severity: low
where: control-plane-go/internal/workflows/activities.go:817-830 (warnExposedPort)
problem: The doc comment and the record say "Inspect and store errors are logged, never fatal", but an inspect error returns silently; only the store error is logged. The store-error log line has `deploymentId` but no `serviceId` (brief: logs carry both identifiers).
evidence: `if err != nil || len(exposed) != 1 || exposed[0] == port { return }`
fix: either fix the comment ("an image without EXPOSE or an inspect error records nothing"), or log inspect errors other than "no exposed ports" at DEBUG/WARN (would need `errNoExposedPorts` exported or an `errors.Is`-able sentinel). Pass `serviceId` into the WARN. The comment fix alone is acceptable.
```

```
[STAFF-3] severity: low
where: activities_test.go TestRunContainerPort
problem: The rows "target port silences the warning" and the legacy rows prove there is no warning, but not that `ExposedPorts` is skipped (the plan says no inspect is needed when a target port is set; legacy never calls it). A regression that inspects and then discards would pass.
evidence: fakeDocker records "exposed"/"detect" in `calls`, but no row asserts on them.
fix: per row, assert `slices.Contains(e.docker.calls, "exposed")` equals `!legacy && target == nil`, and `"detect"` equals `legacy`.
```

```
[STAFF-4] severity: low (nit, optional)
where: internal/workflows/activities.go:34-36 ContainerRuntime; internal/runtime/docker.go:59-66
problem: `DetectContainerPort` is now `ExposedPorts()[0]`; the interface carries two methods for one inspect.
fix: optional: drop `DetectContainerPort` from `ContainerRuntime` and use `ports[0]` in the legacy branch. Task 13 deletes the legacy branch anyway, so leaving it until then is fine.
```

```
[STAFF-5] severity: low (follows PROD-1)
where: activities.go warnExposedPort message; activities_test.go rows; .claude/CLAUDE.md container-port paragraph
problem: If the CTO accepts PROD-1's rewording, three places quote the sentence.
fix: change all three in the same commit; the sentence must still hold only ports and fixed words, well under MaxDeploymentWarningChars, and the retry-dedupe test keeps working because the text is deterministic.
```

```
[STAFF-6] severity: low (carry-forward to Task 10)
where: RunContainer env/port computation vs the planned PreDeploy activity
problem: Task 10's pre-deploy runs "with the same env" before RunContainer. If PreDeploy builds its env independently it will miss `PORT`/`NODE_ENV` (or diverge on them), and an invalid owner `PORT` would only fail after the pre-deploy command (often a migration) already ran.
fix: Task 10 factors the env + port decision (`appContainerPort`, the `NODE_ENV` rule, `merge`) into one helper that both activities call, and PreDeploy fails with `invalid_port_variable` before running the command.
```

## Deviations (record)

1. Dedupe in `AddDeploymentWarning`: agree. Needed because `runOptions` retries `RunContainer` up to 3 times; the concurrency analysis above shows it holds under races.
2. `ExposedPorts`: agree (see above).
3. `NODE_ENV` kept for legacy `docker`: agree.
4. Asserting `RunSpec.Env` instead of the env file: agree; `Docker.Run` → `writeEnvFile(s.Env)` is covered in `runtime`, and the real check showed the container env.

## Needs-CTO opinions

1. **Legacy `docker` keeps `NODE_ENV=production`.** Agree with Engineer and Product (D3). "Legacy types keep today's behaviour" is the stronger plan line; the change belongs to conversion, and PROD-2 makes Task 13 say so.
2. **Legacy types ignore `targetPort`.** Agree with Product D4: refuse a non-null `targetPort` for legacy types in Task 11 (`invalid_settings`, field `targetPort`), accept `null`. Honouring it would be harmless today (the column is new, so no legacy row has a value), but it adds a behaviour Task 13 deletes, and a refused setting is clearer than one with two meanings. If the CTO prefers honouring it, it is a 3-line change (`if legacy && target != nil { port = *target }`) plus flipping the "legacy react EXPOSE 80" row, still no replay impact.
3. **Invalid owner `PORT` with a target port set.** Accept as built (Product D5). Routing does not depend on it, and Railway does not validate it. With PROD-3 the save-time check refuses a bad `PORT` for app/image anyway, so the deploy-time gap only remains for rows written before Task 11.
4. **Warning wording.** Agree with Product D2/PROD-1: reword in this task, because the text is persisted per deployment. Mechanics in STAFF-5.

RESULT: APPROVE (0 critical, 0 high, 1 medium carry-forward, 5 low). Nothing blocks the commits as they stand; PROD-1's rewording (with STAFF-5) and STAFF-2's comment fix are the only in-task edits I would make, STAFF-1/STAFF-6 go to Tasks 10-12.
