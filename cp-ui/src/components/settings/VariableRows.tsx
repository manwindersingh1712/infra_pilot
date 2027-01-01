import type { ReactNode } from "react";
import { clippedValue, color, font, fontSize, radius, weight } from "../../lib/theme";
import { MoreIcon } from "../brand/icons";
import { Menu, type MenuItem } from "../ui/Menu";
import { Skeleton, SkeletonGroup } from "../ui/Skeleton";
import { Delayed } from "./Delayed";

export const MASK = "••••••••";

// The bordered list both variable screens use: name, value, actions menu.
export function VariableTable({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div role="table" aria-label={label} style={{ border: `1px solid ${color.border}`, borderRadius: 10, background: color.surface, overflow: "hidden" }}>
      <div role="row" className="sr-only">
        <span role="columnheader">Name</span>
        <span role="columnheader">Value</span>
        <span role="columnheader">Actions</span>
      </div>
      {children}
    </div>
  );
}

export function VariableRow({ name, first, actions, children }: { name: string; first: boolean; actions: ReactNode; children: ReactNode }) {
  return (
    <div
      role="row"
      style={{
        display: "grid", gridTemplateColumns: "minmax(120px, 0.6fr) minmax(0, 1fr) 32px", columnGap: 16, alignItems: "center",
        minHeight: 44, padding: "5px 6px 5px 16px", borderTop: first ? "none" : `1px solid ${color.border}`,
      }}
    >
      <span role="cell" title={name} style={{ ...clippedValue(false), fontFamily: font.mono, fontSize: fontSize.md, fontWeight: weight.semibold }}>{name}</span>
      <span role="cell" style={{ minWidth: 0 }}>{children}</span>
      <span role="cell" style={{ display: "flex", justifyContent: "flex-end" }}>{actions}</span>
    </div>
  );
}

// RowMenu is a row's kebab. data-row-key lets the screen give the focus back
// to it after an inline edit.
export function RowMenu({ name, items }: { name: string; items: MenuItem[] }) {
  return (
    <Menu
      label={`Actions for ${name}`}
      align="end"
      items={items}
      trigger={(t) => (
        <button type="button" {...t} data-row-key={name} aria-label={`Actions for ${name}`} className="cp-btn cp-btn--ghost" style={{ width: 32, height: 32, padding: 0, borderRadius: radius.lg }}>
          <MoreIcon size={16} />
        </button>
      )}
    />
  );
}

export function RowsSkeleton({ label }: { label: string }) {
  return (
    <Delayed>
      <SkeletonGroup label={label}>
        <div style={{ border: `1px solid ${color.border}`, borderRadius: 10, background: color.surface }}>
          {[110, 84, 132].map((w, i) => (
            <div key={w} style={{ display: "grid", gridTemplateColumns: "0.6fr 1fr", columnGap: 16, alignItems: "center", height: 44, padding: "0 16px", borderTop: i === 0 ? "none" : `1px solid ${color.border}` }}>
              <Skeleton width={w} />
              <Skeleton width="55%" />
            </div>
          ))}
        </div>
      </SkeletonGroup>
    </Delayed>
  );
}
