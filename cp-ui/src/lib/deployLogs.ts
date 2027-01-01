// Pure helpers for a deployment's Logs view (Plan 4 Task 12): the Build /
// Deploy toggle, the failed-deployment summary line and the line styles.
// No DOM, no React: node runs them in scripts/check-api-logic.ts.
import type { LogEntry } from "./logStream.ts";

export type LogView = "build" | "deploy";

// The Build view is the build log; the Deploy view is the running app plus
// the pre-deploy command and Infra Pilot's deploy-phase lines (Task 10 D2).
const VIEW_SOURCES: Record<LogView, ReadonlySet<LogEntry["source"]>> = {
  build: new Set(["build"]),
  deploy: new Set(["stdout", "stderr", "system", "predeploy"]),
};

export function inView(view: LogView, e: Pick<LogEntry, "source">): boolean {
  return VIEW_SOURCES[view].has(e.source);
}

export function filterView<T extends Pick<LogEntry, "source">>(view: LogView, entries: T[]): T[] {
  return entries.filter((e) => inView(view, e));
}

// defaultView: the build log while the deployment is queued or building, the
// deploy log after (Task 7 "Task 12 must carry" 1). A failed deployment whose
// log has no deploy-phase line failed in its build, so it opens on Build.
export function defaultView(status: string | undefined, entries: Pick<LogEntry, "source">[]): LogView {
  if (status === "queued" || status === "building") return "build";
  if (status === "failed" && !entries.some((e) => inView("deploy", e))) return "build";
  return "deploy";
}

// The [code] tags Infra Pilot puts at the end of its [error] lines
// (internal/workflows activities.go and predeploy.go). No repo_host_forbidden:
// ruling 4 tags a forbidden host [repo_unreachable] so tenants cannot tell the
// two apart (Plan 4 Part 1 gate STAFF-8).
export const KNOWN_CODE_TAGS: ReadonlySet<string> = new Set([
  "invalid_build_source", "worker_misconfigured", "repo_unreachable", "build_timeout", "build_failed",
  "push_failed", "clone_failed", "detect_failed", "invalid_root_directory", "repo_too_large", "invalid_port_variable",
  "invalid_target_port", "invalid_spec", "health_check_failed", "predeploy_failed", "builder_removed",
  "github_access_revoked", "github_unavailable",
]);

const SUMMARY_SOURCES: ReadonlySet<string> = new Set(["build", "predeploy", "system"]);
const ERROR_PREFIX = "[error] ";

function endsInKnownTag(message: string): boolean {
  const m = /\[([a-z_]+)\]\s*$/.exec(message);
  return m !== null && KNOWN_CODE_TAGS.has(m[1]);
}

// The worker's own [error] sentences on the predeploy source (predeploy.go).
// The pre-deploy command's output shares that source unprefixed, so only an
// exact, fully anchored match of these templates counts (SEC-1): a tenant
// line can never carry text of its own into the summary.
const PREDEPLOY_NOT_STARTED = " The new version was not started; the previous deployment, if any, keeps serving. [predeploy_failed]";
const PREDEPLOY_SERVER =
  "[error] The pre-deploy command could not be started on the server; this is not a problem with your app. Try deploying again. [predeploy_failed]";
const PREDEPLOY_HEAD = /^\[error\] The pre-deploy command (exited with code \d{1,3}|ran longer than (\d{1,5}s|\d{1,4} minutes?) and was stopped)\.$/;

export function isWorkerPredeployLine(message: string): boolean {
  if (message === PREDEPLOY_SERVER) return true;
  if (!message.endsWith(PREDEPLOY_NOT_STARTED)) return false;
  return PREDEPLOY_HEAD.test(message.slice(0, -PREDEPLOY_NOT_STARTED.length));
}

// summaryTier ranks a candidate line: 2 = system (only the worker writes it),
// 1 = build (tenant build output is always "[build] "-prefixed) or one of the
// worker's own pre-deploy sentences, 0 = not a candidate.
function summaryTier(e: LogEntry): number {
  if (!SUMMARY_SOURCES.has(e.source) || !e.message.startsWith(ERROR_PREFIX)) return 0;
  if (e.source === "system") return 2;
  if (e.source === "build") return 1;
  return isWorkerPredeployLine(e.message) ? 1 : 0;
}

// failureSummary is the line a failed deployment's Logs view shows on top
// (Task 10 D2, Task 12 SEC-1): an "[error] " line written by the worker,
// never stdout/stderr and never the pre-deploy command's own output. A system
// line beats a build or pre-deploy line; within a tier a line ending in a
// known [code] tag beats an untagged one, then the latest by timestamp wins.
// Returns the text without the "[error] " prefix, or null.
export function failureSummary(entries: LogEntry[]): string | null {
  let best: { e: LogEntry; t: number; tier: number; tagged: boolean } | null = null;
  for (const e of entries) {
    const tier = summaryTier(e);
    if (tier === 0) continue;
    const parsed = Date.parse(e.timestamp);
    const c = { e, t: Number.isNaN(parsed) ? -Infinity : parsed, tier, tagged: endsInKnownTag(e.message) };
    // Later in the list wins a tie (entries arrive in time order).
    if (
      best === null ||
      c.tier > best.tier ||
      (c.tier === best.tier && ((c.tagged && !best.tagged) || (c.tagged === best.tagged && c.t >= best.t)))
    ) {
      best = c;
    }
  }
  return best === null ? null : best.e.message.slice(ERROR_PREFIX.length);
}

// buildLostAccess: the deployment failed because GitHub no longer lets Infra
// Pilot read the repository.
export function buildLostAccess(entries: LogEntry[]): boolean {
  return failureSummary(entries)?.endsWith("[github_access_revoked]") ?? false;
}

// The text shown when a failed deployment's log holds no [error] line (the
// head of a long log was trimmed, or the failure happened outside the log).
// (Product D2 wording; Staff: tenants are pointed at the operator with the
// deployment ID, not at Temporal.) The red "Deployment failed" heading sits
// above it.
export function noSummaryText(deploymentId: string): string {
  return `This log does not show why it failed (older lines may have expired). Try deploying again; if it keeps failing, contact the operator with deployment ID ${deploymentId}.`;
}

export type LineKind = "error" | "hint" | "attempt" | "info" | "plain";

// lineKind styles Infra Pilot's own lines: [error] red, [hint] amber, an
// "[info] Attempt N of M" line as a separator between build attempts.
export function lineKind(e: Pick<LogEntry, "source" | "message">): LineKind {
  if (e.source === "stdout" || e.source === "stderr") return "plain";
  if (e.message.startsWith(ERROR_PREFIX)) return "error";
  if (e.message.startsWith("[hint] ")) return "hint";
  if (/^\[info\] Attempt \d+ of \d+/.test(e.message)) return "attempt";
  if (e.message.startsWith("[info] ")) return "info";
  return "plain";
}
