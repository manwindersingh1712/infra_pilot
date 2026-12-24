# Plan 3 Task 4 (update the docs): Staff review, round 2

Range `23e52c5..3ca7f3f` (4 commits): short-skip guards in `internal/api/services_test.go` and `cmd/migrate/encrypt_test.go`; tracked `control-plane-go/infra/nginx/conf.d/routes/.gitkeep` + `.gitignore`; `.claude/CLAUDE.md` accuracy; `README.md` first run and API details.

## What I ran

- `go build ./...`: clean. `go vet ./...`: clean. `golangci-lint run`: `0 issues.`
- `go test -short -count=1 -p 2 ./...`: all 19 packages `ok` (round 1 had `internal/api` and `cmd/migrate` FAIL).
- Without `-short` (testcontainers Postgres, throwaway): `TestDeployRacingADeleteIs404`, `TestDeleteRacingADeleteIs404`, `TestRunEncryptEnvConnectErrorsAreRedacted` (5 subtests), `TestEncryptEnvReadErrorsAreRedacted` (2 subtests) all `PASS`, not skipped. The guards do not weaken the tests: `testutil.NeedDB` skips only when `pool == nil`.
- `git check-ignore`: `routes/svc-abc.conf`, `routes/.svc-abc.conf.123.tmp` and `routes/sub/x.conf` are still ignored (`.gitignore:5 infra/nginx/conf.d/routes/*`); `routes/.gitkeep` is not ignored and is the only tracked file there. nginx includes `routes/*.conf` only, and no Go code lists the directory, so `.gitkeep` is inert.

## Round-1 findings, re-checked against the code

| Finding | Status | Evidence |
|---|---|---|
| STAFF-1 failure paths | Resolved, accurate | CLAUDE.md:95-99 matches `internal/workflows/deploy.go:117-155`: `st.deployed` keeps the row and fails the run; `routeSwitched \|\| committing` → `markFailed()` only; `routeAttempted` → `RevertRoute`, `RemoveContainer` only on revert success, then `markFailed()`; default → `markFailed()` + `RemoveContainer`. "No container reconciler exists yet (backlog)" is true (only the nginx network reconcile exists; `backlog.md:64,150`). |
| STAFF-2 `-short` red | Resolved | see above |
| STAFF-3 build/retire order | Resolved, accurate | `builder.go:207` `--load`, `:213` `docker push`; `deploy.go:199-206` managed EnsureCredentials/EnsureVolume/RetirePrevious before RunContainer; `:251-260` RetirePrevious then StartLogStream; managed has no route (`if !managed` around SwitchRoute). CLAUDE.md:94 and :112. |
| STAFF-4 conventions | Resolved, accurate | `os/exec` is imported only by `internal/runtime/{exec,logstream}.go` and `cmd/worker/main.go`; SQL only in `internal/store`, `internal/db`, `internal/logs` (ClickHouse), testutil. |
| STAFF-5 / PROD-1 / PROD-8 API details | Resolved, accurate | `services.go:330-340` `parsePurgeData` (empty/absent = unset; anything but a single `true`/`false` = `invalid_purge_data`), `:357-361` `purge_choice_required`; `:226-231` `keys` only honoured with `reveal=true`; `server.go:113-152` three buckets (`authLimit` register/login, `refreshLimit` refresh/logout, `streamLimit` ticket + SSE); `auth.go:87` optional `name`, `:208-215` logout `{refreshToken}`. |
| STAFF-6 nginx recreate | Resolved, accurate | CLAUDE.md:228; `docker-compose.prod.yml:203-207` `depends_on.nginx.restart: true`. |
| STAFF-7 / PROD-7 UI auth | Resolved, one nuance (STAFF-R2-2) | `api.ts:8-9`, `:148-154`. |
| STAFF-8 merged env section | Resolved; nothing lost | Every item of the deleted "Go API environment" block is now in CLAUDE.md:139-142 (placeholder/32-byte, `CORS_ORIGIN` fallback, `*` refused, localhost note, `API_METRICS_ADDR`, "leave empty" TRUSTED_PROXIES, Redis/ClickHouse at startup, `envKeyFingerprint`). One wording carried over is inexact (STAFF-R2-1). |
| STAFF-9 ports | Resolved, accurate | Dev compose list = the 8 compose ports; host processes split out; metrics defaults `config.go:169-170`. |
| STAFF-10 README worker line | Resolved | README:24. |
| STAFF-11 routes dir | Resolved | `.gitkeep` tracked, ignore rules verified above. |
| PROD-2 repo root | Resolved | README:79. |
| PROD-3 first run | Resolved, accurate | "New Project" `ProjectsPage.tsx:174`; auto-open on empty canvas `ProjectCanvasPage.tsx:102-105`; add button `Panel position="top-right"` `:625-627`; repo URL + branch (default `main`) and MongoDB/Redis in `CreateServiceModal.tsx`; "Deploy Latest" `ServiceDetailsPanel.tsx:912`; Logs tab `:841`; runtime URL link in the Deployments tab `DeploymentStageTracker.tsx:169-188` (`http://<id>.<SERVICE_BASE_DOMAIN>`, `runtime/nginx.go:165`). |

