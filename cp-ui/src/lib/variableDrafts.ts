import type { DotenvLine } from "./references.ts";

// variableDrafts: pure helpers for the unsaved text of the variable forms.

// createOnce runs at most one job per id at a time; a second call for an id
// whose job still runs does nothing.
export function createOnce(): (id: string, job: () => Promise<void>) => Promise<void> {
  const running = new Set<string>();
  return async (id, job) => {
    if (running.has(id)) return;
    running.add(id);
    try {
      await job();
    } finally {
      running.delete(id);
    }
  };
}

export function variablesDirty(d: {
  adding: boolean;
  newKey: string;
  newValue: string;
  editing: { value: string; stored: string } | null;
  raw: string | null; // the raw editor's text; null = closed
  rawStart: string | null; // the text it opened with; null after a save failed halfway
}): boolean {
  if (d.raw !== null) return d.raw !== d.rawStart;
  if (d.adding && (d.newKey.trim() !== "" || d.newValue !== "")) return true;
  return d.editing !== null && d.editing.value !== d.editing.stored;
}

export function envRecord(vars: { key: string; value: string }[]): Record<string, string> {
  return Object.fromEntries(vars.map((v) => [v.key, v.value]));
}

export function withoutKey(rec: Record<string, string>, key: string): Record<string, string> {
  return Object.fromEntries(Object.entries(rec).filter(([k]) => k !== key));
}

// rebaseStored gives the raw editor's baseline after a failed save: the stored
// state of the keys the save tried, the old baseline for the rest. A variable
// someone else added meanwhile is not in the text, and must not look removed.
export function rebaseStored(base: Record<string, string>, stored: Record<string, string>, tried: string[]): Record<string, string> {
  let next = base;
  for (const k of tried) next = Object.hasOwn(stored, k) ? { ...next, [k]: stored[k] } : withoutKey(next, k);
  return next;
}

// notSavedText names what a failed save left undone; never a value.
export function notSavedText(left: { set: DotenvLine[]; remove: string[] }): string {
  const parts: string[] = [];
  if (left.set.length) parts.push(`Not saved: ${left.set.map((v) => v.key).join(", ")}.`);
  if (left.remove.length) parts.push(`Not deleted: ${left.remove.join(", ")}.`);
  return `${parts.join(" ")} Save again to retry only these.`;
}
