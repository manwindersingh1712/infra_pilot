# Plan 4 P2-2 (system variables INFRAPILOT_*): Security review

Commit: `4435f7b` (squashed; pre-squash `facd064`) (`feat(go): Plan 4 P2-2, system variables (INFRAPILOT_*)`). Engineer record: `p2-task-2.md`.

## Tools

- `govulncheck ./...`: No vulnerabilities found (exit 0).
- `gosec -quiet ./...`: 4 issues, all G204 in `internal/runtime/exec.go:95,123,166` and `internal/runtime/logstream.go:65`. These predate this commit and sit in the one package allowed to run commands. Every call passes an argv list, never a shell. Nothing new.
- `gitleaks detect --log-opts="facd064^!"`: **1 leak**, `generic-api-key` at `control-plane-go/internal/workflows/vars_test.go:25`. It is the test commit sha `0123456789abcdef…01234567`, a false positive. See SEC-1. (Pre-squash commit ids; squashed into `4435f7b`.)
- `go test -short ./internal/{workflows,worker/build,store,api}/`: ok.
- `cp-ui/package.json` did not change, so `npm audit` was not run.

## Findings

[SEC-1] severity: low (CI blocker, not a vulnerability)
where: control-plane-go/internal/workflows/vars_test.go:25
problem: gitleaks reports the fake 40-hex commit sha in `TestSystemVarsRepoService` as `generic-api-key`. CI's gitleaks job will fail on push, the same way it did for Part 1 (d4d6a8a).
evidence: `RuleID: generic-api-key  File: control-plane-go/internal/workflows/vars_test.go  Line: 25`
fix: before the push, add `facd064983dd9e729aa1b785b27248735971704c:control-plane-go/internal/workflows/vars_test.go:generic-api-key:25` to `.gitleaksignore` with a one-line comment (a test commit sha, not a credential). If the commit is amended or rebased, use the new SHA. Do not change the vector to dodge the rule.

[SEC-2] severity: low (falls under an existing backlog owner)
where: control-plane-go/internal/worker/build/builder.go:870-873 (system ids left out of `secrets-hash`); Dockerfile branch of `secretValues`
problem: deviation 7/4 (system values are not in the hash and are never scrubbed) is acceptable for the same service. No system value is a secret: service, project and deployment ids (the service id is already public as the tenant hostname), the service name, the branch, the commit sha, `<id>.<domain>` and `<slug>.internal`. On Railpack, the hash still covers the service id, so a stale value can only come from an older deployment of the *same* service. Cross-user exposure is limited to the case already open in the backlog: on the shared `cp-builder`, BuildKit does not key a `RUN --mount=type=secret` Dockerfile step on the secret's value. A second user who builds the same Dockerfile and context therefore reuses the first user's cached layer, and with it any system value that step wrote into the image. That value can be the other owner's service name or branch, owner-chosen text that may be mildly confidential, such as a customer name. The scenario needs an identical repo and a Dockerfile that bakes the value into a layer.
fix: no code change in this task. Append one sentence to the backlog item "Builder isolation (SEC-1 residual) … widened by Plan 4 Task 6 (SEC-5)": "P2-2: the system variables are BuildKit secrets too, so a reused layer can also carry another user's INFRAPILOT_* values (ids, service name, branch)." Per-owner builders close it. The CLAUDE.md note ("read them at run time when exactness matters") covers the same-service staleness.

[SEC-3] severity: info
where: control-plane-go/internal/workflows/vars.go:31,61-63
problem: when there is no build result, the fallback treats a requested ref matching `^[0-9a-fA-F]{7,40}$` as the commit. A hex-looking *branch* name (for example `deadbeef`) would then appear as `INFRAPILOT_GIT_COMMIT_SHA`. In practice this only applies to a deploy that started before the upgrade and was built by an old worker, because managed and image services get no `GIT_*` and every repo build now sets `GitCommitSha`. The value is the owner's own ref, so there is no security impact.
fix: none required. Optionally, drop the fallback and leave the variable unset when no build result exists.

[SEC-4] severity: info
where: control-plane-go/internal/workflows/activities.go:1364-1371
problem: the WARN for a Node-era `INFRAPILOT_*` row fires on every `decryptedEnv` call (detect, build, pre-deploy, run), so up to four times per deploy until the owner deletes the row. It logs only `serviceId` and the key name. The value is never decrypted, so a decrypt error cannot leak it. slog quotes or escapes the key, so a CR or LF in a Node-era key cannot forge a log line. No security issue; noted for log volume only.
fix: none.

## Questions in the brief, checked

