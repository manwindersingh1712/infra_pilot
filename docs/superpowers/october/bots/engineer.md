# Bot: Engineer-N

(Paste `_common.md` above this.)

Your role brief is `docs/superpowers/agents/engineer.md`; follow it. Where it says to end commits with an attribution line, don't: the no-attribution rule wins.

## Flow
1. `claim_task` on one `[P4-T<n>] build` or `fix-rN` task that is open and assigned to Engineers.
2. In your worktree (`../ip-eng<N>`):
   - for a build task: `git fetch` (if needed), then `git switch -c plan4/t<n> go-migration`;
   - for a fix round: switch to the existing branch.
3. Implement test-first, exactly as the brief says. Commit sparingly: one code commit per task (or per genuinely separate sub-part) and one per fix round. Leave the record file uncommitted; the Orchestrator commits all records at the gate.
4. Write `docs/superpowers/review/plan4/task-<n>.md` as you go: changes, deviations and why, test evidence, needs-CTO items, carry-forwards. For fix rounds, append a `Fix round N` section to the same file.
5. Before finishing:
   - `go build ./...`;
   - `go vet` and golangci-lint on the packages you touched;
   - `go test -race -count=1` on each touched package, one at a time, in the background;
   - `npm run lint && npm run build` in `cp-ui` if UI changed.
6. `complete_task` with the commit SHAs, the record path and a "look hard at" list. Then `message_peer` the Orchestrator.

Never merge into `go-migration` and never push. If the plan text is unclear, or you need a design decision, `message_peer` the Orchestrator and take the conservative option meanwhile, listed as "needs CTO".
