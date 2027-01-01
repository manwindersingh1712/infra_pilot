import type { CSSProperties } from "react";
import { color, fontSize, lineHeight, weight } from "../../lib/theme";

export const fieldLabel: CSSProperties = { display: "flex", alignItems: "center", gap: 8, minHeight: 20, marginBottom: 6, fontSize: fontSize.md, fontWeight: weight.medium, color: color.text };
export const fieldHelp: CSSProperties = { marginTop: 6, fontSize: fontSize.sm, color: color.textMuted, lineHeight: lineHeight.normal };
