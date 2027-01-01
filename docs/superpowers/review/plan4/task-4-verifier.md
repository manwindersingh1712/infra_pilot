# Plan 4 Task 4 — Verifier report (`build.Detect`)

Commits: `d6aa401` (squashed into `746db18`) (fixtures + golden files), `c6e58a5` (squashed into `746db18`) (Detect, railpack.go, hints.go, tests). Branch `go-migration`. Tree clean apart from the known untracked files. Railpack `~/bin/railpack` reports `railpack version 0.46.2`.

```
RESULT: FAIL (one high finding, VER-1; everything the plan lists is present and green)
```

## Suite

All of these run from `control-plane-go/`, in the background, with logs:

| Command | Result |
|---|---|
| `go build ./...` | EXIT 0 |
| `go test -race -count=1 ./internal/worker/build/` | `ok infrapilot/internal/worker/build 2.070s` |
| `go test -race -count=1 ./cmd/worker/` | `ok infrapilot/cmd/worker 1.677s` |
| `RAILPACK_BIN=$HOME/bin/railpack go test -tags integration -race -count=1 ./internal/worker/build/ -run TestDetectReal -v` | `--- PASS: TestDetectReal (0.53s)`, all 13 subtests PASS |
| `go vet ./...` and `go vet -tags integration ./internal/worker/build/` | EXIT 0 / EXIT 0 |
| `golangci-lint run ./...` | `0 issues.` |
| `golangci-lint run --build-tags integration ./...` | `0 issues.` |
| `gosec -quiet -exclude=G204 ./...` | EXIT 0, no output |

The integration run used the real CLI and logged the following:
```
express      builder=railpack providers=[node]   versions=map[node:26.15.0] start="npm run start"
nextjs       builder=railpack providers=[node]   versions=map[node:26.15.0] start="npm run start"
vite-spa     builder=railpack providers=[node]   versions=map[caddy:2.11.9 node:26.15.0] start="caddy run --config /Caddyfile --adapter caddyfile 2>&1"
fastapi      builder=railpack providers=[python] versions=map[python:3.13.18] start="uvicorn main:app --host 0.0.0.0 --port ${PORT:-8000}"
gohttp       builder=railpack providers=[golang] versions=map[go:1.23.12] start="./out"
dockerfile   builder=dockerfile
monorepo     (root apps/api) builder=railpack providers=[node] start="npm run start"
ignores-port builder=railpack providers=[node]
mise-plugin  builder=railpack providers=[node]   (no plugin-probe entry under /tmp/railpack/mise)
no-lockfile  hints=["No lockfile found; ..."]
no-start / empty / bad-version → ErrDetectFailed with the expected hint
```

## Golden files

- I ran `railpack prepare` again on `express`, `fastapi` and `gohttp` into a scratch dir and diffed the output against the committed `railpack-{plan,info}-<x>.json`. All six files are **byte-identical**, so the output is deterministic for these fixtures.
- I grepped all 23 `testdata/*.json` for `/Users/|/private/|/var/folders|/home/|/tmp/` and found **no matches**. No golden file contains a host path.
- `dockerfile`, `empty` and `bad-version` have an info file but no plan file. That is the real CLI's behaviour (prepare writes no plan when it fails), and `copyGolden` handles the missing file.

## Real public repos (Detect through a scratch `-overlay` test, real CLI)

| Repo | Builder | Providers / versions | Start | Hints |
|---|---|---|---|---|
| render-examples/flask-hello-world | railpack | python 3.13.18 | `gunicorn --bind 0.0.0.0:${PORT:-8000} app:app` | [] |
| render-examples/go-gin-web-server | railpack | golang, go `1.14` | `./out` | [] |
| heroku/node-js-getting-started | railpack | node 22.24.0 | `node index.js` | `Procfile parsing has changed. See https://railpack.com/config/procfile#format` (unknown warn passed through) |
| render-examples/create-react-app | railpack | node 26.15.0, yarn 1.22.22, caddy | `caddy run --config /Caddyfile ...` | [] |

In each JSON result, `ignored`, `warnings` and `hints` are `[]`, never null, and the result holds no worker path.

## Checklist: plan Task 4 requirements → tests