- **(4) Is any system value sensitive? Hash and scrubbing:** none is sensitive (list in SEC-2). `SecretsHash` iterates only over `hashIDs` (`buildsecrets.go:107-121`), so `supplied` holding the system values does not pull them into the hash. A service with no owner variables now always gets a `secrets-hash`, which is HMAC(serviceId) plus nothing. That value is stable and per service, which is no weaker than before. The scrubbers still receive only `BuildEnv`, so every owner value of 8 or more bytes is still redacted, including where it overlaps a system value.
- **(5) Node-era rows dropped:** `decryptedEnv` skips any key for which `IsSystemVarKey` is true (case-insensitive prefix) *before* `Decrypt`, and logs only the key (SEC-4). This covers build, detect, pre-deploy and run, because all of them go through `decryptedEnv`. On a managed DB, a Node-era `INFRAPILOT_PUBLIC_DOMAIN` can no longer pass itself off as the real variable (the real one is absent there).
- **(2) `git rev-parse HEAD`:** it goes through `b.git`, the Runner with argv and the `gitSafe` `-c` hardening (`hooksPath=/dev/null` and the rest). It runs in the worker's own clone, after `checkoutRef` and before Detect. The output must be 40 or 64 lower-case hex characters, otherwise the build fails with a fixed message that never echoes the output. A failure goes through `gitFailure`, so the repo URL credentials are scrubbed as on every other git step. The sha is not secret and reaches only the same service's build and container.
- **(6) Case-insensitive refusal; DELETE lenient:** `setServiceEnv` runs in this order: body validity (400 `invalid_env_var`, which depends only on the body and reveals nothing), then `ownedService` (404 for another user's service), then `reserved_env_var`, then `reserved_variable`. Another user's service therefore answers 404 before any reserved-name answer (tested). Keeping DELETE lenient is correct: it still applies `ReservedEnvKey` to managed passwords, and removing a Node-era `INFRAPILOT_*` row cannot affect anything because the worker ignores such rows. P2-6 must apply the same refusal on the shared-variable routes, as the plan text already says.
- **(7) Detect preview gets none:** acceptable. It is not a security issue. A `railpack.json` `secrets` entry that names an `INFRAPILOT_*` variable fails the preview but not the build. That is a parity and product note only.
- **Overriding security-relevant env:** system keys are all `INFRAPILOT_*`, and `appEnv` and the managed merge apply them last. They cannot replace `PORT`, `NODE_ENV` or the managed `*_PASSWORD` keys, and no owner row can sit in the namespace. A managed DB keeps `merge(merge(m.Env, env), sys)`, and the empty-password guard still runs first.
- **Injection, BuildKit secret ids and `prepare --env`:** the names are fixed constants that pass `ValidEnvKey`, `prepareDenied` (`GIT_` is a *prefix* check on the whole name, so `INFRAPILOT_GIT_*` is not affected) and the `[A-Za-z0-9_+-]` charset. Values travel only in process env (`CP_BUILD_SECRET_<n>`, prepare's env) and never in argv. The service name is owner text: `cleanName` refuses control characters (including CR, LF and NUL), and runtime `validateEnv` refuses CR or LF in any value. A hypothetical Node-era name with a line break therefore fails closed (`env var "INFRAPILOT_SERVICE_NAME": value must be …`, key only) and cannot inject a line into the env file. The branch is checked by `gitsrc.ValidRef`. The public domain is `url.Hostname()` of `Router.RuntimeURL`, built from the service id and config.
- **Pre-deploy env file:** same `appEnv` and the same 0600 temp env file, deleted after create. The scrub list stays the owner's values only. Correct, because the system values are not secrets.
- **Logs:** no system value is logged by the worker. Tenant-visible build and pre-deploy output may show the values the tenant's own code prints, which is fine. The `secretKeys` warning names invalid keys only.
- **Temporal history / determinism:** system variables are computed inside activities and are never workflow inputs. New data in the history: `Job.ServiceName`, `Job.Slug` (LoadJob result), `BuildOutput.CommitSha` and `Job.GitCommitSha`, none of them secret. The only change to workflow code is assigning a field from an activity result. Temporal replay matches commands (activity type and order), not payload contents, so new fields in results or inputs do not break determinism. Old results decode `CommitSha` as `""`, and an old worker ignores the unknown JSON fields. No `GetVersion` is needed, and `TestReplay*` passes.
- **Ownership / tenant isolation:** `systemVars` falls back to `Store.GetJob(job.DeploymentID)`, which reads the job's own service only. Every value belongs to the deploying service's own project, and no route reads another service.

## Verdict

**GO WITH NOTES.** No vulnerability was found. Before pushing, SEC-1 must be resolved with a `.gitleaksignore` entry, or CI's gitleaks job will fail. SEC-2 needs one added sentence in the backlog under the existing builder-isolation owner. SEC-3 and SEC-4 are information only.

RESULT: FINDINGS (low 2, info 2)
