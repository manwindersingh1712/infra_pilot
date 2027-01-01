import type { ComponentProps, ReactNode } from "react";
import { color, fontSize, radius, weight } from "../../lib/theme";

export type BadgeTone = "neutral" | "info" | "success" | "warning" | "danger" | "accent";

const TONES: Record<BadgeTone, { fg: string; bg: string }> = {
  neutral: { fg: color.textMuted, bg: color.neutralSoft },
  info: { fg: color.infoText, bg: color.infoSoft },
  success: { fg: color.successText, bg: color.successSoft },
  warning: { fg: color.warningText, bg: color.warningSoft },
  danger: { fg: color.dangerText, bg: color.dangerSoft },
  accent: { fg: color.accentText, bg: color.accentSoft },
};

export function Badge({ tone = "neutral", icon, children, style, ...rest }: { tone?: BadgeTone; icon?: ReactNode; children: ReactNode } & ComponentProps<"span">) {
  const t = TONES[tone];
  return (
    <span
      style={{
        display: "inline-flex", alignItems: "center", justifyContent: "center", gap: 6, padding: "3px 9px", borderRadius: radius.md, background: t.bg, color: t.fg,
        fontSize: fontSize.sm, fontWeight: weight.semibold, lineHeight: 1.4, whiteSpace: "nowrap", ...style,
      }}
      {...rest}
    >
      {icon}
      {children}
    </span>
  );
}
