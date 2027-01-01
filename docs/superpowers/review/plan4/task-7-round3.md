# Plan 4 Task 7 (Live build logs): Security + Staff review, round 3 (focused)

Scope: fix round 2 (`e4470c6` (squashed into `46d7bad`), `58d20bf` (squashed into `46d7bad`), `19e20c1` (squashed into `46d7bad`), `b73f768` (squashed into `46d7bad`), `beb2428` (squashed into `46d7bad`), `c9e6b57` (squashed into `46d7bad`), `8eabec1` (squashed into `46d7bad`), `bc2aad6` (squashed into `46d7bad`)), mainly `scanHotSources` + `Redis.ReadBefore` (SEC-R2-1), the new `logsLimit` bucket, the STAFF-R2-1 sink fix and the SEC-R2-2 regex anchoring.

## Verdicts

- **Security: APPROVE.** SEC-R2-1 and SEC-R2-2 are closed. One low finding (SEC-R3-1, Redis round-trip amplification at small `limit`): a one-line fix, recommended now, not blocking.
- **Staff: APPROVE WITH NOTES.** The cursors are correct in both directions. STAFF-R3-1 (a scan that hits its budget looks the same as a complete result) must be settled before Task 12 makes `?sources=build` the UI's normal path. STAFF-R3-2 (a test gap: a cursor mutant survived) and STAFF-R3-3 (nit) are cheap.

## What was run

- Focused suites, `-race -count=1 -p 2`, all green: `./internal/logs/` (full, including the real-Redis `TestReadAfterAndFlushCursor` with the new `ReadBefore` paging; testcontainers created its own container), `./internal/api/ -run 'Logs|BuildLine|RateLimit|Limit'` (includes `TestGetLogsRateLimited`), `./internal/workflows/ -run 'BuildImage|Sink'`, `./internal/worker/build/ -run 'Hint|Version'`.
- A throwaway probe test (`internal/logs/zz_r3probe_test.go`, deleted straight after, not committed):
  - Equivalence against brute force: stream sizes 0, 1, 199, 200, 201, 399, 400, 401, 1999, 2000, 2001, 5000 × limits 1, 2, 7, 199, 200, 201, 1000 × forward/newest × source sets `{build}`, `{stdout}`, `{build,system}`, with randomly mixed sources. The expected result was the first (or last, for newest) `limit` matches inside the first (or last) `hotScanEntries` entries. **PASS** for every case: no duplicate or skipped entry at a page boundary, the newest-first output is put back in stream order, and an empty stream falls through to ClickHouse.
  - Round trips for a no-match scan of a 10,000-entry stream: `limit=1` → **2000 Redis calls**; `limit=5` → 400; `limit=100` → 20; `limit=1000` → 10 (2000 entries read each time). See SEC-R3-1.
- Two mutations of `aggregator.go`, each reverted with `git checkout` (tree clean afterwards):
  - M1: newest cursor `batch[0].ID` → `batch[len(batch)-1].ID` (re-reads the same page minus one entry, so it returns duplicates). **SURVIVED** `go test -short ./internal/logs/` and `./internal/api/`. See STAFF-R3-2.
  - M2: drop `|| scanned >= hotScanEntries`. **KILLED** by `TestQueryRedisSourcesScanIsBounded` (`newest=false: read 10000 entries`).

## (1) `scanHotSources` + `ReadBefore`

- **Cursors.** Forward: `ReadAfter` is `XRANGE (id + COUNT n`, and the next cursor is the page's last ID. Backward: `ReadBefore` is `XREVRANGE (id - COUNT n`, reversed so each page is oldest first, and the next cursor is the page's first (oldest) ID. Both bounds are exclusive and stream IDs are unique, so equal IDs cannot occur, and a page boundary can neither duplicate nor skip an entry. An empty page ends the scan, and so does a short page (`len < page`): XRANGE returns fewer than COUNT only at the end of the range. Concurrent appends are picked up by a forward scan and are never seen by a backward one (both are fine). An approximate MAXLEN trim during a scan only ends it early.
- **Newest-first.** Within a page the loop walks backwards, `out` fills newest first, and `orderHot` reverses it once. The result is the newest `limit` matches in stream order (probe-verified).
- **Memory bound.** The byte budget is counted *after* a page is decoded, and only `Message` bytes count. Peak memory is therefore the retained matches (≤ `hotScanBytes` + one entry, since every match was counted) plus one decoded page (≤ 200 × 16 KiB = 3.2 MiB; `runtime.maxLogLine` is 16 KiB, build lines are 8 KiB). The other fields (timestamp, source, ID) are small and fixed-size. That is about 11 MiB per request at worst, down from about 160 MiB. The bound holds.
- **`after` / `before` / `search`.** None of them is applied on the Redis tier, in this scan or in the unfiltered `Read`/`ReadLatest` path. `Start` only picks the tier. This predates the round (info, no change asked here).
- **Pagination and the SEC-4 servable filter.** The API returns no cursor, and Redis results carry no `TotalCount`, so `hasMore` is always `false` for `source: "redis"` (as before). `servableEntries` runs *after* the scan. So in summary mode with tool-output build lines in storage (only a full-mode worker behind a production API writes those), a `?sources=build` page can contain fewer than `limit` lines, or none, even though servable lines exist further on. With the shipped topology every stored build line is servable, so this case does not arise. Nothing leaks either way: the filter still runs on every entry served.
- **Reachability.** `Newest` together with `Sources` cannot be reached through the API today: HTTP never sets `Newest`, and the SSE history sets no `Sources`. The backward branch therefore has no production caller yet.

