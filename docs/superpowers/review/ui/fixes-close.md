# Closing review: UI-1 to UI-11 and T7-1 to T7-11

2027-01-02. `go-migration` at `636be60`, commits `d3d68ad`, `5b78638`, `21855d7`, `5c0c5f3`, first time together. Review only, uncommitted.

## Verdict

**Approve with fixes. All 22 findings are closed. New: 0 critical, 0 high, 1 medium, 5 low.** The medium one (C-1) is where two of the commits meet: fix it before the gate. The low ones can go to the backlog. No secret leak found.

Method: production build of the merged code in headless Chrome, mock API, github.com stubbed (ports 5801, 5802). CONFIRMED = seen in the browser. PLAUSIBLE = from the code only.

## The 22 findings

| Id | Severity | Closed | How checked |
|---|---|---|---|
| UI-1 | medium | yes | Browser: Delete behind the panel, palette, shared variables, arrange and New menu sends nothing; with nothing open it still deletes. Opening the panel clears the selection. |
| UI-2 | medium | yes | Browser: a failed DELETE leaves "Not deleted: CACHE_URL"; the second Save sends only that DELETE. |
| UI-3 | medium | yes | Browser: a slow save, a failed save and the arrow keys never move the card back; the toast is true. |
| UI-4 | medium | yes, see C-1 | Browser: Back asks; Cancel keeps the edit; Discard goes back; reload asks. |
| UI-5 | medium | yes, see C-3 | Browser: new variable, edit and raw editor ask on a tab change and on Back. |
| UI-6 | medium | yes | Browser: 10,000 lines held, 50 live lines per second, wrap on and off: no long task, the newest line stays in view. |
| UI-7 | medium | yes | Browser: two empty services land at (600, 768) and (900, 768) and stay there after a reload; also with slow, reordered and failed canvas reads. |
| UI-8 | low | yes | Browser: Enter twice sends one POST (service and shared); text typed meanwhile stays. |
| UI-9 | low | yes | Browser: "api: queued", "building", "live", each once, in the panel's live region. |
| UI-10 | low | yes | Build: landing and sign-in load 362 kB (118 kB gzip), before 796 (259). The canvas is a second chunk of 359 kB (116). |
| UI-11 | low | yes | Browser: under 768 px nothing else is visible or reachable with Tab; edit, scroll position and focus come back. |
| T7-1 | high | yes, on the mock | Browser: disconnect, Finish connecting, "Connect @acme again", and the next POST carries `installationId` 77, once. Lost callback: the account menu has Finish connecting. GitHub's own behaviour is still a gate item. |
| T7-2 | medium | yes | Browser: the create carries `autoDeploy:false` and there is no PATCH; the same after Cancel during the create, where nothing is deployed; a failed deploy retries only the deploy. Go tests for the create pass. |
| T7-3 | low | yes | Browser: reads page 2 and links the exact name. The "cut" text: code and logic check. |
| T7-4 | low | yes | Browser: sign-out, expiry and a signed-out callback remove both keys. |
| T7-5 | low | yes | Browser: the text no longer names Settings. |
| T7-6 | low | yes | Browser: only `access_denied` is called cancelled. |
| T7-7 | low | yes | Browser: notice and Retry in the New menu and in Settings. |
| T7-8 | low | yes | Read. |
| T7-9 | low | yes | Browser: one reload after a used link, none otherwise; the suspended card recovers. |
| T7-10 | low | yes | Read: `githubLinkUrl` in `ManageOnGitHub`. |
| T7-11 | low | yes | Browser: "If @vercel is your account or organization, …". |

## New findings

### Medium

**C-1. "Connect GitHub" with unsaved edits asks twice, and afterwards the edits are no longer guarded.** CONFIRMED. `cp-ui/src/components/ServiceDetailsPanel.tsx:319`, `cp-ui/src/hooks/useGitHub.ts:107`, `cp-ui/src/hooks/useUnsavedGuard.ts:52`.
- Steps: Settings of a service that is not connected, change Root directory, select Connect GitHub (or Finish connecting), then Discard changes. The browser asks its own "Leave site?" right after.
- Choose Stay there: the edit is still in the field, but the guard is off. Closing the panel then drops it without a question.
- Choose Leave, then press Back on GitHub: Chrome restores the page from its back/forward cache with the edit in the field and the guard off. Same silent loss.
- Cause: Discard sets `settingsDirty` to false and runs `location.assign` in the same handler, before React has removed the `beforeunload` listener. The tab stays mounted and dirty, and reports only changes of `dirty`, so the guard never comes back.
- Fix: for a move that leaves the site, do not clear `settingsDirty`. Let the guard have a "the user agreed" flag that `onBeforeUnload` checks, set just before `go()`, and cleared on `pageshow` and when the page is still here a moment later.

### Low

