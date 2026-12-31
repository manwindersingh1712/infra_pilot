# Plan 4 Part 1 gate: Product review

Reviewer: Product (`docs/superpowers/agents/product.md`). Branch `go-migration` at `9e379c6`. Read-only except this file and `docs/superpowers/release-note-plan4.md` (written for this gate). Nothing committed.

Inputs: the plan's Goal, Railway parity table and Task 13 (`plans/2026-10-11-go-plan4-railway.md`); the Engineer record `review/plan4/task-13.md` (Steps 1 to 5, incl. the real dev dry run, apply and redeploys); my Task 5 to 13-step1 product reviews; `.claude/CLAUDE.md`; `cp-ui/src/lib/{convert,errors,serviceActions}.ts`, `components/{ConvertBanner,NewServiceMenu,ServiceSettingsTab,ServiceDetailsPanel}.tsx`; `control-plane-go/internal/convert/convert.go`, `internal/config/config.go`, `migrations/00005_railway.sql`, `internal/workflows/deploy.go` (GetVersion names), `internal/worker/build/buildsecrets.go`.

No browser walk by Product. The banner after fix round 1 and after Step 5 has not been walked in a browser (`task-13.md`); the fixture walk is the Verifier's at this gate.

## 1. Part 1 goals: met or not

| Goal (plan Goal / parity table, Part 1 rows) | Status | Evidence / gap |
|---|---|---|
| Give it a repo in any language and it deploys: Dockerfile if present, else Railpack | Met in code; **fixture walk pending** (Verifier, this gate) | Tasks 4/5; Step 5 sends every build through Detect. Real dev: 5 converted services built with their Dockerfile and serve 200. A Railpack redeploy of a converted service was not done on the dev stack (throwaway stack only in Step 1). |
| Railway settings: root dir, build/start/pre-deploy, healthcheck, restart policy, target port | Met | Settings tab (Task 12), PATCH incl. repository and branch (Task 11 PROD-1 landed). |
| Config as code (`infrapilot.json`, `railway.json`, `railway.toml`; repo wins) | Met | Locked fields with origin file (Task 12). Gap: out-of-range values fail instead of clamp (backlog D7), in Known gaps. |
| `PORT` injection (8080) | Met | Task 8. |
| Listening-port discovery with a warning (better than Railway) | Met, and proven on real data | All 5 converted dev services were routed to 80 by discovery, each with the two warnings and the Set Target port button. |
| Live build logs | Met in development; **summary only in production** | `BUILD_LOGS` gate (FS-6). Known gap in the note. |
| Detect preview before the first deploy | Met | New menu detect card; Settings preview. |
| Plain-English failure hints; reason visible in the app | Met | `[error]` line at the top of the logs, `errors.ts` sentences; closes the Plan 3 "failure shows only `failed`" gap (PROD-F1) in both modes. Fast `repo_unreachable` instead of 6 min of retries. |
| Build-time variables (as secrets) | Met, with a documented difference from Railway | `ARG KEY` stays empty; prepare deny-list. Both in the note. |
| Existing services converted, old generators removed | Met on the dev stack | Dry run 5 clean / 1 problem (repo gone), user approved, applied, redeployed: four services went from 404 (no route) to 200, the live one stayed 200 with the same content type. 1 legacy `docker` left, accepted. Generators removed in `9e379c6`. |
| Nothing regresses vs Node | Met, with accepted behaviour changes | JS types replaced by auto-detect for new services; restart default `unless-stopped` → `on-failure:10` (note + backlog PROD-4 "crashed" state); converted services lose `NODE_ENV=production` (shown in "What changes"). Private repos: unsupported since Plan 3, unchanged. |
| "Coming soon" items labelled, not broken | Met | Docker image, Empty service, PostgreSQL, MySQL in the New menu (disabled, "Coming soon"); Private domain in Networking. Listed in Known gaps. |

Release note: written (`docs/superpowers/release-note-plan4.md`). The Task 8 line "Existing Node/Next/React/Docker services are unchanged until you switch them" and the Task 11 line "Existing services keep working" are **no longer true after Step 5** for JS types; the note replaces them with "Node.js / Next.js / React services must be switched before they can deploy again" and an operator step "convert legacy services right after the upgrade". Everything else is taken from the per-task drafts and checked against `.claude/CLAUDE.md` and the code (migration columns, GetVersion names, `BUILD_LOGS` refusal, Railpack env, convert flags and exit code, `cp.stack` sweep).

## 2. Step 5 sentence and the JS banner

