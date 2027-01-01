# Plan 4 Part 2 pre-push: Product look (gate condition 3)

Reviewer: Product (`docs/superpowers/agents/product.md`). Date: 2027-01-01. Commit: `11f2325` (working tree = HEAD for `cp-ui/`). Vite dev UI at http://localhost:5173, project "test" (4 services: redis, mongo, port, cutover-broken-repo). This was view only. Nothing was created, deployed, deleted or changed, and no process or `.env` was touched. One new Chrome tab was used and then closed.

## PROD-1: Connect tab copies references. PASS

I checked the Connect tabs of redis and mongo. Neither has a stored password (both are Node-era), so the amber "Redeploy to generate a password…" notice shows and the table lists only HOST/PORT/USER.

- Every variable row now has two buttons: **Copy** and **Copy value**. Their aria-labels are "Copy reference to REDISHOST" and "Copy value of REDISHOST". Each row has its own flash field (`ref:` / `value:`), so only the button that was pressed changes to "Copied!".
- What lands on the clipboard: I wrapped `navigator.clipboard.writeText` in the page to record calls and pressed the buttons with real mouse clicks:
  - Copy on REDISHOST gave `${{redis.REDISHOST}}`.
  - Copy on REDISPORT gave `${{redis.REDISPORT}}`.
  - Copy on REDISUSER gave `${{redis.REDISUSER}}`.
  - Copy on MONGOPORT gave `${{mongo.MONGOPORT}}`.
  - Copy value on REDISPORT gave `6379`.
  - Each write resolved in about 10 ms. The reference button showed "Copied!" for about 2 s, then went back to "Copy".
  - `navigator.clipboard.readText` could not be used: it hangs waiting for a browser permission. So the OS clipboard itself was not read back.
- The dev-only Local address and the terminal command still copy values. Copy on the private address gave `redis.internal:6379`.
- The sentence under the table reads: "Reference these in another service's Variables, for example ${{redis.REDIS_URL}}; the value follows password changes and is resolved on that service's next deploy." (mongo: `${{mongo.MONGO_URL}}`). It names each type's own URL key instead of the CTO's "(MySQL: MYSQL_URL)" wording. That is equivalent and better, since each type only shows its own key.
- Keyboard: Tab goes from Copy to Copy value within a row, then to the next row. The focused button gets a visible 2px violet outline (`:focus-visible`).

## PROD-2: Fit View. PASS

- On page load, Fit View put all 4 nodes inside the pane at scale 0.370, below React Flow's old 0.5 floor. cutover-broken-repo sits about 1,000 canvas units left of the other three.
- I zoomed in 3 steps, then pressed the Fit View button (aria "Fit View"). All 4 nodes were inside the pane again at scale 0.404. Their bounding boxes fall within the pane rect: x 81..1389 in a pane spanning 16..1454.
- Pressing Zoom Out 10 times stops at scale 0.2, so `minZoom` applies to the controls too.
- Not checked live: a 10-node project. I could not create one because this look was view only. Fitting four nodes spread over about 3,300 canvas units needed 0.40, so 0.2 leaves about 2x headroom.

## New findings

- **PP-PROD-1 (low).** For a database with no stored password (a Node-era redis or mongo, or a postgres/mysql that was never deployed), the hint's example names `${{redis.REDIS_URL}}` / `${{mongo.MONGO_URL}}`. That variable is not in the table and is not published until a redeploy (`published.build`: without a password the URL is absent). A user who pastes that reference now gets an unresolved-reference error on the consumer's deploy. The amber notice directly above the table explains why there is no URL, which limits the harm. Suggested fix: when the URL key is not among `info.variables`, use the first listed variable as the example, or append "(available after a redeploy)". Backlog, next maintenance batch. It does not block the push.
- **PP-PROD-2 (low, cosmetic).** The buttons do not reserve a minimum width. When "Copy value" flashes "Copied!", the button narrows and the row's Copy button shifts right by about 20 px for 2 s. The same thing existed before with "Copy"/"Copied!" in the other direction. Fix it with a `minWidth` on `smallButton`. Part 3 UI polish.
- Observation, not a finding: at scale 0.37-0.40 the node labels are hard to read. This is expected with a far-off node and is covered by the deferred placement half of PROD-2 (UI-3).

## Verdict

**APPROVE.** PROD-1 PASS and PROD-2 (Fit View half) PASS. Two new low findings go to the backlog, and neither blocks the push.
