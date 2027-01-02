import type { CSSProperties } from "react";
import { font, fontSize, layout, lineHeight } from "../../lib/theme";

export const COLUMN: CSSProperties = { width: "100%", maxWidth: layout.page + 64, margin: "0 auto", padding: "0 32px" };
export const monoBlock: CSSProperties = { fontFamily: font.mono, fontSize: fontSize.sm, lineHeight: lineHeight.log };
