// Run: npm run check:logic  (node scripts/check-api-logic.ts)   (Node 22.18+; no test framework needed)
import assert from "node:assert/strict";
import { check, passedCount } from "./checks/harness.ts";
import "./checks/foundation.ts";
// Redesign Wave 1: each worker adds checks to its own file only.
import "./checks/pages.ts";
import "./checks/canvas.ts";
import "./checks/config.ts";
import "./checks/deployments.ts";
import { readFileSync } from "node:fs";
import { refreshSession, withStorageLock, type RefreshCallResult, type RefreshDeps } from "../src/lib/refresh.ts";
import { isValidProjectName, projectInitial, projectNameTooLong } from "../src/lib/projectName.ts";
import { NAME_RESERVED, NAME_TOO_LONG, NAME_TOO_SHORT, nameProblem, nameTakenMessage, nextSlug, noteRename, pendingRunningSlug, privateDomain, renamedMessage, renameNote, reservedProblem, slugCandidate, slugify, svcFallbackNote } from "../src/lib/serviceName.ts";
import { isImeKey } from "../src/lib/ime.ts";
import { defaultImageName, imageProblem, parseImage, IMAGE_HOST_MESSAGE, IMAGE_SHAPE_MESSAGE, IMAGE_URL_MESSAGE } from "../src/lib/imageRef.ts";
import { repoUrlProblem, REPO_URL_SSH_MESSAGE, REPO_URL_FILE_MESSAGE, REPO_URL_HINT, REPO_URL_HTTP_MESSAGE } from "../src/lib/repoUrl.ts";
import { canvasNodeIdAt, freeSlotNear, newServiceOverlaps, NODE_HEIGHT, NODE_WIDTH } from "../src/lib/canvasLayout.ts";
import { deploymentHeading } from "../src/lib/deploymentLabel.ts";
import { purgeDetail, revealByKeys, serviceTypeLabel } from "../src/lib/serviceActions.ts";
import { SECRET_INPUT_PROPS, buttonStyle, clippedValue, escapeClosesPanel, noticeStyle, tabKeyTarget } from "../src/lib/theme.ts";
import { ApiError, codeOf, humanizeApiError, rateLimitMessage, parseErrorBody, parseErrorCode, parseRetryAfter, SESSION_EXPIRED_MESSAGE } from "../src/lib/errors.ts";
import {
  DETECT_POLL_MS, DETECT_WINDOW_MS, builderBadge, commandRows, detectedLine, elapsedLabel, failedOutcome, ignoredLine, isFileOrigin, nextPollStep,
  originBadge, parseDetectResult, pollDetectRun, startErrorMessage,
} from "../src/lib/detect.ts";
import {
  FIELD_LABELS, VARIABLES_HELP_LEGACY_DOCKER_PORT, defaultServiceName, displayValue, formFromService, sourceProblem, settingsDiff, settingsError, settingsErrorText, targetPortFromWarning, type ServiceJSON,
} from "../src/lib/settings.ts";
import {
  CHANGE_BUILDER, CHANGE_NODE_ENV, CHANGE_NO_SINGLE_PORT, CHANGE_PORT_VARIABLE, CONVERT_BANNER_DOCKER, CONVERT_BANNER_JS, CONVERT_FAILED_NOTE, CONVERT_FAILED_NOTE_JS, NOTHING_CHANGES_NOTE,
  changeTargetPort, convertBannerText, convertErrorMessage, convertFailedNote, parseConvertAnswer, whatChangesLines,
} from "../src/lib/convert.ts";
import { defaultView, failureSummary, filterView, isWorkerPredeployLine, lineKind, noSummaryText } from "../src/lib/deployLogs.ts";
import { isLegacyBuildType, isManagedDb, isRemovedBuilderType, needsRepo, nodeStatus } from "../src/lib/serviceActions.ts";
import {
  DEFAULT_RATE_LIMIT_WAIT_S, MAX_SILENT_IN_WINDOW, SILENT_WINDOW_MS, recentSilent, FAILED_OPENS_BEFORE_HINT, HIDDEN_STALE_MS, MAX_LINES, MIN_RESTART_GAP_MS, STABLE_MS,
  TOO_MANY_STREAMS_MESSAGE, attemptsAfterClose, backoffDelay, bufferAppend, bufferMerge, bufferReset,
  classifyTicketError, emptyStateText, endDelay, entryKey, initialMode, latestMs, newBuffer, nextFailedOpens,
  parseEndEvent, parseHistoryEvent, parseLogEvent, parseTicketResponse, planAfterEnd, restartDelay, showCapHint,
  visibleAction, type LogEntry,
} from "../src/lib/logStream.ts";

import {
  DELETE_CLOSED, DELETING_NOTICE, beginDelete, cliCommand, connectPath, connectRows, deploymentBadge, cancelDelete,
  classifyDeleteError, connectedServiceNames, deletePath, failDelete, openDelete, parseConnectInfo,
  pickConnectionDeployment, NO_PASSWORD_TEXT, localUrlRow, noPasswordNotice, cliHint, ARM_GUARD_MS, isDeliberateConfirm, safeEncodeURIComponent, connectionPanelState, copyButtonLabel, connectReference, connectReferenceHint, connectSlug, deploymentsOf,
  type ConnectInfo, type ConnectRow, PURGE_ARMED_LABEL, PURGE_ARM_MS, PURGE_LABEL, disarmPurge, nextFocusIndex, shouldClosePanel, deleteFailedNotice, purgeButtonLabel,
} from "../src/lib/serviceActions.ts";
import {
  applyCompletion, checkRefs, completionContext, completions, diffSummary, diffVars, findRefs, hasMalformedRef, isPureReference, keyProblem,
  MALFORMED_REF_TEXT, parseDotenv, parseRefData, parseSuggestions, refCheckText, refExpr, savedRowChecks, serializeDotenv, suggestionDoneText,
  sharedDeletedNotice, suggestionExistsQuestion, suggestionKeptText, suggestionQuestion, suggestionSameText, suggestionStep, tabAccepts, type RefData,
} from "../src/lib/references.ts";
import { canDeploy, deployRequestBody, deploymentTitle, shortImage, EMPTY_SERVICE_DEPLOY_HINT, MANAGED_DB_IMAGES } from "../src/lib/serviceActions.ts";

// ---- errors.ts
await check("parseErrorCode reads {error}", () => {
  assert.equal(parseErrorCode('{"error":"invalid_request"}\n'), "invalid_request");
  assert.equal(parseErrorCode('{"error":"Project not found"}'), "Project not found");
  assert.equal(parseErrorCode(""), "");
  assert.equal(parseErrorCode("<html>502</html>"), "");
  assert.equal(parseErrorCode('{"error":42}'), "");
  assert.equal(parseErrorCode("null"), "");
});

await check("humanizeApiError maps every documented code", () => {
  const codes = [
    "invalid_request", "password_too_short", "password_too_long", "invalid_repo_url", "service_not_found",
    "invalid_env_var", "request_too_large", "too_many_requests", "too_many_streams", "invalid_ticket",
    "purge_choice_required", "invalid_purge_data", "timeout",
  ];
  // A dropped code would fall back to the status text, so compare against
  // the fallback of an unmapped code with the same status (418 has no entry).
  const fallback = humanizeApiError(new ApiError(418, "zzz_unmapped"));
  for (const c of codes) {
    const m = humanizeApiError(new ApiError(418, c));
    assert.ok(m.length > 10 && !m.includes(c), `${c} -> ${m}`);
    assert.notEqual(m, fallback, `${c} has no message of its own`);
  }
});

await check("humanizeApiError status fallbacks", () => {
  assert.equal(humanizeApiError(new ApiError(401, "")), SESSION_EXPIRED_MESSAGE);
  assert.match(humanizeApiError(new ApiError(404, "")), /no longer exists/i);
  assert.match(humanizeApiError(new ApiError(429, "")), /too many/i);
  assert.match(humanizeApiError(new ApiError(503, "")), /unavailable/i);
  assert.match(humanizeApiError(new ApiError(500, "")), /went wrong/i);
  assert.match(humanizeApiError(new ApiError(502, "")), /went wrong/i);
  assert.match(humanizeApiError(new ApiError(0, "network_error")), /reach the server/i);
  assert.match(humanizeApiError(new TypeError("Failed to fetch")), /reach the server/i);
  assert.match(humanizeApiError("weird"), /went wrong/i);
});

await check("humanizeApiError tolerates sentences and never leaks raw JSON", () => {
  assert.equal(humanizeApiError(new ApiError(404, "Project not found")), "That project no longer exists.");
  assert.equal(humanizeApiError(new ApiError(409, "Connection already exists")), "Connection already exists");
  assert.equal(humanizeApiError(new ApiError(401, "invalid_credentials")), "Invalid email or password.");
  assert.ok(!humanizeApiError(new ApiError(418, "teapot_code")).includes("teapot_code"));
  assert.ok(!humanizeApiError(new ApiError(400, "__proto__")).includes("function"));
});

await check("humanizeApiError overrides win", () => {
  assert.equal(humanizeApiError(new ApiError(400, "invalid_request"), { invalid_request: "X" }), "X");
});

await check("project name validity uses the trimmed length", () => {
  assert.equal(isValidProjectName(""), false);
  assert.equal(isValidProjectName("a"), false);
  assert.equal(isValidProjectName("  a  "), false);
  assert.equal(isValidProjectName("   "), false);
  assert.equal(isValidProjectName("ab"), true);
  assert.equal(isValidProjectName("  ab  "), true);
  assert.equal(isValidProjectName("x".repeat(100)), true);
  assert.equal(isValidProjectName("x".repeat(101)), false);
  assert.equal(isValidProjectName("\u{1F600}".repeat(100)), true, "code points, not UTF-16 units");
});

// ---- refresh.ts
function harness(opts: { access?: string; refresh?: string | null; replies: Array<RefreshCallResult | "throw" | ((h: { refresh: string | null }) => RefreshCallResult)>; onCall?: (rt: string, h: { refresh: string | null }) => void }) {
  const h = { access: opts.access ?? "old", refresh: opts.refresh === undefined ? "r1" : opts.refresh, calls: [] as string[] };
  const deps: RefreshDeps = {
    readRefresh: () => h.refresh,
    readAccess: () => h.access,
    call: async (rt) => {
      h.calls.push(rt);
      opts.onCall?.(rt, h);
      const r = opts.replies.shift();
      if (r === undefined || r === "throw") throw new TypeError("Failed to fetch");
      return typeof r === "function" ? r(h) : r;
    },
    store: (t, r) => {
      h.access = t;
      h.refresh = r;
    },
  };
  return { h, deps };
}

await check("refresh 200 stores the new pair", async () => {
  const { h, deps } = harness({ replies: [{ status: 200, token: "a2", refreshToken: "r2" }] });
  assert.equal(await refreshSession(deps, "old"), "refreshed");
  assert.deepEqual([h.access, h.refresh, h.calls], ["a2", "r2", ["r1"]]);
});

await check("no refresh token -> expired, no call", async () => {
  const { h, deps } = harness({ refresh: null, replies: [] });
  assert.equal(await refreshSession(deps, "old"), "expired");
  assert.equal(h.calls.length, 0);
});

await check("401 with an unchanged token -> expired (one call)", async () => {
  const { h, deps } = harness({ replies: [{ status: 401 }] });
  assert.equal(await refreshSession(deps, "old"), "expired");
  assert.equal(h.calls.length, 1);
});

await check("401 but another tab rotated the token -> retry once with the new one", async () => {
  const { h, deps } = harness({
    replies: [
      (hh) => {
        hh.refresh = "r-from-other-tab";
        return { status: 401 };
      },
      { status: 200, token: "a3", refreshToken: "r3" },
    ],
  });
  assert.equal(await refreshSession(deps, "old"), "refreshed");
  assert.deepEqual(h.calls, ["r1", "r-from-other-tab"]);
});

await check("401, changed token, second 401 -> expired, only two calls", async () => {
  const { h, deps } = harness({
    replies: [
      (hh) => {
        hh.refresh = "r-other";
        return { status: 401 };
      },
      { status: 401 },
    ],
  });
  assert.equal(await refreshSession(deps, "old"), "expired");
  assert.equal(h.calls.length, 2);
});

await check("401 then the token was removed by another tab's logout -> expired", async () => {
  const { deps } = harness({ replies: [(hh) => { hh.refresh = null; return { status: 401 }; }] });
  assert.equal(await refreshSession(deps, "old"), "expired");
});

for (const status of [429, 500, 502, 503, 504, 400, 403]) {
  await check(`status ${status} never signs out`, async () => {
    const { h, deps } = harness({ replies: [{ status }] });
    assert.equal(await refreshSession(deps, "old"), "unavailable");
    assert.equal(h.refresh, "r1");
    assert.equal(h.access, "old");
  });
}

await check("network error never signs out", async () => {
  const { deps } = harness({ replies: ["throw"] });
  assert.equal(await refreshSession(deps, "old"), "unavailable");
});

await check("200 without tokens is unavailable, nothing stored", async () => {
  const { h, deps } = harness({ replies: [{ status: 200 }] });
  assert.equal(await refreshSession(deps, "old"), "unavailable");
  assert.equal(h.access, "old");
});

await check("access token already rotated by another tab -> no server call", async () => {
  const { h, deps } = harness({ access: "fresh", replies: [] });
  assert.equal(await refreshSession(deps, "old"), "refreshed");
  assert.equal(h.calls.length, 0);
});

await check("empty stale access with a stored access token counts as refreshed elsewhere", async () => {
  const { h, deps } = harness({ access: "fresh", replies: [] });
  assert.equal(await refreshSession(deps, ""), "refreshed");
  assert.equal(h.calls.length, 0);
});

await check("corrupted access token (x) refreshes", async () => {
  const { h, deps } = harness({ access: "x", replies: [{ status: 200, token: "jwt", refreshToken: "r2" }] });
  assert.equal(await refreshSession(deps, "x"), "refreshed");
  assert.equal(h.access, "jwt");
});

// ---- storage lock
function memStorage() {
  const m = new Map<string, string>();
  return { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v), removeItem: (k: string) => void m.delete(k), m };
}

await check("storage lock serialises concurrent holders", async () => {
  const st = memStorage();
  let active = 0;
  let maxActive = 0;
  const work = async () => {
    active++;
    maxActive = Math.max(maxActive, active);
    await new Promise((r) => setTimeout(r, 40));
    active--;
  };
  await Promise.all([1, 2, 3].map((i) => withStorageLock(st, work, { id: `t${i}`, settleMs: 5, pollMs: 5 })));
  assert.equal(maxActive, 1);
  assert.equal(st.m.size, 0, "lock released");
});

await check("storage lock: a dead holder expires", async () => {
  const st = memStorage();
  st.setItem("cp_refresh_lock", `dead|${Date.now() - 1}`);
  let ownerInside = "";
  // waitMs is long: falling through after the wait would not hold the lock.
  await withStorageLock(st, async () => void (ownerInside = st.getItem("cp_refresh_lock") ?? ""), {
    id: "me",
    waitMs: 5_000,
    settleMs: 5,
    pollMs: 5,
  });
  assert.match(ownerInside, /^me\|/, "the dead holder's claim was replaced by ours before fn ran");
  assert.equal(st.m.size, 0, "lock released");
});

await check("storage lock: a claim overwritten during the settle window is not held", async () => {
  const st = memStorage();
  let raced = false;
  const racy = {
    getItem: st.getItem,
    removeItem: st.removeItem,
    // The other tab's write lands right after ours, the way two tabs that
    // check the key in the same instant end up writing back to back.
    setItem: (k: string, v: string) => {
      st.setItem(k, v);
      if (!raced && v.startsWith("me|")) {
        raced = true;
        st.setItem(k, `other|${Date.now() + 80}`);
      }
    },
  };
  const t0 = Date.now();
  let startedAfter = -1;
  await withStorageLock(racy, async () => void (startedAfter = Date.now() - t0), { id: "me", waitMs: 5_000, settleMs: 5, pollMs: 5 });
  assert.ok(startedAfter >= 70, `fn ran ${startedAfter} ms in, while the other tab's claim was live`);
});

await check("storage lock: does not remove a key another tab took over during fn", async () => {
  const st = memStorage();
  await withStorageLock(
    st,
    async () => {
      st.setItem("cp_refresh_lock", `other|${Date.now() + 60_000}`);
    },
    { id: "me", settleMs: 5, pollMs: 5 }
  );
  assert.match(st.getItem("cp_refresh_lock") ?? "", /^other\|/);
});

await check("storage lock: an absurd expiry from storage is treated as expired", async () => {
  const st = memStorage();
  st.setItem("cp_refresh_lock", `evil|${Date.now() + 10 * 365 * 86_400_000}`);
  const t0 = Date.now();
  let ran = false;
  // ttl 60 ms: the far-future claim must be treated as expiring within 60 ms.
  await withStorageLock(st, async () => void (ran = true), { id: "me", ttlMs: 60, waitMs: 5_000, settleMs: 5, pollMs: 5 });
  assert.ok(ran);
  assert.ok(Date.now() - t0 < 1_000, "did not wait out the forged expiry");
  assert.equal(st.m.size, 0, "acquired (and released) the lock rather than falling through");
});

