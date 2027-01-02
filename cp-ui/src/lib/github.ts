// Pure helpers of the GitHub screens (Plan 5 Task 7) and the JSON of the
// GitHub routes. No DOM, no React, no import.meta: node runs them in
// scripts/checks/github.ts.
import { ApiError } from "./errors.ts";
import { relativeTime } from "./relativeTime.ts";

export interface GitHubInstallation {
  installationId: number;
  accountLogin: string;
  accountType: string;
  suspended: boolean;
  linkedByLogin: string;
  manageUrl: string;
}

// GET /github/status. Both links carry a one-time state that lives 10
// minutes, so they are fetched when they are needed and never rendered.
export interface GitHubStatus {
  configured: true;
  // The accounts belong to this workspace. canManage: the user may connect and
  // disconnect them; without it both links are "".
  workspaceId: string;
  canManage: boolean;
  installUrl: string;
  authorizeUrl: string;
  installations: GitHubInstallation[];
  // The GitHub account the user signs in to Infra Pilot with, null when off.
  signInLogin: string | null;
  // The account has a password, which turning GitHub sign-in on or off asks
  // for. False for an account made with GitHub; absent from an older server.
  hasPassword?: boolean;
}

// POST /github/installations.
export interface GitHubConnectResult extends GitHubStatus {
  linked: number[];
  skipped: { installationId: number; accountLogin: string; reason: string }[];
}

export interface GitHubRepo {
  id: number;
  fullName: string;
  private: boolean;
  defaultBranch: string;
  pushedAt: string | null;
  archived: boolean;
  // A hint; only the branches answer's empty is exact.
  empty: boolean;
}

export interface GitHubRepoPage {
  repos: GitHubRepo[];
  hasNext: boolean;
  truncated: boolean;
}

export interface GitHubBranchPage {
  branches: string[];
  defaultBranch: string | null;
  hasNext: boolean;
  hiddenBranches: number;
  empty: boolean;
  truncated: boolean;
}

// A service's GitHub link. connected is false when Infra Pilot can no longer
// read the repository; installationId is null when the access was removed.
export interface ServiceGithub {
  installationId: number | null;
  repoId: number;
  fullName: string;
  accountLogin: string | null;
  connected: boolean;
}

export interface LastPush {
  sha: string;
  outcome: string;
  deploymentId: string | null;
  at: string;
}

const HEX_SHA = /^[0-9a-f]{7,64}$/i;

// shortSha is a commit as deploymentHeading writes it, or "".
export function shortSha(sha: string | null | undefined): string {
  const s = sha?.trim() ?? "";
  return HEX_SHA.test(s) ? s.slice(0, 7).toLowerCase() : "";
}

export const DEFAULT_RETURN_PATH = "/projects";
export const CALLBACK_PATH = "/github/callback";

// safeReturnPath is where a finished connect goes back to: a path of this
// site, and never the callback or a sign-in page. Anything else is /projects.
export function safeReturnPath(path: string | null | undefined): string {
  // eslint-disable-next-line no-control-regex
  if (!path || !path.startsWith("/") || /[\\\u0000-\u0020]/.test(path)) return DEFAULT_RETURN_PATH;
  const base = "https://same-origin.invalid";
  let u: URL;
  try {
    u = new URL(path, base);
  } catch {
    return DEFAULT_RETURN_PATH;
  }
  // "/.//evil.com" resolves to the path "//evil.com".
  if (u.origin !== base || u.pathname.startsWith("//")) return DEFAULT_RETURN_PATH;
  if (/^\/(github|login|signup|invite)(\/|$)/i.test(u.pathname)) return DEFAULT_RETURN_PATH;
  return u.pathname + u.search + u.hash;
}

// githubLinkUrl is url when it is on https://github.com, else null: the
// browser leaves for no other place.
export function githubLinkUrl(url: string | null | undefined): string | null {
  try {
    const u = new URL(url ?? "");
    return u.origin === "https://github.com" && u.username === "" && u.password === "" ? u.href : null;
  } catch {
    return null;
  }
}

export function relativePushed(pushedAt: string | null, now: number): string {
  const t = pushedAt === null ? "" : relativeTime(pushedAt, now);
  return t && `pushed ${t}`;
}

// The worker's warning on a queued push that its service no longer wants.
const PUSH_SETTINGS_CHANGED = "Not deployed: the service's repository, branch or auto-deploy setting changed after this push.";