### Interfaces and steps
| Requirement | Where | Status |
|---|---|---|
| `DetectInput`/`DetectResult` fields and JSON tags as in the plan | detect.go | OK. Extra `DetectInput.RepoURL`, used only for scrubbing. |
| `ErrInvalidRoot` wraps `gitsrc.ErrInvalid`; `ErrDetectFailed{Hints}` | detect.go | OK |
| `Builder.RailpackBin`, `PrepareTimeout` (+ `WorkRoot`), passed by `cmd/worker/main.go` | builder.go, main.go:168-170 | OK |
| Token unused, no `os.Setenv`; scrub list built (`githubToken` field) | builder.go, railpack.go `newScrubber` | OK |
| Step 0: Normalize + Validate before OpenRoot; rootDirectory → ErrInvalidRoot; other field → "(set in Settings)" | detect.go `settingsError` | OK |
| Step 1: os.Root for the repo and root dir; symlink guard in the `checkRepoTree` walk, for both builders; railpack.json Lstat | detect.go, builder.go `checkRepoTree`/`escapesRepo`, railpack.go | OK as specified, but the lexical rule can be bypassed: **VER-1** |
| Step 2: LoadRepoConfig from the root dir; ErrInvalid → ErrDetectFailed; OS error → retryable, file name only; Validate(eff.Settings) | detect.go | OK. The OS-error path has no test (**VER-2**). |
| Step 3: builder choice, regular-file Lstat for the Dockerfile | detect.go | OK |
| Step 4: argv `prepare <ctx> --hide-pretty-plan --plan-out --info-out [--env RAILPACK_BUILD_CMD=] [--env RAILPACK_START_CMD=]`; timeout; exit 1 / 75 | railpack.go | OK |
| Step 5: 4 MiB caps on info and plan; start command from plan `deploy.startCommand`; unknown fields ignored | railpack.go `readRailpackJSON` | OK |
| Step 6: four hint rules; unknown messages pass through truncated to 300 | hints.go | OK. Unknown messages pass through only at warn/error level; info and suggestion are dropped (reasonable). |
| Step 7: scrub (token, var values ≥ 8 bytes, URL userinfo, repo/work/BUILD_WORKDIR/`/tmp/railpack`, control chars); ≤ 20 hints, ≤ 300 runes, commands ≤ 4096 | railpack.go `scrubber` | OK |
| Never `--verbose`; `RAILPACK_VERBOSE` never in prepare's env | railpack.go | OK. Implemented as a refusal: prepare does not run when the worker env has the variable. That is stricter than the plan and acceptable. |

### Step 1 fixtures (golden files)
express, nextjs, vite-spa, fastapi (`fastapi[standard]`), gohttp, dockerfile, monorepo, ignores-port, no-start and empty are all present. Extras: mise-plugin (SEC-5), bad-version, no-lockfile. No `node_modules`/`.venv`.

