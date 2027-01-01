// Pure helpers for the service details panel: which deployment the Connect
// tab describes, its rows and CLI command, and the delete dialog's state machine.
// No DOM, no import.meta, so node can run them (scripts/check-api-logic.ts).

import { ApiError, humanizeApiError } from "./errors.ts";
import { refExpr } from "./references.ts";

export interface DeploymentLike {
  serviceId?: string;
  status: string;
  stoppedAt: string | null;
  hostPort: number | null;
  createdAt: string;
}

// deploymentsOf keeps only the rows that belong to serviceId. The panel state
// can briefly hold the previous service's rows right after a switch; nothing
// (and above all no password request) may be driven by them.
export function deploymentsOf<T extends DeploymentLike>(serviceId: string, deployments: T[]): T[] {
  return deployments.filter((d) => d.serviceId === serviceId);
}

// pickConnectionDeployment returns the newest deployment that is deployed and
// not stopped. A stopped container's host port and password are not live.
export function pickConnectionDeployment<T extends DeploymentLike>(deployments: T[]): T | null {
  let best: T | null = null;
  for (const d of deployments) {
    if (d.status !== "deployed" || d.stoppedAt) continue;
    if (best === null || Date.parse(d.createdAt) > Date.parse(best.createdAt)) best = d;
  }
  return best;
}

const IN_PROGRESS = new Set(["queued", "building", "deploying"]);

export type StatusTone = "success" | "failed" | "pending" | "neutral";

// deploymentBadge words and colours a deployment's status badge. A row that is
// "deployed" with stoppedAt set was superseded (its container was stopped), so
// it reads "Stopped" in neutral grey instead of a green "deployed".
export function deploymentBadge(status: string, stoppedAt?: string | null): { label: string; tone: StatusTone } {
  if (status === "deployed") return stoppedAt ? { label: "Stopped", tone: "neutral" } : { label: "deployed", tone: "success" };
  if (status === "failed") return { label: status, tone: "failed" };
  if (IN_PROGRESS.has(status)) return { label: status, tone: "pending" };
  return { label: status, tone: "neutral" };
}

export type NodeStatus = "online" | "deploying" | "offline";

// nodeStatus is the canvas node's status from the service's deployments
// (PROD-5): online with a live deployment, deploying while one is on its
// way, offline otherwise (a failed first deploy is offline, not online).
// null when no deployment row of the service is known (the caller falls back).
export function nodeStatus(deployments: DeploymentLike[]): NodeStatus | null {
  if (deployments.length === 0) return null;
  if (pickConnectionDeployment(deployments)) return "online";
  if (deployments.some((d) => IN_PROGRESS.has(d.status) && !d.stoppedAt)) return "deploying";
  return "offline";
}

export type ConnectionPanelState<T> =
  | { kind: "live"; deployment: T }
  | { kind: "deploying" }
  | { kind: "none" };


// connectionPanelState: a live deployment wins; otherwise "deploying" while a
// deployment is queued, building or deploying; "none" (Not running) only when
// nothing is on its way.
export function connectionPanelState<T extends DeploymentLike>(deployments: T[]): ConnectionPanelState<T> {
  const live = pickConnectionDeployment(deployments);
  if (live) return { kind: "live", deployment: live };
  if (deployments.some((d) => IN_PROGRESS.has(d.status) && !d.stoppedAt)) return { kind: "deploying" };
  return { kind: "none" };
}

// ---- Connect tab (Plan 4 P2-5): GET /services/:id/connect

// ConnectVar is one published variable of a managed database (DATABASE_URL,
// PGHOST, ...). secret marks a value holding the password (the password and
// the URLs); the API masks them unless asked to reveal.
export interface ConnectVar {
  key: string;
  value: string;
  secret: boolean;
}

