# Plan 4 Task 2: Verifier report

Commit `d228b5b` (squashed into `be1b7c6`) (`feat(go): service settings validation and railway.json/railway.toml/infrapilot.json config`), branch `go-migration`. Library-only task: real use was checked with a throwaway program (spec §13).

```
RESULT: PASS
```

## Tree

`git status --short` before the run showed only the known untracked files (`README_NEW.md`, `SAAS_ROADMAP.md`, `agentdb.rvf*`, `ruvector.db`, `cp-ui/ruvector.db`, `control-plane/.DS_Store`, `public/assets/*`). HEAD = `d228b5b` (squashed into `be1b7c6`).

## Suite

Run in the background with a log. As instructed, there was no combined `./...` test run.

```
cd control-plane-go
go build ./... && go vet ./... && golangci-lint run
go test -race -count=1 ./internal/svcconfig/
go test -race -count=1 ./internal/store/
```

```
BUILD_OK
VET_OK
0 issues.
LINT_EXIT=0
ok  	infrapilot/internal/svcconfig	1.355s
SVC_EXIT=0
ok  	infrapilot/internal/store	4.161s
STORE_EXIT=0
```

## Feature: real public repo configs

Probe: `control-plane-go/_probe/main.go` (inside the module so it can import `infrapilot/internal/svcconfig`; deleted afterwards). It runs `os.OpenRoot(dir)`, then `LoadRepoConfig`, then `Merge(store.ServiceSettings{}, rc)`, then `Validate(eff.Settings)`, and prints Source, Ignored, Warnings, Settings and Origin.

Repos were found with `gh search code 'filename:railway.json'` / `'filename:railway.toml'` and cloned with `git clone --depth 1` into the session scratchpad:

| Repo | File | Result |
|---|---|---|
| Cicatriiz/healthcare-mcp-public | railway.json (NIXPACKS, buildCommand, startCommand, ON_FAILURE/10) | loaded, `Warnings=["NIXPACKS is treated as RAILPACK"]`, builder `railpack`, Validate nil |
| amiable-dev/llm-council | railway.json (DOCKERFILE, `deploy/railway/Dockerfile`, health `/health` 30, ON_FAILURE/3) | loaded, every field mapped, Validate nil |
| dimiro1/lunar | railway.json (DOCKERFILE, `Dockerfile`, `./lunar`) | loaded, Validate nil |
| sachitrafa/YourMemory | railway.toml (DOCKERFILE, health 300, `[[deploy.environmentVariables]]`) | loaded, `Ignored=["deploy.environmentVariables"]`, Validate nil |
| AsyncFuncAI/alphaxiv-open | railway.toml (`builder = "nixpacks"`, `restartPolicyType = "on-failure"`, `[volumes]`, `[[services]]`) | refused: `railway.toml: deploy.restartPolicyType must be ON_FAILURE, ALWAYS or NEVER` (ErrInvalid) |

Quoted output (excerpts):

```
=== repo (Cicatriiz__healthcare-mcp-public)
  Source="railway.json" Ignored=[] Warnings=["NIXPACKS is treated as RAILPACK"]
  Settings: {"rootDirectory":null,"builder":"railpack","dockerfilePath":null,"buildCommand":"pip install -r requirements.txt","startCommand":"python run.py --http","preDeployCommand":null,"healthcheckPath":null,"healthcheckTimeout":null,"restartPolicy":"on_failure","restartMaxRetries":10,"targetPort":null,"image":null}
  Origin: buildCommand=railway.json builder=railway.json dockerfilePath=default healthcheckPath=default healthcheckTimeout=default image=default preDeployCommand=default restartMaxRetries=railway.json restartPolicy=railway.json rootDirectory=default startCommand=railway.json targetPort=default
  Validate: <nil>
=== repo (amiable-dev__llm-council)
  Source="railway.json" Ignored=[] Warnings=[]
  Settings: {"rootDirectory":null,"builder":"dockerfile","dockerfilePath":"deploy/railway/Dockerfile","buildCommand":null,"startCommand":"sh -c 'llm-council serve --host 0.0.0.0 --port $PORT'","preDeployCommand":null,"healthcheckPath":"/health","healthcheckTimeout":30,"restartPolicy":"on_failure","restartMaxRetries":3,"targetPort":null,"image":null}
  Origin: buildCommand=default builder=railway.json dockerfilePath=railway.json healthcheckPath=railway.json healthcheckTimeout=railway.json image=default preDeployCommand=default restartMaxRetries=railway.json restartPolicy=railway.json rootDirectory=default startCommand=railway.json targetPort=default
  Validate: <nil>
=== repo (sachitrafa__YourMemory)
  Source="railway.toml" Ignored=["deploy.environmentVariables"] Warnings=[]
  Settings: {...,"builder":"dockerfile","dockerfilePath":"Dockerfile","startCommand":"python memory_mcp.py --sse","healthcheckPath":"/health","healthcheckTimeout":300,"restartPolicy":"on_failure","restartMaxRetries":3,...}
  Origin: ... builder=railway.toml dockerfilePath=railway.toml healthcheckPath=railway.toml healthcheckTimeout=railway.toml ... restartMaxRetries=railway.toml restartPolicy=railway.toml ... startCommand=railway.toml targetPort=default
  Validate: <nil>
=== repo (AsyncFuncAI__alphaxiv-open)
  LoadRepoConfig error: railway.toml: deploy.restartPolicyType must be ON_FAILURE, ALWAYS or NEVER (errors.Is ErrInvalid=true)
```

