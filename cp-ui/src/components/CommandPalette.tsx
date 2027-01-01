import { useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { useDialogFocus } from "../hooks/useDialogFocus";
import { moveIndex, rankCommands } from "../lib/commands";
import { isImeKey } from "../lib/ime";
import { color, font, fontSize, radius, shadow, weight, z } from "../lib/theme";
import { SearchIcon } from "./brand/icons";
import { Kbd } from "./ui/Kbd";

// One entry of the ⌘K palette. A command opens, creates or copies something;
// none deploys or deletes, so a mistyped Enter changes nothing that runs, and
// none carries a variable's value.
export interface Command {
  id: string;
  group: "Services" | "Create" | "Go to" | "Actions";
  label: string;
  // Other words that find it ("postgres" for PostgreSQL).
  keywords?: string[];
  hint?: string;
  icon?: ReactNode;
  // Listed only as an answer to a search (one "Copy ID" per service).
  searchOnly?: boolean;
  run: () => void;
}

export interface CommandPaletteProps {
  open: boolean;
  commands: Command[];
  onClose: () => void;
}

const GROUPS = ["Services", "Create", "Go to", "Actions"] as const;

// CommandPalette is mounted once, by AppShell, which owns ⌘K and the Search
// button. Focus stays in the search field; the arrow keys move the active row
// and Enter runs it.
export function CommandPalette({ open, ...rest }: CommandPaletteProps) {
  return open ? <OpenPalette {...rest} /> : null;
}

function OpenPalette({ commands, onClose }: Omit<CommandPaletteProps, "open">) {
  const ref = useRef<HTMLDivElement>(null);
  const activeRow = useRef<HTMLDivElement>(null);
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const id = useId();
  const onDialogKey = useDialogFocus(ref, true, onClose);

  const searching = query.trim() !== "";
  const found = rankCommands(commands, query);
  // Without a query the rows are grouped; with one the best match is first,
  // whichever its group, and the group is written in the row.
  const sections = searching
    ? [{ name: null, items: found }]
    : GROUPS.map((name) => ({ name, items: found.filter((c) => c.group === name) })).filter((s) => s.items.length > 0);
  const rows = sections.flatMap((s) => s.items);
  const current = Math.min(active, rows.length - 1);
  const currentId = rows[current]?.id;

  useEffect(() => {
    activeRow.current?.scrollIntoView({ block: "nearest" });
  }, [currentId]);

  function choose(c: Command) {
    onClose();
    // After the close gave focus back, so a dialog the command opens returns
    // it to the same place.
    setTimeout(c.run, 0);
  }

  function onKeyDown(e: KeyboardEvent<HTMLDivElement>) {
    if (isImeKey(e.nativeEvent)) return;
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
      e.preventDefault();
      // The shell listens on window and would open it again.
      e.stopPropagation();
      onClose();
      return;
    }
    const next = moveIndex(current, e.key, rows.length);
    if (next !== -1) {
      e.preventDefault();
      setActive(next);
      return;
    }
    if (e.key === "Enter") {
      e.preventDefault();
      if (rows[current] && !e.repeat) choose(rows[current]);
      return;
    }
    onDialogKey(e);
  }

  const row = (c: Command) => {
    const isActive = c.id === currentId;
    const note = c.hint ?? (searching ? c.group : undefined);
    return (
      <div
        key={c.id}
        id={`${id}-${c.id}`}
        ref={isActive ? activeRow : undefined}
        role="option"
        aria-selected={isActive}
        data-testid={`command-${c.id}`}
        onMouseMove={() => !isActive && setActive(rows.indexOf(c))}
        // The field keeps the focus.
        onMouseDown={(e) => e.preventDefault()}
        onClick={() => choose(c)}
        style={{ display: "flex", alignItems: "center", gap: 12, height: 40, padding: "0 12px", borderRadius: radius.lg, cursor: "pointer", background: isActive ? color.accentSoft : "transparent", color: color.text, fontSize: fontSize.base, scrollMargin: 8 }}
      >
        <span aria-hidden="true" style={{ width: 20, display: "grid", placeItems: "center", flexShrink: 0, color: isActive ? color.accentText : color.textMuted }}>{c.icon}</span>
        <span style={{ flex: 1, minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{c.label}</span>
        {note && <span style={{ flexShrink: 0, color: color.textSubtle, fontSize: fontSize.sm }}>{note}</span>}
      </div>
    );
  };

  return createPortal(
    <div
      className="cp-fade"
      onMouseDown={(e) => e.target === e.currentTarget && onClose()}
      style={{ position: "fixed", inset: 0, zIndex: z.palette, display: "flex", justifyContent: "center", alignItems: "flex-start", padding: "14vh 24px 24px", boxSizing: "border-box", background: color.scrim, fontFamily: font.sans, color: color.text }}
    >
      <div
        ref={ref}
        role="dialog"
        aria-modal="true"
        aria-label="Search"
        data-testid="command-palette"
        className="cp-rise"
        onKeyDown={onKeyDown}
        style={{ width: "100%", maxWidth: 560, maxHeight: "min(460px, 74vh)", display: "flex", flexDirection: "column", overflow: "hidden", background: color.surface, border: `1px solid ${color.borderStrong}`, borderRadius: radius.xl, boxShadow: shadow.dialog }}
      >
        <div style={{ display: "flex", alignItems: "center", gap: 12, padding: "0 16px", height: 52, flexShrink: 0, borderBottom: `1px solid ${color.border}`, color: color.textSubtle }}>
          <SearchIcon size={18} />
          <input
            data-autofocus
            type="text"
            role="combobox"
            aria-label="Search services, projects and actions"
            aria-expanded="true"
            aria-controls={`${id}-list`}
            aria-autocomplete="list"
            aria-activedescendant={currentId ? `${id}-${currentId}` : undefined}
            autoComplete="off"
            spellCheck={false}
            placeholder="Search services, projects and actions"
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setActive(0);
            }}
            // The list below shows where the focus is; a ring around a
            // borderless field would only repeat it.
            ref={(el) => el?.style.setProperty("outline", "none", "important")}
            style={{ flex: 1, minWidth: 0, height: "100%", padding: 0, border: 0, background: "transparent", color: color.text, fontSize: fontSize.lg, fontFamily: font.sans }}
          />
          <Kbd keys="escape" />
        </div>
        <div id={`${id}-list`} role="listbox" aria-label="Results" style={{ flex: 1, minHeight: 0, overflowY: "auto", padding: 8 }}>
          {sections.map((s) =>
            s.name ? (
              <div key={s.name} role="group" aria-label={s.name}>
                <div aria-hidden="true" style={{ padding: "10px 12px 6px", fontSize: fontSize.sm, fontWeight: weight.medium, color: color.textSubtle }}>{s.name}</div>
                {s.items.map(row)}
              </div>
            ) : (
              s.items.map(row)
            ),
          )}
        </div>
        {/* Outside the listbox, and always there, so a screen reader hears it. */}
        <div role="status" style={rows.length === 0 ? { padding: "20px 24px 32px", textAlign: "center", color: color.textMuted, fontSize: fontSize.base, overflowWrap: "anywhere" } : undefined}>
          {rows.length === 0 ? `Nothing found for “${query.trim()}”.` : <span className="sr-only">{searching ? `${rows.length} ${rows.length === 1 ? "result" : "results"}` : ""}</span>}
        </div>
      </div>
    </div>,
    document.body,
  );
}