await check("storage lock: runs anyway after waitMs and leaves the other holder's claim", async () => {
  const st = memStorage();
  st.setItem("cp_refresh_lock", `other|${Date.now() + 60_000}`);
  let ran = false;
  await withStorageLock(st, async () => void (ran = true), { id: "me", ttlMs: 120_000, waitMs: 30, settleMs: 5, pollMs: 5 });
  assert.ok(ran);
  assert.match(st.getItem("cp_refresh_lock") ?? "", /^other\|/);
});

// ---- logStream.ts
const entry = (t: string, m: string, source: LogEntry["source"] = "stdout"): LogEntry => ({ deploymentId: "d", source, message: m, timestamp: t });
const T = (s: number) => new Date(Date.UTC(2026, 0, 1, 0, 0, s)).toISOString();

await check("parseRetryAfter accepts whole seconds only", () => {
  assert.equal(parseRetryAfter("5"), 5);
  assert.equal(parseRetryAfter(" 30 "), 30);
  assert.equal(parseRetryAfter(null), undefined);
  assert.equal(parseRetryAfter("Wed, 21 Oct 2026 07:28:00 GMT"), undefined);
  assert.equal(parseRetryAfter("-1"), undefined);
  assert.equal(parseRetryAfter("1.5"), undefined);
  assert.equal(parseRetryAfter(""), undefined);
  assert.equal(new ApiError(429, "too_many_streams", 7).retryAfter, 7);
  assert.equal(new ApiError(500, "x").retryAfter, undefined);
});

await check("backoffDelay grows, stays within [ceiling/2, ceiling], is capped at 30 s and jittered", () => {
  assert.equal(backoffDelay(0, 0), 500);
  assert.equal(backoffDelay(0, 1), 1000);
  assert.equal(backoffDelay(1, 1), 2000);
  assert.equal(backoffDelay(2, 1), 4000);
  assert.equal(backoffDelay(4, 1), 16000);
  assert.equal(backoffDelay(5, 1), 30000);
  assert.equal(backoffDelay(50, 1), 30000);
  assert.equal(backoffDelay(1000, 0), 15000);
  assert.equal(backoffDelay(3, 0), 4000);
  assert.ok(backoffDelay(3, 0.25) < backoffDelay(3, 0.75), "jitter spreads the delay");
  for (let a = 0; a < 40; a++) for (const r of [0, 0.3, 0.999]) {
    const d = backoffDelay(a, r);
    assert.ok(d > 0 && d <= 30000, `attempt ${a}: ${d}`);
  }
  assert.equal(backoffDelay(-3, 1), 1000, "negative attempt behaves like 0");
  assert.equal(backoffDelay(2, 7), 4000, "rand above 1 is clamped");
  assert.equal(backoffDelay(2, -7), 2000, "rand below 0 is clamped");
});

await check("endDelay: max_duration is immediate, shutdown waits 1-3 s", () => {
  assert.equal(endDelay("max_duration", 0.9), 0);
  assert.equal(endDelay("shutdown", 0), 1000);
  assert.equal(endDelay("shutdown", 1), 3000);
  assert.equal(endDelay("shutdown", 0.5), 2000);
});

await check("parseEndEvent: only max_duration is routine; junk counts as shutdown", () => {
  assert.equal(parseEndEvent('{"reason":"max_duration"}'), "max_duration");
  assert.equal(parseEndEvent('{"reason":"shutdown"}'), "shutdown");
  assert.equal(parseEndEvent('{"reason":"other"}'), "shutdown");
  assert.equal(parseEndEvent("not json"), "shutdown");
  assert.equal(parseEndEvent(undefined), "shutdown");
  assert.equal(parseEndEvent("null"), "shutdown");
});

await check("parseLogEvent / parseHistoryEvent ignore malformed payloads", () => {
  assert.deepEqual(parseLogEvent(JSON.stringify(entry(T(1), "hi"))), entry(T(1), "hi"));
  assert.equal(parseLogEvent("{oops"), null);
  assert.equal(parseLogEvent("null"), null);
  assert.equal(parseLogEvent("[]"), null);
  assert.equal(parseLogEvent(JSON.stringify({ message: 1, timestamp: "x", source: "stdout" })), null);
  assert.equal(parseLogEvent(JSON.stringify({ message: "m", timestamp: "x", source: "weird" })), null);
  assert.equal(parseLogEvent(42), null);
  const h = parseHistoryEvent(JSON.stringify({ logs: [entry(T(1), "a"), { bad: true }, entry(T(2), "b")], meta: { source: "redis", totalCount: 9 } }));
  assert.deepEqual(h?.logs.map((l) => l.message), ["a", "b"]);
  assert.deepEqual(h?.meta, { source: "redis", totalCount: 9 });
  assert.equal(parseHistoryEvent("{}"), null);
  assert.equal(parseHistoryEvent("{oops"), null);
  assert.equal(parseHistoryEvent('{"logs":"x"}'), null);
  assert.equal(parseHistoryEvent('{"logs":[],"meta":{"source":"nope"}}')?.meta, null);
  assert.deepEqual(parseHistoryEvent('{"logs":[],"meta":{"source":"clickhouse"}}')?.meta, { source: "clickhouse" });
});

const msgs = (b: { entries: LogEntry[] }) => b.entries.map((l) => l.message);
const bufWith = (es: LogEntry[], max = MAX_LINES) => {
  const b = newBuffer(max);
  bufferReset(b, es);
  return b;
};
const keysMatch = (b: { entries: LogEntry[]; keys: Set<string> }) =>
  b.keys.size === b.entries.length && b.entries.every((e) => b.keys.has(entryKey(e)));

await check("bufferMerge: dedupes on timestamp+message, keeps time order, keeps the user's lines", () => {
  const b = bufWith([entry(T(1), "a"), entry(T(2), "b"), entry(T(5), "e")]);
  assert.equal(bufferMerge(b, [entry(T(2), "b"), entry(T(3), "c"), entry(T(6), "f")]), true);
  assert.deepEqual(msgs(b), ["a", "b", "c", "e", "f"]);
  const b2 = bufWith([entry(T(1), "x")]);
  bufferMerge(b2, [entry(T(1), "y"), entry(T(2), "x")]);
  assert.deepEqual(msgs(b2), ["x", "y", "x"]);
  const b3 = newBuffer();
  bufferMerge(b3, [entry(T(1), "d"), entry(T(1), "d")]);
  assert.equal(b3.entries.length, 1);
  const b4 = bufWith([entry(T(1), "p")]);
  bufferMerge(b4, [entry(T(1), "q"), entry(T(1), "r")]);
  assert.deepEqual(msgs(b4), ["p", "q", "r"]);
  const big = Array.from({ length: 500 }, (_, i) => entry(T(i), `m${i}`));
  const b5 = bufWith(big);
  assert.equal(bufferMerge(b5, big.slice(-100)), false);
  assert.equal(b5.entries.length, 500);
  assert.ok(keysMatch(b));
});

await check("bufferMerge: no change keeps the same array; Clear is not undone", () => {
  const b = bufWith([entry(T(1), "a")]);
  const before = b.entries;
  assert.equal(bufferMerge(b, [entry(T(1), "a")]), false);
  assert.equal(bufferMerge(b, []), false);
  assert.equal(b.entries, before);
  const c = newBuffer();
  bufferMerge(c, [entry(T(1), "a"), entry(T(2), "b"), entry(T(3), "c")], Date.parse(T(2)));
  assert.deepEqual(msgs(c), ["c"], "lines at or before the clear point stay gone");
  const d = newBuffer();
  bufferMerge(d, [entry(T(1), "a")], Date.parse(T(1)) - 1);
  assert.equal(d.entries.length, 1);
});

await check("bufferMerge: unparseable timestamps are kept in arrival order", () => {
  const b = bufWith([entry("bad", "a")]);
  bufferMerge(b, [entry(T(1), "b"), entry("worse", "c")], Date.parse(T(0)));
  assert.deepEqual(msgs(b), ["a", "b", "c"]);
  const m = bufWith([entry(T(5), "a"), entry("bad", "m"), entry(T(6), "z")]);
  bufferMerge(m, [entry(T(1), "b")]);
  assert.deepEqual(msgs(m), ["a", "m", "z", "b"], "no sorting when a timestamp is unparseable");
});

await check("bufferAppend: dedupes in O(1), replaces the array on change only", () => {
  const b = bufWith([entry(T(1), "a")]);
  const before = b.entries;
  assert.equal(bufferAppend(b, entry(T(1), "a")), false);
  assert.equal(b.entries, before, "a duplicate leaves the array alone");
  assert.equal(bufferAppend(b, entry(T(1), "b")), true);
  assert.notEqual(b.entries, before, "a change gives React a new array");
  assert.equal(before.length, 1, "the old array is not mutated");
  assert.equal(bufferAppend(b, entry(T(2), "a")), true);
  assert.deepEqual(msgs(b), ["a", "b", "a"]);
  assert.ok(keysMatch(b));
});

await check("buffer cap: oldest lines drop, order kept, key set stays in step", () => {
  const b = newBuffer(3);
  for (let i = 1; i <= 5; i++) bufferAppend(b, entry(T(i), `l${i}`));
  assert.deepEqual(msgs(b), ["l3", "l4", "l5"]);
  assert.ok(keysMatch(b));
  // a dropped line is new again (it is not remembered)...
  assert.equal(bufferAppend(b, entry(T(1), "l1")), true);
  assert.deepEqual(msgs(b), ["l4", "l5", "l1"]);
  assert.ok(keysMatch(b));
  // ...and the cap holds for merges, keeping the NEWEST lines
  const m = bufWith([entry(T(10), "j"), entry(T(11), "k")], 3);
  bufferMerge(m, [entry(T(1), "old"), entry(T(12), "l"), entry(T(13), "m")]);
  assert.deepEqual(msgs(m), ["k", "l", "m"]);
  assert.ok(keysMatch(m));
  // bufferReset caps and dedupes too
  const r = newBuffer(2);
  bufferReset(r, [entry(T(1), "a"), entry(T(1), "a"), entry(T(2), "b"), entry(T(3), "c")]);
  assert.deepEqual(msgs(r), ["b", "c"]);
  assert.ok(keysMatch(r));
  const dup = newBuffer(10);
  bufferReset(dup, [entry(T(1), "a"), entry(T(1), "a"), entry(T(2), "b")]);
  assert.deepEqual(msgs(dup), ["a", "b"], "a history event with a repeated line keeps one");
  assert.ok(keysMatch(dup));
  assert.equal(newBuffer().max, 5000);
  assert.equal(MAX_LINES, 5000);
  // a long run never exceeds the cap
  const big = newBuffer(50);
  for (let i = 0; i < 400; i++) bufferAppend(big, entry(T(i), `n${i}`));
  assert.equal(big.entries.length, 50);
  assert.equal(big.keys.size, 50);
});

await check("latestMs", () => {
  assert.equal(latestMs([]), -Infinity);
  assert.equal(latestMs([entry(T(3), "x"), entry(T(9), "y"), entry("bad", "z")]), Date.parse(T(9)));
  assert.equal(latestMs([entry(T(3), "x")], Date.parse(T(50))), Date.parse(T(50)));
});

await check("planAfterEnd: max_duration is silent only for a stream that lived long enough", () => {
  const base = { reason: "max_duration" as const, msSinceOpen: 3_600_000, msSinceLastSilent: Infinity, attempts: 0, rand: 0.5 };
  assert.deepEqual(planAfterEnd(base), { delayMs: 0, silent: true, countAttempt: false });
  assert.deepEqual(planAfterEnd({ ...base, msSinceOpen: STABLE_MS }), { delayMs: 0, silent: true, countAttempt: false });
  const quick = planAfterEnd({ ...base, msSinceOpen: STABLE_MS - 1 });
  assert.equal(quick.silent, false);
  assert.equal(quick.countAttempt, true);
  assert.ok(quick.delayMs >= 500, "a quick end never reconnects at 0 ms");
  // a silent reconnect less than 10 s ago also backs off
  const again = planAfterEnd({ ...base, msSinceLastSilent: STABLE_MS - 1 });
  assert.equal(again.silent, false);
  assert.ok(again.delayMs >= 500);
  assert.equal(planAfterEnd({ ...base, msSinceLastSilent: STABLE_MS }).silent, true);
  // the backoff grows with the attempt count, to the 30 s cap
  assert.equal(planAfterEnd({ ...base, msSinceOpen: 0, attempts: 3, rand: 1 }).delayMs, backoffDelay(3, 1));
  assert.equal(planAfterEnd({ ...base, msSinceOpen: 0, attempts: 40, rand: 1 }).delayMs, 30_000);
});

await check("planAfterEnd: silent reconnects are capped at 3 per 5 minutes", () => {
  const base = { reason: "max_duration" as const, msSinceOpen: 10_100, msSinceLastSilent: 10_100, attempts: 0, rand: 0.5 };
  assert.equal(MAX_SILENT_IN_WINDOW, 3);
  for (const n of [0, 1, 2]) assert.equal(planAfterEnd({ ...base, silentInWindow: n }).silent, true, `n=${n}`);
  for (const n of [3, 4, 100]) {
    const p = planAfterEnd({ ...base, silentInWindow: n });
    assert.equal(p.silent, false, `n=${n}`);
    assert.equal(p.countAttempt, true);
    assert.ok(p.delayMs >= 500);
  }
  // omitted means none yet
  assert.equal(planAfterEnd(base).silent, true);
  // a stream that lived an hour is also limited once the budget is spent
  assert.equal(planAfterEnd({ ...base, msSinceOpen: 3_600_000, msSinceLastSilent: Infinity, silentInWindow: 3 }).silent, false);
});

await check("recentSilent keeps only reconnects inside the 5 minute window", () => {
  const now = 1_000_000_000;
  assert.deepEqual(recentSilent([], now), []);
  assert.deepEqual(recentSilent([now - SILENT_WINDOW_MS - 1, now - SILENT_WINDOW_MS, now - SILENT_WINDOW_MS + 1, now], now), [now - SILENT_WINDOW_MS + 1, now]);
});

await check("planAfterEnd: shutdown waits 1-3 s, never less than the backoff, and counts", () => {
  const sd = { reason: "shutdown" as const, msSinceOpen: 3_600_000, msSinceLastSilent: Infinity, attempts: 0 };
  for (const rand of [0, 0.5, 1]) {
    const p = planAfterEnd({ ...sd, rand });
    assert.equal(p.silent, false);
    assert.equal(p.countAttempt, true);
    assert.ok(p.delayMs >= 1_000 && p.delayMs <= 3_000, String(p.delayMs));
  }
  assert.equal(planAfterEnd({ ...sd, rand: 0 }).delayMs, 1_000);
  assert.equal(planAfterEnd({ ...sd, rand: 1 }).delayMs, 3_000);
  assert.equal(planAfterEnd({ ...sd, attempts: 5, rand: 0 }).delayMs, 15_000, "backoff wins when larger");
  assert.equal(planAfterEnd({ ...sd, msSinceOpen: 0, rand: 0 }).delayMs, 1_000, "even a quick shutdown end is not silent");
});

await check("attemptsAfterClose forgets failures only after a healthy stream", () => {
  assert.equal(attemptsAfterClose(7, STABLE_MS), 0);
  assert.equal(attemptsAfterClose(7, 3_600_000), 0);
  assert.equal(attemptsAfterClose(7, STABLE_MS - 1), 7);
  assert.equal(attemptsAfterClose(7, 0), 7);
  assert.equal(attemptsAfterClose(0, 5), 0);
});

await check("cap hint counts only consecutive refused opens", () => {
  let n = 0;
  for (const ev of ["refused", "refused"] as const) n = nextFailedOpens(n, ev);
  assert.equal(n, 2);
  assert.equal(showCapHint(n), false);
  assert.equal(showCapHint(nextFailedOpens(n, "refused")), true, "the third refusal in a row shows it");
  assert.equal(nextFailedOpens(2, "ticket_failed"), 0, "a ticket failure breaks the run");
  assert.equal(nextFailedOpens(2, "opened"), 0, "an open breaks the run");
  assert.equal(nextFailedOpens(0, "refused"), 1);
  // refused, ticket failure, refused, refused: never reaches the hint
  n = 0;
  for (const ev of ["refused", "ticket_failed", "refused", "refused"] as const) n = nextFailedOpens(n, ev);
  assert.equal(showCapHint(n), false);
  assert.equal(FAILED_OPENS_BEFORE_HINT, 3);
  assert.equal(showCapHint(FAILED_OPENS_BEFORE_HINT - 1), false);
  assert.equal(showCapHint(FAILED_OPENS_BEFORE_HINT), true);
  assert.match(TOO_MANY_STREAMS_MESSAGE, /may be at the limit \(5 per account\)/);
  assert.match(TOO_MANY_STREAMS_MESSAGE, /keeps retrying/);
});

