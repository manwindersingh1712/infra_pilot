# Plan 4 P2-7 fix round 1: combined re-review (Security, Staff, Product)

Commit reviewed: `59ed08d` (squashed; pre-squash `4ae7b4c`) (P2-7 squashed with fix round 1). Inputs: decisions.md "2027-01-01 Plan 4 P2-7 rulings (CTO)", `p2-task-7.md` "Fix round 1" (changes and 8 deviations), `p2-task-7-{security,staff,product,verifier}.md`. Read-only: no edits, commits or pushes. `cp_registry`, the dev stack, the dev DB and the real `.env` files were not touched. Only `docker compose --env-file /dev/null config --hash registry` was run against the dev compose file (read-only, see RR-4).

## Commands run

- `go test -race -p 2 -count=1 ./internal/runtime/ ./internal/config/ ./internal/imageref/ ./internal/workflows/ ./internal/api/ ./cmd/worker/`: all ok. runtime 152.7 s, config 1.7 s, imageref 1.3 s, workflows 38.6 s, api 80.6 s, cmd/worker 2.2 s.
- `go test -race -count=1 -v -run 'TestRegistryRedirectAttackRealDocker|TestImageServiceRealDocker' ./internal/workflows/`: both PASS (7.1 s and 16.0 s), not skipped. The daemon's answer for (i) and for (iii) warm cache: `failed to resolve reference "127.0.0.1:50080/attacker/x:main": pull access denied … authorization failed: no basic auth credentials`.
- `go test -count=1 -v -run TestDockerIntegrationTenantLabelsAndVolumes ./internal/runtime/`: PASS.
- `go build ./... && go vet ./... && golangci-lint run`: `0 issues.`
- `govulncheck ./...` (180 s alarm): `No vulnerabilities found.`
- `gosec -quiet ./...`: only the 4 known G204 runner sites (`exec.go:95,123,166`, `logstream.go:65`). No new finding.
- `gitleaks detect --redact --log-opts="4ae7b4c^!"`: `no leaks found`. (Pre-squash commit ids; squashed into `59ed08d`.)
- `cd cp-ui && npm run check:logic`: `ok: 123 checks passed`.
- Cleanup: every throwaway container (`rr-*`, `cp-it-*`), its anonymous volume and the victim/attacker images were removed. The 7 dangling volumes on the host all predate this review and were not touched. Free disk stayed at 48 GiB.

## Security (mandatory)

### SEC-1: independent reproduction against the new code path

I built this setup in the scratchpad, separate from the Engineer's test:
- `registry:2` with htpasswd on `127.0.0.1:15931`. The htpasswd file came from the branch's own `migrate registry-htpasswd` binary, run outside `control-plane-go/` so that no `.env` was loaded.
- An open `registry:2` on `127.0.0.1:15932`.
- A Go redirector inside `busybox:1.36` on `127.0.0.1:15933`. It logs every request and whether it carries an `Authorization` header, and 307s `attacker/x` manifests and blobs to `victim/app` on the target registry.
- Docker 29.8.2 with the containerd snapshotter. The tenant client config had the exact `tenantConfigJSON` bytes, the registry client config held only `auths["127.0.0.1:15931"]`, and `DOCKER_HOST` was pinned to the desktop-linux socket, as `Clients.Env` does.

