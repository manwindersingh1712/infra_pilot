# Plan 4 P2-7: Staff review

Commit `59ed08d` (squashed; pre-squash `5661bcf`) "feat(go): Plan 4 P2-7, image and empty services" (base `45df7f3`). Task text: plan 4 "Task 7 (P2-7)" with the Task 1 STAFF-2/PROD-1, Task 6a SEC-5 and Task 12 carry-forwards. Engineer record: `p2-task-7.md`.

## Checks run
- `go build ./... && go vet ./... && golangci-lint run ./...`: ok, `0 issues.`
- `go test -count=1 ./internal/imageref/`: ok.
- `go test -count=1 -p 2 ./internal/workflows/ -run 'Replay|TestDeployImage|TestPull|TestImageService|TestResolveRefs' -v`: all PASS, including `TestDeployWorkflowReplay` (now 5 histories), `TestDetectWorkflowReplay` and `TestImageServiceRealDocker` (17.3 s, real Docker Hub pulls).
- `go test -count=1 -p 2 ./internal/api/ -run 'TestCreateImageService|TestDeployImageService|TestEmptyService|TestGetService|TestSettingsImage|TestCreateServiceBodies|TestCreateAndListServices|TestPatchSettingsValidates'`: ok.
- Recorded history `testdata/deploy_history_image_service.json`: decoded the marker payloads: `image-service` marker recorded (search attribute `["image-service-1"]`, then `predeploy-1`, `port-discovery-1`), activities LoadJob, Claim, PullImage, MarkBuilt (`nginx@sha256:…`), ClaimDeploy, EnsureNetwork, RunContainer, WaitHealthy, SwitchRoute, MarkDeployed, RetirePrevious, StartLogStream. No BuildImage.
- cp-ui: `npm run lint` 0 errors (3 existing warnings), `npm run check:logic` `ok: 120 checks passed`, `tsc -p tsconfig.app.json --noEmit` exit 0. Not run: `npm run build` (writes `dist/`; read-only review), the full `go test -race ./...` (Engineer ran it; Part 2 gate runs it again).

## Focus areas

**GetVersion("image-service").** Correct. It is called only when `job.ServiceType == store.TypeImage`, inside the existing `!managed && job.Image == nil` branch and after the queued→building claim. The condition depends only on the `LoadJob` result, so it is deterministic on replay. Histories without the marker (all 4 existing ones are non-image services) never reach the call. A pre-P2-7 image-service history (none can exist: `createAvailable` refused `image`) would replay `DefaultVersion` → `buildStep`. Both branches are tested: `TestDeployImageServiceSkipsTheBuild` (v1: pull, built, no build, pinned image reaches MarkBuilt and RunContainer) and `TestDeployImageServiceDefaultVersionBuilds` (`OnGetVersion → DefaultVersion` → BuildImage, no PullImage). The new replay history is recorded with the real server. ClaimDeploy and `DeployingStaleAfter` are untouched.

**PullImage.** Timeouts and retries are sound: 5 min pull cap, StartToClose 6 min, 1 min heartbeat timeout with `keepAlive` every 20 s, 3 attempts (10 s ×2). The guard comes first, then pull, then the `RepoDigests` pin. Invalid image, forbidden host, NXDOMAIN, ImageNotFound and ImagePlatform are non-retryable; SERVFAIL, timeout and other pull errors are retryable. Cancellation returns `ctx.Err()` and writes no line. Tenant lines are fixed sentences only, and a test asserts that docker's text never reaches the log. The pinned image is stored through `MarkBuilt` and run by digest. Findings STAFF-2, STAFF-4 and STAFF-5 are refinements.

**After the pull.** Image services follow the app path:
- `appEnv`: PORT, targetPort, 8080, no `NODE_ENV`.
- `warnExposedPort`, port discovery, health, restart policy and pre-deploy. `RunContainer` and `PreDeploy` guard again before their own pull (both tested).
- `SystemVars`: no git variables (`ServiceType != TypeImage`). `refs.go` already treats image services as routed and git-less.

`TestImageServiceRealDocker` covers nginx:alpine with target port 80 and traefik/whoami through discovery.

**API.**
- Create: `image_required`, `invalid_image` and `image_host_forbidden` are tested, with the derived name.
- Deploy of an image service writes `latest` + `deploy.requested`.
- Deploy of an empty app answers 409 `repo_url_required`, writes nothing, and succeeds after `repoUrl` is set (tested).
- `GET /services/{id}` reuses `ownedService` and `publicService`, so it has the list shape with credentials masked. It answers 404 for another user's, a malformed or a deleted service, and 401 without a token (tested).
- Settings `image`: `takeImage` runs before the shape check. It is for image services only, refuses `null`, `""` and non-strings, and the merged value goes through the locked transaction. Tested.