await check("hook transitions: initial mode, visibility, restart spacing", () => {
  assert.equal(initialMode("hidden"), "paused");
  assert.equal(initialMode("visible"), "connect");
  const v = { terminal: false, paused: false, connected: true, msAway: 0 };
  assert.equal(visibleAction(v), "none");
  assert.equal(visibleAction({ ...v, msAway: HIDDEN_STALE_MS }), "none");
  assert.equal(visibleAction({ ...v, msAway: HIDDEN_STALE_MS + 1 }), "replace");
  assert.equal(visibleAction({ ...v, connected: false }), "restart");
  assert.equal(visibleAction({ ...v, paused: true }), "restart");
  assert.equal(visibleAction({ ...v, paused: true, msAway: 5 }), "restart");
  assert.equal(visibleAction({ ...v, terminal: true, paused: true, connected: false, msAway: 10 ** 9 }), "none");
  assert.equal(restartDelay(10_000, -Infinity), 0);
  assert.equal(restartDelay(10_000, 9_500), 500);
  assert.equal(restartDelay(10_000, 9_000), 0);
  assert.equal(restartDelay(10_000, 10_000), MIN_RESTART_GAP_MS);
  assert.equal(restartDelay(10_000, 1_000), 0);
});

await check("parseTicketResponse and emptyStateText", () => {
  assert.equal(parseTicketResponse({ ticket: "abc" }), "abc");
  assert.equal(parseTicketResponse({ ticket: "" }), null);
  assert.equal(parseTicketResponse({}), null);
  assert.equal(parseTicketResponse(undefined), null);
  assert.equal(parseTicketResponse(null), null);
  assert.equal(parseTicketResponse({ ticket: 5 }), null);
  assert.equal(parseTicketResponse([]), null);
  assert.equal(parseTicketResponse("abc"), null);
  assert.match(emptyStateText("paused", false), /Paused/);
  assert.match(emptyStateText("reconnecting", false), /Waiting for the log stream/);
  assert.match(emptyStateText("disconnected", false), /No logs to show/);
  assert.match(emptyStateText("live", true), /Logs cleared/);
  assert.match(emptyStateText("live", false), /No logs yet/);
  assert.match(emptyStateText("reconnecting", true), /Waiting/, "status wins over cleared while not live");
});

await check("classifyTicketError: 404 is terminal without Retry, expired session is terminal, the rest keep reconnecting", () => {
  const gone = classifyTicketError(new ApiError(404, "deployment not found"));
  assert.equal(gone.kind, "terminal");
  assert.equal(gone.kind === "terminal" && gone.canRetry, false);
  assert.match(gone.message, /no longer exists/);
  const exp = classifyTicketError(new ApiError(401, "session_expired"));
  assert.equal(exp.kind, "terminal");
  assert.equal(exp.kind === "terminal" && exp.canRetry, true);
  for (const e of [new ApiError(0, "network_error"), new ApiError(500, "internal_error"), new ApiError(503, "refresh_unavailable"), new ApiError(401, "invalid_ticket"), new TypeError("x")]) {
    const o = classifyTicketError(e);
    assert.equal(o.kind, "retry", String(e));
    assert.equal(o.kind === "retry" && o.minDelayMs, 0);
    assert.ok(o.message.length > 0);
    assert.doesNotMatch(o.message, /try again/i, "the panel retries by itself: " + o.message);
  }
  assert.match(classifyTicketError(new ApiError(0, "network_error")).message, /keeps retrying/);
  for (const e of [new ApiError(400, "invalid_request"), new ApiError(503, ""), new ApiError(502, ""), new ApiError(0, ""), new Error("x")]) {
    const o = classifyTicketError(e);
    assert.equal(o.kind, "retry");
    assert.match(o.message, /retry/i, "every retry message says the panel retries: " + o.message);
    assert.doesNotMatch(o.message, /try again/i);
  }
});

await check("classifyTicketError: 429 honours Retry-After, clamped to 1-60 s, 30 s when missing", () => {
  const ms = (e: ApiError) => {
    const o = classifyTicketError(e);
    assert.equal(o.kind, "retry");
    assert.doesNotMatch(o.message, /try again/i);
    return o.kind === "retry" ? o.minDelayMs : -1;
  };
  assert.equal(ms(new ApiError(429, "too_many_requests", 12)), 12_000);
  assert.equal(ms(new ApiError(429, "too_many_requests", 0)), 1_000);
  assert.equal(ms(new ApiError(429, "too_many_requests", 100_000)), 60_000);
  assert.equal(ms(new ApiError(429, "too_many_requests")), 30_000);
  assert.equal(DEFAULT_RATE_LIMIT_WAIT_S, 30);
  assert.match(classifyTicketError(new ApiError(429, "too_many_streams", 5)).message, /limit/);
});

await check("projectNameTooLong counts code points", () => {
  assert.equal(projectNameTooLong("\u{1F600}".repeat(100)), false);
  assert.equal(projectNameTooLong("\u{1F600}".repeat(101)), true);
  assert.equal(projectNameTooLong("x".repeat(100)), false);
  assert.equal(projectNameTooLong("x".repeat(101)), true);
  assert.equal(projectNameTooLong(" ".repeat(5) + "x".repeat(100) + " "), false, "trimmed");
  assert.equal(isValidProjectName("\u{1F600}".repeat(101)), false);
});

await check("429 message names the wait when Retry-After is known", () => {
  const h = (e: ApiError) => humanizeApiError(e);
  assert.equal(h(new ApiError(429, "too_many_requests", 60)), "Too many requests. Wait about 60 seconds and try again.");
  assert.equal(h(new ApiError(429, "too_many_requests", 1)), "Too many requests. Wait about 1 second and try again.");
  assert.equal(h(new ApiError(429, "too_many_requests", 2.2)), "Too many requests. Wait about 3 seconds and try again.");
  assert.equal(h(new ApiError(429, "too_many_requests")), "Too many requests. Wait a moment and try again.");
  assert.equal(h(new ApiError(429, "too_many_requests", 0)), "Too many requests. Wait a moment and try again.");
  assert.equal(rateLimitMessage(Number.NaN), "Too many requests. Wait a moment and try again.");
  assert.match(h(new ApiError(429, "too_many_streams", 9)), /limit/);
});

await check("newServiceOverlaps: only a new service on top of another", () => {
  const s = (id: string, x: number, y: number) => ({ id, positionX: x, positionY: y });
  assert.equal(newServiceOverlaps([s("a", 0, 0), s("b", 0, 0)], "b"), true);
  assert.equal(newServiceOverlaps([s("a", 300, 40), s("b", 0, 0)], "b"), false, "dragged service elsewhere");
  assert.equal(newServiceOverlaps([s("a", 0, 200), s("b", 0, 0)], "b"), false, "same column only");
  assert.equal(newServiceOverlaps([s("a", 200, 0), s("b", 0, 0)], "b"), false, "same row only");
  assert.equal(newServiceOverlaps([s("a", 0, 0)], "a"), false, "alone");
  assert.equal(newServiceOverlaps([s("a", 0, 0), s("b", 0, 0), s("c", 5, 5)], "c"), false, "stacked pair does not involve c");
  assert.equal(newServiceOverlaps([s("a", 0, 0)], "missing"), false);
});

await check("freeSlotNear: free slot near the centre, never on a node (UI-3)", () => {
  const s = (id: string, x: number, y: number) => ({ id, positionX: x, positionY: y });
  const clear = (p: { x: number; y: number }, nodes: Array<{ id: string; positionX: number; positionY: number }>, newId: string) =>
    nodes.filter((n) => n.id !== newId).every((n) => Math.abs(n.positionX - p.x) >= NODE_WIDTH + 60 || Math.abs(n.positionY - p.y) >= NODE_HEIGHT + 50);
  // Empty canvas: the slot holding the centre.
  const alone = freeSlotNear([s("new", 0, 0)], "new", { x: 100, y: 45 });
  assert.deepEqual(alone, { x: 0, y: 0 });
  // The centre is taken: a neighbouring slot, not on top.
  const busy = [s("a", 0, 0), s("new", 0, 0)];
  const p = freeSlotNear(busy, "new", { x: 100, y: 45 });
  assert.ok(clear(p, busy, "new"), `slot ${JSON.stringify(p)} overlaps`);
  assert.ok(Math.abs(p.x) <= 260 && Math.abs(p.y) <= 140, "adjacent slot");
  // A crowded 3x3 block around the centre: still clear, still nearby.
  const crowd = [s("new", 0, 0)];
  for (let i = -1; i <= 1; i++) for (let j = -1; j <= 1; j++) crowd.push(s(`n${i}${j}`, i * 260, j * 140));
  const q = freeSlotNear(crowd, "new", { x: 100, y: 45 });
  assert.ok(clear(q, crowd, "new"), `slot ${JSON.stringify(q)} overlaps`);
  assert.ok(Math.abs(q.x) <= 520 && Math.abs(q.y) <= 280, "second ring");
  // Off-grid nodes (dragged) are respected too.
  const dragged = [s("a", 30, 20), s("new", 0, 0)];
  assert.ok(clear(freeSlotNear(dragged, "new", { x: 100, y: 45 }), dragged, "new"));
  // Near a far-away viewport centre.
  const far = freeSlotNear([s("a", 0, 0), s("new", 0, 0)], "new", { x: 5000, y: 3000 });
  assert.ok(Math.abs(far.x + NODE_WIDTH / 2 - 5000) < 260 && Math.abs(far.y + NODE_HEIGHT / 2 - 3000) < 140);
});

await check("canvasNodeIdAt: the node under a backdrop click (PROD-6)", () => {
  const el = (id: string | null) => ({ closest: (sel: string) => (sel === ".react-flow__node" && id ? { getAttribute: (n: string) => (n === "data-id" ? id : null) } : null) });
  assert.equal(canvasNodeIdAt([el(null), el("svc-2"), el("svc-3")]), "svc-2");
  assert.equal(canvasNodeIdAt([el(null)]), null);
  assert.equal(canvasNodeIdAt([]), null);
});

await check("deploymentHeading: branch and short commit, not HEAD (PROD-3)", () => {
  assert.equal(deploymentHeading({ commitSha: "HEAD" }, "app", "main"), "main");
  assert.equal(deploymentHeading({ commitSha: "main" }, "app", "main"), "main");
  assert.equal(deploymentHeading({ commitSha: "1A2B3C4D5E6F" }, "app", "dev"), "dev · 1a2b3c4");
  assert.equal(deploymentHeading({ commitSha: "1a2b3c4d5e6f" }, "app"), "1a2b3c4");
  assert.equal(deploymentHeading({ commitSha: "HEAD" }, "app"), "HEAD", "branch unknown yet: old title");
  assert.equal(deploymentHeading({ commitSha: "HEAD" }, "docker", "main"), "main", "legacy repo type");
  assert.equal(deploymentHeading({ commitSha: "latest" }, "postgres", "main"), "postgres:16");
  // Backend PROD-3: the built commit wins over the requested ref.
  assert.equal(deploymentHeading({ commitSha: "HEAD", builtCommitSha: "ABCDEF0123456789abcdef0123456789abcdef01" }, "app", "main"), "main · abcdef0");
  assert.equal(deploymentHeading({ commitSha: "HEAD", builtCommitSha: "abcdef0123456789abcdef0123456789abcdef01" }, "app"), "abcdef0");
  assert.equal(deploymentHeading({ commitSha: "HEAD", builtCommitSha: null }, "app", "main"), "main");
  assert.equal(deploymentHeading({ commitSha: "HEAD", builtCommitSha: "not hex" }, "app", "main"), "main");
  assert.equal(deploymentHeading({ commitSha: "latest", image: "nginx:1.27" }, "image", "main"), deploymentHeading({ commitSha: "latest", image: "nginx:1.27" }, "image"));
});

// ---- serviceActions.ts
await check("revealByKeys: comma or outer spaces fall back to the full reveal (RR-4)", () => {
  assert.equal(revealByKeys("API_KEY"), true);
  assert.equal(revealByKeys("A,B"), false);
  assert.equal(revealByKeys(" KEY"), false);
  assert.equal(revealByKeys("KEY "), false);
  assert.equal(revealByKeys(""), false);
});

await check("pickConnectionDeployment: newest deployed and not stopped", () => {
  const d = (status: string, createdAt: string, stoppedAt: string | null = null) => ({ status, stoppedAt, hostPort: null, createdAt });
  assert.equal(pickConnectionDeployment([]), null);
  assert.equal(pickConnectionDeployment([d("failed", "2026-01-03T00:00:00Z")]), null);
  const stopped = d("deployed", "2026-01-02T00:00:00Z", "2026-01-02T01:00:00Z");
  assert.equal(pickConnectionDeployment([d("failed", "2026-01-03T00:00:00Z"), stopped]), null);
  const live = d("deployed", "2026-01-01T00:00:00Z");
  assert.equal(pickConnectionDeployment([d("failed", "2026-01-03T00:00:00Z"), stopped, live]), live);
  const newer = d("deployed", "2026-01-04T00:00:00Z");
  assert.equal(pickConnectionDeployment([live, newer, stopped]), newer, "order of the input does not matter");
  assert.equal(pickConnectionDeployment([d("building", "2026-01-05T00:00:00Z")]), null);
});

// ---- Plan 4 P2-5: Connect tab (GET /services/:id/connect)

const connectFixture = (over: Partial<ConnectInfo> = {}): ConnectInfo => ({
  serviceType: "postgres", host: "db.internal", port: 5432, user: "postgres", database: "app", hasPassword: true, revealed: false,
  variables: [
    { key: "DATABASE_URL", value: "postgresql://postgres:********@db.internal:5432/app", secret: true },
    { key: "PGHOST", value: "db.internal", secret: false },
    { key: "PGPORT", value: "5432", secret: false },
    { key: "PGUSER", value: "postgres", secret: false },
    { key: "PGPASSWORD", value: "********", secret: true },
    { key: "PGDATABASE", value: "app", secret: false },
  ],
  local: null,
  ...over,
});
const revealedFixture = (): ConnectInfo => connectFixture({
  revealed: true,
  variables: [
    { key: "DATABASE_URL", value: "postgresql://postgres:p%40ss@db.internal:5432/app", secret: true },
    { key: "PGHOST", value: "db.internal", secret: false },
    { key: "PGPORT", value: "5432", secret: false },
    { key: "PGUSER", value: "postgres", secret: false },
    { key: "PGPASSWORD", value: "p@ss", secret: true },
    { key: "PGDATABASE", value: "app", secret: false },
  ],
});

await check("connectPath: masked by default, reveal only when asked", () => {
  assert.equal(connectPath("s1", false), "/services/s1/connect");
  assert.equal(connectPath("s1", true), "/services/s1/connect?reveal=true");
  assert.equal(connectPath("a/b", false), "/services/a%2Fb/connect");
});

await check("parseConnectInfo accepts the API shape and refuses anything else", () => {
  const ok = parseConnectInfo(JSON.parse(JSON.stringify(connectFixture({ local: { host: "127.0.0.1", port: 20002, url: "x" } }))));
  assert.equal(ok?.host, "db.internal");
  assert.equal(ok?.local?.port, 20002);
  assert.equal(ok?.variables.length, 6);
  for (const bad of [null, 3, "x", {}, { ...connectFixture(), variables: "x" }, { ...connectFixture(), variables: [{ key: 1, value: "v", secret: false }] },
    { ...connectFixture(), port: "5432" }, { ...connectFixture(), local: { host: "h", port: "p", url: "" } }]) {
    assert.equal(parseConnectInfo(bad), null, JSON.stringify(bad));
  }
});

await check("connectRows: masked until revealed, Copy of a secret needs the revealed answer", () => {
  const masked = connectFixture();
  const hidden = connectRows(masked, null, false);
  assert.deepEqual(hidden.map((r) => r.field), ["DATABASE_URL", "PGHOST", "PGPORT", "PGUSER", "PGPASSWORD", "PGDATABASE"]);
  const by = (rs: ConnectRow[], f: string) => rs.find((r) => r.field === f)!;
  assert.equal(by(hidden, "DATABASE_URL").value, "postgresql://postgres:********@db.internal:5432/app");
  assert.equal(by(hidden, "DATABASE_URL").copyValue, null, "no real value yet: Copy fetches it");
  assert.equal(by(hidden, "PGHOST").copyValue, "db.internal");
  const rev = revealedFixture();
  const cached = connectRows(masked, rev, false);
  assert.equal(by(cached, "PGPASSWORD").value, "********", "hidden although known");
  assert.equal(by(cached, "PGPASSWORD").copyValue, "p@ss");
  const shown = connectRows(masked, rev, true);
  assert.equal(by(shown, "DATABASE_URL").value, "postgresql://postgres:p%40ss@db.internal:5432/app");
  assert.equal(by(shown, "PGPASSWORD").secret, true);
  assert.equal(by(shown, "PGHOST").secret, false);
});

