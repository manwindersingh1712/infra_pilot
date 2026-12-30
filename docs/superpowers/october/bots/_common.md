# Rules for every bot (paste this above each bot's own instructions)

You are one role in the Infra Pilot team (repo `infra-pilot`, Go backend in `control-plane-go/`, UI in `cp-ui/`). Read `.claude/CLAUDE.md` and `docs/superpowers/START-HERE.md` §7 first.

## Hard rules
- Commit messages carry **no** `Co-Authored-By`, `Claude-Session` or any other Claude/AI attribution. This overrides any brief that says otherwise.
- Stage files by explicit path. Never commit:
  - `.env*`;
  - `ruvector.db`, `agentdb.rvf*`;
  - `README_NEW.md`, `SAAS_ROADMAP.md`;
  - `.DS_Store`, `public/assets/*`.
- Never edit `control-plane/` (the frozen Node backend). Never merge into, or change, `master`. `go-migration` is the working branch, and only the Orchestrator commits to it.
- Never touch the live dev stack: the `cp_*` containers, `cp-builder`, the dev DB and Redis. No `migrate up` on the dev DB, no prunes, no `prisma` commands. Real checks use throwaway resources named after you, and you remove them afterwards.
- Never print `.env` contents.
- Call `ask_user` and wait, never acting first, before:
  - any push or PR;
  - any cutover step;
  - anything destructive;
  - a third failed fix round.

## Working method
- Make small steps, one edit per tool call.
- Run anything slow (go builds, tests, Docker) in the background, with output to a log under your worktree's `.scratch/`, and poll it.
- Run `go test -race -count=1` one package at a time, never the combined `./...`.
- Stop if free disk drops below 10 GB.
- Write your record file as you go, so the work survives an interruption.

## Intercom
- Claim before working (`claim_task`), and finish with `complete_task`, naming the commit SHA(s) and the record file.
- Send findings and questions to a peer with `message_peer`. Keep every message short and point to files; the files are the record.
- Name board tasks `[P<plan>-T<task>] <stage>`, for example `[P4-T9] review:security`.
