# Plan 4 Task 2: Staff review

Commit: `d228b5b` (squashed into `be1b7c6`) feat(go): service settings validation and railway.json/railway.toml/infrapilot.json config
Reviewer: Staff engineer (`agents/staff.md`)
Scope: `control-plane-go/internal/svcconfig/{settings,repoconfig,merge}.go` + tests, `go.mod` (`github.com/BurntSushi/toml v1.6.0`). Read against plan Task 2, consumers in Tasks 4, 5, 10, 11, 12, 13, Review Focus 2/3, Task 1 `store.ServiceSettings`, and the CTO-7 ruling.

## Checks run (from `control-plane-go/`, background with a log)

- `go build ./... && go vet ./... && golangci-lint run && go test -race -count=1 ./internal/svcconfig/`: build/vet clean, `0 issues.`, `ok infrapilot/internal/svcconfig 1.221s`, exit 0.
- `govulncheck ./internal/svcconfig/` (perl alarm wrapper): `No vulnerabilities found.`, exit 0.

## What matches

- Interfaces are as the plan says: `Validate`, `ErrInvalid`, `RepoConfig` (+ `Source`), `LoadRepoConfig(*os.Root)`, `Effective{Settings, Origin}`, `Merge`. The package is pure: no DB, Docker or network.
- Railway field names checked against docs.railway.com/reference/config-as-code: `build.builder` (`RAILPACK`, `DOCKERFILE`; `NIXPACKS` is legacy), `build.buildCommand`, `build.dockerfilePath`, `deploy.startCommand`, `deploy.preDeployCommand` (an array in Railway's docs, e.g. `["npm run db:migrate"]`; a string is also accepted here), `deploy.healthcheckPath`, `deploy.healthcheckTimeout` (seconds), `deploy.restartPolicyType` (`ON_FAILURE`/`ALWAYS`/`NEVER`), `deploy.restartPolicyMaxRetries`. They all match. Railway-only keys (`watchPatterns`, `railpackVersion`, `numReplicas`, `multiRegionConfig`, `cronSchedule`, `overlapSeconds`, `drainingSeconds`, `environments`) go to `Ignored`, which is right.
- File handling follows the plan. The lookup order is respected and only the first file is read. It does `Lstat` and then refuses anything that is not a regular file, including a symlink that stays inside the root. It runs `f.Stat` again after opening, reads through `LimitReader(64 KiB + 1)`, and accepts a file of exactly 64 KiB. Trailing data after the JSON object is refused. Errors name the file and the key, never the content (tested with sentinels). I/O errors are not wrapped in `ErrInvalid`, so a consumer can still retry them.
- Merge origins follow Task 1 STAFF-4: for the NOT NULL fields, nil or the column default gives `"default"`, any other dashboard value gives `"dashboard"`, and a repo value gives the file name even when it equals the default. All of this is tested. `TestMergeOriginForEveryField` makes sure a future settings field cannot be left without an origin. Merge does not alias its inputs (tested).
- Engineer interpretations, all accepted:
  - `rootDirectory` in a file goes to `Ignored` plus a warning, at any level. It never takes effect, which is what Review Focus 2 needs, and it is friendlier than failing the build.
  - `RepoConfig` has 9 fields. `rootDirectory`, `targetPort` and `image` cannot be set in Railway's file format either.
  - Enums are matched case-insensitively. This is lenient and does no harm.
  - `null`, `""` and `[]` mean "not set". This matches Railway's "can be set to null".
  - `healthcheckPath` must be printable ASCII without spaces. This is stricter than the plan, and correct, because the path goes into an HTTP request line.
  - A `..` element is refused even when the path cleans to somewhere inside the root (`a/../b`). This is stricter than "filepath.Clean, no `..`", and simpler to reason about.
- Tests cover every Step 1 case in the plan, plus several failure paths: a directory named `railway.json`, an in-root symlink, a non-object root or section, a non-string array element, a huge number, wrong types, bounded ignored keys, and a sentinel check that no value is echoed.

## Findings

[STAFF-1] severity: medium
where: control-plane-go/internal/svcconfig/settings.go:139-153 (`command`), merge.go:73-85 (`pick`); consumers: Task 4 step 4, Task 10, Task 11 PATCH
problem: An empty dashboard command is treated as "set", but an empty command from the repo file is treated as "not set". `Validate` accepts `buildCommand`/`startCommand`/`preDeployCommand` = `""`, and `Merge` treats any non-nil dashboard pointer as set, with origin `"dashboard"` and value `""`. `LoadRepoConfig` turns `""` into nil (repoconfig.go:280). A Settings form that clears a text box naturally sends `""`, not null. The effective value then reaches consumers that act "when set":
- Task 4 would pass `--env RAILPACK_START_CMD=` (an empty start command overrides Railpack's detected one, so detect fails or the app has no start command).
- Task 10 would run `sh -c ""` as a pre-deploy container.
- The UI would label the field "dashboard" although nothing is set.

The same applies to `rootDirectory` `""`/`"."` and to uncleaned forms like `./apps/api/` or `apps//api`: they are stored and shown as typed. The plan says "filepath.Clean".
evidence: `Validate(store.ServiceSettings{StartCommand: sp("")}) == nil` (no "empty" case in `TestValidateBad`; `"root empty"` is in `TestValidateGood`). `Merge(ServiceSettings{StartCommand: sp("")}, RepoConfig{})` gives `Settings.StartCommand = &""` and `Origin["startCommand"] = "dashboard"`.
fix: Add `svcconfig.Normalize(s store.ServiceSettings) store.ServiceSettings` to this package (small and pure). It should:
- turn `""` into nil for the three commands;
- turn `""` and `"."` into nil for `rootDirectory`;
- `path.Clean` `rootDirectory` and `dockerfilePath` after the `..` check, so `./a/` is stored as `a`;
- optionally turn `RestartPolicy` `""` into the default.

Test it. Then record a carry-forward: Task 11's PATCH runs `Normalize` before `Validate` and `UpdateServiceSettings`, and Task 4 normalises `Dashboard` before `Merge`, so Node-era rows and direct store writes are covered too. The alternative, treating `""` as unset inside `Merge`, fixes the effective value but still stores and returns `""` from the API.

[STAFF-2] severity: medium
where: control-plane-go/internal/svcconfig/settings.go:37-51 (`FieldError`, `Validate`); repoconfig.go:39-41 ("not validated: Merge, then Validate"); consumer: Task 4 step 2, Task 12 detect card
problem: Repo-file values are only checked by `Validate` on the merged settings, and the error then names the dashboard field (`healthcheckTimeout: must be between 1 and 600`) with no hint that the value came from `railway.json` and cannot be fixed in Settings. Railway's own example is `healthcheckTimeout: 300`. A repo with a value over our 600 cap, `dockerfilePath: "../x"`, or `healthcheckPath: "health"` therefore fails with a message that points the user at the wrong place. Every consumer would have to rebuild the file and key from `Effective.Origin` and a Railway key table that only lives in `fromMap`. A second problem follows: Task 4 needs to tell the dashboard `rootDirectory` error (non-retryable `invalid_root_directory`) apart from repo-value errors (`detect_failed`). That works today only because `rootDirectory` cannot come from a file.
evidence: `fromMap` never validates. `Merge(store.ServiceSettings{}, RepoConfig{HealthcheckTimeout: ip(900), Source: "railway.json"})` passed to `Validate` gives `healthcheckTimeout: must be between 1 and 600`, without the file name. No test covers an invalid repo value going through Merge and Validate.
fix: Validate repo values where the file and key are known. Do it at the end of `fromMap`: map the 9 fields into a `store.ServiceSettings`, call `Validate`, and on a `*FieldError` return `fileErr(file, "%s %s", railwayKey[fe.Field], fe.Reason)`. The result is, for example, `railway.json: deploy.healthcheckTimeout must be between 1 and 600`, still wrapping `ErrInvalid` and naming no value. Note that `dockerfilePath` checks only the lexical rule here, and Task 4 checks the file itself. With that in place, a `*FieldError` from `Validate(effective)` always means a dashboard value, and a `*fileError` always means the repo, so Task 4's mapping is one `errors.As` each. Add a test for each kind of out-of-range repo value. Also document that rule on `FieldError`.

[STAFF-3] severity: low
where: control-plane-go/internal/svcconfig/settings.go:52-56; consumer: Task 4 step 1 (Review Focus 2)
problem: The order of checks in Task 4 decides which error code a bad root directory gets. The plan's Task 4 resolves `rootDirectory` with `root.OpenRoot` (step 1) before `Validate` (step 2). `OpenRoot` accepts `a/../b`, and a 300-byte or control-character name that exists in the repo, all of which `Validate` refuses. If Task 4 validates after `OpenRoot`, those come back as a generic `Validate` failure, not `ErrInvalidRoot` / `invalid_root_directory`.
evidence: plan line 267 (step 1 OpenRoot) and line 270 (step 2 Merge+Validate). `relPath` refuses `a/../b` (`TestValidateBad` "root dotdot that cleans inside").
fix: This is a carry-forward to Task 4: call `Validate(dashboard)` first, and map `errors.As(err, &fe) && fe.Field == "rootDirectory"` to `ErrInvalidRoot`, then `OpenRoot`. Optionally export `const FieldRootDirectory = "rootDirectory"` (or `IsRootDirectoryError(err) bool`) so Tasks 4 and 11 don't repeat a string literal.

[STAFF-4] severity: low
where: control-plane-go/internal/svcconfig/repoconfig.go:55-59, merge.go:14-17; consumers: Task 4 `DetectResult`, Task 11 detect GET, Task 12 Settings tab
problem: `RepoConfig.Ignored` and `Warnings` don't reach any output. `Effective` does not carry them, and Task 4's `DetectResult` has no `ignored` or `warnings` field. But Task 12 requires that "Ignored keys are listed", and the NIXPACKS and rootDirectory warnings need to reach the user. Also, `RepoConfig` has JSON tags but its nil slices encode as `null`, which breaks the plan's "`[]` for empty lists" API rule if anyone serialises it.
evidence: `grep -n Ignored` shows no reader outside the package. In plan lines 247-261, `DetectResult` has `Hints` only.
fix: This is a carry-forward to Task 4: add `Ignored []string json:"ignored"` and `Warnings []string json:"warnings"` (always `[]`) to `DetectResult`, or append them to `Hints`, and include them in the Task 4 step 7 caps. In this package, either drop the JSON tags on `RepoConfig` or document that it is not an API type.

[STAFF-5] severity: low
where: control-plane-go/internal/svcconfig/repoconfig_test.go
problem: A few failure branches have no test that would fail if the branch broke:
- `preDeployCommand` arrays with empty elements (`["", "a"]` should give `"a"`; `[""]` should give nil) at repoconfig.go:300-306.
- Trailing data after the JSON object (`{} {}`) at repoconfig.go:147-149.
- `"deploy": null` should be skipped (repoconfig.go:172-174).
- A TOML float (`healthcheckTimeout = 120.0`) should be refused.

Also, `TestLoadRepoConfigIgnoredBounded` checks that no control characters remain, but it would still pass if the `bad\u0007key` entry were dropped instead of replaced. It should assert that `bad?key` is present.
evidence: grep finds no test with these inputs.
fix: Add the cases. The first three fit into the existing table tests.

## Notes (no action)

- `readCapped`'s comment says a swap "cannot slip a non-regular file in". That holds for non-regular files. A swap to an in-root symlink pointing at a regular file would pass, but the clone is the worker's own tree with no concurrent writer, so this is harmless.
- An unsupported builder (`HEROKU`, `PAKETO`) makes the file fail as a whole, instead of being ignored. This is the conservative choice.
- `build.railpackVersion` from a Railway file is ignored (listed in `Ignored`). Builds always use the pinned version, which is correct (Task 3).
- `Validate` returns only the first error. That's enough for Task 11's single `field`.

RESULT: CHANGES REQUESTED (0 critical, 0 high, 2 medium, 3 low)

STAFF-1 and STAFF-2 are small, pure changes in this package and are cheaper now than designing around them in Tasks 4 and 11. STAFF-3, STAFF-4 and the Task 11 half of STAFF-1 are plan carry-forwards (record them in `review/plan4/task-2.md`). STAFF-5 can go into the same fix round.
