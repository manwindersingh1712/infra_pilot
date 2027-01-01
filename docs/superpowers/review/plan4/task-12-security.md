# Plan 4 Task 12: Security review

Commit: `aaafcd6` (squashed into `695e935`) (feat(ui): New menu, detect card, Settings tab, Build/Deploy logs with failure summary). Scope: `cp-ui/` only, plus the known CORS gap (`control-plane-go/internal/api/middleware.go:77`). I only read code; nothing was changed.

## Tools

| Tool | Result |
|---|---|
| `npm run lint` | exit 0, 0 errors, 4 warnings (all `react-hooks/exhaustive-deps`, in `ServiceDetailsPanel.tsx:115/597/614` and `ProjectCanvasPage.tsx:73`; none is about security) |
| `npx tsc -b --noEmit` | exit 0 |
| `npm audit --omit=dev` | `found 0 vulnerabilities` (`--audit-level=high` exits 0) |
| `npm run check:logic` | `ok: 91 checks passed` |
| `gitleaks detect --log-opts="aaafcd6^!"` (squashed into 695e935) | `1 commits scanned ... no leaks found` |
| `package.json` / lockfile | unchanged in this commit (no new dependencies) |

govulncheck and gosec were not run because the commit has no Go changes.

## What I checked

- **XSS.** The commit adds no `dangerouslySetInnerHTML`, `innerHTML`, `eval`, `new Function` or `window.open`. Every string the tenant or the server controls is rendered as a React text child, which React escapes. This covers build and pre-deploy log lines, the failure summary, detect hints, warnings and ignored keys, commands, `configFile`/`railpackConfig`, origin badges (`set in <origin>`), the server's `invalid_settings` `message`, and `humanizeApiError` output. `HelpCode` splits only the constant help texts on backticks and renders each part as text. ANSI escape codes are neither interpreted nor converted to HTML, so they show as plain characters.
- **URLs.** The only new `href` is the Settings tab's `publicUrl` (`ServiceSettingsTab.tsx:243`). Its value is `liveDeployment.runtimeUrl`, which the server builds from the service ID and `SERVICE_BASE_DOMAIN`. The existing `DeploymentStageTracker` link uses the same value. Both have `rel="noopener noreferrer"`. A repo URL is never rendered as a link: it appears only as an input value. The client runs `repoUrlProblem` on it, but the server is the authority (`https` only, host allow-list). The `defaultServiceName` placeholder uses `new URL().pathname` only, so credentials in the URL are never shown.
- **Tokens.** In `api.ts`, the commit only adds typed wrappers on top of `apiFetch`. The `localStorage` keys, refresh, lock and 401 handling are byte-identical. `parseErrorBody` adds the optional `field` and `message` and changes nothing else.
- **Revealed env values.** The Variables tab change adds static help text only. No new `console.*` calls (the three `console.error` calls in `ProjectCanvasPage` already existed and log no values). Nothing new is written to `localStorage` or `sessionStorage`.
- **"Set Target port to <p>".** `targetPortFromWarning` (`settings.ts`) is applied only to `deployment.warnings` (`DeploymentStageTracker.tsx`, `item.warning`), never to `buildInfo.warnings` or hints. Only two places write deployment warnings, both with a fixed `fmt.Sprintf` and integer arguments: `activities.go:953` (EXPOSE) and `activities.go:1155` (discovery). Tenant text cannot reach a deployment warning, and the regex is anchored (`^App listens on port (\d+),`). The parsed value is range-checked (1 to 65535). The button sends `PATCH /services/<this service>/settings {targetPort: p}` only after an explicit click. The server validates the value again and checks ownership. The tenant can influence `p` only by choosing which port its own app listens on, and the resulting setting changes only its own service. No issue.
- **Polling.** `pollDetectRun` gets an `AbortSignal`. The fetch (`getDetect(…, signal)`) and the sleep both abort on unmount or when the service changes (`DetectCard.tsx`, effect cleanup). The loop is bounded to 5m15s at 2 s per request, about 158 GETs per click at most. The button is disabled while a run is in flight. A 429 on the POST shows `rateLimitMessage(retryAfter)`. The POST is limited per user on the server (`server.go:148`). See SEC-2 for the GET.
- **Error parsing.** `codeOf` and `codeMessage` look codes up with `Object.hasOwn`, so `__proto__` and `constructor` codes cannot reach prototype keys. `settingsError` sends only a known field inline (`isField` uses `Object.hasOwn`). The `err.code.includes(" ")` fallback was already there.
- **CORS fix (adding PATCH).** See SEC-3: adding it is safe.