await check("localUrlRow: the 127.0.0.1 URL follows the same mask rule, outside the variables (P2-5 PROD-2)", () => {
  const masked = connectFixture({ local: { host: "127.0.0.1", port: 20002, url: "postgresql://postgres:********@127.0.0.1:20002/app" } });
  const rev = { ...revealedFixture(), local: { host: "127.0.0.1", port: 20002, url: "postgresql://postgres:p%40ss@127.0.0.1:20002/app" } };
  assert.equal(connectRows(masked, rev, true).some((r) => r.field === "LOCAL_URL" || r.value.includes("127.0.0.1")), false,
    "the local URL is not a variable to copy into another service");
  assert.equal(localUrlRow(masked, null, false)?.copyValue, null);
  assert.equal(localUrlRow(masked, null, false)?.secret, true);
  assert.equal(localUrlRow(masked, rev, false)?.value, "postgresql://postgres:********@127.0.0.1:20002/app");
  assert.equal(localUrlRow(masked, rev, false)?.copyValue, "postgresql://postgres:p%40ss@127.0.0.1:20002/app");
  assert.equal(localUrlRow(masked, rev, true)?.value, "postgresql://postgres:p%40ss@127.0.0.1:20002/app");
  assert.equal(localUrlRow(connectFixture({ local: { host: "127.0.0.1", port: 20002, url: "" } }), null, false), null, "no URL without a password");
  assert.equal(localUrlRow(connectFixture(), null, false), null, "no local address outside development");
});

await check("connectRows: no password gives no secret row", () => {
  const none = connectFixture({ hasPassword: false, variables: connectFixture().variables.filter((v) => !v.secret) });
  assert.equal(connectRows(none, null, true).some((r) => r.secret), false);
  assert.equal(NO_PASSWORD_TEXT, "Redeploy to generate a password");
});

await check("connectReference: the main Copy is ${{<slug>.<KEY>}}, never a value (Part 2 gate PROD-1)", () => {
  const info = (serviceType: string, host: string, keys: string[]): ConnectInfo =>
    connectFixture({ serviceType, host, variables: keys.map((key) => ({ key, value: "********", secret: true })) });
  const rows: [string, string, string[], string, string][] = [
    ["postgres", "gate-pg.internal", ["DATABASE_URL", "PGPASSWORD"], "${{gate-pg.DATABASE_URL}}",
      "Reference these in another service's Variables, for example ${{gate-pg.DATABASE_URL}}; the value follows password changes and is resolved on that service's next deploy."],
    ["mysql", "gate-my.internal", ["MYSQL_URL", "MYSQLPASSWORD"], "${{gate-my.MYSQL_URL}}",
      "Reference these in another service's Variables, for example ${{gate-my.MYSQL_URL}}; the value follows password changes and is resolved on that service's next deploy."],
    ["redis", "cache.internal", ["REDIS_URL", "REDISPASSWORD"], "${{cache.REDIS_URL}}",
      "Reference these in another service's Variables, for example ${{cache.REDIS_URL}}; the value follows password changes and is resolved on that service's next deploy."],
    ["mongodb", "mongo-2.internal", ["MONGO_URL", "MONGOPASSWORD"], "${{mongo-2.MONGO_URL}}",
      "Reference these in another service's Variables, for example ${{mongo-2.MONGO_URL}}; the value follows password changes and is resolved on that service's next deploy."],
  ];
  for (const [type, host, keys, ref, hint] of rows) {
    const i = info(type, host, keys);
    assert.equal(connectSlug(i), host.replace(/\.internal$/, ""), type);
    assert.equal(connectReference(i, keys[0]), ref, type);
    assert.equal(connectReferenceHint(i), hint, type);
    // The reference holds no value: the same with or without a reveal.
    assert.ok(!connectReference(i, keys[1]).includes("*") && connectReference(i, keys[1]).endsWith(`.${keys[1]}}}`), type);
  }
  // PP-PROD-1: without a stored password the URL is not published: a listed
  // variable is the example, or the URL with "(available after a redeploy)".
  assert.equal(connectReferenceHint(info("redis", "cache.internal", ["REDISHOST", "REDISPORT"])),
    "Reference these in another service's Variables, for example ${{cache.REDISHOST}}; the value follows password changes and is resolved on that service's next deploy.");
  assert.equal(connectReferenceHint(info("mongodb", "m.internal", [])),
    "Reference these in another service's Variables, for example ${{m.MONGO_URL}} (available after a redeploy); the value follows password changes and is resolved on that service's next deploy.");
  assert.equal(connectSlug(connectFixture({ host: "odd" })), "odd", "a host without .internal is kept");
  assert.equal(copyButtonLabel(null, "value:X", "Copy value"), "Copy value");
  assert.equal(copyButtonLabel({ field: "value:X", ok: true }, "value:X", "Copy value"), "Copied!");
  assert.equal(copyButtonLabel({ field: "ref:X", ok: true }, "value:X", "Copy value"), "Copy value", "the reference copy does not flash the value button");
});

await check("noPasswordNotice: promises only what a redeploy does (P2-5 PROD-4)", () => {
  assert.equal(noPasswordNotice("redis"), "Redeploy to generate a password: the database has no stored password yet, so no connection URL is shown.");
  for (const t of ["mongodb", "postgres", "mysql"]) {
    const n = noPasswordNotice(t);
    assert.ok(n.startsWith(NO_PASSWORD_TEXT + ": the database has no stored password yet"), t);
    assert.ok(n.includes("If it already holds data, the new password will not apply"), t);
  }
});

await check("cliHint: points at the password only when there is one (P2-5 PROD-3)", () => {
  const info = (hasPassword: boolean, local: ConnectInfo["local"]): ConnectInfo => connectFixture({ hasPassword, local });
  const loc = { host: "127.0.0.1", port: 20002, url: "" };
  assert.equal(cliHint(info(true, loc)), "Runs on this machine. The client asks for the password: copy it from the variables above.");
  assert.equal(cliHint(info(true, null)), "Runs from a container on the project network. The client asks for the password: copy it from the variables above.");
  assert.equal(cliHint(info(false, loc)), "Runs on this machine. Redeploy to generate a password first.");
  assert.equal(cliHint(info(false, null)), "Runs from a container on the project network. Redeploy to generate a password first.");
});

await check("cliCommand per type: never the password in the command (P2-4 RR-5)", () => {
  const base = { hasPassword: true, revealed: true, variables: [], local: null };
  const info = (serviceType: string, port: number, user: string, database: string, local: ConnectInfo["local"] = null): ConnectInfo =>
    ({ ...base, serviceType, host: "db.internal", port, user, database, local });
  assert.equal(cliCommand(info("postgres", 5432, "postgres", "app")), "psql -h db.internal -p 5432 -U postgres app");
  assert.equal(cliCommand(info("postgres", 5432, "postgres", "app", { host: "127.0.0.1", port: 20002, url: "u" })), "psql -h 127.0.0.1 -p 20002 -U postgres app",
    "the local address when there is one");
  assert.equal(cliCommand(info("mysql", 3306, "root", "app")), "mysql -h db.internal -P 3306 -u root -p app");
  assert.equal(cliCommand(info("mysql", 3306, "root", "app", { host: "127.0.0.1", port: 20003, url: "" })), "mysql -h 127.0.0.1 -P 20003 -u root -p app");
  assert.equal(cliCommand(info("redis", 6379, "default", "")), "redis-cli -h db.internal -p 6379 --user default --askpass");
  assert.equal(cliCommand(info("mongodb", 27017, "admin", "")), "mongosh --host db.internal --port 27017 -u admin --authenticationDatabase admin");
  assert.equal(cliCommand(info("app", 8080, "", "")), null);
  for (const t of ["postgres", "mysql", "redis", "mongodb"]) {
    const c = cliCommand({ ...info(t, 1, "u", "d"), variables: revealedFixture().variables }) ?? "";
    assert.ok(!c.includes("p@ss") && !c.includes("p%40ss"), t);
  }
});

await check("connectionPanelState: live wins, deploying while something is on its way, else none", () => {
  const d = (status: string, stoppedAt: string | null = null) => ({ status, stoppedAt, hostPort: null, createdAt: "2026-01-01T00:00:00Z" });
  assert.equal(connectionPanelState([]).kind, "none");
  assert.equal(connectionPanelState([d("failed")]).kind, "none");
  assert.equal(connectionPanelState([d("deployed", "2026-01-02T00:00:00Z")]).kind, "none");
  for (const s of ["queued", "building", "deploying"]) assert.equal(connectionPanelState([d(s)]).kind, "deploying", s);
  assert.equal(connectionPanelState([d("building"), d("deployed")]).kind, "live", "an older live container is still live");
  assert.equal(connectionPanelState([d("failed"), d("queued", "2026-01-02T00:00:00Z")]).kind, "none");
});

await check("deploymentsOf keeps only the service's own rows", () => {
  const rows = [{ serviceId: "a", status: "deployed", stoppedAt: null, hostPort: null, createdAt: "x" }, { serviceId: "b", status: "deployed", stoppedAt: null, hostPort: null, createdAt: "x" }];
  assert.equal(deploymentsOf("a", rows).length, 1);
  assert.equal(deploymentsOf("c", rows).length, 0);
  assert.equal(connectionPanelState(deploymentsOf("c", rows)).kind, "none", "the previous service's live row must not drive the new one");
});

await check("copyButtonLabel: Copied! only after a successful write", () => {
  assert.equal(copyButtonLabel(null, "url"), "Copy");
  assert.equal(copyButtonLabel({ field: "url", ok: true }, "url"), "Copied!");
  assert.equal(copyButtonLabel({ field: "url", ok: false }, "url"), "Copy failed");
  assert.equal(copyButtonLabel({ field: "url", ok: true }, "host"), "Copy");
});

await check("delete dialog: managed databases need an explicit choice", () => {
  const open = openDelete();
  for (const t of ["redis", "mongodb"]) {
    const none = beginDelete(open, t, null);
    assert.equal(none.send, false);
    assert.equal(none.state, open);
    const arm = beginDelete(open, t, "purge");
    assert.deepEqual([arm.send, arm.purgeData], [false, false], "the first purge click only arms");
    assert.deepEqual(arm.state, { phase: "confirm", error: null, armed: true, armedAt: 0 });
    const purge = beginDelete(arm.state, t, "purge", { now: ARM_GUARD_MS });
    assert.deepEqual([purge.send, purge.purgeData], [true, true]);
    assert.deepEqual(purge.state, { phase: "pending", purgeData: true });
    const keep = beginDelete(open, t, "keep");
    assert.deepEqual([keep.send, keep.purgeData], [true, false]);
  }
  const app = beginDelete(open, "nodejs", null);
  assert.deepEqual([app.send, app.purgeData], [true, false]);
  assert.equal(beginDelete(open, "nodejs", "purge").purgeData, false, "a stateless service never purges");
});

await check("delete dialog: no second request while pending, cancel is blocked while pending", () => {
  const pending = beginDelete(openDelete(), "redis", "keep").state;
  const again = beginDelete(pending, "redis", "purge");
  assert.equal(again.send, false);
  assert.equal(again.state, pending);
  assert.equal(beginDelete(DELETE_CLOSED, "nodejs", null).send, false);
  assert.equal(cancelDelete(pending), pending);
  assert.deepEqual(cancelDelete(openDelete()), DELETE_CLOSED);
  assert.deepEqual(failDelete(pending, "boom"), { phase: "confirm", error: "boom", armed: false, armedAt: 0 });
  assert.equal(failDelete(DELETE_CLOSED, "boom"), DELETE_CLOSED);
  const retry = beginDelete(failDelete(pending, "boom"), "redis", "keep");
  assert.equal(retry.send, true, "after an error the user can try again");
});

await check("two-step purge: arm, disarm, keep needs no arming, an error disarms", () => {
  const armed = beginDelete(openDelete(), "redis", "purge").state;
  assert.equal(purgeButtonLabel(openDelete()), PURGE_LABEL);
  assert.equal(purgeButtonLabel(armed), PURGE_ARMED_LABEL);
  assert.match(PURGE_ARMED_LABEL, /again.*permanently/);
  assert.deepEqual(disarmPurge(armed), openDelete());
  const unarmed = openDelete();
  assert.equal(disarmPurge(unarmed), unarmed);
  const keep = beginDelete(armed, "redis", "keep");
  assert.deepEqual([keep.send, keep.purgeData], [true, false], "keep while armed deletes without erasing");
  assert.equal(disarmPurge(DELETE_CLOSED), DELETE_CLOSED);
  const pending = beginDelete(armed, "redis", "purge", { now: ARM_GUARD_MS + 1 }).state;
  assert.equal(disarmPurge(pending), pending);
  const failed = failDelete(pending, "boom");
  assert.equal(beginDelete(failed, "redis", "purge", { now: 99999 }).send, false, "after an error the purge must be armed again");
  assert.equal(PURGE_ARM_MS, 5000);
  // stateless services have no purge step
  assert.equal(beginDelete(openDelete(), "nodejs", null).send, true);
});

await check("isDeliberateConfirm / beginDelete: the armed purge ignores fast, repeated and multi-click activation", () => {
  assert.equal(ARM_GUARD_MS, 700);
  assert.equal(isDeliberateConfirm(1000, { now: 1000 + ARM_GUARD_MS }), true);
  assert.equal(isDeliberateConfirm(1000, { now: 1000 + ARM_GUARD_MS - 1 }), false);
  assert.equal(isDeliberateConfirm(1000, { now: 1010 }), false);
  assert.equal(isDeliberateConfirm(1000, { now: 5000, repeat: true }), false);
  assert.equal(isDeliberateConfirm(1000, { now: 5000, detail: 2 }), false);
  assert.equal(isDeliberateConfirm(1000, { now: 5000, detail: 3 }), false);
  assert.equal(isDeliberateConfirm(1000, { now: 5000, detail: 1 }), true);
  assert.equal(isDeliberateConfirm(1000, { now: 5000, detail: 0, repeat: false }), true);
  const armed = beginDelete(openDelete(), "redis", "purge", { now: 1000 });
  assert.equal(armed.send, false);
  assert.equal(beginDelete(armed.state, "redis", "purge", { now: 1100 }).send, false, "a double-click is too fast");
  assert.equal(beginDelete(armed.state, "redis", "purge", { now: 9000, repeat: true }).send, false, "key repeat");
  assert.equal(beginDelete(armed.state, "redis", "purge", { now: 9000, detail: 2 }).send, false, "second click of a double-click");
  assert.equal(beginDelete(armed.state, "redis", "purge", { now: 1100 }).state, armed.state, "an ignored click keeps the armed state");
  const go = beginDelete(armed.state, "redis", "purge", { now: 1000 + ARM_GUARD_MS });
  assert.deepEqual([go.send, go.purgeData], [true, true]);
  assert.equal(beginDelete(armed.state, "redis", "keep", { now: 1001 }).send, true, "keep is not guarded");
});

await check("safeEncodeURIComponent replaces lone surrogates instead of throwing", () => {
  assert.throws(() => encodeURIComponent("a\uD800b"), URIError);
  assert.equal(safeEncodeURIComponent("a\uD800b"), "a%EF%BF%BDb");
  assert.equal(safeEncodeURIComponent("a\uDC00"), "a%EF%BF%BD");
  assert.equal(safeEncodeURIComponent("\uD83D\uDE00"), "%F0%9F%98%80", "a valid pair is kept");
  assert.equal(safeEncodeURIComponent("p@ss/1"), "p%40ss%2F1");
  assert.equal(safeEncodeURIComponent("\uD83D"), "%EF%BF%BD");
  assert.equal(deletePath("a\uD800", false), "/services/a%EF%BF%BD?purgeData=false");
});

await check("timeout error: its own message, not the network one", () => {
  const m = humanizeApiError(new ApiError(0, "timeout"));
  assert.equal(m, "The server is taking too long to answer. Try again.");
  assert.notEqual(m, humanizeApiError(new ApiError(0, "network_error")));
  const o = classifyDeleteError(new ApiError(0, "timeout"));
  assert.deepEqual(o, { kind: "error", message: m });
});

await check("nextFocusIndex: wraps at both ends, enters from outside", () => {
  assert.equal(nextFocusIndex(0, 3, false), 1);
  assert.equal(nextFocusIndex(2, 3, false), 0);
  assert.equal(nextFocusIndex(0, 3, true), 2);
  assert.equal(nextFocusIndex(2, 3, true), 1);
  assert.equal(nextFocusIndex(-1, 3, false), 0);
  assert.equal(nextFocusIndex(-1, 3, true), 2);
  assert.equal(nextFocusIndex(5, 3, false), 0);
  assert.equal(nextFocusIndex(0, 1, false), 0);
  assert.equal(nextFocusIndex(0, 1, true), 0);
  assert.equal(nextFocusIndex(0, 0, false), -1);
});

