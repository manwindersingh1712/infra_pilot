import type { ReactNode } from "react";
import { color, radius } from "../../lib/theme";

// AccessList is a bordered list of people or shared things.
export function AccessList({ label, children }: { label: string; children: ReactNode }) {
  return <ul aria-label={label} style={{ listStyle: "none", margin: 0, padding: 0, border: `1px solid ${color.border}`, borderRadius: radius.card, background: color.surface }}>{children}</ul>;
}

export function AccessRow({ first, testId, children }: { first: boolean; testId?: string; children: ReactNode }) {
  return <li data-testid={testId} style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: "6px 10px", padding: "10px 12px 10px 14px", borderTop: first ? undefined : `1px solid ${color.border}` }}>{children}</li>;
}
