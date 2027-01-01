# Plan 4 Task 6: Product review (`5f8c9b0` (squashed into `e511293`), Part B deviations 3 and 6, build-time docs)

Reviewer: Product (`docs/superpowers/agents/product.md`). Read-only: no code changed. Inputs: the plan's Task 6 and Task 12 text, `review/plan4/task-6.md`, `runbook/prod-compose.md` "Build-time variables", `internal/worker/build/buildsecrets.go`. External sources read 2026-12-30 (WebFetch): Railway's Dockerfile guide (docs.railway.com/guides/dockerfiles) and Railpack's Node provider page (railpack.com/languages/node). `docker buildx inspect cp-builder`: BuildKit v0.35.2.

## What a user can notice

Nothing yet. Task 6 changes no API or UI field, and every new message is a worker-log WARN. Users first see the effects in Task 7 (build log) and Task 12 (Variables-tab help). The UI contract holds.

## Findings

```
[PROD-1] severity: high (documentation and hint; no code change in Task 6)
where: Dockerfile builds (`docker` type now, `app` + builder=dockerfile after Task 13); runbook "Build-time variables"; Task 12 help text
problem: Railway gives service variables to Dockerfile builds as build args. Its guide says: "you must specify them in the Dockerfile using the ARG command" (example `ARG RAILWAY_SERVICE_NAME`). We pass them only as BuildKit secrets (CTO-2 ruling). That is the right security call, because build args end up in the image history and the build cache. But a Dockerfile written for Railway that does `ARG NEXT_PUBLIC_API_URL` / `ARG VITE_API_BASE` and then `RUN npm run build` builds without an error here and bakes in an empty value. Front-end apps are the most common case. The app deploys, then breaks in the browser, and nothing tells the user why. The runbook says "A plain ARG/ENV never sees the value" but never says that this differs from Railway.
evidence: Railway guide quoted above. `buildArgs` passes only `--secret id=K,env=CP_BUILD_SECRET_<n>` and `--build-arg secrets-hash=…` (task-6.md "Changes").
fix: (a) Runbook and Task 12 help: state the difference from Railway in one line and show the env= form, which is a one-line change for the user. (b) Task 7 (or Task 9's Dockerfile parse, whichever lands first): when the Dockerfile declares `ARG K` and K is one of the service's variable names, add a build hint naming the key, never the value: "`K` is a service variable, but builds get variables as secrets, not build args. Use `RUN --mount=type=secret,id=K,env=K <cmd>`." Not blocking Task 6. Keep the secrets-only design.
```

```
[PROD-2] severity: medium (decision on deviation 6)
where: `prepareDenied` / `railpackDocumentedEnv` (internal/worker/build/buildsecrets.go:79-123)
problem: Railpack's per-provider names are the knobs users reach for first. Railway and Railpack docs tell users to "set RAILPACK_NODE_VERSION" to pick a runtime version. Today they are silently skipped. Railpack reads them only at prepare time, so the user sees the wrong version, and only an invisible worker warning explains it. Railpack's Node page alone documents RAILPACK_NODE_VERSION, RAILPACK_NO_SPA, RAILPACK_SPA_OUTPUT_DIR, RAILPACK_PRUNE_DEPS, RAILPACK_NODE_NPM_INSTALL, RAILPACK_NODE_PRUNE_CMD, RAILPACK_NODE_INSTALL_PATTERNS, RAILPACK_ANGULAR_PROJECT, RAILPACK_NX_APP and RAILPACK_NODE_PLAYWRIGHT_INSTALL.
decision: Allow the documented provider names, in tiers. Security sets the value checks.
  1. Must have, for Railway parity: `RAILPACK_<PROVIDER>_VERSION` for every provider documented by the pinned Railpack (node, python, go, ruby, php, java, deno, bun, rust, elixir, …), as an exact list pinned per Railpack version like `railpackDocumentedEnv`, not a `*_VERSION` wildcard. Security condition: mise accepts version strings such as `path:/…`, `ref:…`, `prefix:…` and `sub-…`, so the value must be restricted (for example `^[0-9A-Za-z.+~^<>=*_ -]{1,64}$`, no `:` or `/`). A value that fails is skipped with the same warning.
  2. Should have: boolean or plain-name toggles that never name a path or a command: RAILPACK_NO_SPA, RAILPACK_PRUNE_DEPS, RAILPACK_NODE_PLAYWRIGHT_INSTALL, RAILPACK_ANGULAR_PROJECT. These are Security's call, and I have no objection.
  3. Keep denied: host-path names (RAILPACK_SPA_OUTPUT_DIR, RAILPACK_STATIC_FILE_ROOT, RAILPACK_PHP_ROOT_DIR, RAILPACK_NX_APP, which takes a path, RAILPACK_NODE_INSTALL_PATTERNS) and command names (RAILPACK_NODE_NPM_INSTALL, RAILPACK_NODE_PRUNE_CMD), unless Security rules that commands run only inside BuildKit, as RAILPACK_INSTALL_CMD already does. Users can set commands through Settings (Task 11/12).
timing: Not a Task 6 blocker, because there are no production users of Detect builds yet. Land tier 1 no later than Task 7, which is when the warning becomes visible, with table rows in `TestPrepareDenied`. Until then, a worker-log-only warning is acceptable.
user text (Task 7 build log, key only): "`RAILPACK_X` is not used for detection here (reserved name). The build and the container still get it." For tier 1 values that fail the check: "`RAILPACK_NODE_VERSION` has an unsupported value; set a plain version such as 22 or 3.12."
```