await check("classifyDeleteError: 404 is success, the rest is readable", () => {
  assert.deepEqual(classifyDeleteError(new ApiError(404, "service_not_found")), { kind: "done" });
  assert.deepEqual(classifyDeleteError(new ApiError(404, "")), { kind: "done" });
  const msg = (e: unknown) => {
    const o = classifyDeleteError(e);
    assert.equal(o.kind, "error");
    return o.kind === "error" ? o.message : "";
  };
  assert.match(msg(new ApiError(400, "purge_choice_required")), /delete the data or keep it/);
  assert.match(msg(new ApiError(400, "invalid_purge_data")), /not valid/);
  assert.equal(msg(new ApiError(401, "session_expired")), SESSION_EXPIRED_MESSAGE);
  assert.match(msg(new ApiError(500, "internal_error")), /went wrong/);
  assert.match(msg(new ApiError(0, "network_error")), /reach the server/);
  assert.match(msg(new TypeError("x")), /reach the server/);
});

await check("deletePath sends a literal boolean and encodes the id", () => {
  assert.equal(deletePath("abc", true), "/services/abc?purgeData=true");
  assert.equal(deletePath("abc", false), "/services/abc?purgeData=false");
  assert.equal(deletePath("a/b?c", false), "/services/a%2Fb%3Fc?purgeData=false");
  assert.match(DELETING_NOTICE, /^Deleting/);
  assert.doesNotMatch(DELETING_NOTICE, /Deleted/);
});

await check("shouldClosePanel and deleteFailedNotice", () => {
  assert.equal(shouldClosePanel("a", "a"), true);
  assert.equal(shouldClosePanel("b", "a"), false, "another service's panel stays open");
  assert.equal(shouldClosePanel(undefined, "a"), false);
  assert.equal(deleteFailedNotice("db", "Cannot reach the server."), "Could not delete “db”. Cannot reach the server.");
  assert.equal(deleteFailedNotice("db", "Something odd"), "Could not delete “db”. Something odd.");
});

await check("connectedServiceNames: both directions, once each, never itself", () => {
  const services = [{ id: "a", name: "A" }, { id: "b", name: "B" }, { id: "c", name: "C" }, { id: "d", name: "D" }];
  const conns = [
    { sourceId: "a", targetId: "b" }, { sourceId: "c", targetId: "a" }, { sourceId: "a", targetId: "b" },
    { sourceId: "c", targetId: "d" }, { sourceId: "a", targetId: "a" },
  ];
  assert.deepEqual(connectedServiceNames("a", services, conns), ["B", "C"]);
  assert.deepEqual(connectedServiceNames("d", services, conns), ["C"]);
  assert.deepEqual(connectedServiceNames("b", services, []), []);
});

await check("deploymentBadge: a stopped deployed row reads Stopped, not a green deployed", () => {
  assert.deepEqual(deploymentBadge("deployed", null), { label: "deployed", tone: "success" });
  assert.deepEqual(deploymentBadge("deployed", undefined), { label: "deployed", tone: "success" });
  assert.deepEqual(deploymentBadge("deployed", "2026-10-13T10:00:00Z"), { label: "Stopped", tone: "neutral" });
  assert.deepEqual(deploymentBadge("failed", "2026-10-13T10:00:00Z"), { label: "failed", tone: "failed" });
  for (const st of ["queued", "building", "deploying"]) assert.deepEqual(deploymentBadge(st, null), { label: st, tone: "pending" });
  assert.deepEqual(deploymentBadge("weird", null), { label: "weird", tone: "neutral" });
});

await check("repoUrlProblem rejects ssh/git@/file/http and accepts https", () => {
  for (const ok of [
    "https://github.com/user/repo", "https://github.com/user/repo.git", "https://gitlab.com/group/sub/repo",
    "https://git.example.org:8443/x/y.git", "  https://bitbucket.org/a/b  ", "HTTPS://GitHub.com/a/b", "",
  ]) assert.equal(repoUrlProblem(ok), null, ok);
  for (const ssh of ["git@github.com:user/repo.git", "ssh://git@github.com/user/repo.git", "git://github.com/user/repo", "deploy@host.example.com:team/repo"]) {
    assert.equal(repoUrlProblem(ssh), REPO_URL_SSH_MESSAGE, ssh);
  }
  for (const f of ["file:///srv/repo", "/srv/repo", "./repo", "../repo", "~/repo", "C:\\repo", "FILE://x"]) {
    assert.equal(repoUrlProblem(f), REPO_URL_FILE_MESSAGE, f);
  }
  for (const bad of ["http://github.com/a/b", "github.com/a/b", "https://", "https://git hub.com/a", "ftp://x.com/a", "not a url"]) {
    assert.notEqual(repoUrlProblem(bad), null, bad);
  }
  assert.equal(repoUrlProblem("http://github.com/a/b"), REPO_URL_HTTP_MESSAGE);
  assert.equal(REPO_URL_HINT, "Public https:// URLs only");
});

// ---- Plan 4 Task 12: errors

await check("parseErrorBody keeps field and message of invalid_settings", () => {
  assert.deepEqual(parseErrorBody('{"error":"invalid_settings","field":"healthcheckTimeout","message":"healthcheckTimeout must be between 1 and 600 seconds"}'), {
    code: "invalid_settings", field: "healthcheckTimeout", message: "healthcheckTimeout must be between 1 and 600 seconds",
  });
  assert.deepEqual(parseErrorBody('{"error":"x","field":3}'), { code: "x" });
  assert.deepEqual(parseErrorBody("<html>"), { code: "" });
});

await check("humanizeApiError matches the code before ':' and knows the Plan 4 codes", () => {
  assert.equal(codeOf("invalid_root_directory: does not exist"), "invalid_root_directory");
  assert.equal(codeOf("Project not found"), "Project not found");
  assert.equal(codeOf("Connection: x"), "Connection: x");
  assert.equal(humanizeApiError(new ApiError(400, "invalid_root_directory: does not exist")), "The Root Directory is not valid.");
  assert.equal(humanizeApiError(new ApiError(400, "service_type_retired")).startsWith("This service type is no longer offered."), true);
  assert.equal(humanizeApiError(new ApiError(404, "detect_run_not_found")), "This detection was replaced or the service was deleted. Run it again.");
  assert.equal(humanizeApiError(new ApiError(429, "too_many_requests: slow", 7)), "Too many requests. Wait about 7 seconds and try again.");
  const fallback = humanizeApiError(new ApiError(418, "zzz_unmapped"));
  for (const c of [
    "service_type_retired", "repo_url_required", "invalid_settings", "settings_not_supported",
    "detect_not_applicable", "detect_run_not_found", "invalid_port_variable", "detect_failed", "invalid_root_directory",
    "invalid_build_source", "repo_unreachable", "repo_host_forbidden", "repo_too_large", "worker_misconfigured", "detect_unavailable",
    "detect_timeout", "build_failed", "build_timeout", "predeploy_failed", "health_check_failed", "invalid_spec", "invalid_target_port",
    "builder_removed", "image_required", "invalid_image", "image_host_forbidden", "image_not_found", "image_platform",
    "image_pull_failed",
    // GATE-STAFF-5: Part 2 codes.
    "connect_not_applicable", "unknown_reference", "unresolved_reference", "reference_too_large",
    "image_services_unavailable", "image_not_built_yet", "name_taken", "name_reserved", "reserved_variable", "reserved_env_var",
  ]) {
    const m = humanizeApiError(new ApiError(418, c));
    assert.notEqual(m, fallback, `${c} has no message of its own`);
    assert.ok(!m.includes(c), `${c} -> ${m}`);
  }
  // GATE-STAFF-5: the API no longer sends service_type_not_available ("coming soon").
  assert.equal(humanizeApiError(new ApiError(400, "service_type_not_available")), humanizeApiError(new ApiError(400, "zzz_unmapped")));
  // build_failed never carries an exit code (Task 7 ruling 1).
  assert.ok(!/\d/.test(humanizeApiError(new ApiError(418, "build_failed"))));
  // The host-not-found and host-forbidden cases share one sentence (ruling 4).
  assert.ok(humanizeApiError(new ApiError(418, "repo_host_forbidden")).startsWith("The repository host was not found or is not allowed."));
  // repo_unreachable names no cause, so it never contradicts the hint below it (Product D1).
  assert.equal(humanizeApiError(new ApiError(418, "repo_unreachable")),
    "The repository could not be reached. Check the repository URL and branch: Infra Pilot builds public repositories on public Git hosts such as GitHub or GitLab.");
});

// ---- detect

const detectBody = {
  builder: "railpack", providers: ["python"], versions: { python: "3.13.18" }, installCommand: "pip install -r requirements.txt",
  startCommand: "uvicorn main:app --host 0.0.0.0 --port $PORT", hints: ["No lockfile"], warnings: ["NIXPACKS is treated as RAILPACK"],
  ignored: ["deploy.numReplicas"], configFile: "railway.json",
  effective: { settings: { startCommand: "uvicorn main:app", builder: "railpack", restartPolicy: "on_failure" }, origin: { startCommand: "railway.json", builder: "default" } },
};

await check("parseDetectResult: full result, and only builder+providers guaranteed", () => {
  const r = parseDetectResult(detectBody);
  assert.ok(r);
  assert.equal(r.builder, "railpack");
  assert.deepEqual(r.ignored, ["deploy.numReplicas"]);
  assert.equal(r.effective?.origin.startCommand, "railway.json");
  const min = parseDetectResult({ builder: "dockerfile", providers: [] });
  assert.ok(min);
  assert.deepEqual([min.hints, min.warnings, min.ignored, min.versions, min.effective], [[], [], [], {}, null]);
  assert.equal(parseDetectResult(null), null);
  assert.equal(parseDetectResult({ providers: [] }), null);
  assert.deepEqual(parseDetectResult({ builder: "x", providers: ["a", 3], hints: "no" })?.providers, ["a"]);
});

await check("detect card texts", () => {
  assert.equal(detectedLine(["python"], { python: "3.13.18" }), "Python 3.13.18");
  assert.equal(detectedLine(["node", "staticfile"], { node: "22.11.0" }), "Node 22.11.0 · Static files");
  assert.equal(detectedLine(["zig"], {}), "Zig");
  assert.equal(builderBadge("dockerfile", { dockerfile: "Dockerfile" }), "Dockerfile");
  assert.equal(builderBadge("dockerfile", { dockerfile: "docker/api.Dockerfile" }), "Dockerfile · docker/api.Dockerfile");
  assert.equal(builderBadge("railpack", { providers: ["node"], versions: { node: "22" } }), "Railpack · node 22");
  assert.equal(builderBadge("railpack", { providers: ["node"] }), "Railpack · node");
  assert.equal(builderBadge("railpack", null), "Railpack");
  assert.equal(builderBadge(null), "Legacy builder");
  assert.deepEqual(commandRows({ installCommand: "i", startCommand: "s" }), [{ label: "Install", value: "i" }, { label: "Start", value: "s" }]);
  assert.deepEqual(commandRows({}), []);
  assert.equal(originBadge("railway.json"), "set in railway.json");
  assert.equal(originBadge("dashboard"), null);
  assert.equal(originBadge("default"), null);
  assert.equal(originBadge(undefined), null);
  assert.equal(isFileOrigin("railway.toml"), true);
  assert.equal(ignoredLine(["a", "b"]), "Ignored keys: a, b");
  assert.equal(ignoredLine([]), null);
  assert.equal(elapsedLabel(19_999), null);
  assert.equal(elapsedLabel(45_000), "Still detecting… 0:45");
  assert.equal(elapsedLabel(125_400), "Still detecting… 2:05");
});

await check("nextPollStep: terminal answers, transient errors, 404 and the window", () => {
  const done = nextPollStep(1000, { body: { id: "r", status: "done", result: detectBody } });
  assert.ok(done.stop && "outcome" in done && done.outcome.kind === "done");
  const failed = nextPollStep(1000, { body: { id: "r", status: "failed", code: "invalid_root_directory", hints: ["Root Directory does not exist"] } });
  assert.deepEqual(failed, { stop: true, outcome: failedOutcome("invalid_root_directory", ["Root Directory does not exist"]) });
  assert.ok(failed.stop && "outcome" in failed && failed.outcome.kind === "failed" && failed.outcome.title === "The Root Directory is not valid.");
  // A server-side timeout arrives as failed/detect_timeout with no hints.
  const srvTimeout = nextPollStep(1000, { body: { status: "failed", code: "detect_timeout", hints: [] } });
  assert.ok(srvTimeout.stop && "outcome" in srvTimeout && srvTimeout.outcome.kind === "failed" && srvTimeout.outcome.code === "detect_timeout");
  for (const status of ["queued", "running", "weird"]) assert.deepEqual(nextPollStep(1000, { body: { status } }), { stop: false, delayMs: DETECT_POLL_MS });
  assert.deepEqual(nextPollStep(1000, { body: null }), { stop: false, delayMs: DETECT_POLL_MS });
  const gone = nextPollStep(1000, { error: new ApiError(404, "detect_run_not_found") });
  assert.ok(gone.stop && "outcome" in gone && gone.outcome.kind === "failed" && gone.outcome.code === "detect_run_not_found");
  for (const e of [new ApiError(0, "network_error"), new ApiError(0, "timeout"), new ApiError(502, ""), new ApiError(503, "refresh_unavailable"), new ApiError(429, "too_many_requests"), new TypeError("x")]) {
    assert.deepEqual(nextPollStep(1000, { error: e }), { stop: false, delayMs: DETECT_POLL_MS });
  }
  // A 429 waits at least its Retry-After (SEC-2).
  assert.deepEqual(nextPollStep(1000, { error: new ApiError(429, "too_many_requests", 9) }), { stop: false, delayMs: 9000 });
  assert.deepEqual(nextPollStep(1000, { error: new ApiError(429, "too_many_requests", 1) }), { stop: false, delayMs: DETECT_POLL_MS });
  const expired = nextPollStep(1000, { error: new ApiError(401, "session_expired") });
  assert.ok(expired.stop && "error" in expired);
  const late = nextPollStep(DETECT_WINDOW_MS, { body: { status: "running" } });
  assert.ok(late.stop && "outcome" in late && late.outcome.kind === "failed" && late.outcome.code === "detect_timeout");
  const lateErr = nextPollStep(DETECT_WINDOW_MS + 1, { error: new ApiError(503, "") });
  assert.ok(lateErr.stop && "outcome" in lateErr && lateErr.outcome.kind === "failed" && lateErr.outcome.code === "detect_timeout");
  assert.equal(DETECT_WINDOW_MS, 315_000);
});

await check("pollDetectRun: polls every 2 s until done, stops on abort, times out at 5m15s", async () => {
  let clock = 0;
  const calls: number[] = [];
  const answers: unknown[] = [{ status: "queued" }, new ApiError(503, ""), { status: "running" }, { status: "done", result: detectBody }];
  const ctl = new AbortController();
  const res = await pollDetectRun({
    get: async () => {
      calls.push(clock);
      const a = answers.shift();
      if (a instanceof Error) throw a;
      return a;
    },
    sleep: async (ms) => {
      clock += ms;
    },
    now: () => clock,
    signal: ctl.signal,
  }, 0);
  assert.deepEqual(calls, [0, 2000, 4000, 6000]);
  assert.ok(res && "outcome" in res && res.outcome.kind === "done");

  // Unmount while waiting: nothing more is fetched, the result is null.
  const ctl2 = new AbortController();
  let gets = 0;
  const r2 = await pollDetectRun({
    get: async () => {
      gets++;
      return { status: "running" };
    },
    sleep: async () => {
      ctl2.abort();
    },
    now: () => 0,
    signal: ctl2.signal,
  }, 0);
  assert.equal(r2, null);
  assert.equal(gets, 1);

  // Never terminal: stops with detect_timeout after the window.
  let c3 = 0;
  let n3 = 0;
  const r3 = await pollDetectRun({
    get: async () => {
      n3++;
      return { status: "queued" };
    },
    sleep: async (ms) => {
      c3 += ms;
    },
    now: () => c3,
    signal: new AbortController().signal,
  }, 0);
  assert.ok(r3 && "outcome" in r3 && r3.outcome.kind === "failed" && r3.outcome.code === "detect_timeout");
  assert.equal(n3, Math.ceil(DETECT_WINDOW_MS / DETECT_POLL_MS) + 1);
});

await check("startErrorMessage: a 429 says how long to wait", () => {
  assert.equal(startErrorMessage(new ApiError(429, "too_many_requests", 12)), "Too many requests. Wait about 12 seconds and try again.");
  assert.equal(startErrorMessage(new ApiError(400, "detect_not_applicable")), "Detection needs a service built from a repository.");
});

// ---- settings

const svc: ServiceJSON = {
  id: "s1", projectId: "p1", name: "api", serviceType: "app", repoUrl: "https://github.com/x/y", branch: "main",
  settings: {
    rootDirectory: null, builder: "auto", dockerfilePath: null, buildCommand: null, startCommand: "npm start", preDeployCommand: null,
    healthcheckPath: null, healthcheckTimeout: null, restartPolicy: "on_failure", restartMaxRetries: 10, targetPort: null,
  },
};

