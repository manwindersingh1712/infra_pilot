# Plan 5 Task 0: Engineer record

Task: refresh the plan against the code at `go-migration` `802cd52`, write the dev GitHub App runbook. No code changes.

## Commits

- `0ba5b83` `docs: Plan 5 Task 0, plan refresh and GitHub App runbook` (plan + `docs/superpowers/runbook/github-app.md`). This record stays uncommitted (brief rule 11).

## Confirmations asked by Task 0

- **Batch 2 is committed** (`802cd52`): `migrations/00007_deployment_built_commit.sql` (`Deployment."builtCommitSha"`), `store.SetBuiltCommitSha` (`internal/store/deployments.go:209`, lower-cases, full 40/64 hex only), called by the `MarkBuilt` activity (`internal/workflows/activities.go:685`) from `MarkBuiltInput.BuiltCommitSha` = `BuildOutput.CommitSha` (`deploy.go:406`); `deploymentCols` returns it. Latest migration `00007`, so Plan 5's is `00008_github.sql`. Whether `00007` is applied on the dev DB was not checked (never touch the dev DB): orchestrator/user item 1.
- **Claims refuse non-queued rows and the workflow then writes nothing** (CTO-5): `DeployWorkflow` returns nil when `LoadJob` sees a non-`queued` row (`deploy.go:130`); `Claim` → `ClaimDeployment` is `WHERE "status" = from`; `ClaimDeploy` returns `ClaimLost` for any status but `queued`/`deploying` and for a deleted service; a lost claim returns `(st, nil)` from `deploy`, so `MarkFailed` never runs. Confirmed.
- **Clone does not fetch submodules** (CTO-3 (c)): `gitSafe` has `submodule.recurse=false` and `fetch.recurseSubmodules=false`; `clone --depth 1 --single-branch --no-tags --branch`; no `git submodule` anywhere. Confirmed; no CTO item.

## Plan changes (all tagged "Task 0 refresh" in the plan; list also in the plan's "Task 0 refresh (2027-01-01)")

