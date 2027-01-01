import { useSyncExternalStore } from "react";
import { getGitHubStatus, onSessionEnd } from "../lib/api";
import { ApiError } from "../lib/errors";
import { githubLinkUrl, type GitHubInstallation, type GitHubStatus } from "../lib/github";
import { saveReturnPath } from "../lib/githubCallback";

// The GitHub accounts of the signed-in user, shared by the account menu, the
// New menu and Settings. configured is false until the server said it has a
// GitHub App: a 404 github_not_configured, or no answer yet, shows nothing.
interface GitHubState {
  configured: boolean;
  installations: GitHubInstallation[];
}

const NONE: GitHubState = { configured: false, installations: [] };
let state = NONE;
let session = 0;
let latest = 0;
const listeners = new Set<() => void>();

function set(next: GitHubState) {
  state = next;
  for (const fn of listeners) fn();
}

onSessionEnd(() => {
  session++;
  set(NONE);
});

export function useGitHub(): GitHubState {
  return useSyncExternalStore(
    (fn) => {
      listeners.add(fn);
      return () => listeners.delete(fn);
    },
    () => state,
  );
}

// noteGitHubStatus keeps the accounts of a status answer, not its links: their
// state is one-time and short-lived.
export function noteGitHubStatus(s: GitHubStatus): void {
  set({ configured: true, installations: s.installations });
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
    if (mine === session && err instanceof ApiError && err.code === "github_not_configured") set(NONE);
    throw err;
  }
}

export const refreshGitHub = (): void => void loadGitHub().catch(() => undefined);

// openGitHub leaves for GitHub in this tab with a fresh link: "install" picks
// an account and its repositories, "authorize" finishes an install that began
// on GitHub. leave is the page's unsaved-changes guard; it asks only once the
// link is there, so a failed request loses nothing. returnTo is where the
// callback page goes back to.
export async function openGitHub(kind: "install" | "authorize", leave: (go: () => void) => void, returnTo: string): Promise<void> {
  const s = await loadGitHub();
  const url = githubLinkUrl(kind === "install" ? s.installUrl : s.authorizeUrl);
  if (url === null) throw new ApiError(503, "unavailable");
  leave(() => {
    saveReturnPath(returnTo);
    window.location.assign(url);
  });
}
