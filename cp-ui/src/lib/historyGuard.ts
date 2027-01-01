// What to do with a browser Back or Forward while a page has unsaved edits.
// Pure module.

export type HistoryStep =
  // Nothing is lost: the router handles it.
  | { do: "pass" }
  // The guard's own way back to the page: nobody else needs to see it.
  | { do: "ignore" }
  // Undo the move, ask, and repeat it with history.go(delta).
  | { do: "ask"; delta: number };

// historyStep compares the entry the page is on with the one the browser moved
// to, by the router's history index (history.state.idx). An entry without one
// was not made by the router; it cannot be undone, so it passes.
export function historyStep(home: unknown, to: unknown, samePath: boolean): HistoryStep {
  if (typeof home !== "number" || typeof to !== "number") return { do: "pass" };
  if (home === to) return { do: "ignore" };
  return samePath ? { do: "pass" } : { do: "ask", delta: to - home };
}
