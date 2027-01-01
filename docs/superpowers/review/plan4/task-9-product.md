# Plan 4 Task 9 Product review: listening-port discovery

Reviewer: Product. Commits `8585bfb` (squashed into `92c9811`), `0102400`. Read-only review of the task text, the Engineer record (`task-9.md`), `WaitHealthy`/`discovered`/`healthError` (`internal/workflows/activities.go` 870-968) and the Task 8 Product review (D2/PROD-1).

No API response, status code or UI file changes in this task (`warnings` reaches the API in Task 11 and the UI in Task 12). Users will notice two things: the discovery warning, which is stored per deployment and cannot be reworded later, and the health-check failure text, which is not stored today (`MarkFailed` keeps no reason; the text lives in the workflow error and the worker log) and becomes tenant-visible only when Task 10 writes it as an `[error]` line. So the warning must be final now; the failure text must be final before Task 10 ships.

## Railway comparison

Railway does not discover ports. An app that ignores `PORT` gets "Application failed to respond", and the user has to find the port themselves and set a target port or a `PORT` variable. Discovery turns the most common first-deploy failure into a working deploy with a warning. That is the feature; the texts should make the user feel the platform did something smart and tell them how to make it stick.

## Decisions

### D1. Discovery warning wording: change it now (PROD-1)
Built: `App listens on port 80, not $PORT (8080); routed to 80. Set Target port to 80 in Settings to silence this.`

Two problems:
- It does not match Task 8's stored sentence, which writes the variable as `PORT=8080` ("the app was given PORT=8080"). R1 shows both on one deployment, so the two forms sit next to each other. `$PORT (8080)` is shell notation and reads like a template that was not filled in.
- "to silence this" suggests the warning is noise. Setting the target port has a real benefit: the next deploy does not wait about 10 s for discovery, and it keeps working if the app later opens a second port (then discovery would fail with "choose one").

Use:

> `App listens on port 80, not on PORT=8080; traffic was routed to 80. Set Target port to 80 in Settings to make this permanent.`

Ports and fixed words only, as now. Update the `TestWaitHealthyDiscovery` / `TestDeployRoutesToTheDiscoveredPort` rows and the `.claude/CLAUDE.md` paragraph. No stored rows exist outside throwaway stacks, so the change is free now and impossible later.

### D2. Two warnings on one deploy (R1): accepted
For `nginx:alpine` the deployment shows Task 8's EXPOSE warning, then the discovery warning. In insertion order they read as "why" then "what happened", and both point at the same action (Target port 80). Do not suppress the first one: that would need a store delete inside `WaitHealthy` for no user gain. Task 12 shows them as stored, amber, in insertion order (Task 8 D2), no paraphrase and no merging.

### D3. needs-CTO 1, loopback ports in the failure text: show the exact address (PROD-2)
From a user's view this is the most valuable line the feature can produce. "Bound to localhost" is the most common reason a first deploy fails: uvicorn and Flask default to `127.0.0.1`, as do Vite/CRA dev servers and many Go and Rails samples. Seeing `the app listens on 127.0.0.1:8000` confirms the app did start, and says exactly what to change. The generic hint does neither, and today it also fires when nothing listens at all (the app crashed or is still starting), where "a server bound to localhost cannot be reached" points the user the wrong way.

Product asks for the conservative alternative from the record: `ListeningPorts` (or the parser) also returns loopback LISTEN sockets separately, excluding Docker's DNS on `127.0.0.11`, and they are never used for routing or discovery. The failure text becomes, for the three cases:
- only loopback: `health check failed: nothing answered on port 8080 within 40s; the app listens only on 127.0.0.1:8000, which cannot be reached from outside the container. Listen on 0.0.0.0, port 8080 from the PORT variable.` (IPv6 written `[::1]:8000`; at most a few addresses, then "and N more".)
- nothing at all: `health check failed: nothing answered on port 8080 within 40s; nothing is listening. The app may have exited or still be starting; check the deploy logs. It must listen on 0.0.0.0, port 8080 from the PORT variable.`
- reachable and loopback both present: the reachable list as now; loopback addresses may be appended, not required.

Where: a Task 9 fix round is preferred (the parser and its tests are here). If the CTO defers it, it is a hard carry-forward to Task 10, before the `[error]` line makes the text visible. Still ports, addresses and fixed words only; the addresses come from `/proc/net/tcp`, never from env.

