// Checks of the redesign foundation (Wave 0): tokens, contrast, index.css,
// shortcut labels.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buttonStyle, color, cssVars } from "../../src/lib/theme.ts";
import { isApple, shortcutLabel } from "../../src/components/ui/platform.ts";
import { check } from "./harness.ts";

type RGB = [number, number, number];

// parse answers a token's colour over a background (rgba tokens are mixed).
function parse(value: string, over: RGB = [0, 0, 0]): RGB {
  const hex = /^#([0-9a-f]{6})$/i.exec(value);
  if (hex) return [0, 2, 4].map((i) => parseInt(hex[1].slice(i, i + 2), 16)) as RGB;
  const rgba = /^rgba\((\d+),(\d+),(\d+),([\d.]+)\)$/.exec(value);
  assert.ok(rgba, `not a colour: ${value}`);
  const a = Number(rgba[4]);
  return [1, 2, 3].map((i) => Number(rgba[i]) * a + over[i - 1] * (1 - a)) as RGB;
}

function luminance(c: RGB): number {
  const [r, g, b] = c.map((v) => (v / 255 <= 0.04045 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4));
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function ratio(a: RGB, b: RGB): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

const SURFACES = ["bg", "canvas", "surface", "surfaceRaised", "surfaceOverlay"] as const;
const TEXTS = ["text", "textMuted", "textSubtle", "accentText", "dangerText", "warningText", "successText", "infoText"] as const;

await check("contrast: every text token is 4.5:1 on every surface, and control edges and focus 3:1", () => {
  for (const s of SURFACES) {
    for (const t of TEXTS) assert.ok(ratio(parse(color[t]), parse(color[s])) >= 4.5, `${t} on ${s}`);
    for (const t of ["borderInput", "focus", "accent"] as const) assert.ok(ratio(parse(color[t]), parse(color[s])) >= 3, `${t} on ${s}`);
  }
});

await check("contrast: status text on its own soft fill, over every surface", () => {
  const pairs = [["successText", "successSoft"], ["dangerText", "dangerSoft"], ["warningText", "warningSoft"], ["infoText", "infoSoft"], ["accentText", "accentSoft"], ["textMuted", "neutralSoft"], ["text", "neutralSoft"]] as const;
  for (const s of SURFACES) {
    for (const [fg, soft] of pairs) assert.ok(ratio(parse(color[fg]), parse(color[soft], parse(color[s]))) >= 4.5, `${fg} on ${soft} over ${s}`);
  }
});

await check("contrast: filled buttons (dark ink on accent, never white; white on dangerSolid)", () => {
  assert.ok(ratio(parse(color.accentInk), parse(color.accent)) >= 7);
  assert.ok(ratio(parse(color.accentInk), parse(color.accentHover)) >= 7);
  assert.ok(ratio(parse("#ffffff"), parse(color.accent)) < 4.5, "white on accent stays forbidden");
  assert.ok(ratio(parse("#ffffff"), parse(color.dangerSolid)) >= 4.5);
  assert.equal(buttonStyle("primary").color, color.accentInk);
});

await check("the contrast table of the redesign spec (section 6) still describes the tokens", () => {
  const table: [keyof typeof color, number[]][] = [
    ["text", [17.1, 15.7, 14.2, 13.2]], ["textMuted", [9.3, 8.5, 7.7, 7.1]], ["textSubtle", [6.3, 5.8, 5.2, 4.9]], ["accentText", [12.8, 11.7, 10.6, 9.9]],
    ["dangerText", [10.0, 9.2, 8.3, 7.7]], ["warningText", [12.9, 11.8, 10.7, 9.9]], ["successText", [12.0, 11.0, 10.0, 9.2]], ["infoText", [11.1, 10.2, 9.2, 8.6]],
    ["borderInput", [4.2, 3.9, 3.5, 3.3]],
  ];
  for (const [token, want] of table) {
    (["bg", "surface", "surfaceRaised", "surfaceOverlay"] as const).forEach((s, i) => {
      const got = ratio(parse(color[token]), parse(color[s]));
      assert.ok(Math.abs(got - want[i]) < 0.11, `${token} on ${s}: ${got.toFixed(2)}, the table says ${want[i]}`);
    });
  }
});

await check("index.css uses only variables cssVars sets, and its first-paint fallbacks are the tokens", () => {
  const css = readFileSync(new URL("../../src/index.css", import.meta.url), "utf8");
  const vars = cssVars();
  for (const [, name] of css.matchAll(/var\((--cp-[a-z-]+)/g)) assert.ok(name in vars, `${name} is not a token`);
  assert.ok(css.includes(`var(--cp-bg, ${color.bg})`) && css.includes(`var(--cp-text, ${color.text})`));
});

await check("shortcutLabel names the keys of the keyboard at hand", () => {
  assert.equal(shortcutLabel("mod+k", true), "⌘K");
  assert.equal(shortcutLabel("mod+k", false), "Ctrl K");
  assert.equal(shortcutLabel("escape", true), "esc");
  assert.ok(isApple("MacIntel") && isApple("iPad") && !isApple("Win32") && !isApple("Linux x86_64"));
});
