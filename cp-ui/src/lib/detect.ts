// Pure helpers for the detect preview (Plan 4 Task 11/12): parsing the run,
// the poll loop (driven through injected functions, so node can run it with a
// fake clock in scripts/check-api-logic.ts) and the detect-card texts.
// No DOM, no React, no import.meta.
import { ApiError, codeMessage, humanizeApiError, rateLimitMessage } from "./errors.ts";

// ---- shapes (server data is never trusted to be well formed)

export interface DetectSettings {
  [key: string]: string | number | null | undefined;
}

export interface DetectResult {
  builder: string; // "dockerfile" | "railpack"
  dockerfile?: string;
  providers: string[];
  versions: Record<string, string>;
  installCommand?: string;
  buildCommand?: string;
  startCommand?: string;
  hints: string[];
  warnings: string[];
  ignored: string[];
  configFile?: string;
  railpackConfig?: string;
  effective: { settings: DetectSettings; origin: Record<string, string> } | null;
}

export interface DetectRunJSON {
  id?: unknown;
  status?: unknown;
  result?: unknown;
  code?: unknown;
  hints?: unknown;
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function strings(v: unknown): string[] {
  return Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : [];
}

function optString(v: unknown): string | undefined {
  return typeof v === "string" && v !== "" ? v : undefined;
}

function stringMap(v: unknown): Record<string, string> {
  const out: Record<string, string> = {};
  if (!isRecord(v)) return out;
  for (const [k, x] of Object.entries(v)) if (typeof x === "string") out[k] = x;
  return out;
}

// parseDetectResult reads a DetectResult (the detect GET's result, or a
// deployment's buildInfo). Only builder and providers are guaranteed by the
// server (Task 5 STAFF-8); every other member defaults to empty. null when v
// is not an object with a string builder.
export function parseDetectResult(v: unknown): DetectResult | null {
  if (!isRecord(v) || typeof v.builder !== "string") return null;
  let effective: DetectResult["effective"] = null;
  if (isRecord(v.effective) && isRecord(v.effective.settings)) {
    const settings: DetectSettings = {};
    for (const [k, x] of Object.entries(v.effective.settings)) {
      if (typeof x === "string" || typeof x === "number" || x === null) settings[k] = x;
    }
    effective = { settings, origin: stringMap(v.effective.origin) };
  }
  return {
    builder: v.builder,
    dockerfile: optString(v.dockerfile),
    providers: strings(v.providers),
    versions: stringMap(v.versions),
    installCommand: optString(v.installCommand),
    buildCommand: optString(v.buildCommand),
    startCommand: optString(v.startCommand),
    hints: strings(v.hints),
    warnings: strings(v.warnings),
    ignored: strings(v.ignored),
    configFile: optString(v.configFile),
    railpackConfig: optString(v.railpackConfig),
    effective,
  };
}

// ---- outcome of a run

export type DetectOutcome =
  | { kind: "done"; result: DetectResult }
  | { kind: "failed"; code: string; title: string; hints: string[] };

// failedOutcome: the title line is the code's text (Task 11 Product); the
// hints follow as the body.
export function failedOutcome(code: string, hints: string[] = []): DetectOutcome {
  return { kind: "failed", code, title: codeMessage(code) ?? codeMessage("detect_failed") ?? code, hints };
}

// ---- the poll loop (Task 11 Product D4 + CTO-3 amendment)

export const DETECT_POLL_MS = 2_000;
// The server answers a terminal state within 5 min (stale window); the UI
// gives it 15 s more before it shows detect_timeout itself.
export const DETECT_WINDOW_MS = 5 * 60_000 + 15_000;
export const ELAPSED_AFTER_MS = 20_000;

export type PollStep = { stop: false; delayMs: number } | { stop: true; outcome: DetectOutcome } | { stop: true; error: string };

// nextPollStep decides what to do after one GET (or its failure):
//   done / failed            stop with the outcome
//   queued / running         poll again in 2 s, inside the window
//   404                      stop: detect_run_not_found (replaced or deleted)
//   network, timeout, 5xx, 429, a malformed body: poll again inside the window
//                            (a 429 after max(2 s, Retry-After))
//   other errors (a dead session, 403...) stop with the message
//   past the window          stop: detect_timeout
export function nextPollStep(elapsedMs: number, got: { body: unknown } | { error: unknown }): PollStep {
  const timedOut = elapsedMs >= DETECT_WINDOW_MS;
  if ("error" in got) {
    const err = got.error;
    if (err instanceof ApiError) {
      if (err.status === 404) return { stop: true, outcome: failedOutcome("detect_run_not_found") };
      const transient = err.status === 0 || err.status === 429 || err.status >= 500;
      if (!transient) return { stop: true, error: humanizeApiError(err) };
      // A 429 waits at least its Retry-After (SEC-2).
      if (err.status === 429 && !timedOut) {
        const wait = err.retryAfter !== undefined && Number.isFinite(err.retryAfter) ? err.retryAfter * 1000 : 0;
        return { stop: false, delayMs: Math.max(DETECT_POLL_MS, wait) };
      }
    } else if (!(err instanceof TypeError)) {
      return { stop: true, error: humanizeApiError(err) };
    }
    return timedOut ? { stop: true, outcome: failedOutcome("detect_timeout") } : { stop: false, delayMs: DETECT_POLL_MS };
  }
  const run = isRecord(got.body) ? got.body : {};
  if (run.status === "done") {
    const result = parseDetectResult(run.result);
    return { stop: true, outcome: result ? { kind: "done", result } : failedOutcome("detect_failed") };
  }
  if (run.status === "failed") {
    const code = typeof run.code === "string" && run.code !== "" ? run.code : "detect_failed";
    return { stop: true, outcome: failedOutcome(code, strings(run.hints)) };
  }
  return timedOut ? { stop: true, outcome: failedOutcome("detect_timeout") } : { stop: false, delayMs: DETECT_POLL_MS };
}

export interface PollDeps {
  get: (signal: AbortSignal) => Promise<unknown>;
  sleep: (ms: number, signal: AbortSignal) => Promise<void>;
  now: () => number;
  signal: AbortSignal;
}

// pollDetectRun GETs the run until nextPollStep stops, the window ends, or the
// signal aborts (unmount: resolves null, nothing more is fetched).
export async function pollDetectRun(deps: PollDeps, startedAt: number): Promise<{ outcome: DetectOutcome } | { error: string } | null> {
  for (;;) {
    if (deps.signal.aborted) return null;
    let got: { body: unknown } | { error: unknown };
    try {
      got = { body: await deps.get(deps.signal) };
    } catch (error) {
      got = { error };
    }
    if (deps.signal.aborted) return null;
    const step = nextPollStep(deps.now() - startedAt, got);
    if (step.stop) return "outcome" in step ? { outcome: step.outcome } : { error: step.error };
    await deps.sleep(step.delayMs, deps.signal);
  }
}

// startErrorMessage words a failed POST /detect: a 429 says how long to wait.
export function startErrorMessage(err: unknown): string {
  if (err instanceof ApiError && err.status === 429) return rateLimitMessage(err.retryAfter);
  return humanizeApiError(err);
}

// elapsedLabel: nothing for the first 20 s (a typical run takes ~2 s), then
// "Still detecting… 0:45".
export function elapsedLabel(ms: number): string | null {
  if (ms < ELAPSED_AFTER_MS) return null;
  const s = Math.floor(ms / 1000);
  return `Still detecting… ${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

// ---- card texts

const PROVIDER_NAMES: Record<string, string> = {
  node: "Node", python: "Python", go: "Go", ruby: "Ruby", php: "PHP", java: "Java", deno: "Deno", bun: "Bun",
  rust: "Rust", elixir: "Elixir", erlang: "Erlang", gleam: "Gleam", dotnet: ".NET", staticfile: "Static files",
  shell: "Shell script", spa: "Static site", cpp: "C++", swift: "Swift", crystal: "Crystal",
};

function providerName(p: string): string {
  return PROVIDER_NAMES[p] ?? (p ? p[0].toUpperCase() + p.slice(1) : p);
}

// detectedLine: "Python 3.13.18 · Node 22.11.0" from providers and their
// versions (a provider without a version shows its name alone).
export function detectedLine(providers: string[], versions: Record<string, string>): string {
  return providers.map((p) => (versions[p] ? `${providerName(p)} ${versions[p]}` : providerName(p))).join(" · ");
}

// builderBadge: "Dockerfile" (with its path when not the default), "Railpack ·
// node 22" (the first provider and its version, when known), "Legacy builder"
// for null (a Node-era deployment).
export function builderBadge(builder: string | null | undefined, info?: { dockerfile?: string; providers?: string[]; versions?: Record<string, string> } | null): string {
  if (!builder) return "Legacy builder";
  if (builder === "dockerfile") {
    const path = info?.dockerfile;
    return path && path !== "Dockerfile" ? `Dockerfile · ${path}` : "Dockerfile";
  }
  if (builder === "railpack") {
    const p = info?.providers?.[0];
    if (!p) return "Railpack";
    const v = info?.versions?.[p];
    return v ? `Railpack · ${p} ${v}` : `Railpack · ${p}`;
  }
  return builder;
}

export interface CommandRow {
  label: string;
  value: string;
}

// commandRows: install, build and start, each only when present.
export function commandRows(r: Pick<DetectResult, "installCommand" | "buildCommand" | "startCommand">): CommandRow[] {
  const rows: CommandRow[] = [];
  if (r.installCommand) rows.push({ label: "Install", value: r.installCommand });
  if (r.buildCommand) rows.push({ label: "Build", value: r.buildCommand });
  if (r.startCommand) rows.push({ label: "Start", value: r.startCommand });
  return rows;
}

// isFileOrigin: the value came from a repo config file (railway.json, …), so
// the Settings field is read-only. "default" and "dashboard" are not files.
export function isFileOrigin(origin: string | undefined): origin is string {
  return !!origin && origin !== "default" && origin !== "dashboard";
}

// originBadge: "set in railway.json" for a file origin, else null.
export function originBadge(origin: string | undefined): string | null {
  return isFileOrigin(origin) ? `set in ${origin}` : null;
}

// ignoredLine: "Ignored keys: a, b" or null.
export function ignoredLine(ignored: string[]): string | null {
  return ignored.length ? `Ignored keys: ${ignored.join(", ")}` : null;
}
