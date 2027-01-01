import { useEffect, useId, useRef, useState } from "react";
import { getUserEmail } from "../lib/api";
import { buttonStyle, color, font, fontSize, radius, space } from "../lib/theme";

// AccountMenu (ui-polish next step 5, D4) is the header's account button on
// every signed-in page: the user's initial, and a menu with their email and
// Sign out. WAI-ARIA menu button: Enter/Space/ArrowDown open it with focus on
// the first item, Escape closes it and returns focus to the button, a click
// outside closes it.
export function AccountMenu({ onSignOut }: { onSignOut: () => void }) {
  const [open, setOpen] = useState(false);
  const email = getUserEmail();
  const initial = (Array.from(email.trim())[0] ?? "?").toUpperCase();
  const buttonRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const menuId = useId();

  useEffect(() => {
    if (!open) return;
    menuRef.current?.querySelector<HTMLElement>('[role="menuitem"]')?.focus();
    function onDown(e: MouseEvent) {
      const t = e.target as Node;
      if (!menuRef.current?.contains(t) && !buttonRef.current?.contains(t)) setOpen(false);
    }
    document.addEventListener("mousedown", onDown);
    return () => document.removeEventListener("mousedown", onDown);
  }, [open]);

  function close() {
    setOpen(false);
    buttonRef.current?.focus();
  }

  return (
    <div style={{ position: "relative" }}>
      <button
        ref={buttonRef}
        type="button"
        aria-label={email ? `Account menu for ${email}` : "Account menu"}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        onClick={() => setOpen((o) => !o)}
        onKeyDown={(e) => {
          if (e.key === "ArrowDown") {
            e.preventDefault();
            setOpen(true);
          }
        }}
        style={{
          width: 32,
          height: 32,
          borderRadius: "50%",
          border: `1px solid ${color.borderStrong}`,
          background: color.surfaceRaised,
          color: color.text,
          fontSize: fontSize.md,
          fontWeight: 600,
          fontFamily: font.sans,
          cursor: "pointer",
          display: "flex",
          alignItems: "center",
          justifyContent: "center",
        }}
      >
        {initial}
      </button>
      {open && (
        <div
          ref={menuRef}
          id={menuId}
          role="menu"
          aria-label="Account"
          onKeyDown={(e) => {
            if (e.key === "Escape" || e.key === "Tab") {
              e.stopPropagation();
              if (e.key === "Escape") e.preventDefault();
              close();
            }
          }}
          style={{
            position: "absolute",
            right: 0,
            top: "calc(100% + 8px)",
            minWidth: 220,
            background: color.surface,
            border: `1px solid ${color.border}`,
            borderRadius: radius.lg,
            boxShadow: "0 16px 32px rgba(0,0,0,0.45)",
            padding: space.xs,
            zIndex: 1100,
            fontFamily: font.sans,
          }}
        >
          <div role="none" style={{ padding: `${space.sm}px ${space.md}px`, borderBottom: `1px solid ${color.border}`, marginBottom: space.xs }}>
            <div style={{ fontSize: fontSize.xs, color: color.textSubtle }}>Signed in as</div>
            <div title={email} style={{ fontSize: fontSize.md, color: color.text, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
              {email || "Unknown account"}
            </div>
          </div>
          <button
            type="button"
            role="menuitem"
            onClick={() => {
              setOpen(false);
              onSignOut();
            }}
            style={{ ...buttonStyle("secondary"), width: "100%", justifyContent: "flex-start", border: "none", background: "transparent", fontSize: fontSize.md }}
          >
            Sign out
          </button>
        </div>
      )}
    </div>
  );
}
