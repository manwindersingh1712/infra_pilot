import type { ReactNode } from "react";
import { suggestionExistsQuestion, suggestionQuestion, type Suggestion } from "../../lib/references";
import { color, font, fontSize, radius, shadow, weight, z } from "../../lib/theme";
import { Button } from "../ui/Button";

// SuggestionCard offers the variable that joins an app to the database it was
// just connected to (Plan 4 P2-6). With `ask` the key already holds another
// value: Replace or Keep, focus on Keep.
export function SuggestionCard({ suggestion, ask, busy, onAdd, onReplace, onKeep, onDismiss }: {
  suggestion: Suggestion;
  ask: boolean;
  busy: boolean;
  onAdd: () => void;
  onReplace: () => void;
  onKeep: () => void;
  onDismiss: () => void;
}) {
  const code = (text: string, strong = false): ReactNode => (
    <code style={{ fontFamily: font.mono, overflowWrap: "anywhere", color: strong ? color.accentText : color.text }}>{text}</code>
  );
  const title = { fontSize: fontSize.base, fontWeight: weight.semibold, overflowWrap: "anywhere" } as const;
  const detail = { margin: "4px 0 14px", fontSize: fontSize.md, lineHeight: 1.5, color: color.textMuted } as const;
  return (
    <div
      role="region"
      aria-label="Suggested variable"
      data-beside-modal
      style={{
        // Above the service panel, so it stays usable while that is open.
        position: "fixed", bottom: 28, left: "50%", transform: "translateX(-50%)", zIndex: z.panel + 60, width: "min(440px, calc(100vw - 32px))", boxSizing: "border-box",
        background: color.surfaceOverlay, border: `1px solid ${color.borderStrong}`, borderRadius: radius.xl, padding: 16, boxShadow: shadow.menu, color: color.text, fontFamily: font.sans,
      }}
    >
      {ask ? (
        <>
          <div role="alert" style={title}>{suggestionExistsQuestion(suggestion)}</div>
          <p style={detail}>Replace overwrites the current value of {code(suggestion.key)}; Keep leaves it as it is.</p>
          <div style={{ display: "flex", gap: 8 }}>
            <Button key="keep" autoFocus disabled={busy} onClick={onKeep}>Keep</Button>
            <Button variant="danger" disabled={busy} onClick={onReplace}>{busy ? "Replacing…" : "Replace"}</Button>
          </div>
        </>
      ) : (
        <>
          <div style={title}>{suggestionQuestion(suggestion)}</div>
          <p style={detail}>Sets {code(suggestion.key)} to {code(suggestion.value, true)}, resolved when {suggestion.serviceName} deploys.</p>
          <div style={{ display: "flex", gap: 8 }}>
            <Button key="add" variant="primary" autoFocus disabled={busy} onClick={onAdd}>{busy ? "Adding…" : `Add ${suggestion.key}`}</Button>
            <Button variant="ghost" disabled={busy} onClick={onDismiss}>Not now</Button>
          </div>
        </>
      )}
    </div>
  );
}
