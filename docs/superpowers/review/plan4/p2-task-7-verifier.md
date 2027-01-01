# Plan 4 P2-7 (image services, Empty service, GET /services/:id): Verifier

Commit `59ed08d` (squashed; pre-squash `5661bcf`) on `go-migration`. Tree clean apart from the known untracked files, the modified `backlog.md` (RR-1 review record) and the Engineer record `p2-task-7.md`.

RESULT: PASS

## Suite (from `control-plane-go/`)

| Command | Result |
|---|---|
| `go build ./... && go vet ./...` | `VET_OK` |
| `go test -race -count=1 -p 2 ./...` | 24 packages `ok` (imageref 1.3 s, api 83.5 s, runtime 163.2 s, workflows 30.7 s), no FAIL, `EXIT=0`. `TestImageServiceRealDocker` is not `-short` gated, so it ran (real Docker Hub pulls) |
| `golangci-lint run` | `0 issues.` |
| `gosec -quiet -exclude=G204 ./...` | no output, exit 0 |
| `govulncheck ./...` (180 s alarm) | `No vulnerabilities found.` exit 0 |
| `cp-ui`: `npm run lint` | `0 errors, 3 warnings` (the 3 existing exhaustive-deps warnings) |
| `cp-ui`: `npm run build` | `✓ built in 1.62s` |
| `cp-ui`: `npm run check:logic` | `ok: 120 checks passed` |

Not re-run: `scripts/e2e-temporal.sh` (the Engineer ran it with `RECORD_IMAGE_HISTORY=1`; the recorded history is replayed by `TestReplay*` in the suite above).

## Acceptance points → proving tests

| P2-7 point | Test(s) |
|---|---|
| Image services skip the build; `GetVersion("image-service")` | `TestDeployImageServiceSkipsTheBuild`, `TestDeployImageServiceDefaultVersionBuilds`; replay of `testdata/deploy_history_image_service.json` |
| Invalid image → 400 at create | `TestCreateImageService`, `imageref.TestParseRefuses`, `TestParseErrorNeverEchoesTheValue` |
| Invalid / refused image non-retryable at deploy | `TestPullImageRefusesBeforePulling`, `TestPullImageClassifiesPullErrors`, `TestDeployImagePullFailureMarksFailed` |
| SEC-5 registry host shape check (IP literals, localhost, single label, internal `REGISTRY_HOST`) | `imageref.TestCheckRegistryHost`, `TestCreateImageService` |
| SEC-5 resolve-and-refuse before the pull (also in RunContainer / PreDeploy) | `TestResolveRefusesPrivateAddresses`, `TestPullImageDNSFailures`, `TestImageServiceRunContainerGuardsThePull`, `TestImageServicePreDeployGuardsThePull` |
| Pin by digest (`RepoDigests`), tag kept without a digest | `TestPullImagePinsTheDigest`, `TestPullImageWithoutDigestKeepsTheTag`, `runtime.TestRepoDigests`, `imageref.TestNameAndPinned` |
| Real `nginx:alpine` (targetPort 80) and `traefik/whoami` (discovery) | `TestImageServiceRealDocker` (ran in the suite) |
| `createAvailable` removed; image create API test | `TestCreateImageService`, `store.TestCreateImageAndEmptyService` |
| Empty service create; deploy 409 `repo_url_required`; `branch` without repo 400 | `TestEmptyService`, `TestDeployImageService` |
| `GET /services/:id` owner-checked (other user, malformed, deleted → 404) | `TestGetService` |
| Settings `image` (image services only, null refused) | `TestSettingsImage` |
| P2-6 RR-1 scrub dedupe | `TestResolveRefsScrubListHasNoDuplicates` |
| UI image parse/check/name, sourceProblem, new codes, suggestionStep | `check:logic` (120 checks) |

## Feature, on the running dev stack

API and worker rebuilt at `59ed08d` (squashed; pre-squash `5661bcf`) into `~/cp-logs/bin/{api,worker}`, restarted from `control-plane-go/` with logs appended to `~/cp-logs/go-{api,worker}.log` (worker with `RAILPACK_BIN=$HOME/bin/railpack`). New pids: API 74086, worker 74087. `/readyz` → `{"ok":true}`; worker: `reconciled nginx project networks attached=6 skipped=0 failed=0`, `resumed log streams count=0`. No WARN/ERROR lines in either log during the walk.

