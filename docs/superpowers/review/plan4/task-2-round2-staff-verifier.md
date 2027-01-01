# Plan 4 Task 2, fix round 1: Staff + Verifier re-check

Range: `d228b5b..3dc70dd` (squashed into be1b7c6) (7 commits), `control-plane-go/internal/svcconfig` plus the Task 2 carry-forwards in `docs/superpowers/plans/2026-10-11-go-plan4-railway.md`.
Roles: Staff engineer (`agents/staff.md`) and Verifier (`agents/verifier.md`), combined for a small fix round.
Round-1 reports: `task-2-staff.md`, `task-2-verifier.md`.

## Suite (Verifier)

HEAD was `3dc70dd` (squashed into `be1b7c6`), and `git status --short control-plane-go` was empty before the run. The commands ran in the background, with output to a log:

```
cd control-plane-go
go build ./... && go vet ./... && golangci-lint run
go test -race -count=1 ./internal/svcconfig/
```

```
BUILD_OK
VET_OK
0 issues.
LINT_EXIT=0
ok  	infrapilot/internal/svcconfig	1.265s
SVC_EXIT=0
```

## Round-1 findings re-checked (Staff)

| ID | Status | Evidence |
|---|---|---|
| STAFF-1 | fixed | Details below. |
| STAFF-2 | fixed | Details below. |
| STAFF-3 | fixed | `const FieldRootDirectory = "rootDirectory"` (settings.go:289) is used by `Validate`. `TestRootDirectoryFieldName` pins it. Plan Task 4 step 0 and Task 11 compare against the constant. |
| STAFF-4 | carried forward | `DetectResult.{Ignored, Warnings}` are always `[]` (plan Task 4). Task 11's detect GET and Task 12's card read them. The `RepoConfig` JSON tags are still in place; see STAFF-R2-3. |
| STAFF-5 | fixed | Details below. |
| OBS-1 | fixed | `enumValue` = `ToUpper` + `-`→`_` (repoconfig.go:446). It applies to both enums. `TestLoadRepoConfigHyphenEnums` covers `on-failure` (TOML) and `ON-FAILURE` (JSON) loading, and `on--failure` still being refused. The real alphaxiv-open file now loads (see the probe below). |

**STAFF-1 (Normalize).** `Normalize(*store.ServiceSettings)` is at settings.go:336.
- `""` becomes nil for builder, healthcheckPath and image.
- A command that is empty or whitespace-only becomes nil (`strings.TrimSpace`). A non-blank command keeps its exact bytes; the "commands keep their content" test checks this.
- `rootDirectory` and `dockerfilePath` go through `path.Clean`. A root of `.`, `./` or `./.` becomes nil.
- A path with a `..` element (either separator) comes back unchanged, so `Validate` still refuses it. `TestNormalizeThenValidate` covers `a/../b`, `./../x`, `/etc`, `//etc`, `./-f` and `a/./-x`.
- It never writes through a caller string. It replaces pointers, and on the `..` path it returns the same pointer without changing it. `TestNormalizeDoesNotAlias` covers this.
- `dockerfilePath` `./` is kept as `.` on purpose, so that `Validate` refuses it.

**STAFF-2 (file errors).** `normalizeAndValidate` (repoconfig.go:315) runs at the end of `fromMap`. It maps a `*FieldError` to `fileErr(file, "<railway key> <reason>")`. A `fileError` unwraps to `ErrInvalid` and is not a `*FieldError`.
- `TestLoadRepoConfigInvalidValues` has 12 cases: timeout 0 and 900, retries 101, dockerfile `..`, absolute and `-`, health path without `/` and with CRLF, a multi-line or CR start command, NUL in preDeploy, and a buildCommand of 4097 bytes. Each case asserts the exact text, `errors.Is(ErrInvalid)`, no sentinel in the error, and `!errors.As(*FieldError)`.
- The `FieldError` doc (settings.go:297-301) and the `RepoConfig` doc state the rule.
- `Normalize` also runs on repo values (`TestLoadRepoConfigNormalized`).
- `railwayKey` covers all 9 fields. The `key = fe.Field` fallback can't fire, because rootDirectory, targetPort and image are never set from a file.

