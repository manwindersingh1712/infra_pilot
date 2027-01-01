import { cloneElement, useEffect, useId, useRef, useState, type ReactElement } from "react";
import { createPortal } from "react-dom";
import { color, font, fontSize, radius, shadow, z } from "../../lib/theme";

const DELAY_MS = 400;
const GAP = 8;

type Side = "top" | "bottom" | "right";

// Tooltip names or explains its one child on hover (after 400 ms) and on
// keyboard focus (at once). Never the only place for information: touch users
// do not get it. decorative leaves out aria-describedby, for a child whose aria-label
// already is the text.
export function Tooltip({ text, side = "top", decorative = false, children }: { text: string; side?: Side; decorative?: boolean; children: ReactElement<{ "aria-describedby"?: string }> }) {
  const [at, setAt] = useState<{ x: number; y: number; below: boolean } | null>(null);
  const wrap = useRef<HTMLSpanElement>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const id = useId();

  function show() {
    const r = wrap.current?.firstElementChild?.getBoundingClientRect();
    if (!r) return;
    if (side === "right") setAt({ x: r.right + GAP, y: r.top + r.height / 2, below: false });
    else {
      // Keep a centred tip on screen at the window's edges.
      const x = Math.min(Math.max(r.left + r.width / 2, 60), window.innerWidth - 60);
      const below = side === "bottom" || r.top < 44;
      setAt({ x, y: below ? r.bottom + GAP : r.top - GAP, below });
    }
  }
  function hide() {
    clearTimeout(timer.current);
    setAt(null);
  }

  useEffect(() => () => clearTimeout(timer.current), []);
  const shown = at !== null;
  useEffect(() => {
    if (!shown) return;
    // Scrolling moves the child away from the tip; Escape dismisses it.
    const close = (e: Event) => {
      if (!(e instanceof KeyboardEvent) || e.key === "Escape") setAt(null);
    };
    window.addEventListener("scroll", close, true);
    window.addEventListener("keydown", close, true);
    return () => {
      window.removeEventListener("scroll", close, true);
      window.removeEventListener("keydown", close, true);
    };
  }, [shown]);

  return (
    <span
      ref={wrap}
      style={{ display: "contents" }}
      onMouseOver={() => {
        clearTimeout(timer.current);
        if (!shown) timer.current = setTimeout(show, DELAY_MS);
      }}
      onMouseOut={hide}
      onMouseDown={hide}
      onFocus={(e) => {
        if (e.target.matches(":focus-visible")) show();
      }}
      onBlur={hide}
    >
      {decorative ? children : cloneElement(children, { "aria-describedby": shown ? id : undefined })}
      {at &&
        createPortal(
          <span
            id={id}
            role="tooltip"
            aria-hidden={decorative || undefined}
            className="cp-fade"
            style={{
              position: "fixed", left: at.x, top: at.y, zIndex: z.toast, pointerEvents: "none",
              transform: side === "right" ? "translateY(-50%)" : at.below ? "translateX(-50%)" : "translate(-50%, -100%)",
              maxWidth: 280, padding: "5px 9px", borderRadius: radius.md, background: color.surfaceOverlay, border: `1px solid ${color.borderStrong}`,
              boxShadow: shadow.menu, color: color.text, fontFamily: font.sans, fontSize: fontSize.sm, lineHeight: 1.4,
            }}
          >
            {text}
          </span>,
          document.body,
        )}
    </span>
  );
}