export interface ConnectInfo {
  serviceType: string;
  host: string; // the private domain, <slug>.internal
  port: number;
  user: string;
  database: string; // "" when the URL names none (redis, mongodb)
  hasPassword: boolean;
  revealed: boolean;
  variables: ConnectVar[];
  // The development address on 127.0.0.1 (EXPOSE_MANAGED_PORTS); url is ""
  // without a password.
  local: { host: string; port: number; url: string } | null;
}

export const NO_PASSWORD_TEXT = "Redeploy to generate a password";

// connectPath: masked unless reveal (which the API writes to its audit log).
export function connectPath(serviceId: string, reveal: boolean): string {
  return `/services/${safeEncodeURIComponent(serviceId)}/connect${reveal ? "?reveal=true" : ""}`;
}

const isObj = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);

// parseConnectInfo checks the API answer's shape; null when it is not one.
export function parseConnectInfo(raw: unknown): ConnectInfo | null {
  if (!isObj(raw)) return null;
  const { serviceType, host, port, user, database, hasPassword, revealed, variables, local } = raw;
  if (typeof serviceType !== "string" || typeof host !== "string" || typeof port !== "number" || typeof user !== "string" ||
    typeof database !== "string" || typeof hasPassword !== "boolean" || typeof revealed !== "boolean" || !Array.isArray(variables)) return null;
  const vars: ConnectVar[] = [];
  for (const v of variables) {
    if (!isObj(v) || typeof v.key !== "string" || typeof v.value !== "string" || typeof v.secret !== "boolean") return null;
    vars.push({ key: v.key, value: v.value, secret: v.secret });
  }
  let loc: ConnectInfo["local"] = null;
  if (local !== null && local !== undefined) {
    if (!isObj(local) || typeof local.host !== "string" || typeof local.port !== "number" || typeof local.url !== "string") return null;
    loc = { host: local.host, port: local.port, url: local.url };
  }
  return { serviceType, host, port, user, database, hasPassword, revealed, variables: vars, local: loc };
}

export interface ConnectRow {
  field: string; // the variable's key, or LOCAL_URL
  label: string;
  value: string; // what is drawn
  // What Copy puts on the clipboard; null for a secret whose real value has
  // not been fetched yet (Copy then asks for the revealed answer first).
  copyValue: string | null;
  secret: boolean;
}

// connectRows lists the variables of the masked answer. A secret is drawn
// from the revealed answer only when show is set; Copy carries the real value
// whenever it is known. The 127.0.0.1 URL is not one of them (localUrlRow):
// it works only from the developer's machine, never from another service
// (P2-5 PROD-2).
export function connectRows(masked: ConnectInfo, revealed: ConnectInfo | null, show: boolean): ConnectRow[] {
  const real = new Map((revealed?.variables ?? []).map((v) => [v.key, v.value]));
  return masked.variables.map((v) => {
    if (!v.secret) return { field: v.key, label: v.key, value: v.value, copyValue: v.value, secret: false };
    const r = real.get(v.key) ?? null;
    return { field: v.key, label: v.key, value: show && r !== null ? r : v.value, copyValue: r, secret: true };
  });
}

// localUrlRow is the development URL on 127.0.0.1 (EXPOSE_MANAGED_PORTS),
// shown in the Private network card under the mask rule of connectRows; null
// without a local address or a password.
export function localUrlRow(masked: ConnectInfo, revealed: ConnectInfo | null, show: boolean): ConnectRow | null {
  if (!masked.local || !masked.local.url) return null;
  const r = revealed?.local?.url || null;
  return { field: "LOCAL_URL", label: "Local URL", value: show && r ? r : masked.local.url, copyValue: r, secret: true };
}

// ---- references to published variables (Part 2 gate PROD-1)

const PRIVATE_SUFFIX = ".internal";

// connectSlug is the service's current slug: the connect answer's host is
// <slug>.internal, built from the service's slug of today (not the deployed
// one), so a reference copied here is the one the next deploy resolves.
export function connectSlug(info: ConnectInfo): string {
  return info.host.endsWith(PRIVATE_SUFFIX) ? info.host.slice(0, -PRIVATE_SUFFIX.length) : info.host;
}

