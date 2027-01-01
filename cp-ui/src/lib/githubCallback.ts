// What the GitHub redirect brought, taken from the address bar before the app
// renders (main.tsx). The OAuth code and state live in this module only: they
// are never in the router, the history, storage or the console.
import { connectGitHub, getToken, getUserEmail, onSessionEnd } from "./api";
import { CALLBACK_PATH, callbackView, readCallbackParams, readReconnect, reconnectValue, safeReturnPath, type CallbackParams, type GitHubConnectResult } from "./github";

const RETURN_KEY = "cp_github_return";
const RECONNECT_KEY = "cp_github_reconnect";

// Neither outlives the user's session.
onSessionEnd(() => {
  clearReturnPath();
  saveReconnect(null);
});

let params: CallbackParams = readCallbackParams("");
let posted: Promise<GitHubConnectResult> | null = null;

export function captureGitHubCallback(): void {
  const { pathname, search, hash } = window.location;
  if (pathname.replace(/\/+$/, "") !== CALLBACK_PATH) return;
  // The account to connect again is used once, whatever this callback brings.
  const again = takeReconnect();
  // Without a session the code is useless: it is dropped here.
  if (getToken()) params = readCallbackParams(search);
  else clearReturnPath();
  if (params.installationId === null && callbackView(params) === "connect") params = { ...params, installationId: again };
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

// saveReconnect keeps the account that the next callback connects by name;
// null forgets it.
export function saveReconnect(installationId: number | null): void {
  try {
    const value = reconnectValue(installationId, getUserEmail());
    if (value === null) sessionStorage.removeItem(RECONNECT_KEY);
    else sessionStorage.setItem(RECONNECT_KEY, value);
  } catch {
    // storage blocked: the account is offered again after the callback
  }
}

function takeReconnect(): number | null {
  try {
    const raw = sessionStorage.getItem(RECONNECT_KEY);
    sessionStorage.removeItem(RECONNECT_KEY);
    return readReconnect(raw, getUserEmail());
  } catch {
    return null;
  }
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