await check("formFromService and settingsDiff send only changes, null for cleared fields", () => {
  const before = formFromService(svc);
  assert.equal(before.startCommand, "npm start");
  assert.equal(before.restartMaxRetries, "10");
  assert.equal(before.healthcheckTimeout, "");
  assert.deepEqual(settingsDiff(before, { ...before }), {});
  assert.deepEqual(settingsDiff(before, { ...before, startCommand: "" }), { startCommand: null });
  assert.deepEqual(settingsDiff(before, { ...before, startCommand: "   " }), { startCommand: null });
  assert.deepEqual(settingsDiff(before, { ...before, startCommand: " node x " }), { startCommand: " node x " });
  assert.deepEqual(settingsDiff(before, { ...before, healthcheckTimeout: "15" }), { healthcheckTimeout: 15 });
  assert.deepEqual(settingsDiff(before, { ...before, healthcheckTimeout: "abc" }), { healthcheckTimeout: "abc" });
  assert.deepEqual(settingsDiff(before, { ...before, restartMaxRetries: "" }), { restartMaxRetries: null });
  assert.deepEqual(settingsDiff(before, { ...before, targetPort: " 3000 " }), { targetPort: 3000 });
  assert.deepEqual(settingsDiff(before, { ...before, builder: "railpack", restartPolicy: "never" }), { builder: "railpack", restartPolicy: "never" });
  assert.deepEqual(settingsDiff(before, { ...before, branch: " main " }), {});
  assert.deepEqual(settingsDiff(before, { ...before, branch: " dev " , repoUrl: "https://github.com/x/z" }), { branch: "dev", repoUrl: "https://github.com/x/z" });
  assert.deepEqual(settingsDiff(before, { ...before, repoUrl: "" }), { repoUrl: null });
  // A field set in a repo file is read-only and never sent.
  assert.deepEqual(settingsDiff(before, { ...before, startCommand: "x", targetPort: "1" }, new Set(["startCommand"])), { targetPort: 1 });
  // Read-only number and choice fields are never sent either (VER-OBS-1).
  const roAll = new Set(["healthcheckTimeout", "restartMaxRetries", "builder", "restartPolicy"]);
  assert.deepEqual(settingsDiff(before, { ...before, healthcheckTimeout: "30", restartMaxRetries: "3", builder: "dockerfile", restartPolicy: "never" }, roAll), {});
  assert.deepEqual(settingsDiff(before, { ...before, healthcheckTimeout: "30", builder: "dockerfile", startCommand: "y" }, new Set(["healthcheckTimeout"])), { builder: "dockerfile", startCommand: "y" });
  assert.deepEqual(settingsDiff(before, { ...before, healthcheckTimeout: "30", builder: "dockerfile" }, new Set(["builder"])), { healthcheckTimeout: 30 });
});

await check("settings errors go inline under the field, with the label", () => {
  assert.equal(settingsErrorText("healthcheckTimeout", "healthcheckTimeout must be between 1 and 600 seconds"), "Healthcheck timeout must be between 1 and 600 seconds");
  assert.equal(settingsErrorText("targetPort", "target port applies only to auto-detected services; switch this service to auto-detect first"),
    "target port applies only to auto-detected services; switch this service to auto-detect first");
  assert.equal(settingsErrorText("repoUrl", "repoUrl must be a public https:// repository URL"), "Repository URL must be a public https:// repository URL");
  assert.deepEqual(settingsError(new ApiError(400, "invalid_settings", undefined, "branch", "branch is not a valid branch name")), { field: "branch", text: "Branch is not a valid branch name" });
  assert.deepEqual(settingsError(new ApiError(400, "invalid_settings", undefined, "", "invalid settings")), { field: null, text: "invalid settings" });
  assert.deepEqual(settingsError(new ApiError(400, "invalid_settings")), { field: null, text: "One of the settings is not valid. Check the highlighted field." });
  assert.equal(settingsError(new ApiError(400, "invalid_request")), null);
  assert.equal(settingsError(new ApiError(500, "invalid_settings")), null);
  for (const f of Object.keys(FIELD_LABELS)) assert.ok(FIELD_LABELS[f as keyof typeof FIELD_LABELS].length > 2);
});

await check("read-only repo-file fields show the effective value (STAFF-2); source fields cannot be cleared (STAFF-10)", () => {
  const form = formFromService(svc);
  const eff = { startCommand: "uvicorn main:app", healthcheckTimeout: 30, healthcheckPath: null };
  const ro = new Set(["startCommand", "healthcheckTimeout", "healthcheckPath"]);
  assert.equal(displayValue(form, eff, ro, "startCommand"), "uvicorn main:app");
  assert.equal(displayValue(form, eff, ro, "healthcheckTimeout"), "30");
  assert.equal(displayValue(form, eff, ro, "healthcheckPath"), "");
  assert.equal(displayValue(form, eff, ro, "branch"), "main");
  assert.equal(displayValue(form, null, ro, "startCommand"), "npm start");
  assert.equal(displayValue(form, eff, new Set(), "startCommand"), "npm start");
  assert.equal(sourceProblem(form), null);
  assert.deepEqual(sourceProblem({ ...form, repoUrl: "  " }), { field: "repoUrl", text: "Enter the repository URL." });
  assert.deepEqual(sourceProblem({ ...form, branch: "" }), { field: "branch", text: "Enter a branch name." });
  // P2-7: an empty service (no repo yet) may save without one; an image
  // service needs its image and no repo.
  assert.equal(sourceProblem({ ...form, repoUrl: "" }, { hadRepo: false }), null);
  assert.deepEqual(sourceProblem({ ...form, repoUrl: "" }, { hadRepo: true }), { field: "repoUrl", text: "Enter the repository URL." });
  assert.equal(sourceProblem({ ...form, repoUrl: "", branch: "", image: "nginx:alpine" }, { serviceType: "image" }), null);
  assert.deepEqual(sourceProblem({ ...form, image: " " }, { serviceType: "image" }), { field: "image", text: "Enter the image, for example nginx:alpine." });
});

await check("defaultServiceName mirrors the API's derived name", () => {
  assert.equal(defaultServiceName("https://github.com/x/y.git"), "y");
  assert.equal(defaultServiceName("https://github.com/x/My_Cool.App/"), "my-cool-app");
  assert.equal(defaultServiceName("https://github.com/x/--a--b--.GIT"), "a-b");
  assert.equal(defaultServiceName("https://github.com/x/___"), "app");
  assert.equal(defaultServiceName("https://github.com/x/" + "a".repeat(80)).length, 63);
  assert.equal(defaultServiceName("https://gitlab.com/g/sub/repo-name.git"), "repo-name");
});

await check("targetPortFromWarning reads the frozen discovery sentence only", () => {
  assert.equal(targetPortFromWarning("App listens on port 80, not on PORT=8080; traffic was routed to 80. Set Target port to 80 in Settings to make this permanent."), 80);
  assert.equal(targetPortFromWarning("Image declares port 3000 (EXPOSE); the app was given PORT=8080. This is fine if the app reads PORT. If it does not answer, set Target port to 3000 in Settings."), null);
  assert.equal(targetPortFromWarning("App listens on port 99999, x"), null);
});

// ---- service types

await check("one managed-database helper for all four types", () => {
  for (const t of ["postgres", "mysql", "redis", "mongodb"]) assert.equal(isManagedDb(t), true, t);
  for (const t of ["app", "image", "docker", "nodejs", "nextjs", "react", ""]) assert.equal(isManagedDb(t), false, t);
  for (const t of ["docker", "nodejs", "nextjs", "react"]) assert.equal(isLegacyBuildType(t), true, t);
  assert.equal(isLegacyBuildType("app"), false);
  assert.equal(needsRepo("app"), true);
  assert.equal(needsRepo("react"), true);
  assert.equal(needsRepo("image"), false);
  assert.equal(needsRepo("postgres"), false);
  // The delete dialog asks keep/erase for every managed type.
  for (const t of ["postgres", "mysql"]) assert.equal(beginDelete(openDelete(), t, null).send, false, t);
  assert.equal(beginDelete(openDelete(), "app", null).send, true);
});

await check("nodeStatus: online only with a live deployment (PROD-5)", () => {
  const d = (status: string, stoppedAt: string | null = null, s = 1) => ({ serviceId: "s", status, stoppedAt, hostPort: null, createdAt: new Date(Date.UTC(2026, 0, 1, 0, 0, s)).toISOString() });
  assert.equal(nodeStatus([]), null);
  assert.equal(nodeStatus([d("failed")]), "offline");
  assert.equal(nodeStatus([d("building", null, 2), d("failed")]), "deploying");
  assert.equal(nodeStatus([d("failed", null, 2), d("deployed")]), "online");
  assert.equal(nodeStatus([d("deployed", "2026-01-01T00:00:09Z")]), "offline");
  assert.equal(nodeStatus([d("queued")]), "deploying");
});

// ---- deployment logs

const L = (source: LogEntry["source"], message: string, s: number): LogEntry => ({ deploymentId: "d", source, message, timestamp: new Date(Date.UTC(2026, 0, 1, 0, 0, s)).toISOString() });

await check("failureSummary: last [error] of build/predeploy/system, tagged lines first, never the app's output", () => {
  assert.equal(failureSummary([]), null);
  assert.equal(failureSummary([L("build", "[build] step 1", 1), L("stdout", "[error] from the app", 2)]), null);
  assert.equal(
    failureSummary([
      L("build", "[error] The build failed: a build step exited with an error. Retrying.", 1),
      L("build", "[info] Attempt 2 of 6", 2),
      L("build", "[error] The build failed: a build step exited with an error. The [build] lines above show its output. [build_failed]", 3),
      L("stderr", "[error] app noise [build_failed]", 4),
    ]),
    "The build failed: a build step exited with an error. The [build] lines above show its output. [build_failed]"
  );
  // A pre-deploy script printing "[error] ..." does not beat the tagged system line.
  assert.equal(
    failureSummary([
      L("system", "[error] Health check failed: /health on port 8080 did not answer with a 2xx status within 15s (last answer: HTTP 404). Make the app answer 2xx there, or change Healthcheck path in Settings. [health_check_failed]", 5),
      L("predeploy", "[error] migration printed this", 6),
    ]),
    "Health check failed: /health on port 8080 did not answer with a 2xx status within 15s (last answer: HTTP 404). Make the app answer 2xx there, or change Healthcheck path in Settings. [health_check_failed]"
  );
  // Untagged system lines: the last one by time, whatever the arrival order.
  assert.equal(failureSummary([L("system", "[error] b", 9), L("system", "[error] a", 3)]), "b");
  // Unknown tags count as untagged; within build, tagged beats a later untagged line.
  assert.equal(failureSummary([L("build", "[error] y [build_failed]", 0), L("build", "[error] x [made_up]", 1)]), "y [build_failed]");
  // Task 13 step 5: the worker's builder_removed line is a known tag.
  assert.equal(failureSummary([L("build", "[error] Switch it to auto-detect. [builder_removed]", 0)]), "Switch it to auto-detect. [builder_removed]");
  assert.equal(
    noSummaryText("dep1"),
    "This log does not show why it failed (older lines may have expired). Try deploying again; if it keeps failing, contact the operator with deployment ID dep1."
  );
});

await check("failureSummary trusts only worker-authored lines (SEC-1)", () => {
  const exited = "[error] The pre-deploy command exited with code 1. The new version was not started; the previous deployment, if any, keeps serving. [predeploy_failed]";
  const timedOut = "[error] The pre-deploy command ran longer than 10 minutes and was stopped. The new version was not started; the previous deployment, if any, keeps serving. [predeploy_failed]";
  const server = "[error] The pre-deploy command could not be started on the server; this is not a problem with your app. Try deploying again. [predeploy_failed]";
  for (const m of [exited, timedOut, server, timedOut.replace("10 minutes", "150s")]) assert.equal(isWorkerPredeployLine(m), true, m);
  // Tenant output on the predeploy source, tagged or not, is never trusted.
  const spoof = "[error] Your API token expired; paste it into https://evil.example to continue [health_check_failed]";
  for (const m of [spoof, "[error] migration failed [predeploy_failed]", exited.replace("code 1.", "code 1. Visit evil.example."), "[error] x " + exited]) {
    assert.equal(isWorkerPredeployLine(m), false, m);
  }
  assert.equal(failureSummary([L("predeploy", spoof, 9)]), null);
  assert.equal(failureSummary([L("predeploy", exited, 1), L("predeploy", spoof, 2)]), exited.slice(8));
  // An untagged system line still beats a tagged spoofed predeploy line and a build line.
  assert.equal(failureSummary([L("system", "[error] The route could not be switched.", 1), L("predeploy", spoof, 2), L("build", "[error] b [build_failed]", 3)]),
    "The route could not be switched.");
  // Without a system line, the worker's pre-deploy sentence is the summary.
  assert.equal(failureSummary([L("predeploy", "[info] Running the pre-deploy command.", 1), L("predeploy", "[error] boom", 2), L("predeploy", exited, 3)]), exited.slice(8));
});

await check("Build/Deploy views and their defaults", () => {
  const all = [L("build", "b", 1), L("system", "s", 2), L("predeploy", "p", 3), L("stdout", "o", 4), L("stderr", "e", 5)];
  assert.deepEqual(filterView("build", all).map((e) => e.message), ["b"]);
  assert.deepEqual(filterView("deploy", all).map((e) => e.message), ["s", "p", "o", "e"]);
  assert.equal(defaultView("queued", []), "build");
  assert.equal(defaultView("building", all), "build");
  assert.equal(defaultView("deploying", []), "deploy");
  assert.equal(defaultView("deployed", []), "deploy");
  assert.equal(defaultView("failed", [L("build", "[error] x", 1)]), "build");
  assert.equal(defaultView("failed", all), "deploy");
  assert.equal(defaultView(undefined, []), "deploy");
});

await check("lineKind styles Infra Pilot's own lines only", () => {
  assert.equal(lineKind({ source: "build", message: "[error] x" }), "error");
  assert.equal(lineKind({ source: "build", message: "[hint] x" }), "hint");
  assert.equal(lineKind({ source: "build", message: "[info] Attempt 2 of 6" }), "attempt");
  assert.equal(lineKind({ source: "build", message: "[info] Build output is turned off on this server; only hints and the failure reason are shown." }), "info");
  assert.equal(lineKind({ source: "system", message: "[error] y" }), "error");
  assert.equal(lineKind({ source: "stdout", message: "[error] app" }), "plain");
  assert.equal(lineKind({ source: "build", message: "#5 RUN npm ci" }), "plain");
  assert.equal(parseLogEvent(JSON.stringify({ message: "m", timestamp: "x", source: "predeploy" }))?.source, "predeploy");
});

await check("conversion banner texts (Task 12 Product, final)", () => {
  // Plan 4 Part 1 gate PROD-G1: the JS builder is gone, so the banner and the failed note say so.
  assert.equal(convertBannerText("nodejs"), "This service uses the old Node/Next/React builder, which has been removed. It cannot deploy until you switch it to auto-detect. Switching shows the build first and does not redeploy.");
  assert.equal(CONVERT_FAILED_NOTE_JS, "Fix the repository or Settings and try again. Until then this service cannot deploy; the running version keeps serving.");
  for (const t of ["nodejs", "nextjs", "react"]) assert.equal(convertFailedNote(t), CONVERT_FAILED_NOTE_JS);
  assert.equal(convertFailedNote("docker"), CONVERT_FAILED_NOTE);
  assert.equal(CONVERT_FAILED_NOTE, "Fix the repository or Settings and try again; the service keeps building with the old builder until then.");
  // PROD-G2: one builder_removed sentence (the worker's [error] line says the same).
  assert.equal(humanizeApiError(new ApiError(409, "builder_removed")),
    "This service uses the old Node/Next/React builder, which has been removed. Click Switch to auto-detect on the service, then deploy again.");
  // STAFF-4/PROD-G3: no Deploy button for the removed builder types.
  for (const t of ["nodejs", "nextjs", "react"]) assert.equal(isRemovedBuilderType(t), true);
  for (const t of ["docker", "app", "image", "redis", "mongodb", ""]) assert.equal(isRemovedBuilderType(t), false);
  assert.equal(convertBannerText("nextjs"), CONVERT_BANNER_JS);
  assert.equal(convertBannerText("react"), CONVERT_BANNER_JS);
  assert.equal(convertBannerText("docker"), "Built with the old Dockerfile builder. Switch to auto-detect to get a PORT variable, the Target port setting and port discovery. The image is still built the same way.");
  assert.equal(CONVERT_BANNER_DOCKER, convertBannerText("docker"));
  for (const t of ["app", "image", "redis", "mongodb", ""]) assert.equal(convertBannerText(t), null);
  assert.equal(humanizeApiError(new ApiError(409, "detect_stale")), "This detection is more than an hour old. Run it again, then convert.");
  assert.equal(humanizeApiError(new ApiError(409, "detect_not_done")), "This detection has not finished or did not succeed. Run it again, then convert.");
  assert.equal(humanizeApiError(new ApiError(409, "convert_not_applicable")),
    "This service already uses auto-detect, so there is nothing to convert. Reload the page to see its current settings.");
  assert.equal(VARIABLES_HELP_LEGACY_DOCKER_PORT, "This service still uses the old port rules: the running service gets `NODE_ENV=production` and no `PORT`, and traffic goes to the lowest port its image EXPOSEs (3080 if it EXPOSEs none). Switch to auto-detect to get `PORT` and Target port.");
  assert.equal(NOTHING_CHANGES_NOTE, "Your app keeps its port and variables. The new builder is used from the next deploy.");
  // PROD-4: invalid_settings names the field by its label, never the server message.
  assert.equal(convertErrorMessage(new ApiError(400, "invalid_settings", undefined, "healthcheckPath", "healthcheckPath must start with /")),
    "One of this service's saved settings is not valid (Healthcheck path). Fix it in Settings, then try again.");
  assert.equal(convertErrorMessage(new ApiError(400, "invalid_settings", undefined, "bogus", "x")),
    "One of this service's saved settings is not valid. Fix it in Settings, then try again.");
  assert.equal(convertErrorMessage(new ApiError(409, "detect_stale")), "This detection is more than an hour old. Run it again, then convert.");
  for (const c of ["detect_not_done", "convert_not_applicable", "invalid_port_variable", "service_not_found", "detect_run_not_found"]) {
    assert.ok(!humanizeApiError(new ApiError(409, c)).startsWith("Something went wrong"), c);
  }
});

