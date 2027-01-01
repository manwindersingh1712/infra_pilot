# Plan 4 Part 2 backlog maintenance batch 1 (Engineer record, 2027-01-01)

Commit: `fix(go): Plan 4 Part 2 backlog maintenance batch` (see git log). Base 2bee114.

## Done
- **PROD-4** (`internal/workflows/refs.go`): `refTarget.published` holds a managed database's published keys; an `unknown_reference` for a missing key adds "Did you mean <KEY>?" (the one key within two edits, else the one with the same last `_` part: `DATABASE_URL` on MySQL → `MYSQL_URL`) or "It publishes A, B, …". `[error]` line only; `Error()` (the Temporal message) is unchanged. No suggestion for app/image targets: only the referenced keys of those are read (GATE-SEC-1), so there is nothing to compare against without loading more rows. Test: `TestResolveRefsSuggestsPublishedKeys`; `TestResolveRefsMessages` expectation for `db.NOPE` updated to the new sentence (intended behaviour change).
- **PROD-5 / P2-7 PROD-2** (`activities.go`, `store/deployments.go`): `exposedPortWarning` builds the EXPOSE text; when discovery routes to port p, `Store.RemoveDeploymentWarning` removes the EXPOSE warning for p (other warnings, and an EXPOSE warning for another port, stay). Tests: `TestWaitHealthyDiscoveryDropsTheExposeWarning`, `TestRemoveDeploymentWarning`. Setting Target port from a single EXPOSE at create time: not done (Product).
- **RC-STAFF-1** (`api/services.go`): an undecryptable value logs one WARN per service (serviceId, first key, never the value). Test: `TestRenameReferencedByUndecryptableAndCap`.
- **RC-SEC-1 cheap part**: `store.ScanProjectEnvValues` (replaces `ProjectEnvValues`) streams rows ordered by service, excludes the renamed service in SQL, one decrypt per row, skips a service's remaining rows once it matched, caps 5,000 rows / 8 MiB stored bytes (`referenceScanMaxRows/Bytes`); past the cap, or on a read error, `referencedBy` is omitted (`*[]string`, omitempty) and the UI shows its generic text (`renamedMessage(…, undefined)`, already handled). Behaviour change: a read error used to answer `[]`, now omits the field (more honest: `[]` claimed "nobody references it"). Open: per-user rename rate limit.
- **PP-PROD-1** (`cp-ui/src/lib/serviceActions.ts` only): the Connect hint's example is the URL variable only when listed, else the first listed variable, else the URL with "(available after a redeploy)". Checks added to `scripts/check-api-logic.ts`.

## Skipped
- **P2-7 STAFF-5** (skip the pull when the digest image is local): needs a new `Docker` interface method (`docker image inspect` in the tenant context), its runtime implementation, fakes and an integration test; not small enough for this batch. Next batch.
- **P2-6 RR-4**: the fix lives in `VariablesTab.tsx`, which the parallel UI engineer owns in this round.
- **P2-7 SEC-3 rest** (`rm -f -v` for app containers + Node-era anonymous-volume prune): joins the reconciler/prune item.
- Plan-sized, per the brief: quotas (GATE-SEC-1 rest, SEC-4), reconciler (OBS-1, P2-5 PROD-5), per-owner builder, FS-6 firewall, registry GC (OBS-2), GATE-STAFF-1 (c), RR-1 buildx DOCKER_CONFIG, PROD-3 (commit on the deployment card; UI + store).
- UI-owned items (UI-2, UI-4, PROD-2 rest, PROD-6..9, PP-PROD-2): the UI engineer's list.

## Deviations
- TDD: PROD-4 and PP-PROD-1 were run red first (wrong sentence / assertion failure). For PROD-5 and RC-SEC-1/RC-STAFF-1 the tests were written first but their red state was a compile failure (new symbols), not a run.
- Process incident: a `git stash` in `cp-ui/` (meant to compare lint on HEAD) stashed the whole working tree for a few seconds while the Go test run was in flight; it was popped at once (diff intact), and the test run was killed and rerun from scratch. Pre-existing `stash@{0}` (master, "detect port and then deploy") is untouched.

## Commands
- `go build ./... && go vet ./...`: ok.
- `go test -race -p 2 ./internal/workflows/ ./internal/store/ ./internal/api/`: ok (workflows 32.6s, store, api 47.2s).
- `golangci-lint run ./...`: 0 issues.
- `gosec -quiet -exclude=G204 ./...` (`~/go/bin/gosec`): exit 0, no findings.
- `cp-ui`: `npm run lint` 0 errors, 3 pre-existing warnings (ServiceDetailsPanel.tsx, ProjectCanvasPage.tsx; not touched); `npm run build` ok; `npm run check:logic` ok: 124 checks passed.
- `gitleaks git --log-opts="d4d6a8a..HEAD"`: 12 commits scanned, no leaks found.
- `gofmt -l internal/` also lists `api/buildlines_test.go`, `api/server.go`, `api/services_test.go`, unchanged by this batch (pre-existing).