// lastPushText says what the last push did. deployment is the one it started,
// when the page knows it: the stored outcome stays "queued" for good.
export function lastPushText(lp: LastPush | null | undefined, deployment?: { status: string; warnings?: string[] | null }): string {
  if (!lp) return "";
  const head = `Last push ${shortSha(lp.sha) || "(unknown commit)"}: `;
  switch (lp.outcome) {
    case "queued":
      break;
    case "skipped_ci":
      return `${head}not deployed, its commit message asks to skip it (for example [skip ci]).`;
    case "duplicate_commit":
      return `${head}not deployed again, this commit already had a deployment from an earlier push. Select Deploy to deploy it.`;
    case "rate_limited":
      return `${head}not deployed, too many pushes in 10 minutes. Select Deploy to deploy it.`;
    case "auto_deploy_off":
      return `${head}not deployed, auto-deploy was off.`;
    default:
      return `${head}not deployed.`;
  }
  switch (deployment?.status) {
    case "queued":
      return `${head}deployment queued.`;
    case "building":
    case "deploying":
      return `${head}deploying.`;
    case "deployed":
      return `${head}deployed.`;
    case "failed":
      if (deployment.warnings?.some((w) => w.startsWith("Superseded by "))) return `${head}not deployed, a newer deployment replaced it.`;
      if (deployment.warnings?.includes(PUSH_SETTINGS_CHANGED)) return `${head}not deployed, the service's repository, branch or auto-deploy setting changed after it.`;
      return `${head}the deployment failed.`;
  }
  return `${head}a deployment was started.`;
}

// ---- the callback page

export interface CallbackParams {
  code: string;
  state: string;
  installationId: number | null;
  setupAction: string;
  error: string;
}

export function readCallbackParams(search: string): CallbackParams {
  const q = new URLSearchParams(search);
  const raw = q.get("installation_id") ?? "";
  const id = /^[1-9]\d*$/.test(raw) && Number.isSafeInteger(Number(raw)) ? Number(raw) : null;
  return { code: q.get("code") ?? "", state: q.get("state") ?? "", installationId: id, setupAction: q.get("setup_action") ?? "", error: q.get("error") ?? "" };
}

// An account to connect again after a disconnect is named by its installation
// id: the API brings a disconnected account back only when it is named. The
// id waits in sessionStorage while the browser is at GitHub, with the user it
// belongs to. reconnectValue is what is stored, null when nothing may be.
const validId = (id: unknown): id is number => typeof id === "number" && Number.isSafeInteger(id) && id > 0;

export function reconnectValue(installationId: number | null | undefined, user: string): string | null {
  return validId(installationId) ? JSON.stringify({ id: installationId, user }) : null;
}

// readReconnect is the stored id when it is one and belongs to user.
export function readReconnect(raw: string | null, user: string): number | null {
  try {
    const v = JSON.parse(raw ?? "null") as { id?: unknown; user?: unknown } | null;
    return v && v.user === user && validId(v.id) ? v.id : null;
  } catch {
    return null;
  }
}

// What a sign-in with GitHub, or turning it on, keeps while the browser is at
// GitHub. The verifier is what makes this browser the only one that can finish
// it; the state tells its callback from a connect's. readPending is null for
// anything else, an older one than GitHub's state (10 minutes) included.
export interface PendingSignIn {
  kind: "signin" | "link";
  state: string;
  verifier: string;
  at: number;
}

const PENDING_MS = 10 * 60_000;

export function readPending(raw: string | null, now: number): PendingSignIn | null {
  try {
    const v = JSON.parse(raw ?? "null") as Partial<PendingSignIn> | null;
    if (!v || (v.kind !== "signin" && v.kind !== "link") || typeof v.at !== "number" || now - v.at > PENDING_MS || v.at > now) return null;
    if (typeof v.state !== "string" || !v.state || typeof v.verifier !== "string" || !v.verifier) return null;
    return { kind: v.kind, state: v.state, verifier: v.verifier, at: v.at };
  } catch {
    return null;
  }
}

// callbackView: "connect" posts the code; "finish" offers the authorize link,
// because a code without a state (an install that began on GitHub) is never
// posted (Q4); "request" waits for an organisation owner; "denied" was
// cancelled on GitHub; "failed" is every other error GitHub names.
export function callbackView(p: CallbackParams): "connect" | "finish" | "request" | "denied" | "failed" {
  if (p.setupAction === "request") return "request";
  if (p.error) return p.error === "access_denied" ? "denied" : "failed";
  return p.code && p.state ? "connect" : "finish";
}