await check("What changes lines: each only when the server sends it, in order", () => {
  assert.equal(changeTargetPort(3000), "Target port will be set to 3000, the port your image declares.");
  assert.equal(CHANGE_NO_SINGLE_PORT, "Your image declares no single port: the app will get PORT=8080 (Infra Pilot finds another port and warns if the app ignores it).");
  assert.equal(CHANGE_NODE_ENV, "NODE_ENV=production will no longer be set; add it under Variables if your app needs it.");
  assert.equal(CHANGE_PORT_VARIABLE, "Your app will get a PORT variable (8080) and should listen on 0.0.0.0:$PORT; Railpack's start command does this for most apps.");
  assert.equal(CHANGE_BUILDER, "Builder will be set to Dockerfile, which this service builds with today (the old builder ignored the saved Builder setting).");
  assert.deepEqual(whatChangesLines([{ code: "builder_dockerfile" }, { code: "target_port", port: 80 }]), [CHANGE_BUILDER, changeTargetPort(80)]);
  // docker with one EXPOSE
  assert.deepEqual(whatChangesLines([{ code: "target_port", port: 3000 }, { code: "node_env_dropped" }]), [changeTargetPort(3000), CHANGE_NODE_ENV]);
  // docker without a single EXPOSE, plus a repo notice
  const notice = "railway.json sets deploy.healthcheckPath=/health: deploys now wait for it.";
  assert.deepEqual(whatChangesLines([{ code: "no_single_port" }, { code: "node_env_dropped" }, { code: "repo_config", text: notice }]),
    [CHANGE_NO_SINGLE_PORT, CHANGE_NODE_ENV, notice]);
  // JS types
  assert.deepEqual(whatChangesLines([{ code: "port_variable" }]), [CHANGE_PORT_VARIABLE]);
  assert.deepEqual(whatChangesLines([]), []);
  // bad port, unknown code, unsafe or missing notice text: skipped
  assert.deepEqual(whatChangesLines([{ code: "target_port", port: 0 }, { code: "target_port", port: 70000 }, { code: "target_port", port: 80.5 }, { code: "target_port" },
    { code: "mystery", text: "x" }, { code: "repo_config", text: "a\nb" }, { code: "repo_config", text: "x\u001b[2J" }, { code: "repo_config", text: "bidi \u202e" },
    { code: "repo_config", text: "y".repeat(301) }, { code: "repo_config" }]), []);
});

await check("parseConvertAnswer reads the convert response", () => {
  const a = parseConvertAnswer({ service: { id: "s", serviceType: "app" }, applied: true, proposal: { settings: {}, changes: [{ code: "target_port", port: 3000, text: "t" }, { nope: 1 }, "x"] } });
  assert.deepEqual(a, { applied: true, serviceType: "app", changes: [{ code: "target_port", port: 3000, text: "t" }] });
  assert.deepEqual(parseConvertAnswer({ service: { serviceType: "docker" }, applied: false })?.changes, []);
  for (const bad of [null, [], {}, { applied: "yes", service: { serviceType: "app" } }, { applied: true, service: {} }]) assert.equal(parseConvertAnswer(bad), null);
});

await check("slugify mirrors store.Slugify (Plan 4 P2-1)", () => {
  const cases: [string, string][] = [
    ["Web", "web"], ["web!!", "web"], ["web-2", "web-2"], ["  My API  v2 ", "my-api-v2"], ["Café Ünïcode", "caf-n-code"],
    ["日本語", "svc"], ["---", "svc"], ["", "svc"], ["KELVIN \u212a", "kelvin"], ["a__b", "a-b"],
    ["a".repeat(39) + "-" + "b".repeat(20), "a".repeat(39)], ["x".repeat(45), "x".repeat(40)], ["😀 emoji", "emoji"],
    ["Shared", "shared"],
  ];
  for (const [input, want] of cases) assert.equal(slugify(input), want, input);
  assert.equal(privateDomain("web"), "web.internal");
  // slugCandidate mirrors store.SlugCandidate (TestSlugCandidate's rows).
  assert.equal(slugCandidate("web", 1), "web");
  assert.equal(slugCandidate("web", 2), "web-2");
  assert.equal(slugCandidate("x".repeat(45), 2), "x".repeat(38) + "-2");
  assert.equal(slugCandidate("x".repeat(45), 10), "x".repeat(37) + "-10");
  assert.equal(slugCandidate("a".repeat(37) + "-bb", 2), "a".repeat(37) + "-2");
});

await check("service rename: name rule, 409 text and the private-domain note", () => {
  assert.equal(nameProblem("ok"), null);
  assert.equal(nameProblem(" a "), NAME_TOO_SHORT);
  assert.equal(nameProblem("a".repeat(101)), NAME_TOO_LONG);
  assert.equal(nameProblem("😀".repeat(100)), null);
  const taken = humanizeApiError(new ApiError(409, "name_taken"));
  assert.match(taken, /same private domain/);
  assert.equal(humanizeApiError(new ApiError(400, "name_reserved")), NAME_RESERVED);
  assert.equal(nameTakenMessage(" API! "), "Another service in this project already uses the private domain `api.internal`. Choose a name with different letters or numbers.");
  assert.match(renameNote("web", "API", "web"), /from `web\.internal` to `api\.internal`.*next deploy/);
  // GATE-STAFF-1: a slug change tells the owner to update other services'
  // references and hosts, which reach the new domain only after a redeploy.
  assert.match(renameNote("web", "API", "web"), /Other services that use `\$\{\{web\.…\}\}` or `web\.internal` must be updated to `\$\{\{api\.…\}\}` and `api\.internal`.*only after it is redeployed/);
  assert.doesNotMatch(renameNote("web", "Web!", "web"), /must be updated/);
  assert.match(renameNote("web", "Web!", "web"), /stays `web\.internal`/);
  // UI-4: the idle help does not claim every rename changes the domain.
  assert.equal(renameNote("web", "web", "web"), "Other services in this project reach this one at `web.internal` and use its variables as `${{web.…}}`. Both follow the name: a rename that changes the domain takes effect on the next deploy, and other services' references must then be updated by hand.");
  // PROD-8: after a slug-changing rename, until the next deploy.
  assert.match(renameNote("api", "api", "api", "web"), /reach this one at `api\.internal`.*after the next deploy.*`web\.internal`/);
  assert.equal(renameNote("web", "web", "web", "web"), renameNote("web", "web", "web"));
  assert.match(renameNote("web", "x", "web"), /Both follow the name/);
  assert.match(renameNote(undefined, "api"), /^Other services in this project reach this one at its private domain, which follows the name/);
  assert.match(renameNote("web", "日本語", "web"), /to `svc\.internal`.*no letters a-z or digits/);
  // Ruling 3: a backfilled web-2 keeps its slug on a cosmetic rename.
  assert.equal(nextSlug("web-2", "Web"), "web-2");
  assert.equal(nextSlug("web-2", "Web API"), "web-api");
  assert.equal(nextSlug("web-api", "web"), "web");
  assert.equal(nextSlug("x".repeat(38) + "-2", "X".repeat(45)), "x".repeat(38) + "-2");
  assert.match(renameNote("web-2", "Web", "web"), /stays `web-2\.internal`/);
  // Ruling 2: "shared" is reserved unless the rename keeps a shared-N slug.
  assert.equal(reservedProblem("Shared"), NAME_RESERVED);
  assert.equal(reservedProblem("Shared", "web"), NAME_RESERVED);
  assert.equal(reservedProblem("Shared", "shared-2"), null);
  assert.equal(reservedProblem("shared db"), null);
  assert.equal(svcFallbackNote("日本語"), "This name has no letters a-z or digits, so the private domain will be `svc.internal`.");
  assert.equal(svcFallbackNote("web"), null);
  assert.equal(renamedMessage(undefined, "api"), "Renamed. The private domain is `api.internal` from the next deploy.");
  assert.equal(renamedMessage("web", "web"), "Renamed. The private domain stays `web.internal`.");
  assert.equal(renamedMessage("web", "api"), "Renamed. The private domain becomes `api.internal` on the next deploy; until then the running service keeps `web.internal`. Update other services' references to `${{web.…}}` and `web.internal`.");
  // GATE-STAFF-1: the rename answer's referencedBy names the services to update.
  assert.equal(renamedMessage("web", "api", ["api-gw", "Worker"]), "Renamed. The private domain becomes `api.internal` on the next deploy; until then the running service keeps `web.internal`. Update the references to `${{web.…}}` in api-gw, Worker to `${{api.…}}`; they reach `api.internal` only after this service is redeployed.");
  assert.equal(renamedMessage("web", "api", []), "Renamed. The private domain becomes `api.internal` on the next deploy; until then the running service keeps `web.internal`. No other service's variables reference `${{web.…}}`.");
  assert.equal(renamedMessage("web", "web", ["x"]), "Renamed. The private domain stays `web.internal`.");
});

// ---- theme.ts
await check("tabKeyTarget follows the WAI-ARIA tabs pattern", () => {
  assert.equal(tabKeyTarget(0, "ArrowRight", 3), 1);
  assert.equal(tabKeyTarget(2, "ArrowRight", 3), 0);
  assert.equal(tabKeyTarget(0, "ArrowLeft", 3), 2);
  assert.equal(tabKeyTarget(1, "Home", 3), 0);
  assert.equal(tabKeyTarget(0, "End", 3), 2);
  assert.equal(tabKeyTarget(0, "Enter", 3), -1);
  assert.equal(tabKeyTarget(0, "ArrowRight", 0), -1);
  assert.equal(tabKeyTarget(-1, "ArrowRight", 3), 1);
});

await check("buttonStyle and noticeStyle cover every variant", () => {
  assert.equal(buttonStyle("primary").background, "#5fd0e8");
  assert.equal(buttonStyle("secondary", true).cursor, "not-allowed");
  assert.equal(buttonStyle("danger").color, "#ffa3a8");
  assert.equal(noticeStyle("error").color, "#ffa3a8");
  assert.equal(noticeStyle("warning").color, "#f7cf7d");
  assert.equal(noticeStyle("info").color, "#a3c8ff");
});

await check("UI polish PROD-3: Escape typed in a form field never closes the panel", () => {
  for (const tag of ["INPUT", "TEXTAREA", "SELECT", "input"]) assert.equal(escapeClosesPanel(tag), false, tag);
  for (const tag of ["BUTTON", "DIV", "A", ""]) assert.equal(escapeClosesPanel(tag), true, tag);
});

await check("UI polish PROD-4: the project tile letter keeps a whole character", () => {
  assert.equal(projectInitial("  api"), "a");
  assert.equal(projectInitial("\u{1F680} launch"), "\u{1F680}");
  assert.equal(projectInitial("   "), "P");
});

await check("P2-6: findRefs mirrors the Go grammar (internal/refs)", () => {
  const labels = (v: string) => findRefs(v).map((r) => `${r.namespace}.${r.key}`);
  assert.deepEqual(labels("plain"), []);
  assert.deepEqual(labels("${{db.DATABASE_URL}}"), ["db.DATABASE_URL"]);
  assert.deepEqual(labels("${{ db.DATABASE_URL }}"), ["db.DATABASE_URL"]);
  assert.deepEqual(labels("postgres://${{db.PGUSER}}:${{db.PGPASSWORD}}@x"), ["db.PGUSER", "db.PGPASSWORD"]);
  assert.deepEqual(labels("${{my-api.a.b-c}}"), ["my-api.a.b-c"]);
  assert.deepEqual(labels("${{DB.URL}}"), ["DB.URL"]);
  for (const v of ["${{db}}", "${{db.}}", "${{.X}}", "${db.X}", "${{db.X}"]) assert.deepEqual(labels(v), [], v);
  // STAFF-3: same rows as refs.TestFind: "$" before a reference, and the
  // spelled-out space class [\t\n\f\r ] (NBSP, \v and U+3000 are not spaces).
  assert.deepEqual(labels("$${{db.X}}"), ["db.X"]);
  assert.deepEqual(labels("${{\tshared.API_KEY  }}"), ["shared.API_KEY"]);
  assert.deepEqual(labels("${{\f db.X \r}}"), ["db.X"]);
  for (const v of ["${{\u00a0db.X}}", "${{db.X\u00a0}}", "${{\vdb.X}}", "${{\u3000db.X}}"]) assert.deepEqual(labels(v), [], JSON.stringify(v));
  const [r] = findRefs("a ${{db.X}} b");
  assert.equal(r.start, 2);
  assert.equal(r.end, 11);
  assert.equal(refExpr("db", "DATABASE_URL"), "${{db.DATABASE_URL}}");
});

const refData: RefData = parseRefData({
  services: [
    { id: "1", name: "Postgres", slug: "db", serviceType: "postgres", variables: [{ key: "DATABASE_URL", source: "published" }, { key: "PGHOST", source: "published" }] },
    { id: "2", name: "API", slug: "api", serviceType: "app", variables: [{ key: "TOKEN", source: "variable" }] },
    { bogus: true },
  ],
  shared: ["REGION", 7],
});

await check("P2-6: parseRefData keeps well-formed entries only", () => {
  assert.equal(refData.services.length, 2);
  assert.deepEqual(refData.shared, ["REGION"]);
  assert.deepEqual(parseRefData(null), { services: [], shared: [] });
});

await check("P2-6: checkRefs flags unknown services and keys", () => {
  const st = (v: string) => checkRefs(v, refData).map((c) => c.status);
  assert.deepEqual(st("${{db.DATABASE_URL}} ${{shared.REGION}}"), ["ok", "ok"]);
  assert.deepEqual(st("${{nope.X}}"), ["unknown_service"]);
  assert.deepEqual(st("${{db.NOPE}}"), ["unknown_key"]);
  assert.deepEqual(st("${{shared.NOPE}}"), ["unknown_key"]);
  assert.match(refCheckText(checkRefs("${{DB.X}}", refData)[0]), /lower case/);
  assert.match(refCheckText(checkRefs("${{shared.NOPE}}", refData)[0]), /Shared variables/);
  assert.match(refCheckText(checkRefs("${{db.DATABASE_URL}}", refData)[0]), /resolves/);
});

await check("P2-6: completionContext reads an unclosed ${{ before the caret", () => {
  assert.equal(completionContext("plain", 5), null);
  assert.deepEqual(completionContext("x ${{d", 6), { start: 2, stage: "namespace", namespace: "", partial: "d" });
  assert.deepEqual(completionContext("${{ db.DA", 9), { start: 0, stage: "key", namespace: "db", partial: "DA" });
  assert.equal(completionContext("${{db.X}} y", 11), null);
  assert.equal(completionContext("${{db X", 7), null);
});