```
[PROD-G1] severity: medium (strings; exposure today: zero live JS rows)
where: cp-ui/src/lib/convert.ts CONVERT_BANNER_JS and CONVERT_FAILED_NOTE
problem: since Step 5 a nodejs/nextjs/react service cannot deploy at all, but
  - the banner reads as an optional upgrade: "Built with the old Node/Next/React builder. Switch to auto-detect to get Railpack builds, build-time variables and the new settings."
  - CONVERT_FAILED_NOTE promises "the service keeps building with the old builder until then", which is false for JS types (still true for docker).
fix (final texts):
  CONVERT_BANNER_JS: "This service uses the old Node/Next/React builder, which has been removed. It cannot deploy until you switch it to auto-detect. Switching shows the build first and does not redeploy."
  CONVERT_FAILED_NOTE for JS types (new constant; docker keeps the current text):
    "Fix the repository or Settings and try again. Until then this service cannot deploy; the running version keeps serving."
  Update the check:logic assertions. Gate fix round (strings only) or, if the CTO prefers, the first Part 2 task; not a blocker given zero live rows.
```

```
[PROD-G2] severity: low (wording)
where: internal/workflows/activities.go failureLines (builder_removed) and cp-ui/src/lib/errors.ts builder_removed
problem: "Switch it to auto-detect (Switch to auto-detect on the service), then deploy again." repeats itself. The errors.ts text differs (no parenthesis).
fix: one text in both places:
  "This service uses the old Node/Next/React builder, which has been removed. Click Switch to auto-detect on the service, then deploy again."
  The [error] line keeps the " [builder_removed]" tag. Update the CLAUDE.md quote and the test rows.
```

```
[PROD-G3] severity: low (backlog)
where: POST /services/:id/deploy; ServiceDetailsPanel triggerDeploy
problem: Deploy on a JS legacy row queues a deployment that is certain to fail in the worker (non-retryable, so it is fast and the reason shows). A failed row is added to the history for nothing.
fix: backlog (owner Engineer): answer 409 builder_removed at POST /deploy for nodejs/nextjs/react (the UI already has the sentence) and/or hide Deploy behind the banner for those types. Not needed for this gate.
```

```
[PROD-G4] severity: low
where: internal/convert/convert.go Propose (docker, LegacyImagePorts absent)
problem: "Your image declares no single port …" is also shown when the last image's ports are unknown (never deployed, image gone, inspect failed). On the real dev run all 3 docker services got this line, yet each image EXPOSEs 80 (their redeploys warn "image EXPOSEs 80"). Outcome was fine thanks to discovery, but no Target port was proposed and the line was wrong.
fix: backlog: a separate line for unknown: "Infra Pilot could not read your last image's port: the app will get PORT=8080 (Infra Pilot finds the port it listens on and warns if the app ignores PORT)." Optional: after the first deploy, suggest Set Target port (already offered by the warning button).
```

```
[PROD-G5] severity: low (user action, dev stack)
where: the 5 converted dev services
problem: every deploy of these services will carry the two port warnings until Target port is set.
fix: the owners click Set Target port (80) on each converted service's warning; no code change.
```

```
[PROD-G6] severity: low (docs)
where: docs/superpowers/runbook/prod-compose.md
problem: the convert-services procedure is documented only in .claude/CLAUDE.md; a self-hoster upgrading reads the runbook.
fix: add an "Upgrading to Plan 4" subsection to the runbook (the 5 steps in the release note's operator item 6, plus "JS services cannot deploy until converted"). Gate fix round or Part 2 Task 1.
```

## 3. Checklist (brief §Check)

1. UI contract: no response shape changed at Step 5; `builder_removed` is in `errors.ts` and `KNOWN_CODE_TAGS`. OK.
2. Flows end to end: not walked by Product. Condition: the Verifier's gate walk covers create from repo → detect card → deploy → Build/Deploy logs, Settings save, Set Target port, env vars, delete, and the convert banner for a `docker` row and a JS row (the JS row's Deploy must show the `builder_removed` reason at the top of its logs).
3. Behaviour changes explained: restart policy, NODE_ENV, PORT, JS types needing conversion, production summary logs, `ARG` empty: all in the release note.
4. Errors human-readable: yes; G1/G2 are wording.
5. No regression vs Node: none found beyond the accepted changes above.

## Verdict

**GO WITH NOTES.** Every Part 1 user-facing goal is met in code, and the conversion is proven on the real dev data. Conditions: the Verifier's fixture and banner walk passes at this gate. Notes: PROD-G1 (JS banner and failed note, strings) should land in the gate fix round; G2 to G6 are low (fix round if cheap, else backlog / runbook).

RESULT: APPROVE (with PROD-G1 recommended for the gate fix round)