1. Prerequisites: batch 2 named as `802cd52`.
2. User actions 2: create the App under the account owning the test repos; do **not** install it from GitHub before the gate (no `state` → `github_state_invalid`); install through "Connect GitHub" at the gate.
3. Task 0 App settings: Setup URL is greyed out by GitHub while OAuth-during-installation is on (callback gets `code`, `installation_id`, `setup_action`, `state`); Push event may be hidden while the webhook is inactive.
4. CTO-5 text: `MarkBuilt` returns a built row to `queued`, so supersede also fails built rows awaiting `ClaimDeploy`; the "newest always deploys last" sentence is false when the older push is already `building` (Q1). Task 1 test extended to a built-then-queued push row.
5. Task 1: `InTx` passes a `*Store`, not a `pgx.Tx`: the `tx` parameters are dropped, methods are called on the tx store. `QueueDeployment` documented as `CreateDeployment` + `CreateOutboxEvent(in.Event)` (image services use `EventDeployRequested` too, P2-7 shipped). `SupersedeQueuedPush` uses `AddDeploymentWarning`'s cap/dedupe. `RecentPushCount` counts via `Service.githubInstallationId`. `PushTargets` locks `FOR NO KEY UPDATE OF "Service"` (what `ClaimDeploy` uses; `FOR UPDATE` blocks deployment inserts' `FOR KEY SHARE`). `Job` is `LoadJob`'s result in workflow history: the ids are non-secret data. Column is `Service."branch"`.
6. Task 3: `internal/tickets` has one fixed prefix `tickets:` and one TTL per store (API's is the 60 s stream store, value `userID:deploymentID`): Task 3 adds `tickets.NewWithPrefix(url, ttl, prefix)` and a separate 10 min `github-state:` store, so nonces and stream tickets cannot cross. `userLimited` lives in `detect.go`.
7. Task 4: `createType` counts `github` as a fourth source; `branch` next to `github` → 400. Image services are not `settings_not_supported` (only managed DBs are): they refuse `github`/`autoDeploy` with `invalid_settings` + `msgSourceNotRepo`. Empty `app` services (P2-7): proposed linking sets `repoUrl` and `branch` (Q3).
8. Task 5: `RunGit` goes into a new `runtime.GitAuthRunner` interface (`Runner` has only `Run`; `EnvRunner`/`StreamRunner` pattern); it streams when `out != nil` and returns `*runtime.ExitError` with stderr; `git switch`/`rev-parse` never get auth. Detect entry point is `Builder.DetectRepo(ctx, RepoSpec)` (`detectrepo.go`, clone only, no fetch); `RepoSpec` gains the ids; `Detect` activity reads them via `GetService`. Error mapping named: `buildError`/`failureLines`, `detectCode`. File list updated (`detectrepo.go`, `detect.go`, `testutil/fakes.go`, `tickets.go`).
9. Task 6: proxy defaults pinned for the runbook: listen `127.0.0.1:8787` (`-listen`, loopback only), upstream `http://127.0.0.1:8080` (`-upstream`, loopback only).
10. Task 7: `AccountMenu.tsx` already exists (modify, not create). `NewServiceMenu` today: "GitHub repo" (public URL step, own `GithubIcon`), "Docker image", "Database", "Empty service"; the URL item is renamed "Public Git URL". `CommitRef` reuses batch 2's `deploymentHeading` (`lib/deploymentLabel.ts`), already used by `DeploymentStageTracker` and `ServiceDetailsPanel`; `shortSha` follows its rule.
11. Task 0 checkboxes ticked; the record is not committed (brief rule 11).

## Runbook

`docs/superpowers/runbook/github-app.md`: every App field (Contents: Read-only + Metadata: Read-only only; no org/account permissions; Push only; webhook inactive; callback `http://localhost:5173/github/callback`; OAuth during install on; expire tokens on; Setup URL empty when greyed out; only on this account), the six values and where each comes from, the `.pem` move to `~/.config/infrapilot/github-app-dev.pem` with 0700 dir / 0600 file, the `.env` block, `read -rs` export of the webhook secret, the install-through-UI step, the webhook on/off procedure for approval point 2 (proxy, `cloudflared` to the proxy, three curl checks incl. `/dev/login` 404, activate, push, deactivate, stop both), leak response, and a production placeholder for Task 8.

## Tests run

None: docs only (no code changed). `git diff --stat` checked before the commit.

## Open questions for the CTO

- **Q1 (CTO-5, ordering):** an older push whose build is already running when a newer push arrives is not superseded; if it finishes after the newer one deployed, the older commit goes live last. `ClaimDeploy` serialises but does not order. Options: (a) accept and document; (b) in `ClaimDeploy`'s transaction (store only, no workflow change), a `push` row whose service already has a newer (`createdAt`) `push` deployment that is `deploying` or `deployed` is marked `failed` with "Superseded by a newer push (<short>)." and `ClaimLost` is returned. Recommendation: (b), tested in Task 6 with the Temporal test env. Note `MarkBuilt` is unconditional (`WHERE "id"`), so marking a `building` row failed from the webhook would be undone by it: that route is not an option without changing `MarkBuilt`.
- **Q2 (tickets):** approve `tickets.NewWithPrefix` + a separate `github-state:` store (10 min) rather than sharing the stream-ticket store and prefix.
- **Q3 (Task 4, empty services):** an empty `app` service (P2-7, no `repoUrl`) cannot pass the "same repository" check. Proposal: linking it through `github` sets `repoUrl` = the repo's `HTMLURL` and `branch` = its default branch (unless the body gives one) in the same transaction. Or refuse with "Set the repository URL first."
- **Q4 (install flow):** an installation started on GitHub itself (not from "Connect GitHub") arrives at the callback without a valid `state` and is refused. Accept (the runbook tells the user to install only through the UI), or let the callback page restart the flow with a fresh `installUrl` when `state` is missing (whether GitHub carries `state` through an already-installed App's configure redirect must be checked against the live dev App at the gate).