### Step 2 unit test list
| Required case | Test |
|---|---|
| auto + Dockerfile → dockerfile | `TestDetectBuilderChoice/auto_with_Dockerfile` |
| auto + none → railpack | `TestDetectBuilderChoice/auto_without_Dockerfile` |
| dockerfile + missing → ErrDetectFailed | `TestDetectDockerfileBuilderNeedsTheFile/{missing,missing_path,a_directory,a_symlink}` |
| railpack + Dockerfile present → railpack | `TestDetectBuilderChoice/railpack_wins_over_a_Dockerfile` |
| repo railway.json DOCKERFILE overrides dashboard railpack | `TestDetectBuilderChoice/repo_railway.json_DOCKERFILE_overrides_dashboard_railpack` |
| root `apps/api` → ContextDir ends in apps/api | `TestDetectRootDirectory/apps/api` |
| `../x`, `/etc`, symlink `apps/evil -> /` → ErrInvalidRoot | `TestDetectInvalidRootDirectory/{parent,absolute,symlink_out_of_the_repo}` (+ missing, a file) |
| `.nvmrc -> /etc/hostname`, `a -> ../../x`, chain `a -> b, b -> ../..` → invalid_build_source, prepare never called | `TestDetectSymlinkGuard/{railpack,dockerfile}/{absolute_target,relative_escape,chain,...}` |
| in-repo `docs -> ./README.md` fine | `TestDetectInRepoSymlinksAreFine` |
| railpack.json present → railpackConfig + hint; symlinked → ErrDetectFailed | `TestDetectRailpackJSON` |
| express → providers [node], node version, start cmd | `TestDetectParsesRailpackOutput` |
| no-start → ErrDetectFailed with start hint | `TestDetectNoStartCommand` |
| empty → could-not-detect hint | `TestDetectNothingDetected` |
| `--env RAILPACK_START_CMD` only when set; no user var values in args (sentinel) | `TestDetectPrepareArgs` |
| info or plan > 4 MiB → error | `TestDetectOutputFileCaps/{--info-out,--plan-out}` |
| exit 1 + `success:false` info → ErrDetectFailed with the info's hints | `TestDetectExitOneReadsTheInfoFile` (+ `TestDetectExitOneWithoutInfoFile` for the stderr tail) |
| exit 75 → retryable, not ErrDetectFailed | `TestDetectExit75IsRetryable` (+ `TestDetectOtherExitCodeIsRetryable`) |
| dashboard root `a/../b` (exists) and 300 bytes → ErrInvalidRoot, OpenRoot/prepare never reached | `TestDetectValidatesRootDirectoryBeforeOpeningTheRepo` (missing repo dir proves OpenRoot is not reached) + `TestDetectInvalidRootDirectory/{dot-dot_inside_the_repo,300_bytes}` |
| dashboard root `./apps/api/` → ContextDir apps/api | `TestDetectRootDirectory/./apps/api/` |
| dashboard `startCommand: ""` → no `--env RAILPACK_START_CMD` | `TestDetectPrepareArgs/empty_start_command` |
| repo `healthcheckTimeout: 900` → hint `railway.json: deploy.healthcheckTimeout must be between 1 and 600` | `TestDetectRepoConfigErrors` |
| ignored key → `["deploy.numReplicas"]`; none → `"ignored": []`, `"warnings": []` | `TestDetectIgnoredAndWarningsJSON` |

### Carry-forwards (Task 2 / Task 3 reviews)
| Carry-forward | Test |
|---|---|
| Validate on the Merge result (Task 2 Security note) | `TestValidateEffective` (on the helper: merging valid inputs cannot produce an invalid result end to end) |
| Repo-file error ⇒ detect_failed; OS error ⇒ retryable, file name only (STAFF-2) | ErrInvalid: `TestDetectRepoConfigErrors`. OS error: **MISSING** (VER-2; behaviour verified by probe) |
| Argv test: no `--verbose`/debug flag (SEC-1) | `TestDetectPrepareArgs` |
| No `RAILPACK_VERBOSE` in prepare's env (SEC-R2-1) | `TestDetectRefusesRailpackVerbose` |
| Token sentinel echoed on stdout/stderr reaches no log, error or hint (SEC-1) | `TestDetectScrubsPrepareOutput/{success,exit1-info,exit1-stderr}`. The DetectRun row and Temporal payload do not exist until Tasks 5 and 11. |
| Step 7: log line with the work dir and a sentinel | `TestDetectScrubsPrepareOutput` |
| Caps (20 hints, 300 runes, 4096-byte commands) | `TestDetectResultCaps` |
| mise-plugin fixture: no plugin fetched or run (SEC-5) | `TestDetectReal` (fixture `mise-plugin`, plus the `misePluginEntries` before/after check) |
| Hints golden-tested per rule | `TestHintsGolden`, `TestHintRules` |
| Symlink guard also in BuildAndPush | `TestBuildAndPushRefusesEscapingSymlinks`, `TestEscapesRepo` |
| Step 3 integration: every fixture gives the expected builder and provider | `TestDetectReal` |

## Findings

### [VER-1] severity: high — the lexical symlink guard is bypassed through a second in-repo link; Railpack reads a file outside the checkout and its content reaches `DetectResult.StartCmd`

where: `internal/worker/build/builder.go` `checkRepoTree`/`escapesRepo` (CTO-7 guard).

