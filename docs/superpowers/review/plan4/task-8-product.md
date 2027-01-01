# Plan 4 Task 8 Product review: `PORT` injection and target port

Reviewer: Product. Commits `408200a` (squashed into `9b081a0`) (warning cap) and `a1d4113` (squashed into `9b081a0`) (PORT injection). Read-only review of the task text, the Engineer record (`task-8.md`), `RunContainer` (`internal/workflows/activities.go` 733-830) and Railway's documented behaviour.

No API response, status code or UI file changes in this task (`warnings` reaches the API in Task 11 and the UI in Task 12), so there is no UI contract to break and no UI walk-through. What users will notice is new-service behaviour and the warning text, which is stored in the deployment row and cannot be reworded later.

## Railway comparison

- Railway injects `PORT` at runtime and tells apps to listen on `0.0.0.0:$PORT` ("Railway automatically injects", docs "Application failed to respond"). In practice the value is 8080: Railway's own answers say "process.env.PORT is set to 8080 by Railway".
- A `PORT` variable set by the owner replaces the injected one. Railway's advice for an app on a fixed port is "set PORT to 3000 in your variables, or change your target port".
- Railway's target port belongs to the domain. It does not change `PORT`. If it does not match where the app listens, the result is "Application failed to respond".
- Railpack images (Caddy for SPAs, the Python/Node start commands) read `$PORT`, and Railpack images have no EXPOSE (Task 5 OBS-1).

## Decisions

### D1. Default 8080: approved
It matches Railway, so guides and Railpack images written for Railway work unchanged. D1 of the real check shows a FastAPI app with no settings answering on 8080, which closes Task 5 OBS-1. `DEFAULT_CONTAINER_PORT` (3080) staying legacy-only is right. Owner `PORT` > nothing, and target port > owner `PORT` for routing, is correct.

One difference from Railway that we keep on purpose: with a target port set, we also inject `PORT=<target>` (unless the owner set `PORT`). That is friendlier than Railway, because an app that reads `PORT` and an app on a fixed port both work with a single setting.

### D2. Exposed-port warning wording (needs-CTO 4, OBS-A): change it now
Today's text, "Image exposes 3000 but the app was told PORT=8080.", reads like an error in the common case where the app does read `PORT` (D2 of the real check: `serve` worked). It also does not tell the user what to do. The text is stored per deployment, so a later rewording would leave old rows with the old sentence. Fix it in this task:

> `Image declares port 3000 (EXPOSE); the app was given PORT=8080. This is fine if the app reads PORT. If it does not answer, set Target port to 3000 in Settings.`

Keep the rules: ports and fixed wording only, never an env value. The text stays well under 500 characters. Update the test row that asserts the text.

Task 9 note: when port discovery reroutes, it records its own warning ("App listens on <p> ..."), so a deployment can show both. That is acceptable: the first says why, the second says what happened. Task 12 shows warnings in insertion order and does not style them red (amber, like hints).

### D3. Legacy `docker` keeps `NODE_ENV=production` (needs-CTO 1): agree with the Engineer
Existing services must not change on their next deploy. The plan line "Legacy types keep today's behaviour" outranks "legacy JS types". The change happens at conversion instead, so Task 13 must state it (PROD-2).

### D4. Legacy types ignore `targetPort` (needs-CTO 2): refuse it, do not silently ignore it
A setting that saves and then does nothing is the worst option. Honouring it now would add a new behaviour to code that Task 13 deletes.
- Task 11: `PATCH /services/:id/settings` with a non-null `targetPort` on a `docker`/`nodejs`/`nextjs`/`react` service returns 400 `invalid_settings`, `field: "targetPort"`, message `target port applies only to auto-detected services; switch this service to auto-detect first`. `null` (clear) is always accepted.
- Task 12: on legacy services the Target port field is shown disabled, with the note "Available after switching to auto-detect", next to the legacy banner.

### D5. Invalid owner `PORT` while a target port is set (needs-CTO 3): accept as built
The app receives the owner's value verbatim, which is what the owner wrote, and routing uses the target port. Railway also does not validate the variable. No change.

