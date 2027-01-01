// What the GitHub redirect brought, taken from the address bar before the app
// renders (main.tsx). The OAuth code and state live in this module only: they
// are never in the router, the history, storage or the console.
import { connectGitHub, getToken } from "./api";
import { CALLBACK_PATH, readCallbackParams, safeReturnPath, type CallbackParams, type GitHubConnectResult } from "./github";

const RETURN_KEY = "cp_github_return";

let params: CallbackParams = readCallbackParams("");
let posted: Promise<GitHubConnectResult> | null = null;

export function captureGitHubCallback(): void {
  const { pathname, search, hash } = window.location;
  if (pathname.replace(/\/+$/, "") !== CALLBACK_PATH) return;
  // Without a session the code is useless: it is dropped here.
  if (getToken()) params = readCallbackParams(search);
  if (search || hash) window.history.replaceState(null, "", CALLBACK_PATH);
}

export function callbackParams(): CallbackParams {
  return params;
}

// connectOnce posts the code once, however often the page renders, and
// forgets it: a code and its state work one time only.
export function connectOnce(): Promise<GitHubConnectResult> {
  if (!posted) {
    const { code, state, installationId } = params;
    params = { ...params, code: "", state: "" };
    posted = connectGitHub({ code, state, ...(installationId === null ? {} : { installationId }) });
  }
  return posted;
}

export function saveReturnPath(path: string): void {
  try {
    sessionStorage.setItem(RETURN_KEY, safeReturnPath(path));
  } catch {
    // storage blocked: the connect goes back to the projects
  }
}

export function readReturnPath(): string {
  try {
    return safeReturnPath(sessionStorage.getItem(RETURN_KEY));
  } catch {
    return safeReturnPath(null);
  }
}

export function clearReturnPath(): void {
  try {
    sessionStorage.removeItem(RETURN_KEY);
  } catch {
    // storage blocked: nothing to clear
  }
}
