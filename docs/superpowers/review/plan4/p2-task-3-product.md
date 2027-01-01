# Plan 4 P2-3 (private networking, `<slug>.internal`): Product review

Commit: `55d27f5` (squashed; pre-squash `45a198a`). Reviewer: Product (code review; the browser walk is the Verifier's). Read-only.

Scope: `cp-ui/src/components/ServiceSettingsTab.tsx` (Networking row), `cp-ui/src/lib/serviceName.ts` (`renameNote` idle text), `scripts/check-api-logic.ts`, the Engineer record (`p2-task-3.md`, open question 2), consistency with "2026-12-31 Plan 4 P2-1 rulings (CTO)".

## UI contract
No API response shape changes in this commit. The row reads `slug` from `GET /services` (`getService`), already in the contract since P2-1. `BuildInput` gains optional fields (worker-internal). Nothing in `cp-ui/src` breaks.

## What reads well
- The Networking row text "Other services in this project reach it at this name, on the port the app listens on. Not reachable from outside the project." is plain, true (other projects' networks cannot resolve it; the integration test proves it) and answers the two questions users ask (who can reach it, on which port). Approved as written.
- `renameNote` idle text "Other services in this project reach this one at `<slug>.internal`. The private domain follows the name: a rename changes it on the next deploy." keeps the P2-1 ruling 3/4 vocabulary ("private domain", "on the next deploy", backticked domain) and the change/keep/success lines are untouched. Consistent with `nameTakenMessage`, `renamedMessage` and the `svc.internal` line.
- PROD-5 (P2-1 ruling 5) is closed: "Private domain: Coming soon." is gone and the domain is live.

## Findings

[PROD-1] severity: medium
where: Settings > Networking "Private domain" row (`ServiceSettingsTab.tsx:365-375`) and the Name help (`serviceName.ts` `renameNote` idle branch). Engineer open question 2.
problem: The row states, unconditionally, that other services reach the service at `<slug>.internal`. That is false in three cases a user can be in: (a) a service last deployed before P2-3 (no alias until its next deploy; on an upgrade that is every running service), (b) a service never deployed, (c) a service renamed since its last deploy (the running container still answers only the old domain). A user who copies the domain into another service's variables gets a DNS failure with no hint why. The UI cannot tell (a) apart from a current deployment (no field says which alias the live container holds), so the sentence must be true in all cases rather than conditional.
evidence: code reading; Engineer record "A service deployed before P2-3 has no `<slug>.internal` until its next deploy; the UI row does not say so".
fix (decision: yes, say so; exact wording): keep the existing sentence and add a second muted line under it, always shown, in the Networking row:
"Active once the service is deployed under this name. If it was last deployed before private domains were added, or renamed since, deploy it again."
No date, no version number. The Name help idle text stays as it is (it already says "on the next deploy"). A per-service accurate state ("live" / "after next deploy") would need the API to expose the deployed alias; not worth it for a one-time upgrade effect (P2-5 can revisit if it publishes the domain in variables). Release note (below) carries the rest.

[PROD-2] severity: low
where: `ServiceSettingsTab.tsx` Networking row vs `NameSection`
problem: After a rename in the same panel the Name help and success line show the new domain ("becomes `api.internal` on the next deploy; until then … keeps `web.internal`"), but the Networking row keeps showing `web.internal` (it reads `loaded.slug`, refetched only on a settings Save, a type change or a panel remount). Then, after a Save of any unrelated setting or reopening the panel, the row flips to `api.internal` although nothing was deployed. The row's value changes at moments unrelated to what the user did.
evidence: `loaded` is set only by the `getService` effect (deps `projectId, service.id, service.serviceType`) and by `save()`; `onRenamed` does not refetch.
fix: have the row read the same slug as `NameSection` (lift `saved.slug` up, or have `onRenamed` update `loaded.slug`) so both always show the stored slug; with PROD-1's second line the row stays truthful. Optional: while the stored slug differs from the one loaded at panel open, show "`<new>.internal` (after the next deploy)".

[PROD-3] severity: low (carry to P2-5)
where: managed databases (Settings has no Networking row; Connect tab `connectionHost` → `svc-<id>`)
problem: For a Redis/Mongo service the Settings Name help says other services reach it at `redis.internal`, while the Connect tab's connection string uses `svc-<id>`. Both work after a deploy, but two different hostnames for the same database in two tabs reads as inconsistent.
fix: P2-5 (already planned) moves the Connect host and published variables to `<slug>.internal`. No change in P2-3; the P2-5 Product review checks it.

[PROD-4] severity: low (optional)
where: Networking row
problem: "on the port the app listens on" makes the user work out the port. Railway shows the port next to the private domain.
fix (optional, later): when `targetPort` is set show `<slug>.internal:<targetPort>`; otherwise keep the sentence. Not required for this task.

## Release-note lines
- "Services in a project can now reach each other at `<name>.internal` (shown in Settings > Networking). Services already running before this update get their private domain on their next deploy; the old `svc-<id>` host keeps working."
- "Renaming a service changes its private domain on the next deploy."

## Verdict
PROD-1 is a one-line UI text addition with exact wording above; PROD-2 is a small state fix. Neither blocks the backend; both should land in the P2-3 fix round before the gate.

RESULT: CHANGES REQUESTED (PROD-1 required, PROD-2 recommended in the same fix round; PROD-3 carried to P2-5; PROD-4 optional)
