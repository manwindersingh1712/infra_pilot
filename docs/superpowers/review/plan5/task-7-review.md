# Plan 5 Task 7 review (Security, Staff, Product)

2027-01-01. Commit `29a3353`, read on `9dff97b`. Compared with the Go handlers in `control-plane-go/internal/api`. Uncommitted.

## Verdict

**Changes needed: 1 high, 1 medium, 9 low.** No security hole found. The high one leaves a user who disconnects, or who loses the callback once, without a way back. The high and the medium should be fixed before the gate; the low ones can go in the same round or to the backlog.

## High

**T7-1. After a disconnect, or an install whose callback was lost, no button connects the account again.** `cp-ui/src/hooks/useGitHub.ts:71`, `components/AppShell.tsx:89`, `components/github/ConnectGitHub.tsx:16`, `pages/GitHubCallback.tsx:77,85`.
- Scenario A: the user disconnects @acme in "GitHub accounts". The toast says the app stays installed on GitHub. They select "Connect GitHub", which always opens `installUrl`. The app is installed already, so GitHub shows its Configure page and does not send the browser back. The runbook already says "Redirect on update" may be greyed out with the App's OAuth setting (`runbook/github-app.md:54-55`). "Finish connecting GitHub" does not help: a connect without `installationId` answers `skipped: disconnected` (T3-2), and the page then offers only "Open GitHub's install page", the same dead end. The way out is to uninstall the app on GitHub, which nothing says.
- Scenario B: the callback arrives signed out or with an expired session. The code is dropped (rightly) and the sign-in page says "Sign in first, then connect GitHub again." The app is installed by now, so "Connect GitHub" ends on the Configure page too. `authorizeUrl` would work, but only the callback page offers it.
- Fix: (1) beside every "Connect GitHub" offer "Already installed on GitHub? Finish connecting" (`kind="authorize"`). (2) For a `disconnected` skip, show "Connect @x again": keep the `installationId` of that answer (a number, not a secret) in sessionStorage, go through `authorizeUrl`, and send it with the next POST. The Go route already restores an installation named by id, so no API change is needed.
- CONFIRMED in the browser and in the code: which links the UI offers, and that the skipped page has only the install button. PLAUSIBLE: GitHub not redirecting for an installed app. It is not tested live, but other projects report it ([community discussion 163512](https://github.com/orgs/community/discussions/163512), [voice-relay 474](https://github.com/jpshackelford/voice-relay/issues/474)). Test it at the gate with the dev App.

## Medium

**T7-2. Unticking "Auto-deploy on push" can leave it on without a word.** `cp-ui/src/components/NewServiceMenu.tsx:257-290`. The create route always turns it on; the UI turns it off with a PATCH afterwards.
- The PATCH fails: the message is "The service was created, but starting its deployment failed: … or close this dialog and deploy it from the service panel." The deployment was never tried, and auto-deploy is on while the box on screen is empty. Whoever follows the advice and closes now deploys every push.
- Cancel, Escape or a click beside the menu while the create is running: the service is created with auto-deploy on, no PATCH and no deploy follow, and nothing is said.
- The ordinary order is safe: a failed PATCH never starts the deploy, and Deploy repeats the PATCH.
- Fix: a separate message for the PATCH ("The service was created, but auto-deploy could not be turned off and is still on. Deploy tries again, or turn it off in Settings > Source."). Send the PATCH even when the menu was closed, and show a toast if it fails. An `autoDeploy` in the create body would remove both cases, but changes the Go side.
- CONFIRMED, both walks (requests seen: POST then a failed PATCH; POST alone).

## Low

- **T7-3. Linking by name reads only the first 100 matches.** `GitHubSourceCard.tsx:83-95`. `q` is a substring filter, newest push first. With 129 newer repositories named `acme/api-…`, `acme/api` is on page 2 and the card says "Infra Pilot has no access to acme/api. Add it to the app on GitHub", which is false. The same happens beyond the 1,000 repositories the API reads (`truncated`). Fix: read on while `hasNext`; when `truncated`, say that the list is cut off. CONFIRMED for 130 matches, PLAUSIBLE for `truncated`.
- **T7-4. The return path survives sign-out.** `lib/api.ts` `clearSession`, `lib/githubCallback.ts:10`. `cp_github_return` keeps `/projects/<id>` of the last user. The next user of the tab who finishes an install that began on GitHub lands on that project, which is a 404 for them. Only an id leaks, to somebody at the same browser. Fix: remove it in the session-end listener. CONFIRMED.
- **T7-5. The New menu sends people to Settings of a service that does not exist.** `NewServiceMenu.tsx:235`. A 409 `github_access_revoked` on create shows "Reconnect it in Settings > Source." Fix: an override, as in the picker ("Check the app's access on GitHub, or choose another repository"). CONFIRMED.
- **T7-6. Every `error` from GitHub is called a cancellation.** `GitHubCallback.tsx:61`, `lib/github.ts:177`. `application_suspended` or `redirect_uri_mismatch` show "The request was cancelled on GitHub." Fix: that sentence for `access_denied` only; else "GitHub did not complete the request. Try again; if it happens again, tell the operator of this server." Never print the parameter. CONFIRMED.
- **T7-7. A failed status looks like "GitHub is not set up".** `hooks/useGitHub.ts:56`. After a 500, a 429 or a network error on the first status call, the New menu and Settings show nothing about GitHub, and nothing says why. Reopening a menu retries. Known to the engineer as deviation 6; the missing explanation is the finding. Fix: keep a third state, "unknown", and show the GitHub row with Retry. CONFIRMED.
- **T7-8. `duplicate_commit` says more than the server knows.** `lib/github.ts:130`. "An earlier push already deployed this commit" also shows when that deployment failed or was superseded: the server checks only that a push deployment of the commit exists (`webhooks.go`, the `PushDuplicateCommit` branch). Fix: "not deployed again, this commit already had a deployment from an earlier push. Select Deploy to deploy it." CONFIRMED by reading.
- **T7-9. Changes made on GitHub do not show up on return.** `GitHubRepoPicker.tsx:133`, `GitHubSourceCard.tsx`. "Configure the app" and "Manage on GitHub" open a new tab. Back in the old one, the picker list, the "suspended" note and the "can no longer read" card stay as they were, without a refresh control. Typing a search or reopening helps. Fix: reload on `visibilitychange` after such a link was used, or a small "Refresh". CONFIRMED by reading.
- **T7-10. `manageUrl` is not checked.** `ConnectGitHub.tsx:55`. Install, authorize and commit links go through `githubLinkUrl`; this one goes straight into `href`. The API builds it from a constant and has `noopener noreferrer`, so nothing is exploitable, but the record says only `https://github.com` URLs are opened. Fix: `githubLinkUrl(href)`, render nothing when null. CONFIRMED by reading.
- **T7-11. "Connect @owner" where the user cannot.** `GitHubSourceCard.tsx` state `connect`. A service built from someone else's public repository says "Connect @vercel on GitHub to … deploy on push", with a button. Only the owner can do that. Fix: "If you own @vercel, connect it on GitHub to …". CONFIRMED by reading.

Nit: in `lib/settings.ts` the comment of `FieldError` now stands above `rebaseForm`.

## What held

**Security**
- Code and state: gone from the address before React starts, and absent from storage, the session history entries and the console. Posted once under StrictMode; a reload posts nothing and shows "Finish connecting GitHub". A signed-out callback drops them, an expired session ends at sign-in with neither kept.
- Forged link: without a state nothing is posted. With another user's state the API refuses it before the nonce is touched (`redeemGitHubState`).
- `index.html` loads nothing from another origin, so no other site gets the code as a referrer.
- Return path: `//host`, `/\host`, `/.//host`, `javascript:` and dot segments end at `/projects` or on this site. `/%2F%2Fevil.com` and `/%5Cevil.com` stay on this origin.
- Names, commit messages and authors are rendered as text; HTML in them does nothing. The store already removes control and bidi characters from commit texts. A `javascript:` commit URL gives no link.
- Installations in memory are dropped with the session, and a late status answer of the old session is ignored.

**Correctness**
- Request and answer shapes, the ten error codes, pages (10 x 100), the 200-character search and `Retry-After` (exposed by CORS) agree with the Go code.
- A real double click creates one service and one deployment. A retry after a failed deploy creates no second service.
- Switching the account drops the old rows at once; late answers are dropped by a generation counter; the Settings tab is mounted anew per service.
- Saving another repository's URL beside a link sends only `repoUrl`, and the message says the link and auto-deploy are gone. The card's own PATCH keeps unsaved edits.
- Not configured: only "Public Git URL", no card, and the callback says GitHub is not set up.

**Product and accessibility**
- Connect (first time), pick, deploy and disconnect work without help on the mock. Wording agrees with the Go messages, `repo_unreachable` included, and with the release note, apart from the findings above.
- Keyboard: search to rows to branch field; Escape closes only the confirmation and returns to its Disconnect button; after a disconnect the focus stays in the dialog; empty service: the picker starts in the search field and the focus returns to the card.

## Not checked

The real API and GitHub (T7-1 needs it), a screen reader, Firefox and Safari, the Back button from GitHub, reduced motion and 200 % zoom (the engineer's walks only), production build in the browser.

## Checks

| Check | Result |
|---|---|
| `npm run lint` | 0 errors, 2 warnings, both older |
| `npm run build` | passes, older chunk-size note |
| `npm run check:logic` | ok: 183 checks passed |
| Browser | headless Chrome, StrictMode, own vite (5611) and mock (5612), github.com stubbed; no console error |

Scripts: `/private/tmp/claude-501/s/560865580117/scratchpad/t7rev/` (`a.mjs`, `b.mjs`, `c.mjs`). Servers and browsers are stopped.