## New findings

```
[STAFF-R2-1] severity: low
where: .claude/CLAUDE.md:139
problem: "The API also needs `JWT_SECRET` (a known placeholder is refused; outside development it must be at least 32 bytes)" reads as if the placeholder is refused in every mode. Both checks run only outside development; in development `dev-secret-change-me` is accepted. Wording carried over from the deleted "Go API environment" block, now in the single source of truth.
evidence: internal/config/config.go:258-264 `if !c.IsDevelopment() { if slices.Contains(placeholderSecrets, ...) ... if len(c.JWTSecret) < 32 ...`
fix: "The API also needs `JWT_SECRET` (outside development a known placeholder is refused and it must be at least 32 bytes)."
```

```
[STAFF-R2-2] severity: low
where: .claude/CLAUDE.md:222
problem: Two small inexactnesses. (a) The cross-tab lock is Web Locks `cp-refresh` (`navigator.locks.request("cp-refresh", ...)`); `cp_refresh_lock` is only the localStorage fallback where Web Locks are missing. (b) "expires the session if that fails": only a definitive refusal expires it; a 429, 5xx, timeout or network error keeps the session and surfaces 503 `refresh_unavailable`. A developer debugging a forced logout needs (b).
evidence: cp-ui/src/lib/api.ts:66-81 (Web Locks first), refresh.ts:93 (`cp_refresh_lock` fallback key); api.ts:150-152 `if (outcome === "expired") expireSession(); // A 429, 5xx or network error while refreshing keeps the session.`
fix: "... refreshes once on a 401 (`src/lib/refresh.ts`; cross-tab Web Lock `cp-refresh`, localStorage `cp_refresh_lock` fallback). Only a rejected refresh signs the user out; a 429/5xx/network error keeps the session."
```

```
[STAFF-R2-3] severity: low (pre-existing order, surfaced by the new first-run flow)
where: README.md:111-114 vs :151-163
problem: "Run database migrations" (and the API/worker start) come before the "Environment Variables" block that creates `control-plane-go/.env`. Following the README top to bottom, which the new "each block starts from the repository root" + "First run" now invite, `go run ./cmd/migrate up` fails with "DATABASE_URL is required".
evidence: cmd/migrate/main.go:67-69 `dbURL := os.Getenv("DATABASE_URL") ... errors.New("DATABASE_URL is required")`; README section order Setup → infra → migrate → start → First run → Environment Variables.
fix: Move "Environment Variables" right after Setup (or add "Create `control-plane-go/.env` first (see Environment Variables below)" at the top of "Run database migrations").
```

Nits (no action needed): `deleteAfterOwnershipCheck` now runs `NeedDB`, which truncates every table, and `newHarnessWith` truncates again right after; harmless (nothing is seeded between them), only a redundant TRUNCATE. README:79 "each command block starts from the repository root" also covers the Setup block that starts with `git clone`.

## Verdict

Every round-1 finding (STAFF-1..11, PROD-1..3, 7, 8) is resolved, and each new statement checked against the code is accurate. The test guards are correct and keep the tests running without `-short`. The `.gitignore` still ignores route files and temp files. Three new lows are one-line doc fixes that can be folded into the Task 5 gate or the backlog; none blocks.

RESULT: APPROVE (0 critical, 0 high, 0 medium, 3 low)