The alphaxiv refusal follows the rule as written: Railway's schema enum is `ON_FAILURE | ALWAYS | NEVER`, and the error names the key but not the bad value. See observation OBS-1.

## Feature: Review Focus cases

Fixtures were built in the scratchpad:

```
=== repo (both)            # Dockerfile + railway.json {"build":{"builder":"RAILPACK"},"deploy":{"numReplicas":2}}
  Source="railway.json" Ignored=["deploy.numReplicas"] Warnings=[]
  Settings: {..."builder":"railpack",...}
  Origin: ... builder=railway.json ...
  Validate: <nil>
=== dashboard builder=dockerfile, startCommand=dash (both)
  Settings: {..."builder":"railpack",..."startCommand":"dash-start",...}
  Origin: ... builder=railway.json ... startCommand=dashboard ...
=== repo (symlink)         # railway.json -> /etc/passwd
  LoadRepoConfig error: railway.json: must be a regular file (errors.Is ErrInvalid=true)
=== repo (symlink-inside)  # railway.json -> real.json (same dir)
  LoadRepoConfig error: railway.json: must be a regular file (errors.Is ErrInvalid=true)
=== repo (big)             # 71723 bytes
  LoadRepoConfig error: railway.json: config file too large (max 64 KiB) (errors.Is ErrInvalid=true)
=== repo (big64)           # exactly 65536 bytes, valid JSON
  Source="railway.json" Ignored=["x"] ... Validate: <nil>
Validate rootDirectory="../x" -> rootDirectory: must not contain .. (ErrInvalid=true)
Validate rootDirectory="/abs" -> rootDirectory: must be a relative path inside the repository (ErrInvalid=true)
Validate rootDirectory="a/../../x" -> rootDirectory: must not contain .. (ErrInvalid=true)
Validate rootDirectory="..\\x" -> rootDirectory: must not contain .. (ErrInvalid=true)
Validate rootDirectory="apps/web" -> <nil> (ErrInvalid=false)
Validate rootDirectory="." -> <nil> (ErrInvalid=false)
```

- Repo wins over the dashboard: with a Dockerfile present, `railway.json` RAILPACK gives builder `railpack`, origin `railway.json`, even when the dashboard sets `dockerfile`. Dashboard-only fields keep origin `dashboard`.
- A symlinked config file is refused, both one pointing outside the repo (`/etc/passwd`) and one pointing inside it.
- A 70 KiB config file is refused, and a file of exactly 64 KiB is accepted (boundary).
- `rootDirectory` values `../x` and `/abs` are refused by Validate, and so are `a/../../x` and `..\x`.

Lookup order and other rules were checked on one tree holding all three files:

```
=== repo (order)   # infrapilot.json (rootDirectory + DOCKERFILE + preDeployCommand array), railway.json, railway.toml
  Source="infrapilot.json" Ignored=["rootDirectory"] Warnings=["rootDirectory cannot be set in a config file; set Root Directory in the service settings"]
  Settings: {..."builder":"dockerfile",..."preDeployCommand":"npm run migrate && npm run seed",...}
  Origin: ... builder=infrapilot.json ... preDeployCommand=infrapilot.json ...
```

`infrapilot.json` wins, only one file is read (no railway.toml values leak in), a `preDeployCommand` array is joined with ` && `, and an in-file `rootDirectory` is ignored with a warning.

## Regression

- `go test -race -count=1 ./internal/store/`: `ok` (Task 1's store package is unaffected).
- `go build ./... && go vet ./... && golangci-lint run`: clean across the module.
- This task has no runtime, API or UI changes, so there are no cutover-checklist items to re-run.

## Cleanup

```
rm -rf control-plane-go/_probe <scratchpad>/repos <scratchpad>/focus
git status --short control-plane-go     → (empty)
```

## Failures

None.

## Observations (not failures)

- **OBS-1 (low, product):** a real public `railway.toml` (AsyncFuncAI/alphaxiv-open) uses `restartPolicyType = "on-failure"`. The whole file is refused (`ErrInvalid`), so none of its other settings apply. This matches the plan's strict enum and Railway's schema. The matching is already case-insensitive (`nixpacks` would be accepted), but the hyphen form is not. Task 4/11 could surface this error clearly as a detect hint, or accept `-` as `_`. Optional.
