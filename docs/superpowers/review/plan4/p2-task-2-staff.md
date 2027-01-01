# Plan 4 P2-2 (system variables INFRAPILOT_*): Staff review

Commit `4435f7b` (squashed; pre-squash `facd064`). Engineer record: `p2-task-2.md`. Reviewer: Staff.

## Checks run (from `control-plane-go/`, at `4435f7b` (squashed; pre-squash `facd064`), clean tree)

- `go build ./... && go vet ./... && golangci-lint run ./...`: clean, `0 issues.`
- `go test -p 2 -count=1 ./internal/workflows/ ./internal/worker/build/ ./internal/store/ ./internal/api/`: all ok. With `-v`: `TestSystemVars*`, `TestRunContainerSystemVars*`, `TestRunContainerManagedSystemVars`, `TestPreDeploySystemVars`, `TestBuildImageSystemVars`, `TestDeployWorkflowReplay`, `TestDetectWorkflowReplay`, `TestGetJobJoinsServiceAndProject` and `TestSystemVariablePrefixIsReserved` PASS. The store and API tests ran against the testcontainers Postgres; none were skipped.

## Path coverage (is each injection point tested?)

| Path | Code | Test that fails if the injection is removed |
|---|---|---|
| Run, app/image/legacy | `runContainer` → `appEnv(job, env, sys)` | `TestRunContainerSystemVarsOverrideUserRows`, `…ForJobWithoutSlug` |
| Run, managed | `merge(merge(m.Env, env), sys)` | `TestRunContainerManagedSystemVars` |
| Pre-deploy | `preDeploy` → `appEnv(…, sys)` | `TestPreDeploySystemVars` |
| Build, activity | `Spec.SystemEnv`, `CommitShaEnv` | `TestBuildImageSystemVars` |
| Build, prepare `--env` | `Detect` → `buildVars` | `TestBuildAndPushRailpackSystemVars`, `TestBuildImageWithRealBuilderCarriesRepoFileSettings` |
| Build, buildx secrets | `secretValues` → `buildVars` | `TestBuildAndPushRailpackSystemVars`, `TestBuildAndPushDockerfileSystemVars` |
| secrets-hash excludes system | `buildArgs` `hashIDs` | `TestBuildAndPushRailpackSystemVars` (the hash equals the owner-only hash, and does not change with the deployment ID) |
| Commit sha to the deploy phase | `buildStep` `job.GitCommitSha = out.CommitSha` | `TestDeployCarriesBuildOutputToTheDeployPhase` |
| Node-era row dropped | `decryptedEnv` | `wantSystemVars` (`INFRAPILOT_CUSTOM`, `infrapilot_lower`) in each path test |
| API refusal | `setServiceEnv` | `TestSystemVariablePrefixIsReserved` |

The tests are strong. There is one gap (STAFF-4).

## SystemVars per service type

- `app`: all eight. The public domain is the host of `Nginx.RuntimeURL`, without the scheme or `NGINX_PORT`. The commit is the one rev-parse returned, falling back to a hex request.
- Legacy `docker`: same as `app`. It builds through Detect, so the git variables are correct.
- `nodejs`/`nextjs`/`react`: these never deploy (`builder_removed`), so the question does not arise.
- `image`: no git variables (it checks `SourceImage != nil || type == image`), and the public domain is present. This is correct for P2-7.
- `mongodb`/`redis`: identity variables plus the private domain. There is no public domain (`IsManaged`) and there are no git variables. The `merge(merge(m.Env, env), sys)` order cannot override the password key, because no system name collides with it.
- `PORT`/`NODE_ENV` are never touched, because no system name collides with them.

## Rulings on the Engineer's decisions