// connectReference is what a row's primary Copy puts on the clipboard:
// ${{<slug>.<KEY>}}. It needs no reveal and never holds a value.
export function connectReference(info: ConnectInfo, key: string): string {
  return refExpr(connectSlug(info), key);
}

// The connection-URL variable each managed database publishes
// (internal/published): the example of the hint under the variables.
const URL_KEY: Readonly<Record<string, string>> = {
  postgres: "DATABASE_URL",
  mysql: "MYSQL_URL",
  redis: "REDIS_URL",
  mongodb: "MONGO_URL",
};

// connectReferenceHint is the sentence under the variables: reference them,
// do not paste the values (a pasted password does not follow a password
// change or a rename). The example is the URL variable when it is listed;
// without a stored password it is not published (PP-PROD-1), so the first
// listed variable is, or with none the URL "(available after a redeploy)".
export function connectReferenceHint(info: ConnectInfo): string {
  const url = URL_KEY[info.serviceType];
  const listed = (k: string | undefined) => k !== undefined && info.variables.some((v) => v.key === k);
  let example = "";
  if (listed(url)) example = `, for example ${connectReference(info, url)}`;
  else if (info.variables[0]) example = `, for example ${connectReference(info, info.variables[0].key)}`;
  else if (url) example = `, for example ${connectReference(info, url)} (available after a redeploy)`;
  return `Reference these in another service's Variables${example}; the value follows password changes and is resolved on that service's next deploy.`;
}

// noPasswordNotice: the database has no stored password (a Node-era Redis or
// MongoDB). A redeploy generates one; Redis applies it on every start, the
// other images only when they create the database on an empty volume, so the
// notice does not promise more for one that already holds data (P2-5 PROD-4).
export function noPasswordNotice(serviceType: string): string {
  const base = `${NO_PASSWORD_TEXT}: the database has no stored password yet, so no connection URL is shown.`;
  if (serviceType === "redis") return base;
  return `${base} If it already holds data, the new password will not apply: the image sets it only when it creates the database.`;
}

// cliHint is the line under the terminal command (P2-5 PROD-3): without a
// stored password there is nothing in the variables to copy.
export function cliHint(info: ConnectInfo): string {
  const where = info.local ? "Runs on this machine." : "Runs from a container on the project network.";
  return info.hasPassword
    ? `${where} The client asks for the password: copy it from the variables above.`
    : `${where} ${NO_PASSWORD_TEXT} first.`;
}

// cliCommand is the command that opens the database's shell, at the
// 127.0.0.1 address when there is one. The password is never part of it
// (P2-4 re-review RR-5): every client asks for it, so it stays out of the
// shell history and the process list. null for a type without a client.
export function cliCommand(info: ConnectInfo): string | null {
  const host = info.local ? info.local.host : info.host;
  const port = info.local ? info.local.port : info.port;
  switch (info.serviceType) {
    case "postgres":
      return `psql -h ${host} -p ${port} -U ${info.user} ${info.database}`;
    case "mysql":
      // 127.0.0.1, not localhost, locally: the client reads localhost as its Unix socket.
      return `mysql -h ${host} -P ${port} -u ${info.user} -p ${info.database}`;
    case "redis":
      return `redis-cli -h ${host} -p ${port} --user ${info.user} --askpass`;
    case "mongodb":
      return `mongosh --host ${host} --port ${port} -u ${info.user} --authenticationDatabase admin`;
    default:
      return null;
  }
}