### D6. `invalid_port_variable` text: approved, plus a UI sentence and an earlier check
The worker message `invalid_port_variable: the PORT variable must be a whole number from 1 to 65535` is clear and does not echo the value. Task 12 `lib/errors.ts` (matching on the prefix, per Task 5 PROD-2):

> `The PORT variable must be a whole number from 1 to 65535. Fix it under Variables, or delete it to use the default (8080).`

Better still is to catch it when the variable is saved, not at deploy time (PROD-3).

## Findings

```
[PROD-1] severity: medium
where: RunContainer warnExposedPort (activities.go:826), deployment "warnings"
problem: The warning reads as a failure when the app works, and gives no action. It is persisted per deployment, so it cannot be reworded later.
evidence: real check D2, deployed and HTTP 200, warnings ["Image exposes 3000 but the app was told PORT=8080."]
fix: use the D2 wording in this task, and update the TestRunContainerPort rows.
```

```
[PROD-2] severity: medium (carry-forward to Task 13)
where: cmd/migrate convert-services, POST /services/:id/convert, for legacy `docker` services
problem: Converting `docker` → `app` + builder=dockerfile changes two things silently. (a) The port: today it is the lowest EXPOSE (else 3080); after conversion it is PORT=8080 and routing goes to 8080, so a Dockerfile app on a fixed port that ignores PORT stops answering (only Task 9's discovery would rescue it, with a warning). (b) NODE_ENV=production is no longer added. The plan says the proposed settings "keep today's behaviour where Railpack differs", but it only lists builder=dockerfile.
fix: the dry run proposes targetPort = the image's EXPOSEd port when the last deployed image EXPOSEs exactly one port, and otherwise lists "no EXPOSE: the app will get PORT=8080" as a note. It also prints "NODE_ENV=production will no longer be set; add it under Variables if your app needs it" for converted `docker` services, and the convert banner/card shows both lines. The nodejs/nextjs/react rows keep targetPort unset, as planned (Railpack gets PORT and node keeps NODE_ENV).
```

```
[PROD-3] severity: low (carry-forward to Task 11)
where: POST /services/:id/env
problem: A bad PORT (e.g. "abc") is accepted when saved and fails only at deploy, as a non-retryable error.
fix: for app/image services, key PORT with a value that is not 1..65535 (same parsePort rule) → 400 invalid_port_variable. Legacy types are not checked (they pass PORT through untouched). The deploy-time check stays as the backstop (repo files and old rows).
```

```
[PROD-4] severity: low (carry-forward to Task 12)
where: Settings → Deploy → Target port; Variables tab
problem: The new PORT/NODE_ENV rules are invisible without help text.
fix: the help text below.
```

## Task 12 help text (required)

- **Target port** field:
  "The port Infra Pilot sends traffic to. Leave empty and your app gets a `PORT` variable (8080, or your own `PORT` if you set one); listen on `0.0.0.0:$PORT`. Set a target port if your app always listens on a fixed port: traffic goes there, and `PORT` is set to the same number unless you set your own."
  - Legacy services: the field is disabled, with "Available after switching to auto-detect."
- **Variables** tab, one line under the list:
  "`PORT` is set for you (8080 or the target port); add your own `PORT` to change it. Node apps built by Railpack also get `NODE_ENV=production`; Dockerfile builds do not, so set it here or in your Dockerfile."
  - Legacy services: "This service is built with the old Node/Next/React builder: it gets `NODE_ENV=production` and no `PORT`; it listens on the port its image EXPOSEs (else 3080)."
- **Deployment warnings**: amber, with the text as stored; no extra paraphrase.

## Release-note lines (Part 1 gate, `release-note-plan4.md`)

- "New services get a `PORT` variable (8080 by default), as on Railway. Listen on `0.0.0.0:$PORT`, or set a Target port in Settings."
- "Node apps built automatically get `NODE_ENV=production`. Apps built from your own Dockerfile do not: set it in the Dockerfile or under Variables."
- "Existing Node/Next/React/Docker services are unchanged until you switch them to auto-detect."

## Not a Product concern
OBS-B (a buildx create race on a fresh builder) is an engineering item and does not affect users after the first build. The warnings cap of 20 with dedupe is fine from a user view.

RESULT: CHANGES REQUESTED (PROD-1 only, a wording change in this task; PROD-2..4 are carry-forwards into Tasks 11-13)