1. **Absent, not empty.** Accepted. This matches `RAILWAY_PUBLIC_DOMAIN`, and an absent variable lets apps use `${VAR:-default}`.
2. **Managed DBs get the identity variables and the private domain.** Accepted, because P2-6 needs `${{db.INFRAPILOT_PRIVATE_DOMAIN}}`.
3. **Public domain is the host only.** Accepted. The plan's parameter name `publicURL` became `publicDomain`. That is a parameter name, not a type name, so no CTO rename is needed.
4. **Commit sha from `git rev-parse HEAD` in `BuildAndPush`.** Accepted. Most deploys request the branch name, so the requested ref is not a commit, and only the builder knows HEAD. The 40/64 lower-hex check and the fixed error text are right. A redundant second rev-parse runs for a hex request, because `checkoutRef` already ran one. That costs one git call and does not matter.
5. **No `workflow.GetVersion`.** Accepted. I checked this against Temporal's determinism rules:
   - The only workflow-code change assigns a field from an activity result. It adds no command and reorders none.
   - On replay the SDK matches commands by type and activity ID/type. It never compares activity inputs, so the larger `Job` in later `RunInput`/`PreDeployInput` payloads does not matter. `TestDeployWorkflowReplay` passes unchanged.
   - Upgrade with a deploy in flight:
     - Old `LoadJob`/`BuildImage` results lack the new fields. They decode as `""`, `systemVars` re-reads the name and slug (decision 6), and the commit falls back to a hex request. For a branch-tip deploy the commit sha is therefore absent for that one deployment. This is acceptable.
     - If `BuildImage` started on the old worker and is retried on the new one, the new worker's code runs and returns `CommitSha`.
     - Rollback to an older binary: `encoding/json` ignores unknown fields (`CommitSha`, `GitCommitSha`, `ServiceName`, `Slug`), so an old worker replays or continues a new history without error.

   This is a data-only change, the same class as Task 7's `BuildOutput.Settings`.