| Case | Result |
|---|---|
| Anonymous push to the auth registry (tenant config) | refused: `no basic auth credentials` |
| Push through the registry config | ok (digest `sha256:93e2a8…`) |
| (i) Cold tag attack `127.0.0.1:15933/attacker/x:main`, tenant config | refused: `no basic auth credentials`; victim not in the daemon |
| (ii) Control: same redirector → open registry | pulled, and `cat /victim.txt` printed `RR-VICTIM-MARKER`. The redirect path is live on this Docker |
| (iii) Warm cache: the victim was pulled first through the registry config. Then the tag attack | refused |
| (iii) Warm cache, digest attack `…/attacker/x@sha256:93e2a8…` (the victim's own manifest digest) | refused |
| Warm cache, direct anonymous pull of the victim by tag and by digest | refused |
| `docker run` and `docker create` of the redirect ref in the tenant config (implicit pull) | refused, and no attacker ref left in the daemon |
| Redirector log | every request `auth=false` (HEAD/GET manifests, blobs) |

The Engineer's `TestRegistryRedirectAttackRealDocker` covers (i) through (iv) through the real `runtime.Docker`/`Clients`/`ExecRunner` path, and it passed on my run. Together with the manual run, SEC-1 is closed whatever the cache state. The digest attack fails because the daemon always resolves the manifest at the registry, even when the content is local.

### Other Security checks

- **Credential never in argv, logs, Temporal or errors.**
  - The worker never runs `docker login`. The login exists only in `registry/config.json`: base64 in a 0600 file inside a 0700 `cp-docker-*` dir that is removed on shutdown.
  - `Builder.PushEnv` and `Clients.Env` carry only `DOCKER_CONFIG`/`DOCKER_HOST` paths. Nothing reaches activity inputs or outputs.
  - `Config.LogValue` logs `registryUser` and `registryPasswordSet` only.
  - The config and htpasswd errors never include the value. `TestRegistryPasswordNeverLeaks` checks argv, env, errors and logs with a sentinel.
  - `migrate registry-htpasswd` prints `wrote … for registry user rrtest (password not shown)`, and I grepped its output for the password: 0 hits. It refuses the password as an argument and refuses a short password.
  - The htpasswd file is 0600, `rrtest:$2a$10…`, and does not contain the password.
- **Config file modes and content.** 0700 dirs, 0600 files. Tenant = `{"auths":{"cp-no-credentials.invalid":{}}}`. Registry = only `auths[REGISTRY_HOST]`. `TestNewClientsWritesConfigs` asserts both.
- **Deviation 1 (placeholder) and the keychain helper.** I verified it with fake `docker-credential-{osxkeychain,desktop,pass,secretservice}` helpers first on PATH that log every call. With the tenant placeholder config a pull made **no helper call**. With `{}` the CLI called `osxkeychain get`. So the platform helper cannot be used for tenant pulls today. The only guard against a future docker CLI changing this is my manual check (RR-8).
- **Deviation 3 (`DOCKER_HOST` pinning). Can a tenant pull fall back to the operator config?** I found no path:
  - `Clients.Env(ClientTenant)` errors when `Clients` is nil or has no tenant dir (`errNoTenantConfig`). A runner without `EnvRunner` errors too.
  - `ExecRunner.RunEnv` appends the override after `baseEnv`, and os/exec keeps the last duplicate. Tested in `exec_test.go:270` (`DOCKER_CONFIG=/given` wins over `/base`).
  - With `DOCKER_CONFIG` overridden the CLI never reads `~/.docker`. `DOCKER_AUTH_CONFIG` is not in `basePassEnv`.
  - An inherited `DOCKER_CONTEXT` loses to the pinned `DOCKER_HOST` in the CLI's context resolution. A missing context store makes the command fail; it never falls back.
  - A tcp context is refused at startup (`ErrDockerEndpoint`), so startup fails closed.
- **Context selection.** Every tenant-image command is tenant:
  - `PullTenant` serves `PullImage` and `guardedTenantPull`, the latter used by `RunContainer` and, per attempt, by `PreDeploy`.
  - `RunSpec.Tenant` is set for the image-service `docker run` (`activities.go:978`) and for the pre-deploy `docker create` (`predeploy.go:189`).
  - `Context` puts tenant first, even for a `REGISTRY_HOST` ref.

  No other `docker pull/run/create` in `internal/runtime` touches a tenant image: the raw calls at `docker.go:547,574,677,743` use `PROBE_IMAGE` and other worker-chosen images.
- **Open-registry safety check.** It runs before every image-service pull, through dockerd and in the tenant context:
  - a 401 means ok;
  - "not found", "manifest unknown" or a successful pull means open, which fails non-retryable `ImageServicesUnavailable` with the fixed tenant line and an operator ERROR;
  - anything else is retryable.

  Real Docker (iv) tells the two registries apart. A misread (for example, some unrelated "not found") fails closed.
- **htpasswd generation.** bcrypt DefaultCost. Config and `runtime.CheckRegistryCredentials` share one rule (`TestRegistryCredentialRuleMatchesConfig`). The user has no `:` and the password is 16–72 printable ASCII.
- **Prod `registry-auth` one-shot.** Root only to write into the fresh volume, `network_mode: none`, `read_only`, `cap_drop: ALL`, `no-new-privileges`, `restart: "no"`. The registry depends on it with `service_completed_successfully`. `${REGISTRY_PASSWORD:?}` stops compose on an empty value. The compose file holds no secret. The runbook forbids credentials in `daemon.json`/`certs.d`/`hosts.toml`. smoke-prod (Engineer run) showed `registry-auth exit 0`, the login ok, the anonymous pull refused and the redirect probe refused.
- **SEC-2:** closed, via the tenant context (above).
- **SEC-3:** closed. `RemoveWithVolumes`/`RemoveServiceContainersWithVolumes` run for image services on retire (`containerRemover`) and on teardown. If the service read fails, retire falls back to plain `rm -f`, which only leaves a volume behind. `TestDockerIntegrationTenantLabelsAndVolumes` passes.
- **SEC-5:** closed. `imageref.Parse` refuses a Hub domain with a port (`TestHubDomainWithPortRefused`).
- **SEC-6:** closed. `tenantLabelOverrides` applies to every `Run` and `RunOnce`; only one-shots set real `cp.oneshot`/`cp.stack`. The integration image with `LABEL cp.oneshot=true cp.stack=<stack>` and compose labels is not matched by the sweep.

### Security findings

```
[RR-1] severity: low (pre-existing, not SEC-1; backlog)
where: internal/worker/build/builder.go (docker buildx build in the operator context); prod worker_docker_config volume
problem: BuildKit's base-image pulls (a Dockerfile FROM, Railpack's images) take credentials from buildx's session,
  which reads the OPERATOR docker config. If the operator ever runs `docker login` there (a Docker Hub login
  for the rate limit, ghcr.io), a tenant Dockerfile `FROM docker.io/<operator>/<private>:tag` is served with the
  operator's login: the same confused deputy as SEC-2, on the build path. The internal registry is not exposed
  this way: its login is only in the registry context, and the cp-builder container's loopback is not the host's.
evidence: ruling 1 keeps buildx in the operator context; exec.go passes HOME/DOCKER_CONFIG/BUILDX_CONFIG to buildx.
fix: runbook line now: "never `docker login` into the worker's own docker config". Later, run buildx with
  DOCKER_CONFIG pointing at a config without auths and BUILDX_CONFIG at the existing buildx state dir.
```

```
[RR-2] severity: info
where: dockerd content store (containerd snapshotter), shared by every tenant
problem: the daemon stores content by address, so knowing a layer digest of another tenant's built image is
  effectively read access: a crafted manifest whose layers are already local is not fetched again. Not reachable
  today: the redirect path cannot read the victim's manifest (401, above), and built-image digests are never shown
  to another user.
fix: none now. When built images are pinned by digest (the "before multi-host" item), show digests only to their
  owner (as today's owner-checked routes do).
```

```
[RR-3] severity: info
where: docker-compose.prod.yml registry-auth
problem: the stopped one-shot keeps REGISTRY_PASSWORD in `docker inspect` Config.Env. It is the same value and the
  same trust boundary (Docker socket = root) as the worker's env_file.
fix: none (accepted).
```

RESULT: FINDINGS (0 critical, 0 high, 0 medium, 1 low, 2 info). SEC-1 and SEC-2 are closed and independently reproduced; SEC-3, SEC-5 and SEC-6 are closed. Nothing blocks the Part 2 gate on the Security side.

## Staff

- **`clients.go` selection.** Correct, and the one rule sits in one helper:
  - `Context(image, tenant)`: tenant first, then `REGISTRY_HOST` by exact `host:port` (case-insensitive, from the first path component; `localhost:5001` alone is a Hub name and stays operator), then operator.
  - `TestClientsContextTable` covers each row, and `TestDockerInvocationEnv` asserts `DOCKER_CONFIG` for every pull, run and create the ruling lists, with no env for operator commands.
  - Without credentials (development), the registry context uses the tenant config: an anonymous push to an open registry, as before.
  - `RegistryEnv` on a nil `Clients` returns nil: operator, only in tests.
- **STAFF-1:** closed. The guard and the open-registry check run per attempt inside `pullWithRetry`, and a non-retryable error returns at once. Covered by `TestImageServicePreDeployRetriesTheGuard`.
- **STAFF-2:** closed. A `RepoDigests` error is retryable with its own WARN; the no-digest WARN carries a digest count. Covered by `TestPullImageDigestReadFailureIsRetryable`.
- **STAFF-3:** the code and comment are closed (`branch` on a `database`/`image` body answers 400 `invalid_request`). The CLAUDE.md Logs sentence is wrong (RR-5).
- **STAFF-4:** closed. `refusedOrMissing` checks line by line: the ghcr `denied`, quay `401 Unauthorized` and containerd `…: not found` lines are `ImageNotFound`, and `toomanyrequests` still retries (`TestClassifyPullErrorRealMessages`). The SEC-1 redirect lands in `ImageNotFound` through `no basic auth credentials`, confirmed by real Docker.
- **STAFF-6:** closed. `useDialogFocus` falls back to the outer `aria-modal`, and `refocusInside` runs after the delete re-render. The Image field uses the field's error slot (`aria-invalid`, `aria-describedby` to the error, danger border).
- **Ruling 4:** closed.
  - `refuseBuildOnly` refuses a non-empty value for `builder`, `buildCommand`, `dockerfilePath`, `rootDirectory` and `startCommand` on image services with fixed words; `null` and `""` pass.
  - `TestSettingsImageRefusesBuildOnlyKeys` passes.
  - The UI sends only changed fields (`settingsDiff`), so an image service's save never carries them.
- **Smoke scripts:**
  - smoke-prod: generates random credentials, checks the one-shot exit code and the two worker lines, runs the anonymous pull with the placeholder config, and runs a Caddy redirector probe. The 307 is checked with curl before the pull.
  - smoke-worker: pins `REGISTRY_HOST=127.0.0.1:1`, so it never reaches the dev registry.
  - e2e-temporal: runs on fakes and needs no registry change.
- **Runbook:** the prod upgrade and password-change steps are right (deviation 8: `restart registry`). The dev rollout keeps `registry_data`: `docker compose up -d registry` only, and `name: control-plane` pins the volume to `control-plane_registry_data`, which I checked on the running container. Gaps are in RR-4 and RR-6.
- **CLAUDE.md:** the registry, env vars, image services and `registry-htpasswd` match the code, except RR-5.

### Staff findings

```
[RR-4] severity: medium (operability; docs fix)
where: control-plane-go/docker-compose.yml (registry auth in the base file), .claude/CLAUDE.md "Development Commands"
problem: a bare `docker compose up -d` in control-plane-go now recreates cp_registry, and without
  infra/registry/auth/htpasswd the new registry:2 exits at once. CLAUDE.md's own dev command does this, and so
  does its "recreate cp_nginx after a config change" advice. The "separate, user-approved" rollout can therefore
  happen by accident, and it breaks dev: every build push and every built-image pull fails until someone writes
  the file and sets the worker credentials. Stored images are safe (named volume).
evidence: `docker compose --env-file /dev/null config --hash registry` = b81c1018…; the running cp_registry's
  com.docker.compose.config-hash = 62bbadbc… (compose will recreate it). infra/registry/auth holds only .gitkeep.
  A throwaway registry:2 with REGISTRY_AUTH=htpasswd and no file: "exited exit=2", /v2/ unreachable (panic trace).
fix: before the gate, add to CLAUDE.md Development Commands (and to the runbook's dev section): "until the registry
  rollout, do not run a bare `docker compose up -d`: name the services (`docker compose up -d nginx` …); a bare
  up recreates cp_registry with authentication and it will not start without the htpasswd file". Mention it in
  the orchestrator's rollout/gate request. Optionally give REGISTRY_AUTH_HTPASSWD_PATH a preflight in the
  runbook (`test -s infra/registry/auth/htpasswd`).
```

```
[RR-5] severity: low (docs)
where: .claude/CLAUDE.md "Logs" ("An image service's pull errors are build-log lines (source `build`) …, including
  the registry refusals of RunContainer/PreDeploy")
problem: the code writes those RunContainer/PreDeploy lines as source `system` (activities.go:883,
  predeploy.go:147 via deployFailureLine → imageFailureLine), which is what CTO ruling 3 (STAFF-3) asked for.
  Only PullImage writes `build`.
fix: "… PullImage's lines are source `build`; the same sentences from RunContainer/PreDeploy (including
  `[image_services_unavailable]`) are source `system`."
```

```
[RR-6] severity: low (runbook)
where: docs/superpowers/runbook/prod-compose.md "Development stack rollout" / "Rollback (development)"
problem: ruling 1's rollout checks are incomplete:
  - no explicit "never `docker compose down -v`";
  - no "running services untouched" check;
  - no check that the stored images are still served after the recreate (only an app redeploy, which rebuilds).
  Also, after a rollback from a local copy, the next bare `up -d` from the repo applies auth again (RR-4).
fix: add "never `down -v` (registry_data holds every built image)". Add to step 5:
  - `docker ps` shows the running app containers unchanged;
  - `curl -s -u "$REGISTRY_USER:…" http://127.0.0.1:5001/v2/_catalog` lists the old repositories (run from a
    shell that reads the password without echoing it).
  Rollback: note that it lasts only until the next bare `up -d` from the repo.
