import type { ComponentProps, ReactNode } from "react";
import { color, fontSize, space, tabKeyTarget, weight } from "../../lib/theme";

export interface TabItem<T extends string = string> {
  id: T;
  label: string;
  badge?: ReactNode;
}

const tabId = (prefix: string, id: string) => `${prefix}-tab-${id}`;
const panelId = (prefix: string) => `${prefix}-tabpanel`;

// Tabs follows the WAI-ARIA tabs pattern (arrows, Home, End move and select).
// Render the selected content in one <TabPanel idPrefix value>.
export function Tabs<T extends string>({ items, value, onChange, idPrefix, testIdPrefix, label, style }: {
  items: TabItem<T>[];
  value: T;
  onChange: (id: T) => void;
  idPrefix: string;
  // data-testid is `${testIdPrefix}${id}`, e.g. "tab-".
  testIdPrefix?: string;
  label: string;
  style?: ComponentProps<"div">["style"];
}) {
  return (
    <div
      role="tablist"
      aria-label={label}
      onKeyDown={(e) => {
        const at = tabKeyTarget(items.findIndex((t) => t.id === value), e.key, items.length);
        if (at < 0) return;
        e.preventDefault();
        onChange(items[at].id);
        document.getElementById(tabId(idPrefix, items[at].id))?.focus();
      }}
      style={{ display: "flex", gap: 20, padding: `0 ${space.xl}px`, borderBottom: `1px solid ${color.border}`, flexShrink: 0, ...style }}
    >
      {items.map((t) => {
        const active = t.id === value;
        return (
          <button
            key={t.id}
            type="button"
            role="tab"
            id={tabId(idPrefix, t.id)}
            aria-selected={active}
            aria-controls={panelId(idPrefix)}
            tabIndex={active ? 0 : -1}
            data-testid={testIdPrefix ? `${testIdPrefix}${t.id}` : undefined}
            className="cp-tab"
            onClick={() => onChange(t.id)}
            style={{
              display: "inline-flex", alignItems: "center", gap: 6, padding: "10px 0 9px", marginBottom: -1, background: "none", border: 0, cursor: "pointer",
              borderBottom: `2px solid ${active ? color.accent : "transparent"}`, fontSize: fontSize.base, fontWeight: weight.medium, lineHeight: 1.5,
            }}
          >
            {t.label}
            {t.badge}
          </button>
        );
      })}
    </div>
  );
}

export function TabPanel({ idPrefix, value, children, ...rest }: { idPrefix: string; value: string } & ComponentProps<"div">) {
  return (
    <div role="tabpanel" id={panelId(idPrefix)} aria-labelledby={tabId(idPrefix, value)} {...rest}>
      {children}
    </div>
  );
}
