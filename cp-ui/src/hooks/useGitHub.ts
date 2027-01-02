import { useSyncExternalStore } from "react";
import { getGitHubStatus, onSessionEnd } from "../lib/api";
import { ApiError } from "../lib/errors";
import { githubLinkUrl, type GitHubInstallation, type GitHubStatus } from "../lib/github";
import { saveReconnect, saveReturnPath } from "../lib/githubCallback";

// The GitHub accounts of the signed-in user, shared by the account menu, the
// New menu and Settings. configured is false until the server said it has a
// GitHub App: a 404 github_not_configured, or no answer yet, shows nothing.
// failed: the server could not be asked, so neither is known.
interface GitHubState {
  configured: boolean;
  failed: boolean;
  installations: GitHubInstallation[];
  signInLogin: string | null;
}

const NONE: GitHubState = { configured: false, failed: false, installations: [], signInLogin: null };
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

// noteGitHubStatus keeps the accounts of a status answer, not its links: their
// state is one-time and short-lived.
export function noteGitHubStatus(s: GitHubStatus): void {
  answered = true;
  set({ configured: true, failed: false, installations: s.installations, signInLogin: s.signInLogin });
}

// loadGitHub reads the status. A failure other than "not configured" keeps
// what is known.
export async function loadGitHub(): Promise<GitHubStatus> {
  const mine = session;
  const call = ++latest;
  try {
    const s = await getGitHubStatus();
    if (mine === session && call === latest) noteGitHubStatus(s);
    return s;
  } catch (err) {
    if (mine === session && err instanceof ApiError && err.code === "github_not_configured") {
      answered = true;
      set(NONE);
    } else if (mine === session && !answered) set({ ...NONE, failed: true });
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