```

```
[RR-7] severity: low
where: internal/workflows/image.go registryProtected → runtime.Docker.CheckRegistryProtected
problem: inside activities, the open-registry check (a docker pull against the internal registry) has no timeout
  of its own (startup uses 30 s). A hung registry stalls the attempt until the heartbeat or StartToClose limit. In
  PullImage this happens before keepAlive starts, so the 1 min heartbeat timeout ends the attempt, which costs
  minutes across 3 attempts.
fix: wrap the check in context.WithTimeout(ctx, 30*time.Second) (as checkRegistry does). The timeout stays a
  retryable error.
```

```
[RR-8] severity: low (test strength)
where: internal/workflows/registry_auth_docker_test.go
problem: deviation 1 (the placeholder entry stops the docker CLI from using the platform credential helper) has
  no automated guard. A docker CLI upgrade that changes ContainsAuth/DetectDefaultStore would silently give tenant
  pulls the operator's keychain. The redirect test cannot see it: the keychain holds nothing for 127.0.0.1:<port>.
fix: in the real-Docker test, put fake docker-credential-{osxkeychain,desktop,pass,secretservice} scripts that log
  each call first on PATH (t.Setenv), run one PullTenant, and assert the log is empty. I ran this check by hand;
  it passed (with `{}` the helper is called, with the placeholder it is not).
