// Search of the command palette and the New service menu. Pure module.
export interface Searchable {
  label: string;
  keywords?: string[];
  // Shown only as an answer to a search.
  searchOnly?: boolean;
}

// score: 0 the label starts with the query, 1 a later word of it does, 2 a
// keyword does, 3 the label or a keyword holds it, null no match.
function score(c: Searchable, q: string): number | null {
  const label = c.label.toLowerCase();
  const keywords = (c.keywords ?? []).map((k) => k.toLowerCase());
  if (label.startsWith(q)) return 0;
  if (label.split(/[\s\-_./:]+/).some((w) => w.startsWith(q))) return 1;
  if (keywords.some((k) => k.startsWith(q))) return 2;
  if (label.includes(q) || keywords.some((k) => k.includes(q))) return 3;
  return null;
}

// rankCommands keeps the matching entries, prefix matches first, otherwise in
// the given order. An empty query answers everything that is not searchOnly.
// Several words must all match: "copy api" finds "Copy ID of api".
export function rankCommands<T extends Searchable>(commands: T[], query: string): T[] {
  const q = query.trim().toLowerCase().replace(/\s+/g, " ");
  if (q === "") return commands.filter((c) => !c.searchOnly);
  const words = q.split(" ");
  const ranked: { c: T; s: number }[] = [];
  for (const c of commands) {
    const whole = score(c, q);
    if (whole !== null) {
      ranked.push({ c, s: whole });
      continue;
    }
    if (words.length > 1 && words.every((w) => score(c, w) !== null)) ranked.push({ c, s: 4 });
  }
  return ranked.sort((a, b) => a.s - b.s).map((r) => r.c);
}

// moveIndex is the next active row for a key, wrapping around; -1 when the
// list is empty or the key does not move.
export function moveIndex(current: number, key: string, count: number): number {
  if (count === 0) return -1;
  if (key === "ArrowDown") return (current + 1) % count;
  if (key === "ArrowUp") return current <= 0 ? count - 1 : current - 1;
  return -1;
}