## (2) `logsLimit`

Built through the same `lim()` as the other buckets, so it uses `l.trusted = d.TrustedProxies` and `requestClientKey` (right-most untrusted `X-Forwarded-For`, otherwise the TCP peer). It is its own bucket: `TestGetLogsRateLimited` checks that `/logs/health` keeps working. The 429 is the shared `wrap` response (`{"error":"too_many_requests"}` plus `Retry-After`, at least 1 s). The limiter runs before `private`, the same as the stream routes, so unauthenticated floods spend the attacker's own bucket. 120/min with a burst of 30 is sane: the UI does not call `GET /logs/deployments/{id}` at all today (it uses the stream ticket and the SSE stream, and its 2 s poll is on `/deployments`). If Task 12 polls this route every 2 s per open panel, that is 30/min, well under the limit, even with a few tabs behind one NAT.

## (3) Quick checks

- `e4470c6` (squashed into `46d7bad`): exactly one sink per attempt (`NewSummarySink` or `NewRedisSink`), `defer rs.Close()` on that one. Correct, and the new test covers it.
- `19e20c1` (squashed into `46d7bad`): rule 1 is anchored at both ends, rules 2 and 3 at the start, matched against the first line only (`strings.Cut(l.Msg, "\n")`). Captures are still checked against the plain charset. Fail-closed: a CRLF message (`\r` before `$`) just loses the hint, which is safe. Correct.

## Findings

**[SEC-R3-1] low: the page size follows `limit`, so a small limit turns a scan into up to 2000 Redis round trips.** `page := max(min(q.Limit, hotScanPage), 1)`. `GET …?sources=build&limit=1` on a stream with no build lines issues 2000 `XRANGE` calls (probe-measured). With the bucket's burst of 30, that is 60,000 calls at once and then about 4,000/s per client address, compared with 300 and 20/s at `limit=100`. Memory stays bounded; this is CPU and latency on the shared Redis. Fix: use a fixed `page := int64(hotScanPage)`. The over-read is at most one page, and the byte budget already bounds it. Alternatively use a floor such as `max(q.Limit, 100)`. Add a call-count assertion to `TestQueryRedisSourcesScanIsBounded`.

**[STAFF-R3-1] medium (before Task 12): a scan that stops on its budget is indistinguishable from a complete one, and never falls back to ClickHouse.** When the entry or byte budget runs out, `scanHotSources` returns what it found with `found=true`. The API then answers `source: "redis"`, `hasMore: false`. Realistic cases:
- (a) In full mode a build writes up to 10,000 `build` lines, so `?sources=stdout,stderr` right after deploy scans 2000 build lines and returns an empty page while stdout lines exist.
- (b) A noisy app trims the build lines out of the 10,000-entry stream, so `?sources=build` returns empty from Redis while ClickHouse has them.

Pick one before Task 12:
- (i) Return a `truncated` flag and set `meta.hasMore=true`. Optionally add a `meta` hint, so the UI can say "older lines not shown".
- (ii) When the budget ran out, or no entry matched, query ClickHouse (`WHERE source IN …`, indexed) instead.

Record the choice in `task-7.md`.

**[STAFF-R3-2] low: no test exercises the newest-first cursor across pages.** Mutation M1 (wrong backward cursor, which produces duplicates) survives the suite. The only newest test has no matches and checks only the read count. Either add a `Newest: true, Sources: …` case over more than one page that compares the exact messages (the probe's brute-force loop, trimmed, is enough), or remove the `Newest` branch until a caller needs it (YAGNI: no route reaches it today).

**[STAFF-R3-3] nit: orphaned doc comment.** In `aggregator.go`, the `mergeTiers` doc ("mergeTiers appends hot after warm…") now sits on top of the `hotScan*` const block, merged with that block's comment, and `func mergeTiers` has none. Move it back above `mergeTiers`.

**[INFO-R3-1]** `after`/`before`/`search` are ignored on the Redis tier (predates this round, see above). Worth a line in the backlog if Task 12 exposes these filters in the UI.

## Cleanup

The probe test was deleted, both mutants were reverted (`git status` clean under `control-plane-go/`), and the test logs are in the session scratchpad. No `cp_*` container or dev Redis was touched.