```

```
[RR-9] severity: info
where: docker-compose.prod.yml worker depends_on
problem: the worker does not depend on the registry. Its fatal startup login check (30 s) relies on the registry
  being up by then; otherwise the worker exits and `unless-stopped` restarts it (self-healing, noisy). On a
  password change the worker crash-loops until `restart registry` (runbook step, deviation 8).
fix: optional: `registry: {condition: service_started}` under the worker's depends_on.
```

Nit: `cp-ui/src/lib/api.ts:225-226` still says "getService reads one service … through the project's list: there is no single-service GET" above the new comment. Delete those two lines.

RESULT: APPROVE (0 critical, 0 high, 1 medium, 4 low, 1 info). RR-4 is a docs fix that should land before the gate request goes to the user. The rest can be done in the gate docs commit or the backlog.

## Product

I checked these in code (no browser):
- **PROD-1:** closed.
  - `deploymentTitle` shows `nginx@sha256:<12 hex>`, or "Image" before the pull, for image services, and the stock image (`postgres:16`, `redis:7-alpine`, `mongo:7`, `mysql:8.4`) for managed databases; builds keep the 8-character ref. The tracker and the history list both use it.
  - `deployRequestBody` sends `commitSha: "HEAD"` only when `needsRepo`; `api.ts:222` and the panel use it.
  - `check:logic` covers both.
- **PROD-3:** closed. The Image field shows one message: the live client check replaces the server's message in the error slot. The footer pointer stays, as it is not a duplicate.
- **PROD-4:** closed.
  - On the Deployments tab the panel calls `GET /services/:id` for repo services only, and calls it again each time the tab is shown, so adding a repo in Settings and coming back re-enables Deploy.
  - An app without a repo gets a disabled Deploy with "Add a repository in Settings to deploy." plus an Open Settings link, and the empty state reads "Connect a repository in Settings to deploy this service."
  - When the answer is unknown, Deploy stays offered (the API answers 409).
- **PROD-6:** closed. `references.ts:405`: "Deleted KEY. Services that reference ${{shared.KEY}} will fail to deploy until the reference is removed." (info notice).
- **New texts:**
  - `[image_services_unavailable]`, "Image services are turned off on this server until its internal registry requires authentication.": clear to a self-hosting user and fixed text. It appears only while the dev registry has not been rolled out.
  - Settings refusals such as "start command applies only to services built from a repository", with the words "build command", "Dockerfile path" and "root directory": readable, they name the field, and never echo the value.
  - `errors.ts` maps `image_not_found` the same way as the build-log sentence.

No new Product findings. Release-note line to add: "Image services are available once the server's internal registry requires a login (done automatically in production; a one-time step on existing development stacks)."

RESULT: APPROVE

## Overall

SEC-1 is closed. My own redirect attack was refused in every variant: cold, warm cache, by digest, and through run/create. The control succeeded, so the redirect path is live. The credential reaches no argv, log, error or Temporal history, and tenant pulls cannot fall back to the operator config or the keychain helper. The fix round meets the CTO ruling's acceptance criteria.

Before the gate request: fix RR-4 (warn against a bare `docker compose up -d` until the dev registry rollout) and the RR-5 doc sentence. RR-6 to RR-8 are small follow-ups; RR-1 goes to the backlog.
