# Plan 4 Part 2 gate: Staff review (2027-01-01)

Range: `aaebbf8..59ed08d` (P2-1 `17ff5ee`, P2-2 `4435f7b`, P2-3 `55d27f5`, UI polish `e673ec1`, P2-4 `02a160d`, P2-5 `7310a3d`, P2-6 `45df7f3`, P2-7 `59ed08d`; 165 files, +19,257/-1,940). Per-task records in `review/plan4/p2-task-*.md` were read, not redone. This review looks for cross-task problems. Read-only: no edits, commits or pushes. `cp_registry`, the dev stack, the dev DB and `.env` files were not touched.

## Commands run (from `control-plane-go/` unless noted)

| Check | Result |
|---|---|
| `go build ./... && go vet ./... && golangci-lint run` | `0 issues.` |
| `go test -race -count=1 -p 2 ./...` | EXIT 0, 24 packages `ok` (runtime 154.8 s, api 76.6 s, workflows 41.5 s, db 10.3 s) |
| Replay (`-run Replay -v ./internal/workflows/`) | PASS: `deploy_history.json`, `_build_info`, `_port_discovery`, `_predeploy`, `_image_service`; `detect_history.json`, `_failed` |
| `workflowcheck@v0.6.0 ./internal/workflows/...` (the CI step) | no findings, exit 0 |
| `govulncheck ./...` (perl alarm wrapper) | `No vulnerabilities found.` |
| `gosec -quiet -exclude=G204 ./...` | exit 0, but **degraded**: see GATE-STAFF-3 |
| `scripts/e2e-temporal.sh` (`E2E_PROJECT=g2stfe2e`, port 37433) | `e2e: PASS`, EXIT 0. 13 top-level PASS. The only skips are the four `TestE2ERecord*` (record mode off). No `g2stfe2e` container is left. |
| cp-ui `npm run lint` / `npm run build` / `npm run check:logic` | 0 errors, 3 `exhaustive-deps` warnings that predate Part 2 / built / `ok: 123 checks passed` |

I read `scripts/e2e-temporal.sh` before running it. It starts one container, `<project>_temporal`, from the local `temporalio/temporal:latest` image (`--pull never`), with an in-memory dev server on a loopback port. It refuses the dev project names and the ports 5432, 6379, 7233, 8123, 8233 and 80, and on exit it removes only that container, by its exact name. The teardown e2e names every Docker object with fresh ids (label `cp.e2e=teardown`). It does not touch the dev stack.

## Cross-task review

- **Package boundaries.**
  - `internal/published` imports only `store`. It is used by `api/connect.go`, `api/projectvars.go` and `workflows/{vars,refs,names}.go`, so the API binary does not link the workflow code.
  - `internal/refs` imports only the standard library. It is used by `workflows/refs.go`, `api/services.go` and `api/projectvars.go`, and `cp-ui/src/lib/references.ts` mirrors it character for character (P2-6 STAFF-3).
  - `internal/imageref` imports only `gitsrc`. It is used by `workflows/image.go` and `api/services.go`.
  - `runtime.Clients` stays inside `internal/runtime`. The only `exec.Command` outside runtime is still the worker's `git --version`. No SQL outside `store`/`db`/`logs`.
  - The three client contexts (tenant, registry, operator) are picked per call inside `Docker`. Image-service pull/run/create use the tenant context, push and `REGISTRY_HOST` pulls use the registry context, and buildx, managed-database and probe pulls use the operator context.
- **Determinism and versioning.**
  - The only workflow-shape change in Part 2 is `GetVersion("image-service")` in `deploy()`. It is called only when `job.ServiceType == image`, and that value comes from the recorded `LoadJob` result, so the call is deterministic. It has its own recorded history, which replays.
  - The other Part 2 changes stay inside activities or change only activity inputs, which replay does not compare:
    - P2-2: system variables in the activities; `BuildInput.{ServiceName,Slug}` and `BuildOutput.CommitSha` carry data only.
    - P2-3: `ReleaseAlias` in `RunContainer`.
    - P2-4: `WaitInput.ServiceType` and the ready command in `WaitHealthy`.
    - P2-6: reference resolution in `BuildImage`, `PreDeploy` and `RunContainer`.
    - P2-7 fix round: registry checks in the activities, and `-v` removal inside `RetirePrevious`/`teardownService`.
  - `workflowcheck` is clean.
