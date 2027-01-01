# Plan 4 P2-6 (reference and shared variables): Staff review

Commit `45df7f3` (squashed; pre-squash `51a46a7`). Inputs: plan "Task 6 (P2-6)" with the P2-5 STAFF-2 (a)/(b)/(c) carry-forwards, CTO P2-1 ruling 5 (decisions.md), Engineer record `p2-task-6.md`.

## Checks run (from `control-plane-go/` unless noted)
- `go build ./... && go vet ./...`: OK. `golangci-lint run`: `0 issues.`
- `go test -count=1 -p 2 ./internal/workflows/ ./internal/refs/`: ok (replay tests included). `./internal/published/`: ok.
- `go test ./internal/api/ -run 'ProjectVariables|ProjectReferences|ConnectionSuggestions|ManagedSetupKeys' -v`: all five ran and passed (not skipped).
- `go test ./internal/store/ -run 'ProjectVar|ReservedEnvKey|ManagedSetupEnvKey'`, `./internal/worker/build/ -run 'ScrubValues|ScrubsValues'`: ok.
- cp-ui: `npm run check:logic` `ok: 113 checks passed`; eslint on the touched files: 0 errors (1 existing exhaustive-deps warning in ProjectCanvasPage); `tsc -b --noEmit` clean.
- Mutation probes (on a `git archive` copy in the scratchpad, deleted afterwards; the repo was not edited):
  - dropped the referenced-DB password scrub: `TestPreDeployScrubsReferencedPassword` and `TestResolveRefsScrubsPasswordOfReferencedDB` fail. Good.
  - dropped `refScrub` from BuildImage's build-log scrub: `TestBuildImageResolvesAndScrubsReferences` fails. Good.
  - dropped `ScrubValues` from `detectScrubber`: `TestBuildAndPushScrubsScrubValues` fails. Good.
  - dropped `delete(t.vars, v.Key)` (a user row must not stand in for a never-deployed DB's URL/password): **no test fails** (STAFF-1). A probe test confirmed the mutant resolves the user row instead of `unresolved_reference`.

## What holds
- Grammar: Go `refs.re` and `references.ts` `REF_RE` are the same pattern; check:logic rows mirror the Go table (except STAFF-3). Offsets, multiple refs, literal text, malformed forms literal.
- Resolver: pure `resolveRefs` in key order (stable first error), `lookup` checks `shared` before any service (ruling 2 defence in depth, tested with a row forced to slug `shared`), one level (substituted text is never rescanned; nested value literal + warning, keys only). Precedence system > published > own (STAFF-2 c) by write order in `newRefTarget`, table rows for each shadowing case. Same project, live services only (`ListServices(projectID)`, `""` guarded); cross-project and deleted slugs are tested as `unknown_reference`.
- Determinism: resolution only in `BuildImage`, `PreDeploy`, `RunContainer` (activities); `deploy.go` and other workflow code untouched; no GetVersion needed; replay tests pass. Deviation 7 confirmed.
- Errors: `NewNonRetryableApplicationError` with types `UnknownReference`/`UnresolvedReference`, messages keys-only (sentinel asserted absent), one `[error]` line in source `system`, raised before any docker call (asserted: `docker.calls` empty) and before any build (`builder.specs` empty). Store/decrypt errors stay retryable. STAFF-2 (b) separation of typo vs not-deployed is tested both ways.
- secrets-hash: `SecretsHash` is computed over the plan secrets' values taken from `BuildEnv`, which is now the resolved env, so a changed referenced value (shared var, DB password) changes the hash and invalidates the cached Railpack/Dockerfile steps; `ScrubValues` are scrub-only and never reach the build. No dedicated test, but transitively covered (BuildEnv holds the resolved value, asserted; the hash-over-BuildEnv tests exist). Correct.
- Scrub (STAFF-2 a): build (`Spec.ScrubValues` into `detectScrubber` and the plan-secret hint scrubber), build-log sink, pre-deploy sink/writer and errors. Each path has a failing-when-removed test (above).
- API: all four project routes call `ownedProjectID` first (404, tested); `SetProjectVar` refuses plaintext (`ErrNotEncrypted`, value never echoed, tested); sentinel-never-in-response-or-log test; delete idempotent; reveal audit line carries no keys/values; `/references` returns names and sources only. Suggestions: additive field, `[]` when none, failure of the suggestion read never fails the created connection (logged WARN).
- CLAUDE.md: the new "Reference variables" section, routes and UI bullets match the code (checked each claim against `refs.go`, `projectvars.go`, `canvas.go`).

## Findings

[STAFF-1] severity: low
where: control-plane-go/internal/workflows/refs.go:76-83 (`needsPassword` loop, `delete(t.vars, v.Key)`)
problem: the rule "a user row of that name never stands in" for a managed database without a password (STAFF-2 b/c) has no test. Removing the `delete` leaves the whole suite green, and then `${{fresh.DATABASE_URL}}` resolves to the DB's own `DATABASE_URL` user row instead of `unresolved_reference`.
evidence: mutation probe above; `refScopeFixture`'s `fresh` has no `User` map.
fix: add a row to `TestResolveRefsTable`: `fresh` with `User: {"DATABASE_URL": "user-url", "PGPASSWORD": "x"}` → both `unresolved_reference`.

[STAFF-2] severity: low
where: control-plane-go/internal/workflows/refs.go:71-73
problem: the "URL-escaped form" of the password added to the scrub list uses `url.UserPassword(...).String()`, but the published URL escapes with `published.escapeUserinfo` (every byte outside unreserved). They differ for `$ & + , ; =` (Go leaves these sub-delims unescaped in userinfo), so for such a password the form actually inside the URL is not in the list. No exposure with generated passwords today (`secrets.RandomPassword` is base64url, escape is identity) and the whole URL value is scrubbed anyway; it matters only for a Node-era or owner-set password printed as a URL fragment.
evidence: `published.go:155` vs `refs.go:71`.
fix: export the escaper (`published.EscapeUserinfo`) and use it here, so the scrub form is by construction the one in the URL; add a test row with `a$b+c;d`.

[STAFF-3] severity: low
where: cp-ui/src/lib/references.ts:11 vs control-plane-go/internal/refs/refs.go:29
problem: `\s` differs: Go RE2 `\s` is `[\t\n\f\r ]`; JS `\s` adds `\v`, NBSP, U+2028/2029, U+3000 etc. `${{\u00a0db.X}}` is a reference in the UI (hint "resolves …", autocomplete) but literal text at deploy. Also the Go row `$${{db.X}}` has no TS mirror.
evidence: the two patterns; check:logic has no whitespace-class row.
fix: spell the class out in TS (`[\t\n\f\r ]`) or in both (`[ \t]`, values are one line); add the NBSP and `$${{` rows to both tables.

[STAFF-4] severity: low
where: control-plane-go/internal/workflows/refs.go (deployEnv), .claude/CLAUDE.md "Reference variables"
problem: behaviour change for existing rows: any value already holding a well-formed `${{ns.KEY}}` (a GitHub Actions template such as `${{ secrets.TOKEN }}` kept as a value, or a Node-era literal) now fails the service's next deploy with `unknown_reference`, and there is no escape syntax. Acceptable (Railway has the same grammar), but it is not written anywhere.
evidence: grammar matches `${{ secrets.TOKEN }}` (namespace `secrets`).
fix: one sentence in CLAUDE.md and in `REFERENCES_HELP` ("a value that looks like a reference is always resolved; there is no escape"). Optional: a read-only count of existing rows matching the grammar before the gate (Verifier, dev DB read-only).

[STAFF-5] severity: low
where: cp-ui/src/components/ReferenceInput.tsx:57-61, 75-77
problem: combobox a11y: (i) `Tab` is `preventDefault`ed whenever the list is open, and picking a namespace reopens the list at the key stage, so a keyboard user cannot Tab out of the field after typing `${{` until a full reference is inserted or Escape is pressed (APG: Tab may accept but should not trap focus); (ii) `aria-controls` names the listbox id while the listbox is not rendered.
fix: on Tab, accept only when the item is `complete` (or accept without `preventDefault`), else let focus move; set `aria-controls` only when `open`.

[STAFF-6] severity: low
where: cp-ui/src/pages/ProjectCanvasPage.tsx `acceptSuggestion`
problem: one click POSTs `/services/:id/env`, an upsert: if the owner set that key between the connection and the click (another tab, the Variables tab), it is overwritten silently. The server's "already has the key" check ran at connect time only.
fix: cheap guard: read the service's env keys (masked list) before the POST and drop the suggestion when the key now exists; or accept as a known limitation (Product's call).

