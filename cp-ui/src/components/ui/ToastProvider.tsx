import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { color, font, fontSize, layout, shadow, weight, z, radius } from "../../lib/theme";
import { CheckIcon, CloseIcon, InfoIcon, WarningIcon } from "../brand/icons";
import { Button } from "./Button";
import { IconButton } from "./IconButton";
import { ToastContext, type ToastOptions, type ToastTone } from "./toast";

const MAX_TOASTS = 3;
const LOOK: Record<ToastTone, { fg: string; edge: string; Icon: typeof InfoIcon }> = {
  info: { fg: color.infoText, edge: color.borderStrong, Icon: InfoIcon },
  success: { fg: color.successText, edge: color.successBorder, Icon: CheckIcon },
  warning: { fg: color.warningText, edge: color.warningBorder, Icon: WarningIcon },
  danger: { fg: color.dangerText, edge: color.dangerBorder, Icon: WarningIcon },
};

function ToastCard({ toast, onDismiss }: { toast: ToastOptions; onDismiss: () => void }) {
  const tone = toast.tone ?? "info";
  const { fg, edge, Icon } = LOOK[tone];
  const [hovered, setHovered] = useState(false);
  const [focused, setFocused] = useState(false);
  const left = useRef(toast.durationMs ?? (tone === "danger" ? 10_000 : 6_000));
  const paused = hovered || focused;

  // The time left runs only while nobody points at the toast or is in it.
  useEffect(() => {
    if (paused) return;
    const started = performance.now();
    const t = setTimeout(onDismiss, left.current);
    return () => {
      clearTimeout(t);
      left.current = Math.max(1_000, left.current - (performance.now() - started));
    };
  }, [paused, onDismiss]);

  return (
    <div
      role={tone === "danger" ? "alert" : "status"}
      className="cp-rise"
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      onFocus={() => setFocused(true)}
      onBlur={() => setFocused(false)}
      style={{
        display: "flex", alignItems: "flex-start", gap: 10, padding: "12px 8px 12px 14px", pointerEvents: "auto",
        background: color.surfaceOverlay, border: `1px solid ${edge}`, borderRadius: radius.card, boxShadow: shadow.menu, color: color.text,
      }}
    >
      <span style={{ color: fg, display: "flex", padding: "2px 0" }}><Icon size={16} /></span>
      <div style={{ flex: 1, minWidth: 0, fontSize: fontSize.md, overflowWrap: "anywhere" }}>
        <div style={{ fontWeight: weight.medium }}>{toast.title}</div>
        {toast.detail && <div style={{ color: color.textMuted }}>{toast.detail}</div>}
        {toast.action && (
          <Button
            size="sm"
            style={{ marginTop: 8 }}
            onClick={() => {
              onDismiss();
              toast.action?.onSelect();
            }}
          >
            {toast.action.label}
          </Button>
        )}
      </div>
      <IconButton label="Dismiss" icon={<CloseIcon size={15} />} size="sm" onClick={onDismiss} style={{ marginTop: -4 }} />
    </div>
  );
}

// Beside the canvas controls. Not bottom right: the service panel has its Save
// and Delete service buttons there, and a toast would cover them.
const TOAST_LEFT = layout.rail + 56;

// ToastProvider shows toasts bottom left, newest last, at most three.
// data-beside-modal: their keys are not the open panel's (useDialogFocus).
export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<{ id: number; options: ToastOptions; dismiss: () => void }[]>([]);
  const nextId = useRef(0);
  const toast = useCallback((options: ToastOptions) => {
    const id = nextId.current++;
    const dismiss = () => setToasts((cur) => cur.filter((t) => t.id !== id));
    setToasts((cur) => [...cur, { id, options, dismiss }].slice(-MAX_TOASTS));
  }, []);
  return (
    <ToastContext.Provider value={toast}>
      {children}
      {toasts.length > 0 &&
        createPortal(
          <div data-beside-modal style={{ position: "fixed", left: TOAST_LEFT, bottom: 20, zIndex: z.toast, width: 360, maxWidth: "calc(100vw - 128px)", display: "flex", flexDirection: "column", gap: 8, pointerEvents: "none", fontFamily: font.sans }}>
            {toasts.map((t) => <ToastCard key={t.id} toast={t.options} onDismiss={t.dismiss} />)}
          </div>,
          document.body,
        )}
    </ToastContext.Provider>
  );
}