- **Error codes and API shapes.** Every new API error code (`name_taken`, `name_reserved`, `reserved_variable`, `connect_not_applicable`, `image_required`, `invalid_image`, `image_host_forbidden`, `repo_url_required` as 409 on deploy, `invalid_settings` with `field`) uses the existing `{error, message?, field?}` envelope. Each has a `lib/errors.ts` entry except `connect_not_applicable`, which the UI cannot trigger (GATE-STAFF-5). `GET /services/:id` and `PATCH /services/:id` answer the list-entry shape. Log-side codes (`unknown_reference`, `unresolved_reference`, `reference_too_large`, `image_*`) are fixed sentences that carry keys only.
- **Part 2 carry-forwards in the plan:**
  - Met:
    - P2-1 SEC-2 → P2-3 (`ReleaseAlias`);
    - P2-2 STAFF-3 → P2-3 (slug carried in `BuildInput`);
    - P2-4 Task 1 SEC-1 and STAFF-2;
    - P2-5 PROD-2 (`passwordEnvKey`/`buildConnectionUrl` replaced by `/connect`);
    - P2-5 STAFF-2 (a), (b) and (c): the scrub list comes from the resolved env, `unresolved_reference` exists, and the precedence rows are in `TestResolveRefsTable`;
    - P2-6 Staff STAFF-1/3/4 and PROD-1 before the gate (re-review);
    - P2-7 `createAvailable` removed with an API test, and Task 6a SEC-5 (shape check plus resolve-and-refuse);
    - Task 12: "Coming soon" labels removed, Empty service and `GET /services/:id` added.
  - Not met: SEC-G7 (GATE-STAFF-3) and the "cite the squashed commit at the gate docs commit" items (GATE-STAFF-4).

## Findings

[GATE-STAFF-1] severity: medium
where: `internal/store/services.go` `RenameService` / `internal/api/services.go` rename handler; `internal/workflows/refs.go:330-371` (targets looked up by current `svc.Slug`); `internal/published/published.go:93-116` and `internal/api/connect.go:66-76` (host = `PrivateDomain(svc.Slug)`); `cp-ui/src/lib/serviceName.ts:99-100`
problem: P2-1 (renaming recomputes the slug) and P2-6 (references are bound by slug) together break other services silently, and P2-3 and P2-5 widen the gap. Renaming a service that others reference, say a database `db` → `main-db`:
- The running consumers keep working only until the database is redeployed. After that the container answers only on `main-db.internal`, and every consumer's already-resolved `DATABASE_URL=…@db.internal…` stops resolving.
- The consumers' next deploy fails non-retryable `unknown_reference: DATABASE_URL -> db.DATABASE_URL`.
- If the owner edits the reference to `${{main-db.DATABASE_URL}}` before the database is redeployed, the consumer deploys with host `main-db.internal`, which nothing answers yet. The Connect tab also shows `main-db.internal` right after the rename, although the running database still holds `db.internal` until its next deploy (the UI says so only in the rename notice).
- Nothing warns at rename time: no API check, no UI text, no CLAUDE.md sentence, and no backlog entry. None of the P2-5/P2-6/P2-7 reviews raised it (grep for "renam" in `p2-task-{5,6,7}*.md`).
- Railway keeps references stable across renames.
evidence: `resolveRefs` loads `scope.services[svc.Slug]` from the live rows. `published.Vars(type, svc.Slug, pw)` uses the current slug. `RenameService` changes only the row, and no code scans other services' values for `${{<oldslug>.`.
fix (gate minimum):
- (a) The rename notice and the idle Name help say that references `${{<slug>.…}}` in other services must be updated, and that consumers reach the new domain only after this service is redeployed.
- (b) CLAUDE.md "Reference variables" gets one sentence on it.
- (c) A backlog entry, owner Engineer/Product, for one of:
  - the rename answer lists the services whose values reference the old slug (the API can already compute `references` names), plus a UI confirmation;
  - binding references to the service id (rewrite `${{old.` → `${{new.` in the same transaction, as Railway does).