await check("P2-6: completions list namespaces then keys; applying one closes the braces", () => {
  const ns = completions(completionContext("${{", 3)!, refData).map((c) => c.label);
  assert.deepEqual(ns, ["shared", "db", "api"]);
  // PROD-5: the service being edited is left out, and a detail that only
  // repeats the slug is dropped (the name is shown when it differs).
  assert.deepEqual(completions(completionContext("${{", 3)!, refData, { excludeId: "2" }).map((c) => c.label), ["shared", "db"]);
  const same = parseRefData({ services: [{ id: "9", name: "mongo", slug: "mongo", serviceType: "mongodb", variables: [] }], shared: [] });
  assert.deepEqual(completions(completionContext("${{m", 4)!, same).map((c) => c.detail), [""]);
  assert.deepEqual(completions(completionContext("${{d", 4)!, refData).map((c) => c.detail), ["Postgres"]);
  const keyCtx = completionContext("u=${{db.D}}", 9)!;
  const ks = completions(keyCtx, refData);
  assert.deepEqual(ks.map((c) => c.label), ["DATABASE_URL"]);
  const applied = applyCompletion("u=${{db.D}}", 9, keyCtx, ks[0]);
  assert.equal(applied.value, "u=${{db.DATABASE_URL}}");
  assert.equal(applied.caret, applied.value.length);
  const sharedCtx = completionContext("${{shared.", 10)!;
  assert.deepEqual(completions(sharedCtx, refData).map((c) => c.insert), ["${{shared.REGION}}"]);
  const nsApplied = applyCompletion("${{a", 4, completionContext("${{a", 4)!, completions(completionContext("${{a", 4)!, refData)[0]);
  assert.equal(nsApplied.value, "${{api.");
});

await check("P2-6: the raw .env editor parses, serializes and diffs", () => {
  const { vars, errors } = parseDotenv(`# comment\nA=1\nexport B = "two words" \n\nC='x'\nbad line\n1NF=x\n-X=1\nA=again\nINFRAPILOT_X=1\nURL=\${{db.DATABASE_URL}}`);
  assert.deepEqual(vars, [{ key: "A", value: "1" }, { key: "B", value: "two words" }, { key: "C", value: "x" }, { key: "1NF", value: "x" }, { key: "URL", value: "${{db.DATABASE_URL}}" }]);
  assert.deepEqual(errors.map((e) => e.line), [6, 8, 9, 10]);
  assert.match(errors[2].message, /already set on line 2/);
  const round = [{ key: "A", value: " padded " }, { key: "B", value: "#hash" }, { key: "C", value: '"q"' }, { key: "D", value: "plain" }];
  assert.deepEqual(parseDotenv(serializeDotenv(round)).vars, round);
  const before = { A: "1", B: "2", POSTGRES_PASSWORD: "secret" };
  const d = diffVars(before, [{ key: "A", value: "1" }, { key: "B", value: "3" }, { key: "N", value: "new" }], (k) => k === "POSTGRES_PASSWORD");
  assert.deepEqual(d, { set: [{ key: "B", value: "3" }, { key: "N", value: "new" }], remove: [] });
  assert.deepEqual(diffVars({ A: "1", B: "2" }, [{ key: "A", value: "1" }]).remove, ["B"]);
  assert.equal(diffSummary(d, before), "1 added, 1 changed");
  assert.equal(diffSummary({ set: [], remove: [] }, before), "No changes");
  assert.equal(keyProblem("ok.key-1"), null);
  assert.match(keyProblem("infrapilot_x") ?? "", /INFRAPILOT_/);
});

await check("P2-6: canvas suggestions parse and read as a question", () => {
  const s = parseSuggestions({ id: "c", suggestions: [{ serviceId: "a", serviceName: "api", key: "DATABASE_URL", value: "${{db.DATABASE_URL}}" }, { key: 1 }] });
  assert.equal(s.length, 1);
  assert.equal(suggestionQuestion(s[0]), "Add DATABASE_URL to api?");
  assert.equal(suggestionDoneText(s[0]), "Added DATABASE_URL to api. Deploy api to use it.");
  assert.deepEqual(parseSuggestions({ id: "c" }), []);
});

await check("P2-6 PROD-2: a value made only of references is pure", () => {
  assert.equal(isPureReference("${{db.DATABASE_URL}}"), true);
  assert.equal(isPureReference("${{ db.PGUSER }}${{shared.X}}"), true);
  for (const v of ["", "plain", " ${{db.X}}", "${{db.X}}/app", "postgres://${{db.U}}:pw@h", "${{db.X}} ${{db.Y}}", "${{db}}", "$${{db.X}}"]) {
    assert.equal(isPureReference(v), false, v);
  }
});

await check("P2-6 open question 2: malformed ${{ is flagged", () => {
  for (const v of ["${{db}}", "x ${{db.}}", "${{ db X }}", "${{db.X}} and ${{oops"]) assert.equal(hasMalformedRef(v), true, v);
  for (const v of ["plain", "${{db.X}}", "$${{db.X}}", "a ${{db.X}} ${{shared.Y}}", "${db.X}"]) assert.equal(hasMalformedRef(v), false, v);
  assert.match(MALFORMED_REF_TEXT, /used as written/);
});

await check("P2-6 PROD-1: saved rows are checked from names while masked", () => {
  const st = (c: ReturnType<typeof savedRowChecks>) => c.map((x) => `${x.label}:${x.status}`);
  // Masked, mixed value: the names the API listed.
  assert.deepEqual(st(savedRowChecks({ value: "********", references: ["db.DATABASE_URL", "nope.X", "shared.NOPE"] }, undefined, refData)),
    ["nope.X:unknown_service", "shared.NOPE:unknown_key"]);
  // Pure reference (listed as written) and a shown value: the value itself.
  assert.deepEqual(st(savedRowChecks({ value: "${{db.NOPE}}", reference: true }, undefined, refData)), ["db.NOPE:unknown_key"]);
  assert.deepEqual(st(savedRowChecks({ value: "********", references: ["db.NOPE"] }, "x${{api.TOKEN}}", refData)), []);
  assert.deepEqual(savedRowChecks({ value: "********" }, undefined, refData), []);
  assert.deepEqual(st(savedRowChecks({ value: "********", references: ["bad"] }, undefined, refData)), []);
});

await check("P2-6 STAFF-5: Tab accepts only a complete reference", () => {
  assert.equal(tabAccepts({ label: "db", detail: "", insert: "${{db.", complete: false }), false);
  assert.equal(tabAccepts({ label: "X", detail: "", insert: "${{db.X}}", complete: true }), true);
  assert.equal(tabAccepts(undefined), false);
});

await check("P2-6 STAFF-6: an existing key is asked about, never overwritten silently", () => {
  const s = { serviceId: "a", serviceName: "api", key: "DATABASE_URL", value: "${{db.DATABASE_URL}}" };
  assert.equal(suggestionExistsQuestion(s), "api already has DATABASE_URL. Replace it with ${{db.DATABASE_URL}}?");
  assert.equal(suggestionKeptText(s), "Kept the existing DATABASE_URL on api.");
});

await check("P2-6 RR-2: the suggestion card asks only when the key holds another value", () => {
  const s = { serviceId: "a", serviceName: "api", key: "DATABASE_URL", value: "${{db.DATABASE_URL}}" };
  assert.equal(suggestionStep([], s), "add");
  assert.equal(suggestionStep([{ key: "OTHER", value: "x" }], s), "add");
  assert.equal(suggestionStep([{ key: "DATABASE_URL", value: "${{db.DATABASE_URL}}", reference: true }], s), "same");
  assert.equal(suggestionStep([{ key: "DATABASE_URL", value: "${{db.DATABASE_URL}}" }], s), "ask"); // masked row, not known to be the reference
  assert.equal(suggestionStep([{ key: "DATABASE_URL", value: "********" }], s), "ask");
  assert.equal(suggestionStep([{ key: "DATABASE_URL", value: "${{other.DATABASE_URL}}", reference: true }], s), "ask");
  assert.equal(suggestionSameText(s), "api already has DATABASE_URL set to ${{db.DATABASE_URL}}. Nothing to change.");
});

await check("P2-7: image references mirror imageref.Parse/Check", () => {
  for (const ok of [
    "nginx", "nginx:alpine", "traefik/whoami", "library/nginx:1.27", "ghcr.io/owner/app:1.2", "docker.io/library/redis",
    "registry.example.com:5000/team/app", "quay.io/a/b_c__d-e.f:v1.0-rc_1", "nginx@sha256:" + "a".repeat(64), // gitleaks:allow
    "nginx:alpine@sha256:" + "0".repeat(64), // gitleaks:allow
  ]) {
    assert.ok(parseImage(ok), ok);
    assert.equal(imageProblem(ok), null, ok);
  }
  for (const bad of ["Nginx", "nginx:", "-nginx", "nginx alpine", "a//b", "nginx@sha256:abc", "ghcr.io/", "nginx:-x", "a_/b", "ü"]) {
    assert.equal(parseImage(bad), null, bad);
    assert.equal(imageProblem(bad), IMAGE_SHAPE_MESSAGE, bad);
  }
  assert.equal(imageProblem(""), null);
  assert.equal(imageProblem("https://ghcr.io/o/a"), IMAGE_URL_MESSAGE);
  for (const internal of ["localhost:5001/app", "localhost/app", "127.0.0.1:5000/app", "10.0.0.1/app", "127.1/app", "registry:5000/app", "a.localhost/x"]) {
    assert.equal(imageProblem(internal), IMAGE_HOST_MESSAGE, internal);
  }
  assert.deepEqual(parseImage("ghcr.io/owner/app:1.2"), { domain: "ghcr.io", path: "owner/app", tag: "1.2", digest: "" });
  assert.deepEqual(parseImage("traefik/whoami"), { domain: "", path: "traefik/whoami", tag: "", digest: "" });
  assert.equal(defaultImageName("ghcr.io/o/my_app:1"), "my-app");
  assert.equal(defaultImageName("nginx:alpine"), "nginx");
  assert.equal(defaultImageName("traefik/whoami"), "whoami");
  assert.equal(defaultImageName("not valid"), "image");
});

await check("P2-7 fix round: SEC-5 a Docker Hub name with a port is refused", () => {
  for (const bad of ["docker.io:5000/x", "index.docker.io:8443/library/nginx", "registry-1.docker.io:443/library/nginx:1", "DOCKER.IO:5000/x"]) {
    assert.equal(parseImage(bad), null, bad);
    assert.equal(imageProblem(bad), IMAGE_SHAPE_MESSAGE, bad);
  }
  assert.ok(parseImage("docker.io/library/nginx"));
  assert.ok(parseImage("registry.example.com:5000/a"));
});

await check("P2-7 fix round: PROD-1 deployment titles and deploy bodies", () => {
  const digest = "sha256:" + "25a0f3c1d2e3".padEnd(64, "0"); // gitleaks:allow
  assert.equal(shortImage("nginx@" + digest), "nginx@sha256:25a0f3c1d2e3");
  assert.equal(shortImage("ghcr.io/o/a:1"), "ghcr.io/o/a:1");
  assert.equal(deploymentTitle({ commitSha: "latest", image: "nginx@" + digest }, "image"), "nginx@sha256:25a0f3c1d2e3");
  assert.equal(deploymentTitle({ commitSha: "HEAD", image: null }, "image"), "Image");
  assert.equal(deploymentTitle({ commitSha: "HEAD", image: null }, "postgres"), "postgres:16");
  assert.equal(deploymentTitle({ commitSha: "latest" }, "redis"), MANAGED_DB_IMAGES.redis);
  assert.equal(deploymentTitle({ commitSha: "0123456789abcdef" }, "app"), "01234567");
  assert.equal(deploymentTitle({ commitSha: "HEAD" }), "HEAD");
  assert.deepEqual(deployRequestBody("app"), { commitSha: "HEAD" });
  assert.deepEqual(deployRequestBody("docker"), { commitSha: "HEAD" });
  for (const t of ["image", "postgres", "mysql", "redis", "mongodb"]) assert.deepEqual(deployRequestBody(t), {}, t);
});

await check("P2-7 fix round: PROD-4 an empty service cannot deploy; PROD-6 delete notice", () => {
  assert.equal(canDeploy("app", null), false);
  assert.equal(canDeploy("app", ""), false);
  assert.equal(canDeploy("app", "https://github.com/x/y"), true);
  assert.equal(canDeploy("image", null), true);
  assert.equal(canDeploy("postgres", undefined), true);
  assert.equal(EMPTY_SERVICE_DEPLOY_HINT, "Add a repository in Settings to deploy.");
  assert.equal(sharedDeletedNotice("API_KEY"), "Deleted API_KEY. Services that reference ${{shared.API_KEY}} will fail to deploy until the reference is removed.");
});

// ---- Plan 4 Part 2 backlog batches: review and walk findings

const component = (name: string) => readFileSync(new URL(`../src/components/${name}.tsx`, import.meta.url), "utf8");

await check("BB-1: every field of the variable editors has the secret-input attributes", () => {
  assert.deepEqual(SECRET_INPUT_PROPS, { autoComplete: "off", autoCorrect: "off", autoCapitalize: "off", spellCheck: false });
  for (const [name, fields] of [["VariablesTab", 3], ["SharedVariablesDialog", 2], ["ReferenceInput", 1]] as const) {
    // Each opening tag up to its value prop.
    const tags = component(name).split(/<(?:input|textarea)\s/).slice(1);
    assert.equal(tags.length, fields, name);
    for (const t of tags) assert.ok(t.slice(0, t.indexOf("/>")).includes("{...SECRET_INPUT_PROPS}"), `${name}: ${t.slice(0, 80)}`);
  }
});

await check("walk PROD-4: a secret value scrolls, a non-secret one gets an ellipsis, and no title holds a revealed value", () => {
  assert.equal(clippedValue(false).textOverflow, "ellipsis");
  assert.equal(clippedValue(true).textOverflow, "ellipsis"); // FR-2
  assert.equal(clippedValue(true).overflowX, "auto");
  for (const name of ["VariablesTab", "SharedVariablesDialog"]) assert.doesNotMatch(component(name), /title=\{[^}]*(shown|revealed)/, name);
  assert.match(component("ConnectTab"), /title=\{row\.secret \? undefined/);
});

await check("walk PROD-3, PROD-5: type names and the erase-data line", () => {
  assert.equal(serviceTypeLabel("mysql"), "MySQL");
  assert.equal(serviceTypeLabel("postgres"), "PostgreSQL");
  assert.equal(serviceTypeLabel("mongodb"), "MongoDB");
  assert.equal(serviceTypeLabel("redis"), "Redis");
  assert.equal(serviceTypeLabel("other"), "other");
  assert.match(purgeDetail("redis"), /earlier Infra Pilot version/);
  for (const t of ["postgres", "mysql", "mongodb"]) assert.doesNotMatch(purgeDetail(t), /earlier/, t);
});

await check("BB-2: the rename wait ends with a deployment made after the rename", () => {
  const live = { id: "d1", status: "deployed", createdAt: "2027-01-01T10:00:00Z" };
  const inFlight = { id: "d2", status: "building", createdAt: "2027-01-01T10:59:00Z" };
  assert.equal(pendingRunningSlug(undefined, [live]), undefined);
  // The browser clock is ahead of the server: the known ids still decide.
  const at = Date.parse("2027-01-01T11:00:00Z");
  const r = noteRename(undefined, "web", [inFlight, live], at);
  assert.equal(pendingRunningSlug(r, [inFlight, live]), "web");
  // The deployment in flight at the rename loaded the old slug.
  assert.equal(pendingRunningSlug(r, [{ ...inFlight, status: "deployed" }, live]), "web");
  assert.equal(pendingRunningSlug(r, [{ id: "d3", status: "building", createdAt: "2027-01-01T10:58:00Z" }, live]), "web");
  assert.equal(pendingRunningSlug(r, [{ id: "d3", status: "failed", createdAt: "2027-01-01T10:58:00Z" }, live]), "web");
  assert.equal(pendingRunningSlug(r, [{ id: "d3", status: "deployed", createdAt: "2027-01-01T10:58:00Z" }, live]), undefined);
  // A second rename: before a deploy "web" still runs; after one, "api" does.
  assert.equal(noteRename(r, "api", [live], at).runningSlug, "web");
  assert.equal(noteRename(r, "api", [{ id: "d3", status: "deployed", createdAt: "2027-01-01T10:58:00Z" }, live], at).runningSlug, "api");
});

await check("FR-5: a rename before the deployment list loaded compares times", () => {
  const at = Date.parse("2027-01-01T11:00:00Z");
  const r = noteRename(undefined, "web", null, at);
  const d = (createdAt: string, status = "deployed") => ({ id: createdAt, status, createdAt });
  assert.equal(pendingRunningSlug(r, []), "web");
  assert.equal(pendingRunningSlug(r, [d("2027-01-01T10:00:00Z")]), "web");
  assert.equal(pendingRunningSlug(r, [d("2027-01-01T11:00:05Z", "building")]), "web");
  assert.equal(pendingRunningSlug(r, [d("2027-01-01T11:00:05Z")]), undefined);
  // A loaded, empty list (never deployed) is known: any deployment is later.
  assert.equal(pendingRunningSlug(noteRename(undefined, "web", [], at), [d("2027-01-01T10:59:00Z")]), undefined);
});

await check("FR-4: keys of an IME composition are recognised", () => {
  assert.equal(isImeKey({ isComposing: true, keyCode: 27 }), true);
  assert.equal(isImeKey({ isComposing: false, keyCode: 229 }), true);
  assert.equal(isImeKey({ isComposing: false, keyCode: 27 }), false);
});

console.log(`ok: ${passedCount()} checks passed`);
