// What the GitHub redirect brought, taken from the address bar before the app
// renders (main.tsx). The OAuth code and state live in this module only: they
// are never in the router, the history, storage or the console.
import { connectGitHub, createGitHubAccount, finishGitHubSignIn, getToken, getUserEmail, linkGitHubSignIn, onSessionEnd, startGitHubSignIn, type AuthResult, type NewGitHubAccount } from "./api";
import { ApiError } from "./errors";
import { CALLBACK_PATH, callbackView, githubLinkUrl, readCallbackParams, readPending, readReconnect, reconnectValue, safeReturnPath, type CallbackParams, type GitHubConnectResult, type PendingSignIn } from "./github";

const RETURN_KEY = "cp_github_return";
const RECONNECT_KEY = "cp_github_reconnect";
const SIGNIN_KEY = "cp_github_signin";

// Neither outlives the user's session.
onSessionEnd(() => {
  clearReturnPath();
  saveReconnect(null);
  takePending();
});

let params: CallbackParams = readCallbackParams("");
let posted: Promise<GitHubConnectResult> | null = null;
let pending: PendingSignIn | null = null;
let signedIn: Promise<AuthResult | NewGitHubAccount> | null = null;
// Held only while the page asks whether to make a new account.
let newAccountVerifier = "";
let turnedOn: Promise<{ signInLogin: string }> | null = null;

export function captureGitHubCallback(): void {
  const { pathname, search, hash } = window.location;
  if (pathname.replace(/\/+$/, "") !== CALLBACK_PATH) return;
  // The account to connect again is used once, whatever this callback brings.
  const again = takeReconnect();
  // A sign-in began in this tab: its callback needs no session yet.
  const mine = takePending();
  const got = readCallbackParams(search);
  if (mine && mine.state === got.state && (mine.kind === "signin" || getToken())) {
    pending = mine;
    params = { ...got, installationId: null };
    window.history.replaceState(null, "", CALLBACK_PATH);
    return;
  }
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

// pendingSignIn is what this callback finishes: a sign-in, turning it on, or
// neither (a connect).
export function pendingSignIn(): PendingSignIn["kind"] | null {
  return pending?.kind ?? null;
}

function takeFinish() {
  const body = { code: params.code, state: params.state, verifier: pending?.verifier ?? "" };
  params = { ...params, code: "", state: "" };
  if (pending) pending = { ...pending, state: "", verifier: "" };
  return body;
}

// Both post the code once, like connectOnce.
export function signInOnce(): Promise<AuthResult | NewGitHubAccount> {
  if (!signedIn) {
    const body = takeFinish();
    newAccountVerifier = body.verifier;
    signedIn = finishGitHubSignIn(body);
  }
  return signedIn;
}

// createAccountOnce uses up the ticket of a finish that found no account.
export function createAccountOnce(ticket: string): Promise<AuthResult> {
  const verifier = newAccountVerifier;
  newAccountVerifier = "";
  return createGitHubAccount({ ticket, verifier });
}

// turnOnOnce sends GitHub's answer once. The password was asked for before
// the trip to GitHub; the state in the answer is the proof of it.
export function turnOnOnce(): Promise<{ signInLogin: string }> {
  if (!turnedOn) turnedOn = linkGitHubSignIn(takeFinish());
  return turnedOn;
}

// beginGitHubSignIn leaves for GitHub in this tab. go runs the navigation,
// through the page's unsaved-changes guard when it has one.
export async function beginGitHubSignIn(kind: PendingSignIn["kind"], go: (leave: () => void) => void = (leave) => leave(), password?: string): Promise<void> {
  const s = await startGitHubSignIn(kind, password);
  const url = githubLinkUrl(s.authorizeUrl);
  if (url === null) throw new ApiError(503, "unavailable");
  go(() => {
    try {
      sessionStorage.setItem(SIGNIN_KEY, JSON.stringify({ kind, state: s.state, verifier: s.verifier, at: Date.now() } satisfies PendingSignIn));
    } catch {
      // storage blocked: the callback cannot be told from a connect's, which
      // refuses its state
    }
    window.location.assign(url);
  });
}

function takePending(): PendingSignIn | null {
  try {
    const raw = sessionStorage.getItem(SIGNIN_KEY);
    sessionStorage.removeItem(SIGNIN_KEY);
    return readPending(raw, Date.now());
  } catch {
    return null;
  }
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