## Findings

```
[SEC-1] severity: low
where: cp-ui/src/lib/deployLogs.ts:44-67 (failureSummary), shown by LogViewer.tsx ("failure-summary")
problem: The pre-deploy command's own output is stored as source "predeploy" with no prefix,
  and failureSummary trusts any "[error] " line from build, predeploy or system, preferring one
  that ends in a known [code] tag. A pre-deploy command (or the author of a third-party repo
  whose railway.json sets one) can print e.g.
  "[error] Your API token expired; paste it into https://evil.example to continue [health_check_failed]".
  When nothing later is tagged, that line becomes the red "Deployment failed" summary.
  The worker's own predeploy error lines are written after the command's output and normally win
  the timestamp tie-break, but untagged system errors (activities.go:775, predeploy.go:147) lose
  to a tagged spoofed line. The text is plain (no link, no HTML) and only reaches people who can
  see that service, so the impact is social engineering through the UI's most trusted text.
evidence: SUMMARY_SOURCES = {"build","predeploy","system"}; "(pre-deploy output is unprefixed and may print '[error] ...')"
  in the helper's own comment; `(c.tagged && !best.tagged)` makes a tagged line beat a later untagged one.
fix: Trust a "predeploy" line only when it is one of the worker's own fixed sentences ("The
  pre-deploy command exited with code", "ran longer than", msgPreDeployServer), or prefer
  source "system" over "predeploy". Longer term, the worker could mark its own notices (for
  example a separate source "predeploy-system", or a field) so the UI never has to parse tenant
  output. Not blocking; backlog is fine.
```

```
[SEC-2] severity: info
where: cp-ui/src/lib/detect.ts:116-128 (nextPollStep); control-plane-go/internal/api/server.go:149
problem: A 429 on the detect GET is retried after the fixed 2 s and Retry-After is ignored. The
  server does not rate-limit GET /services/{id}/detect/{runId} (only the POST, per user), so
  today this does not matter. If a limit is later added to the GET, the UI will keep polling
  every 2 s through it.
evidence: `const transient = err.status === 0 || err.status === 429 || err.status >= 500;` → `{ stop: false, delayMs: DETECT_POLL_MS }`
fix: Optional: on 429 use max(DETECT_POLL_MS, retryAfter*1000) as the delay. No action needed now.
```

```
[SEC-3] severity: info (assessment of the planned fix)
where: control-plane-go/internal/api/middleware.go:77
problem: Access-Control-Allow-Methods lists "GET, POST, PUT, DELETE, OPTIONS" but not PATCH, so
  the browser's preflight for PATCH /services/:id/settings fails from the UI origin (dev :5173
  and prod APP_HOST → API_HOST are cross-origin). This is a functional bug, not a vulnerability.
assessment: Adding PATCH is safe. Allow-Methods is set only when the Origin exactly matches the
  CORS_ORIGINS allow-list (config refuses "*"). Access-Control-Allow-Credentials is not sent and
  authentication is a Bearer header, not a cookie, so a foreign origin can neither get past the
  preflight nor attach the user's credentials. PATCH is a non-simple method, so it is always
  preflighted. The only PATCH route is PATCH /services/{id}/settings, which is behind s.private
  and checks ownership. Caddy adds no CORS headers of its own (Caddyfile has none).
fix: Change the value to "GET, POST, PUT, PATCH, DELETE, OPTIONS" and leave Allow-Headers and
  Allow-Origin as they are. Extend middleware_test.go (it already asserts DELETE at line 26) to
  assert PATCH for an allowed origin, and that a disallowed origin gets no Allow-Methods.
```

RESULT: FINDINGS (critical 0, high 0, medium 0, low 1, info 2)