### D4. Other failure-text details (PROD-3, same deadline as D3)
- `listening ports: unknown` tells the user nothing. The usual cause is a container that already exited (`--network container:` cannot join a stopped container). Use `; could not read the app's ports (the container may have stopped; check the deploy logs)`.
- Port lists: write `3000, 4000`, not Go's `[3000 4000]`.
- `(set Target port in Settings to choose one)` is good; keep it. With a single reachable port that did not answer the probe (the `[3000]` row), add `; port 3000 is open but did not answer` so the line does not look like a contradiction.
- The non-`ErrNoAnswer` branch keeps the docker error "for the operator". That is fine in the worker log, but Task 10 must not put that variant into the tenant `[error]` line (Task 7 PROD-1 rule: `[error]` lines are fixed text). Task 10 uses `health check failed: the health probe could not run (an Infra Pilot problem, not your app); try deploying again` for it.

### D5. needs-CTO 3, rediscover every deploy vs auto-save: keep rediscovery, no auto-save
Users expect their settings to change only when they change them. An auto-saved `targetPort` would:
- appear in Settings with no explanation, and be wrong after the user fixes the app to read `PORT` (it would then get `PORT=80` forever without knowing why);
- compete with the repo config file's precedence and with the owner's own edits (Task 11 STAFF-4).

The warning on every such deploy is correct: it is per deployment, and the condition still holds. The cost (about 10 s per deploy) is the nudge. Task 12 should add an explicit one-click action on the warning, a "Set Target port to 80" button that sends `PATCH /services/:id/settings {targetPort: 80}`. That is the better-than-Railway finish with the user's consent. The UI may read the port from the fixed stored sentence (`^App listens on port (\d+),`), because the text is now frozen by D1. If that adds too much to Task 12, it goes to the backlog, not away.

### D6. needs-CTO 2, discovery for `image` services: agree
That is the intended rescue for a pulled image with no EXPOSE. No Product change.

## Findings

```
[PROD-1] severity: medium
where: WaitHealthy discovered (activities.go:931), deployment "warnings"
problem: "$PORT (8080)" does not match Task 8's stored "PORT=8080", and "to silence this" undersells the action. Stored per deployment, so it cannot be reworded later.
evidence: real check R1: both warnings side by side with the two notations
fix: D1 wording in this task; update the test rows and the CLAUDE.md paragraph.
```

```
[PROD-2] severity: medium (this task's fix round preferred; else a hard carry-forward to Task 10)
where: healthError (activities.go:947), ParseProcNetTCP / ListeningPorts
problem: the commonest first-deploy failure (bound to 127.0.0.1) gets a generic hint, and the same hint is shown when nothing listens at all, which misleads.
evidence: real check R4: "listening ports: none (… a server bound to localhost cannot be reached)" for uvicorn on 127.0.0.1:8000
fix: return loopback sockets separately (excluding 127.0.0.11), never route to them; D3 texts.
```

```
[PROD-3] severity: low (same deadline as PROD-2)
where: healthError
problem: "unknown" gives no lead; "[3000 4000]" is Go syntax; a single silent listed port reads as a contradiction.
fix: D4 texts. Task 10 never puts the docker-error variant into an [error] line.
```

```
[PROD-4] severity: low (carry-forward to Task 12, backlog if it does not fit)
where: deployment view, warnings
problem: the warning asks the user to go to Settings and type the port the platform already knows.
fix: a "Set Target port to <p>" button on the discovery warning (explicit PATCH), D5.
```

## What Task 10 and Task 12 must carry

- **Task 10** (`[error]` line, STAFF-1 b): a health-check failure writes one `[error]` line with the D3/D4 text (ports, loopback addresses and fixed words only; never an env value, never the docker error). If PROD-2 was deferred, Task 10 builds it first.
- **Task 12**:
  - warnings amber, insertion order, text as stored (both the EXPOSE and discovery warnings can appear together);
  - a failed deployment's Logs view shows the last `[error]` line (CTO-4), so the health text is the summary the user sees;
  - the PROD-4 button;
  - Target port help text (Task 8 D4/PROD-4) gets one more sentence: "If your app listens on another port, Infra Pilot finds it and routes there, with a warning; set Target port to skip the search."

## Release-note line (Part 1 gate, `release-note-plan4.md`)

- "If your app ignores `PORT` and listens on one other port, Infra Pilot finds that port and routes traffic to it, with a warning on the deployment. Set Target port in Settings to make it permanent. If the app listens only on localhost, the failed deployment tells you which address to change."

RESULT: CHANGES REQUESTED (PROD-1 wording in this task; PROD-2/3 in this task's fix round or, if the CTO defers them, hard carry-forwards to Task 10; PROD-4 to Task 12)
