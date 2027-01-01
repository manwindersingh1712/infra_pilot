# Plan 4 P2-1 Product review (commit a55fc50 (squashed into 17ff5ee))

Reviewer: Product. Scope: Settings tab "Service" section (Name + Rename), the private-domain help text, `name_taken` copy, the canvas update after a rename, `PATCH /services/:id` and the new 409 on `POST /services`. Read-only code review; `cp-ui` `npm run build` OK, `npm run check:logic` 99 passed. No browser walk (Verifier).

UI contract: `ServiceJSON.slug` is optional and only read by the Name section; `renameService` and the `name_taken` text are new; nothing the UI relied on changed shape. Canvas: `onRenamed` updates `services` and `selectedService`, so the node and panel header show the new name at once. OK.

## Findings

[PROD-1] severity: medium
where: `POST /services` default names (`internal/api/services.go` createService, `store.CreateService`); New menu database and repo forms (`NewServiceMenu.tsx`)
problem: a second service created with the default name now fails. Adding a second Redis (default name `redis`) or a second service from the same repo (a monorepo with two Root Directories, default name = repo segment) answers 409 `name_taken`. Before this commit both worked. The user never typed a name, and the error tells them that "another service already has that name".
evidence: `createService` falls back to `defaultServiceName(typ, repoURL)` and `CreateService` inserts `Slugify(name)` with no retry, so the second `redis` violates `Service_projectId_slug_key`.
fix: when the body has no `name`, pick the first free name the way the backfill picks a slug (`redis`, `redis-2`, ...; Railway does the same). Keep the 409 for a name the user typed. Add an API test: two `{database:"redis"}` creates both succeed, with slugs `redis` and `redis-2`. This changes the plan line "a clash on create also answers 409 name_taken" for defaulted names only, so the CTO should confirm it.

[PROD-2] severity: medium
where: `cp-ui/src/lib/errors.ts` `name_taken`; Settings Name section; New menu
problem: the 409 text says names "that differ only in capitals, spaces or punctuation count as the same". The real rule is the slug, and it also merges names that differ in other ways. The user then sees a statement that is false for their case:
- two non-Latin names (`日本語` and `Español` → `svc` and `espa-ol`; `日本語` and `中文` → both `svc`);
- accented letters (`Café` and `Caf` → `caf`);
- emoji;
- long names with the same first 40 characters (`acme-payments-reconciliation-service-api` and `...-worker`).
evidence: `slugify` cases in `check-api-logic.ts` (`日本語`→`svc`, `x`×45→`x`×40).
fix: name the clash. The UI knows `slugify(draft)`, so show: "Another service in this project already uses the private domain `<slug>.internal`. Choose a name with different letters or numbers." The API code stays `name_taken`; the UI builds the text in the Name section and the New menu (the generic `CODE_MESSAGES` text stays as a fallback without the domain). Also add one line to `renameNote` when the draft's slug is `svc` because the name has no letters a-z or digits: "This name has no letters a-z or digits, so the private domain will be `svc.internal`." Otherwise every non-Latin name collapses silently.

[PROD-3] severity: low (decision on Engineer open question 2)
where: `store.RenameService`; Settings Name section for a Node-era twin backfilled to `web-2`
problem: the literal case from the question cannot happen from the UI, because Rename is disabled while the draft equals the saved name. The case a user actually hits is a cosmetic edit of the twin: `web` → `Web`, or `web` → `web!`. The help text promises "from `web-2.internal` to `web.internal`", and the click answers 409 with the PROD-2 text, although the user only changed a capital. The service can never take any name whose slug is `web` while the older twin exists.
decision: a cosmetic rename must succeed and keep the domain. In `RenameService`, keep the current slug when it is `base` or `base-N`, where `base` = `Slugify(newName)` (the service already owns a slug for that base). Mirror this in `renameNote`: when `currentSlug` matches `^<next>(-\d+)?$`, say "The private domain stays `web-2.internal`." A real move to a slug another service holds still answers 409 (with the PROD-2 text). Store test: twin `web-2` renamed to `Web` → 200, slug `web-2`.

[PROD-4] severity: low
where: `ServiceSettingsTab.tsx` NameSection success message; `renameNote`
problem: after a rename that keeps the slug (`web` → `Web`, or a PROD-3 cosmetic rename), the success line still says "Renamed. The private domain changes on the next deploy." The unchanged-draft help also says the domain "changes on the next deploy", which reads as if it always changes.
fix: compare `updated.slug` with the saved slug. When they are equal, say "Renamed. The private domain stays `web.internal`." When they differ: "Renamed. The private domain becomes `api.internal` on the next deploy; until then the running service keeps `web.internal`." Idle help: "The private domain is `web.internal`. It follows the name: a rename changes it on the next deploy."