**STAFF-5 (tests).** These cases are added: preDeploy `["", "a", ""]` gives `a` and `[""]` gives nil; trailing `{} {}`, `{}x` and `]` are refused while trailing whitespace is accepted; a `"deploy": null` section; a TOML `120.0` for both integer keys; and `deploy.bad?key` must be present in the ignored list.

**Exact-at-cap fixture.** The 64 KiB padding moved from `startCommand` into an ignored `padding` key. The old fixture would now fail `Validate`, because a 64 KiB command is over the 4096-byte cap. The file is still exactly `maxConfigBytes`, so `len(body) != maxConfigBytes` is still asserted. The check is the same one as before (`err == nil`). The boundary is still tested: `TestLoadRepoConfigTooLarge` covers the +1 side. This change does not weaken the test.

## Plan carry-forwards (Staff)

The carry-forwards match the code's exported API: `Normalize(s *store.ServiceSettings)` (a pointer, as the plan line 188 says), `FieldRootDirectory`, `ErrInvalid`, `*FieldError`, and the file-error text format. Each task is coherent:

- **Task 4.** Step 0 runs `Normalize(&in.Dashboard)` and then `Validate` before `OpenRoot`. A `FieldRootDirectory` error maps to `ErrInvalidRoot`, and any other `*FieldError` maps to `ErrDetectFailed "(set in Settings)"`. Step 2 maps a `LoadRepoConfig` `ErrInvalid` to `ErrDetectFailed` and treats any other error as a retryable OS error. Its `Validate(eff.Settings)` is now a backstop only: both inputs are already valid, and each field comes from one side. The Step 2 test list covers `a/../b`, the 300-byte root, `./apps/api/`, `startCommand ""`, timeout 900 and `ignored: []`.
- **Task 5.** The Dockerfile path is joined to the absolute context dir, and commands are never put into a generated Dockerfile.
- **Task 10.** The probe URL and the `sh -c` argv note are in place. STAFF-R2-1 covers a gap here.
- **Task 11.** The PATCH order is merge, then `Normalize`, then `Validate`, then write. The 400 `field` comes from `FieldRootDirectory`, and the detect GET returns `ignored` and `warnings`.
- **Task 12.** It reads `ignored` and `warnings` and sends `null` when a field is cleared.
- **Task 13.** Proposed settings go through `Normalize` and `Validate`.
- The self-review names list includes the new names.

## Open questions (answered)

1. **Does counting dots inside strings cause false positives?** It can, and that is acceptable. It takes more than 512 `.` (or more than 512 `{`+`[`) in one `railway.toml` to trip it. The largest real file in the probe set has well under 20 of each. A dotted name or URL costs one or two dots, so a legitimate file would need hundreds of commands or URLs, and the 4096-byte cap per command bounds that further. JSON files are not counted. One cost: `config file too complex` does not tell the user what to reduce. Optional: append ` (too many '.', '[' or '{')`. This is not a finding.
2. **What to do about the `RepoConfig` JSON tags?** Nothing serialises `RepoConfig` today. Task 4 copies `Ignored` and `Warnings` into `DetectResult` as `[]`. The tags are dead weight, and they would encode `null` lists if anyone did use them (the probe printed `Ignored=null` for repos without ignored keys). Drop them, or add a one-line "not an API type" comment. See STAFF-R2-3.

## Feature: real-repo probe (Verifier)

The throwaway `control-plane-go/_probe/main.go` runs `os.OpenRoot`, then `LoadRepoConfig`, then `Normalize(dashboard)`, then `Merge`, then `Validate`. The repos were shallow clones in the session scratchpad.

