import { ApiError, parseErrorBody, parseRetryAfter, SESSION_EXPIRED_MESSAGE } from "./errors";
import type { LogEntry } from "./logStream";
import type { DetectRunJSON } from "./detect";
import type { GitHubBranchPage, GitHubConnectResult, GitHubRepoPage, GitHubStatus } from "./github";
import type { Project } from "./projectsView";
import type { GithubPatch, ServiceJSON, SettingsPatch } from "./settings";
import type { Grant, MemberAccess, NewGrant, TargetAccess, TargetType } from "./access";
import type { Deployment } from "../components/deployments/types";
import type { CreatedInvite, InvitePreview, Role, Workspace, WorkspaceInvite, WorkspaceMember } from "./workspaces";
import { deployRequestBody } from "./serviceActions";
import { refreshSession, withStorageLock, type RefreshDeps, type RefreshOutcome } from "./refresh";

export { ApiError, humanizeApiError, SESSION_EXPIRED_MESSAGE } from "./errors";

export const API_BASE: string = import.meta.env.VITE_API_BASE ?? "http://localhost:8080";

export const ACCESS_KEY = "cp_token";
export const REFRESH_KEY = "cp_refresh";

export function getToken(): string {
  return localStorage.getItem(ACCESS_KEY) ?? "";
}

export function setSession(token: string, refreshToken: string): void {
  localStorage.setItem(ACCESS_KEY, token);
  localStorage.setItem(REFRESH_KEY, refreshToken);
}

export function clearSession(): void {
  localStorage.removeItem(ACCESS_KEY);
  localStorage.removeItem(REFRESH_KEY);
  localStorage.removeItem(EMAIL_KEY);
  for (const fn of sessionEndListeners) fn();
}

// onSessionEnd: what a page keeps about the signed-in user is dropped with
// the session.
const sessionEndListeners = new Set<() => void>();
export function onSessionEnd(fn: () => void): void {
  sessionEndListeners.add(fn);
}

// The signed-in user's email, shown in the account menu (D4). Display only:
// it is not a credential and the API never reads it.
const EMAIL_KEY = "cp_user_email";
export function setUserEmail(email: string): void {
  localStorage.setItem(EMAIL_KEY, email);
}
export function getUserEmail(): string {
  return localStorage.getItem(EMAIL_KEY) ?? "";
}

// onRoleForbidden: the server refused something for the user's role. Their role
// may have changed since the page loaded, so the page reads it again.
const forbiddenListeners = new Set<() => void>();
export function onRoleForbidden(fn: () => void): () => void {
  forbiddenListeners.add(fn);
  return () => void forbiddenListeners.delete(fn);
}

const NOTICE_KEY = "cp_notice";

// readSessionNotice returns the message left by a forced sign-out, for the
// login page to show. It has no side effects (safe in a state initializer);
// the page calls clearSessionNotice() from an effect so it shows only once.
export function readSessionNotice(): string | null {
  try {
    return sessionStorage.getItem(NOTICE_KEY);
  } catch {
    return null;
  }
}

export function setSessionNotice(text: string): void {
  try {
    sessionStorage.setItem(NOTICE_KEY, text);
  } catch {
    // storage blocked: the sign-in page shows without it
  }
}

export function clearSessionNotice(): void {
  try {
    sessionStorage.removeItem(NOTICE_KEY);
  } catch {
    // storage blocked: nothing to clear
  }
}

const deps: RefreshDeps = {
  readRefresh: () => localStorage.getItem(REFRESH_KEY),
  readAccess: getToken,
  call: async (refreshToken) => {
    const res = await timedFetch(`${API_BASE}/auth/refresh`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ refreshToken }),
    });
    if (!res.ok) return { status: res.status };
    try {
      const data = (await res.json()) as { token?: string; refreshToken?: string };
      return { status: res.status, token: data.token, refreshToken: data.refreshToken };
    } catch {
      return { status: res.status };
    }
  },
  store: setSession,
};