**C-2. An expired session with unsaved edits: the browser's question comes without a reason, and can come several times.** CONFIRMED. `cp-ui/src/lib/api.ts:129-132`.
- Steps: edit Settings, let the session expire. The next poll shows "Leave site?", with no word about the session. Choose Stay: the page remains, without a session and without a message until the next Save. Every request that got its 401 at the same time asks again: 5 questions for 5 requests that I forced together, 1 in the ordinary case.
- Nobody is trapped: Leave ends at sign-in with the notice, and after Stay the panel closes and every link ends at sign-in. The edits survive Stay, and Save works again once a session is back in storage (another tab).
- Fix: call `assign` once per page. While edits are unsaved, show "Your session expired. Sign in again in another tab, then save." instead of leaving.

**C-3. Two buttons inside the Variables tab drop a draft without a question.** CONFIRMED. `cp-ui/src/components/VariablesTab.tsx:380` and `:502`.
- Steps: type a name in New variable, select Raw editor: the draft is gone. Type in the raw editor, select Table view: the text is gone. Table view reads like a view switch, and a pasted `.env` is what UI-5 wanted to protect. Cancel is explicit and fine.
- Fix: the same "Discard changes?" question for both when the tab is dirty.

**C-4. When the canvas code arrives late, an open menu closes and the focus is lost.** CONFIRMED. `cp-ui/src/pages/LazyProjectCanvasPage.tsx:33`.
- Steps: open a project by its address with a slow connection, open the account menu while the skeleton shows. When the code arrives the menu is gone and the focus is on `<body>`. The fallback has its own `AppShell`, and the page brings another.
- Fix: keep one `AppShell` outside the `Suspense`, or accept it: it happens only on a slow first load.

**C-5. ⌘S saves the hidden Settings form under 768 px.** CONFIRMED. `cp-ui/src/components/ServiceSettingsTab.tsx:191`.
- Steps: edit Settings, narrow the window until "Desktop required" shows, press ⌘S: the PATCH is sent. The comment in `App.tsx` says that no key reaches the page.
- Fix: return when the topmost `[aria-modal="true"]` is not this panel.

**C-6. Two Backs at the same instant can leave the address on another page than the one shown.** CONFIRMED with two `history.back()` calls in one tick; not reproduced from 15 ms apart. `cp-ui/src/hooks/useUnsavedGuard.ts:32`.
- Only when the second step leaves the document: sign-in loaded, then `/projects`, then a canvas with edits. After Stay the address is `/projects` and the canvas is shown, with its edits and the guard intact.
- Fix: none needed now. If wanted, compare `history.state.idx` with `home` when the question is cancelled and go back to it.

Nit: the comment "auto-deploy starts on" at the `github` body in `cp-ui/src/lib/api.ts:200` is out of date.

## What held

- **History and callback:** the code and state are in neither the address, the history entries, storage nor the DOM after the callback, and are posted once. Back after returning from GitHub leaves through the browser's own question (once per attempt). In-app Back after a callback asks as usual. Cancel in the GitHub question keeps the edit and the guard, and stores nothing. Double Back inside the app, 0 to 250 ms apart: one question, then the right page.
- **Sign-out:** the open panel covers the top bar, so Sign out cannot be clicked past the guard, and ⌘K does not open over the panel.
- **Lazy canvas:** slow: skeleton with an `h1`, then the page. Leaving before it arrives is clean. Chunk answered with 404 or with HTML (an upgrade behind the SPA fallback): "Could not load this page"; Retry reloads and works. Until a reload every project shows that page, as its text says.
- **Narrow window:** an open "Discard changes?" survives narrowing and is there again afterwards, with the focus on Cancel. Delete and ⌘K do nothing. Back while narrow asks only after widening, and Escape then cancels it; nothing is lost.
- **Card places:** a project switch during a save, auto-arrange during a save and a drag after it, and deleting a service during its save: no jump, no ghost card, no false toast.
- **Log batches:** the last line sent just before `end` is shown, once. Clear stays clear, and only newer lines follow. A switch shows no line of the old deployment. Hide and show: no gap, no duplicate.
- **Panel exit:** during the slide the panel is `inert` and a click goes to what is under it. Gone after the slide, at once with reduced motion, also when the setting changes in between. Six fast open and close rounds leave nothing mounted.
- **Secrets:** no draft or value in storage, address, history, live regions or console, also after Discard. `cp_github_reconnect` holds an installation id and the user's email, is used once and goes with the session.

## Not checked

- Real GitHub (T7-1 needs the gate test with the dev App), the real API, a screen reader, Firefox, Safari, Windows.
- The code's URL as a `Referer` or in the web server's own access log.
- Touch or trackpad Back gestures; I used `history.back()` and Chrome's history entries.
- C-1 in browsers without a back/forward cache: there Back reloads the page and the edit is gone, as the user chose.

## Checks

| Check | Result |
|---|---|
| `npm run lint` | 0 errors, 2 warnings (older) |
| `npm run build` | passes, no chunk-size warning |
| `npm run check:logic` | ok: 197 checks passed |
| `go test ./internal/api/ -run 'AutoDeployChoice\|CreateFromGithubSets'` | 2 passed, in a throwaway Postgres container |

Scripts: `/private/tmp/claude-501/s/560865580117/scratchpad/uiclose/` (`x1.mjs` to `x7.mjs`, `t7/walk.mjs`). Servers and browsers are stopped.
