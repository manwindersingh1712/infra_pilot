import { useEffect, useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { color, font, fontSize, radius, shadow, space, z } from "../../lib/theme";
import { CheckIcon } from "../brand/icons";

export interface MenuItem {
  id: string;
  label: string;
  icon?: ReactNode;
  // Muted text at the right (a type, a shortcut).
  hint?: string;
  danger?: boolean;
  disabled?: boolean;
  // The place the user is at (the open project): a check mark and aria-current.
  current?: boolean;
  // A line above this item starts a new group.
  separator?: boolean;
  onSelect?: () => void;
  testId?: string;
}

// Props for the trigger: spread them on a Button or IconButton.
export interface MenuTriggerProps {
  ref: (el: HTMLButtonElement | null) => void;
  "aria-haspopup": "menu";
  "aria-expanded": boolean;
  "aria-controls": string | undefined;
  onClick: () => void;
  onKeyDown: (e: KeyboardEvent) => void;
}

const EDGE = 8;

// Menu is a WAI-ARIA menu button. Enter, Space, a click or ArrowDown open it
// on the first item (ArrowUp on the last); arrows, Home, End and typing a
// name move; Enter or Space choose; Escape, Tab or a click anywhere else
// close it. Focus goes back to the trigger first, so a dialog opened by
// onSelect returns focus there too.
//
// The list is a portal on <body>, so a panel never clips it, and carries
// data-beside-modal so the modal under it (useDialogFocus) leaves its keys
// alone. React events still bubble to the trigger's parents: the ones handled
// here stop, except Tab, which the modal needs to keep focus inside.
export function Menu({ trigger, items, label, align = "start", header, width = 200, onOpen }: {
  trigger: (props: MenuTriggerProps) => ReactNode;
  items: MenuItem[];
  label: string;
  align?: "start" | "end";
  // Plain content above the items (the account's email).
  header?: ReactNode;
  // The least width; long labels grow it up to 320.
  width?: number;
  onOpen?: () => void;
}) {
  const [openAt, setOpenAt] = useState<"first" | "last" | null>(null);
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const typed = useRef({ text: "", at: 0 });
  const id = useId();
  const open = openAt !== null;

  const choices = () => Array.from(listRef.current?.querySelectorAll<HTMLElement>('[role="menuitem"]:not([aria-disabled])') ?? []);

  function show(at: "first" | "last") {
    setOpenAt(at);
    onOpen?.();
  }
  function close() {
    setOpenAt(null);
    anchor?.focus({ preventScroll: true });
  }

  // Place the list under the trigger, or above it when there is no room.
  useLayoutEffect(() => {
    const el = listRef.current;
    if (!openAt || !el || !anchor) return;
    const a = anchor.getBoundingClientRect();
    const left = align === "end" ? a.right - el.offsetWidth : a.left;
    el.style.left = `${Math.max(EDGE, Math.min(left, window.innerWidth - el.offsetWidth - EDGE))}px`;
    const below = window.innerHeight - a.bottom - 6 - EDGE;
    const above = a.top - 6 - EDGE;
    const up = el.scrollHeight > below && above > below;
    el.style.maxHeight = `${Math.max(120, up ? above : below)}px`;
    el.style.top = up ? "auto" : `${a.bottom + 6}px`;
    el.style.bottom = up ? `${window.innerHeight - a.top + 6}px` : "auto";
  });

  useEffect(() => {
    if (!openAt) return;
    const els = Array.from(listRef.current?.querySelectorAll<HTMLElement>('[role="menuitem"]:not([aria-disabled])') ?? []);
    (els[openAt === "last" ? els.length - 1 : 0] ?? listRef.current)?.focus({ preventScroll: true });
    const onResize = () => setOpenAt(null);
    window.addEventListener("resize", onResize);
    return () => window.removeEventListener("resize", onResize);
  }, [openAt]);

  function onListKey(e: KeyboardEvent) {
    if (e.key === "Tab") {
      close(); // the browser, or the modal around the trigger, moves on from it
      return;
    }
    e.stopPropagation();
    if (e.key === "Escape") {
      e.preventDefault();
      close();
      return;
    }
    const els = choices();
    const cur = els.indexOf(document.activeElement as HTMLElement);
    const go = (n: number) => {
      e.preventDefault();
      els[(n + els.length) % els.length]?.focus();
    };
    if (els.length === 0) return;
    if (e.key === "ArrowDown") go(cur + 1);
    else if (e.key === "ArrowUp") go(cur < 0 ? els.length - 1 : cur - 1);
    else if (e.key === "Home") go(0);
    else if (e.key === "End") go(els.length - 1);
    else if (e.key.length === 1 && e.key !== " " && !e.metaKey && !e.ctrlKey && !e.altKey) {
      const now = e.timeStamp;
      const fresh = now - typed.current.at > 600;
      typed.current = { text: (fresh ? "" : typed.current.text) + e.key.toLowerCase(), at: now };
      // One letter moves on to the next match; more letters refine this one.
      const from = typed.current.text.length === 1 ? cur + 1 : Math.max(cur, 0);
      const hit = els.map((_, i) => els[(from + i) % els.length]).find((el) => (el.dataset.label ?? "").startsWith(typed.current.text));
      hit?.focus();
    }
  }

  return (
    <>
      {trigger({
        ref: setAnchor,
        "aria-haspopup": "menu",
        "aria-expanded": open,
        "aria-controls": open ? id : undefined,
        onClick: () => (open ? close() : show("first")),
        onKeyDown: (e) => {
          if (open || (e.key !== "ArrowDown" && e.key !== "ArrowUp")) return;
          e.preventDefault();
          e.stopPropagation();
          show(e.key === "ArrowDown" ? "first" : "last");
        },
      })}
      {open &&
        createPortal(
          <div data-beside-modal onClick={(e) => e.stopPropagation()} onMouseDown={(e) => e.stopPropagation()} style={{ position: "relative", zIndex: z.menu }}>
            {/* Takes the click that closes the menu, so it does nothing else. */}
            <div
              style={{ position: "fixed", inset: 0 }}
              onMouseDown={(e) => {
                e.preventDefault();
                close();
              }}
            />
            <div
              ref={listRef}
              id={id}
              role="menu"
              aria-label={label}
              tabIndex={-1}
              className="cp-rise"
              onKeyDown={onListKey}
              style={{
                position: "fixed", minWidth: width, maxWidth: 320, overflowY: "auto", padding: space.xs, outline: "none",
                background: color.surfaceOverlay, border: `1px solid ${color.borderStrong}`, borderRadius: radius.card, boxShadow: shadow.menu, fontFamily: font.sans,
              }}
            >
              {header && <div role="none" style={{ padding: "8px 10px 10px", marginBottom: space.xs, borderBottom: `1px solid ${color.border}` }}>{header}</div>}
              {items.map((it) => (
                <div key={it.id} role="none">
                  {it.separator && <div role="separator" style={{ height: 1, margin: `${space.xs}px 0`, background: color.border }} />}
                  <button
                    type="button"
                    role="menuitem"
                    tabIndex={-1}
                    aria-disabled={it.disabled || undefined}
                    aria-current={it.current ? "page" : undefined}
                    data-testid={it.testId}
                    data-label={it.label.toLowerCase()}
                    className={`cp-menu-item${it.danger ? " cp-menu-item--danger" : ""}`}
                    onMouseMove={(e) => {
                      if (!it.disabled && document.activeElement !== e.currentTarget) e.currentTarget.focus({ preventScroll: true });
                    }}
                    onClick={() => {
                      if (it.disabled) return;
                      close();
                      it.onSelect?.();
                    }}
                    style={{
                      display: "flex", alignItems: "center", gap: 10, width: "100%", minHeight: 32, padding: "5px 10px", border: 0, borderRadius: radius.md,
                      cursor: it.disabled ? "default" : "pointer", fontSize: fontSize.md, textAlign: "left", outlineOffset: -2,
                    }}
                  >
                    {it.icon}
                    <span style={{ flex: 1, minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{it.label}</span>
                    {it.hint && <span style={{ color: color.textSubtle, fontSize: fontSize.sm }}>{it.hint}</span>}
                    {it.current && <CheckIcon size={15} />}
                  </button>
                </div>
              ))}
            </div>
          </div>,
          document.body,
        )}
    </>
  );
}