- The Connect tab could show "(after the next deploy)" next to a host that differs from the running container's alias. That is optional.

[GATE-STAFF-2] severity: low
where: `internal/runtime/oneshot.go` (`RunOnce`: the leftover removal and the deferred cleanup both call `d.Remove`, i.e. `docker rm -f` without `-v`); `internal/workflows/predeploy.go` failure cleanup and the startup sweep (`oneshot.go:207`)
problem: The P2-7 SEC-3 fix removes an image service's app containers with `rm -f -v` on retire and teardown. The pre-deploy container of the same image (`cp-pre-<id>`, `docker create` of the tenant image) is still removed without `-v`, so each deploy of an image service that has a pre-deploy command and a `VOLUME` in its image leaves an orphan anonymous volume. This is exactly what SEC-3 set out to stop. The backlog's "SEC-3 rest" names app containers only.
fix: in `RunOnce`, remove with `-v` (a one-shot never owns a named volume: nothing mounts `cp-vol-*` into it), and do the same in the pre-deploy failure cleanup and the `cp.oneshot` sweep. Extend `TestDockerIntegrationTenantLabelsAndVolumes` or add a `RunOnce` row. Alternatively, fold it explicitly into the backlog "P2-7 SEC-3 rest" line.

[GATE-STAFF-3] severity: low (gate evidence)
where: the local gosec (`/opt/homebrew/bin/gosec`, v2.29.0, built with go1.27.0; toolchain go1.27.1); backlog SEC-G7 ("before the Part 2 gate"), decisions.md line 801
problem: `gosec -quiet` exits 0, but the non-quiet run shows that it cannot type-check: `could not import context (… export data version 5 is greater than maximum supported version 4)` and `package imageref has type errors, skipping SSA analysis` (the same for `refs`, and for every package). The type-aware and SSA rules therefore did not run on Part 2's new code. SEC-G7 said to rebuild gosec before this gate, and that has not been done. golangci-lint does not enable gosec (`.golangci.yml`). CI installs gosec with its own toolchain and is probably fine, but the gate's local evidence is not.
fix: `go install github.com/securego/gosec/v2/cmd/gosec@v2.29.0` with go1.27.1. Then rerun without `-quiet` and check that no "could not import" lines remain, record the output, and close SEC-G7. Otherwise, record the CI run's gosec result as the gate's gosec evidence.

[GATE-STAFF-4] severity: low (records)
where: `review/plan4/p2-task-4.md:48` (cites `31758b0`), `p2-task-4-rereview.md` RR-3, `p2-task-5-staff.md:49`, `p2-task-7.md` (cites `5661bcf`, `68b602c`, `0845558`), `p2-walk-20270101-verifier.md` (HEAD `b4b4e6f`)
problem: every one of these ids is off the branch (`git branch --contains` is empty for all six). The task squashes left only `02a160d` (P2-4) and `59ed08d` (P2-7). Both "cite it at the gate docs commit" items from P2-4 RR-3 and P2-5 are still open, and the id they asked for (`31758b0`) is itself unreachable now.
fix: in the gate docs commit, rewrite each reference as "squashed into `<final sha>`" (P2-4 → `02a160d`, P2-7 rounds → `59ed08d`, the walk → the P2-3-era commit `55d27f5`, or mark the id as pre-squash).

