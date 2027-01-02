import { useEffect, useRef, useState, type ReactNode } from "react";
import { usePrefersReducedMotion } from "../../hooks/usePrefersReducedMotion";
import { color, fontSize, layout, radius, space, weight } from "../../lib/theme";
import { Select } from "../ui/Input";

export interface SectionItem {
  id: string;
  title: string;
}

const domId = (id: string) => `settings-section-${id}`;

// scrollParent is the element that scrolls the tab: the panel's body.
function scrollParent(el: HTMLElement): HTMLElement {
  for (let p = el.parentElement; p; p = p.parentElement) {
    if (/(auto|scroll)/.test(getComputedStyle(p).overflowY)) return p;
  }
  return document.documentElement;
}

// SettingsSections lays out the Settings tab: a sticky section menu beside
// the sections, or a Select above them when the panel is narrow. Choosing a
// section scrolls to it and moves the focus there, so Tab goes on from it.
export function SettingsSections({ sections, testId, children, bar }: { sections: SectionItem[]; testId: string; children: ReactNode; bar?: ReactNode }) {
  const root = useRef<HTMLDivElement>(null);
  const [wide, setWide] = useState(true);
  const [active, setActive] = useState(sections[0]?.id);
  // While a chosen section scrolls into view, the scroll does not choose.
  const choosing = useRef<ReturnType<typeof setTimeout> | null>(null);
  const reduced = usePrefersReducedMotion();
  const ids = sections.map((s) => s.id).join(",");

  useEffect(() => {
    const el = root.current;
    if (!el) return;
    const ro = new ResizeObserver(() => setWide(el.offsetWidth >= 680));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  useEffect(() => {
    const el = root.current;
    if (!el) return;
    const box = scrollParent(el);
    const list = ids.split(",");
    const target = box === document.documentElement ? window : box;
    const onScroll = () => {
      if (choosing.current) return;
      const top = box === document.documentElement ? 0 : box.getBoundingClientRect().top;
      const atEnd = box.scrollTop > 0 && box.scrollTop + box.clientHeight >= box.scrollHeight - 2;
      const passed = list.filter((id) => (document.getElementById(domId(id))?.getBoundingClientRect().top ?? Infinity) <= top + 96);
      setActive(atEnd ? list[list.length - 1] : passed[passed.length - 1] ?? list[0]);
    };
    target.addEventListener("scroll", onScroll, { passive: true });
    return () => target.removeEventListener("scroll", onScroll);
  }, [ids]);

  function go(id: string) {
    const el = document.getElementById(domId(id));
    if (!el) return;
    if (choosing.current) clearTimeout(choosing.current);
    choosing.current = setTimeout(() => {
      choosing.current = null;
    }, 800);
    setActive(id);
    el.scrollIntoView({ block: "start", behavior: reduced ? "auto" : "smooth" });
    el.querySelector<HTMLElement>("h2, h3")?.focus({ preventScroll: true });
  }

  const current = sections.some((s) => s.id === active) ? active : sections[0]?.id;
  return (
    <div ref={root} data-testid={testId} style={{ padding: layout.panelBody, color: color.text, fontSize: fontSize.base }}>
      <div style={{ display: "grid", gridTemplateColumns: wide ? "132px minmax(0, 1fr)" : "minmax(0, 1fr)", gap: wide ? space.xl : space.lg }}>
        {wide ? (
          <nav aria-label="Settings sections" data-settings-nav style={{ position: "sticky", top: 20, alignSelf: "start", display: "grid", gap: space.xs }}>
            {sections.map((s) => (
              <button
                key={s.id}
                type="button"
                aria-current={s.id === current ? "true" : undefined}
                onClick={() => go(s.id)}
                className="cp-btn cp-btn--ghost"
                style={{
                  justifyContent: "flex-start", height: 32, padding: "0 10px", borderRadius: radius.lg, fontSize: fontSize.md, fontWeight: weight.medium,
                  ...(s.id === current ? { background: color.surfaceRaised, color: color.text } : {}),
                }}
              >
                {s.title}
              </button>
            ))}
          </nav>
        ) : (
          <Select aria-label="Settings section" data-settings-nav value={current} onChange={(e) => go(e.target.value)}>
            {sections.map((s) => <option key={s.id} value={s.id}>{s.title}</option>)}
          </Select>
        )}
        <div style={{ minWidth: 0, display: "flex", flexDirection: "column", gap: space.xxl }}>{children}</div>
      </div>
      {bar}
    </div>
  );
}

export function Section({ id, title, purpose, tone, headingLevel: H = "h3", children }: { id: string; title: string; purpose?: ReactNode; tone?: "danger"; headingLevel?: "h2" | "h3"; children: ReactNode }) {
  return (
    <section id={domId(id)} aria-labelledby={`${domId(id)}-title`} style={{ scrollMarginTop: 20 }}>
      <H id={`${domId(id)}-title`} tabIndex={-1} style={{ margin: 0, width: "fit-content", borderRadius: radius.sm, fontSize: fontSize.lg, fontWeight: weight.semibold, lineHeight: 1.35, color: tone === "danger" ? color.dangerText : color.text }}>
        {title}
      </H>
      {purpose && <p style={{ margin: "2px 0 0", fontSize: fontSize.md, color: color.textMuted }}>{purpose}</p>}
      <div style={{ marginTop: space.lg, display: "flex", flexDirection: "column", gap: space.lg }}>{children}</div>
    </section>
  );
}