const SKIP_TEXTS: Record<string, string> = {
  linked_elsewhere: "is connected to another workspace, which may be one of yours. Disconnect it there first.",
  disconnected: "was disconnected here. Connect it again to use its repositories.",
  needs_choice: "is not connected to this workspace yet. If you connect it, everyone in this workspace with the member role or higher can read and deploy its repositories that Infra Pilot can access.",
  not_account_owner: "is not your account. Only its owner can connect it.",
  not_org_admin: "is an organization you do not administer. Only an administrator of it can connect it.",
  org_unreadable: "could not be connected: Infra Pilot cannot check whether you administer this organization. Its GitHub app needs the organization permission \"Members: read\", and the organization must approve it.",
  unsupported_account: "is a type of GitHub account Infra Pilot cannot use.",
};

// connectLines is a connect's answer in words: nothing is true when GitHub
// showed no installation at all, again the accounts that are connected only when
// they are named: removed before, or never chosen for this workspace.
export function connectLines(r: GitHubConnectResult): { connected: string | null; accounts: string; skipped: string[]; again: { installationId: number; accountLogin: string; before: boolean }[]; nothing: boolean } {
  const logins = r.linked.map((id) => r.installations.find((i) => i.installationId === id)?.accountLogin).filter((l): l is string => !!l);
  const accounts = logins.map((l) => `@${l}`).join(", ");
  return {
    connected: accounts ? `Connected ${accounts}.` : null,
    accounts,
    skipped: r.skipped.map((s) => `@${s.accountLogin} ${SKIP_TEXTS[s.reason] ?? "could not be connected."}`),
    again: r.skipped
      .filter((s) => (s.reason === "disconnected" || s.reason === "needs_choice") && validId(s.installationId))
      .map((s) => ({ installationId: s.installationId, accountLogin: s.accountLogin, before: s.reason === "disconnected" })),
    nothing: r.linked.length === 0 && r.skipped.length === 0,
  };
}

export const NOTHING_FOUND = "No GitHub installation of Infra Pilot was found for your GitHub account.";

// ---- repositories and services

export function accountTypeLabel(accountType: string): string {
  return accountType === "User" ? "Personal" : accountType;
}

