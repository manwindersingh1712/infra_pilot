# Running the role process in October

This sets up the Infra Pilot team process (spec §13: Engineer, Security, Staff, Verifier, Product, CTO) in [October](https://october.dev). One orchestrator terminal holds the full context and the plan. The other roles run as personal bots, each in its own terminal and git worktree, and they hand work to each other through October's Agent Intercom and its shared task board.

Two rules:
- **The repo stays the source of truth.** Role behaviour lives in `docs/superpowers/agents/*.md`. Each bot file in `bots/` only adds the October workflow on top of its brief. Review records still go into `docs/superpowers/review/plan<N>/`.
- **October is the transport.** The task board and messages replace the orchestrator relaying every report by hand. They do not replace the files.

Not verified yet (the docs are thin; check these on the first pilot):
- Whether the Intercom tools below are exposed to Claude Code exactly under these names.
- Whether task dependencies block claiming.
- How October's diff/merge view behaves on a branch with docs-only commits.

## 1. The flow

```
                  ┌──────────────── you (ask_user approvals, final calls) ─────────────┐
                  │                                                                     │
 Orchestrator ── add_task "[T8] refine" ──► Product ── message_peer (refined spec) ──► Orchestrator
     │                                                                                  │
     │  add_task "[T8] build" (+ "[T8a] build", "[T9] build" when independent)          │
     ▼                                                                                  │
 Engineer-1 / Engineer-2 / …  (claim_task, own worktree + branch, commit, complete_task)│
     │  add_task "[T8] review:security" / "review:staff" / "review:verifier" / "review:product"
     ▼                                                                                  │
 Security  ·  Staff (senior)  ·  Verifier (SRE)  ·  Product   (claim, review, commit record, complete_task)
     │  findings → message_peer to the Engineer + the Orchestrator                      │
     ▼                                                                                  │
 Engineer fix round → reviewers' round 2 → Orchestrator (CTO bot for rulings) closes the gate,
 merges the branch, updates START-HERE / session log, asks you before any push or other gated step
```

**Task naming on the board:** `[P4-T8] <stage>`, where the stage is one of `refine`, `build`, `fix-r1`, `review:security`, `review:staff`, `review:verifier`, `review:product`, `ruling`, `close`. Each task body holds:
- the plan section;
- the branch;
- the commit range to review;
- the record file to write.

Reviews depend on `build` (or the latest `fix-rN`), and `close` depends on every review.

## 2. Bots to create

Create one bot per row in October (New → personal bot), with the agent set to **Claude Code**. Paste `bots/_common.md` followed by the bot's own file or section as its instructions.

| Bot | Instructions | Worktree / branch | How many |
|---|---|---|---|
| Orchestrator | `bots/orchestrator.md` | main checkout, `go-migration` | 1 (this is the "main terminal") |
| Product | `bots/reviewers.md` § Product | main checkout, read-only | 1 |
| Engineer-1..N | `bots/engineer.md` | `../ip-eng<N>`, branch `plan4/t<task>` | 2–3 to start (see §4) |
| Security | `bots/reviewers.md` § Security | `../ip-review` (detached, read-only) | 1 |
| Staff (senior) | `bots/reviewers.md` § Staff | `../ip-review` | 1 |
| Verifier (SRE) | `bots/reviewers.md` § Verifier | `../ip-verify` (detached) | 1 |
| CTO | `bots/reviewers.md` § CTO | main checkout, read-only | 1, used only for rulings |

Create the worktrees once, from the repo root:

```bash
git worktree add ../ip-eng1 go-migration --detach
git worktree add ../ip-eng2 go-migration --detach
git worktree add ../ip-review go-migration --detach
git worktree add ../ip-verify go-migration --detach
```

An Engineer creates its own task branch inside its worktree (`git switch -c plan4/t8 go-migration`). Reviewers run `git fetch . plan4/t8 && git checkout --detach plan4/t8` in their worktree before reviewing.

## 3. Merging

Engineers never commit to `go-migration`. When a task's gate passes, the Orchestrator rebases the task branch onto `go-migration`, merges it fast-forward and deletes the branch.

When two tasks touch the same files, the Orchestrator does not run them in parallel: it makes the second `build` task depend on the first task's `close`. The plan's task order already marks the dependencies. For example:
- Task 9 needs Task 8's `PORT`.
- Tasks 11 and 12 need the API from Task 11.

## 4. Parallel safety (learned the hard way in this repo)

- **Disk:** a `-race` compile of one package takes about 9 minutes and several GB of Go cache. With more than 3 Engineers compiling at once the disk filled and Docker Desktop hung. Start with 2 Engineers. Every bot stops if free disk drops below 10 GB.
- **Tests:** run `go test -race` one package at a time, in the background, never the combined `./...`. `internal/runtime` alone holds the run open for about 16 minutes (backlog OBS-1).
- **Real checks:** each Verifier or Engineer real run uses its own compose project and its own resource names, all removed afterwards:
  - project name `<bot>-<task>`;
  - loopback ports in its own range: eng1 41xxx, eng2 42xxx, verify 43xxx;
  - buildx builder `<bot>builder`;
  - registry port.

  Nobody touches `cp_*` containers, `cp-builder` or the dev DB/Redis.
- **Scratch files:** each bot writes logs and throwaway files only under its own worktree's `.scratch/` (gitignored), never into another bot's tree.
- **Rate limits:** many parallel bots hit the session limit faster; a cut-off bot must be resumed, not restarted.

## 5. What stays with you

Bots call `ask_user` and wait, never acting on their own, before:
- any push (branch, tag) or PR;
- any cutover step, and Plan 4 Task 13's conversion of existing services;
- anything destructive: volumes, DB restore, prunes, `migrate up` on the dev DB, history rewrites;
- a third failed fix round on the same task.

## 6. Starting the pilot

1. Install October, create the bots and worktrees above, and open the Orchestrator.
2. Tell the Orchestrator: "Run Plan 4 Task 9 through the October flow." Task 8 is running in the plain Claude Code session.
3. Compare it with the current session: how much relaying it saved, collisions, cost and rate limits. Then decide whether to move the rest of Plan 4 over.