```
=== Cicatriiz_healthcare-mcp-public
  Source="railway.json" Ignored=null Warnings=["NIXPACKS is treated as RAILPACK"]
  Settings: {...,"builder":"railpack",...,"buildCommand":"pip install -r requirements.txt","startCommand":"python run.py --http",...,"restartPolicy":"on_failure","restartMaxRetries":10,...}
  Validate: <nil>
=== amiable-dev_llm-council
  Source="railway.json" ... "dockerfilePath":"deploy/railway/Dockerfile",...,"healthcheckPath":"/health","healthcheckTimeout":30,"restartPolicy":"on_failure","restartMaxRetries":3
  Validate: <nil>
=== dimiro1_lunar
  Source="railway.json" ... "builder":"dockerfile","dockerfilePath":"Dockerfile",...,"startCommand":"./lunar"
  Validate: <nil>
=== sachitrafa_YourMemory
  Source="railway.toml" Ignored=["deploy.environmentVariables"] ... "healthcheckTimeout":300 ...
  Validate: <nil>
=== AsyncFuncAI_alphaxiv-open
  Source="railway.toml" Ignored=["services","volumes"] Warnings=["NIXPACKS is treated as RAILPACK"]
  Settings: {...,"builder":"railpack",...,"startCommand":"cd $RAILWAY_VOLUME_MOUNT_PATH",...,"restartPolicy":"on_failure","restartMaxRetries":10,...}
  Origin: ... restartPolicy=railway.toml ...
  Validate: <nil>
```

alphaxiv-open's `on-failure` now loads (in round 1 the whole file was refused). The other four repos give the same results as in round 1.

The edge cases were run in the same probe:

```
=== timeout-900
  LoadRepoConfig error: railway.json: deploy.healthcheckTimeout must be between 1 and 600 (ErrInvalid=true FieldError=false)
=== hyphen-builder          # "docker-file"
  LoadRepoConfig error: railway.json: build.builder must be DOCKERFILE, RAILPACK or NIXPACKS (ErrInvalid=true FieldError=false)
=== dashboard cleared fields + ./apps//api/   # startCommand "", buildCommand "   ", builder "", healthcheckPath ""
  Settings: {"rootDirectory":"apps/api","builder":"auto",...,"buildCommand":null,"startCommand":null,...}
  Origin: ... builder=default ... rootDirectory=dashboard startCommand=default ...
Normalize root "a/../b" -> a/../b ; Validate -> rootDirectory: must not contain ..
Normalize root "." -> <nil> ; Validate -> <nil>
Normalize root "./" -> <nil> ; Validate -> <nil>
Normalize root "apps/-x" -> apps/-x ; Validate -> rootDirectory: must not have a path element starting with -
=== predeploy-ws-elem       # ["  ","npm run migrate"]
  Settings: {...,"preDeployCommand":"   && npm run migrate",...}   Validate: <nil>
=== predeploy-ws-tail       # ["npm run migrate"," "]
  Settings: {...,"preDeployCommand":"npm run migrate &&  ",...}  Validate: <nil>
```

