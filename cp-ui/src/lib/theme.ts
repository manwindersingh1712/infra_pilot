// Design tokens of the logged-in dashboard (dark, neutral palette with one
// accent). Inline styles only (CLAUDE.md "UI Architecture"): components
// import these values instead of repeating hex codes. Pure module: no React,
// so scripts/check-api-logic.ts can import it.
import type { CSSProperties } from "react";

export const color = {
  bg: "#0a0a0a", // page background
  surface: "#111113", // cards, panels
  surfaceRaised: "#18181b", // inputs, hovered rows
  border: "rgba(255,255,255,0.10)",
  borderStrong: "rgba(255,255,255,0.18)",
  text: "#f4f4f5",
  textMuted: "#a1a1aa", // 7.6:1 on bg (WCAG AA for body text)
  textSubtle: "#8b8b94", // 5.6:1 on bg: the dimmest text allowed (was #6b7280 at 4.1:1)
  accent: "#8b5cf6",
  accentHover: "#7c3aed",
  accentText: "#c4b5fd", // accent used as text: 9:1 on bg (#8b5cf6 is 4.4:1)
  accentSoft: "rgba(139,92,246,0.12)",
  focus: "#a78bfa",
  danger: "#ef4444",
  dangerText: "#fca5a5",
  dangerSoft: "rgba(239,68,68,0.10)",
  dangerBorder: "rgba(239,68,68,0.30)",
  warning: "#f59e0b",
  warningText: "#fcd34d",
  warningSoft: "rgba(245,158,11,0.10)",
  warningBorder: "rgba(245,158,11,0.30)",
  success: "#22c55e",
  successText: "#86efac",
  successSoft: "rgba(34,197,94,0.10)",
  info: "#3b82f6",
  infoText: "#93c5fd",
  infoSoft: "rgba(59,130,246,0.12)",
} as const;

export const space = { xs: 4, sm: 8, md: 12, lg: 16, xl: 24, xxl: 32 } as const;
export const radius = { sm: 4, md: 6, lg: 8, xl: 12 } as const;
export const fontSize = { xs: 11, sm: 12, md: 13, base: 14, lg: 16, xl: 20, xxl: 24 } as const;
export const font = {
  sans: 'system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif',
  mono: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
} as const;

// Shared style objects.
export const inputStyle: CSSProperties = {
  width: "100%",
  padding: "10px 12px",
  background: color.surfaceRaised,
  border: `1px solid ${color.border}`,
  borderRadius: radius.md,
  fontSize: fontSize.base,
  color: color.text,
  boxSizing: "border-box",
};

// Attributes of every input or textarea that can hold a secret (BB-1): a
// browser's enhanced spell check sends the field's text to its vendor, and
// autofill may offer to store it. scripts/check-api-logic.ts checks that the
// variable editors spread it.
export const SECRET_INPUT_PROPS = { autoComplete: "off", autoCorrect: "off", autoCapitalize: "off", spellCheck: false } as const;

// A one-line value that may be cut off (walk PROD-4). Non-secret: an ellipsis,
// with the whole value in the element's title. Secret: no title may hold it,
// so the revealed value has the ellipsis and scrolls sideways (FR-2).
export function clippedValue(secret: boolean): CSSProperties {
  return secret
    ? { whiteSpace: "nowrap", overflowX: "auto", textOverflow: "ellipsis", minWidth: 0 }
    : { whiteSpace: "nowrap", overflow: "hidden", textOverflow: "ellipsis", minWidth: 0 };
}

export const labelStyle: CSSProperties = {
  display: "block",
  fontSize: fontSize.md,
  fontWeight: 500,
  color: color.text,
  marginBottom: space.sm,
};

export type ButtonVariant = "primary" | "secondary" | "danger";

export function buttonStyle(variant: ButtonVariant, disabled = false): CSSProperties {
  const base: CSSProperties = {
    padding: "9px 14px",
    borderRadius: radius.md,
    fontSize: fontSize.base,
    fontWeight: 500,
    cursor: disabled ? "not-allowed" : "pointer",
    opacity: disabled ? 0.6 : 1,
    transition: "background 0.15s, border-color 0.15s",
    border: "1px solid transparent",
  };
  switch (variant) {
    case "primary":
      return { ...base, background: color.accent, color: "#fff" };
    case "danger":
      return { ...base, background: color.dangerSoft, color: color.dangerText, borderColor: color.dangerBorder };
    default:
      return { ...base, background: "transparent", color: color.text, borderColor: color.borderStrong };
  }
}

export type NoticeTone = "error" | "warning" | "info";

export function noticeStyle(tone: NoticeTone): CSSProperties {
  const t =
    tone === "error"
      ? { bg: color.dangerSoft, fg: color.dangerText, bd: color.dangerBorder }
      : tone === "warning"
        ? { bg: color.warningSoft, fg: color.warningText, bd: color.warningBorder }
        : { bg: color.infoSoft, fg: color.infoText, bd: "rgba(59,130,246,0.3)" };
  return {
    background: t.bg,
    color: t.fg,
    border: `1px solid ${t.bd}`,
    padding: "10px 12px",
    borderRadius: radius.md,
    fontSize: fontSize.md,
    lineHeight: 1.5,
  };
}

// tabKeyTarget implements the WAI-ARIA tabs keyboard pattern: ArrowLeft and
// ArrowRight move (wrapping), Home and End jump to the ends. Any other key,
// or an empty tab list, answers -1 (not handled).
export function tabKeyTarget(current: number, key: string, count: number): number {
  if (count <= 0) return -1;
  const cur = current >= 0 && current < count ? current : 0;
  switch (key) {
    case "ArrowRight":
      return (cur + 1) % count;
    case "ArrowLeft":
      return (cur - 1 + count) % count;
    case "Home":
      return 0;
    case "End":
      return count - 1;
    default:
      return -1;
  }
}

// escapeClosesPanel says whether Escape pressed in an element with this tag
// closes the service panel (UI polish PROD-3). In a form field Escape
// dismisses autocomplete or "cancels typing"; closing the panel there would
// drop unsaved Settings edits without a word.
export function escapeClosesPanel(tagName: string): boolean {
  return !["INPUT", "TEXTAREA", "SELECT"].includes(tagName.toUpperCase());
}