[STAFF-7] severity: info
where: control-plane-go/internal/api/projectvars.go `getProjectReferences`
problem: one `EnvMap` query per live service, loading ciphertexts only to read keys. Fine at current project sizes.
fix: optional later: a keys-only store call (`EnvKeysByProject`) in one query.

[STAFF-8] severity: info
where: refs.go `deployEnv` (called by BuildImage, PreDeploy, RunContainer)
problem: each activity resolves again, so a referenced value changed mid-deploy gives the build and the container different values, and a target deleted mid-deploy fails RunContainer after a successful build. Both fail or converge cleanly (before the route switch; warnings deduplicated by the store). By design ("values never leave the activity"); noting it so nobody "fixes" it by passing resolved values through workflow inputs.
fix: none; optionally one comment line on `deployEnv`.

## Rulings on the Engineer's deviations
1. TDD (grammar and pure resolver written with their tests): accepted. The activity/API/store tests bite (mutation probes), except STAFF-1.
2. `ReservedEnvKey` not applied to shared keys: accepted. It is per service type; a shared value reaches a service only through a service variable whose key is checked there, and the value is substituted under that key. The CTO should note this as the reading of ruling 5 ("ReservedEnvKey" there is satisfied by the check on the consuming service's key). `INFRAPILOT_*` is refused (tested).
3. Helpers in `projectvars.go`, new `VariablesTab.tsx`: accepted (canvas.go calls them; the tab extraction shrinks `ServiceDetailsPanel`).
4. `GET /projects/{id}/references`: accepted. Owner-checked, names and sources only, one request for autocomplete; its source precedence matches the worker's.
5. Suggestions carry `serviceId`/`serviceName` and work in either drag direction: accepted (additive fields; the UI needs the target).
6. Referenced DB password scrubbed whenever the DB is referenced: accepted and required (a URL carries it inside a larger value); see STAFF-2 for the escape form.
7. No workflow-shape change: verified (no workflow file changed; resolution only in activities; replay tests pass).
8. Detect preview does not resolve references: accepted, documented. Consequence to keep in mind: a `RAILPACK_*` variable whose value is a reference previews with the literal text.

## Rulings on the open questions
1. Target's deployment-specific system variables (`INFRAPILOT_DEPLOYMENT_ID`, git vars): keep `unknown_reference`. A reference resolves when the consumer deploys; "the target's latest deployment" is racy and not what Railway's per-deploy values mean. Backlog only if a user asks.
2. Malformed `${{…}}` (e.g. `${{db}}`): add a UI hint only (cheap: `checkRefs` can flag a `${{` not covered by a well-formed reference: "This is not a reference and is used as written."). No deploy-time warning: it would also fire on legitimate literal text. Optional in the fix round.
3. P2-4 SEC-1 interplay: accepted as a known narrow window. Generated passwords are created by a deployment that has already left `queued`, so `EnsureCredentials` never replaces them later; only a Node-era or owner-set row with no deployment ever past `queued` can be replaced after an app resolved it. Record in backlog (owner Security); a later fix can make the resolver treat such a password as absent (the `replaceUnusedPassword` predicate).
4. Variables tab not refreshed after a canvas suggestion: low UX; fix in the fix round if cheap (bump a key or refetch when the suggestion's `serviceId` is the open panel's), else backlog.

## Fix round (recommended, none blocking)
- Required before the gate: STAFF-1 (one table row), STAFF-3 (parity), STAFF-4 (doc sentence).
- Optional: STAFF-2, STAFF-5, STAFF-6, open question 2 and 4.

RESULT: APPROVE (low: 6, info: 2; none blocking. STAFF-1, STAFF-3 and STAFF-4 should land in the fix round before the Part 2 gate.)
