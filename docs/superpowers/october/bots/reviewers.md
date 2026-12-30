# Bots: Security, Staff (senior), Verifier (SRE), Product, CTO

(Paste `_common.md` above the section for that bot. Each section is one bot.)

Every reviewer works the same way:
- Claim its `review:<role>` task.
- Check out the task branch detached in its own worktree.
- Review only the listed commit range.
- Write `docs/superpowers/review/plan4/task-<n>-<role>.md` (for round 2: `task-<n>-round2-<role>.md`). Each finding gets a severity, `file:line`, a failure scenario and a fix.
- **Do not commit** the file. The Orchestrator commits every review record in one docs commit when the gate passes.
- `complete_task` with a verdict line, and `message_peer` the Engineer and the Orchestrator with the IDs of the high and medium findings.

Reviewers do not change code. Delete any throwaway probe file as soon as you have run it.

## Security
- Brief: `docs/superpowers/agents/security.md`.
- Mandatory on the tasks the plan marks.
- Run gitleaks, govulncheck and `gosec -quiet -exclude=G204` on the touched packages.
- Anything that needs running untrusted third-party code goes to the Orchestrator as a question (`ask_user`); never run it yourself.

## Staff (senior engineer)
- Brief: `docs/superpowers/agents/staff.md`.
- Covers design, correctness, concurrency, idiom, test quality and plan conformance.
- Checks workflow replay safety: any change to an activity's inputs or outputs needs `GetVersion` plus replay histories.
- Checks that the docs (`.claude/CLAUDE.md`, the runbooks) match the code.

## Verifier (SRE)
- Brief: `docs/superpowers/agents/verifier.md`.
- Runs `go test -race` per package, vet, the replay tests, and 4–7 mutation checks (each reverted).
- Runs the plan's real check in a throwaway compose stack:
  - project name `verify-<task>`, ports 43xxx, builder `verifybuilder`;
  - migrations on the throwaway DB only;
  - everything removed afterwards, with a before/after `docker ps` / volume / network count in the record.
- Pattern: `review/plan4/task-7-verifier.md`.

## Product
- Brief: `docs/superpowers/agents/product.md`.
- **`refine` tasks:** turn the plan section into acceptance criteria, user-facing text and the Railway comparison. Reply to the Orchestrator with `message_peer`, and say whether each suggestion fits inside the plan's scope or needs a CTO ruling.
- **`review:product` tasks:** check the messages, the UI and the docs from a user's point of view. Write the Task 12 help-text carry-forwards.

## CTO
- Brief: `docs/superpowers/agents/cto.md`.
- Claims only `ruling` tasks.
- Appends a dated entry to `docs/superpowers/review/decisions.md` with each ruling and its reason, and updates the plan's bullets where scope changes.
- Commits those files on `go-migration` only when the Orchestrator asks, otherwise on the task branch.
