# Plan 4 P2-7: image services, Empty service, GET /services/:id, SEC-5, Engineer record

Base: `45df7f3` (amended P2-6). Commit: `59ed08d` (squashed; pre-squash `5661bcf`) "feat(go): Plan 4 P2-7, image and empty services". No migration (the `"image"` column exists since 00005).

## What changed
- New package `internal/imageref`: `Parse` (Docker reference grammar: printable ASCII, max 512 bytes, no leading `-`, lowercase path components, tag `[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}`, digest `sha256:<64 hex>`; a first component with `.`/`:` or `localhost` is the registry), `Check(image, REGISTRY_HOST)` (SEC-5 shape check, no DNS: `gitsrc.LiteralHostForbidden` on the registry host, so IP literals in any notation, `localhost`/`*.localhost`, numeric last labels are refused; also single-label hosts such as `registry:5000`/`postgres:5432` and the internal `REGISTRY_HOST` on any port, case-insensitive), `RegistryAddr` (Hub → `registry-1.docker.io:443`), `Resolve` (every address through `gitsrc.ResolveRepoHost` → `ForbiddenAddr`), `Name`, `Pin`.
- `runtime.Docker.RepoDigests` (`docker image inspect --format {{json .RepoDigests}}`).
- Store: `NewService.Image`, inserted into `"image"`. `testutil.Seed` gives `TypeImage` `nginx:alpine`.
- Workflows: `image.go`: `PullImage` activity (guard → `docker pull` capped at 5 min, heartbeats → pin to `<name>@sha256:…` → `[info]`/`[error]` build-log lines, fixed sentences only), `pullStep` (PullImage + `MarkBuilt{Image: pinned}`), `guardImage`/`pullGuarded` (also used by `RunContainer` and `PreDeploy` before their own pulls for image services), `classifyPullError` (ImageNotFound / ImagePlatform non-retryable). `deploy.go`: `GetVersion("image-service", Default, 1)` selects `pullStep` for image services (after the queued→building claim, so `DeployingStaleAfter` and the ClaimDeploy path are unchanged). `Activities.Resolver` (nil → `net.DefaultResolver`). `deployFailureLine` falls back to `imageFailureLine`.
- Replay: `testdata/deploy_history_image_service.json` recorded with the real Temporal e2e (`RECORD_IMAGE_HISTORY=1`; markers image-service, predeploy, port-discovery), added to `replayedHistories`.
- API: `createAvailable` removed; `{projectId, image, name?}` creates an image service (400 `image_required`, `invalid_image`, `image_host_forbidden`; name = last path component slugified); `{projectId, name?}` creates an empty app (name `app`); `branch` without `repoUrl` is 400 `repo_url_required`. `deployService`: image → `latest` + `EventDeployRequested`; an app without a repo → 409 `repo_url_required`, nothing written. `GET /services/{id}` (owner-checked, 404 `service_not_found`). Settings PATCH `image` (image services only; `null`/`""` refused; `invalid_settings` field `image`). `Deps.RegistryHost` from `cfg.RegistryHost`.
- UI: `NewServiceMenu` rewritten on theme tokens + `useDialogFocus` (`role=dialog`, `aria-modal`, labelled title, Back/Close buttons), all four entries enabled: Docker image (client check `lib/imageRef.ts`, derived name placeholder, create + deploy with deploy-only retry like databases), Empty service (create, then open its Settings). `ServiceSettingsTab`: moved to tokens; image services show an Image field (mono, live client check) instead of Detection/Source/Build and hide Start command; an empty service shows an info note instead of the detect card and may save without a repo (`sourceProblem(form, {serviceType, hadRepo})`). `api.getService(serviceId)` now calls `GET /services/:id`. `errors.ts`: messages for the new codes. `check:logic`: image parse/check/name cases, sourceProblem variants, new codes, suggestionStep.
- `.claude/CLAUDE.md`: deploy flow, Service types, new "Image services" section, create bodies, GET /services/:id, settings `image`, deploy 409, e2e recording, UI bullet.

