import { useId, useRef, useState, type CSSProperties, type KeyboardEvent } from "react";
import { isImeKey } from "../lib/ime";
import { applyCompletion, completionContext, completions, tabAccepts, type Completion, type RefData } from "../lib/references";
import { SECRET_INPUT_PROPS, color, font, fontSize, inputStyle, radius, shadow, space } from "../lib/theme";

// ReferenceInput is a one-line value input with ${{ autocomplete (Plan 4
// P2-6): typing "${{" lists "shared" and the project's service slugs, then
// "<slug>." lists that service's variable names. ArrowUp/ArrowDown move,
// Enter picks, Tab picks only an item that completes a reference (else focus
// moves on: the field never traps Tab, STAFF-5), Escape closes the list (and
// never the panel). ARIA combobox pattern with a listbox. excludeId is the
// service being edited, left out of the list (PROD-5).
export function ReferenceInput({
  value, onChange, refData, placeholder, ariaLabel, style, excludeId, invalid, describedBy,
}: {
  value: string;
  onChange: (v: string) => void;
  refData: RefData;
  placeholder?: string;
  ariaLabel: string;
  style?: CSSProperties;
  excludeId?: string;
  invalid?: boolean;
  describedBy?: string;
}) {
  const ref = useRef<HTMLInputElement>(null);
  const listId = useId();
  const [caret, setCaret] = useState(0);
  const [active, setActive] = useState(0);
  const [dismissed, setDismissed] = useState(false);
  const [focused, setFocused] = useState(false);

  const ctx = focused && !dismissed ? completionContext(value, caret) : null;
  const items: Completion[] = ctx ? completions(ctx, refData, { excludeId }) : [];
  const open = items.length > 0;
  const current = Math.min(active, Math.max(items.length - 1, 0));

  function pick(c: Completion) {
    if (!ctx) return;
    const next = applyCompletion(value, caret, ctx, c);
    onChange(next.value);
    setCaret(next.caret);
    setActive(0);
    requestAnimationFrame(() => {
      ref.current?.setSelectionRange(next.caret, next.caret);
    });
  }

  function onKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    if (!open || isImeKey(e.nativeEvent)) return;
    switch (e.key) {
      case "ArrowDown":
        e.preventDefault();
        setActive((current + 1) % items.length);
        break;
      case "ArrowUp":
        e.preventDefault();
        setActive((current - 1 + items.length) % items.length);
        break;
      case "Enter":
        e.preventDefault();
        pick(items[current]);
        break;
      case "Tab":
        if (tabAccepts(items[current])) {
          e.preventDefault();
          // Not also the dialog's Tab, which would move focus away (FR-6).
          e.stopPropagation();
          pick(items[current]);
        }
        break;
      case "Escape":
        e.preventDefault();
        e.stopPropagation();
        setDismissed(true);
        break;
    }
  }

  return (
    <div style={{ position: "relative", flex: 1.5, minWidth: 0, ...style }}>
      <input
        ref={ref}
        type="text"
        role="combobox"
        aria-label={ariaLabel}
        aria-invalid={invalid || undefined}
        aria-describedby={describedBy}
        aria-expanded={open}
        aria-controls={open ? listId : undefined}
        aria-autocomplete="list"
        aria-activedescendant={open ? `${listId}-${current}` : undefined}
        {...SECRET_INPUT_PROPS}
        placeholder={placeholder}
        value={value}
        onChange={(e) => {
          onChange(e.target.value);
          setCaret(e.target.selectionStart ?? e.target.value.length);
          setDismissed(false);
          setActive(0);
        }}
        onSelect={(e) => setCaret(e.currentTarget.selectionStart ?? 0)}
        onFocus={() => setFocused(true)}
        onBlur={() => setFocused(false)}
        onKeyDown={onKeyDown}
        className="cp-input"
        style={{ ...inputStyle, fontFamily: font.mono, fontSize: fontSize.md, ...(invalid ? { border: `1px solid ${color.danger}` } : {}) }}
      />
      {open && (
        <ul
          id={listId}
          role="listbox"
          aria-label="References"
          style={{
            position: "absolute", top: "calc(100% + 4px)", left: 0, right: 0, zIndex: 20, margin: 0, padding: space.xs,
            listStyle: "none", maxHeight: 220, overflowY: "auto", background: color.surfaceOverlay,
            border: `1px solid ${color.borderStrong}`, borderRadius: radius.card, boxShadow: shadow.menu,
          }}
        >
          {items.map((c, i) => (
            <li
              key={c.label}
              id={`${listId}-${i}`}
              role="option"
              aria-selected={i === current}
              // mousedown, not click: the input keeps focus.
              onMouseDown={(e) => {
                e.preventDefault();
                pick(c);
              }}
              onMouseEnter={() => setActive(i)}
              style={{
                display: "flex", justifyContent: "space-between", gap: space.md, padding: "6px 8px", borderRadius: radius.sm,
                cursor: "pointer", background: i === current ? color.accentSoft : "transparent",
              }}
            >
              <span style={{ fontFamily: font.mono, fontSize: fontSize.md, color: color.text, overflow: "hidden", textOverflow: "ellipsis" }}>
                {c.label}
              </span>
              {c.detail && <span style={{ fontSize: fontSize.sm, color: color.textSubtle, whiteSpace: "nowrap" }}>{c.detail}</span>}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
