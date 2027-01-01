# Plan 4 Task 13 Step 1: Security review

Scope: commit `50cf67e` (squashed into `aaebbf8`) (convert existing services: `internal/convert`, `POST /services/{id}/convert`, `cmd/migrate convert-services`, `legacyImagePorts` in the Detect activity, store calls, UI banner). Reviewer brief: `docs/superpowers/agents/security.md`. Inputs: plan "### Task 13" with its carry-forwards (Task 2 security note, Task 11 SEC-5), the Engineer record `review/plan4/task-13.md`.

## Tools

Run from `control-plane-go/` (logs in the session scratchpad, `t13s1-*.log`):

- `govulncheck ./...` (perl alarm 240 wrapper, full path): `No vulnerabilities found.` exit 0.
- `gosec -quiet ./...`: exit 1, 5 issues, all pre-existing and none in a changed file: G101 `internal/worker/build/buildsecrets.go:23` (known false positive, a variable name), G204 x4 `internal/runtime/exec.go:95,123,166` and `internal/runtime/logstream.go:65` (the runner; argument lists, never a shell; the plan's gates run with `-exclude=G204`). The rest of the output is the known "export data version" type-check noise.
- `gitleaks detect --no-banner --log-opts="50cf67e^!"` (squashed into aaebbf8): 1 commit scanned, `no leaks found`, exit 0.
- `cd cp-ui && npm audit --omit=dev`: `found 0 vulnerabilities` (`package.json` did not change; run anyway).
- Throwaway check of the CLI `printable` function (copied into a scratch program, deleted right after): ESC/CSI (`\x1b[31m`), C1 CSI `U+009B`, RLO `U+202E`, `U+2028`, NBSP, ZWJ, BOM, tag characters and `\r` are all quoted; combining marks pass (harmless); an invalid UTF-8 byte passes raw (SEC-3).

## What was checked and holds

- **Ownership.** `convertService` decodes the body (400 does not depend on the service, so no existence oracle), then `ownedService` (404 for another user's, a deleted or a malformed id), then a malformed run id answers 404 `detect_run_not_found`. `GetServiceDetectRun` filters by `"id" = $1 AND "serviceId" = $2`, so a run of another service (also the caller's own) or another user's is 404 (`TestConvertServiceOwnership` covers both, plus deleted after ownership). Ownership itself cannot change between the check and the lock (services never move between users).
- **TOCTOU / SEC-5 carry-forward.** `convert.Run` reads the row with `GetServiceForUpdate` (`"deletedAt" IS NULL ... FOR UPDATE`) and runs the type gate only on that row; the handler has no pre-gate. `ConvertServiceType` is additionally conditional on the old type and `"deletedAt" IS NULL`. The proposal starts from the locked row's settings, so a concurrent settings PATCH (which takes the same lock) cannot be lost. The existing `PORT` is decrypted and checked with `runtime.ParsePort` inside the same transaction (but see SEC-2 for writes that do not take the lock). App, image, redis and mongodb answer 409 `convert_not_applicable` (`TestConvertServiceGates`).
- **dryRun cannot apply.** `apply = !body.DryRun`; `Run` writes only under `apply`; a dry run additionally returns `errDryRun` so `InTx` rolls back. A non-boolean `dryRun` is a decode error (400). The CLI's `--dry-run` and `--apply` are mutually exclusive and `--apply` needs exactly one of `--ids`/`--all-clean`; `--apply` refuses an unknown target before connecting.
- **Freshness.** `updatedAt > now() - maxAge` on the database clock, bound parameter; only `done` runs convert (`detect_not_done` for queued/running/failed). See SEC-1 for runs that predate a settings change.
- **Injection.** All new SQL uses bound parameters (`ListLegacyServices` has a fixed literal list). No new command line, nginx value or Dockerfile content; no user command reaches a generated file (Task 2 note holds: the proposal only copies stored settings, `svcconfig.Normalize` + `Validate` run before the write).
- **Secrets.** The PORT value is never logged or returned; decrypt errors are fixed strings without the value. The API audit line `service converted` holds ids and the old type only. The CLI never prints the repo URL (a missing one is a fixed problem text), the env vars or the key; `target:` is `db.Target` (pre-existing, no password). The detect failure hints the CLI prints are the worker's already scrubbed `DetectFailure` hints.
- **Repo notices.** Commands (`startCommand`, `preDeployCommand`) are named, never shown; `healthcheckPath` and the restart policy are shown only when `printableASCII` (no space, control or non-ASCII); integers are formatted with `%d`; origins outside the three config file names are ignored.
- **CLI terminal output.** Every tenant string (name, builder, providers, problems/hints, change texts) goes through `printable` (quotes the whole value on any non-printable rune or a tab); the start command is always `strconv.Quote`d; ids come from the database (cuid). A newline, ANSI/C1 escape or bidi override cannot forge a row or drive the operator's terminal.
- **`legacyImagePorts` pull.** Only for `serviceType = docker`. The reference is `Store.LastDeployedImage` (a `deployed` row of that same service), which the build path writes as `REGISTRY_HOST + "/" + serviceId + ":" + commitSha` (`workflows/activities.go:347`; `commitSha` passes `gitsrc.ValidRef` at the API). A tenant influences only the tag, never the registry host or repository, so the pull can reach only our registry and only this service's own image (Node-era rows carry the Node registry prefix, operator-chosen). `checkImage` refuses a leading `-`. The EXPOSE values are parsed to ints and the chosen target port passes `svcconfig.Validate`. Neither WARN logs the image name or a runner error. Pull cost is bounded by the detect activity's budget and only runs when the image is gone from the host.
- **UI.** `ConvertBanner` renders server strings as React text only (no `dangerouslySetInnerHTML`, no `href` from server data). Known change codes use the UI's own texts; a `repo_config` text is dropped if longer than 300 characters or containing a control, zero-width, bidi or line-separator character; a target port is checked as an integer 1..65535. `serviceId` is `encodeURIComponent`ed in the path.
- **Tests/denial of service.** The route is under `s.private` with the 1 MiB body cap; work is one locked row plus one run read.

## Findings

```
[SEC-1] severity: low
where: internal/api/settings.go:250 (DeleteUnfinishedDetectRuns), internal/convert/convert.go:259-283
problem: A done detect run that finished before a settings or source PATCH (repoUrl, branch,
  rootDirectory, builder, dockerfilePath, ...) still converts the service for up to an hour.
  The proposal starts from the current stored settings, but the builder=dockerfile choice, the
  targetPort from legacyImagePorts, the NODE_ENV line and the repo notices come from the old
  run, i.e. from another repo/branch/root/builder. Only the owner can do this to their own
  service and the settings are still Normalize+Validate'd, so there is no privilege or
  cross-tenant effect; the risk is an integrity one: a conversion the owner confirmed from a
  "What changes" list that describes a different source (wrong builder or target port, so the
  next deploy fails or routes to the wrong port). The CLI is not affected (it always converts
  with the run it just created).
evidence: settings.go:249 "R2-1: a preview of the old settings or source is superseded." deletes
  only status IN ('queued','running'); GetServiceDetectRun checks only id, serviceId and updatedAt.
fix (recommended): in the settings PATCH transaction delete every detect run of the service
  (a store DeleteDetectRuns(serviceID) replacing DeleteUnfinishedDetectRuns there). Both the
  PATCH and convert.Run hold the Service row lock (FOR UPDATE), so this is race free: a convert
  after the PATCH gets 404 detect_run_not_found and the UI runs detect again. Test: done run,
  PATCH settings, convert → 404 detect_run_not_found. (Alternative if the UI must keep showing
  the old card: a "supersededAt" column set by the PATCH and refused by convert.Run; more code
  for no extra safety.) Do this before Step 4 (apply) so the banner path is closed when users
  get it; it is not needed for the CLI.
```

```
[SEC-2] severity: low
where: internal/api/services.go:419-428 (setServiceEnv PORT check), internal/convert/convert.go:275
problem: The PORT check on POST /services/{id}/env reads the service type outside any lock
  (ownedService) and the upsert does not take the Service row lock. A PORT write racing a
  conversion can be validated as a legacy service (no check) and commit after the conversion
  validated the old PORT, leaving an app service with an invalid PORT. Owner-only; the worker's
  deploy-time check (activities.go:936, non-retryable invalid_port_variable) is the backstop, so
  the effect is a clear deploy failure, not a bypass.
evidence: setServiceEnv: ownedService → ReservedEnvKey/PORT check on svc.ServiceType →
  UpsertEnvVar, no InTx/GetServiceForUpdate.
fix: in setServiceEnv run the type-dependent checks and the upsert inside InTx after
  GetServiceForUpdate (the same pattern settings.go uses). Acceptable to defer to backlog with
  owner "Task 13 Step 5" given the backstop.
```

```
[SEC-3] severity: info
where: cmd/migrate/convert.go:344-351 (printable), :142 (unknown --ids row)
problem: (a) ranging over invalid UTF-8 yields U+FFFD, which unicode.IsPrint accepts, so a raw
  invalid byte (e.g. a lone 0x9B, the 8-bit CSI) would be written unquoted. Not reachable today:
  names, results and hints come from Postgres TEXT/jsonb in UTF-8 and JSON decoding replaces
  invalid bytes. (b) an unknown id given with --ids is printed raw in the SERVICE column
  (operator's own input).
fix: in printable also quote when r == utf8.RuneError (strconv.Quote escapes the byte as \x9b);
  print the --ids id through printable. Defence in depth only.
```

```
[SEC-4] severity: info
where: cmd/migrate/convert.go:197-237 (--apply)
problem: --apply runs a fresh detect and converts with that run's proposal, so what is applied
  can differ from the dry-run table the user approved in Step 3 (a push or a settings change in
  between). The apply output prints the applied proposal ("CONVERTED ...", "changes for ...").
fix: none in code; Step 4 should diff the apply output against the approved dry-run table and
  stop on a difference (runbook note).
```

## On the needs-CTO item (finished runs predating a PATCH)

Recommend the fix in SEC-1: delete all of the service's detect runs in the settings PATCH transaction. It is a two-line store/handler change plus one API test, it is race free because both sides hold the Service row lock, and it matches the existing "R2-1: a preview of the old settings or source is superseded" intent. Comparing the run's `effective` with the merged current settings is weaker (it does not cover a repoUrl/branch change, which is not in `effective`) and more code.

RESULT: FINDINGS (critical 0, high 0, medium 0, low 2, info 2)