The guard checks each link on its own and lexically: `path.Clean(path.Join(dir(link), target))` must not start with `..`. Lexical cleaning treats `s/..` as `.`, but the kernel first resolves `s` to its target and then applies `..` to that. A link that resolves *shallower* than its lexical position therefore lets another link climb out while every link looks in-repo on its own:

```
repo/a/b/c/s   -> ../../..                      (lexically "." : in repo; resolves to the repo root)
repo/Procfile  -> a/b/c/s/../outside-procfile   (lexically "a/b/c/outside-procfile" : in repo; really <repo>/../outside-procfile)
```

Probe (scratch `-overlay` test, real railpack 0.46.2, `<base>/outside-procfile` = `web: node OUTSIDE-PROCFILE-SECRET`):
```
checkRepoTree err = <nil>
Detect err=<nil> builder=railpack providers=[node] start="node OUTSIDE-PROCFILE-SECRET"
```
The same layout with `package.json` pointing outside was also read: `os.ReadFile` returned the outside JSON, and Detect succeeded with `npm run start` taken from it. Each extra directory level in `a/b/c/...` buys one more `..`, so a deep enough tree reaches any host path the worker can read. That includes another tenant's clone under `BUILD_WORKDIR`, which is exactly what CTO-7 exists to stop. The existing `TestDetectSymlinkGuard/chain` case (`a -> b`, `b -> ../..`) does not cover this, because there `b` escapes lexically on its own.

fix (verified to work on this Mac): keep the lexical check, and for every symlink also resolve it through the `os.Root` the walk already holds:
```go
if _, err := root.Stat(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
    return ErrSymlinkEscape // "path escapes from parent", ELOOP, ...
}
```
Probe output: `Procfile Stat err=statat Procfile: path escapes from parent`, `dangling Stat err=... no such file or directory` (an in-repo dangling link stays allowed), `dangling-out ... path escapes from parent`. Add the two-link layout above (and the dangling-out variant) to `TestDetectSymlinkGuard` and `TestBuildAndPushRefusesEscapingSymlinks`.

### [VER-2] severity: low — no test for the `LoadRepoConfig` OS-error path

where: `detect.go` (the `!errors.Is(err, svcconfig.ErrInvalid)` branch); plan Step 2 / Task 2 STAFF-2.

The behaviour is correct. Probe with `railway.json` mode 000:
```
err=detect: cannot read the repo config file detectFailed=false prepareCalls=0
log=level=WARN msg="detect: reading the repo config file failed" err="config file railway.json: openat railway.json: permission denied"
```
The error is retryable, its user text names no cause, and prepare does not run. Nothing pins this, though. Add this case to `TestDetectRepoConfigErrors`. Skip it when running as root, where chmod 000 does not block reads.

### Observations (no action required in this task)
- **OBS-1 (plan text):** the plan and the task-0 notes say that since v0.43.1 a bare `go 1.xx` no longer pins Go and unpinned Go defaults to 1.26. With 0.46.2 the `gohttp` fixture (`go 1.23`, no `toolchain` line) resolves `go 1.23.12` from `requestedVersion "1.23"`, `source "go.mod"`, and `go-gin-web-server` gives `go: "1.14"`. The golden file records what the CLI actually does, so this is fine. Correct the plan/task-0 wording when convenient.
- **OBS-2:** the `mise-plugin` SEC-5 check is indirect. It looks only for `plugin-probe` names under `/tmp/railpack/mise`, before and after the run, and prepare succeeds with providers `[node]`. That is adequate for "not fetched", but it would not notice a plugin cached elsewhere (`MISE_DATA_DIR` is Railpack's). Acceptable.
- **OBS-3:** `DetectResult.settings` serialises as `{"settings":{...},"origin":{...}}` (nested `settings.settings`). This is for Task 11/12 to decide; it is not a Task 4 defect.
- **OBS-4:** the Task 2 round 2 Security suggestion of `MaxConcurrentActivityExecutionSize` and a worker `mem_limit` still applies once Task 5 wires Detect into `BuildImage`.

## Clean-up
I made no repository changes apart from this file. The scratch overlay tests, the public-repo clones, the golden re-captures and the root probe are in the session scratchpad, which I removed after the run. I did not touch the dev stack: no compose, no containers.