**Removed or changed tests.** None were weakened:
- The removed `TestCreateServiceRefusesUnavailableTypes` and its helper tested a gate that no longer exists. `TestCreateImageService` replaces them with positive cases and refusals.
- The "app without repo"/"nothing" 400 cases are now positive behaviour and are covered by `TestEmptyService`.
- The `image` unknown-key case became a known key, covered by `TestSettingsImage`.

**UI.**
- `NewServiceMenu` is on tokens, uses `useDialogFocus` and `role=dialog`/`aria-modal`/`aria-labelledby`. It has Back and Close buttons and the generation guard. The image and database paths retry only the deploy. Empty service opens Settings.
- `ServiceSettingsTab` image and empty modes are correct. `sourceProblem` variants are covered in `check:logic`.
- `ConfirmDialog` is a correct nested `aria-modal`: the outer `useDialogFocus` ignores keys while it is open, and Escape stops propagation.
- The Replace/Keep card uses `key` so `autoFocus` re-fires, focus starts on Keep, and Replace is the danger button. `suggestionStep` answers "same" only for a `reference: true` row with an equal value.
- No `window.confirm` is left.

**CLAUDE.md.** The new "Image services" section, the create, settings and deploy bodies, `GET /services/:id` and the UI bullet all match the code. One gap is in STAFF-3.

## Findings

[STAFF-1] severity: low
where: control-plane-go/internal/workflows/predeploy.go:183-191
problem: PreDeploy runs `guardImage` once, outside `pullWithRetry`. A transient DNS failure (SERVFAIL) fails the whole deployment, because the guard's "could not resolve the image registry host" error is retryable but PreDeploy has one attempt (CTO-6). The pull that follows is retried 3 times inside the activity for exactly this reason (STAFF-6 of Task 10).
evidence: `if err := a.guardImage(...); err != nil { return err }` comes before `a.pullWithRetry(ctx, spec.Image)`. `preDeployOptions` allows one attempt. `PullImage` and `RunContainer` retry the same condition through Temporal.
fix: for image services, run the guard per attempt inside the retry loop: pass a pull func, as `RunContainer` does with `pullGuarded`. Return a non-retryable guard error at once. Test: the fake resolver fails once, then answers, and PreDeploy succeeds.

[STAFF-2] severity: low
where: control-plane-go/internal/workflows/image.go:196-203
problem: When `RepoDigests` fails (a transient `docker image inspect` error), PullImage succeeds unpinned and the deployment runs by tag. `RunContainer` then pulls the tag again, and the tag may have moved since, which defeats "the container runs exactly what was pulled". The WARN also says "has no digest of its repository" when the real cause was an error, and it logs `err=nil` in the genuine no-digest case.
evidence: `digests, err := a.Docker.RepoDigests(...); if pinned := ref.Pin(digests); err == nil && pinned != "" { … } else { Warn("pulled image has no digest …", "err", err) }`.
fix: return a retryable error when `RepoDigests` errors. A retry re-pulls from cache, which is cheap. Keep the tag fallback only for an empty or unmatched digest list, and use two distinct log messages. Add a fake-docker test for the error case.

[STAFF-3] severity: low
where: control-plane-go/internal/api/services.go:250-253 (the `createType` comment), services.go:135-138, .claude/CLAUDE.md "Logs"
problem:
- The `createType` doc comment still says "A body with none of them is an app (and answers repo_url_required)". It is now an empty service.
- `branch` without `repoUrl` is now 400 `repo_url_required` for every body, including `{database, branch}` and `{image, branch}`, which used to ignore the branch. This is harmless, but undocumented, and the code name is odd for those bodies.
- `deployFailureLine` now falls back to `imageFailureLine`, so RunContainer and PreDeploy guard failures write image sentences as source `system`. The CLAUDE.md "Logs" paragraph lists the `system` sentences without them. The "Image services" section only mentions the `build` lines from PullImage.
fix: update the comment. Either limit the branch rule to `typ == app` or document it in the create bullet. Add one clause to CLAUDE.md: "a registry refusal in RunContainer/PreDeploy is written as source `system`".