// One refresh at a time per page; across tabs, Web Locks (or a storage lock
// where they are missing) serialise the refresh. Whoever gets the lock second
// sees the new access token and does not call the server.
let inflight: Promise<RefreshOutcome> | null = null;

function refreshOnce(staleAccess: string): Promise<RefreshOutcome> {
  inflight ??= (async () => {
    try {
      const run = () => refreshSession(deps, staleAccess);
      if (typeof navigator !== "undefined" && navigator.locks) {
        // request() can reject (SecurityError in sandboxed or opaque-origin
        // contexts). `started` keeps a failure inside run() from running it
        // a second time under the storage lock.
        let started = false;
        try {
          return await navigator.locks.request("cp-refresh", () => {
            started = true;
            return run();
          });
        } catch (e) {
          if (started) throw e;
        }
      }
      return await withStorageLock(localStorage, run);
    } finally {
      inflight = null;
    }
  })();
  return inflight;
}

// Forced sign-out: tell the login page why, then leave. Requests whose 401
// arrives together all end up here; only the one that still finds a session
// leaves, so unsaved edits make the browser ask once, not once per request.
function expireSession(): never {
  if (getToken() || localStorage.getItem(REFRESH_KEY)) {
    clearSession();
    setSessionNotice(SESSION_EXPIRED_MESSAGE);
    if (window.location.pathname !== "/login") window.location.assign("/login");
  }
  throw new ApiError(401, "session_expired");
}

// Every API request, including the token refresh, gives up after this long.
// (Log streams use EventSource, not this client.) A timeout is not a network
// error, not a refresh failure and never a sign-out: it surfaces as
// ApiError(0, "timeout") and the caller may retry.
export const REQUEST_TIMEOUT_MS = 30_000;

async function timedFetch(url: string, init: RequestInit): Promise<Response> {
  const ctl = new AbortController();
  let timedOut = false;
  const timer = setTimeout(() => {
    timedOut = true;
    ctl.abort();
  }, REQUEST_TIMEOUT_MS);
  try {
    return await fetch(url, { ...init, signal: ctl.signal });
  } catch (e) {
    if (timedOut) throw new ApiError(0, "timeout");
    throw e;
  } finally {
    clearTimeout(timer);
  }
}

async function send(path: string, opts: RequestInit): Promise<Response> {
  const headers = new Headers(opts.headers);
  const token = getToken();
  if (token) headers.set("Authorization", `Bearer ${token}`);
  if (opts.body != null && !headers.has("Content-Type")) headers.set("Content-Type", "application/json");
  try {
    return await timedFetch(`${API_BASE}${path}`, { ...opts, headers });
  } catch (e) {
    if (e instanceof ApiError) throw e;
    throw new ApiError(0, "network_error");
  }
}

export async function apiFetch<T>(path: string, opts: RequestInit = {}): Promise<T> {
  const sentWith = getToken();
  let res = await send(path, opts);
  if (res.status === 401 && !path.startsWith("/auth/") && (getToken() || localStorage.getItem(REFRESH_KEY))) {
    const outcome = await refreshOnce(sentWith);
    if (outcome === "expired") expireSession();
    // A 429, 5xx or network error while refreshing keeps the session.
    if (outcome === "unavailable") throw new ApiError(503, "refresh_unavailable");
    res = await send(path, opts);
    if (res.status === 401) expireSession();
  }
  if (!res.ok) {
    const body = parseErrorBody(await res.text());
    if (body.code === "role_forbidden") for (const fn of [...forbiddenListeners]) fn();
    throw new ApiError(res.status, body.code, parseRetryAfter(res.headers.get("Retry-After")), body.field, body.message, body.reference);
  }
  const text = await res.text();
  return (text ? JSON.parse(text) : undefined) as T;
}

// ---- typed wrappers (Plan 4 Task 12)