[GATE-STAFF-5] severity: low (docs)
where: `.claude/CLAUDE.md` line 167 (System variables), lines 44-53 (Development Commands); `cp-ui/src/lib/errors.ts:102`
problem:
- (a) "`INFRAPILOT_PRIVATE_DOMAIN` (`<slug>.internal`; resolvable once P2-3 adds the alias)": P2-3 has landed, so the parenthesis is stale.
- (b) On a fresh clone, the documented first command `docker compose up -d` cannot start the registry. `infra/registry/auth/htpasswd` does not exist, the bind has `create_host_path: false`, and no step says to run `go run ./cmd/migrate registry-htpasswd` (with `REGISTRY_USER`/`REGISTRY_PASSWORD` in `.env`) first. The RR-4 warning block covers only a stack that predates auth.
- (c) `errors.ts` keeps `service_type_not_available` ("coming soon"), which the API no longer sends, and has no entry for `connect_not_applicable` (info; the UI calls `/connect` only for databases).
fix:
- (a) Drop the parenthesis.
- (b) Add a first-time setup line: set the two values, run `registry-htpasswd`, then `up -d`.
- (c) Optional cleanup.

[GATE-STAFF-6] severity: info (backlog hygiene)
where: `docs/superpowers/review/backlog.md`; `review/ui-polish-product.md:64-67`
problem: Part 2's closures are marked correctly:
- registry auth CLOSED in "P3 Task 2 SEC-2" and in the Phase 6 registry line;
- SEC-G3 closed by SEC-6;
- P2-3 RR-1/RR-2 DONE in P2-5.

The new P2-5/6/7 entries are clear and each has an owner. However, the Verifier walk's UI-2 (the Add menu is not anchored under "+ Add") and UI-4 (after a cosmetic rename the idle Name help still says "a rename changes it on the next deploy", `serviceName.ts:99`) live only in `ui-polish-product.md` and are not in the backlog. UI-3 is roughly the same as P2-7 PROD-5. P2-7's "DeleteServiceDialog not moved onto ConfirmDialog/useDialogFocus" is not tracked either.
fix: add the three items to the backlog under the UI polish list. GATE-STAFF-1 (c) goes in too.

## Part 2 gate criteria (plan "Task 7 (P2-7)") not yet met or not evidenced

1. **Live checks not yet evidenced.** The plan requires five live checks, and no review record shows them at the final HEAD:
   - an app with `DATABASE_URL=${{db.DATABASE_URL}}` reading a row from managed Postgres;
   - the same against MySQL;
   - an image service;
   - two apps where one calls the other at `http://<slug>.internal:<port>`;
   - shared variables visible in both apps.

   The only walk (`p2-walk-20270101-verifier.md`) is at `b4b4e6f`, in the P2-3 era. Per CTO ruling 2 (2027-01-01 P2-7), the image-service check on the dev stack needs the user-approved dev registry rollout. Until then the dev worker refuses image services (`image_services_unavailable`), so either the rollout is approved together with the gate's dev-stack approval, or the image check runs on a throwaway stack with auth and the dev item is recorded as pending. Owner: Verifier/Product, after user approval.
2. **gosec:** it ran degraded; SEC-G7 is open (GATE-STAFF-3).
3. **Security and Product whole-diff reviews and the CTO go/no-go:** not Staff's part; pending.

Everything else in the gate's automated list passes at `59ed08d`: `go test -race ./...`, govulncheck, the e2e with the new replay histories, and cp-ui lint/build/`check:logic`.

## Verdict

RESULT: CHANGES REQUESTED (medium: 1, low: 4, info: 1)

- GATE-STAFF-1's gate minimum (the rename warning in the UI text, the CLAUDE.md sentence and the backlog entry) is small and should land before the go/no-go.
- GATE-STAFF-3 to GATE-STAFF-5 are docs and tooling items for the gate docs commit. GATE-STAFF-2 can be fixed now (a few lines) or moved explicitly into the backlog's SEC-3 rest.
- Architecture, determinism and versioning, and the Part 2 carry-forwards are sound. The full suite, replay, workflowcheck and govulncheck are clean.
- With GATE-STAFF-1 (a)-(c) done, Staff approves the gate, subject to the live walk above.