[PROD-5] severity: low (release gate, not a P2-1 blocker)
where: Settings Name help vs the Networking row "Private domain: Coming soon."
problem: P2-3 is not done yet, but the Name help already presents `web.internal` as the service's private domain. On this commit no container answers to it, and the same panel says the private domain is "Coming soon". The two statements contradict each other until P2-3 lands.
fix: acceptable on the branch if P2-3 is the next code task. If anything ships before P2-3, hide the domain sentence (show only the Name field). Verifier/CTO: check this at the P2-3 gate, together with removing the "Coming soon" row.

[PROD-6] severity: low
where: `cp-ui/src/lib/serviceName.ts` `NAME_TOO_SHORT`/`NAME_TOO_LONG` vs `NewServiceMenu.tsx:165`
problem: the same rule has two wordings: "Enter a name of at least 2 characters." / "Names can be at most 100 characters." in Settings, and "Names need at least 2 characters." / "Names are at most 100 characters." in the New menu. Also, clearing the field shows the too-short message as a `role="alert"` on every keystroke while the user is still typing.
fix: have `NewServiceMenu` use `nameProblem()` (one wording: "Names need at least 2 characters." / "Names can be at most 100 characters."). Show the too-short message only after blur or a Rename attempt, or use `role="status"` for it.

Edge cases checked:
- Empty name: Rename is disabled and the too-short text shows (PROD-6).
- 101 characters: refused in the UI; the server's `cleanName` uses the same 2-100 rule.
- 100 emoji: allowed, slug `svc` (PROD-2).
- A name that slugifies to `svc`: the preview shows `svc.internal`, the clash text is misleading (PROD-2).
- Leading and trailing spaces: trimmed on both sides; a draft that is only re-spaced counts as unchanged.
- Enter key submits.
- A server `invalid_request` falls back to the generic text, which the UI's pre-check makes unreachable in practice.

## Release-note lines
- "Service names must now be unique within a project. Two names that turn into the same private domain (for example `My API` and `my-api`) count as the same name. Services that already shared a name keep working; the later ones get `-2`, `-3` in their private domain."
- "You can rename a service in Settings → Service. The private domain (`<name>.internal`) follows the new name from the next deploy."

## Verdict
GO WITH NOTES. Required before the P2-1 gate closes: PROD-1 (a regression for default-named databases and monorepos), PROD-2 and PROD-3. PROD-4 and PROD-6 are small copy fixes that can go in the same follow-up. PROD-5 is a P2-3 gate check.

RESULT: CHANGES REQUESTED (PROD-1, PROD-2, PROD-3)

## Re-review (fix round 1)

Scope: `git diff a55fc50 04c8986 -- cp-ui .claude/CLAUDE.md control-plane-go/internal/api` (pre-squash ids; squashed into `17ff5ee`), against the "2026-12-31 Plan 4 P2-1 rulings (CTO)" and `p2-task-1-round2.md`. Code review only: cp-ui `npm run build` OK, `npm run check:logic` 99 passed. No browser walk (Verifier).

### Texts against the rulings (word for word)
- Ruling 4, typed-name 409 (`nameTakenMessage`, used by the Settings Name section and both New menu forms when the code is `name_taken` and a name was typed): "Another service in this project already uses the private domain `<slug>.internal`. Choose a name with different letters or numbers." Matches; `<slug>` = `slugify(draft.trim())`, which is right because a 409 only happens when the slug was not kept.
- Ruling 4, generic fallback (`CODE_MESSAGES.name_taken`): "Another service in this project already has this name, or a name that gives the same private domain. Choose another name." Matches; the false "capitals, spaces or punctuation" sentence is gone.
- Ruling 4, `svc` line: "This name has no letters a-z or digits, so the private domain will be `svc.internal`." Matches; shown in `renameNote` (only when the slug changes) and under both New menu name fields.
- Ruling 2, `name_reserved` UI text: "The name \"shared\" is reserved for the project's shared variables. Choose another name." Matches, in `lib/errors.ts` and as `NAME_RESERVED` (pre-check); `humanizeApiError` prefers the code text over the server's "This name is reserved.", so users never see the terse server sentence.
- PROD-4 success lines: "Renamed. The private domain stays `<slug>.internal`." / "Renamed. The private domain becomes `<new>.internal` on the next deploy; until then the running service keeps `<old>.internal`." Match.
- PROD-6: `NAME_TOO_SHORT` "Names need at least 2 characters.", `NAME_TOO_LONG` "Names can be at most 100 characters.", one source used by Settings and the New menu. Matches.
- Backticks: the Name help, the success/409 message (`msg` now goes through `HelpText`) and the New menu `svc` note all render `` `…` `` as inline code. Error pre-check texts have no backticks and are shown plain. OK.

