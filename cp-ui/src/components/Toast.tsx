import { useEffect } from "react";
import { color, font, fontSize, shadow, z } from "../lib/theme";
import { CloseIcon } from "./brand/icons";
import { IconButton } from "./ui/IconButton";

// The single toast from before ui/ToastProvider. Kept until the redesign's
// Wave 1 has moved every page to useToast(); use that in new code.
interface ToastProps {
  message: string;
  onDismiss: () => void;
  durationMs?: number;
  // "info" is a neutral notice (for example "Deleting…"); the default is an error.
  tone?: "error" | "info";
  // Rendered in the normal flow of a parent that positions a stack of toasts.
  stacked?: boolean;
}

export function Toast({ message, onDismiss, durationMs = 6000, tone = "error", stacked = false }: ToastProps) {
  useEffect(() => {
    const t = setTimeout(onDismiss, durationMs);
    return () => clearTimeout(t);
  }, [message, onDismiss, durationMs]);

  return (
    <div
      data-beside-modal
      role={tone === "info" ? "status" : "alert"}
      className="cp-rise"
      style={{
        ...(stacked ? { width: "100%" } : { position: "fixed", bottom: 24, left: "50%", marginLeft: -180, width: 360, zIndex: z.toast }),
        display: "flex",
        alignItems: "flex-start",
        gap: 10,
        padding: "12px 8px 12px 14px",
        background: color.surfaceOverlay,
        border: `1px solid ${tone === "info" ? color.borderStrong : color.dangerBorder}`,
        borderRadius: 10,
        color: tone === "info" ? color.text : color.dangerText,
        fontFamily: font.sans,
        fontSize: fontSize.md,
        boxShadow: shadow.menu,
      }}
    >
      <span style={{ flex: 1, minWidth: 0, overflowWrap: "anywhere" }}>{message}</span>
      <IconButton label="Dismiss" icon={<CloseIcon size={15} />} size="sm" onClick={onDismiss} style={{ marginTop: -4 }} />
    </div>
  );
}