// CreateServiceBody is one of the three create bodies of POST /services:
// a repo (app), a managed database, or an image (Part 2). name is optional:
// the server derives it from the repo or the type.
export type CreateServiceBody =
  | { projectId: string; repoUrl: string; branch?: string; name?: string }
  | { projectId: string; database: "postgres" | "mysql" | "redis" | "mongodb"; name?: string }
  | { projectId: string; image: string; name?: string }
  // A repository of a connected GitHub account (Plan 5); auto-deploy starts on.
  | { projectId: string; github: { installationId: number; repoId: number; branch: string }; autoDeploy: boolean; name?: string }
  // An empty service (Plan 4 P2-7): an app without a repo yet.
  | { projectId: string; name?: string };

export function createService(body: CreateServiceBody): Promise<ServiceJSON> {
  return apiFetch<ServiceJSON>("/services", { method: "POST", body: JSON.stringify(body) });
}

// renameService is PATCH /services/:id with {name} (Plan 4 P2-1): 409
// name_taken when another service of the project has the same slug. The
// answer adds referencedBy (GATE-STAFF-1): the names of the other services
// that still need a hand: a variable of theirs names the old slug and is not
// tied to the renamed service ([] when none does or the slug did not change).
export type RenameJSON = ServiceJSON & { referencedBy?: string[] };

export function renameService(serviceId: string, name: string): Promise<RenameJSON> {
  return apiFetch<RenameJSON>(`/services/${encodeURIComponent(serviceId)}`, {
    method: "PATCH",
    body: JSON.stringify({ name }),
  });
}

// updateSettings sends a partial settings body (null clears a field). A 400
// invalid_settings carries the field and message on the ApiError.
export function updateSettings(serviceId: string, patch: SettingsPatch & GithubPatch): Promise<ServiceJSON> {
  return apiFetch<ServiceJSON>(`/services/${encodeURIComponent(serviceId)}/settings`, {
    method: "PATCH",
    body: JSON.stringify(patch),
  });
}

// ---- workspaces, members and invites

export const listProjects = (workspaceId: string) => apiFetch<Project[]>(`/projects?${new URLSearchParams({ workspaceId })}`);

const workspacePath = (id: string, rest = "") => `/workspaces/${encodeURIComponent(id)}${rest}`;
const json = (method: string, body: unknown): RequestInit => ({ method, body: JSON.stringify(body) });

export const listWorkspaces = () => apiFetch<Workspace[]>("/workspaces");
export const createWorkspace = (name: string) => apiFetch<Workspace>("/workspaces", json("POST", { name }));
export const renameWorkspace = (id: string, name: string) => apiFetch<Workspace>(workspacePath(id), json("PATCH", { name }));
export const deleteWorkspace = (id: string) => apiFetch<void>(workspacePath(id), { method: "DELETE" });

export const listMembers = (id: string) => apiFetch<WorkspaceMember[]>(workspacePath(id, "/members"));
export const setMemberRole = (id: string, userId: string, role: Role) => apiFetch<WorkspaceMember>(workspacePath(id, `/members/${encodeURIComponent(userId)}`), json("PATCH", { role }));
// removeMember is also how the user leaves.
export const removeMember = (id: string, userId: string) => apiFetch<void>(workspacePath(id, `/members/${encodeURIComponent(userId)}`), { method: "DELETE" });

export const listInvites = (id: string) => apiFetch<WorkspaceInvite[]>(workspacePath(id, "/invites"));
export const createInvite = (id: string, email: string, role: Role, grants: NewGrant[] = []) => apiFetch<CreatedInvite>(workspacePath(id, "/invites"), json("POST", { email, role, ...(grants.length > 0 ? { grants } : {}) }));
export const revokeInvite = (id: string, inviteId: string) => apiFetch<void>(workspacePath(id, `/invites/${encodeURIComponent(inviteId)}`), { method: "DELETE" });

// ---- access by project, service and deployment

export const listWorkspaceAccess = (id: string) => apiFetch<MemberAccess[]>(workspacePath(id, "/access"));
export const listTargetAccess = (type: TargetType, id: string) => apiFetch<TargetAccess[]>(`/${type}s/${encodeURIComponent(id)}/access`);
const grantsPath = (id: string, userId: string) => workspacePath(id, `/members/${encodeURIComponent(userId)}/grants`);
// setGrant also changes the role of a grant on the same target.
export const setGrant = (id: string, userId: string, grant: NewGrant) => apiFetch<Grant>(grantsPath(id, userId), json("PUT", grant));
export const removeGrant = (id: string, userId: string, grantId: string) => apiFetch<void>(`${grantsPath(id, userId)}/${encodeURIComponent(grantId)}`, { method: "DELETE" });

