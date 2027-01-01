import { useEffect, useRef } from "react";
import { historyStep } from "../lib/historyGuard";

// (The router's useBlocker would need its data router, 18 kB gzip more.)
interface Guard {
  home: unknown;
  path: string;
  ask: (go: () => void) => void;
}
let guard: Guard | null = null;

// setHistoryGuard undoes every move away from the page and puts it to `ask`,
// until the answered function is called.
function setHistoryGuard(ask: Guard["ask"]): () => void {
  const mine: Guard = { home: window.history.state?.idx, path: window.location.pathname, ask };
  guard = mine;
  return () => {
    if (guard === mine) guard = null;
  };
}

// installHistoryGuard listens for the moves. main.tsx calls it before the
// first render: listeners on window run in the order they were added, and the
// router must not see a move that is undone.
export function installHistoryGuard() {
  window.addEventListener("popstate", (e) => {
    if (!guard) return;
    const step = historyStep(guard.home, e.state?.idx, window.location.pathname === guard.path);
    if (step.do === "pass") return;
    e.stopImmediatePropagation();
    if (step.do === "ignore") return;
    window.history.go(-step.delta);
    guard.ask(() => {
      guard = null;
      window.history.go(step.delta);
    });
  });
}

// The user agreed to leave the site with unsaved edits: the browser must not
// ask again. Only for this one move. The edits stay unsaved, so a page that is
// still here, or comes back from the back/forward cache, is guarded as before.
const LEAVE_MS = 2000;
let leavingSite = false;
let leaveTimer: ReturnType<typeof setTimeout> | undefined;

function stayOnSite() {
  clearTimeout(leaveTimer);
  leavingSite = false;
}
window.addEventListener("pageshow", stayOnSite);

export function leaveSite(go: () => void) {
  stayOnSite();
  leavingSite = true;
  leaveTimer = setTimeout(stayOnSite, LEAVE_MS);
  try {
    go();
  } catch (err) {
    stayOnSite();
    throw err;
  }
}

// useUnsavedGuard protects unsaved edits from the browser. Back and Forward
// are put to `ask`, which runs `go` once the user agreed to leave. Reload and
// closing the tab can only show the browser's own question.
export function useUnsavedGuard(unsaved: boolean, ask: (go: () => void) => void) {
  const latestAsk = useRef(ask);
  useEffect(() => {
    latestAsk.current = ask;
  });

  useEffect(() => {
    if (!unsaved) return;
    const release = setHistoryGuard((go) => latestAsk.current(go));
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      if (!leavingSite) e.preventDefault();
    };
    window.addEventListener("beforeunload", onBeforeUnload);
    return () => {
      release();
      window.removeEventListener("beforeunload", onBeforeUnload);
    };
  }, [unsaved]);
}