```
[PROD-3] severity: low (decision on deviation 3)
where: `buildArgs`, `--build-arg secrets-hash=…` on Dockerfile builds
decision: KEEP it on Dockerfile builds. Without it, changing a variable never invalidates a cached `RUN --mount=type=secret` step. A Dockerfile author can only opt in to fresh steps if the arg is passed, and documenting `ARG secrets-hash` costs one line.
conditions:
  - Task 7 Verifier: build a Dockerfile that does not declare `secrets-hash` through cp-builder (BuildKit v0.35.2) and record whether a "build-arg not consumed" warning appears. The legacy builder printed one; I could not confirm whether BuildKit does. If it appears, Task 7 rewrites that line in the build log to "Info: `secrets-hash` is passed so a Dockerfile can rebuild steps when variables change (optional `ARG secrets-hash`)." Users then see no unexplained warning.
  - Same real build, Verifier: confirm that `ARG secrets-hash` (the name has a hyphen) declared before a `RUN --mount=type=secret` step does invalidate that step when a value changes. If it does not, the runbook and the help text must drop the claim, and the arg should be Railpack-only.
```

```
[PROD-4] severity: medium (documentation)
where: runbook/prod-compose.md "Build-time variables"; Task 12 carry-forward text
problem: The runbook section is accurate and good for operators. It is not yet the text users need:
  - It does not say that Railway uses ARG (PROD-1).
  - It shows the file form first. The `env=` form is simpler and is the one most users want, and our BuildKit (v0.35.2) supports it with `# syntax=docker/dockerfile:1`.
  - It does not say that values baked into build output (NEXT_PUBLIC_*, VITE_*) end up in the image. That is expected, and users should know that what the build bakes in is public.
  - "most RAILPACK_*" in the denied list reads as a contradiction for a user who set RAILPACK_NODE_VERSION. Fix that once PROD-2 tier 1 lands.
fix: Use the Task 12 help text below. The runbook keeps its operator notes (the shared cache-mount caveat stays operator-only, as written).
```

## Task 12 Variables-tab help text (replaces the carry-forward wording)

Shown on Dockerfile and auto-detect (Railpack) services:

> Variables are available to the running service, and to builds as build secrets.
> - **Auto-detected builds (Railpack):** every build step sees them as environment variables. `RAILPACK_*` settings such as `RAILPACK_NODE_VERSION` are honoured. Names that would change the builder itself (`PATH`, `DOCKER_*`, `RAILPACK_VERBOSE`, …) are not used for detection, but the build and the service still get them.
> - **Dockerfile builds:** unlike Railway, variables are **not** build args, so `ARG KEY` stays empty. Read one in the step that needs it:
>   `RUN --mount=type=secret,id=KEY,env=KEY npm run build` (or read the file `/run/secrets/KEY`). Start the Dockerfile with `# syntax=docker/dockerfile:1`.
>   To rebuild cached steps when a variable changes, add `ARG secrets-hash` before them.
> - Values a build bakes into its output (for example `NEXT_PUBLIC_*`, `VITE_*`) end up in the image and are visible to anyone who loads the app.

Legacy Node/Next/React services show instead: "This service uses the old builder: its builds do not get your variables (the running service does). Switch to auto-detect to use variables at build time." (Task 13 provides the switch.)

Mention `ARG secrets-hash` only if PROD-3's real check confirms it works.

## Release-note lines (for `release-note-plan4.md`, Part 1 gate)

- "Your service variables are now available during builds. Auto-detected builds see them automatically. Dockerfiles read them with `RUN --mount=type=secret,id=KEY,env=KEY …` (not `ARG`, unlike Railway)."
- "Variables are passed to builds as secrets: they are never written into build arguments, the image history, or logs."

## Carry-forwards

- Task 7: the PROD-1 ARG hint; PROD-2 tier 1 if it has not landed, plus the user-visible text for the skipped-key and invalid-key warnings (key only); PROD-3's two real checks.
- Task 12: the help text above.
- Runbook: PROD-4 edits once PROD-2 lands.
- Security: rule on PROD-2 tiers 1 and 2 and the version-value check (mise `path:`/`ref:` forms).

RESULT: APPROVE (no Task 6 code change requested; PROD-1, PROD-2 and PROD-3 are carried to Tasks 7 and 12, with the Security ruling on PROD-2 needed before Task 7 closes)
