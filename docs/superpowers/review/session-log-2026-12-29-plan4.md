# Session 2026-12-29 (Plan 4 start)

## State at the context save (2026-12-29)
- Migration (Plans 1-3) DONE, CTO GO. `go-migration` is the GitHub DEFAULT and WORKING branch; `master` stays the Node codebase and never receives the Go work (PR #7 closed, user decision; memory `branch-layout`). No `Co-Authored-By: Claude` (or any Claude attribution) in commits or PR bodies (memory `no-claude-coauthor`).
- `docs/architecture.md` (8 Mermaid diagrams + component table) added and pushed (`76f828f`).
- **Plan 4 Part 1 (Railway-style builds with Railpack) started**, user-approved. Railpack instead of Nixpacks (Nixpacks is in maintenance mode and recommends Railpack). Pin the latest Railpack release (v0.46.2 at 2026-12-22) instead of the plan's v0.40.1.
- **Task 0 (plan refresh) IN PROGRESS** by an Engineer subagent: it re-reads the current code, updates `docs/superpowers/plans/2026-10-11-go-plan4-railway.md` (paths, migration numbers: Part 1 → `00005`, Part 2 → `00006`, worker image/compose changes, Railpack tag), writes `docs/superpowers/review/plan4/task-0.md` (exists, being written incrementally), and commits both by explicit path ("docs: Plan 4 Task 0, refresh the plan against the current code; Railpack <tag>"). If that commit is not in `git log` after a resume, the agent was lost: re-dispatch Task 0 (same brief: START-HERE §6 prompt + the plan's Task 0 text + "pin the latest Railpack tag; list design changes as needs-CTO").
- Next: review the Task 0 record; rule on its "needs CTO" items in `review/decisions.md`; then Task 1 (migration + store for service settings) with the usual Engineer → Security/Staff/Verifier (+Product for API/UI tasks) gate. Ask the user before Task 13's conversion of existing services, and before anything destructive. The final-gate backlog items "failure reasons in the UI / build output in logs" are absorbed by Plan 4 Tasks 7, 11 and 12; the SSRF check must ship with or before showing clone errors.

## User preferences added this session
- At ~80% context: save state here + START-HERE, commit, send a notification, and ask the user to run `/compact` (memory `save-context-near-limit`).
- Send a notification when a long piece of work finishes or needs a decision.

## Environment
- Dev stack runs from `control-plane-go/` (`cp_*` containers), Go API/worker via `go run` (pid files `~/cp-logs/go-{api,worker}.pid`), UI `~/cp-logs/cp-ui.pid`. Backups: `~/cp-backups/pre-cleanup-202612242226.dump`, `routes-pre-cleanup-202612242226/`, env key backup.
- Subagents stall on the 10-minute watchdog: resume with SendMessage, split big rounds into smaller agents, tell them to background long commands and write records incrementally. zsh does not split `$VAR` (use bash for arrays). `caffeinate -i` keeps the Mac awake for long runs.
- `go test -race ./...` combined runs linger ~16 min on `internal/runtime` (leaked child process, backlog OBS-1); run packages one by one if it stalls.

## Update after the context save
- Task 0 DONE: `e823d90` (plan refreshed, Railpack v0.46.2, frontend digest recorded; record `review/plan4/task-0.md` with 7 needs-CTO items CTO-1..7).
- CTO rulings on CTO-1..7 dispatched to a CTO subagent: it appends "2026-12-29 Plan 4 Task 0 rulings (CTO)" to `review/decisions.md`, replaces the [CTO-n] markers in the plan, and commits ("docs: Plan 4 CTO rulings on Task 0 (CTO-1..7)"). If that commit is missing after a resume, re-dispatch it.
- Then: Task 1 (migration `00005_railway.sql` + store for service settings) with the full review gate.
- CTO rulings DONE: `d93c998` (decisions.md "2026-12-29 Plan 4 Task 0 rulings (CTO)"; plan updated; [CTO-n] markers replaced). Key: mise baked + checksum-pinned in the worker image and symlinked into /tmp/railpack (CTO-1); allow-listed env for every exec'd command, buildx secrets by worker-chosen ids, HMAC secrets-hash (CTO-2, Task 6); async detect via outbox + `DetectRun` table in migration 00005 (CTO-3); NEW Task 6a SSRF guard before Task 7 (CTO-4); `PATCH /services/:id` rename in P2-1 (CTO-5); PreDeploy 1 attempt/15 min, 4h window kept (CTO-6); railpack.json surfaced (CTO-7); NEW Task 4 guard: refuse absolute/out-of-repo symlinks (`invalid_build_source`). Mandatory Security review on Tasks 3, 4, 6, 6a, 11.
- **Exact next step: Plan 4 Task 1** (migration `00005_railway.sql` incl. `DetectRun`, store for service settings) with the full gate. Nothing is running.
- Task 1 DONE (`9dfdc1a` + fix round `f261e5e`..`e4ec397`; record `review/plan4/task-1.md`). **Exact next step: Plan 4 Task 2** (`internal/svcconfig`: settings validation, repo config files, merge; note STAFF-4 origins rule). Dev DB still at goose 4.
- Task 2 DONE (two fix rounds; record `review/plan4/task-2.md`). **Exact next step: Plan 4 Task 3** (Railpack toolchain: `scripts/install-railpack.sh`, worker image with Railpack v0.46.2 + checksum-pinned mise per CTO-1, config default/version test). Mandatory Security review.
