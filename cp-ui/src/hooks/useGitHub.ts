import { useSyncExternalStore } from "react";
import { getGitHubStatus, onSessionEnd } from "../lib/api";
import { ApiError } from "../lib/errors";
import { githubLinkUrl, type GitHubInstallation, type GitHubStatus } from "../lib/github";
import { saveReconnect, saveReturnPath } from "../lib/githubCallback";
import { currentWorkspaceId } from "./useWorkspaces";

// The GitHub accounts of one workspace, shared by the account menu, the New
// menu and Settings: the open project's workspace, else the current one
// (setGitHubWorkspace). configured is false until the server said it has a
// GitHub App: a 404 github_not_configured, or no answer yet, shows nothing.
// failed: the server could not be asked, so neither is known.
interface GitHubState {
  configured: boolean;
  failed: boolean;
  installations: GitHubInstallation[];
  signInLogin: string | null;
  // The account has a password (true until the server says otherwise).
  hasPassword: boolean;
  // The user may connect and disconnect accounts.
  canManage: boolean;
  // The user is a guest of the workspace: its repositories are not theirs to
  // use, and only signing in with GitHub is left.
  guest: boolean;
}

const NONE: GitHubState = { configured: false, failed: false, installations: [], signInLogin: null, hasPassword: true, canManage: false, guest: false };
let workspace: string | null = null;
let guest = false;
let state = NONE;
// The server has said whether it has a GitHub App.
let answered = false;
let session = 0;
let latest = 0;
const listeners = new Set<() => void>();

function set(next: GitHubState) {
  state = next;
  for (const fn of listeners) fn();
}

onSessionEnd(() => {
  session++;
  workspace = null;
  guest = false;
  answered = false;
  away = false;
  set(NONE);
});

function subscribe(fn: () => void): () => void {
  listeners.add(fn);
  return () => void listeners.delete(fn);
}

export function useGitHub(): GitHubState {
  return useSyncExternalStore(subscribe, () => state);
}

// setGitHubWorkspace switches to a workspace's accounts. Those of the old one
// go at once, and its answers still on their way are dropped.
// A guest may not ask for the workspace's accounts.
export function setGitHubWorkspace(id: string, asGuest = false): void {
  if (workspace !== id || guest !== asGuest) {
    workspace = id;
    guest = asGuest;
    latest++;
    answered = false;
    set({ ...NONE, guest });
  }
  refreshGitHub();
}

// noteGitHubStatus keeps the accounts of a status answer, not its links: their
// state is one-time and short-lived.
export function noteGitHubStatus(s: GitHubStatus): void {
  answered = true;
  if (guest) {
    // The answer is about the user's own workspace.
    set({ ...NONE, configured: true, signInLogin: s.signInLogin, hasPassword: s.hasPassword !== false, guest });
    return;
  }
  workspace = s.workspaceId;
  set({ guest, configured: true, failed: false, installations: s.installations, signInLogin: s.signInLogin, hasPassword: s.hasPassword !== false, canManage: s.canManage });
}

// loadGitHub reads the status, for a page without the top bar (the callback)
// of the workspace chosen last. A failure other than "not configured" keeps
// what is known.
export async function loadGitHub(): Promise<GitHubStatus> {
  const mine = session;
  const call = ++latest;
  try {
    const s = await getGitHubStatus(guest ? null : workspace ?? currentWorkspaceId());
    if (mine === session && call === latest) noteGitHubStatus(s);
    return s;
  } catch (err) {
    if (call !== latest) throw err;
    if (mine === session && err instanceof ApiError && err.code === "github_not_configured") {
      answered = true;
      set({ ...NONE, guest });
    } else if (mine === session && !answered) set({ ...NONE, guest, failed: true });
    throw err;
  }
}

// A GitHub page was opened in another tab: what was changed there is read
// again once, when this tab is visible again. returns counts those moments;
// the lists on screen load again when it moves.
let away = false;
let returns = 0;

export function noteGitHubOpened(): void {
  away = true;
}

document.addEventListener("visibilitychange", () => {
  if (!away || document.visibilityState !== "visible") return;
  away = false;
  returns++;
  for (const fn of listeners) fn();
  refreshGitHub();
});

export function useGitHubReturns(): number {
  return useSyncExternalStore(subscribe, () => returns);
}

export const refreshGitHub = (): void => void loadGitHub().catch(() => undefined);

// openGitHub leaves for GitHub in this tab with a fresh link: "install" picks
// an account and its repositories, "authorize" finishes an install that began
// on GitHub. leave is the page's unsaved-changes guard; it asks only once the
// link is there, so a failed request loses nothing. returnTo is where the
// callback page goes back to, reconnect the disconnected account it names.
export async function openGitHub(kind: "install" | "authorize", leave: (go: () => void, offSite?: boolean) => void, returnTo: string, reconnect: number | null = null): Promise<void> {
  const s = await loadGitHub();
  const url = githubLinkUrl(kind === "install" ? s.installUrl : s.authorizeUrl);
  if (url === null) throw new ApiError(503, "unavailable");
  leave(() => {
    saveReturnPath(returnTo);
    saveReconnect(reconnect);
    window.location.assign(url);
  }, true);
}
