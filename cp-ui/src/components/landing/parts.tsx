import type { ReactNode } from "react";
import { color, font, fontSize, radius, shadow, weight } from "../../lib/theme";

// Shared pieces of the landing page. Every sentence on the page must be true
// of the product today (redesign F9); scripts/checks/pages.ts guards some of it.

export function Section({ id, title, intro, children }: { id: string; title: string; intro?: string; children: ReactNode }) {
  return (
    <section id={id} aria-labelledby={`${id}-title`} style={{ paddingTop: 104 }}>
      <h2 id={`${id}-title`} style={{ margin: 0, maxWidth: 640, fontSize: 32, fontWeight: weight.semibold, letterSpacing: "-0.02em", lineHeight: 1.2, textWrap: "balance" }}>{title}</h2>
      {intro && <p style={{ margin: "14px 0 0", maxWidth: 620, fontSize: fontSize.lg, lineHeight: 1.6, color: color.textMuted, textWrap: "pretty" }}>{intro}</p>}
      <div style={{ marginTop: 40 }}>{children}</div>
    </section>
  );
}

export function Code({ children }: { children: string }) {
  return <code style={{ fontFamily: font.mono, fontSize: "0.9em", color: color.accentText, overflowWrap: "anywhere" }}>{children}</code>;
}

export function IconTile({ children }: { children: ReactNode }) {
  return (
    <span aria-hidden="true" style={{ display: "grid", placeItems: "center", width: 38, height: 38, flexShrink: 0, border: `1px solid ${color.borderStrong}`, borderRadius: radius.card, background: color.surface, color: color.accentText }}>{children}</span>
  );
}

// Picture is a decorative sample of the product: one image with a text
// equivalent for assistive technology, nothing in it can be used.
export function Picture({ label, title, children }: { label: string; title: string; children: ReactNode }) {
  return (
    <div role="img" aria-label={label} style={{ overflow: "hidden", minWidth: 0, border: `1px solid ${color.borderStrong}`, borderRadius: radius.xl, background: color.surface, boxShadow: shadow.card, userSelect: "none" }}>
      <div aria-hidden="true">
        <div style={{ display: "flex", justifyContent: "space-between", gap: 12, padding: "11px 16px", borderBottom: `1px solid ${color.border}`, fontSize: fontSize.md, fontWeight: weight.medium }}>
          {title}
          <span style={{ fontWeight: weight.regular, color: color.textSubtle }}>Example</span>
        </div>
        {children}
      </div>
    </div>
  );
}