## P2-6 carry-ins
- RR-1: `resolveRefs` dedupes the scrub list with a map (`inScrub`); test `TestResolveRefsScrubListHasNoDuplicates`. Backlog SEC-3 quota line now includes "shared variables per project (P2-6 re-review RR-1)" (`docs/superpowers/review/backlog.md`, left uncommitted as a review record).
- RR-2: no `window.confirm` left in `cp-ui/src`. New `ConfirmDialog` (`role=alertdialog`, `aria-modal`, `useDialogFocus`, focus on Cancel, Escape/outside click cancel, tokens) used by the shared-variable delete and the Raw editor's delete-on-save. The canvas suggestion card has a second Replace / Keep state (focus on Keep; Replace is the danger button); `suggestionStep` skips the question when the existing row is a pure reference equal to the suggested value ("… Nothing to change." notice). A masked (non-reference) value cannot be compared, so it asks.
- RR-3: `SharedVariablesDialog` bumps a session counter on close; a reveal answer (or its error) from an earlier session is dropped.
- RR-4: unchanged (info).
- Not done: `DeleteServiceDialog` was not moved onto `ConfirmDialog`/`useDialogFocus` (it has its own purge choice; left for the UI polish list).

## Deviations
1. Dev registry: `localhost:5001` (= `REGISTRY_HOST` in dev and prod) is always refused (localhost rule and internal-host rule), so image services use public registries only. Private registries / credentials are out of scope.
2. `startCommand` is not applied to image services (the image's CMD/ENTRYPOINT runs; `RunContainer` sets a command only for managed DBs). The UI hides the field; the API still stores it. Candidate follow-up.
3. `TestPatchSettingsValidates` no longer lists `image` as an unknown key (it is a known key now; covered by `TestSettingsImage`); `TestCreateServiceRefusesUnavailableTypes` and its helper were removed (nothing is unavailable any more); the create table's "app without repo" case became "branch without repo".
4. The digest pin uses `RepoDigests`; an image without a repo digest keeps the tag as written (logged as pulled, no pin).
5. `getService` lost its unused `projectId` parameter (one caller).

## Residuals (for Security)
- The Docker daemon resolves the registry host again (DNS rebinding between the guard and the pull) and follows the registry's token realm and blob redirects (CDN hosts) without our check: the FS-6 host egress firewall is the backstop, as for git.
- A public image runs with the usual limits, caps and `no-new-privileges`; its contents are untrusted as for any repo build.

## Tests / checks
- `go build ./... && go vet ./...`: ok.
- `go test -race -p 2 ./internal/imageref/ ./internal/runtime/ ./internal/store/ ./internal/api/ ./internal/workflows/ ./internal/testutil/ ./cmd/...`: all `ok` (runtime 145.6 s, api 78.0 s, workflows 29.9 s), `EXIT 0`.
- Real Docker (`TestImageServiceRealDocker`, 52 GiB free before): `nginx:alpine` with target port 80 and `traefik/whoami` through discovery (routed to 80): PASS (16.3 s); no leftover containers or networks; pulled images kept.
- `scripts/e2e-temporal.sh` with `RECORD_IMAGE_HISTORY=1`: all E2E PASS, exit 0; replay test passes on the recorded history.
- `golangci-lint run`: `0 issues.` `gosec -quiet -exclude=G204 ./...`: exit 0, no findings.
- cp-ui: `npm run lint`: 0 errors, 3 existing `exhaustive-deps` warnings (ServiceDetailsPanel ×2, ProjectCanvasPage load effect); `npm run build`: built; `npm run check:logic`: `ok: 120 checks passed`.
- `gitleaks detect --redact --no-banner --log-opts="--no-merges --first-parent d4d6a8a..HEAD" --exit-code 1`: 8 commits scanned, no leaks.

## Open questions
- Should image services honour `startCommand` (as a CMD override)? Railway does.
- Should the dev stack allow pulling from the local registry for image services (e.g. a dev-only allow flag)? Today: refused everywhere.

# Fix round 1 (Engineer, 2027-01-01)

Implements the CTO rulings "2027-01-01 Plan 4 P2-7 rulings" (decisions.md) and the Product walk's PROD-1, 3, 4 and 6. One commit: "fix(go): Plan 4 P2-7 review round 1 (SEC-1 registry auth, SEC-2, SEC-3, SEC-5, SEC-6, STAFF-1..4, STAFF-6, PROD-1,3,4,6)". The dev `cp_registry`, the dev stack and every real `.env` were not touched: the dev registry rollout is the separate, user-approved step (runbook).

## Security
- **SEC-1 (registry auth) and SEC-2 (three client contexts).**
  - The registry requires htpasswd auth in the base compose file (dev, smoke-prod and prod). Dev bind-mounts `infra/registry/auth` (git-ignored apart from `.gitkeep`). Prod gets a `registry_auth` volume written by the one-shot `registry-auth` service (the API image's `migrate registry-htpasswd`; `network_mode: none`, read-only, `cap_drop: ALL`, no-new-privileges). The registry `depends_on` it `service_completed_successfully`.
  - `go run ./cmd/migrate registry-htpasswd [--out]` writes `user:<bcrypt>` with mode 0600 (temp file plus rename) from `REGISTRY_USER`/`REGISTRY_PASSWORD` and never prints the password.
  - `runtime.Clients` (new file `clients.go`) is created at worker startup. It holds a 0700 `cp-docker-*` dir with `tenant/config.json` and `registry/config.json` (0600; `auths` for `REGISTRY_HOST` only). Inside `internal/runtime`, `Docker` picks the context per call:
    - tenant: `RunSpec.Tenant`, `PullTenant`, and `RunOnce` create for image services;
    - registry: a ref under `REGISTRY_HOST`, and `Builder.PushEnv` for `docker push`;
    - operator: everything else (buildx, managed-DB and probe pulls).
  - The password never reaches argv, logs, errors or Temporal. `TestRegistryPasswordNeverLeaks` uses a sentinel.
  - Pre-pull check: `Docker.CheckRegistryProtected` runs an anonymous tenant-context pull of `<REGISTRY_HOST>/cp-auth-check:none`. An auth refusal means ok; a not-found or a success means open.
    - `registryProtected` runs before every image-service pull (PullImage, RunContainer and PreDeploy through `guardedTenantPull`).
    - Open registry: non-retryable `ImageServicesUnavailable`, the tenant line "Image services are turned off on this server until its internal registry requires authentication. [image_services_unavailable]", and a worker ERROR.
    - Other check errors are retryable.
  - Worker startup (`checkRegistry`):
    - the login check (a registry-context pull: not found means ok) logs `internal registry login ok`; a failed login is fatal outside development and a WARN in development;
    - it then logs whether anonymous requests are refused.
    - `Config.RequireRegistryCredentials` refuses a non-development worker without the two values; it runs after the legacy-volume check so that `TestRunRefusesSymlinkedLegacyVolumeRoot` keeps its order.
  - Config: the two values are trimmed and must be set together. User `^[A-Za-z0-9._-]{1,64}$`; password 16–72 printable ASCII characters without spaces (the bcrypt limit). `LogValue` shows the user and `registryPasswordSet` only.
- **SEC-3:** image-service containers are removed with `rm -f -v` on retire (`RetirePrevious` reads the service type) and on teardown (`RemoveWithVolumes`, `RemoveServiceContainersWithVolumes`). CLAUDE.md now says "an image service has no persistent storage; data written to a VOLUME path is lost on every redeploy". `-v` for app containers is in the backlog.
- **SEC-5:** a Docker Hub domain with a port (`docker.io:5000/x`, `index.docker.io:8443/…`, `registry-1.docker.io:443/…`) is `invalid_image` in `imageref.Parse`, so it is refused at create, in settings and at deploy; the UI mirrors it. The `imageref` package comment now describes the redirect residual.
- **SEC-6:** every container started through `Docker.Run` and `RunOnce` sets `cp.oneshot`, `cp.stack`, `com.docker.compose.project` and `com.docker.compose.service` explicitly. They are empty, except a pre-deploy container keeps `cp.oneshot=true` and its `cp.stack`. So an image's LABELs cannot make the sweep or compose claim a tenant container. This also closes backlog SEC-G3.

## Staff
- **STAFF-1:** for image services, `PreDeploy` runs the guard inside `pullWithRetry` (one pull func per attempt). A non-retryable error returns at once. Test: `TestImageServicePreDeployRetriesTheGuard` (the resolver fails once, then answers).
- **STAFF-2:** a failed `RepoDigests` call is a retryable error with its own WARN. The tag fallback applies only to an empty or unmatched digest list (a different WARN with the digest count). Test: `TestPullImageDigestReadFailureIsRetryable`.
- **STAFF-3:**
  - The `createType` comment is fixed.
  - `branch` with a `database`/`image` body (or a managed `serviceType`) is 400 `invalid_request`; an app body without `repoUrl` stays `repo_url_required` (`TestCreateBranchOnlyWithARepo`).
  - CLAUDE.md create bullet and Logs line updated.
- **STAFF-4:** real daemon messages were captured on Docker 29.8.2 (ghcr `denied`, quay `401 Unauthorized`, Hub/quay `failed to resolve reference …: not found`, `no basic auth credentials`). They are classified as `image_not_found` line by line (`refusedOrMissing`); `toomanyrequests` stays retryable. Test table: `TestClassifyPullErrorRealMessages`.
- **STAFF-6:**
  - `useDialogFocus` remembers the modal that held the opener; when the opener is gone at the close, focus moves to that modal's first focusable element.
  - The confirmation closes before the row is removed (the delete request is still running), so `SharedVariablesDialog` also calls the new `refocusInside(dialog)` after the delete has re-rendered the list. Focus returns to the dialog when it fell to `<body>`.
  - The Settings Image field's client check goes through the field's error slot: `aria-invalid`, the error border, `aria-describedby` to the error.
- **Ruling 4:** `PATCH …/settings` on an image service refuses `startCommand`, `rootDirectory`, `builder`, `dockerfilePath` and `buildCommand` with 400 `invalid_settings` (the field, plus "<words> applies only to services built from a repository"). `null`/`""` still clear a stored value. Test: `TestSettingsImageRefusesBuildOnlyKeys`, one case per key, plus clearing an older stored value.

## Product
- **PROD-1:**
  - Deployment titles (`deploymentTitle`, used by the tracker and the history list): an image service shows its pinned image (`nginx@sha256:<12 hex>`, "Image" before the pull recorded it); a managed database shows its stock image (`postgres:16`, `redis:7-alpine`, `mongo:7`, `mysql:8.4`, mirrored from `names.go`, because the row stores no image); builds show the ref as before.
  - The UI sends `commitSha: "HEAD"` only for repo-built services (`deployRequestBody`); image and managed deploys send `{}`, so the API stores `latest`.
- **PROD-3:** the Image field shows one message. The live client check replaces the server's message for the field; the help line stays the general help. The footer pointer ("Image: see the message under the field.") is unchanged, because it is not a duplicate.
- **PROD-4:** on the Deployments tab the panel reads `GET /services/:id` for repo-built services. An app without a repo gets a disabled "Deploy Latest", the hint "Add a repository in Settings to deploy." with an Open Settings link, and the empty state "Connect a repository in Settings to deploy this service." While the answer is unknown, Deploy stays offered (the API still answers 409).
- **PROD-6:** deleting a shared variable shows "Deleted KEY. Services that reference ${{shared.KEY}} will fail to deploy until the reference is removed." (`noticeStyle("info")`).
- **PROD-2, PROD-5:** backlog only.

## Tests and smoke
- `TestRegistryRedirectAttackRealDocker` (real Docker, throwaway registries labelled `cp.it=registry-auth`, removed with `rm -f -v`). The redirector is a Go program cross-compiled for the daemon's arch and run in `busybox:1.36`: Docker Desktop's daemon cannot reach a host-only listener.
  - (i) A tenant-context pull of `<redirector>/attacker/x:main`, redirected to the auth registry's victim image, is refused ("no basic auth credentials").
  - (ii) Control: the same redirect to an open registry succeeds, which proves that the redirect is followed.
  - (iii) Still refused with the victim image already in the daemon's cache.
  - (iv) `CheckRegistryProtected` (open vs auth) and `CheckRegistryLogin` (good vs bad password), and an anonymous pull of the victim is refused.
- `TestImageServiceRealDocker` now runs against a throwaway auth registry with `Clients`.
- `TestDockerIntegrationTenantLabelsAndVolumes` uses an image with `LABEL cp.oneshot=true cp.stack=<stack>` plus compose labels and `VOLUME /data`. The sweep does not match, and `RemoveWithVolumes` deletes the anonymous volume while `Remove` keeps it.
- Fake-docker tests: `TestDockerInvocationEnv` (`DOCKER_CONFIG` per pull/run/create), `TestNewClientsWritesConfigs` (0700/0600 and content), `TestClientsContextTable`, `TestRegistryChecks`, `TestHTPasswdLine`, `TestRegistryCredentialRuleMatchesConfig`, `TestRegistryCredentials` (config), `TestCheckRegistry` (startup), `TestBuildAndPushUsesThePushEnv`, `TestRegistryHTPasswd` (migrate), `TestPullImageUsesTheTenantContextAfterTheRegistryCheck`, `TestPullImageRefusesAnOpenRegistry`, `TestRunContainerTenantContext`, `TestImageServiceContainersRemovedWithVolumes`, `TestHubDomainWithPortRefused`.
- `scripts/smoke-prod.sh` changes:
  - it writes `REGISTRY_USER`/`REGISTRY_PASSWORD` (random) into its throwaway env;
  - it checks that `registry-auth` exits 0 and that the worker logs both registry lines;
  - after the app deploy, an anonymous pull of the deployed image (tenant-style client config, this daemon's endpoint) must fail with an auth error;
  - a throwaway redirector (the smoke Caddy image, `cp-prodsmoke-redirector` on `127.0.0.1:15002`, removed in the trap) 307s `attacker/x` to the deployed repository, and an anonymous pull through it must fail with an auth error.
- `scripts/smoke-worker.sh` sets `REGISTRY_HOST=127.0.0.1:1` in its scratch env, so its worker never contacts the dev registry.

## Deviations
1. **Tenant config is `{"auths":{"cp-no-credentials.invalid":{}}}`, not `{}`.** Verified on this Mac: with `{}` the docker CLI detects no auths and uses the platform credential helper (`docker-credential-osxkeychain` was called); with one placeholder entry it is not. The placeholder host is reserved (`.invalid`) and holds no credential.
2. **The tenant context wins over registry even for a `REGISTRY_HOST` ref** (`Context(image, tenant=true)`), so an image service can never get the login.
3. **`DOCKER_HOST` is pinned for the tenant and registry contexts.** Changing `DOCKER_CONFIG` drops the operator's current context (this Mac: `desktop-linux`). The endpoint comes from `docker context inspect` when `DOCKER_HOST` is unset; unix, ssh and npipe are accepted; tcp is refused (`ErrDockerEndpoint`: its TLS material lives in the context store), so an operator on a tcp context sets `DOCKER_HOST`.
4. The htpasswd file is mode 0600. registry:2 runs as root and reads it; root in a container reads a 0600 bind mount on Docker Desktop (tested).
5. Config repeats runtime's credential rule (config cannot import runtime); `TestRegistryCredentialRuleMatchesConfig` keeps the two in step.
6. The `Clients` temp dir is removed on worker shutdown; a killed worker leaves it in its temp dir (no secret for tenants, 0700, only the registry login).
7. The startup check also logs the anonymous-access state (INFO or WARN), not only the login.
8. Password change in production: `up -d` recreates the worker (its env changed) but not the registry (its config did not change), so the runbook adds `restart registry`.

## Commands (this round)
Commit `59ed08d` (squashed; pre-squash `68b602c`).

- Go:
  - `go build ./... && go vet ./...`: ok.
  - `go test -race -p 2 -count=1 ./internal/runtime/... ./internal/config/... ./internal/imageref/... ./internal/worker/build/... ./cmd/worker/... ./cmd/migrate/...`: all ok (runtime 142.5 s).
  - `go test -race -p 2 -count=1 ./internal/workflows/... ./internal/api/...`: ok (workflows 35.5 s, api 76.1 s).
  - Real Docker: `TestRegistryRedirectAttackRealDocker` PASS (6.7 s), `TestImageServiceRealDocker` PASS (15.9 s), `TestDockerIntegrationTenantLabelsAndVolumes` PASS (1.8 s). No test containers are left; `cp_registry` was untouched ("Up 16 hours").
  - `golangci-lint run`: `0 issues.`
  - `gosec -quiet -exclude=G204 ./...`: exit 0.
- Scripts:
  - `scripts/smoke-worker.sh`, with its own project and ports: `smoke: PASS`. Another session's smoke worker held the default metrics port 29091; it was left alone.
  - `scripts/e2e-temporal.sh` (project `p27fixe2e`, port 37333): `e2e: PASS`.
  - `scripts/smoke-prod.sh`, full run in the isolated `cp-prodsmoke` project: `SMOKE_OK`. It showed `registry-auth (one-shot htpasswd): exit 0`, `worker: internal registry login ok, anonymous requests refused`, the app built, pushed and deployed (railpack, 111 s), and `anonymous pull … refused` and `redirect probe 127.0.0.1:15002/attacker/x:main -> registry: refused`. The teardown left 0 containers and 0 volumes.
  - The first two smoke-prod runs failed on the script itself: `grep -q` on a live `docker compose logs` pipe plus `pipefail`. Fixed by reading the log once.
- cp-ui:
  - `npm run lint`: 0 errors, the 3 existing `exhaustive-deps` warnings.
  - `npm run build`: built.
  - `npm run check:logic`: `ok: 123 checks passed`.
- `gitleaks detect --redact --no-banner --log-opts="--no-merges --first-parent d4d6a8a..HEAD" --exit-code 1`: no leaks, exit 0.

## Not done / for the orchestrator
- The dev registry rollout (the runbook "Development stack rollout" steps) waits for the user's OK. Until then, the dev worker WARNs at startup, and image services on the dev stack fail with `image_services_unavailable`. Apps and databases still deploy, because the open dev registry still accepts the anonymous push.
- `decisions.md` and the `p2-task-7*.md` records are not committed (the orchestrator commits them).

## Fix round 2 (re-review RR-1, RR-4..RR-9)

Commit `59ed08d` (squashed; pre-squash `0845558`) "fix(go): Plan 4 P2-7 re-review fixes (RR-1, RR-4..9)". Input: `p2-task-7-rereview.md`. `cp_registry`, the dev stack, the dev DB and the real `.env` files were not touched; the dev API, worker and UI were not restarted.

### Changes
- **RR-4 (medium):**
  - `control-plane-go/docker-compose.yml`: the registry now bind-mounts the file `./infra/registry/auth/htpasswd` → `/auth/htpasswd` (long syntax, `read_only`, `bind.create_host_path: false`) instead of the directory. Without the file, `up` fails with `bind source path does not exist` and leaves the running registry as it was.
  - Verified on a throwaway compose project (`rr4test`, own port, removed): an open registry was up; the `up` with auth and no file exited 1 with that error, and the old container kept running (same ID, still Up). With the file, the new registry answered 401 anonymously and 200 with the login.
  - The prod overlay replaces the list (`volumes: !override`): the rendered prod config (dummy env, scratch copy) still mounts `registry_auth:/auth:ro`, with no bind. `smoke-prod.sh` uses the overlay.
  - `.claude/CLAUDE.md` Development Commands: a warning block. Until the dev rollout, name the services (`docker compose up -d postgres redis clickhouse nginx temporal`), never write the htpasswd file outside the rollout, and never `down -v`. The dev command's comment points to the warning, and so does the nginx-recreate sentence in "Nginx Routing".
  - Runbook "Development stack rollout": the same warning.
- **RR-5:** CLAUDE.md Logs: `PullImage`'s lines are source `build`; the same sentences from `RunContainer`/`PreDeploy` are source `system`.
- **RR-6:** runbook dev rollout:
  - never `down -v`;
  - step 1 records `docker ps --filter name='^cp-'` and the (still open) registry catalog, and checks that no htpasswd file exists yet;
  - step 3 adds `test -s`; step 4 recreates only the registry;
  - step 5 diffs the running `cp-*` containers (names and IDs), checks the volume name, and diffs the catalog read with the login. The password is read with `read -rs` and passed to `curl -K -` on stdin, never in argv.
  - New "Changing the dev password" (rerun `registry-htpasswd`, `docker compose restart registry`: the file is bind-mounted).
  - Rollback: lasts only until the next `up` of the registry from the repo's compose file; to stay rolled back, move the htpasswd file away so such an `up` fails loudly.
  - The `docker ps` name regex was checked on a throwaway `cp-rr6test-*` container (removed).
- **RR-7:** `internal/workflows/image.go`: `registryProtected` wraps the check in `context.WithTimeout(ctx, registryProtectedTimeout)` (30 s, a package var so the test can shorten it). A timeout is the existing retryable "could not check the internal registry" with its WARN. Test `TestRegistryCheckHasItsOwnTimeout` (fake `registryHang` waits for its context):
  - asserts 30 s;
  - then with 50 ms: PullImage fails retryable, pulls nothing and WARNs;
  - `pullGuarded` (RunContainer's path) does the same.

  Without the fix the test hangs until `go test -timeout` (seen: `panic: test timed out after 1m30s`).
- **RR-8:** `TestTenantConfigNeverCallsACredentialHelperRealDocker` (real Docker, throwaway auth registry):
  - fake `docker-credential-{osxkeychain,desktop,pass,secretservice,wincred,ecr-login,gcloud}` scripts that log each call are put first on `PATH` (`t.Setenv`);
  - `PullTenant` of a ref on the registry must fail and log no helper call;
  - control: the same pull with a `{}` config (same `DOCKER_HOST`) must log a `get`, so the check cannot pass vacuously on a CLI that never reads a helper.
- **RR-1:** runbook "Internal registry authentication": never `docker login` into the worker's own (operator) docker config, with the reason. Backlog entry "P2-7 re-review RR-1" (buildx with a no-login `DOCKER_CONFIG` and the existing `BUILDX_CONFIG`).
- **RR-9:** backlog only (optional worker `depends_on: registry: service_started` in prod compose).
- **Nit:** removed the stale two-line getService comment in `cp-ui/src/lib/api.ts`.

### Deviations
- RR-4's optional "fail loudly": done with the file bind mount plus `create_host_path: false` (dev base file only; prod overlay unchanged). Side effect: a rewritten htpasswd file (the writer renames a temp file) is seen only after `docker compose restart registry`, which the runbook now says. The prod side already needed `restart registry` after a password change.

### Commands
- `go build ./... && go vet ./...`: ok.
- `go test -race -p 2 -count=1 ./internal/workflows/ ./cmd/worker/`: `ok infrapilot/internal/workflows 41.295s`, `ok infrapilot/cmd/worker 2.727s`.
- `go test -race -count=1 -v -run 'TestRegistryRedirectAttackRealDocker|TestTenantConfigNeverCallsACredentialHelperRealDocker|TestImageServiceRealDocker|TestRegistryCheckHasItsOwnTimeout' ./internal/workflows/`: all 4 PASS (15.08 s, 0.13 s, 6.25 s, 1.87 s), none skipped.
- `golangci-lint run`: `0 issues.`
- `gosec -quiet -exclude=G204 ./...`: no output, exit 0.
- cp-ui: `npm run lint` 0 errors (the 3 existing `exhaustive-deps` warnings); `npm run build` built; `npm run check:logic` `ok: 123 checks passed`.
- `gitleaks detect --redact --no-banner --log-opts="--no-merges --first-parent d4d6a8a..HEAD" --exit-code 1`: `no leaks found`, exit 0.
- Cleanup: no `cp-it-*`, `rr4test`, `rr6test` containers, volumes or victim/attacker images are left. The `httpd:2-alpine` image, pulled for the throwaway htpasswd, was removed.