[STAFF-4] severity: low
where: control-plane-go/internal/workflows/image.go:216-227 (`classifyPullError`)
problem: The classifier needs `unauthorized:` with a colon. For an anonymous pull of a private ghcr.io (or similar) image, docker typically ends the message with `…/manifests/<tag>": unauthorized` or `: denied`, with no colon and no "pull access denied". That error is then retried 3 times (about 30 s plus 3 pulls) and reported as `[image_pull_failed]` "may be a temporary registry problem" instead of `[image_not_found]` "not found, or it is private". This is the most likely user mistake with image services.
evidence: the `TestPullImageClassifiesPullErrors` table has only Docker Hub strings.
fix: capture the real daemon messages for a private ghcr.io image and a missing quay.io image, add them to the table, and match a trailing `: unauthorized` / `: denied` (the last error segment) as ImageNotFound. Keep `toomanyrequests` retryable.

[STAFF-5] severity: low (follow-up / backlog)
where: control-plane-go/internal/workflows/activities.go:933-941, predeploy.go:183-191
problem: Each deploy of an image service contacts the public registry up to 3 times: PullImage by tag, then PreDeploy and RunContainer by digest. The pinned image is already local after PullImage. Docker Hub's anonymous pull limit is per host IP, and every tenant shares it. A registry outage between PullImage and RunContainer also fails a deploy whose image is already on disk.
evidence: `RunContainer` always calls `pull(ctx, spec.Image)`. `PreDeploy` calls `pullWithRetry`.
fix (follow-up, not blocking): for a digest-pinned image service, skip the pull when `docker image inspect <name@sha256>` succeeds locally. Keep the guard. A digest cannot change content, so the local copy is exactly what was pulled. Record it in the backlog if it is not done now. Also record that pulled tenant images accumulate on the host (no image GC), as built images already do.

[STAFF-6] severity: low
where: cp-ui/src/components/ConfirmDialog.tsx / hooks/useDialogFocus.ts, cp-ui/src/components/ServiceSettingsTab.tsx (image field)
problem:
- After you confirm a shared-variable delete, the element that opened the dialog (the row's Delete button) is removed. `useDialogFocus` skips the return (`document.contains(back)` is false), so focus falls to `<body>` while the outer SharedVariablesDialog is still open, and keyboard users lose their place.
- The Settings Image field shows the client `imageProblem` message in help style, without `aria-invalid` or error colour, unlike the New menu.
fix:
- When the return target is gone, focus the nearest `[aria-modal="true"]` ancestor's first focusable element. The outer dialog's ref is enough.
- Render the Image field's client problem through the field's error slot, or set `aria-invalid`, as the New menu does.

## Rulings on the Engineer's deviations
1. **Dev registry refused (`localhost:5001`).** Accepted. This is SEC-5's intent: `REGISTRY_HOST` holds every tenant's built images, and a tenant naming it could run another tenant's image. Public registries only.
2. **`startCommand` not applied to image services.** Accepted for P2-7, because the task text does not ask for it. The API still stores the value, and the UI hides the field. Record it in the backlog together with Open question 1.
3. **Test changes.** Accepted; nothing was weakened (see "Removed or changed tests").
4. **Tag kept when no repo digest.** Accepted for a genuinely digest-less image. It should not also apply when `RepoDigests` fails (STAFF-2).
5. **`getService(projectId)` parameter dropped.** Accepted (one caller; tsc clean).

## Open questions
1. **Should image services honour `startCommand` as a CMD override?** Staff view: yes, as a follow-up owned by Product, not in P2-7. Railway supports it, and `RunSpec.Cmd` already exists for managed DBs. It needs a decision on shell vs argv (the pre-deploy command uses `sh -c`, which a distroless image lacks). Until then, either refuse `startCommand` on image services with `invalid_settings` or keep storing it silently. Staff prefers refusing, so the API does not accept a value it ignores, but that is a CTO/Product call.
2. **Dev-only allow flag for the local registry?** No. A flag that, when mis-set, lets a tenant pull any tenant's image from the internal registry is a production foot-gun. Dev testing works with public images (`TestImageServiceRealDocker`). If local-only testing is ever needed, use a test-only `Resolver`/`RegistryHost` override in the tests, never a config value.

## Verdict
The workflow versioning, replay coverage, SEC-5 guard placement, API shape and UI are correct and well tested. Every finding is low. STAFF-1, STAFF-2 and STAFF-4 are small fixes worth taking in a fix round. STAFF-3 and STAFF-6 are cleanups. STAFF-5 can go to the backlog.

RESULT: APPROVE (0 critical, 0 high, 0 medium, 6 low)
