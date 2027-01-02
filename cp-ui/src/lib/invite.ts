// The token of an invite link, taken from the address before the app renders
// (main.tsx). It is the credential of the invite: it is kept in this tab's
// sessionStorage only, so that it survives signing in (GitHub included), and
// never reaches the router, the history, the console or a text on screen.
import { useSyncExternalStore } from "react";
import { INVITE_PATH, readInviteToken } from "./workspaces";

const KEY = "cp_invite";

const listeners = new Set<() => void>();
// Also in memory: a browser that blocks storage can still sign in with a
// password, which does not leave the page.
let token: string | null = null;

function set(next: string | null) {
  token = next;
  try {
    if (next === null) sessionStorage.removeItem(KEY);
    else sessionStorage.setItem(KEY, next);
  } catch {
    // storage blocked: see above
  }
  for (const fn of listeners) fn();
}

function capture(): void {
  const { pathname, search, hash } = window.location;
  if (pathname.replace(/\/+$/, "") !== INVITE_PATH || (!hash && !search)) return;
  window.history.replaceState(window.history.state, "", INVITE_PATH);
  // A damaged link does not fall back to an older invite.
  set(readInviteToken(hash));
}

export function captureInvite(): void {
  try {
    token = readInviteToken(sessionStorage.getItem(KEY) ?? "");
  } catch {
    // storage blocked
  }
  capture();
  // A second link pasted on the invite page does not load the page again.
  // Installed before the router, so the router reads the clean address.
  window.addEventListener("popstate", capture);
  window.addEventListener("hashchange", capture);
}

export const inviteToken = (): string | null => token;

// dropInvite forgets the invite: it was accepted, declined or refused, or the
// user signed out.
export function dropInvite(): void {
  if (token !== null) set(null);
}

export function useInviteToken(): string | null {
  return useSyncExternalStore(
    (fn) => {
      listeners.add(fn);
      return () => void listeners.delete(fn);
    },
    () => token,
  );
}

// afterSignIn is the page to go to once signed in.
export const afterSignIn = (): string => (token === null ? "/projects" : INVITE_PATH);
