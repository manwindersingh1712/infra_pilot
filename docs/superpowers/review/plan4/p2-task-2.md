# Plan 4 Part 2 Task 2 (P2-2): system variables (INFRAPILOT_*)

Engineer record. Commit: see the report (`feat(go): Plan 4 P2-2, system variables (INFRAPILOT_*)`). Base: `17ff5ee` (squashed; pre-squash `04c8986`) (P2-1).

## What changed

- `internal/workflows/vars.go` (new): `SystemVars(job, publicDomain, privateDomain)` (the plan's fixed name; the second parameter is the public *domain*, host only), the `Var*` name constants, `publicDomainOf(runtimeURL)` and `Activities.systemVars(ctx, job)`.
- `internal/workflows/names.go`: `PrivateDomain(slug)` = `<slug>.internal` ("" without a slug). P2-3 reuses it for the alias.
- `internal/store`:
  - `Job.ServiceName`, `Job.Slug` (read by `GetJob`), `Job.GitCommitSha` (`json:",omitempty"`, never read from the DB; set by the workflow's build step).
  - `SystemVarPrefix = "INFRAPILOT_"`, `IsSystemVarKey(key)` (case-insensitive prefix match).
- `internal/workflows/activities.go`, `predeploy.go`:
  - `appEnv(job, env, sys)`: base (`NODE_ENV`/`PORT`) → owner's variables → system variables last.
  - `RunContainer`: app/image through `appEnv`; managed: `merge(merge(m.Env, env), sys)`.
  - `PreDeploy`: same `appEnv`. Its scrub list stays the owner's values only.
  - `BuildImage`: `build.Spec.SystemEnv = a.systemVars(ctx, job)`, `CommitShaEnv = INFRAPILOT_GIT_COMMIT_SHA`; `BuildOutput.CommitSha = res.CommitSha` (`omitempty`).
  - `decryptedEnv` drops every stored row whose key `IsSystemVarKey` (WARN naming the key, the value is not decrypted). Covers the build, the run, the pre-deploy and the detect preview.
- `internal/workflows/deploy.go` `buildStep`: `job.GitCommitSha = out.CommitSha`.
- `internal/worker/build`:
  - `Spec.SystemEnv`, `Spec.CommitShaEnv`, `BuildResult.CommitSha`, `DetectInput.SystemEnv`.
  - `BuildAndPush`: after `checkoutRef`, when `CommitShaEnv` is set, `headCommit` runs `git rev-parse HEAD` (output must be 40 or 64 lower-case hex, else the build fails "git rev-parse: HEAD is not a commit"); the sha goes into a clone of `SystemEnv` (the caller's map is not modified) and `BuildResult.CommitSha`.
  - `buildVars(env, sys)`: the owner's variables with the system ones over them. Used by `Detect` (keys and `prepare --env`) and `secretValues` (buildx secrets, Railpack plan-secret supply).
  - `buildArgs`: the `secrets-hash` covers the secret ids minus the `SystemEnv` keys.
  - Scrubbers still read `BuildEnv` only: system values are never redacted.
- `internal/api/services.go` `setServiceEnv`: after the ownership check and next to `ReservedEnvKey`, `IsSystemVarKey(key)` → 400 `reserved_variable`. `DELETE` is unchanged (lenient) so an owner can remove a Node-era row.
- `cp-ui/src/lib/errors.ts`: `reserved_variable` text ("Names starting with INFRAPILOT_ are reserved for the system variables Infra Pilot sets on every service. Choose another name.").
- `.claude/CLAUDE.md`: a "System variables" paragraph after "Build-time variables", and the `POST /services/:id/env` entry.

## Decisions (for review)

1. **Absent, not empty.** A variable that does not apply is not set:
   - managed DBs: no `INFRAPILOT_PUBLIC_DOMAIN` (no route), no `INFRAPILOT_GIT_*`;
   - `image` services (`SourceImage` set or type `image`): no `INFRAPILOT_GIT_*`;
   - `INFRAPILOT_GIT_COMMIT_SHA`: the commit the build checked out; without a build result, the requested ref only when it matches `^[0-9a-fA-F]{7,40}$` (lower-cased); a branch name or `HEAD` gives nothing;
   - `INFRAPILOT_SERVICE_NAME` and `INFRAPILOT_PRIVATE_DOMAIN`: absent only for a job with no name/slug (cannot happen after the store re-read below).
   Railway does the same for `RAILWAY_PUBLIC_DOMAIN`.
2. **Managed DBs get the system variables** (identity + private domain). Railway injects `RAILWAY_*` into database services too, and P2-6 references (`${{db.INFRAPILOT_PRIVATE_DOMAIN}}`) read a target's system variables.
3. **Public domain = host only**, from `Router.RuntimeURL` (`url.Parse(...).Hostname()`): `<serviceId>.<SERVICE_BASE_DOMAIN>`, no scheme and no `NGINX_PORT`. No new `Router` method.
4. **Commit sha resolved by the builder** (`git rev-parse HEAD` after checkout). Most deploys request the branch name (`defaultRef`), so the requested ref alone would not be a commit. It travels to the deploy phase through `BuildOutput.CommitSha` → `Job.GitCommitSha`. The extra `rev-parse` runs only when `CommitShaEnv` is set (every `BuildImage`; the builder tests that do not set it keep their exact command lists).
5. **No `workflow.GetVersion`.** The only workflow-code change is `job.GitCommitSha = out.CommitSha` in `buildStep`: data from an activity result, no new or reordered command. Old histories decode `CommitSha` as "" (`omitempty` on both new JSON fields, so a new worker's payloads for an unchanged job are byte-identical apart from `ServiceName`/`Slug` in `LoadJob`'s result). Everything else happens inside activities. `TestReplay*` passes unchanged.
6. **Pre-P2-2 histories.** A `Job` from an in-flight deploy recorded before the upgrade has no `ServiceName`/`Slug`; `Activities.systemVars` re-reads them with `Store.GetJob` (a failed read just leaves them out). Tested (`TestRunContainerSystemVarsForJobWithoutSlug`).
7. **Build cache.** System values are not secrets and are kept out of the `secrets-hash` (`Spec.SystemEnv` apart from `BuildEnv`). With them in the hash, `INFRAPILOT_DEPLOYMENT_ID` and `INFRAPILOT_GIT_COMMIT_SHA` would change it on every deploy and rerun every cached Railpack step that mounts secrets (install, build). Consequence: a cached step can see an older deployment's values (documented in CLAUDE.md; read them at run time when exactness matters). Dockerfile builds never key the cache on secret values anyway.
8. **Railpack path.** `INFRAPILOT_*` names pass `prepareDenied` and the `[A-Za-z0-9_+-]` charset, so they reach `prepare --env` and become plan secrets; buildx supplies them. A Dockerfile build gets them as BuildKit secrets (`RUN --mount=type=secret,id=INFRAPILOT_GIT_COMMIT_SHA,env=…`), like the owner's variables; `ARG` stays empty (same rule as Task 6). The detect preview gets none (no deployment); a `railpack.json` `secrets` entry naming a system variable would fail the preview but not the build (edge case, not handled).
9. **Case.** `ValidEnvKey` admits either case and Linux env names are case-sensitive, but the refusal is case-insensitive (`IsSystemVarKey` uses `EqualFold` on the prefix), like `prepareDenied`'s upper-cased compare: `infrapilot_service_id` next to the real one would only confuse. The worker drops every stored row in the namespace (any case), so a Node-era `INFRAPILOT_PUBLIC_DOMAIN` on a managed DB (where the real one is absent) cannot masquerade either. The bare `INFRAPILOT` and `MY_INFRAPILOT_X` stay ordinary names.
10. **Order of checks** in `setServiceEnv`: body/key validity (400 `invalid_env_var`) → ownership (404) → `reserved_env_var` → `reserved_variable`. Another user's service answers 404 first (tested).

## Tests (test-first)

The new tests were written before the code; their first run failed to compile (missing `SystemVars`, `PrivateDomain`, `Job.ServiceName/Slug/GitCommitSha`, `Spec.SystemEnv`, `BuildResult.CommitSha`, `IsSystemVarKey`), so the red step was a compile failure, not a behavioural one. One behavioural red came later: `TestRunContainerManagedSystemVars` failed (`INFRAPILOT_PUBLIC_DOMAIN set: "evil.example"`), which led to decision 9 (drop every Node-era row in the namespace instead of only overriding the names the worker sets).

- `internal/workflows/vars_test.go`: `TestSystemVarsRepoService` (every variable present, each `IsSystemVarKey`), `TestSystemVarsCommitSha`, `TestSystemVarsOmitsWhatDoesNotApply` (redis, image, empty slug), `TestPublicDomainOf`, `TestRunContainerSystemVarsOverrideUserRows` (Node-era `INFRAPILOT_SERVICE_ID`/`_PUBLIC_DOMAIN`/`_CUSTOM`/`infrapilot_lower` rows), `TestRunContainerSystemVarsForJobWithoutSlug`, `TestRunContainerManagedSystemVars`, `TestPreDeploySystemVars` (system values not redacted, the owner's are), `TestBuildImageSystemVars` (`SystemEnv`, `CommitShaEnv`, `BuildOutput.CommitSha`, no namespace row in `BuildEnv`).
- `internal/workflows/activities_test.go` `TestBuildImageWithRealBuilderCarriesRepoFileSettings`: its fake runner now answers `git rev-parse` (it printed nothing, which the new `headCommit` refuses); it also checks that prepare gets `INFRAPILOT_SERVICE_ID` and the resolved commit and that `BuildOutput.CommitSha` is set.
- `internal/workflows/deploy_test.go` `TestDeployCarriesBuildOutputToTheDeployPhase`: `BuildOutput.CommitSha` reaches `RunContainer`'s job as `GitCommitSha` (`CommitSha` stays the requested ref).
- `internal/worker/build/buildsecrets_test.go`: `TestBuildAndPushRailpackSystemVars` (prepare `--env` names and env, buildx secrets with the resolved sha, system over a user row, the hash equals the owner-only hash and does not change with the deployment ID), `TestBuildAndPushDockerfileSystemVars`, `TestBuildAndPushCommitShaMustBeACommit`.
- `internal/store`: `TestIsSystemVarKey`; `TestGetJobJoinsServiceAndProject` checks `ServiceName`/`Slug`.
- `internal/api/services_test.go` `TestSystemVariablePrefixIsReserved`: 400 `reserved_variable` for `INFRAPILOT_X`, `INFRAPILOT_SERVICE_ID`, `infrapilot_public_domain`, `Infrapilot_` on app and redis, nothing stored, look-alikes accepted, a Node-era row deletable, a foreign service 404.

No real-Docker test: the injection is pure env assembly, covered at the `RunSpec`/`Call.Env` level; `runtime.validateEnv` already accepts these names.

## Notes for reviewers

- Working tree: another session had uncommitted changes in `internal/api/rename_test.go`, `internal/store/services_test.go`, `cp-ui/{scripts/check-api-logic.ts,src/components/NewServiceMenu.tsx,src/components/ServiceSettingsTab.tsx,src/lib/serviceName.ts}` and the P2-1 review files. They are not in this commit; the cp-ui lint/build/check:logic runs included them.
- `gofmt -l` lists `internal/api/buildlines_test.go`, untouched by this task (pre-existing).
- P2-6 (shared-variable routes) must apply the same `IsSystemVarKey` refusal (plan text already says so).

## Fix round 1

- **STAFF-1:** `SystemVars` passes the service name through `cleanValue`: invalid UTF-8 is replaced (U+FFFD) and every control character (`unicode.IsControl`: CR, LF, TAB, NUL, DEL, C1) becomes a space, so the variable stays present and `validateEnv` accepts it. Test `TestSystemVarsServiceNameControlChars`.
- **STAFF-2:** `gitBranch(branch, ref)` follows `build.checkoutRef`: the configured branch when the ref is empty, the branch, `HEAD`, the legacy `main` default or a hex commit; any other ref is itself the branch. A name that fails `gitsrc.ValidBranch` (including a Node-era configured branch with a line break) leaves the variable absent. CLAUDE.md "System variables" documents it. Test `TestSystemVarsGitBranch`.
- **STAFF-4:** the managed-DB merge moved into `managedEnv(m, env, sys)`; `TestSystemVarsWinTheMerge` calls `appEnv` (run container and pre-deploy) and `managedEnv` directly with an owner `INFRAPILOT_SERVICE_ID` and fails if either merge order is reversed.
- **SEC-1:** inline `// gitleaks:allow` on every fake 40/41-hex sha line in `vars_test.go` (no `.gitleaksignore` entry, so a rebase does not invalidate it).
- STAFF-3 left for P2-3 as ruled.
- SEC-1 follow-up: after the commit, gitleaks over `d4d6a8a..HEAD` still reported facd064 (squashed into 4435f7b) line 25 (an inline allow in a later commit does not cover the historical commit). The `.gitleaksignore` entry for `facd064…:vars_test.go:generic-api-key:25` is added in the working tree (uncommitted, one-commit rule); with it, "no leaks found".