// githubRepoName is "owner/name" of an https://github.com URL, as the API
// reads it (githubRepoName in githubrepos.go), or null.
export function githubRepoName(repoUrl: string | null | undefined): string | null {
  let u: URL;
  try {
    u = new URL(repoUrl ?? "");
  } catch {
    return null;
  }
  if (u.origin !== "https://github.com") return null;
  // new URL resolves "..": a path that changed is not a repository's.
  if (/\/\.\.?(\/|$)/.test(repoUrl ?? "")) return null;
  const name = u.pathname.replace(/^\//, "").replace(/\/+$/, "").replace(/(.)\.git$/i, "$1");
  return /^[A-Za-z0-9_-]+\/[A-Za-z0-9._-]+$/.test(name) ? name : null;
}

// The API reads at most this many pages (1,000 repositories).
const MAX_REPO_PAGES = 10;

// findRepo looks for the repository called exactly name (GitHub ignores the
// letter case). The list is a substring search, newest push first, so it may
// be on a later page. "cut": it was not found, but GitHub has more
// repositories than the API reads.
export async function findRepo(name: string, list: (q: string, page: number) => Promise<GitHubRepoPage>): Promise<GitHubRepo | "none" | "cut"> {
  const want = name.toLowerCase();
  for (let page = 1; ; page++) {
    const p = await list(name, page);
    const repo = p.repos.find((r) => r.fullName.toLowerCase() === want);
    if (repo) return repo;
    if (!p.hasNext) return p.truncated ? "cut" : "none";
    if (page === MAX_REPO_PAGES) return "cut";
  }
}

export interface FoundRepo {
  account: GitHubInstallation;
  fullName: string;
}

// At most this many list requests per search: the API allows 30 a minute.
const MAX_ID_REQUESTS = 12;

// findRepoById looks for a repository by its id, which a rename, a transfer
// and a renamed account keep, in the accounts in the given order. First by its
// last known name (usually one request an account), then in the whole lists. An
// account that cannot be read is passed over. null: not found.
export async function findRepoById(repoId: number, fullName: string, accounts: GitHubInstallation[], list: (installationId: number, q: string, page: number) => Promise<GitHubRepoPage>): Promise<FoundRepo | null> {
  const name = fullName.split("/").pop() ?? "";
  let left = MAX_ID_REQUESTS;
  for (const q of name ? [name, ""] : [""]) {
    for (const account of accounts) {
      if (account.suspended) continue;
      for (let page = 1; page <= MAX_REPO_PAGES && left > 0; page++) {
        left--;
        const p = await list(account.installationId, q, page).catch(() => null);
        const repo = p?.repos.find((r) => r.id === repoId);
        if (repo) return { account, fullName: repo.fullName };
        if (!p?.hasNext) break;
      }
    }
  }
  return null;
}

// matchingInstallation is the connected account that owns the repository.
export function matchingInstallation(repoUrl: string | null | undefined, installations: GitHubInstallation[]): GitHubInstallation | null {
  const owner = githubRepoName(repoUrl)?.split("/")[0].toLowerCase();
  return installations.find((i) => i.accountLogin.toLowerCase() === owner) ?? null;
}

// sourceCardState picks what Settings > Source shows: "linked"; "suspended"
// and "lost" (Infra Pilot can no longer read the repository); "choose" (no
// source yet, an account is connected); "linkable" (the repository's owner is
// connected); "connect" (GitHub first); "none" (not on github.com).
export type SourceCardState = "linked" | "suspended" | "lost" | "choose" | "linkable" | "connect" | "none";

export function sourceCardState(svc: { repoUrl: string | null; github?: ServiceGithub | null }, installations: GitHubInstallation[]): SourceCardState {
  if (svc.github) return svc.github.connected ? "linked" : svc.github.installationId === null ? "lost" : "suspended";
  if (svc.repoUrl === null) return installations.length > 0 ? "choose" : "connect";
  if (!githubRepoName(svc.repoUrl)) return "none";
  return matchingInstallation(svc.repoUrl, installations) ? "linkable" : "connect";
}

// branchChoices are the options of the branch field: the default branch
// first, the filter applied, and the chosen branch always among them.
export function branchChoices(branches: string[], defaultBranch: string | null, filter: string, chosen: string): string[] {
  const q = filter.trim().toLowerCase();
  const all = [...new Set(defaultBranch === null ? branches : [defaultBranch, ...branches])];
  const found = all.filter((b) => b.toLowerCase().includes(q));
  return chosen && !found.includes(chosen) ? [chosen, ...found] : found;
}

// commitByline says who started a deployment. The author is a GitHub user
// name or a git name, and the API does not say which, so it gets no "@".
export function commitByline(d: { trigger?: string; commitAuthor?: string | null }): string {
  if (d.trigger === "push") return d.commitAuthor ? `Push by ${d.commitAuthor}` : "Push";
  return d.trigger === "manual" ? "Manual" : "";
}

// unlinkedNotice is the save message when a new repository URL dropped the
// service's GitHub link (T4-2), else null.
export function unlinkedNotice(
  before: { github?: ServiceGithub | null; autoDeploy?: boolean },
  after: { github?: ServiceGithub | null },
  patch: { repoUrl?: unknown },
): string | null {
  if (!before.github || after.github || patch.repoUrl === undefined) return null;
  return `Saved. The new repository is not connected through GitHub${before.autoDeploy ? ", so auto-deploy is off" : ""}. Changes apply to the next deployment.`;
}

// githubCreateError is the message for a branch the API refused; the create
// answer names only the field. null: humanizeApiError has the sentence.
export function githubCreateError(err: unknown): string | null {
  return err instanceof ApiError && err.status === 400 && err.field === "branch" ? "This branch no longer exists in the repository. Choose another one." : null;
}

// signInSwitch says what the GitHub sign-in switch does when it is clicked.
// "ask": the account has a password, so it is asked for first, once, before
// any request (the server checks it when turning on starts and when it is
// turned off). "only": the account was made with GitHub and has no password;
// GitHub is its only way in, so it can neither be turned off nor moved to
// another GitHub account.
export function signInSwitch(hasPassword: boolean): "ask" | "only" {
  return hasPassword ? "ask" : "only";
}

// passwordAsk reads the answer to turning GitHub sign-in on or off: "ask"
// when the account has a password and none was sent, "wrong" when the one
// sent is not it, null for anything else.
export function passwordAsk(err: unknown): "ask" | "wrong" | null {
  if (!(err instanceof ApiError) || err.status !== 403) return null;
  return err.code === "password_required" ? "ask" : err.code === "password_wrong" ? "wrong" : null;
}

export const PASSWORD_ASK_TEXT = {
  ask: "Enter your Infra Pilot password. Turning this on adds a second way to sign in to your account.",
  off: "Enter your Infra Pilot password. After this, only your password signs in to your account.",
  wrong: "That password is not right. Try again.",
} as const;

export const SIGNIN_ONLY_TEXT = "GitHub is the only way to sign in to this account, so it stays on and stays with this GitHub account.";
