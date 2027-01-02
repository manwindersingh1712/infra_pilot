import { useSyncExternalStore } from "react";
import { getUserEmail, humanizeApiError, listWorkspaces, onRoleForbidden, onSessionEnd } from "../lib/api";
import { choiceValue, pickWorkspace, readChoice, type Workspace } from "../lib/workspaces";

// The signed-in user's workspaces and the current one, shared by the top bar,
// the projects page, GitHub and the workspace settings. The choice is kept in
// localStorage for the next visit and dropped with the session; an open tab
// keeps its own.
interface WorkspacesState {
  // null until the first answer.
  list: Workspace[] | null;
  current: Workspace | null;
  error: string | null;
  // The chosen workspace turned out to be gone, and nobody said so yet.
  lost: boolean;
}

const KEY = "cp_workspace";
const NONE: WorkspacesState = { list: null, current: null, error: null, lost: false };

let state = NONE;
let chosen: string | null = null;
let session = 0;
let latest = 0;
const listeners = new Set<() => void>();

function set(next: WorkspacesState) {
  state = next;
  for (const fn of listeners) fn();
}

function stored(): string | null {
  try {
    return readChoice(localStorage.getItem(KEY), getUserEmail());
  } catch {
    return null;
  }
}

function remember(id: string | null) {
  chosen = id;
  try {
    if (id === null) localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, choiceValue(id, getUserEmail()));
  } catch {
    // storage blocked: the choice lasts as long as the tab
  }
}

onSessionEnd(() => {
  session++;
  remember(null);
  set(NONE);
});

function apply(list: Workspace[]) {
  const want = chosen ?? stored();
  const current = pickWorkspace(list, want);
  const lost = want !== null && current?.id !== want;
  if (lost) remember(null);
  set({ list, current, error: null, lost: state.lost || lost });
}

export function takeLost(): boolean {
  const was = state.lost;
  if (was) set({ ...state, lost: false });
  return was;
}

export function useWorkspaces(): WorkspacesState {
  return useSyncExternalStore(
    (fn) => {
      listeners.add(fn);
      return () => void listeners.delete(fn);
    },
    () => state,
  );
}

// currentWorkspaceId is known before the list is: the stored choice.
export const currentWorkspaceId = (): string | null => state.current?.id ?? chosen ?? stored();

export async function loadWorkspaces(): Promise<void> {
  const mine = session;
  const call = ++latest;
  try {
    const list = await listWorkspaces();
    if (mine === session && call === latest) apply(list);
  } catch (err) {
    // What is known stays; a page that has nothing yet shows the error.
    if (mine === session && call === latest) set({ ...state, error: humanizeApiError(err) });
  }
}

export const refreshWorkspaces = (): void => void loadWorkspaces();

// The user's role may have changed since the list was read.
onRoleForbidden(refreshWorkspaces);

// selectWorkspace makes id the current workspace. One that is not in the list
// yet (just joined, or the page opened on its project) is read again.
export function selectWorkspace(id: string): void {
  if (currentWorkspaceId() === id && chosen === id && state.current?.id === id) return;
  remember(id);
  const current = state.list?.find((w) => w.id === id);
  if (current) set({ ...state, current });
  else if (state.list) refreshWorkspaces();
}

// noteWorkspace puts a created, joined or renamed workspace in the list.
export function noteWorkspace(w: Workspace): void {
  latest++; // an older list on its way does not know it
  if (!state.list) {
    refreshWorkspaces();
    return;
  }
  const known = state.list.some((x) => x.id === w.id);
  set({ ...state, list: known ? state.list.map((x) => (x.id === w.id ? w : x)) : [...state.list, w], current: state.current?.id === w.id ? w : state.current });
}

// forgetWorkspace: the user deleted it or left it.
export function forgetWorkspace(id: string): void {
  latest++;
  const list = state.list?.filter((w) => w.id !== id) ?? null;
  if (currentWorkspaceId() === id) remember(null);
  set({ ...state, list, current: list ? pickWorkspace(list, chosen ?? stored()) : null });
}
