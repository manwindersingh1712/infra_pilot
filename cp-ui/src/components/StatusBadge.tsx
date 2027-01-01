import type { CSSProperties, ReactNode } from "react";
import type { StatusTone } from "../lib/serviceActions";
import { color, fontSize } from "../lib/theme";
import { Badge, type BadgeTone } from "./ui/Badge";

// StatusBadge (ui-polish next step 2, D5) is the one status element of the
// console: deployment cards, the deployments list and canvas nodes use it,
// so a status has the same colour everywhere (theme tokens only).
// variant "pill" is a Badge; "dot" is a coloured dot plus text (canvas
// nodes). The text is always visible, never colour alone.
const TONES: Record<StatusTone, { badge: BadgeTone; fg: string; dot: string }> = {
  success: { badge: "success", fg: color.successText, dot: color.success },
  failed: { badge: "danger", fg: color.dangerText, dot: color.danger },
  pending: { badge: "info", fg: color.infoText, dot: color.info },
  neutral: { badge: "neutral", fg: color.textMuted, dot: color.textSubtle },
};

// API statuses are lower case ("deployed") and some labels were written in
// capitals; a badge is in sentence case.
const sentenceCase = (s: string) => (s === s.toLowerCase() || s === s.toUpperCase() ? s.charAt(0).toUpperCase() + s.slice(1).toLowerCase() : s);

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
        <span aria-hidden="true" style={{ width: 8, height: 8, borderRadius: "50%", background: t.dot, flexShrink: 0 }} />
        {label}
      </span>
    );
  }
  return (
    <Badge data-tone={tone} tone={t.badge} icon={icon} style={{ minWidth: 82, ...style }}>
      {sentenceCase(label)}
    </Badge>
  );
}