// listServices: only those the user can see, each with their role on it.
export const listServices = (projectId?: string) => apiFetch<ServiceJSON[]>(`/services${projectId === undefined ? "" : `?${new URLSearchParams({ projectId })}`}`);
export const listDeployments = (serviceId?: string) => apiFetch<Deployment[]>(`/deployments${serviceId === undefined ? "" : `?${new URLSearchParams({ serviceId })}`}`);

// A deployment with what its viewers know of its service.
export interface DeploymentDetails extends Deployment {
  service: { id: string; projectId: string; name: string; slug: string; serviceType: string };
}
export const getDeployment = (id: string) => apiFetch<DeploymentDetails>(`/deployments/${encodeURIComponent(id)}`);

// The token travels in the body, never in an address.
export const previewInvite = (token: string) => apiFetch<InvitePreview>("/invites/preview", json("POST", { token }));
export const acceptInvite = (token: string) => apiFetch<Workspace>("/invites/accept", json("POST", { token }));

// ---- GitHub (Plan 5). Every route answers 404 github_not_configured while
// the integration is off on the server.

// getGitHubStatus: the accounts belong to a workspace, the personal one
// without an id.
export function getGitHubStatus(workspaceId: string | null): Promise<GitHubStatus> {
  return apiFetch<GitHubStatus>(`/github/status${workspaceId === null ? "" : `?${new URLSearchParams({ workspaceId })}`}`);
}

export function connectGitHub(body: { code: string; state: string; installationId?: number }): Promise<GitHubConnectResult> {
  return apiFetch<GitHubConnectResult>("/github/installations", { method: "POST", body: JSON.stringify(body) });
}

// ---- signing in with GitHub

export interface AuthResult {
  token: string;
  refreshToken: string;
  user: { id: string; email: string; name: string | null };
}

export interface GitHubSignInStart {
  authorizeUrl: string;
  state: string;
  verifier: string;
}

export interface GitHubSignInFinish {
  code: string;
  state: string;
  verifier: string;
}

export function getAuthMethods(): Promise<{ password: boolean; github: boolean }> {
  return apiFetch(`/auth/methods`);
}

// startGitHubSignIn: "signin" on the sign-in page, "link" lets a GitHub
// account sign in to the account that is signed in now. An account with a
// password must give it to turn this on (403 password_required or
// password_wrong); it is sent with this one request and never kept. The
// state this answers is the proof, so linkGitHubSignIn sends no password.
export function startGitHubSignIn(kind: "signin" | "link", password?: string): Promise<GitHubSignInStart> {
  return apiFetch(kind === "signin" ? `/auth/github/start` : `/github/signin/start`, { method: "POST", body: JSON.stringify(kind === "link" && password ? { password } : {}) });
}

// A GitHub user without an account here. None is made until they ask for it.
export interface NewGitHubAccount {
  newAccount: { login: string; email: string; ticket: string };
}

export function finishGitHubSignIn(body: GitHubSignInFinish): Promise<AuthResult | NewGitHubAccount> {
  return apiFetch(`/auth/github/finish`, { method: "POST", body: JSON.stringify(body) });
}

export function createGitHubAccount(body: { ticket: string; verifier: string }): Promise<AuthResult> {
  return apiFetch(`/auth/github/create`, { method: "POST", body: JSON.stringify(body) });
}

// The server ends the account's other sessions when its GitHub user changes or
// goes; this one is named so that it stays.
function ownSession(): { refreshToken?: string } {
  const refreshToken = localStorage.getItem(REFRESH_KEY);
  return refreshToken ? { refreshToken } : {};
}