```
$ sh -c '   && true'; echo exit=$?
sh: -c: line 0: syntax error near unexpected token `&&'
exit=2
$ sh -c 'true &&  '; echo exit=$?
sh: -c: line 1: syntax error: unexpected end of file
exit=2
```

## Findings

[STAFF-R2-1] severity: medium (plan carry-forward; Task 2 code is not affected)
where: docs/superpowers/plans/2026-10-11-go-plan4-railway.md:300 (Task 5 `BuildOutput`), :317 (Providers), :421 (Task 10 "`preDeployCommand` reaches `RunOnce` from the job"), :134 (`GetJob` joins the service settings)
problem: Repo-file deploy values are merged only inside `Detect`, which runs in the build activity. `BuildOutput` carries `Image`, `Builder`, `Info` and `Providers`, but not the effective deploy settings. Task 10 reads `preDeployCommand`, `healthcheckPath`, `healthcheckTimeout` and the restart policy from the job (`GetJob`), and that holds only the dashboard settings. Two problems follow:
- A repo's `deploy.healthcheckPath`, `deploy.healthcheckTimeout`, `deploy.restartPolicyType`/`MaxRetries` and `deploy.preDeployCommand` never take effect, but the Settings tab and detect card label them with origin `railway.json`. Railway's own example puts these keys in the file, and Review Focus 3 promises "the repo config wins".
- The job's dashboard values never go through `Normalize`. The round-1 assumption ("Task 4 normalises Dashboard, so Node-era rows and direct store writes are covered") holds for the build phase only. `sh -c ""` exits 0, so an empty preDeploy is only a wasted container, not a failure.
evidence: The plan text quoted above. The probe shows amiable-dev/llm-council and YourMemory set `healthcheckPath`, `healthcheckTimeout` and the restart policy from `railway.json`/`railway.toml`, with those origins.
fix: Record this in the plan before Task 5 starts. `BuildOutput` (inside the same `GetVersion("build-info")` branch as `Providers`) also carries the effective deploy-phase settings: `preDeployCommand`, `healthcheckPath`, `healthcheckTimeout`, `restartPolicy`, `restartMaxRetries`, plus `startCommand` for the dockerfile builder if Task 8 uses it. The workflow overlays them on `job` the same way it does `job.Providers`. Alternative: Task 10's activities re-read and re-merge them, which keeps commands out of Temporal history. That choice belongs to the Security re-check line 421 already asks for. Either way, the job settings path runs `svcconfig.Normalize`. Add a Task 10 test: a fixture `railway.json` with `deploy.healthcheckPath: /health` and an empty dashboard, and the probe uses `/health`. Route the decision through the CTO, because it changes a workflow payload shape.

[STAFF-R2-2] severity: low
where: control-plane-go/internal/svcconfig/repoconfig.go:379 (`preDeploy`)
problem: The array join skips only `""` elements. A whitespace-only element survives and gives a dangling `&&`: `["  ","npm run migrate"]` becomes `"   && npm run migrate"`, and `["npm run migrate"," "]` becomes `"npm run migrate &&  "`. Both pass `Validate`, and both are syntax errors under `sh -c`, so the pre-deploy step fails with `predeploy_failed: exit 2` instead of running the migration. `Normalize` only catches the case where the whole joined command is blank.
evidence: The probe output and the `sh -c` runs above (exit 2).
fix: `if strings.TrimSpace(s) != "" { parts = append(parts, s) }`. Add `["  ","a"]` → `a` and `["a"," "]` → `a` to `TestLoadRepoConfigPreDeployArrayEmptyElements`.

[STAFF-R2-3] severity: low
where: control-plane-go/internal/svcconfig/repoconfig.go:56-73 (`RepoConfig` JSON tags)
problem: The second half of round-1 STAFF-4 was not done. `RepoConfig` keeps JSON tags, and its nil `Ignored`/`Warnings` would encode as `null`, which breaks the API "`[]` for empty lists" rule if anyone serialises it. Nothing serialises it today.
evidence: The probe printed `Ignored=null Warnings=null` from `json.Marshal(rc.Ignored)` for three of the five repos.
fix: Drop the tags, or add a line to the doc comment: "not an API type; Task 4 copies Ignored/Warnings into DetectResult as []".

## Notes (no action)

- Backslash paths are not cleaned (`path.Clean` is `/`-only). `.\apps` passes `Normalize` and `Validate` unchanged, and `OpenRoot` then fails it as missing, which gives `invalid_root_directory`. That is the right outcome.
- `enumValue` uses Unicode `ToUpper`, so `dockerfıle` (dotless i) matches `DOCKERFILE`. This is harmless: it maps to a canonical value.
- Tree hygiene: after the probe was removed, `git status --short control-plane-go` showed one untracked file I did not create: `?? control-plane-go/internal/svcconfig/zz_secprobe2_test.go` (5669 bytes, mtime 22:34, `package svcconfig`). It was not there when this run started (the status was empty), so it most likely belongs to a Security reviewer running at the same time. I left it in place. Whoever owns it must delete it before the next commit. My own throwaway files (`_probe/` and the scratchpad clones) are deleted.

## Cleanup

```
rm -rf control-plane-go/_probe <scratchpad>/repos
git status --short control-plane-go   → ?? control-plane-go/internal/svcconfig/zz_secprobe2_test.go   (not mine, see Notes)
```

## Verdict

Staff: `RESULT: APPROVE` for the Task 2 code (0 critical, 0 high, 0 medium in code, 2 low). STAFF-R2-1 is a medium plan carry-forward that must be recorded before Task 5 or Task 10 starts. It does not block Task 2.
Verifier: `RESULT: PASS`. Build, vet and lint are clean, svcconfig `-race` tests pass, all five real repos load and validate (alphaxiv-open now loads), and the Review Focus edge cases behave as specified.
