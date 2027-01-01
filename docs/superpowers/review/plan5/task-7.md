# Plan 5 Task 7: GitHub screens in the dashboard

2027-01-01. One commit on `1d736a4`, `cp-ui/` only, not pushed. This record is uncommitted.

## Built
- **Status store** `hooks/useGitHub.ts`: one list of accounts for the account menu, New menu and Settings; dropped with the session. The status links carry a one-time state, so they are never kept or rendered: every "Connect" asks for a fresh one, runs the unsaved-changes guard, then opens it. Only `https://github.com` URLs are opened.
- **Account menu**: "Connect GitHub", or "GitHub accounts" (a dialog: account, type, suspended, Manage on GitHub, Disconnect with a confirmation, Add account).
- **Callback** `/github/callback`: `main.tsx` takes the query and cleans the address before the router starts. The code is posted once and forgotten. Views: connecting, connected with one sentence per skipped account, nothing found, finish connecting (no state, never posted), waiting for an owner, cancelled, and every error. A plain success goes straight back with a toast. `cp_github_return` passes `safeReturnPath` on write and on read.
- **New service**: "GitHub repository" first, "Public Git URL" second. Picker: account, server search after 250 ms, Load more, private/archived/no commits, truncated, suspended, failing and revoked; then branch (default first, filter, Load more, hidden count, no usable default), name, auto-deploy, Deploy.
- **Settings > Source card**: linked, suspended, access lost (Reconnect repository), linkable, connect first, empty service (choose a repository), last push, auto-deploy, disconnect. Its changes are saved at once and keep unsaved edits of the form (`rebaseForm`).
- **After a save** of another repository's URL: "Saved. The new repository is not connected through GitHub, so auto-deploy is off. …". Only changed fields are sent.
- **Deployment cards**: the commit links to GitHub, a push shows its commit message and "Push by <author>", others "Manual".
- Sentences for all ten `github_*` codes, the `Retry-After` time when it is long, both log tags, and the new `repo_unreachable` sentence.
- Without a GitHub App on the server none of it shows; only "Public Git URL" stays.

## Deviations
1. Accounts are in a dialog, not as rows of the menu: the shared `Menu` is flat, and each account needs two actions.
2. "Push by octocat", without "@": the API sends a user name or a git name and does not say which.
3. `lastPush` does not name the skip marker (T2-1 wanted it), so the text says "for example [skip ci]". The final state (deployed, failed, superseded) comes from the deployment list.
4. The create route has no `autoDeploy`: with the box unticked the UI sends `PATCH {autoDeploy: false}` after the create and before the first deploy.
5. "Manual" and the commit link are hidden too while GitHub is not configured.
6. `/github/status` failing for another reason hides the GitHub items until the next try (page load, or opening either menu).

## Go side, not changed here
`control-plane-go/internal/workflows/activities.go:574` (`msgRepoNotFound`), its test `internal/workflows/detect_test.go:229`. Hints of a detection come from there.

## Open questions
- A `lastPush` field for the skip marker, and one telling a GitHub user name from a git name?
- After "Connect GitHub" from Settings the user comes back to the canvas, not to the open panel: a URL for the open service would fix it.
- The browser sends the callback URL to the server that serves the UI. The production Caddyfile has no access log; keep it that way.

## Checked
Own vite (18420) and mock API (18421), headless Chrome in StrictMode, `github.com` stubbed in the browser (no live call). 1440 and 1280 px; 960 x 540 (1920 at 200 %) with reduced motion; keyboard for the picker, callback, account menu and dialog; 1,000 repositories and 1,000 branches; slow (2.5 s), failing and revoked GitHub; no configuration. No console error, and the code and state were found in no URL, history entry, storage or console line.

| Check | Last line |
|---|---|
| `npm run lint` | 2 problems (0 errors, 2 warnings), both older |
| `npm run build` | built in 3.18s (older chunk-size note) |
| `npm run check:logic` | ok: 183 checks passed (168 before) |
| gitleaks, this commit | no leaks found |
| colour search | only the two older fallbacks in `index.css` |

## Not checked
The real API or GitHub, a screen reader, Firefox, Safari, the browser's Back from GitHub, a session that expires during the callback. The detect card's two codes are checked by `check:logic` only.

## Proposed CLAUDE.md text (UI Architecture)
- **GitHub (Plan 5 Task 7)**: `src/hooks/useGitHub.ts` holds the connected accounts (`configured` is false until `/github/status` answers; then nothing about GitHub shows except "Public Git URL" in the New menu). Links to GitHub come from a fresh status call in `openGitHub`, through the page's unsaved-changes guard (`leave`); never render or keep `installUrl`/`authorizeUrl`. `src/lib/githubCallback.ts` takes the OAuth code and state out of the address before the router starts (`main.tsx`) and posts them once; they never go to storage, history or the console. `cp_github_return` (sessionStorage) goes through `safeReturnPath`. Components in `src/components/github/`: `ConnectGitHub`, `GitHubAccountsDialog` (account menu), `GitHubRepoPicker` (New menu, and Settings of an empty service), `GitHubSourceCard` (Settings > Source; saves at once and keeps unsaved edits through `rebaseForm`). `CommitRef` is the title of a deployment card. Pure helpers and texts: `src/lib/github.ts`, tested by `scripts/checks/github.ts`.
- New service menu: GitHub repository (picker, created and deployed at once), Public Git URL (create, then the detect card), Docker image, Database, Empty service.
- Routes: `/github/callback` → return from GitHub (protected)
