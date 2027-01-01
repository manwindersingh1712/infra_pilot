# Plan 4 P2-2 (system variables, INFRAPILOT_*) — Verifier report

Commit: `4435f7b` (squashed; pre-squash `facd064`) (branch go-migration; P2-1 is `17ff5ee`). Date: 2027-01-01.
Tree: clean apart from the known untracked files (and the untracked review note `p2-task-2.md`).

```
RESULT: PASS
```

## Suite (control-plane-go/)

| Check | Command | Last lines | Result |
|---|---|---|---|
| Build + vet | `go build ./... && go vet ./...` | `BUILD_VET_OK` | PASS |
| Tests | `go test -race -count=1 ./...` | all 21 packages `ok` (e.g. `ok infrapilot/internal/workflows 11.883s`, `ok infrapilot/internal/runtime 100.317s`), `EXIT=0` | PASS |
| Lint | `golangci-lint run` | `0 issues.` exit 0 | PASS |
| gosec | `gosec -quiet -exclude=G204 ./...` | no findings, exit 0 | PASS |
| govulncheck | `perl -e 'alarm 180; exec @ARGV or exit 127' "$(go env GOPATH)/bin/govulncheck" ./...` | `No vulnerabilities found.` exit 0 | PASS |
| Temporal e2e | `E2E_PROJECT=p22verife2e scripts/e2e-temporal.sh` (own container on 127.0.0.1:37233, in-memory server, testcontainers Postgres; never touches the dev stack) | 13 `TestE2E*` PASS incl. `TestE2ETeardownRealDocker`, `TestE2EKillWorkerMidDeploy`; only the 3 `TestE2ERecord*` skipped (need RECORD_* env, expected); `e2e: PASS`, container torn down, `EXIT=0` | PASS |

## Suite (cp-ui/)

| Check | Last lines | Result |
|---|---|---|
| `npm run lint` | `✖ 4 problems (0 errors, 4 warnings)` (pre-existing exhaustive-deps warnings), exit 0 | PASS |
| `npm run build` | `✓ built in 1.21s`, exit 0 (chunk-size notice only) | PASS |
| `npm run check:logic` | `ok: 99 checks passed`, exit 0 | PASS |

## Acceptance points → proving tests (run with `-v`, all PASS)

| Acceptance point | Test(s) |
|---|---|
| Every var present (all 8 for a repo service; absent-not-empty rules for managed/image) | `workflows.TestSystemVarsRepoService` (exact map of all 8), `TestSystemVarsCommitSha`, `TestSystemVarsOmitsWhatDoesNotApply`, `TestPublicDomainOf` |
| User `INFRAPILOT_X` rejected by the API (400 `reserved_variable`) | `api.TestSystemVariablePrefixIsReserved` (app + redis, `INFRAPILOT_X`, `INFRAPILOT_SERVICE_ID`, lower/mixed case, bare `Infrapilot_`; nothing stored; look-alikes accepted; delete of a Node-era row still works; foreign owner 404 first), `store.TestIsSystemVarKey` |
| Node-era row with the prefix overridden/dropped at run time | `workflows.TestRunContainerSystemVarsOverrideUserRows` (spoofed `INFRAPILOT_SERVICE_ID`/`_PUBLIC_DOMAIN` replaced, `INFRAPILOT_CUSTOM`/`infrapilot_lower` dropped, `FOO` kept), `TestRunContainerManagedSystemVars`, `TestRunContainerSystemVarsForJobWithoutSlug` (pre-P2-2 history re-reads name/slug) |
| Build gets them | `workflows.TestBuildImageSystemVars` (Spec.SystemEnv, CommitShaEnv, no Node-era row in BuildEnv), `TestBuildImageWithRealBuilderCarriesRepoFileSettings` (prepare env has `INFRAPILOT_SERVICE_ID` and the rev-parse commit), `build.TestBuildAndPushRailpackSystemVars`, `TestBuildAndPushDockerfileSystemVars` (secrets, override, not in secrets-hash, not scrubbed), `TestBuildAndPushCommitShaMustBeACommit`, `TestDeployCarriesBuildOutputToTheDeployPhase` (commit carried to RunContainer) |
| Pre-deploy gets them | `workflows.TestPreDeploySystemVars` (all vars, Node-era rows dropped, owner secret still scrubbed, system values not) |

## Feature, end to end (throwaway stack)

`PATH="$HOME/bin:$PATH" SMOKE_PROJECT=p22versmoke SMOKE_KEEP=1 scripts/smoke-worker.sh` (isolated compose project, scratch .env, own ports) → `smoke: PASS` (two managed redis deployments deployed).

`docker inspect cp-t26ba42fe8fe651bc3594 --format '{{range .Config.Env}}…' | grep -i '^INFRAPILOT_'`:
```
INFRAPILOT_DEPLOYMENT_ID=<cuid>
INFRAPILOT_PRIVATE_DOMAIN=smoke-redis.internal
INFRAPILOT_PROJECT_ID=<cuid>
INFRAPILOT_SERVICE_ID=<cuid>
INFRAPILOT_SERVICE_NAME=smoke-redis
```
(Managed DB: no PUBLIC_DOMAIN / GIT_* by design.)

Node-era spoof: inserted `EnvVar` rows `INFRAPILOT_SERVICE_ID='enc:v1:not-decryptable'` and `infrapilot_custom='garbage'` directly into the throwaway Postgres, plus a third deployment + outbox event → `status=deployed`; the new container's env had `INFRAPILOT_SERVICE_ID=<cuid>` (the real id), no `infrapilot_custom`; worker log:
```
level=WARN msg="ignoring a service variable in the reserved INFRAPILOT_ namespace" serviceId=t26eb4354364f99a4b3a6 key=infrapilot_custom
level=WARN msg="ignoring a service variable in the reserved INFRAPILOT_ namespace" serviceId=t26eb4354364f99a4b3a6 key=INFRAPILOT_SERVICE_ID
```
(The undecryptable value was not decrypted, so it did not fail the deploy, and no value was logged.)

Not covered end to end: an `app` build from a real repo (the smoke script deploys only managed redis); the build/pre-deploy paths are covered by the unit/integration tests above.

Cleanup: worker killed, all `cp.serviceId` containers, compose project, network `cp-proj-t26aefd033b9ec72792e8`, volume `cp-vol-t26eb4354364f99a4b3a6` and the temp dir removed; no `p22ver*`/`t26*` leftovers. e2e container removed by its trap. Free disk 59 GiB throughout. Dev stack, dev API/worker and `.env` files untouched.

## Notes (not failures)

- `scripts/smoke-worker.sh` needs `~/bin` on PATH for railpack (documented in CLAUDE.md); first run without it stopped at the guard.

## Failures

None.

## Verdict

PASS.