### Findings status
- PROD-1: resolved as ruled (API: defaulted create gets `api-server-2` name and slug, typed duplicate 409, `shared.git` → `shared-2`; tests in `rename_test.go`).
- PROD-2: resolved (texts above).
- PROD-3: resolved; `nextSlug`/`isCandidateOf` mirror ruling 3 and the help says "The private domain stays `web-2.internal`." for `web-2` → `Web`.
- PROD-4: resolved for the success lines; idle help see PROD-R1-1.
- PROD-5: deferred to the P2-3 gate, as ruled.
- PROD-6: resolved in Settings (touched on blur or Rename/Enter); New menu see PROD-R1-2.

### Behaviour checked
- Rename disabled while the trimmed draft equals the saved name (re-spacing only), while a problem exists, and while busy; the input is disabled while busy, so the 409 text uses the draft that was sent.
- Cosmetic rename `web` → `Web`: help "stays `web.internal`", success "stays". Real rename: help "from … to …", success "becomes … until then …".
- `shared-2` → "Shared": no reserved pre-check, help "stays `shared-2.internal`" (ruling 2 exception). Any other service → "Shared": Rename disabled, reserved text after blur.
- New menu: typed "Shared" blocks Create with the reserved text; a non-Latin name shows the `svc` note instead of "Optional…"; a typed-name 409 names the domain; a defaulted 409 (retries exhausted) uses the generic text.

### New findings

[PROD-R1-1] severity: low
where: `cp-ui/src/lib/serviceName.ts` `renameNote` (idle branch)
problem: ruling 3 says "Idle help per PROD-4", whose text was "The private domain is `web.internal`. It follows the name: a rename changes it on the next deploy." The code keeps "The private domain `web.internal` follows the name: after a rename, it changes on the next deploy." Not word for word, and "after a rename, it changes" is still not true for a rename that keeps the slug (the case PROD-4 was about). Meaning is close enough that it is not a blocker.
fix: use the PROD-4 sentence (or "The private domain is `web.internal`. It follows the name; a rename that changes it takes effect on the next deploy."). Update the `follows the name` regex in `check-api-logic.ts` if the wording changes.

[PROD-R1-2] severity: low
where: `NewServiceMenu.tsx:167` and the two name help rows (`role="alert"`)
problem: Settings now waits for blur or a Rename attempt, but the New menu still shows "Names need at least 2 characters." as an alert on the first keystroke of a typed name (pre-existing behaviour, but PROD-6 asked for one behaviour as well as one wording).
fix: same `touched` gating in the New menu (blur or submit), or `role="status"` for the too-short text. Can ride with the next UI task.

[PROD-R1-3] severity: low
where: `ServiceSettingsTab.tsx` NameSection, pre-check gating
problem: the blur gate also hides the reserved and too-long texts, which are final, not "still typing" states. A user who types "shared" sees Rename turn grey with no reason until they leave the field or press Enter.
fix: gate only `NAME_TOO_SHORT` on `touched`; show `NAME_TOO_LONG` and `NAME_RESERVED` at once.

[PROD-R1-4] severity: low (edge)
where: NameSection success line, `renamedMessage(oldSlug, …)`
problem: when the rename completes before the service load delivered `slug` (`saved.slug` undefined), `renamedMessage` says "stays `<new>.internal`" even if the slug changed.
fix: when `oldSlug` is undefined, say "Renamed. The private domain is `<new>.internal` from the next deploy." or plain "Renamed.".

Note (no finding): after a real rename the idle help immediately presents the new `<slug>.internal` as "the private domain" while the success line says the running service keeps the old one; after a reload nothing shows that the new domain is pending. Acceptable now (no domain is live before P2-3); the P2-3 gate (PROD-5) should look at it once domains are live. Nit: `HelpText`'s comment says "Only constant texts go through it"; it now also gets texts with a slug and server-mapped messages (safe: React escapes, slugs have no backticks), so the comment should say so.

### Release-note lines (updated)
- "Service names must now be unique within a project. Two names that turn into the same private domain (for example `My API` and `my-api`) count as the same name. Services that already shared a name keep working; the later ones get `-2`, `-3` in their private domain."
- "When you add a service without typing a name and that name is taken (a second Redis, or a second service from the same repository), it is named `redis-2`, `redis-3`, …"
- "The name `shared` is reserved for the project's shared variables."
- "You can rename a service in Settings → Service. The private domain (`<name>.internal`) follows the new name from the next deploy; a rename that only changes capitals or punctuation keeps the domain."

### Verdict
PROD-1, PROD-2, PROD-3, PROD-4 and PROD-6 are resolved as ruled; every ruling text matches word for word except the idle help (PROD-R1-1). The new findings are low and can go in a follow-up (next UI touch or P2-3).

RESULT: APPROVE (PROD-R1-1..4 low, non-blocking)
