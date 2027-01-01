import { useId, useRef } from "react";
import { buttonStyle, color, font, fontSize, radius, space } from "../lib/theme";
import { useDialogFocus } from "../hooks/useDialogFocus";

// ConfirmDialog replaces the browser's window.confirm (P2-6 re-review RR-2):
// an in-app modal on the design tokens, keyboard-trapped with
// useDialogFocus. Focus starts on Cancel (the safe choice); Escape and a
// click outside cancel. Inside another dialog it is a nested
// aria-modal="true", so the outer dialog ignores its keys while it is open.
export function ConfirmDialog({
  open,
  title,
  message,
  confirmLabel,
  danger = true,
  onConfirm,
  onCancel,
}: {
  open: boolean;
  title: string;
  message: string;
  confirmLabel: string;
  danger?: boolean;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const onKeyDown = useDialogFocus(ref, open, onCancel);
  const titleId = useId();
  const bodyId = useId();
  if (!open) return null;
  return (
    <div
      style={{ position: "fixed", inset: 0, zIndex: 2000, background: "rgba(0,0,0,0.55)", display: "flex", alignItems: "center", justifyContent: "center", fontFamily: font.sans }}
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onCancel();
      }}
    >
      <div
        ref={ref}
        role="alertdialog"
        aria-modal="true"
        aria-labelledby={titleId}
        aria-describedby={bodyId}
        data-testid="confirm-dialog"
        onKeyDown={onKeyDown}
        style={{ width: "100%", maxWidth: 420, background: color.surface, border: `1px solid ${color.border}`, borderRadius: radius.xl, padding: space.xl, boxShadow: "0 24px 48px rgba(0,0,0,0.5)" }}
      >
        <h2 id={titleId} style={{ margin: 0, fontSize: fontSize.lg, fontWeight: 600, color: color.text }}>{title}</h2>
        <p id={bodyId} style={{ margin: `${space.md}px 0 ${space.xl}px`, fontSize: fontSize.md, lineHeight: 1.5, color: color.textMuted, overflowWrap: "anywhere" }}>{message}</p>
        <div style={{ display: "flex", gap: space.md, justifyContent: "flex-end" }}>
          <button type="button" data-autofocus data-testid="confirm-cancel" onClick={onCancel} style={buttonStyle("secondary")}>
            Cancel
          </button>
          <button type="button" data-testid="confirm-ok" onClick={onConfirm} style={buttonStyle(danger ? "danger" : "primary")}>
            {confirmLabel}
          </button>
        </div>
      </div>
    </div>
  );
}