Walk in project `test`:

1. New → Docker image: `localhost:5001/x` and `10.0.0.1/x` → inline "The registry must be a public host name such as ghcr.io or docker.io, not an IP address, localhost or an internal name." Nothing created.
2. `nginx:alpine`, name `verify-img`, no target port → Create and deploy. Deployment `cmycf0rvt00025y3ni7av3lpx`: `deployed`, `image = nginx@sha256:25a0ee12…c2c8`, `containerPort = 80` (discovery), warnings: EXPOSE 80 note + "App listens on port 80, not on PORT=8080; traffic was routed to 80…".
   - `curl http://cmycf0rso00015y3n3lafo8lc.localhost/` → `200`, `<title>Welcome to nginx!</title>`.
   - `docker inspect`: `Config.Image = nginx@sha256:25a0ee12…`, `restart=on-failure:10`, mem 512 MiB, `CapDrop [ALL]`, `CapAdd [CAP_CHOWN CAP_SETGID CAP_SETUID]`, `no-new-privileges`, no port bindings; aliases `svc-cmycf0rso…`, `verify-img.internal`.
   - Env: `INFRAPILOT_DEPLOYMENT_ID`, `_PRIVATE_DOMAIN=verify-img.internal`, `_PROJECT_ID`, `_PUBLIC_DOMAIN=cmycf0rso00015y3n3lafo8lc.localhost`, `_SERVICE_ID`, `_SERVICE_NAME=verify-img`, `PORT=8080`; no `INFRAPILOT_GIT_*`, no `NODE_ENV`.
   - Build log: `[info] Pulling image nginx:alpine.` / `[info] Pulled nginx@sha256:25a0ee12…`.
3. Settings → Image `169.254.169.254/x` → Save refused (`invalid_settings` field `image`). `traefik/whoami` → "Saved. Changes apply to the next deployment." → Deploy: `cmycf3g9k00045y3nnfepl6hf` `deployed`, `traefik/whoami@sha256:c4717a8d…`, port 80; the nginx deployment got `stoppedAt`; curl answers `Hostname: 853b8b80d4fd`.
4. New → Empty service `verify-empty` (Enter submits) → panel opens on Settings with "This service has no source yet. Enter a public repository URL and Save, then deploy." Deploy → banner "This service has no repository yet. Enter a repository URL in Settings, then deploy."; DB: 0 deployments for the service.
5. ConfirmDialog (shared variable `VERIFY_P27`), keyboard only: Delete → `role=alertdialog`, focus on Cancel; Escape closes only the confirm, focus back on the row's Delete; Enter, Tab, Enter → deleted (0 rows in `ProjectVariable`).
6. Canvas suggestion: connection verify-empty → redis → "Add REDIS_URL to verify-empty?"; `REDIS_URL` then set behind the card through the API; Enter on Add → "verify-empty already has REDIS_URL. Replace it with ${{redis.REDIS_URL}}?", focus on Keep; Tab, Enter (Replace) → toast "Added REDIS_URL…"; revealed value is the reference, old value gone.
7. API (from the logged-in page, statuses only): `localhost:5001/x`, `10.0.0.1/x`, `169.254.169.254/x`, `registry:5000/x` → 400 `image_host_forbidden`; `Nginx`, `""` → 400 `invalid_image`; `{branch}` → 400 `repo_url_required`; image + repoUrl → 400 `invalid_request`; `GET /services/<own>` → 200 (`settings.image = traefik/whoami`); unknown id → 404 `service_not_found`; no token → 401; PATCH `image: null` and `image` on an app → 400 `invalid_settings field=image`; deploy of the empty service → 409 `repo_url_required`.

Cleanup: connection deleted (200), both services deleted (202 each); teardown events started; no `cp-cmycf*` containers, no `svc-cmycf0rso…`/`svc-cmycf4ov…` route files, the public URL answers 404. Pulled images (`nginx:alpine`, `traefik/whoami`) kept. Other services not touched.

## Regression notes
- Observation (pre-existing, not P2-7): `port`, `redis`, `mongo` in `test` show Online but no tenant containers run on the host (`docker ps` shows only the infra containers, before and after the walk). Known: no container reconciler (backlog).

## Failures
None.
