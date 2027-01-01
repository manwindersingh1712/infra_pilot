import type { CSSProperties, ReactNode } from "react";
import type { StatusTone } from "../lib/serviceActions";
import { color, fontSize, radius } from "../lib/theme";

// StatusBadge (ui-polish next step 2, D5) is the one status element of the
// console: deployment cards, the deployments list and canvas nodes use it,
// so a status has the same colour everywhere (theme tokens only).
// variant "pill" is a bordered label; "dot" is a coloured dot plus text
// (canvas nodes). The text is always visible, never colour alone.
const TONES: Record<StatusTone, { fg: string; bg: string; dot: string }> = {
  success: { fg: color.successText, bg: color.successSoft, dot: color.success },
  failed: { fg: color.dangerText, bg: color.dangerSoft, dot: color.danger },
  pending: { fg: color.infoText, bg: color.infoSoft, dot: color.info },
  neutral: { fg: color.textMuted, bg: "rgba(255,255,255,0.04)", dot: color.textSubtle },
};

export function StatusBadge({
  tone,
  label,
  variant = "pill",
  icon,
  style,
}: {
  tone: StatusTone;
  label: string;
  variant?: "pill" | "dot";
  icon?: ReactNode;
  style?: CSSProperties;
}) {
  const t = TONES[tone];
  if (variant === "dot") {
    return (
      <span data-tone={tone} style={{ display: "inline-flex", alignItems: "center", gap: 8, fontSize: fontSize.md, color: t.fg, ...style }}>
        <span aria-hidden="true" style={{ width: 6, height: 6, borderRadius: "50%", background: t.dot, flexShrink: 0 }} />
        {label}
      </span>
    );
  }
  return (
    <span
      data-tone={tone}
      style={{
        display: "inline-flex",
        alignItems: "center",
        gap: 6,
        padding: "3px 8px",
        borderRadius: radius.sm,
        border: `1px solid ${color.border}`,
        background: t.bg,
        color: t.fg,
        fontSize: fontSize.xs,
        fontWeight: 600,
        textTransform: "uppercase",
        letterSpacing: "0.04em",
        whiteSpace: "nowrap",
        ...style,
      }}
    >
      {icon}
      {label}
    </span>
  );
}