6. **Old jobs without a name or slug are re-read from the store.** Accepted and tested. A failed read only omits the two variables. Since 00006 makes `slug` NOT NULL and names cannot be empty, the extra read happens only for pre-P2-2 histories. See STAFF-3 for a related snapshot inconsistency.
7. **`Spec.SystemEnv` is kept out of the cache key and the secrets-hash.** Accepted. The caveat (a cached Railpack step can see an older deployment's values) is documented in CLAUDE.md.

   One consequence is not written anywhere. Every Railpack plan now has secrets, even for a service with no variables, and the secrets-hash argument is always passed. So the first Railpack build of each service after the upgrade misses the cache once. This is informational and needs no fix. If the Engineer touches the CLAUDE.md paragraph anyway, one clause could say so.
8. **The detect preview gets no system variables.** Accepted. A `railpack.json` `secrets` entry that names a system variable fails the preview but not the build. This is a narrow edge; add it to the backlog rather than fix it now.
9. **Drop every Node-era row instead of overriding it.** Accepted, and it is better than the plan's "override". A Node-era `INFRAPILOT_PUBLIC_DOMAIN` on a managed DB can no longer appear where the real variable is absent. The WARN carries `serviceId` and the key, never the value.

   Keeping `DELETE` lenient is right. The rows still appear in `GET /services/:id/env` with no indication that they are ignored. That is acceptable: only Node-era data can hold them, and the WARN is in the worker log.
10. **Order of checks** (400 → 404 → `reserved_env_var` → `reserved_variable`). Accepted.

**The test fixture change** (`realBuildRunner` now answers `git rev-parse`) is justified. `headCommit` correctly refuses empty output, and the test now also asserts the resolved sha in prepare's env and in `BuildOutput.CommitSha`.

## Findings

[STAFF-1] severity: medium
- **Where:** `internal/workflows/vars.go:60` (`set(VarServiceName, job.ServiceName)`), checked by `internal/runtime/docker.go:256` (`validateEnv`).
- **Problem:** A Node-era service name that contains a line break makes every run and pre-deploy fail after the upgrade.
- **Scenario:**
  - The Node API stored `name` unvalidated (`control-plane/apps/api/src/controllers/serviceController.ts`), while the Go API validates with `cleanName`, which refuses control characters.
  - A Node-era row whose name contains `\n` or `\r` now puts that name into `INFRAPILOT_SERVICE_NAME`.
  - `validateEnv` refuses a value with a line break (`env var "INFRAPILOT_SERVICE_NAME": value must be valid UTF-8 without line breaks`), so `RunContainer` and `PreDeploy` fail on every deploy of a service that deployed fine before P2-2.
  - The build is also affected: the value goes into prepare's and buildx's process env. A line break is legal there, but it is still the wrong value.
  - The owner gets no actionable message. Renaming fixes it, but nothing tells them to rename.
- **Fix:** In `SystemVars`, omit `INFRAPILOT_SERVICE_NAME` when the name contains a control character, or replace control characters with a space. Add a case in `TestSystemVarsOmitsWhatDoesNotApply`.

[STAFF-2] severity: low
- **Where:** `internal/workflows/vars.go:61` (`set(VarGitBranch, job.Branch)`).
- **Problem:** `INFRAPILOT_GIT_BRANCH` can name a branch the build did not use.
- **Scenario:**
  - `POST /services/:id/deploy {"commitSha": "feature-x"}` is accepted, because `gitsrc.ValidRef` admits branch-shaped refs.
  - `checkoutRef` then fetches and checks out `feature-x`, and `INFRAPILOT_GIT_COMMIT_SHA` is its HEAD.
  - But `INFRAPILOT_GIT_BRANCH` says the configured branch (`main`), so the two variables describe different refs.
- **Fix:** Set the branch only when the requested ref is the branch, `HEAD`, the legacy `main` default, or a hex commit. Otherwise leave it absent, which matches the "absent, not empty" rule. Alternatively, document that it is always the configured branch. Either way, add a test row.

[STAFF-3] severity: low
- **Where:** `internal/workflows/activities.go:357` (`BuildImage` reads a fresh `GetJob`) compared with `runContainer`/`preDeploy`, which use the `LoadJob` snapshot from history.
- **Problem:** The build and the container can see different names for the same deployment.
- **Scenario:** The owner renames the service while its deploy is building. The build's `INFRAPILOT_SERVICE_NAME` and `INFRAPILOT_PRIVATE_DOMAIN` carry the new name and slug, while the container's carry the old ones (the job loaded at the start).
- **Impact:** Harmless today. In P2-3, however, the alias comes from `job.Slug`, so the container's alias and `INFRAPILOT_PRIVATE_DOMAIN` (old slug) agree, while a value baked in at build time names the new slug.
- **Fix:** Pick one source:
  - The snapshot: have `BuildImage` take the name and slug from the snapshot, for example by passing them in `BuildInput`. That is a data-only change, the same class as decision 5.
  - Or note in CLAUDE.md that a rename during a build is picked up by the next deploy.

  Fold this into P2-3, which must decide which slug the alias uses anyway.

[STAFF-4] severity: low
- **Where:** `internal/workflows/activities.go:819` and `:901` (merge order); tests in `internal/workflows/vars_test.go`.
- **Problem:** The "system over owner" merge order in `appEnv` and in the managed branch is not tested on its own.
- **Evidence:** `decryptedEnv` drops every namespace row before the merge. If the merge were reversed (`merge(sys, env)`), every test would still pass. The builder's `buildVars` precedence *is* tested, because `systemSpec` puts a spoofed row in `BuildEnv`.
- **Fix:** Add a unit test that calls `appEnv(job, map{"INFRAPILOT_SERVICE_ID": "x"}, map{"INFRAPILOT_SERVICE_ID": "real"})` directly, or drop the "override" claim from the comments. One assertion is enough.

## Other checks (no finding)

- **Package boundaries.** Only `store` holds SQL (`GetJob` adds `s."name", s."slug"`). The single new git call goes through `b.git`, that is, through the `runtime` Runner. Nothing new shells out directly.
- **Scrubbing.** System values are deliberately not scrubbed. Owner values are still scrubbed in pre-deploy output (`TestPreDeploySystemVars`). The build scrubber still reads `BuildEnv` only. Correct.
- **Caller maps are not modified.** `BuildAndPush` clones `SystemEnv` before adding the sha (tested), and `buildVars` clones too.
- **The API refusal is case-insensitive and applies to every service type.** `setServiceEnv` is the only write path for service variables (`UpsertEnvVar`'s one caller). The P2-6 shared-variable routes must reuse `IsSystemVarKey`; the plan text already says so.
- **CLAUDE.md is accurate** against the code: which types get which variables, the host-only public domain, the rev-parse source and the hex fallback, the drop with a WARN, the hash and cache caveat, the detect preview, and the API entry. The UI error text exists (`cp-ui/src/lib/errors.ts`).

## Verdict

None of the four findings blocks the gate. STAFF-1 should be fixed in this task, because it can break the deploys of an existing Node-era service. STAFF-2 and STAFF-4 are small, and fixing them in the same round is recommended. STAFF-3 can be carried into P2-3. All ten Engineer decisions are accepted. The no-`GetVersion` ruling (decision 5) is confirmed correct: the change is data-only, replay passes, and mixed-version workers in both directions are safe.

RESULT: CHANGES REQUESTED (0 critical, 0 high, 1 medium, 3 low)

## Re-review (fix round 1)

Commit `4435f7b` (squashed; pre-squash `b6e2574`) (P2-2 squashed, parent `17ff5ee`). Read-only.

Checks: `go test -race -count=1 ./internal/workflows/` ok; `-run TestSystemVars -v`: `TestSystemVarsServiceNameControlChars`, `TestSystemVarsGitBranch`, `TestSystemVarsWinTheMerge` and the earlier `TestSystemVars*` PASS; `go vet ./internal/workflows/` clean.

- **STAFF-1: resolved.** `SystemVars` sets the name through `cleanValue` (`strings.ToValidUTF8` then `unicode.IsControl` → space). That covers exactly what `runtime.validateEnv` refuses (CR, LF, invalid UTF-8), plus NUL (which `os/exec` would refuse) and TAB/DEL/C1. The variable stays present. The build path uses the same `SystemVars`, so the build env is fixed too. The test covers LF, CRLF, TAB, NUL, NEL, DEL and an invalid byte.
- **U+FFFD replacement: accepted.** A UTF8-encoded Postgres cannot return invalid UTF-8, so the branch is defensive. It is harmless, keeps the variable present rather than failing the deploy, and is cheaper than an absent/present special case. The CLAUDE.md sentence mentions only the control-character rule. That is fine, because the replacement cannot happen on this schema.
- **STAFF-2: resolved.** `gitBranch` mirrors `build.checkoutRef` case by case:
  - `ref == branch` or `HEAD`: no checkout, so the configured branch.
  - The legacy `"main"`: tip of the configured branch.
  - Hex refs: `commitRe` is the same `^[0-9a-fA-F]{7,40}$` as `build.hexRefRe`, so the configured branch.
  - Any other ref: fetched by name, so the ref itself.
  - A name that fails `gitsrc.ValidBranch` is absent. This covers a Node-era configured branch with a line break.
  The table test covers each case. The CLAUDE.md "System variables" text matches the code.
- **STAFF-4: resolved.** The managed merge is now `managedEnv`, and `RunContainer` calls it (`activities.go:818`). `TestSystemVarsWinTheMerge` calls `appEnv` and `managedEnv` directly with an owner `INFRAPILOT_SERVICE_ID`. Reversing either merge makes `"spoof"` win and fails the test. The test also checks that the caller's map is unchanged.
- **STAFF-3:** carried to P2-3 as ruled.

[STAFF-R1-1] severity: info
- **Where:** `internal/workflows/vars.go` `gitBranch`.
- **Observation:** A requested ref that `ValidRef` admits but that is not a branch is reported as `INFRAPILOT_GIT_BRANCH`:
  - a tag (`v1.2.3`);
  - a 41 to 64 hex SHA-256 commit id, which `checkoutRef` also treats as a non-hex ref.
  This follows the builder's own reading (it fetches the ref by name) and the documented rule ("another requested ref is itself the branch"). Distinguishing tags would need a git call in the build. No change is needed now. If the UI ever offers tag deploys, revisit this, together with the 64-hex case in `hexRefRe`.

### Verdict

STAFF-1, STAFF-2 and STAFF-4 are fixed and tested. The U+FFFD replacement is accepted. There are no new blocking findings.

RESULT: APPROVED (0 critical, 0 high, 0 medium, 0 low, 1 info)