export function linkGitHubSignIn(body: GitHubSignInFinish): Promise<{ signInLogin: string }> {
  return apiFetch(`/github/signin`, { method: "POST", body: JSON.stringify({ ...body, ...ownSession() }) });
}

// Turning it off asks for the account's password too (403 password_required
// or password_wrong); it is sent with this one request and never kept.
export function turnOffGitHubSignIn(password: string): Promise<void> {
  return apiFetch(`/github/signin`, { method: "DELETE", body: JSON.stringify({ ...ownSession(), password }) });
}

export function disconnectGitHub(installationId: number): Promise<void> {
  return apiFetch<void>(`/github/installations/${installationId}`, { method: "DELETE" });
}

export function listGitHubRepos(installationId: number, q: string, page: number): Promise<GitHubRepoPage> {
  return apiFetch<GitHubRepoPage>(`/github/repos?${new URLSearchParams({ installationId: String(installationId), q, page: String(page) })}`);
}

// listDeploymentErrors reads the log lines that can say why a deployment
// failed: the build's and Infra Pilot's own.
export async function listDeploymentErrors(deploymentId: string): Promise<LogEntry[]> {
  const res = await apiFetch<{ logs: LogEntry[] }>(`/logs/deployments/${encodeURIComponent(deploymentId)}?sources=build,system&limit=200`);
  return res.logs;
}

export function listGitHubBranches(installationId: number, repoId: number, page: number): Promise<GitHubBranchPage> {
  return apiFetch<GitHubBranchPage>(`/github/repos/${repoId}/branches?${new URLSearchParams({ installationId: String(installationId), page: String(page) })}`);
}

export function startDetect(serviceId: string): Promise<{ id: string; status: string }> {
  return apiFetch<{ id: string; status: string }>(`/services/${encodeURIComponent(serviceId)}/detect`, { method: "POST" });
}

export function getDetect(serviceId: string, runId: string, signal?: AbortSignal): Promise<DetectRunJSON> {
  return apiFetch<DetectRunJSON>(`/services/${encodeURIComponent(serviceId)}/detect/${encodeURIComponent(runId)}`, { signal });
}

// convertService is POST /services/:id/convert (Plan 4 Task 13) with a done
// detect run: dryRun answers the proposal ("What changes") without writing.
// It never redeploys.
export function convertService(serviceId: string, detectRunId: string, dryRun: boolean): Promise<unknown> {
  return apiFetch<unknown>(`/services/${encodeURIComponent(serviceId)}/convert`, {
    method: "POST",
    body: JSON.stringify({ detectRunId, dryRun }),
  });
}

// deployService starts a deployment; serviceType picks the body (PROD-1:
// only a repo-built service sends commitSha "HEAD").
export function deployService(serviceId: string, serviceType: string): Promise<unknown> {
  return apiFetch(`/services/${encodeURIComponent(serviceId)}/deploy`, { method: "POST", body: JSON.stringify(deployRequestBody(serviceType)) });
}

// getService is GET /services/:id (Plan 4 P2-7); null when the service is
// gone (404).
export async function getService(serviceId: string): Promise<ServiceJSON | null> {
  try {
    return await apiFetch<ServiceJSON>(`/services/${encodeURIComponent(serviceId)}`);
  } catch (err) {
    if (err instanceof ApiError && err.status === 404) return null;
    throw err;
  }
}

// signedInUserId is the subject of the access token, "" when it cannot be
// read. Only to name oneself in a path: the API checks every request.
export function signedInUserId(): string {
  try {
    const body = getToken().split(".")[1].replace(/-/g, "+").replace(/_/g, "/");
    const { sub } = JSON.parse(atob(body)) as { sub?: unknown };
    return typeof sub === "string" ? sub : "";
  } catch {
    return "";
  }
}

// logout revokes the refresh token on the server and clears local tokens.
export async function logout(): Promise<void> {
  const refreshToken = localStorage.getItem(REFRESH_KEY);
  clearSession();
  if (!refreshToken) return;
  try {
    await fetch(`${API_BASE}/auth/logout`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ refreshToken }),
    });
  } catch {
    // Offline: the token still expires on its own.
  }
}
