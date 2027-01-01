import type { ReactNode } from "react";
import { color, fontSize, weight, radius } from "../../lib/theme";
import { Button } from "./Button";

// EmptyState: nothing here yet. art is decorative (brand/EmptyArt). The first
// line is plain; an aviation phrase may only follow it, from the list in the
// redesign spec section 1. boxed draws the dashed box a list leaves empty.
export function EmptyState({ title, detail, art, action, boxed = false, testId, headingLevel: H = "h2" }: { title: string; detail?: ReactNode; art?: ReactNode; action?: ReactNode; boxed?: boolean; testId?: string; headingLevel?: "h1" | "h2" | "h3" }) {
  return (
    <div data-testid={testId} style={{ display: "flex", flexDirection: "column", alignItems: "center", textAlign: "center", padding: boxed ? "32px 24px" : 24, ...(boxed ? { border: `1px dashed ${color.borderStrong}`, borderRadius: radius.card } : {}) }}>
      {art && <div aria-hidden="true" style={{ marginBottom: 14 }}>{art}</div>}
      <H style={{ margin: 0, fontSize: fontSize.lg, fontWeight: weight.semibold, lineHeight: 1.35, color: color.text }}>{title}</H>
      {detail && <p style={{ margin: "6px 0 0", maxWidth: 400, fontSize: fontSize.base, color: color.textMuted, textWrap: "pretty" }}>{detail}</p>}
      {action && <div style={{ marginTop: 18, display: "flex", gap: 8 }}>{action}</div>}
    </div>
  );
}

// ErrorState: a load failed. message is the humanizeApiError text, unchanged;
// never any theme wording.
export function ErrorState({ title, message, onRetry, action, testId, headingLevel: H = "h2" }: { title: string; message: string; onRetry?: () => void; action?: ReactNode; testId?: string; headingLevel?: "h1" | "h2" | "h3" }) {
  return (
    <div data-testid={testId} style={{ maxWidth: 440, width: "100%", border: `1px solid ${color.dangerBorder}`, borderRadius: radius.xl, background: color.surface, padding: 24 }}>
      <H style={{ margin: 0, fontSize: fontSize.lg, fontWeight: weight.semibold, color: color.text }}>{title}</H>
      <p role="alert" style={{ margin: "8px 0 0", fontSize: fontSize.base, color: color.dangerText, overflowWrap: "anywhere" }}>{message}</p>
      {(onRetry || action) && (
        <div style={{ marginTop: 18, display: "flex", gap: 8 }}>
          {onRetry && <Button variant="primary" onClick={onRetry}>Retry</Button>}
          {action}
        </div>
      )}
    </div>
  );
}
