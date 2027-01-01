# Plan 5 gate: automatic checks (2027-01-01)

Run by the orchestrator on `go-migration` `9dff97b` (the Go code is the same at `65fc91d` except one added test, run on its own).

| Check | Result |
|---|---|
| `go test -race -p 2 ./...` | exit 0, 26 packages ok |
| `golangci-lint run` | 0 issues |
| `gosec -exclude=G204` | exit 0 |
| `govulncheck` | no vulnerabilities |
| gitleaks, `2bee114..HEAD` | no leaks |
| `scripts/e2e-temporal.sh` | PASS, 13 tests; the 4 history recorders skipped as designed |
| `scripts/smoke-worker.sh` | PASS twice on its own ports (`SMOKE_*_PORT` 35432, 36379, 37233, 38123, 38080, 39091) |
| `scripts/smoke-prod.sh` | SMOKE_OK in the Task 8 engineer's run (`b7111cb`, merged as `67cfc67`); not rerun here |

**One failed run.** `smoke-worker.sh` on the default ports, with only the metrics port changed, ended "1 of 2 deployed" after 300 s, one deployment left `deploying`. A worker of an earlier throwaway run (`p22versmoke`, pid 28839, orphaned) was alive and holds a connection to the default smoke Redis port. Most likely it polled the same Temporal port and queue and took a task. Not proven directly (its log is deleted), but both runs away from its ports passed. Lesson: when the script says a port is in use, look for an old smoke worker, or change every port, not one.

Left for the gate: the UI fixes, the whole-plan review, smoke-prod on the final commit, and the live checks with the user's GitHub App.

## Final run (2027-01-02, `62ede17`, all gate fixes in)

Race suite 26 packages ok; lint 0 issues; gosec and govulncheck clean; gitleaks `2bee114..HEAD` no leaks; `smoke-prod.sh` SMOKE_OK; `smoke-worker.sh` PASS (own ports); `e2e-temporal.sh` PASS; UI lint 0 errors, build ok, 199 logic checks. Gate review findings G-1 to G-7 and UI findings C-1 to C-3, C-5 closed; C-4 and C-6 in the backlog.

**Verdict: GO for the live checks.** Left, all with the user: migration 00008 with a backup and a restart, the dev GitHub App, the 13 live checks of `gate-review.md`, the push.
