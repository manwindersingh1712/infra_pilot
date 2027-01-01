// Design tokens of the console ("night flight": dark blue surfaces, one cyan
// accent). Inline styles only (CLAUDE.md "UI Architecture"): components
// import these values instead of repeating hex codes, and index.css reads
// them as --cp-* variables (cssVars). Pure module: no React, so
// scripts/check-api-logic.ts can import it and check the contrast ratios.
import type { CSSProperties } from "react";

export const color = {
  bg: "#0a101b", // page background, input fill
  canvas: "#0c1420", // the chart canvas
  surface: "#111a28", // cards, panels
  surfaceRaised: "#182334", // rows, hovered surfaces
  surfaceOverlay: "#1c293c", // menus, tooltips
  // border and borderStrong are decoration; a control's edge is borderInput.
  border: "rgba(159,180,208,0.14)",
  borderStrong: "rgba(159,180,208,0.26)",
  borderInput: "#66788f",
  text: "#eef3f9",
  textMuted: "#a9b6c8",
  textSubtle: "#8696ab", // the dimmest text allowed
  // Cyan means interactive or selected, never a status.
  accent: "#5fd0e8",
  accentHover: "#83dcef",
  accentText: "#8fe0f2", // accent used as text
  accentInk: "#06222b", // text on accent; never white
  accentSoft: "rgba(95,208,232,0.12)",
  accentBorder: "rgba(95,208,232,0.40)",
  focus: "#8fe0f2",
  success: "#3fc98a",
  successText: "#7fe0b4",
  successSoft: "rgba(63,201,138,0.12)",
  successBorder: "rgba(63,201,138,0.35)",
  danger: "#f2616b",
  dangerText: "#ffa3a8",
  dangerSoft: "rgba(242,97,107,0.12)",
  dangerBorder: "rgba(242,97,107,0.40)",
  dangerSolid: "#c93a46", // filled destructive button, white text
  warning: "#f0b03f",
  warningText: "#f7cf7d",
  warningSoft: "rgba(240,176,63,0.12)",
  warningBorder: "rgba(240,176,63,0.35)",
  info: "#5b9dff",
  infoText: "#a3c8ff",
  infoSoft: "rgba(91,157,255,0.14)",
  infoBorder: "rgba(91,157,255,0.40)",
  neutralSoft: "rgba(169,182,200,0.10)",
  scrim: "rgba(5,9,16,0.66)", // behind dialogs
  edge: "#5f7f9c", // canvas connections
  chartDot: "#2a3a50",
  chartCross: "#3b4f6a",
  dawn: "#f0a27c", // illustrations only
} as const;

export const space = { xs: 4, sm: 8, md: 12, lg: 16, xl: 24, xxl: 32, xxxl: 48 } as const;
export const radius = { sm: 4, md: 6, lg: 8, xl: 12, pill: 999 } as const; // badge 6, control 8, card 10 to 12
export const fontSize = { xs: 11, sm: 12, md: 13, base: 14, lg: 16, xl: 20, xxl: 24, display: 48 } as const;
export const lineHeight = { tight: 1.15, snug: 1.35, normal: 1.5, log: 1.65 } as const;
export const weight = { regular: 400, medium: 500, semibold: 600 } as const;
export const control = { sm: 28, md: 32, lg: 40 } as const; // heights
export const layout = { topBar: 48, rail: 52, panelMax: 880, panelInset: 8, page: 1200 } as const;
export const shadow = {
  card: "0 6px 20px rgba(0,0,0,.28)",
  menu: "0 14px 36px rgba(0,0,0,.45)",
  panel: "-18px 0 50px rgba(0,0,0,.45)",
  dialog: "0 30px 80px rgba(0,0,0,.5)",
} as const;
export const motion = { fast: 120, base: 180, slow: 260, ease: "cubic-bezier(.2,.8,.2,1)" } as const;
export const z = { shell: 10, panel: 100, menu: 300, palette: 400, dialog: 500, toast: 600 } as const;

// cssVars are the tokens index.css uses: every colour as --cp-<kebab name>
// and the motion values. main.tsx sets them on <html> before the first render.
export function cssVars(): Record<string, string> {
  const vars: Record<string, string> = {
    "--cp-fast": `${motion.fast}ms`,
    "--cp-base": `${motion.base}ms`,
    "--cp-slow": `${motion.slow}ms`,
    "--cp-ease": motion.ease,
  };
  for (const [name, value] of Object.entries(color)) vars[`--cp-${name.replace(/[A-Z]/g, (c) => `-${c.toLowerCase()}`)}`] = value;
  return vars;
}

export const font = {
  sans: 'system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif',
  mono: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
} as const;

// Shared style objects.
export const inputStyle: CSSProperties = {
  width: "100%",
  minHeight: 36,
  padding: "8px 12px",
  background: color.bg,
  border: `1px solid ${color.borderInput}`,
  borderRadius: radius.lg,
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

export type ButtonVariant = "primary" | "secondary" | "ghost" | "danger";

// buttonStyle is for a native <button>; new code uses components/ui/Button,
// which also has hover and pressed states.
export function buttonStyle(variant: ButtonVariant, disabled = false): CSSProperties {
  const base: CSSProperties = {
    minHeight: control.md,
    padding: "6px 12px",
    borderRadius: radius.lg,
    fontSize: fontSize.md,
    fontWeight: weight.medium,
    cursor: disabled ? "not-allowed" : "pointer",
    opacity: disabled ? 0.6 : 1,
    transition: `background ${motion.fast}ms, border-color ${motion.fast}ms`,
    border: "1px solid transparent",
  };
  switch (variant) {
    case "primary":
      return { ...base, background: color.accent, color: color.accentInk, fontWeight: weight.semibold };
    case "danger":
      return { ...base, background: color.dangerSoft, color: color.dangerText, borderColor: color.dangerBorder };
    case "ghost":
      return { ...base, background: "transparent", color: color.textMuted };
    default:
      return { ...base, background: color.surface, color: color.text, borderColor: color.borderStrong };
  }
}

export type NoticeTone = "error" | "warning" | "info";

export function noticeStyle(tone: NoticeTone): CSSProperties {
  const t =
    tone === "error"
      ? { bg: color.dangerSoft, fg: color.dangerText, bd: color.dangerBorder }
      : tone === "warning"
        ? { bg: color.warningSoft, fg: color.warningText, bd: color.warningBorder }
        : { bg: color.infoSoft, fg: color.infoText, bd: color.infoBorder };
  return {
    background: t.bg,
    color: t.fg,
    border: `1px solid ${t.bd}`,
    padding: "10px 12px",
    borderRadius: radius.lg,
    fontSize: fontSize.md,
    lineHeight: lineHeight.normal,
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
