import { useEffect, useId, useRef, type KeyboardEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { useDialogFocus } from "../../hooks/useDialogFocus";
import { color, font, fontSize, radius, shadow, weight, z } from "../../lib/theme";
import { CloseIcon } from "../brand/icons";
import { IconButton } from "./IconButton";

// Dialog is a centred modal built on useDialogFocus: focus starts on the
// element with data-autofocus, else the first field or button; Tab stays
// inside; Escape, the close button and a press on the backdrop call onClose
// (ignore it there while busy). It is a portal on <body>, so it is
// centred in the window and not in the panel that opens it. Nested dialogs
// work: only the topmost one reacts to keys.
export function Dialog({ open, title, onClose, width = 480, footer, role = "dialog", describedBy, closeButton = true, busy = false, testId, children }: {
  open: boolean;
  title: ReactNode;
  onClose: () => void;
  width?: number;
  // Buttons, right-aligned; the main one last.
  footer?: ReactNode;
  role?: "dialog" | "alertdialog";
  // The id of the element that explains the dialog.
  describedBy?: string;
  closeButton?: boolean;
  // A request runs and every control is disabled: the dialog itself holds the
  // focus, and gives it back to the data-autofocus element afterwards.
  busy?: boolean;
  testId?: string;
  children?: ReactNode;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const dialogKeys = useDialogFocus(ref, open, onClose);
  const wasBusy = useRef(false);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    if (busy) el.focus();
    else if (wasBusy.current && (document.activeElement === document.body || document.activeElement === el)) el.querySelector<HTMLElement>("[data-autofocus]")?.focus();
    wasBusy.current = busy;
  }, [busy]);
  function onKeyDown(e: KeyboardEvent<HTMLElement>) {
    if (busy && e.key === "Tab") e.preventDefault();
    else dialogKeys(e);
  }
  const titleId = useId();
  if (!open) return null;
  return createPortal(
    <div
      className="cp-fade"
      onMouseDown={(e) => {
        e.stopPropagation();
        if (e.target === e.currentTarget) onClose();
      }}
      // React sends portal events to the component that opened the dialog:
      // a click in here must not also count as a click on a row or a card.
      onClick={(e) => e.stopPropagation()}
      style={{ position: "fixed", inset: 0, zIndex: z.dialog, display: "flex", alignItems: "center", justifyContent: "center", padding: 24, background: color.scrim, fontFamily: font.sans, color: color.text }}
    >
      <div
        ref={ref}
        role={role}
        aria-modal="true"
        aria-busy={busy || undefined}
        aria-labelledby={titleId}
        aria-describedby={describedBy}
        data-testid={testId}
        tabIndex={-1}
        className="cp-rise"
        onKeyDown={onKeyDown}
        style={{
          position: "relative", display: "flex", flexDirection: "column", width: "100%", maxWidth: width, maxHeight: "100%", outline: "none",
          background: color.surface, border: `1px solid ${color.borderStrong}`, borderRadius: radius.xl, boxShadow: shadow.dialog,
        }}
      >
        <h2 id={titleId} style={{ margin: 0, padding: closeButton ? "20px 60px 0 24px" : "20px 24px 0", fontSize: fontSize.lg, fontWeight: weight.semibold, lineHeight: 1.4, overflowWrap: "anywhere" }}>{title}</h2>
        <div style={{ position: "relative", padding: footer ? "14px 24px 0" : "14px 24px 24px", overflowY: "auto", fontSize: fontSize.base }}>{children}</div>
        {footer && <div style={{ display: "flex", justifyContent: "flex-end", gap: 8, padding: "22px 24px 20px" }}>{footer}</div>}
        {/* Last in the DOM, so a dialog opens on its first field instead. */}
        {closeButton && <IconButton label="Close" icon={<CloseIcon />} onClick={onClose} style={{ position: "absolute", top: 16, right: 16 }} />}
      </div>
    </div>,
    document.body,
  );
}