// safeEncodeURIComponent: encodeURIComponent throws URIError on a lone
// surrogate; replace those with U+FFFD first so a odd value cannot blank the tab.
export function safeEncodeURIComponent(v: string): string {
  return encodeURIComponent(v.replace(/[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/g, "\uFFFD"));
}

export type CopyResult = { field: string; ok: boolean } | null;

// copyButtonLabel: "Copied!" only after the clipboard write succeeded;
// idle is the button's resting label ("Copy", "Copy value").
export function copyButtonLabel(result: CopyResult, field: string, idle = "Copy"): string {
  if (!result || result.field !== field) return idle;
  return result.ok ? "Copied!" : "Copy failed";
}

// ---- delete

// The service types (store/models.go). isManagedDb is the one helper for
// every managed database (Task 1 PROD-2): it drives the panel tabs, the
// delete keep/erase choice and the stage tracker.
export const MANAGED_DB_TYPES = ["postgres", "mysql", "redis", "mongodb"] as const;
export const LEGACY_BUILD_TYPES = ["docker", "nodejs", "nextjs", "react"] as const;

export function isManagedDb(serviceType: string): boolean {
  return (MANAGED_DB_TYPES as readonly string[]).includes(serviceType);
}

const TYPE_LABELS: Readonly<Record<string, string>> = {
  app: "App",
  image: "Image",
  postgres: "PostgreSQL",
  mysql: "MySQL",
  redis: "Redis",
  mongodb: "MongoDB",
  docker: "Docker",
  nodejs: "Node.js",
  nextjs: "Next.js",
  react: "React",
};

// serviceTypeLabel is the display name of a service type, for every place
// that shows or announces one (walk PROD-3, PROD-6).
export function serviceTypeLabel(serviceType: string): string {
  return TYPE_LABELS[serviceType] ?? serviceType;
}

// purgeDetail is the line under the erase-data choice. Only Redis data was
// ever copied from the Node-era host directory (the worker's EnsureVolume),
// so only Redis mentions it (walk PROD-5).
export function purgeDetail(serviceType: string): string {
  return serviceType === "redis"
    ? "The data is erased for good, including any data migrated from an earlier Infra Pilot version."
    : "The data is erased for good.";
}

// isLegacyBuildType: the Node-era types, converted to app by Task 13. A
// legacy docker service still builds (through Detect with its Dockerfile)
// with the old port rules; nodejs/nextjs/react no longer build at all
// (builder_removed, Task 13 step 5) until they are converted.
export function isLegacyBuildType(serviceType: string): boolean {
  return (LEGACY_BUILD_TYPES as readonly string[]).includes(serviceType);
}

// isRemovedBuilderType: nodejs/nextjs/react, whose builder was removed. The
// API answers their deploy with 409 builder_removed (Plan 4 Part 1 gate
// STAFF-4/PROD-G3), so the panel offers no Deploy button for them.
export function isRemovedBuilderType(serviceType: string): boolean {
  return serviceType === "nodejs" || serviceType === "nextjs" || serviceType === "react";
}

// hasTypeIcon: the types components/TypeIcon.tsx draws.
export function hasTypeIcon(serviceType: string): boolean {
  return serviceType === "app" || serviceType === "image" || serviceType === "postgres" || serviceType === "mysql";
}

// needsRepo: built from a git repository (app or a legacy type).
export function needsRepo(serviceType: string): boolean {
  return serviceType === "app" || isLegacyBuildType(serviceType);
}

export type DeleteChoice = "purge" | "keep";

export type DeleteState =
  | { phase: "closed" }
  | { phase: "confirm"; error: string | null; armed: boolean; armedAt: number }
  | { phase: "pending"; purgeData: boolean };

export const DELETE_CLOSED: DeleteState = { phase: "closed" };

export function openDelete(): DeleteState {
  return { phase: "confirm", error: null, armed: false, armedAt: 0 };
}

// beginDelete moves confirm -> pending and says whether to send the request.
// Anywhere else (a second click while pending, a click on a closed dialog) it
// changes nothing and send is false, so one click path can never send twice.
// A managed database needs an explicit choice; other types ignore it.
// ARM_GUARD_MS: after the purge button is armed, activation is ignored for this
// long, so a double-click or a held Enter cannot arm and erase in one go.
export const ARM_GUARD_MS = 700;

export interface ActivationInput {
  now: number; // ms, any monotonic clock (performance.now())
  repeat?: boolean; // keyboard auto-repeat
  detail?: number; // click count of a mouse click (2 = the second click of a double-click)
}

// isDeliberateConfirm: the second purge action counts only if it is not a
// key repeat, not part of a multi-click, and comes after the guard time.
export function isDeliberateConfirm(armedAt: number, input: ActivationInput): boolean {
  if (input.repeat) return false;
  if ((input.detail ?? 0) > 1) return false;
  return input.now - armedAt >= ARM_GUARD_MS;
}

export function beginDelete(
  state: DeleteState,
  serviceType: string,
  choice: DeleteChoice | null,
  input: ActivationInput = { now: 0 }
): { state: DeleteState; send: boolean; purgeData: boolean } {
  if (state.phase !== "confirm") return { state, send: false, purgeData: false };
  let purgeData = false;
  if (isManagedDb(serviceType)) {
    if (choice === null) return { state, send: false, purgeData: false };
    // Erasing data takes two clicks: the first only arms the button.
    if (choice === "purge" && !state.armed) {
      return { state: { ...state, armed: true, armedAt: input.now }, send: false, purgeData: false };
    }
    if (choice === "purge" && !isDeliberateConfirm(state.armedAt, input)) return { state, send: false, purgeData: false };
    purgeData = choice === "purge";
  }
  return { state: { phase: "pending", purgeData }, send: true, purgeData };
}

// cancelDelete closes the dialog unless a request is in flight.
export function cancelDelete(state: DeleteState): DeleteState {
  return state.phase === "pending" ? state : DELETE_CLOSED;
}

export function failDelete(state: DeleteState, message: string): DeleteState {
  return state.phase === "pending" ? { phase: "confirm", error: message, armed: false, armedAt: 0 } : state;
}

// disarmPurge reverts an armed purge button (after 5 s, or on any other choice).
export function disarmPurge(state: DeleteState): DeleteState {
  return state.phase === "confirm" && state.armed ? { ...state, armed: false } : state;
}

export const PURGE_ARM_MS = 5000;
export const PURGE_LABEL = "Delete database and its data";
export const PURGE_ARMED_LABEL = "Click again to erase the data permanently";

export function purgeButtonLabel(state: DeleteState): string {
  return state.phase === "confirm" && state.armed ? PURGE_ARMED_LABEL : PURGE_LABEL;
}

// nextFocusIndex implements a Tab focus trap over `count` focusable elements:
// it wraps at both ends, and from outside the list (-1) it enters at the
// first element (Tab) or the last (Shift+Tab).
export function nextFocusIndex(current: number, count: number, shift: boolean): number {
  if (count <= 0) return -1;
  if (current < 0 || current >= count) return shift ? count - 1 : 0;
  if (shift) return current === 0 ? count - 1 : current - 1;
  return current === count - 1 ? 0 : current + 1;
}

const DELETE_MESSAGES: Record<string, string> = {
  purge_choice_required: "Choose whether to delete the data or keep it, then try again.",
};

export type DeleteOutcome = { kind: "done" } | { kind: "error"; message: string };

// classifyDeleteError: a 404 means the service is already gone, which is what
// the user wanted. Everything else is shown inside the dialog.
export function classifyDeleteError(err: unknown): DeleteOutcome {
  if (err instanceof ApiError && err.status === 404) return { kind: "done" };
  return { kind: "error", message: humanizeApiError(err, DELETE_MESSAGES) };
}

// deletePath sends purgeData as a literal boolean query value.
export function deletePath(serviceId: string, purgeData: boolean): string {
  return `/services/${safeEncodeURIComponent(serviceId)}?purgeData=${purgeData ? "true" : "false"}`;
}

export const DELETING_NOTICE =
  "Deleting… the service stops within a minute (a running build can take up to 3 minutes).";

// connectedServiceNames lists the other services joined to this one by a
// canvas connection, each once, in canvas order.
export function connectedServiceNames(
  serviceId: string,
  services: { id: string; name: string }[],
  connections: { sourceId: string; targetId: string }[]
): string[] {
  const linked = new Set<string>();
  for (const c of connections) {
    if (c.sourceId === serviceId) linked.add(c.targetId);
    else if (c.targetId === serviceId) linked.add(c.sourceId);
  }
  linked.delete(serviceId);
  return services.filter((s) => linked.has(s.id)).map((s) => s.name);
}

// shouldClosePanel: after a confirmed delete the panel closes only if it still
// shows the deleted service; another service's panel must stay open.
export function shouldClosePanel(shownServiceId: string | undefined, deletedServiceId: string): boolean {
  return shownServiceId === deletedServiceId;
}

// deleteFailedNotice is the toast text for a delete that failed after its
// dialog was already gone.
export function deleteFailedNotice(name: string, message: string): string {
  return `Could not delete “${name}”. ${/[.!?]$/.test(message) ? message : message + "."}`;
}

// MANAGED_DB_IMAGES mirrors the worker's stock images (internal/workflows
// names.go): a managed database's deployment stores no image.
export const MANAGED_DB_IMAGES: Readonly<Record<string, string>> = {
  redis: "redis:7-alpine",
  mongodb: "mongo:7",
  postgres: "postgres:16",
  mysql: "mysql:8.4",
};

// shortImage shortens a pinned image ("nginx@sha256:<64 hex>") to its name
// and the first 12 hex digits of the digest; any other value is returned as is.
export function shortImage(image: string): string {
  const at = image.indexOf("@");
  if (at < 0) return image;
  const digest = image.slice(at + 1);
  const hex = digest.startsWith("sha256:") ? digest.slice("sha256:".length) : digest;
  return `${image.slice(0, at)}@sha256:${hex.slice(0, 12)}`;
}

// deploymentTitle is the title of a deployment card (Plan 4 P2-7 fix round,
// PROD-1): an image service's deployment shows the image it ran (pinned
// name and short digest; "Image" before the pull recorded it), a managed
// database its stock image; a build shows the first 8 characters of its ref.
export function deploymentTitle(d: { commitSha: string; image?: string | null }, serviceType?: string): string {
  if (serviceType && isManagedDb(serviceType)) return MANAGED_DB_IMAGES[serviceType] ?? serviceType;
  if (serviceType === "image") return d.image ? shortImage(d.image) : "Image";
  return d.commitSha.slice(0, 8);
}

// deployRequestBody is the body of POST /services/:id/deploy: a service
// built from a repository deploys HEAD; an image service or a managed
// database sends no ref (the API records "latest").
export function deployRequestBody(serviceType: string): { commitSha?: string } {
  return needsRepo(serviceType) ? { commitSha: "HEAD" } : {};
}

// EMPTY_SERVICE_DEPLOY_HINT (PROD-4): an app without a repository cannot deploy.
export const EMPTY_SERVICE_DEPLOY_HINT = "Add a repository in Settings to deploy.";

// canDeploy: false for an app (or legacy build type) without a repository.
export function canDeploy(serviceType: string, repoUrl: string | null | undefined): boolean {
  return !needsRepo(serviceType) || (repoUrl ?? "") !== "";
}

// revealByKeys (P2-6 RR-4): the API splits ?keys= on commas and trims each
// name, so a Node-era key with a comma or outer spaces cannot be revealed on
// its own; Show then fetches every value and keeps only that key.
export function revealByKeys(key: string): boolean {
  return key.length > 0 && !key.includes(",") && key.trim() === key;
}
